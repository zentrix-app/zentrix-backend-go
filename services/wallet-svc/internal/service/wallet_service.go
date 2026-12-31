package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/featureflag"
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
	ErrWithdrawalsDisabled     = errors.New("withdrawals are temporarily disabled")
	ErrMemberSuspended         = errors.New("account is locked: the member, user or tenant is not active")
	ErrReservedIdempotencyKey  = errors.New("idempotency key prefix is reserved")
	ErrKYCRequired             = errors.New("an approved identity check is required to withdraw")
	ErrPayoutWalletCoolingDown = errors.New("payout wallet was added recently and cannot be used yet")
	ErrAboveOperatorLimit      = errors.New("withdrawal is above what an operator may approve, a super admin must approve it")
)

// DefaultOperatorApprovalMax is the largest withdrawal an operator may approve when no limit is configured.
var DefaultOperatorApprovalMax = decimal.NewFromInt(500)

// DefaultMaxWithdrawal is used when no limit is configured; WithPayoutLimit lowers it to what the vault pays.
var DefaultMaxWithdrawal = decimal.NewFromInt(1000)

// approvalWindow is how far back a user's withdrawals add up against the approval threshold.
const approvalWindow = 24 * time.Hour

const (
	adminAlertRecipient = "admin-alert-group"
	adminAlertSeverity  = "HIGH"
)

// withdrawalAmountDecimalPlaces is the ledger precision (NUMERIC(_,6)).
const withdrawalAmountDecimalPlaces int32 = 6

var (
	// PENDING_APPROVAL is absent on purpose: payout-svc never saw it, only approve or reject may move it.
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
	Source         string // empty means MANUAL
	// AdminID is set when an admin acts in the member's place, directly or through the auto-withdraw setting.
	AdminID *uuid.UUID
}

// WithdrawalLimits are the rules in force right now.
type WithdrawalLimits struct {
	MinAmount         decimal.Decimal `json:"min_amount"`
	MaxAmount         decimal.Decimal `json:"max_amount"`
	ApprovalThreshold decimal.Decimal `json:"approval_threshold"` // 0 = no manual approval
	Fee               decimal.Decimal `json:"fee"`
	// RequiredConfirmations is payout-svc's block depth; 0 (omitted) when it is not known here.
	RequiredConfirmations int64 `json:"required_confirmations,omitempty"`
	// OperatorApprovalMax is shown to admins only.
	OperatorApprovalMax decimal.Decimal `json:"-"`
}

type (
	// FlagFunc reports a feature flag for one tenant (featureflag.Enabled).
	FlagFunc func(ctx context.Context, key string, tenantID uuid.UUID) (bool, error)
	// AuditFunc writes one admin action on the transaction in ctx (adminaccess.Record).
	AuditFunc func(ctx context.Context, e adminaccess.Entry) error
)

