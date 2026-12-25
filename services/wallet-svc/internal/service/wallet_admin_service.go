package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

var (
	ErrAuditUnavailable      = errors.New("admin action cannot be audited")
	ErrInvalidReason         = errors.New("reason is required, at most 500 characters")
	ErrOwnWithdrawal         = errors.New("you created this withdrawal for the member or set up its auto-withdraw, another admin must approve it")
	ErrWalletAlreadyFrozen   = errors.New("wallet is already frozen")
	ErrWalletNotFrozen       = errors.New("wallet is not frozen")
	ErrInvalidAdjustment     = errors.New("amount must be a non-zero number with at most 6 decimal places")
	ErrInvalidIdempotencyKey = errors.New("idempotency key is required, at most 64 characters")
	ErrAdjustmentBelowZero   = errors.New("adjustment would make the available balance negative")
	pendingApprovalStatuses  = []string{entity.WithdrawalStatusPendingApproval}
	maxAdjustment            = decimal.New(1, 13) // NUMERIC(20,6) keeps 14 integer digits
	maxReasonLength          = 500
	maxIdempotencyKey        = 64
)

type AdjustWalletCommand struct {
	TenantID       uuid.UUID
	TenantUserID   uuid.UUID
	Amount         decimal.Decimal // signed
	Reason         string
	IdempotencyKey string
	AdminID        uuid.UUID
}

// WalletAdminService holds the admin-only actions; callers check the admin's tenant scope first.
type WalletAdminService interface {
	GetWithdrawal(ctx context.Context, withdrawalID uuid.UUID) (*entity.Withdrawal, error)
	// ApproveWithdrawal refuses an operator (superAdmin false) above the operator limit.
	ApproveWithdrawal(ctx context.Context, withdrawalID, adminID uuid.UUID, superAdmin bool) (*entity.Withdrawal, error)
	RejectWithdrawal(ctx context.Context, withdrawalID uuid.UUID, reason string, adminID uuid.UUID) (*entity.Withdrawal, error)
	FreezeWallet(ctx context.Context, tenantID, tenantUserID uuid.UUID, reason string, adminID uuid.UUID) (*entity.WalletAccount, error)
	UnfreezeWallet(ctx context.Context, tenantID, tenantUserID uuid.UUID, reason string, adminID uuid.UUID) (*entity.WalletAccount, error)
	AdjustWallet(ctx context.Context, cmd AdjustWalletCommand) (*entity.WalletAdjustment, *entity.WalletAccount, error)
	ListLedger(ctx context.Context, tenantID, tenantUserID uuid.UUID, limit, offset int) ([]entity.LedgerEntry, int64, error)
}

func (s *walletService) GetWithdrawal(ctx context.Context, withdrawalID uuid.UUID) (*entity.Withdrawal, error) {
	return s.withdrawalRepo.FindByID(ctx, withdrawalID)
}

// ApproveWithdrawal is the only place a PENDING_APPROVAL withdrawal reaches payout-svc: the row lock and
// the status guard let one caller through, and the outbox event commits with the status change.
func (s *walletService) ApproveWithdrawal(ctx context.Context, withdrawalID, adminID uuid.UUID, superAdmin bool) (*entity.Withdrawal, error) {
	var approved *entity.Withdrawal
	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		w, err := s.withdrawalRepo.FindByIDForUpdate(txCtx, withdrawalID)
		if err != nil {
			return err
		}
		if w.Status != entity.WithdrawalStatusPendingApproval {
			return fmt.Errorf("%w: cannot approve withdrawal in %s state", ErrWithdrawalNotSettleable, w.Status)
		}
		if w.RequestedByAdmin != nil && *w.RequestedByAdmin == adminID {
			return ErrOwnWithdrawal
		}
		if !superAdmin && w.Amount.GreaterThan(s.operatorApprovalMax) {
			return fmt.Errorf("%w (limit %s USDT)", ErrAboveOperatorLimit, s.operatorApprovalMax)
		}
		// The cap and the flag may have changed since the request.
		if err := s.checkPayoutAllowed(txCtx, w.TenantID, w.Amount); err != nil {
			return err
		}
		wallet, err := s.walletRepo.GetOrCreateForUpdate(txCtx, w.TenantID, w.TenantUserID, contracts.CurrencyUSD)
		if err != nil {
			return err
		}
		if err := s.checkMemberActive(txCtx, w.TenantUserID); err != nil {
			return err
		}
		payout, err := s.userWalletRepo.FindByID(txCtx, w.UserWalletID)
		if err != nil {
			return err
		}
		// A clawback during the wait may have left a debt; rejecting refunds the hold against it.
		if err := s.checkMayPay(txCtx, wallet, payout); err != nil {
			return err
		}

		now := time.Now().UTC()
		if err := s.withdrawalRepo.TransitionStatus(txCtx, w.ID, pendingApprovalStatuses, repository.WithdrawalTransition{
			Status:     entity.WithdrawalStatusPending,
			ApprovedBy: &adminID,
			ApprovedAt: &now,
		}); err != nil {
			return err
		}
		w.Status, w.ApprovedBy, w.ApprovedAt = entity.WithdrawalStatusPending, &adminID, &now
		if err := s.enqueuePayout(txCtx, w); err != nil {
			return err
		}
		approved = w
		return s.recordAudit(txCtx, withdrawalAudit(w, adminID, "withdrawal.approve", entity.WithdrawalStatusPendingApproval))
	})
	if err != nil {
		return nil, err
	}
	s.recordWithdrawal("approved", approved.Amount)
	s.publishPayoutWithoutOutbox(ctx, approved)
	return approved, nil
}

