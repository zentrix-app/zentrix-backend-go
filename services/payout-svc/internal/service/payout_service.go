package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rpc"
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
	reasonMismatch        = "payout request does not match the recorded withdrawal"
	reasonSignFailed      = "failed to sign payout transaction"
	reasonExpired         = "payout transaction was not mined before its deadline"
	reasonPaidElsewhere   = "the vault has paid this withdrawal, but the tracked transaction does not show it"
	reasonOtherChain      = "the payout was signed for another chain, so this server cannot check it"
	reasonVaultUnknown    = "the payout reverted, but the vault it was signed for is not recorded"
	reasonInvalidScale    = "withdrawal amount has more than 6 decimal places"
	reasonAboveMax        = "withdrawal amount exceeds the per-payout limit"
	// amountScale is the ledger precision (NUMERIC(_,6)); on-chain amounts must match it exactly.
	amountScale = 6
	// staleSigning must exceed the worker's per-message timeout so an in-flight broadcast is never taken over.
	staleSigning = 5 * time.Minute
	// defaultReceiptTimeout bounds one RPC so a hanging hash cannot stall the whole poll cycle.
	defaultReceiptTimeout = 5 * time.Second
	// maxLegacyDeadline is the longest deadline any release signed for a vault payout; it applies to rows without a recorded one.
	// Direct token transfers of older releases had no deadline: only their hash and the hot wallet's nonce settle those.
	maxLegacyDeadline = 7 * 24 * time.Hour
	// settleTimeout bounds the broadcast, and again the write after it: both must run even if the message ctx expired.
	settleTimeout = 10 * time.Second
)

type PayoutService interface {
	ProcessWithdrawalRequest(ctx context.Context, req *entity.WithdrawalRequestEvent) error
	CheckPendingConfirmations(ctx context.Context)
	// ProcessQueue signs, keeps waiting or refunds the queued payouts that are due.
	ProcessQueue(ctx context.Context)
	CountActive(ctx context.Context) (int, error)
	GetPayoutStatus(ctx context.Context, withdrawalID uuid.UUID) (*entity.TrackedPayout, error)
	GetHotWalletBalance(ctx context.Context) (map[string]interface{}, error)
	// CheckRefund tells whether a withdrawal in review may be refunded: only when its transfer is proven unpaid for good.
	CheckRefund(ctx context.Context, withdrawalID uuid.UUID) (contracts.ChainCheck, error)
	// CheckPayment tells whether txHash paid this withdrawal. For both checks contracts.ErrChainRead means the chain could not be read; any other error is a failure of our own.
	CheckPayment(ctx context.Context, withdrawalID uuid.UUID, txHash string) (contracts.ChainCheck, error)
	// ScreenAddress tells whether the sanctions oracle lists address; always false when no oracle is configured.
	ScreenAddress(ctx context.Context, address string) (bool, error)
	// VaultAvailable is the USDT the vault can still pay.
	VaultAvailable(ctx context.Context) (decimal.Decimal, error)
	// Ledger lists every payout signed at or after since, by the vault's payout id.
	Ledger(ctx context.Context, since time.Time) (entity.PayoutLedger, error)
}

// errNotPayable rolls back the claim of a request whose withdrawal is missing or no longer waiting for payment.
var errNotPayable = errors.New("withdrawal is not waiting for payment")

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
	return WithLimitsFunc(func() Limits { return l })
}