type WalletService interface {
	WalletAdminService
	WithdrawalLimits() WithdrawalLimits
	// AutoApproveRemaining is how much the user can still withdraw without an admin; nil when approval is off.
	AutoApproveRemaining(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*decimal.Decimal, error)
	GetWallet(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.WalletAccount, error)
	ListWithdrawals(ctx context.Context, tenantID, tenantUserID uuid.UUID, limit, offset int) ([]entity.Withdrawal, int64, error)
	RequestWithdrawal(ctx context.Context, cmd RequestWithdrawalCommand) (*entity.Withdrawal, error)
	// CancelWithdrawal refunds the member's own withdrawal while no admin has approved it.
	CancelWithdrawal(ctx context.Context, withdrawalID, tenantID, tenantUserID uuid.UUID) (*entity.Withdrawal, error)
	ConfirmWithdrawal(ctx context.Context, withdrawalID uuid.UUID, blockNumber int64, txHash string) (*entity.Withdrawal, error)
	FailWithdrawal(ctx context.Context, withdrawalID uuid.UUID, reason string) (*entity.Withdrawal, error)
	BroadcastWithdrawal(ctx context.Context, withdrawalID uuid.UUID, txHash *string) error
	MarkWithdrawalNeedsReview(ctx context.Context, withdrawalID uuid.UUID, reason string) error
	// AdminConfirmWithdrawal / AdminFailWithdrawal settle manually and record the admin in reviewed_by.
	// AdminConfirmWithdrawal first asks payout-svc whether txHash paid this withdrawal; overrides work as for a refund.
	AdminConfirmWithdrawal(ctx context.Context, withdrawalID uuid.UUID, blockNumber int64, txHash string, adminID uuid.UUID, overrideChainCheck bool) (*entity.Withdrawal, error)
	// AdminFailWithdrawal first asks payout-svc whether the transfer can still land; an override passes only a refusal that allows it, or an unreadable chain.
	AdminFailWithdrawal(ctx context.Context, withdrawalID uuid.UUID, reason string, adminID uuid.UUID, overrideChainCheck bool) (*entity.Withdrawal, error)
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

// WithPayoutLimit lowers the cap to what payout-svc accepts right now, so nothing is held only to be refunded.
func WithPayoutLimit(current func() decimal.Decimal) WalletOption {
	return func(s *walletService) { s.payoutLimit = current }
}

// WithRequiredConfirmations reports the block depth payout-svc waits for before a withdrawal succeeds.
func WithRequiredConfirmations(blocks int64) WalletOption {
	return func(s *walletService) { s.requiredConfirmations = blocks }
}

// RefundCheckFunc tells whether a withdrawal may be refunded; an error means the chain could not be read.
type RefundCheckFunc func(ctx context.Context, withdrawalID uuid.UUID) (contracts.ChainCheck, error)

// WithRefundCheck lets payout-svc veto the refund of a withdrawal in review; without it no refund from review passes, not even with an override.
func WithRefundCheck(check RefundCheckFunc) WalletOption {
	return func(s *walletService) { s.refundCheck = check }
}

// PaymentCheckFunc tells whether txHash paid the withdrawal; an error means the chain could not be read.
type PaymentCheckFunc func(ctx context.Context, withdrawalID uuid.UUID, txHash string) (contracts.ChainCheck, error)

// WithPaymentCheck lets payout-svc verify a transaction before an admin confirms with it; without it no confirmation passes, not even with an override.
func WithPaymentCheck(check PaymentCheckFunc) WalletOption {
	return func(s *walletService) { s.paymentCheck = check }
}

// WithApprovalThreshold sends a withdrawal to an admin when it takes the user's approvalWindow total above this; zero disables manual approval.
func WithApprovalThreshold(threshold decimal.Decimal) WalletOption {
	return func(s *walletService) { s.approvalThreshold = threshold }
}

// WithOperatorApprovalMax caps what an operator may approve; a super admin has no cap.
func WithOperatorApprovalMax(max decimal.Decimal) WalletOption {
	return func(s *walletService) { s.operatorApprovalMax = max }
}

// WithFlags enforces feature flags; without it withdrawals are open and no identity check is asked for.
func WithFlags(flags FlagFunc) WalletOption {
	return func(s *walletService) { s.flags = flags }
}

// WithAudit records every admin action in the same transaction as the change.
func WithAudit(audit AuditFunc) WalletOption {
	return func(s *walletService) { s.audit = audit }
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
		for _, st := range []string{"requested", "approved", "completed", "failed"} {
			s.withdrawalsTotal.WithLabelValues(st)
			s.withdrawalsAmount.WithLabelValues(st)
		}
	}
}