// RejectWithdrawal refunds a withdrawal that was never handed to payout-svc.
func (s *walletService) RejectWithdrawal(ctx context.Context, withdrawalID uuid.UUID, reason string, adminID uuid.UUID) (*entity.Withdrawal, error) {
	reason, err := cleanReason(reason)
	if err != nil {
		return nil, err
	}
	return s.settleWithdrawal(ctx, withdrawalID, withdrawalSettlement{
		verb:        "reject",
		from:        pendingApprovalStatuses,
		target:      entity.WithdrawalStatusFailed,
		ledgerType:  entity.LedgerTypeWithdrawRefund,
		refund:      true,
		reason:      &reason,
		notice:      contracts.NoticeWithdrawalRejected,
		reviewedBy:  &adminID,
		auditAction: "withdrawal.reject",
		strict:      true,
	})
}

func (s *walletService) FreezeWallet(ctx context.Context, tenantID, tenantUserID uuid.UUID, reason string, adminID uuid.UUID) (*entity.WalletAccount, error) {
	return s.setFrozen(ctx, tenantID, tenantUserID, reason, adminID, true)
}

func (s *walletService) UnfreezeWallet(ctx context.Context, tenantID, tenantUserID uuid.UUID, reason string, adminID uuid.UUID) (*entity.WalletAccount, error) {
	return s.setFrozen(ctx, tenantID, tenantUserID, reason, adminID, false)
}

func (s *walletService) setFrozen(ctx context.Context, tenantID, tenantUserID uuid.UUID, reason string, adminID uuid.UUID, freeze bool) (*entity.WalletAccount, error) {
	reason, err := cleanReason(reason)
	if err != nil {
		return nil, err
	}
	var updated *entity.WalletAccount
	err = s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		wallet, err := s.walletRepo.GetOrCreateForUpdate(txCtx, tenantID, tenantUserID, contracts.CurrencyUSD)
		if err != nil {
			return err
		}
		frozen := wallet.Status == entity.WalletStatusFrozen
		if freeze && frozen {
			return ErrWalletAlreadyFrozen
		}
		if !freeze && !frozen {
			return ErrWalletNotFrozen
		}

		action := "wallet.unfreeze"
		var f *repository.WalletFreeze
		if freeze {
			action = "wallet.freeze"
			f = &repository.WalletFreeze{Reason: reason, AdminID: adminID, At: time.Now().UTC()}
		}
		if updated, err = s.walletRepo.SetFreeze(txCtx, wallet.ID, f); err != nil {
			return err
		}
		// The reason is for admins only, so the notice leaves it out.
		notice := contracts.MemberNotice{
			TenantID: tenantID, TenantUserID: tenantUserID, Kind: contracts.NoticeWalletUnfrozen,
			Title: "Ví đã được mở khóa", Message: "Ví của bạn đã được mở khóa. Bạn có thể rút tiền trở lại.",
		}
		if freeze {
			notice.Kind, notice.Title = contracts.NoticeWalletFrozen, "Ví đang bị tạm khóa"
			notice.Message = "Ví của bạn đang bị tạm khóa nên chưa thể rút tiền. Hoa hồng vẫn được ghi nhận. Vui lòng liên hệ hỗ trợ."
		}
		if err := s.notifier.Member(txCtx, notice); err != nil {
			return err
		}
		return s.recordAudit(txCtx, walletAudit(wallet, adminID, action,
			map[string]any{"status": wallet.Status, "frozen_reason": wallet.FrozenReason},
			map[string]any{"status": updated.Status, "reason": reason, "tenant_user_id": tenantUserID}))
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// AdjustWallet corrects the available balance once per idempotency key: repeating the same request returns the
// original adjustment with the current wallet, any different value is a conflict.
func (s *walletService) AdjustWallet(ctx context.Context, cmd AdjustWalletCommand) (*entity.WalletAdjustment, *entity.WalletAccount, error) {
	reason, err := cleanReason(cmd.Reason)
	if err != nil {
		return nil, nil, err
	}
	key := strings.TrimSpace(cmd.IdempotencyKey)
	if key == "" || len(key) > maxIdempotencyKey {
		return nil, nil, ErrInvalidIdempotencyKey
	}
	if cmd.Amount.IsZero() || !cmd.Amount.Equal(cmd.Amount.Truncate(withdrawalAmountDecimalPlaces)) || cmd.Amount.Abs().GreaterThanOrEqual(maxAdjustment) {
		return nil, nil, ErrInvalidAdjustment
	}

	var adjustment *entity.WalletAdjustment
	var updated *entity.WalletAccount
	err = s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		wallet, err := s.walletRepo.GetOrCreateForUpdate(txCtx, cmd.TenantID, cmd.TenantUserID, contracts.CurrencyUSD)
		if err != nil {
			return err
		}
		existing, err := s.walletRepo.FindAdjustment(txCtx, cmd.TenantID, key)
		if err != nil {
			return err
		}
		if existing != nil {
			if existing.WalletAccountID != wallet.ID || !existing.Amount.Equal(cmd.Amount) || existing.Reason != reason {
				return ErrIdempotencyKeyConflict
			}
			adjustment, updated = existing, wallet
			return nil
		}
		if cmd.Amount.IsNegative() && wallet.AvailableBalance.Add(cmd.Amount).IsNegative() {
			return ErrAdjustmentBelowZero
		}

		if updated, err = s.walletRepo.AdjustBalances(txCtx, wallet.ID, cmd.Amount, decimal.Zero, decimal.Zero); err != nil {
			return err
		}
		adjustment = &entity.WalletAdjustment{
			ID:              uuid.New(),
			TenantID:        cmd.TenantID,
			TenantUserID:    cmd.TenantUserID,
			WalletAccountID: wallet.ID,
			Amount:          cmd.Amount,
			Reason:          reason,
			IdempotencyKey:  key,
			CreatedBy:       cmd.AdminID,
			CreatedAt:       time.Now().UTC(),
		}
		if err := s.walletRepo.CreateAdjustment(txCtx, adjustment); err != nil {
			if database.IsUniqueViolation(err) {
				return ErrIdempotencyKeyConflict
			}
			return err
		}
		if err := s.walletRepo.CreateLedger(txCtx, newLedger(updated, entity.LedgerTypeAdjustment, cmd.Amount.Abs(),
			balanceDelta{available: cmd.Amount}, entity.LedgerRefAdmin, adjustment.ID)); err != nil {
			return err
		}
		verb := "được cộng"
		if cmd.Amount.IsNegative() {
			verb = "bị trừ"
		}
		if err := s.notifier.Member(txCtx, contracts.MemberNotice{
			TenantID: cmd.TenantID, TenantUserID: cmd.TenantUserID, Kind: contracts.NoticeBalanceAdjusted,
			Title:   "Số dư được điều chỉnh",
			Message: fmt.Sprintf("Số dư khả dụng của bạn %s %s USD. Lý do: %s", verb, moneyText(cmd.Amount.Abs()), reason),
		}); err != nil {
			return err
		}
		return s.recordAudit(txCtx, walletAudit(wallet, cmd.AdminID, "wallet.adjust",
			map[string]any{"available_balance": wallet.AvailableBalance},
			map[string]any{
				"available_balance": updated.AvailableBalance, "amount": cmd.Amount, "reason": reason,
				"adjustment_id": adjustment.ID, "tenant_user_id": cmd.TenantUserID,
			}))
	})
	if err != nil {
		return nil, nil, err
	}
	return adjustment, updated, nil
}

