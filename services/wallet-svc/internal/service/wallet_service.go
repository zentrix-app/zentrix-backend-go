package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

var (
	ErrInvalidWithdrawalAmount = errors.New("withdrawal amount must be at least 10 USDT")
	ErrWithdrawalPrecision     = errors.New("withdrawal amount must have at most 6 decimal places")
	ErrWithdrawalAboveMax      = errors.New("withdrawal amount exceeds the per-withdrawal limit")
	ErrIdempotencyKeyConflict  = errors.New("idempotency key already used by another request")
	ErrPayoutWalletNotActive   = errors.New("payout wallet not found, not owned by user, or not verified")
)

// DefaultMaxWithdrawal matches the deployed vault's maxPayoutAmount (zentrix-contract/docs/testnet.md).
var DefaultMaxWithdrawal = decimal.NewFromInt(1000)

// withdrawalAmountDecimalPlaces is the ledger precision (NUMERIC(_,6)).
const withdrawalAmountDecimalPlaces int32 = 6

var (
	// NEEDS_REVIEW is settled by an admin after a manual on-chain check (user-spec §6).
	settleableWithdrawalStatuses = []string{entity.WithdrawalStatusPending, entity.WithdrawalStatusBroadcast, entity.WithdrawalStatusNeedsReview}
	reviewableWithdrawalStatuses = []string{entity.WithdrawalStatusPending, entity.WithdrawalStatusBroadcast}
	// Admins settle only after payout-svc gave up (user-spec §6); earlier, the transfer may still happen.
	adminSettleableWithdrawalStatuses = []string{entity.WithdrawalStatusNeedsReview}
)

type RequestWithdrawalCommand struct {
	TenantID       uuid.UUID
	TenantUserID   uuid.UUID
	UserWalletID   uuid.UUID
	Amount         decimal.Decimal
	IdempotencyKey string
	WalletAddress  string
}

type WalletService interface {
	GetWallet(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.WalletAccount, error)
	ListWithdrawals(ctx context.Context, tenantID, tenantUserID uuid.UUID, limit, offset int) ([]entity.Withdrawal, int64, error)
	RequestWithdrawal(ctx context.Context, cmd RequestWithdrawalCommand) (*entity.Withdrawal, error)
	ConfirmWithdrawal(ctx context.Context, withdrawalID uuid.UUID, blockNumber int64, txHash string) (*entity.Withdrawal, error)
	FailWithdrawal(ctx context.Context, withdrawalID uuid.UUID, reason string) (*entity.Withdrawal, error)
	BroadcastWithdrawal(ctx context.Context, withdrawalID uuid.UUID, txHash *string) error
	MarkWithdrawalNeedsReview(ctx context.Context, withdrawalID uuid.UUID, reason string) error
	// AdminConfirmWithdrawal / AdminFailWithdrawal settle manually and record the admin in reviewed_by.
	AdminConfirmWithdrawal(ctx context.Context, withdrawalID uuid.UUID, blockNumber int64, txHash string, adminID uuid.UUID) (*entity.Withdrawal, error)
	AdminFailWithdrawal(ctx context.Context, withdrawalID uuid.UUID, reason string, adminID uuid.UUID) (*entity.Withdrawal, error)
}

// WalletOption configures optional wallet service behaviour.
type WalletOption func(*walletService)

// WithMaxWithdrawal sets the per-withdrawal cap; it must not exceed the vault's maxPayoutAmount.
func WithMaxWithdrawal(max decimal.Decimal) WalletOption {
	return func(s *walletService) {
		if max.IsPositive() {
			s.maxWithdrawal = max
		}
	}
}

// WithWalletMetrics attaches Prometheus collectors to WalletService.
func WithWalletMetrics(m *telemetry.Metrics) WalletOption {
	return func(s *walletService) {
		if m == nil {
			return
		}
		s.withdrawalsTotal = m.GetOrCreateCounterVec(prometheus.CounterOpts{
			Name: "zentrix_wallet_withdrawals_total",
			Help: "Total withdrawal lifecycle transitions partitioned by status.",
		}, []string{"status"})
		s.withdrawalsAmount = m.GetOrCreateCounterVec(prometheus.CounterOpts{
			Name: "zentrix_wallet_withdrawals_amount_total",
			Help: "Total USDT withdrawal amount partitioned by status.",
		}, []string{"status"})
		for _, st := range []string{"requested", "completed", "failed"} {
			s.withdrawalsTotal.WithLabelValues(st)
			s.withdrawalsAmount.WithLabelValues(st)
		}
	}
}

