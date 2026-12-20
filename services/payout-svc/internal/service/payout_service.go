package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/blockchain"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/repository"
)

const (
	adminAlertRecipient   = "admin-alert-group"
	adminAlertSeverity    = "HIGH"
	reasonTimeoutExceeded = "unconfirmed transaction exceeded the confirmation timeout"
	reasonTxReverted      = "transaction failed or reverted on BNB Smart Chain"
	reasonSignFailed      = "failed to sign payout transaction"
	reasonRejected        = "payout transaction rejected by the network"
	reasonInvalidScale    = "withdrawal amount has more than 6 decimal places"
	reasonAboveMax        = "withdrawal amount exceeds the per-payout limit"
	reasonDailyLimit      = "daily payout limit reached, please retry after 00:00 UTC"
	// amountScale is the ledger precision (NUMERIC(_,6)); on-chain amounts must match it exactly.
	amountScale = 6
	// staleSigning must exceed the worker's per-message timeout so an in-flight broadcast is never taken over.
	staleSigning = 5 * time.Minute
	// defaultReceiptTimeout bounds one RPC so a hanging hash cannot stall the whole poll cycle.
	defaultReceiptTimeout = 5 * time.Second
	// settleTimeout bounds the write after a broadcast, which must run even if the message ctx expired.
	settleTimeout = 10 * time.Second
)

type PayoutService interface {
	ProcessWithdrawalRequest(ctx context.Context, req *entity.WithdrawalRequestEvent) error
	CheckPendingConfirmations(ctx context.Context)
	CountActive(ctx context.Context) (int, error)
	GetPayoutStatus(ctx context.Context, withdrawalID uuid.UUID) (*entity.TrackedPayout, error)
	GetHotWalletBalance(ctx context.Context) (map[string]interface{}, error)
}

// NotificationOutboxService keeps notifications out of the status-event queue so failing sends cannot stall it.
const NotificationOutboxService = contracts.ServicePayout + "-notifications"

// Topics are the event topics payout-svc writes to through the outbox.
type Topics struct {
	Status       string
	Notification string
}

// Limits mirror the vault's maxPayoutAmount / dailyPayoutLimit (gross); zero disables a check.
type Limits struct {
	MaxPerPayout decimal.Decimal
	Daily        decimal.Decimal
}

// Option configures optional payout service behaviour.
type Option func(*payoutService)

// WithLimits rejects payouts the vault would revert, before any gas is spent.
func WithLimits(l Limits) Option {
	return func(s *payoutService) { s.limits = l }
}

// WithMetrics attaches Prometheus collectors to payoutService.
func WithMetrics(m *telemetry.Metrics) Option {
	return func(s *payoutService) {
		if m == nil {
			return
		}
		s.txTotal = m.GetOrCreateCounterVec(prometheus.CounterOpts{
			Name: "zentrix_payout_tx_total",
			Help: "Total payout transactions partitioned by status.",
		}, []string{"status"})
		for _, st := range []string{"broadcast", "confirmed", "failed", "needs_review"} {
			s.txTotal.WithLabelValues(st)
		}
		s.rpcTotal = m.GetOrCreateCounterVec(prometheus.CounterOpts{
			Name: "zentrix_blockchain_rpc_requests_total",
			Help: "Total blockchain RPC requests partitioned by method and status.",
		}, []string{"method", "status"})
		s.rpcDuration = m.GetOrCreateHistogramVec(prometheus.HistogramOpts{
			Name:    "zentrix_blockchain_rpc_duration_seconds",
			Help:    "Blockchain RPC latency in seconds.",
			Buckets: telemetry.DurationBuckets,
		}, []string{"method"})
		s.hotWalletBal = m.GetOrCreateGaugeVec(prometheus.GaugeOpts{
			Name: "zentrix_payout_hot_wallet_balance",
			Help: "Current hot wallet balance partitioned by asset (BNB, USDT).",
		}, []string{"asset"})
	}
}