type walletService struct {
	maxWithdrawal         decimal.Decimal
	payoutLimit           func() decimal.Decimal
	requiredConfirmations int64
	refundCheck           RefundCheckFunc
	paymentCheck          PaymentCheckFunc
	approvalThreshold     decimal.Decimal
	flags                 FlagFunc
	audit                 AuditFunc
	notifier              *Notifier

	operatorApprovalMax decimal.Decimal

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
		notifier:       NewNotifier(outboxRepo),

		operatorApprovalMax: DefaultOperatorApprovalMax,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func (s *walletService) WithdrawalLimits() WithdrawalLimits {
	maxAmount := s.maxWithdrawal
	if s.payoutLimit != nil {
		maxAmount = decimal.Min(maxAmount, s.payoutLimit())
	}
	maxAmount = maxAmount.Truncate(withdrawalAmountDecimalPlaces)
	return WithdrawalLimits{
		MinAmount:         entity.DefaultMinWithdrawal,
		MaxAmount:         maxAmount,
		ApprovalThreshold: s.approvalThreshold,
		Fee:               entity.DefaultWithdrawalFee,

		RequiredConfirmations: s.requiredConfirmations,
		OperatorApprovalMax:   s.operatorApprovalMax,
	}
}

func (s *walletService) AutoApproveRemaining(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*decimal.Decimal, error) {
	if !s.approvalThreshold.IsPositive() {
		return nil, nil
	}
	used, err := s.withdrawalRepo.SumUnapprovedSince(ctx, tenantID, tenantUserID, time.Now().UTC().Add(-approvalWindow))
	if err != nil {
		return nil, fmt.Errorf("sum recent withdrawals: %w", err)
	}
	remaining := decimal.Max(decimal.Zero, s.approvalThreshold.Sub(used))
	return &remaining, nil
}

// checkPayoutAllowed refuses what payout-svc would not pay now: flag off or above the live cap.
func (s *walletService) checkPayoutAllowed(ctx context.Context, tenantID uuid.UUID, amount decimal.Decimal) error {
	if s.flags != nil {
		on, err := s.flags(ctx, featureflag.Withdrawals, tenantID)
		if err != nil {
			return err
		}
		if !on {
			return ErrWithdrawalsDisabled
		}
	}
	if maxAmount := s.WithdrawalLimits().MaxAmount; amount.GreaterThan(maxAmount) {
		return fmt.Errorf("%w of %s USDT", ErrWithdrawalAboveMax, maxAmount.String())
	}
	return nil
}

// checkMayPay refuses a member without the identity check the tenant asks for, an address still in its waiting period, and
// a wallet that is frozen or in debt after a clawback.
func (s *walletService) checkMayPay(ctx context.Context, wallet *entity.WalletAccount, payout *entity.UserWallet) error {
	if s.flags != nil {
		required, err := s.flags(ctx, featureflag.KYCRequired, wallet.TenantID)
		if err != nil {
			return err
		}
		if required {
			approved, err := s.withdrawalRepo.KYCApproved(ctx, wallet.TenantUserID)
			if err != nil {
				return fmt.Errorf("read identity check: %w", err)
			}
			if !approved {
				return ErrKYCRequired
			}
		}
	}
	if payout.UsableAt != nil && time.Now().Before(*payout.UsableAt) {
		return ErrPayoutWalletCoolingDown
	}
	if wallet.Status == entity.WalletStatusFrozen {
		return repository.ErrWalletFrozen
	}
	if wallet.AvailableBalance.IsNegative() {
		return repository.ErrNegativeBalanceBlock
	}
	return nil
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

// checkMemberActive runs after the wallet lock, so a suspension committed during the wait is seen.
func (s *walletService) checkMemberActive(ctx context.Context, tenantUserID uuid.UUID) error {
	active, err := s.tenantUserRepo.IsActive(ctx, tenantUserID)
	if err != nil {
		return err
	}
	if !active {
		return ErrMemberSuspended
	}
	return nil
}

func (cmd RequestWithdrawalCommand) validate() error {
	if cmd.Amount.LessThan(entity.DefaultMinWithdrawal) {
		return ErrInvalidWithdrawalAmount
	}
	// The ledger stores 6 dp; more precision would make the chain pay a different amount than debited.
	if !cmd.Amount.Equal(cmd.Amount.Truncate(withdrawalAmountDecimalPlaces)) {
		return ErrWithdrawalPrecision
	}
	if cmd.IdempotencyKey == "" || len(cmd.IdempotencyKey) > maxIdempotencyKey {
		return ErrInvalidIdempotencyKey
	}
	// Otherwise anyone in the tenant could take another user's daily auto key.
	if cmd.Source != entity.WithdrawalSourceAuto && strings.HasPrefix(cmd.IdempotencyKey, autoWithdrawKeyPrefix) {
		return ErrReservedIdempotencyKey
	}
	return nil
}

// requestedPayoutWallet returns the member's own verified address the request names.
func (s *walletService) requestedPayoutWallet(ctx context.Context, cmd RequestWithdrawalCommand) (*entity.UserWallet, error) {
	payout, err := s.userWalletRepo.FindByID(ctx, cmd.UserWalletID)
	if errors.Is(err, repository.ErrWalletNotFound) {
		return nil, ErrPayoutWalletNotActive
	}
	if err != nil {
		return nil, err
	}
	if payout.TenantID != cmd.TenantID || payout.TenantUserID != cmd.TenantUserID || payout.Status != entity.UserWalletStatusActive {
		return nil, ErrPayoutWalletNotActive
	}
	if cmd.WalletAddress != "" && !strings.EqualFold(cmd.WalletAddress, payout.WalletAddress) {
		return nil, ErrPayoutWalletNotActive
	}
	return payout, nil
}

func (s *walletService) RequestWithdrawal(ctx context.Context, cmd RequestWithdrawalCommand) (*entity.Withdrawal, error) {
	if cmd.Source == "" {
		cmd.Source = entity.WithdrawalSourceManual
	}
	if err := cmd.validate(); err != nil {
		return nil, err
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

		if err := s.checkMemberActive(txCtx, cmd.TenantUserID); err != nil {
			return err
		}
		if err := s.checkPayoutAllowed(txCtx, cmd.TenantID, cmd.Amount); err != nil {
			return err
		}

		payout, err := s.requestedPayoutWallet(txCtx, cmd)
		if err != nil {
			return err
		}
		if err := s.checkMayPay(txCtx, wallet, payout); err != nil {
			return err
		}
		if wallet.AvailableBalance.LessThan(cmd.Amount) {
			return repository.ErrInsufficientBalance
		}

		fee := entity.DefaultWithdrawalFee
		receiveAmount := cmd.Amount.Sub(fee)
		if !receiveAmount.IsPositive() {
			return fmt.Errorf("receive amount must be positive after %s USDT fee", fee)
		}

		// Read under the wallet lock and before the insert, so parallel requests count each other.
		remaining, err := s.AutoApproveRemaining(txCtx, cmd.TenantID, cmd.TenantUserID)
		if err != nil {
			return err
		}

		delta := balanceDelta{available: cmd.Amount.Neg(), pending: cmd.Amount}
		updatedWallet, err := s.walletRepo.AdjustBalances(txCtx, wallet.ID, delta.available, delta.pending, decimal.Zero)
		if err != nil {
			return err
		}

		status := entity.WithdrawalStatusPending
		if remaining != nil && cmd.Amount.GreaterThan(*remaining) {
			status = entity.WithdrawalStatusPendingApproval
		}
		withdrawal = &entity.Withdrawal{
			ID:               uuid.New(),
			TenantID:         cmd.TenantID,
			TenantUserID:     cmd.TenantUserID,
			WalletAccountID:  wallet.ID,
			UserWalletID:     cmd.UserWalletID,
			Amount:           cmd.Amount,
			Fee:              fee,
			ReceiveAmount:    receiveAmount,
			Network:          entity.NetworkBEP20,
			WalletAddress:    payout.WalletAddress,
			Status:           status,
			Source:           cmd.Source,
			RequestedByAdmin: cmd.AdminID,
			IdempotencyKey:   cmd.IdempotencyKey,
			RequestedAt:      time.Now().UTC(),
		}
		if err := s.withdrawalRepo.Create(txCtx, withdrawal); err != nil {
			if database.IsUniqueViolation(err) {
				return ErrIdempotencyKeyConflict
			}
			return err
		}
		created = true

		if err := s.walletRepo.CreateLedger(txCtx,
			newLedger(updatedWallet, entity.LedgerTypeWithdrawHold, cmd.Amount, delta, entity.LedgerRefWithdrawal, withdrawal.ID)); err != nil {
			return err
		}

		if status == entity.WithdrawalStatusPendingApproval {
			return s.alertPendingApproval(txCtx, withdrawal)
		}
		return s.enqueuePayout(txCtx, withdrawal)
	})
	if err != nil {
		return nil, err
	}
	if created {
		s.recordWithdrawal("requested", withdrawal.Amount)
		if withdrawal.Status == entity.WithdrawalStatusPending {
			s.publishPayoutWithoutOutbox(ctx, withdrawal)
		}
	}
	return withdrawal, nil
}

// enqueuePayout hands a PENDING withdrawal to payout-svc; it commits with the caller's transaction.
func (s *walletService) enqueuePayout(ctx context.Context, w *entity.Withdrawal) error {
	return saveOutbox(ctx, s.outboxRepo, contracts.ServiceWallet, contracts.TopicWithdrawalsRequested, w.TenantUserID.String(), s.payoutRequest(ctx, w))
}

// publishPayoutWithoutOutbox publishes directly only when no outbox is configured (e.g. mock test environment).
func (s *walletService) publishPayoutWithoutOutbox(ctx context.Context, w *entity.Withdrawal) {
	if s.outboxRepo != nil || s.publisher == nil {
		return
	}
	if payload, err := json.Marshal(s.payoutRequest(ctx, w)); err == nil {
		_ = s.publisher.Publish(ctx, contracts.TopicWithdrawalsRequested, w.TenantUserID.String(), payload)
	}
}

func (s *walletService) payoutRequest(ctx context.Context, w *entity.Withdrawal) contracts.WithdrawalRequestEvent {
	var recipientEmail string
	if s.tenantUserRepo != nil && s.userRepo != nil {
		if tu, err := s.tenantUserRepo.FindByID(ctx, w.TenantUserID); err == nil && tu != nil {
			if u, err := s.userRepo.FindByID(ctx, tu.UserID); err == nil && u != nil {
				recipientEmail = u.Email
			}
			// The broker reports a newer address for this membership; users.email stays the shared sign-in identity.
			if tu.ContactEmail != "" {
				recipientEmail = tu.ContactEmail
			}
		}
	}
	return contracts.WithdrawalRequestEvent{
		WithdrawalID:   w.ID,
		TenantID:       w.TenantID,
		TenantUserID:   w.TenantUserID,
		RecipientEmail: recipientEmail,
		ToAddress:      w.WalletAddress,
		Amount:         w.Amount,
		Fee:            w.Fee,
		ReceiveAmount:  w.ReceiveAmount,
		Network:        w.Network,
		IdempotencyKey: w.IdempotencyKey,
	}
}

// alertPendingApproval uses the same admin alert as payout-svc's NEEDS_REVIEW.
func (s *walletService) alertPendingApproval(ctx context.Context, w *entity.Withdrawal) error {
	return saveOutbox(ctx, s.outboxRepo, NotificationOutboxService, NotificationTopic, w.ID.String(), contracts.NotificationEvent{
		ID:        uuid.NewString(),
		Channel:   contracts.ChannelAdminAlert,
		Template:  contracts.TemplateAdminAlert,
		Recipient: adminAlertRecipient,
		Data: map[string]interface{}{
			"tenant_id":      w.TenantID.String(),
			"tenant_user_id": w.TenantUserID.String(),
			"withdrawal_id":  w.ID.String(),
			"reason":         fmt.Sprintf("withdrawal of %s USDT is waiting for approval", w.Amount.StringFixed(withdrawalAmountDecimalPlaces)),
			"severity":       adminAlertSeverity,
		},
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	})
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
		notice:     contracts.NoticeWithdrawalFailed,
	})
}