// WithLimitsFunc is WithLimits for limits that can change while the server runs.
func WithLimitsFunc(current func() Limits) Option {
	return func(s *payoutService) { s.limits = current }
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
		for _, st := range []string{"broadcast", "confirmed", "failed", "needs_review", "queued"} {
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
	limits                func() Limits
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
		limits:                func() Limits { return Limits{} },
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
	return retryLater(s.repo.WithSignerLock(ctx, func(ctx context.Context) error {
		return s.processWithdrawalRequest(ctx, req)
	}))
}

func (s *payoutService) processWithdrawalRequest(ctx context.Context, req *entity.WithdrawalRequestEvent) error {
	var signed *blockchain.SignedTx
	err := s.repo.WithinTransaction(ctx, func(ctx context.Context) error {
		now := s.now()
		claim := &entity.TrackedPayout{
			WithdrawalID:   req.WithdrawalID,
			TenantID:       req.TenantID,
			TenantUserID:   req.TenantUserID,
			RecipientEmail: req.RecipientEmail,
			ToAddress:      req.ToAddress,
			Amount:         req.Amount,
			Fee:            req.Fee,
			ReceiveAmount:  req.ReceiveAmount,
			UpdatedAt:      now,
			RequestID:      logger.RequestIDFromContext(ctx),
		}
		recorded, err := s.repo.FindWithdrawal(ctx, req.WithdrawalID)
		if err != nil && !errors.Is(err, repository.ErrWithdrawalNotFound) {
			return fmt.Errorf("read recorded withdrawal: %w", err)
		}
		if recorded != nil {
			// Track what was recorded, never what a forged request claims.
			claim.TenantID, claim.TenantUserID, claim.ToAddress = recorded.TenantID, recorded.TenantUserID, recorded.WalletAddress
			claim.Amount, claim.Fee, claim.ReceiveAmount = recorded.Amount, recorded.Fee, recorded.ReceiveAmount
		}
		p, err := s.repo.Claim(ctx, claim)
		if err != nil {
			return err
		}
		switch {
		case p.Status != entity.StatusSigning:
			return nil
		case p.TxHash != "":
			// A previous attempt stopped after signing; the transfer may be on chain.
			return s.markBroadcast(ctx, p, nil, now)
		case recorded == nil || recorded.Status != contracts.WithdrawalStatusPending:
			return errNotPayable
		case !recorded.Matches(req):
			s.logger.WithContext(ctx).Error("payout request differs from the recorded withdrawal", logger.String("withdrawal_id", req.WithdrawalID.String()))
			return s.needsReview(ctx, p, reasonMismatch, now)
		}

		signed, err = s.signOrQueue(ctx, p, recorded, now)
		return err
	})
	if errors.Is(err, errNotPayable) {
		s.logger.WithContext(ctx).Error("payout request dropped", logger.String("withdrawal_id", req.WithdrawalID.String()), logger.Error(err))
		return s.repo.WithinTransaction(ctx, func(ctx context.Context) error {
			return s.alertAdmins(ctx, &entity.TrackedPayout{WithdrawalID: req.WithdrawalID, TenantID: req.TenantID, TenantUserID: req.TenantUserID}, err.Error())
		})
	}
	if err != nil || signed == nil {
		return err
	}

	return s.broadcast(ctx, req.WithdrawalID, signed)
}

// sign records the signed transfer; the caller must commit before it broadcasts.
func (s *payoutService) sign(ctx context.Context, p *entity.TrackedPayout, w *entity.WithdrawalRecord, now time.Time) (*blockchain.SignedTx, error) {
	deadline := now.Add(s.payoutDeadline())
	tx, err := readChain(ctx, s, "sign_payout", func(ctx context.Context) (*blockchain.SignedTx, error) {
		return s.chain.SignPayout(ctx, blockchain.PayoutRequest{
			WithdrawalID: p.WithdrawalID,
			ToAddress:    w.WalletAddress,
			GrossAmount:  w.Amount,
			NetAmount:    w.ReceiveAmount,
			Fee:          w.Fee,
			Expiry:       big.NewInt(deadline.Unix()),
		})
	})
	if err != nil && !errors.Is(err, blockchain.ErrUnpayable) {
		return nil, err // nonce or gas price unavailable: nothing was signed, so a later try is safe
	}
	if err != nil {
		s.logger.WithContext(ctx).Error("sign payout failed", logger.String("withdrawal_id", p.WithdrawalID.String()), logger.Error(err))
		return nil, s.fail(ctx, p, nil, reasonSignFailed, now)
	}
	if err := s.repo.SetSigned(ctx, p.WithdrawalID, entity.SignedTransfer{
		TxHash: tx.Hash, ExpiresAt: deadline, VaultAddress: tx.Vault.Address.Hex(), ChainID: tx.Vault.ChainID,
	}, now); err != nil {
		return nil, err
	}
	return tx, nil
}

// broadcast sends a transfer whose hash is committed. A shutdown must not cancel it: an unsent hash is only refunded after its deadline.
func (s *payoutService) broadcast(ctx context.Context, withdrawalID uuid.UUID, signed *blockchain.SignedTx) error {
	ctx = context.WithoutCancel(ctx)
	bStart := time.Now()
	bctx, cancelBroadcast := context.WithTimeout(ctx, settleTimeout)
	defer cancelBroadcast()
	berr := s.chain.Broadcast(bctx, signed)
	s.observeRPC("broadcast", bStart, berr)
	settleCtx, cancel := context.WithTimeout(ctx, settleTimeout)
	defer cancel()
	return s.repo.WithinTransaction(settleCtx, func(ctx context.Context) error {
		p, err := s.repo.Lock(ctx, withdrawalID)
		if err != nil {
			return err
		}
		if p.Status != entity.StatusSigning {
			return nil
		}
		if berr != nil {
			// Even a "rejected" transaction may be relayed by another node: track the hash until it is mined or expired.
			s.logger.WithContext(ctx).Warn("broadcast outcome unknown, tracking tx hash",
				logger.String("withdrawal_id", p.WithdrawalID.String()), logger.String("tx_hash", p.TxHash), logger.Error(berr))
		}
		return s.markBroadcast(ctx, p, sendError(berr), s.now())
	})
}

// rejectReason returns why the vault can never pay this withdrawal ("" if it can).
func (s *payoutService) rejectReason(w *entity.WithdrawalRecord) string {
	for _, d := range []decimal.Decimal{w.Amount, w.Fee, w.ReceiveAmount} {
		if !d.Equal(d.Truncate(amountScale)) {
			return reasonInvalidScale
		}
	}
	limits := s.limits()
	// An amount above the whole daily limit would wait in the queue for nothing.
	for _, limit := range []decimal.Decimal{limits.MaxPerPayout, limits.Daily} {
		if limit.IsPositive() && w.Amount.GreaterThan(limit) {
			return fmt.Sprintf("%s (%s USDT)", reasonAboveMax, limit.StringFixed(amountScale))
		}
	}
	return ""
}

// sendError names why a broadcast failed, nil when it did not. The error itself may hold the RPC URL with its key.
func sendError(err error) *string {
	if err == nil {
		return nil
	}
	var answer rpc.Error
	code := entity.SendUnknown
	switch {
	case strings.Contains(strings.ToLower(err.Error()), "insufficient funds"):
		code = entity.SendNoGas
	case errors.As(err, &answer):
		code = entity.SendRejected
	}
	return &code
}

func (s *payoutService) markBroadcast(ctx context.Context, p *entity.TrackedPayout, sendErr *string, now time.Time) error {
	if err := s.repo.Transition(ctx, p.WithdrawalID, repository.Transition{
		From: []string{entity.StatusSigning}, Status: contracts.WithdrawalStatusBroadcast, BroadcastAt: &now, SendError: sendErr, At: now,
	}); err != nil {
		return err
	}
	s.incTx("broadcast")
	return s.emitStatus(ctx, p.WithdrawalID, contracts.WithdrawalStatusBroadcast, &p.TxHash, nil, nil)
}

func (s *payoutService) fail(ctx context.Context, p *entity.TrackedPayout, block *int64, reason string, now time.Time) error {
	if err := s.repo.Transition(ctx, p.WithdrawalID, repository.Transition{
		From: []string{p.Status}, Status: contracts.WithdrawalStatusFailed, ConfirmedBlock: block, FailureReason: &reason, At: now,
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
			s.logger.WithContext(ctx).Error("check pending payout failed", logger.Error(err))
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
		ctx = logger.ContextWithRequestID(ctx, p.RequestID)
		// Never write updated_at <= cycleStart, or a wall-clock step back would re-pick the row forever.
		now := s.now()
		if !now.After(cycleStart) {
			now = cycleStart.Add(time.Millisecond)
		}
		if p.Status == entity.StatusSigning {
			return s.markBroadcast(ctx, p, nil, now)
		}

		if s.otherChain(p) {
			return s.needsReview(ctx, p, reasonOtherChain, now)
		}

		// The receipt wins over the timeout: a mined transfer is final however late we look.
		r, rerr := s.getReceipt(ctx, p.TxHash)
		if rerr == nil && r.Found {
			if r.CurrentBlock-r.BlockNumber < s.requiredConfirmations {
				// Mined but still confirming: wait for depth, never hand it to review.
				return s.repo.Touch(ctx, p.WithdrawalID, now)
			}
			if r.Success {
				return s.confirm(ctx, p, r.BlockNumber, now)
			}
		}
		if rerr != nil {
			s.logger.WithContext(ctx).Warn("get payout receipt failed", logger.String("tx_hash", p.TxHash), logger.Error(rerr))
		}
		reverted := rerr == nil && r.Found
		timedOut := now.Sub(p.BroadcastAt) > s.timeout
		vault, known := s.vaultOf(p)
		if reverted && !known {
			return s.needsReview(ctx, p, reasonVaultUnknown, now)
		}
		if known && (reverted || now.After(s.deadline(p))) {
			// A missing receipt may only be pruned, so the vault itself must say that it never paid.
			paid, asOf, err := s.vaultPaid(ctx, vault, p.WithdrawalID)
			switch {
			case err != nil:
				s.logger.WithContext(ctx).Warn("read vault payment state failed", logger.String("withdrawal_id", p.WithdrawalID.String()), logger.Error(err))
			case paid && timedOut:
				return s.needsReview(ctx, p, reasonPaidElsewhere, now)
			case paid:
			case reverted:
				block := r.BlockNumber
				return s.fail(ctx, p, &block, reasonTxReverted, now)
			case rerr == nil && asOf.After(s.deadline(p)):
				return s.fail(ctx, p, nil, reasonExpired, now)
			}
		}
		if timedOut {
			return s.needsReview(ctx, p, reasonTimeoutExceeded, now)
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
		s.logger.WithContext(ctx).Warn("payout confirmed without recipient email, receipt not sent", logger.String("withdrawal_id", p.WithdrawalID.String()))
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

// payoutDeadline is half the confirmation timeout, so an unmined payout is settled before it would need review.
func (s *payoutService) payoutDeadline() time.Duration {
	return s.timeout / 2
}

func (s *payoutService) needsReview(ctx context.Context, p *entity.TrackedPayout, reason string, now time.Time) error {
	if err := s.repo.Transition(ctx, p.WithdrawalID, repository.Transition{
		From: []string{p.Status}, Status: contracts.WithdrawalStatusNeedsReview, FailureReason: &reason, At: now,
	}); err != nil {
		return err
	}
	s.incTx("needs_review")
	var txHash *string
	if p.TxHash != "" {
		txHash = &p.TxHash
	}
	if err := s.emitStatus(ctx, p.WithdrawalID, contracts.WithdrawalStatusNeedsReview, txHash, nil, &reason); err != nil {
		return err
	}
	return s.alertAdmins(ctx, p, reason)
}

func (s *payoutService) alertAdmins(ctx context.Context, p *entity.TrackedPayout, reason string) error {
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

// deadline is when the vault starts refusing the payout; without a recorded one, assume the longest.
func (s *payoutService) deadline(p *entity.TrackedPayout) time.Time {
	if p.ExpiresAt != nil {
		return *p.ExpiresAt
	}
	return p.BroadcastAt.Add(max(maxLegacyDeadline, s.timeout))
}

// getReceipt gives the read its own budget, so a hanging node leaves time for the checks after it.
func (s *payoutService) getReceipt(ctx context.Context, txHash string) (blockchain.Receipt, error) {
	return readChain(ctx, s, "get_receipt", func(ctx context.Context) (blockchain.Receipt, error) { return s.chain.GetReceipt(ctx, txHash) })
}

// otherChain reports a payout signed for a chain this server does not read.
func (s *payoutService) otherChain(p *entity.TrackedPayout) bool {
	return p.ChainID != 0 && p.ChainID != s.chain.Vault().ChainID
}

// vaultOf is the vault that can answer for this payout; false when it is not recorded or on another chain.
func (s *payoutService) vaultOf(p *entity.TrackedPayout) (blockchain.Vault, bool) {
	if p.TxHash == "" {
		return s.chain.Vault(), true // nothing was signed, so no other vault can have paid
	}
	if p.ChainID == 0 || p.VaultAddress == "" || s.otherChain(p) {
		return blockchain.Vault{}, false
	}
	return blockchain.Vault{ChainID: p.ChainID, Address: common.HexToAddress(p.VaultAddress)}, true
}

func (s *payoutService) vaultPaid(ctx context.Context, vault blockchain.Vault, id uuid.UUID) (bool, time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, s.receiptTimeout)
	defer cancel()
	started := time.Now()
	paid, asOf, err := s.chain.VaultPaid(ctx, vault, id, s.requiredConfirmations)
	s.observeRPC("vault_paid", started, err)
	if err != nil {
		return false, asOf, fmt.Errorf("%w: %w", contracts.ErrChainRead, err)
	}
	return paid, asOf, nil
}

var checkCanLand = contracts.ChainCheck{Code: contracts.ChainTransferCanLand, Reason: "the transfer can still land, wait until its deadline has passed"}

var checkVaultUnverifiable = contracts.ChainCheck{
	Code:        contracts.ChainVaultUnverifiable,
	Reason:      "the vault this payout was signed for is not recorded or is on another chain, check it on a block explorer",
	Overridable: true,
}

func refuse(code, reason string, overridable bool) contracts.ChainCheck {
	return contracts.ChainCheck{Code: code, Reason: reason, Overridable: overridable}
}

// canLand uses only our own records, so it also holds while the chain is unreadable.
func (s *payoutService) canLand(p *entity.TrackedPayout) bool {
	switch p.Status {
	case entity.StatusQueued, entity.StatusSigning, contracts.WithdrawalStatusBroadcast:
		return true
	case contracts.WithdrawalStatusNeedsReview:
		return p.TxHash != "" && !s.now().After(s.deadline(p))
	}
	return false
}

func (s *payoutService) CheckRefund(ctx context.Context, withdrawalID uuid.UUID) (contracts.ChainCheck, error) {
	paidOnChain := refuse(contracts.ChainTransferPaid, "the transfer succeeded on chain", false)
	p, err := s.repo.FindByID(ctx, withdrawalID)
	if errors.Is(err, repository.ErrPayoutNotFound) {
		return refuse(contracts.ChainNoPayoutRecord, "payout has no record of this withdrawal, so its transfer cannot be checked", true), nil
	}
	if err != nil {
		return contracts.ChainCheck{}, err
	}
	if p.Status == contracts.WithdrawalStatusConfirmed {
		return paidOnChain, nil
	}

	canLand, reverted := s.canLand(p), false
	if p.TxHash != "" && !s.otherChain(p) {
		r, err := s.getReceipt(ctx, p.TxHash)
		if err == nil && r.Found && r.Success {
			return paidOnChain, nil
		}
		reverted = err == nil && r.Found && r.CurrentBlock-r.BlockNumber >= s.requiredConfirmations
	}
	if canLand && !reverted {
		return checkCanLand, nil
	}
	vault, known := s.vaultOf(p)
	if !known && s.otherChain(p) {
		return checkVaultUnverifiable, nil
	}
	if !known {
		return s.askConfiguredVault(ctx, withdrawalID), nil
	}
	// The vault's own record decides; a missing or unreadable receipt proves nothing.
	paid, asOf, err := s.vaultPaid(ctx, vault, withdrawalID)
	switch {
	case err != nil:
		return contracts.ChainCheck{}, err
	case paid:
		return paidOnChain, nil
	case p.TxHash != "" && !reverted && !asOf.After(s.deadline(p)):
		return checkCanLand, nil
	}
	return contracts.ChainCheck{}, nil
}

// askConfiguredVault judges a payout whose vault is not recorded: only "paid" is conclusive, as the payout id derives from the withdrawal.
func (s *payoutService) askConfiguredVault(ctx context.Context, withdrawalID uuid.UUID) contracts.ChainCheck {
	check := checkVaultUnverifiable
	paid, _, err := s.vaultPaid(ctx, s.chain.Vault(), withdrawalID)
	if err != nil {
		check.Reason += "; the configured vault could not be read"
		return check
	}
	check.VaultPaid = &paid
	if paid {
		check.Code, check.Reason, check.Overridable = contracts.ChainTransferPaid, "the configured vault says that this withdrawal is paid", false
		return check
	}
	check.Reason += "; the configured vault says not paid, which proves nothing about another vault or a direct token transfer"
	return check
}

func (s *payoutService) CheckPayment(ctx context.Context, withdrawalID uuid.UUID, txHash string) (contracts.ChainCheck, error) {
	p, err := s.repo.FindByID(ctx, withdrawalID)
	if err != nil && !errors.Is(err, repository.ErrPayoutNotFound) {
		return contracts.ChainCheck{}, err
	}
	w, err := s.repo.FindWithdrawal(ctx, withdrawalID)
	if err != nil {
		return contracts.ChainCheck{}, err
	}
	canLand := p != nil && s.canLand(p)

	check, err := s.checkPayment(ctx, p, w, withdrawalID, txHash)
	switch {
	case err == nil && !check.Overridable:
		return check, nil
	case canLand:
		// Our own transfer may still pay, so an override now could confirm on top of a later payment.
		return checkCanLand, nil
	case p == nil:
		return check, err
	case err == nil && s.otherChain(p):
		return checkVaultUnverifiable, nil
	}
	// Whoever overrides should know what the vault itself says.
	if vault, known := s.vaultOf(p); known {
		if paid, _, verr := s.vaultPaid(ctx, vault, withdrawalID); verr == nil {
			check.VaultPaid = &paid
			if err == nil && paid {
				check.Reason += "; the vault says that this withdrawal is paid"
			} else if err == nil {
				check.Reason += "; the vault says that this withdrawal is not paid"
			}
		}
	}
	return check, err
}

// checkPayment judges txHash alone; p is nil when payout has no record of the withdrawal.
func (s *payoutService) checkPayment(ctx context.Context, p *entity.TrackedPayout, w *entity.WithdrawalRecord, withdrawalID uuid.UUID, txHash string) (contracts.ChainCheck, error) {
	r, err := s.getReceipt(ctx, txHash)
	if err != nil {
		return contracts.ChainCheck{}, err
	}
	// Only our vaults prove a payment: the current one, the one it was signed for, or whatever our own transaction called.
	ours := func(v blockchain.Vault) bool {
		if v == s.chain.Vault() {
			return true
		}
		if p == nil || p.TxHash == "" {
			return false
		}
		signed, known := s.vaultOf(p)
		return known && v == signed || strings.EqualFold(p.TxHash, txHash)
	}
	// A vault pays a payout id once, so a transaction that paid another withdrawal never matches.
	paid := slices.ContainsFunc(r.Payouts, func(e blockchain.PaidOut) bool {
		return ours(e.Vault) && e.PayoutID == blockchain.PayoutID(withdrawalID) && strings.EqualFold(e.Recipient.Hex(), w.WalletAddress) &&
			e.GrossAmount.Equal(w.Amount) && e.NetAmount.Equal(w.ReceiveAmount)
	})
	switch {
	case !r.Found:
		return refuse(contracts.ChainTransactionNotFound, "the transaction is not on chain", true), nil
	case !r.Success:
		return refuse(contracts.ChainTransactionFailed, "the transaction failed on chain", false), nil
	case !paid:
		return refuse(contracts.ChainPaymentMismatch, "the transaction did not pay this withdrawal from the vault", true), nil
	case r.CurrentBlock-r.BlockNumber < s.requiredConfirmations:
		return refuse(contracts.ChainTransactionNotFinal, "the transaction is not final yet, try again in a minute", false), nil
	}
	return contracts.ChainCheck{Block: r.BlockNumber}, nil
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