type payoutService struct {
	repo                  repository.PayoutRepository
	outbox                database.OutboxRepository
	chain                 blockchain.ChainClient
	topics                Topics
	requiredConfirmations int64
	timeout               time.Duration
	receiptTimeout        time.Duration
	limits                Limits
	logger                logger.Logger
	now                   func() time.Time

	txTotal          *prometheus.CounterVec
	rpcTotal         *prometheus.CounterVec
	rpcDuration      *prometheus.HistogramVec
	hotWalletBal     *prometheus.GaugeVec
	lastBalanceCheck time.Time
}

func NewPayoutService(
	repo repository.PayoutRepository,
	outbox database.OutboxRepository,
	chain blockchain.ChainClient,
	topics Topics,
	requiredConfirmations int64,
	timeout time.Duration,
	log logger.Logger,
	opts ...Option,
) PayoutService {
	if log == nil {
		log = logger.NewNopLogger()
	}
	s := &payoutService{
		repo:                  repo,
		outbox:                outbox,
		chain:                 chain,
		topics:                topics,
		requiredConfirmations: requiredConfirmations,
		timeout:               timeout,
		receiptTimeout:        defaultReceiptTimeout,
		logger:                log,
		now:                   func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// ProcessWithdrawalRequest signs and broadcasts one withdrawal at most once.
// The tx hash is committed before the broadcast, so a redelivery after a crash
// tracks that hash instead of signing a second transfer.
func (s *payoutService) ProcessWithdrawalRequest(ctx context.Context, req *entity.WithdrawalRequestEvent) error {
	return s.repo.WithSignerLock(ctx, func(ctx context.Context) error {
		return s.processWithdrawalRequest(ctx, req)
	})
}

func (s *payoutService) processWithdrawalRequest(ctx context.Context, req *entity.WithdrawalRequestEvent) error {
	var signed *blockchain.SignedTx
	err := s.repo.WithinTransaction(ctx, func(ctx context.Context) error {
		now := s.now()
		p, err := s.repo.Claim(ctx, &entity.TrackedPayout{
			WithdrawalID:   req.WithdrawalID,
			TenantID:       req.TenantID,
			TenantUserID:   req.TenantUserID,
			RecipientEmail: req.RecipientEmail,
			ToAddress:      req.ToAddress,
			Amount:         req.Amount,
			Fee:            req.Fee,
			ReceiveAmount:  req.ReceiveAmount,
			UpdatedAt:      now,
		})
		if err != nil {
			return err
		}
		switch {
		case p.Status != entity.StatusSigning:
			return nil
		case p.TxHash != "":
			// A previous attempt stopped after signing; the transfer may be on chain.
			return s.markBroadcast(ctx, p, now)
		}

		// Nothing is signed yet, so refusing here is a safe refund (user-spec §6).
		reason, err := s.rejectReason(ctx, req, now)
		if err != nil {
			return err
		}
		if reason != "" {
			s.logger.Warn("payout refused before signing", logger.String("withdrawal_id", req.WithdrawalID.String()), logger.String("reason", reason))
			return s.fail(ctx, p, []string{entity.StatusSigning}, nil, reason, now)
		}

		signStart := time.Now()
		tx, err := s.chain.SignPayout(ctx, blockchain.PayoutRequest{
			WithdrawalID: req.WithdrawalID,
			ToAddress:    req.ToAddress,
			GrossAmount:  req.Amount,
			NetAmount:    req.ReceiveAmount,
			Fee:          req.Fee,
			Expiry:       big.NewInt(now.Add(s.payoutDeadline()).Unix()),
		})
		s.observeRPC("sign_payout", signStart, err)
		if err != nil {
			s.logger.Error("sign payout failed", logger.String("withdrawal_id", req.WithdrawalID.String()), logger.Error(err))
			return s.fail(ctx, p, []string{entity.StatusSigning}, nil, reasonSignFailed, now)
		}
		if err := s.repo.SetTxHash(ctx, p.WithdrawalID, tx.Hash, now); err != nil {
			return err
		}
		signed = tx
		return nil
	})
	if err != nil || signed == nil {
		return err
	}

	bStart := time.Now()
	berr := s.chain.Broadcast(ctx, signed)
	s.observeRPC("broadcast", bStart, berr)
	settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleTimeout)
	defer cancel()
	return s.repo.WithinTransaction(settleCtx, func(ctx context.Context) error {
		p, err := s.repo.Lock(ctx, req.WithdrawalID)
		if err != nil {
			return err
		}
		if p.Status != entity.StatusSigning {
			return nil
		}
		if errors.Is(berr, blockchain.ErrRejected) {
			return s.fail(ctx, p, []string{entity.StatusSigning}, nil, reasonRejected, s.now())
		}
		if berr != nil {
			// Unknown outcome: never refund here, track the hash until it is mined or times out.
			s.logger.Warn("broadcast outcome unknown, tracking tx hash",
				logger.String("withdrawal_id", p.WithdrawalID.String()), logger.String("tx_hash", p.TxHash), logger.Error(berr))
		}
		return s.markBroadcast(ctx, p, s.now())
	})
}

// rejectReason returns why the vault would revert this payout ("" if signable); runs under the signer lock.
func (s *payoutService) rejectReason(ctx context.Context, req *entity.WithdrawalRequestEvent, now time.Time) (string, error) {
	for _, d := range []decimal.Decimal{req.Amount, req.Fee, req.ReceiveAmount} {
		if !d.Equal(d.Truncate(amountScale)) {
			return reasonInvalidScale, nil
		}
	}
	if s.limits.MaxPerPayout.IsPositive() && req.Amount.GreaterThan(s.limits.MaxPerPayout) {
		return fmt.Sprintf("%s (%s USDT)", reasonAboveMax, s.limits.MaxPerPayout.StringFixed(amountScale)), nil
	}
	if s.limits.Daily.IsPositive() {
		dayStart := now.UTC().Truncate(24 * time.Hour)
		spent, err := s.repo.SumSignedSince(ctx, dayStart)
		if err != nil {
			return "", fmt.Errorf("sum today's payouts: %w", err)
		}
		if spent.Add(req.Amount).GreaterThan(s.limits.Daily) {
			return reasonDailyLimit, nil
		}
	}
	return "", nil
}

func (s *payoutService) markBroadcast(ctx context.Context, p *entity.TrackedPayout, now time.Time) error {
	if err := s.repo.Transition(ctx, p.WithdrawalID, repository.Transition{
		From: []string{entity.StatusSigning}, Status: contracts.WithdrawalStatusBroadcast, BroadcastAt: &now, At: now,
	}); err != nil {
		return err
	}
	s.incTx("broadcast")
	return s.emitStatus(ctx, p.WithdrawalID, contracts.WithdrawalStatusBroadcast, &p.TxHash, nil, nil)
}

func (s *payoutService) fail(ctx context.Context, p *entity.TrackedPayout, from []string, block *int64, reason string, now time.Time) error {
	if err := s.repo.Transition(ctx, p.WithdrawalID, repository.Transition{
		From: from, Status: contracts.WithdrawalStatusFailed, ConfirmedBlock: block, FailureReason: &reason, At: now,
	}); err != nil {
		return err
	}
	s.incTx("failed")
	var txHash *string
	if p.TxHash != "" {
		txHash = &p.TxHash
	}
	return s.emitStatus(ctx, p.WithdrawalID, contracts.WithdrawalStatusFailed, txHash, block, &reason)
}

// CheckPendingConfirmations settles every BROADCAST payout once per call.
// Each row is locked with SKIP LOCKED, so concurrent replicas never settle the same payout twice.
func (s *payoutService) CheckPendingConfirmations(ctx context.Context) {
	cycleStart := s.now()
	if s.hotWalletBal != nil && cycleStart.Sub(s.lastBalanceCheck) >= time.Minute {
		s.lastBalanceCheck = cycleStart
		bctx, cancel := context.WithTimeout(ctx, s.receiptTimeout)
		bStart := time.Now()
		bnb, usdt, berr := s.chain.GetHotWalletBalance(bctx)
		cancel()
		s.observeRPC("get_balance", bStart, berr)
		if berr == nil {
			s.hotWalletBal.WithLabelValues("BNB").Set(bnb.InexactFloat64())
			s.hotWalletBal.WithLabelValues("USDT").Set(usdt.InexactFloat64())
		}
	}
	for ctx.Err() == nil {
		more, err := s.checkNext(ctx, cycleStart)
		if err != nil {
			s.logger.Error("check pending payout failed", logger.Error(err))
			return
		}
		if !more {
			return
		}
	}
}

func (s *payoutService) checkNext(ctx context.Context, cycleStart time.Time) (bool, error) {
	found := false
	err := s.repo.WithinTransaction(ctx, func(ctx context.Context) error {
		p, err := s.repo.NextBroadcast(ctx, cycleStart, cycleStart.Add(-staleSigning))
		if err != nil || p == nil {
			return err
		}
		found = true
		// Never write updated_at <= cycleStart, or a wall-clock step back would re-pick the row forever.
		now := s.now()
		if !now.After(cycleStart) {
			now = cycleStart.Add(time.Millisecond)
		}
		if p.Status == entity.StatusSigning {
			return s.markBroadcast(ctx, p, now)
		}

		// The receipt wins over the timeout: a mined transfer is final however late we look.
		rctx, cancel := context.WithTimeout(ctx, s.receiptTimeout)
		rStart := time.Now()
		r, rerr := s.chain.GetReceipt(rctx, p.TxHash)
		cancel()
		s.observeRPC("get_receipt", rStart, rerr)
		if rerr == nil && r.Found {
			if r.CurrentBlock-r.BlockNumber < s.requiredConfirmations {
				// Mined but still confirming: wait for depth, never hand it to review.
				return s.repo.Touch(ctx, p.WithdrawalID, now)
			}
			block := r.BlockNumber
			if !r.Success {
				return s.fail(ctx, p, []string{contracts.WithdrawalStatusBroadcast}, &block, reasonTxReverted, now)
			}
			return s.confirm(ctx, p, block, now)
		}
		if rerr != nil {
			s.logger.Warn("get payout receipt failed", logger.String("tx_hash", p.TxHash), logger.Error(rerr))
		}
		if now.Sub(p.BroadcastAt) > s.timeout {
			return s.needsReview(ctx, p, now)
		}
		return s.repo.Touch(ctx, p.WithdrawalID, now)
	})
	return found, err
}

func (s *payoutService) confirm(ctx context.Context, p *entity.TrackedPayout, block int64, now time.Time) error {
	if err := s.repo.Transition(ctx, p.WithdrawalID, repository.Transition{
		From: []string{contracts.WithdrawalStatusBroadcast}, Status: contracts.WithdrawalStatusConfirmed, ConfirmedBlock: &block, At: now,
	}); err != nil {
		return err
	}
	s.incTx("confirmed")
	if err := s.emitStatus(ctx, p.WithdrawalID, contracts.WithdrawalStatusConfirmed, &p.TxHash, &block, nil); err != nil {
		return err
	}
	if p.RecipientEmail == "" {
		s.logger.Warn("payout confirmed without recipient email, receipt not sent", logger.String("withdrawal_id", p.WithdrawalID.String()))
		return nil
	}
	return s.emitNotification(ctx, p.WithdrawalID, contracts.NotificationEvent{
		Channel:   contracts.ChannelEmail,
		Template:  contracts.TemplatePayoutReceipt,
		Recipient: p.RecipientEmail,
		Data: map[string]interface{}{
			"tenant_id":      p.TenantID.String(),
			"tenant_user_id": p.TenantUserID.String(),
			"withdrawal_id":  p.WithdrawalID.String(),
			"amount":         p.Amount.StringFixed(6),
			"fee":            p.Fee.StringFixed(6),
			"receive_amount": p.ReceiveAmount.StringFixed(6),
			"wallet_address": p.ToAddress,
			"tx_hash":        p.TxHash,
		},
	})
}

// payoutDeadline is half the confirmation timeout, so a payout sent to review can no longer be mined.
func (s *payoutService) payoutDeadline() time.Duration {
	return s.timeout / 2
}

func (s *payoutService) needsReview(ctx context.Context, p *entity.TrackedPayout, now time.Time) error {
	reason := reasonTimeoutExceeded
	if err := s.repo.Transition(ctx, p.WithdrawalID, repository.Transition{
		From: []string{contracts.WithdrawalStatusBroadcast}, Status: contracts.WithdrawalStatusNeedsReview, FailureReason: &reason, At: now,
	}); err != nil {
		return err
	}
	s.incTx("needs_review")
	if err := s.emitStatus(ctx, p.WithdrawalID, contracts.WithdrawalStatusNeedsReview, &p.TxHash, nil, &reason); err != nil {
		return err
	}
	return s.emitNotification(ctx, p.WithdrawalID, contracts.NotificationEvent{
		Channel:   contracts.ChannelAdminAlert,
		Template:  contracts.TemplateAdminAlert,
		Recipient: adminAlertRecipient,
		Data: map[string]interface{}{
			"tenant_id":      p.TenantID.String(),
			"tenant_user_id": p.TenantUserID.String(),
			"withdrawal_id":  p.WithdrawalID.String(),
			"tx_hash":        p.TxHash,
			"reason":         reason,
			"severity":       adminAlertSeverity,
		},
	})
}

func (s *payoutService) emitStatus(ctx context.Context, id uuid.UUID, status string, txHash *string, block *int64, reason *string) error {
	return s.save(ctx, contracts.ServicePayout, s.topics.Status, id, entity.WithdrawalStatusUpdateEvent{
		WithdrawalID:  id,
		Status:        status,
		TxHash:        txHash,
		BlockNumber:   block,
		FailureReason: reason,
		UpdatedAt:     s.now(),
	})
}

func (s *payoutService) emitNotification(ctx context.Context, id uuid.UUID, ev contracts.NotificationEvent) error {
	ev.ID = uuid.NewString()
	ev.CreatedAt = s.now().Format(time.RFC3339)
	return s.save(ctx, NotificationOutboxService, s.topics.Notification, id, ev)
}

// save writes the event to the given outbox queue inside the caller's transaction.
func (s *payoutService) save(ctx context.Context, service, topic string, id uuid.UUID, event any) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return s.outbox.Save(ctx, nil, &database.OutboxMessage{
		Service: service,
		Topic:   topic,
		Key:     id.String(),
		Payload: payload,
	})
}