func (s *walletService) CancelWithdrawal(ctx context.Context, withdrawalID, tenantID, tenantUserID uuid.UUID) (*entity.Withdrawal, error) {
	w, err := s.withdrawalRepo.FindByID(ctx, withdrawalID)
	if err != nil {
		return nil, err
	}
	if w.TenantID != tenantID || w.TenantUserID != tenantUserID {
		return nil, repository.ErrWithdrawalNotFound
	}
	reason := entity.FailureCanceledByMember
	return s.settleWithdrawal(ctx, withdrawalID, withdrawalSettlement{
		verb:       "cancel",
		from:       pendingApprovalStatuses,
		target:     entity.WithdrawalStatusFailed,
		ledgerType: entity.LedgerTypeWithdrawRefund,
		refund:     true,
		reason:     &reason,
		strict:     true,
	})
}

func (s *walletService) AdminConfirmWithdrawal(ctx context.Context, withdrawalID uuid.UUID, blockNumber int64, txHash string, adminID uuid.UUID, overrideChainCheck bool) (*entity.Withdrawal, error) {
	w, err := s.withdrawalRepo.FindByID(ctx, withdrawalID)
	if err != nil {
		return nil, err
	}
	var chain map[string]any
	switch w.Status {
	case entity.WithdrawalStatusConfirmed: // already settled, a replay changes nothing
	case entity.WithdrawalStatusNeedsReview:
		var check contracts.ChainCheck
		check, chain, err = checkChain(ctx, overrideChainCheck, ErrPaymentNotProven, s.paymentCheck != nil, func(cctx context.Context) (contracts.ChainCheck, error) {
			return s.paymentCheck(cctx, withdrawalID, txHash)
		})
		if err != nil {
			return nil, err
		}
		if check.Block > 0 {
			blockNumber = check.Block
		}
	default:
		return nil, fmt.Errorf("%w: cannot confirm withdrawal in %s state", ErrWithdrawalNotSettleable, w.Status)
	}
	return s.settleWithdrawal(ctx, withdrawalID, withdrawalSettlement{
		verb:        "confirm",
		from:        adminSettleableWithdrawalStatuses,
		target:      entity.WithdrawalStatusConfirmed,
		ledgerType:  entity.LedgerTypeWithdrawSuccess,
		txHash:      &txHash,
		blockNumber: &blockNumber,
		reviewedBy:  &adminID,
		auditAction: "withdrawal.confirm",
		auditExtra:  chain,
	})
}