func (s *walletService) ListLedger(ctx context.Context, tenantID, tenantUserID uuid.UUID, limit, offset int) ([]entity.LedgerEntry, int64, error) {
	wallet, err := s.walletRepo.FindByTenantUser(ctx, tenantID, tenantUserID, contracts.CurrencyUSD)
	if errors.Is(err, repository.ErrWalletNotFound) {
		return []entity.LedgerEntry{}, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	rows, total, err := s.walletRepo.ListLedgerPage(ctx, wallet.ID, limit, offset)
	if rows == nil {
		rows = []entity.LedgerEntry{}
	}
	return rows, total, err
}

func (s *walletService) recordAudit(ctx context.Context, e adminaccess.Entry) error {
	if s.audit == nil {
		return ErrAuditUnavailable
	}
	return s.audit(ctx, e)
}

func withdrawalAudit(w *entity.Withdrawal, adminID uuid.UUID, action, fromStatus string) adminaccess.Entry {
	return adminaccess.Entry{
		AdminID:    adminID,
		Action:     action,
		Category:   adminaccess.CategoryWithdrawal,
		TenantID:   &w.TenantID,
		TargetType: "withdrawal",
		TargetID:   w.ID.String(),
		OldValue:   map[string]any{"status": fromStatus},
		NewValue: map[string]any{
			"status": w.Status, "amount": w.Amount, "tenant_user_id": w.TenantUserID,
			"tx_hash": w.TxHash, "confirmed_block": w.ConfirmedBlock, "reason": w.FailureReason,
		},
	}
}

func walletAudit(w *entity.WalletAccount, adminID uuid.UUID, action string, oldValue, newValue any) adminaccess.Entry {
	return adminaccess.Entry{
		AdminID:    adminID,
		Action:     action,
		Category:   adminaccess.CategoryWallet,
		TenantID:   &w.TenantID,
		TargetType: "wallet_account",
		TargetID:   w.ID.String(),
		OldValue:   oldValue,
		NewValue:   newValue,
	}
}

func cleanReason(reason string) (string, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" || utf8.RuneCountInString(reason) > maxReasonLength {
		return "", ErrInvalidReason
	}
	return reason, nil
}