func (s *payoutService) CountActive(ctx context.Context) (int, error) {
	return s.repo.CountActive(ctx)
}

func (s *payoutService) GetPayoutStatus(ctx context.Context, withdrawalID uuid.UUID) (*entity.TrackedPayout, error) {
	return s.repo.FindByID(ctx, withdrawalID)
}

func (s *payoutService) incTx(status string) {
	if s.txTotal != nil {
		s.txTotal.WithLabelValues(status).Inc()
	}
}

func (s *payoutService) observeRPC(method string, started time.Time, err error) {
	if s.rpcDuration != nil {
		s.rpcDuration.WithLabelValues(method).Observe(time.Since(started).Seconds())
	}
	if s.rpcTotal != nil {
		status := "ok"
		if err != nil {
			status = "error"
		}
		s.rpcTotal.WithLabelValues(method, status).Inc()
	}
}

func (s *payoutService) GetHotWalletBalance(ctx context.Context) (map[string]interface{}, error) {
	nativeGas, usdt, err := s.chain.GetHotWalletBalance(ctx)
	if err != nil {
		return nil, err
	}
	active, err := s.repo.CountActive(ctx)
	if err != nil {
		return nil, fmt.Errorf("count active payouts: %w", err)
	}
	return map[string]interface{}{
		"network":        "BNB Smart Chain (BEP-20)",
		"native_gas_bnb": nativeGas.String(),
		"token_usdt":     usdt.String(),
		"tracked_count":  active,
	}, nil
}