func (s *walletService) AdminFailWithdrawal(ctx context.Context, withdrawalID uuid.UUID, reason string, adminID uuid.UUID, overrideChainCheck bool) (*entity.Withdrawal, error) {
	reason, err := cleanReason(reason)
	if err != nil {
		return nil, err
	}
	w, err := s.withdrawalRepo.FindByID(ctx, withdrawalID)
	if err != nil {
		return nil, err
	}
	var chain map[string]any
	switch w.Status {
	case entity.WithdrawalStatusFailed: // already refunded, a replay changes nothing
	case entity.WithdrawalStatusNeedsReview:
		_, chain, err = checkChain(ctx, overrideChainCheck, ErrRefundBlocked, s.refundCheck != nil, func(cctx context.Context) (contracts.ChainCheck, error) {
			return s.refundCheck(cctx, withdrawalID)
		})
		if err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("%w: cannot fail withdrawal in %s state", ErrWithdrawalNotSettleable, w.Status)
	}
	return s.settleWithdrawal(ctx, withdrawalID, withdrawalSettlement{
		verb:        "fail",
		from:        adminSettleableWithdrawalStatuses,
		target:      entity.WithdrawalStatusFailed,
		ledgerType:  entity.LedgerTypeWithdrawRefund,
		refund:      true,
		reason:      &reason,
		notice:      contracts.NoticeWithdrawalFailed,
		reviewedBy:  &adminID,
		auditAction: "withdrawal.fail",
		auditExtra:  chain,
	})
}