type walletService struct {
	maxWithdrawal  decimal.Decimal
	txManager      repository.TransactionManager
	walletRepo     repository.WalletRepository
	withdrawalRepo repository.WithdrawalRepository
	userWalletRepo repository.UserWalletRepository
	tenantUserRepo repository.TenantUserRepository
	userRepo       repository.UserRepository
	publisher      messaging.Publisher
	outboxRepo     database.OutboxRepository

	withdrawalsTotal  *prometheus.CounterVec
	withdrawalsAmount *prometheus.CounterVec
}

func NewWalletService(
	txManager repository.TransactionManager,
	walletRepo repository.WalletRepository,
	withdrawalRepo repository.WithdrawalRepository,
	userWalletRepo repository.UserWalletRepository,
	tenantUserRepo repository.TenantUserRepository,
	userRepo repository.UserRepository,
	publisher messaging.Publisher,
	outboxRepo database.OutboxRepository,
	opts ...WalletOption,
) WalletService {
	s := &walletService{
		maxWithdrawal:  DefaultMaxWithdrawal,
		txManager:      txManager,
		walletRepo:     walletRepo,
		withdrawalRepo: withdrawalRepo,
		userWalletRepo: userWalletRepo,
		tenantUserRepo: tenantUserRepo,
		userRepo:       userRepo,
		publisher:      publisher,
		outboxRepo:     outboxRepo,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func (s *walletService) GetWallet(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.WalletAccount, error) {
	return s.walletRepo.GetOrCreate(ctx, tenantID, tenantUserID, contracts.CurrencyUSD)
}

func (s *walletService) ListWithdrawals(ctx context.Context, tenantID, tenantUserID uuid.UUID, limit, offset int) ([]entity.Withdrawal, int64, error) {
	items, err := s.withdrawalRepo.ListByTenantUserID(ctx, tenantID, tenantUserID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	total, err := s.withdrawalRepo.CountByTenantUserID(ctx, tenantID, tenantUserID)
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (s *walletService) RequestWithdrawal(ctx context.Context, cmd RequestWithdrawalCommand) (*entity.Withdrawal, error) {
	if cmd.Amount.LessThan(entity.DefaultMinWithdrawal) {
		return nil, ErrInvalidWithdrawalAmount
	}
	// The ledger stores 6 dp; more precision would make the chain pay a different amount than debited.
	if !cmd.Amount.Equal(cmd.Amount.Truncate(withdrawalAmountDecimalPlaces)) {
		return nil, ErrWithdrawalPrecision
	}
	// The vault reverts any payout above its maxPayoutAmount, so refuse it before holding funds.
	if cmd.Amount.GreaterThan(s.maxWithdrawal) {
		return nil, fmt.Errorf("%w of %s USDT", ErrWithdrawalAboveMax, s.maxWithdrawal.String())
	}
	if cmd.IdempotencyKey == "" {
		return nil, errors.New("idempotency key is required")
	}

	var withdrawal *entity.Withdrawal
	created := false

	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		// Lock order: tenant user -> wallet account (held until commit).
		if err := s.userWalletRepo.LockByTenantUser(txCtx, cmd.TenantID, cmd.TenantUserID); err != nil {
			return err
		}
		wallet, err := s.walletRepo.GetOrCreateForUpdate(txCtx, cmd.TenantID, cmd.TenantUserID, contracts.CurrencyUSD)
		if err != nil {
			return err
		}

		existing, err := s.withdrawalRepo.FindByIdempotencyKey(txCtx, cmd.TenantID, cmd.IdempotencyKey)
		if err != nil {
			return err
		}
		if existing != nil {
			if existing.TenantUserID != cmd.TenantUserID || existing.UserWalletID != cmd.UserWalletID || !existing.Amount.Equal(cmd.Amount) {
				return ErrIdempotencyKeyConflict
			}
			withdrawal = existing
			return nil
		}

		payout, err := s.userWalletRepo.FindByID(txCtx, cmd.UserWalletID)
		if errors.Is(err, repository.ErrWalletNotFound) {
			return ErrPayoutWalletNotActive
		}
		if err != nil {
			return err
		}
		if payout.TenantID != cmd.TenantID || payout.TenantUserID != cmd.TenantUserID || payout.Status != entity.UserWalletStatusActive {
			return ErrPayoutWalletNotActive
		}
		if cmd.WalletAddress != "" && !strings.EqualFold(cmd.WalletAddress, payout.WalletAddress) {
			return ErrPayoutWalletNotActive
		}

		if wallet.Status == entity.WalletStatusFrozen {
			return repository.ErrWalletFrozen
		}

		if wallet.AvailableBalance.IsNegative() {
			return repository.ErrNegativeBalanceBlock
		}

		if wallet.AvailableBalance.LessThan(cmd.Amount) {
			return repository.ErrInsufficientBalance
		}

		fee := entity.DefaultWithdrawalFee
		receiveAmount := cmd.Amount.Sub(fee)
		if !receiveAmount.IsPositive() {
			return fmt.Errorf("receive amount must be positive after %s USDT fee", fee)
		}

		updatedWallet, err := s.walletRepo.AdjustBalances(
			txCtx,
			wallet.ID,
			cmd.Amount.Neg(),
			cmd.Amount,
			decimal.Zero,
		)
		if err != nil {
			return err
		}

		withdrawal = &entity.Withdrawal{
			ID:              uuid.New(),
			TenantID:        cmd.TenantID,
			TenantUserID:    cmd.TenantUserID,
			WalletAccountID: wallet.ID,
			UserWalletID:    cmd.UserWalletID,
			Amount:          cmd.Amount,
			Fee:             fee,
			ReceiveAmount:   receiveAmount,
			Network:         entity.NetworkBEP20,
			WalletAddress:   payout.WalletAddress,
			Status:          entity.WithdrawalStatusPending,
			IdempotencyKey:  cmd.IdempotencyKey,
			RequestedAt:     time.Now().UTC(),
		}
		if err := s.withdrawalRepo.Create(txCtx, withdrawal); err != nil {
			if database.IsUniqueViolation(err) {
				return ErrIdempotencyKeyConflict
			}
			return err
		}
		created = true

		ledger := &entity.WalletLedger{
			ID:              uuid.New(),
			TenantID:        cmd.TenantID,
			WalletAccountID: wallet.ID,
			Type:            entity.LedgerTypeWithdrawHold,
			Amount:          cmd.Amount,
			AvailableBefore: wallet.AvailableBalance,
			AvailableAfter:  updatedWallet.AvailableBalance,
			PendingBefore:   wallet.PendingBalance,
			PendingAfter:    updatedWallet.PendingBalance,
			ReferenceType:   entity.LedgerRefWithdrawal,
			ReferenceID:     withdrawal.ID,
			CreatedAt:       time.Now().UTC(),
		}
		if err := s.walletRepo.CreateLedger(txCtx, ledger); err != nil {
			return err
		}

		if s.outboxRepo != nil {
			var recipientEmail string
			if s.tenantUserRepo != nil && s.userRepo != nil {
				tu, errFind := s.tenantUserRepo.FindByID(txCtx, cmd.TenantUserID)
				if errFind == nil && tu != nil {
					u, errUser := s.userRepo.FindByID(txCtx, tu.UserID)
					if errUser == nil && u != nil {
						recipientEmail = u.Email
					}
				}
			}

			reqEvent, _ := json.Marshal(contracts.WithdrawalRequestEvent{
				WithdrawalID:   withdrawal.ID,
				TenantID:       withdrawal.TenantID,
				TenantUserID:   withdrawal.TenantUserID,
				RecipientEmail: recipientEmail,
				ToAddress:      withdrawal.WalletAddress,
				Amount:         withdrawal.Amount,
				Fee:            withdrawal.Fee,
				ReceiveAmount:  withdrawal.ReceiveAmount,
				Network:        withdrawal.Network,
				IdempotencyKey: withdrawal.IdempotencyKey,
			})

			outboxMsg := &database.OutboxMessage{
				ID:        uuid.New(),
				Service:   contracts.ServiceWallet,
				Topic:     contracts.TopicWithdrawalsRequested,
				Key:       withdrawal.TenantUserID.String(),
				Payload:   reqEvent,
				Status:    database.OutboxStatusPending,
				CreatedAt: time.Now().UTC(),
			}
			if err := s.outboxRepo.Save(txCtx, nil, outboxMsg); err != nil {
				return fmt.Errorf("failed to save withdrawal outbox message: %w", err)
			}
		}

		return nil
	})

	// Fallback direct publishing only if outbox is not configured (e.g. mock test environment)
	if err == nil && created && s.outboxRepo == nil && s.publisher != nil {
		var recipientEmail string
		if s.tenantUserRepo != nil && s.userRepo != nil {
			tu, errFind := s.tenantUserRepo.FindByID(ctx, cmd.TenantUserID)
			if errFind == nil && tu != nil {
				u, errUser := s.userRepo.FindByID(ctx, tu.UserID)
				if errUser == nil && u != nil {
					recipientEmail = u.Email
				}
			}
		}

		reqEvent, _ := json.Marshal(contracts.WithdrawalRequestEvent{
			WithdrawalID:   withdrawal.ID,
			TenantID:       withdrawal.TenantID,
			TenantUserID:   withdrawal.TenantUserID,
			RecipientEmail: recipientEmail,
			ToAddress:      withdrawal.WalletAddress,
			Amount:         withdrawal.Amount,
			Fee:            withdrawal.Fee,
			ReceiveAmount:  withdrawal.ReceiveAmount,
			Network:        withdrawal.Network,
			IdempotencyKey: withdrawal.IdempotencyKey,
		})
		_ = s.publisher.Publish(ctx, contracts.TopicWithdrawalsRequested, withdrawal.TenantUserID.String(), reqEvent)
	}

	if err != nil {
		return nil, err
	}
	if created {
		s.recordWithdrawal("requested", withdrawal.Amount)
	}
	return withdrawal, nil
}

func (s *walletService) ConfirmWithdrawal(ctx context.Context, withdrawalID uuid.UUID, blockNumber int64, txHash string) (*entity.Withdrawal, error) {
	return s.settleWithdrawal(ctx, withdrawalID, withdrawalSettlement{
		verb:        "confirm",
		target:      entity.WithdrawalStatusConfirmed,
		ledgerType:  entity.LedgerTypeWithdrawSuccess,
		txHash:      &txHash,
		blockNumber: &blockNumber,
	})
}

func (s *walletService) FailWithdrawal(ctx context.Context, withdrawalID uuid.UUID, reason string) (*entity.Withdrawal, error) {
	return s.settleWithdrawal(ctx, withdrawalID, withdrawalSettlement{
		verb:       "fail",
		target:     entity.WithdrawalStatusFailed,
		ledgerType: entity.LedgerTypeWithdrawRefund,
		refund:     true,
		reason:     &reason,
	})
}

func (s *walletService) AdminConfirmWithdrawal(ctx context.Context, withdrawalID uuid.UUID, blockNumber int64, txHash string, adminID uuid.UUID) (*entity.Withdrawal, error) {
	return s.settleWithdrawal(ctx, withdrawalID, withdrawalSettlement{
		verb:        "confirm",
		from:        adminSettleableWithdrawalStatuses,
		target:      entity.WithdrawalStatusConfirmed,
		ledgerType:  entity.LedgerTypeWithdrawSuccess,
		txHash:      &txHash,
		blockNumber: &blockNumber,
		reviewedBy:  &adminID,
	})
}

func (s *walletService) AdminFailWithdrawal(ctx context.Context, withdrawalID uuid.UUID, reason string, adminID uuid.UUID) (*entity.Withdrawal, error) {
	return s.settleWithdrawal(ctx, withdrawalID, withdrawalSettlement{
		verb:       "fail",
		from:       adminSettleableWithdrawalStatuses,
		target:     entity.WithdrawalStatusFailed,
		ledgerType: entity.LedgerTypeWithdrawRefund,
		refund:     true,
		reason:     &reason,
		reviewedBy: &adminID,
	})
}

// MarkWithdrawalNeedsReview hands an unresolved withdrawal to an admin. A late event for an
// already settled or reviewed withdrawal is ignored, so it can never overwrite a final state.
func (s *walletService) MarkWithdrawalNeedsReview(ctx context.Context, withdrawalID uuid.UUID, reason string) error {
	err := s.withdrawalRepo.TransitionStatus(ctx, withdrawalID, reviewableWithdrawalStatuses, repository.WithdrawalTransition{
		Status:        entity.WithdrawalStatusNeedsReview,
		FailureReason: &reason,
	})
	if errors.Is(err, repository.ErrWithdrawalStateConflict) {
		return nil
	}
	return err
}

// BroadcastWithdrawal records the broadcast of an on-chain transfer (payout-svc).
func (s *walletService) BroadcastWithdrawal(ctx context.Context, withdrawalID uuid.UUID, txHash *string) error {
	return s.withdrawalRepo.RecordBroadcast(ctx, withdrawalID, txHash, time.Now().UTC())
}

// ErrWithdrawalNotSettleable means the withdrawal is not in a state this caller may settle.
var ErrWithdrawalNotSettleable = errors.New("withdrawal cannot be settled in its current state")

type withdrawalSettlement struct {
	verb        string // used in error messages
	from        []string
	target      string
	ledgerType  string
	refund      bool // pending -> available instead of pending -> total withdrawn
	txHash      *string
	reason      *string
	blockNumber *int64
	reviewedBy  *uuid.UUID
}

// settleWithdrawal settles a held withdrawal exactly once: the row lock serializes
// concurrent confirm/fail calls and TransitionStatus guards the source state.
func (s *walletService) settleWithdrawal(ctx context.Context, withdrawalID uuid.UUID, st withdrawalSettlement) (*entity.Withdrawal, error) {
	var withdrawal *entity.Withdrawal

	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		w, err := s.withdrawalRepo.FindByIDForUpdate(txCtx, withdrawalID)
		if err != nil {
			return err
		}
		if w.Status == st.target {
			withdrawal = w
			return nil
		}
		from := st.from
		if from == nil {
			from = settleableWithdrawalStatuses
		}
		if !slices.Contains(from, w.Status) {
			return fmt.Errorf("%w: cannot %s withdrawal in %s state", ErrWithdrawalNotSettleable, st.verb, w.Status)
		}

		now := time.Now().UTC()
		confirmed := !st.refund
		if err := s.withdrawalRepo.TransitionStatus(txCtx, w.ID, from, repository.WithdrawalTransition{
			Status:             st.target,
			TxHash:             st.txHash,
			FailureReason:      st.reason,
			ClearFailureReason: confirmed,
			ConfirmedBlock:     st.blockNumber,
			CompletedAt:        &now,
			ReviewedBy:         st.reviewedBy,
		}); err != nil {
			return err
		}

		// Step 3 (confirm): Pending - W, TotalWithdrawn + W
		// Step 4 (fail):    Pending - W, Available + W (refund)
		availDelta, withDelta := decimal.Zero, w.Amount
		if st.refund {
			availDelta, withDelta = w.Amount, decimal.Zero
		}
		pendDelta := w.Amount.Neg()
		updatedWallet, err := s.walletRepo.AdjustBalances(txCtx, w.WalletAccountID, availDelta, pendDelta, withDelta)
		if err != nil {
			return err
		}

		w.Status = st.target
		if st.txHash != nil {
			w.TxHash = st.txHash
		}
		if st.reason != nil {
			w.FailureReason = st.reason
		}
		if confirmed {
			w.FailureReason = nil
		}
		if st.reviewedBy != nil {
			w.ReviewedBy = st.reviewedBy
		}
		if st.blockNumber != nil {
			w.ConfirmedBlock = st.blockNumber
		}
		w.CompletedAt = &now

		// Before-balances derive from the UPDATE result so interleaved credits can't skew them.
		ledger := &entity.WalletLedger{
			ID:              uuid.New(),
			TenantID:        w.TenantID,
			WalletAccountID: w.WalletAccountID,
			Type:            st.ledgerType,
			Amount:          w.Amount,
			AvailableBefore: updatedWallet.AvailableBalance.Sub(availDelta),
			AvailableAfter:  updatedWallet.AvailableBalance,
			PendingBefore:   updatedWallet.PendingBalance.Sub(pendDelta),
			PendingAfter:    updatedWallet.PendingBalance,
			ReferenceType:   entity.LedgerRefWithdrawal,
			ReferenceID:     w.ID,
			CreatedAt:       now,
		}
		withdrawal = w
		return s.walletRepo.CreateLedger(txCtx, ledger)
	})
	if err != nil {
		return nil, err
	}
	s.recordWithdrawal(strings.ToLower(st.target), withdrawal.Amount)
	return withdrawal, nil
}

func (s *walletService) recordWithdrawal(status string, amount decimal.Decimal) {
	if s.withdrawalsTotal != nil {
		s.withdrawalsTotal.WithLabelValues(status).Inc()
	}
	if s.withdrawalsAmount != nil {
		s.withdrawalsAmount.WithLabelValues(status).Add(amount.InexactFloat64())
	}
}