// chainCheckTimeout bounds the RPC calls behind one refund or confirmation.
const chainCheckTimeout = 15 * time.Second

var (
	// ErrRefundBlocked means refunding could pay the member twice.
	ErrRefundBlocked = errors.New("refund refused")
	// ErrPaymentNotProven means confirming could close a withdrawal that was never paid.
	ErrPaymentNotProven = errors.New("confirmation refused")
	// ErrPayoutUnreadable means payout-svc's own record is unknown, so the transfer may still be able to land.
	ErrPayoutUnreadable = errors.New("cannot read the payout record to check the transfer, please try again later")
	// ErrChainUnreadable means nobody can tell right now whether the transfer landed.
	ErrChainUnreadable = errors.New("cannot read the blockchain to check the transfer, please try again later")
)

// ChainRefusal is a refused refund or confirmation; it wraps ErrRefundBlocked or ErrPaymentNotProven.
type ChainRefusal struct {
	kind  error
	Check contracts.ChainCheck
}

func (e *ChainRefusal) Error() string { return fmt.Sprintf("%v: %s", e.kind, e.Check.Reason) }
func (e *ChainRefusal) Unwrap() error { return e.kind }

// checkChain runs a payout-svc check and returns its verdict with the audit fields describing it.
func checkChain(
	ctx context.Context,
	override bool,
	refused error,
	connected bool,
	run func(ctx context.Context) (contracts.ChainCheck, error),
) (contracts.ChainCheck, map[string]any, error) {
	var check contracts.ChainCheck
	err := errors.New("payout-svc is not connected")
	if connected {
		cctx, cancel := context.WithTimeout(ctx, chainCheckTimeout)
		defer cancel()
		check, err = run(cctx)
	}
	switch {
	case err != nil && !errors.Is(err, contracts.ErrChainRead):
		return check, nil, fmt.Errorf("%w: %v", ErrPayoutUnreadable, err)
	case err != nil && override:
		return check, overridden(ErrChainUnreadable.Error(), check.VaultPaid), nil
	case err != nil:
		return check, nil, fmt.Errorf("%w: %v", ErrChainUnreadable, err)
	case check.Code == "":
		return check, map[string]any{"chain_check": "passed"}, nil
	case override && check.Overridable:
		return check, overridden(check.Reason, check.VaultPaid), nil
	}
	return check, nil, &ChainRefusal{kind: refused, Check: check}
}

// overridden describes a skipped check; vault_paid is null when the vault gave no answer.
func overridden(result string, vaultPaid *bool) map[string]any {
	return map[string]any{"chain_check": "overridden", "chain_result": result, "vault_paid": vaultPaid}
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
	auditAction string // set for admin settlements
	auditExtra  map[string]any
	strict      bool                 // a repeated call is a conflict instead of a no-op
	notice      contracts.NoticeKind // sent to the member after a refund; empty sends none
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
		if w.Status == st.target && !st.strict {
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
		fromStatus := w.Status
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
		delta, withdrawn := balanceDelta{pending: w.Amount.Neg()}, w.Amount
		if st.refund {
			delta.available, withdrawn = w.Amount, decimal.Zero
		}
		updatedWallet, err := s.walletRepo.AdjustBalances(txCtx, w.WalletAccountID, delta.available, delta.pending, withdrawn)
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

		withdrawal = w
		if err := s.walletRepo.CreateLedger(txCtx,
			newLedger(updatedWallet, st.ledgerType, w.Amount, delta, entity.LedgerRefWithdrawal, w.ID)); err != nil {
			return err
		}
		if err := s.announceSettled(txCtx, w, st.notice); err != nil {
			return err
		}
		if st.auditAction == "" || st.reviewedBy == nil {
			return nil
		}
		entry := withdrawalAudit(w, *st.reviewedBy, st.auditAction, fromStatus)
		if values, ok := entry.NewValue.(map[string]any); ok {
			maps.Copy(values, st.auditExtra)
		}
		return s.recordAudit(txCtx, entry)
	})
	if err != nil {
		return nil, err
	}
	s.recordWithdrawal(strings.ToLower(st.target), withdrawal.Amount)
	return withdrawal, nil
}

// announceSettled tells the broker about a paid withdrawal, and the member about a refunded one.
func (s *walletService) announceSettled(ctx context.Context, w *entity.Withdrawal, kind contracts.NoticeKind) error {
	if w.Status == entity.WithdrawalStatusConfirmed {
		return s.notifier.Partner(ctx, contracts.PartnerEvent{
			Type: contracts.PartnerWithdrawalConfirmed, TenantID: w.TenantID,
			Data: map[string]any{"withdrawal_id": w.ID, "amount": w.Amount, "receive_amount": w.ReceiveAmount, "tx_hash": w.TxHash},
		})
	}
	notice := contracts.MemberNotice{TenantID: w.TenantID, TenantUserID: w.TenantUserID, Kind: kind, Ref: w.ID.String()}
	switch kind {
	case contracts.NoticeWithdrawalRejected:
		notice.Title = "Lệnh rút bị từ chối"
		notice.Message = fmt.Sprintf("Lệnh rút %s USDT bị từ chối. Lý do: %s. Tiền đã được hoàn vào số dư khả dụng.", moneyText(w.Amount), *w.FailureReason)
	case contracts.NoticeWithdrawalFailed:
		notice.Title = "Lệnh rút không thành công"
		notice.Message = fmt.Sprintf("Lệnh rút %s USDT không chuyển được. Tiền đã được hoàn vào số dư khả dụng, bạn có thể rút lại.", moneyText(w.Amount))
	default:
		return nil
	}
	return s.notifier.Member(ctx, notice)
}

func (s *walletService) recordWithdrawal(status string, amount decimal.Decimal) {
	if s.withdrawalsTotal != nil {
		s.withdrawalsTotal.WithLabelValues(status).Inc()
	}
	if s.withdrawalsAmount != nil {
		s.withdrawalsAmount.WithLabelValues(status).Add(amount.InexactFloat64())
	}
}
