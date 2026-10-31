package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

var (
	ErrInvalidWithdrawalAmount = errors.New("withdrawal amount must be at least 10 USDT")
	ErrInactiveWallet         = errors.New("user payout wallet is not in ACTIVE state")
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
	RequestWithdrawal(ctx context.Context, cmd RequestWithdrawalCommand) (*entity.Withdrawal, error)
	ConfirmWithdrawal(ctx context.Context, withdrawalID uuid.UUID, blockNumber int64, txHash string) (*entity.Withdrawal, error)
	FailWithdrawal(ctx context.Context, withdrawalID uuid.UUID, reason string) (*entity.Withdrawal, error)
	GetWithdrawal(ctx context.Context, withdrawalID uuid.UUID) (*entity.Withdrawal, error)
	ListWithdrawals(ctx context.Context, tenantID, tenantUserID uuid.UUID, status string, limit, offset int) ([]entity.Withdrawal, int64, error)
	ListNeedsReviewWithdrawals(ctx context.Context, tenantID *uuid.UUID, limit, offset int) ([]entity.Withdrawal, int64, error)
	AdminReviewWithdrawal(ctx context.Context, withdrawalID uuid.UUID, adminID uuid.UUID, approve bool, reason string) (*entity.Withdrawal, error)
	ListLedgers(ctx context.Context, tenantID, tenantUserID uuid.UUID, ledgerType string, limit, offset int) ([]entity.WalletLedger, int64, error)
}

type walletService struct {
	txManager      repository.TransactionManager
	walletRepo     repository.WalletRepository
	withdrawalRepo repository.WithdrawalRepository
	userWalletRepo repository.UserWalletRepository
	tenantUserRepo repository.TenantUserRepository
	userRepo       repository.UserRepository
	publisher      messaging.Publisher
}

func NewWalletService(
	txManager repository.TransactionManager,
	walletRepo repository.WalletRepository,
	withdrawalRepo repository.WithdrawalRepository,
	userWalletRepo repository.UserWalletRepository,
	tenantUserRepo repository.TenantUserRepository,
	userRepo repository.UserRepository,
	publisher messaging.Publisher,
) WalletService {
	return &walletService{
		txManager:      txManager,
		walletRepo:     walletRepo,
		withdrawalRepo: withdrawalRepo,
		userWalletRepo: userWalletRepo,
		tenantUserRepo: tenantUserRepo,
		userRepo:       userRepo,
		publisher:      publisher,
	}
}

func (s *walletService) GetWallet(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.WalletAccount, error) {
	return s.walletRepo.GetOrCreate(ctx, tenantID, tenantUserID, "USD")
}

func (s *walletService) RequestWithdrawal(ctx context.Context, cmd RequestWithdrawalCommand) (*entity.Withdrawal, error) {
	minAmount := decimal.NewFromInt(10)
	if cmd.Amount.LessThan(minAmount) {
		return nil, ErrInvalidWithdrawalAmount
	}
	if cmd.IdempotencyKey == "" {
		return nil, errors.New("idempotency key is required")
	}

	var withdrawal *entity.Withdrawal

	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		// 1. Idempotency check: if request with same key exists, return existing
		existing, err := s.withdrawalRepo.FindByIdempotencyKey(txCtx, cmd.TenantID, cmd.IdempotencyKey)
		if err == nil && existing != nil {
			withdrawal = existing
			return nil
		}

		if s.userWalletRepo != nil {
			uw, err := s.userWalletRepo.FindByID(txCtx, cmd.UserWalletID)
			if err != nil || uw.TenantID != cmd.TenantID || uw.TenantUserID != cmd.TenantUserID {
				return ErrWalletNotFoundOrNotOwned
			}
			if uw.Status != entity.UserWalletStatusActive {
				return ErrInactiveWallet
			}
			cmd.WalletAddress = uw.WalletAddress
		}

		wallet, err := s.walletRepo.GetForUpdate(txCtx, cmd.TenantID, cmd.TenantUserID, "USD")
		if err != nil {
			return err
		}
		// 2. Rule from Section 6 & 7:
		// Cannot withdraw if AvailableBalance is negative (due to clawbacks)
		if wallet.AvailableBalance.IsNegative() {
			return repository.ErrNegativeBalanceBlock
		}

		// 3. Must have sufficient available balance
		if wallet.AvailableBalance.LessThan(cmd.Amount) {
			return repository.ErrInsufficientBalance
		}

		// Calculate fixed fee 0.2 USDT per Section 6
		fee := decimal.NewFromFloat(0.2)
		receiveAmount := cmd.Amount.Sub(fee)
		if !receiveAmount.IsPositive() {
			return fmt.Errorf("receive amount must be positive after 0.2 USDT fee")
		}

		// Step 1 of lifecycle: Available - W, Pending + W
		updatedWallet, err := s.walletRepo.UpdateBalances(
			txCtx,
			wallet.ID,
			wallet.RowVersion,
			cmd.Amount.Neg(), // AvailDelta: -Amount
			cmd.Amount,       // PendDelta: +Amount
			decimal.Zero,     // WithDelta: 0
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
			Network:         "BEP20",
			WalletAddress:   cmd.WalletAddress,
			Status:          entity.WithdrawalStatusPending,
			IdempotencyKey:  cmd.IdempotencyKey,
			RequestedAt:     time.Now().UTC(),
		}
		if err := s.withdrawalRepo.Create(txCtx, withdrawal); err != nil {
			return err
		}

		// Write ledger entry: WITHDRAW_HOLD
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
		return s.walletRepo.CreateLedger(txCtx, ledger)
	})

	// Publish withdrawal requested event to Kafka for payout-svc
	if err == nil && withdrawal != nil && s.publisher != nil {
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

		reqEvent, _ := json.Marshal(map[string]interface{}{
			"withdrawal_id":   withdrawal.ID,
			"tenant_id":       withdrawal.TenantID,
			"tenant_user_id":  withdrawal.TenantUserID,
			"recipient_email": recipientEmail,
			"to_address":      withdrawal.WalletAddress,
			"amount":          withdrawal.Amount,
			"fee":             withdrawal.Fee,
			"receive_amount":  withdrawal.ReceiveAmount,
			"network":         withdrawal.Network,
			"idempotency_key": withdrawal.IdempotencyKey,
		})
		_ = s.publisher.Publish(ctx, "withdrawals-requested", withdrawal.TenantUserID.String(), reqEvent)
	}

	return withdrawal, err
}

func (s *walletService) ConfirmWithdrawal(ctx context.Context, withdrawalID uuid.UUID, blockNumber int64, txHash string) (*entity.Withdrawal, error) {
	var withdrawal *entity.Withdrawal

	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		w, err := s.withdrawalRepo.FindByID(txCtx, withdrawalID)
		if err != nil {
			return err
		}
		if w.Status == entity.WithdrawalStatusConfirmed {
			withdrawal = w
			return nil
		}
		if w.Status != entity.WithdrawalStatusPending && w.Status != entity.WithdrawalStatusBroadcast {
			return fmt.Errorf("cannot confirm withdrawal in %s state", w.Status)
		}

		wallet, err := s.walletRepo.GetForUpdate(txCtx, w.TenantID, w.TenantUserID, "USD")
		if err != nil {
			return err
		}

		// Step 3 of lifecycle: Pending - W, TotalWithdrawn + W
		updatedWallet, err := s.walletRepo.UpdateBalances(
			txCtx,
			wallet.ID,
			wallet.RowVersion,
			decimal.Zero, // AvailDelta: 0
			w.Amount.Neg(), // PendDelta: -Amount
			w.Amount,     // WithDelta: +Amount
		)
		if err != nil {
			return err
		}

		// Update withdrawal status
		now := time.Now().UTC()
		w.Status = entity.WithdrawalStatusConfirmed
		w.TxHash = &txHash
		w.ConfirmedBlock = &blockNumber
		w.CompletedAt = &now

		if err := s.withdrawalRepo.UpdateStatus(txCtx, w.ID, entity.WithdrawalStatusConfirmed, &txHash, nil); err != nil {
			return err
		}

		// Write ledger entry: WITHDRAW_SUCCESS
		ledger := &entity.WalletLedger{
			ID:              uuid.New(),
			TenantID:        w.TenantID,
			WalletAccountID: wallet.ID,
			Type:            entity.LedgerTypeWithdrawSuccess,
			Amount:          w.Amount,
			AvailableBefore: wallet.AvailableBalance,
			AvailableAfter:  updatedWallet.AvailableBalance,
			PendingBefore:   wallet.PendingBalance,
			PendingAfter:    updatedWallet.PendingBalance,
			ReferenceType:   entity.LedgerRefWithdrawal,
			ReferenceID:     w.ID,
			CreatedAt:       now,
		}
		withdrawal = w
		return s.walletRepo.CreateLedger(txCtx, ledger)
	})

	return withdrawal, err
}

func (s *walletService) FailWithdrawal(ctx context.Context, withdrawalID uuid.UUID, reason string) (*entity.Withdrawal, error) {
	var withdrawal *entity.Withdrawal

	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		w, err := s.withdrawalRepo.FindByID(txCtx, withdrawalID)
		if err != nil {
			return err
		}
		if w.Status == entity.WithdrawalStatusFailed {
			withdrawal = w
			return nil
		}
		if w.Status != entity.WithdrawalStatusPending && w.Status != entity.WithdrawalStatusBroadcast {
			return fmt.Errorf("cannot fail withdrawal in %s state", w.Status)
		}

		wallet, err := s.walletRepo.GetForUpdate(txCtx, w.TenantID, w.TenantUserID, "USD")
		if err != nil {
			return err
		}

		// Step 4 of lifecycle: Pending - W, Available + W (refund)
		updatedWallet, err := s.walletRepo.UpdateBalances(
			txCtx,
			wallet.ID,
			wallet.RowVersion,
			w.Amount,       // AvailDelta: +Amount (refunded)
			w.Amount.Neg(), // PendDelta: -Amount
			decimal.Zero,   // WithDelta: 0
		)
		if err != nil {
			return err
		}

		now := time.Now().UTC()
		w.Status = entity.WithdrawalStatusFailed
		w.FailureReason = &reason
		w.CompletedAt = &now

		if err := s.withdrawalRepo.UpdateStatus(txCtx, w.ID, entity.WithdrawalStatusFailed, nil, &reason); err != nil {
			return err
		}

		// Write ledger entry: WITHDRAW_REFUND
		ledger := &entity.WalletLedger{
			ID:              uuid.New(),
			TenantID:        w.TenantID,
			WalletAccountID: wallet.ID,
			Type:            entity.LedgerTypeWithdrawRefund,
			Amount:          w.Amount,
			AvailableBefore: wallet.AvailableBalance,
			AvailableAfter:  updatedWallet.AvailableBalance,
			PendingBefore:   wallet.PendingBalance,
			PendingAfter:    updatedWallet.PendingBalance,
			ReferenceType:   entity.LedgerRefWithdrawal,
			ReferenceID:     w.ID,
			CreatedAt:       now,
		}
		withdrawal = w
		return s.walletRepo.CreateLedger(txCtx, ledger)
	})

	return withdrawal, err
}

func (s *walletService) GetWithdrawal(ctx context.Context, withdrawalID uuid.UUID) (*entity.Withdrawal, error) {
	return s.withdrawalRepo.FindByID(ctx, withdrawalID)
}

func (s *walletService) ListWithdrawals(ctx context.Context, tenantID, tenantUserID uuid.UUID, status string, limit, offset int) ([]entity.Withdrawal, int64, error) {
	return s.withdrawalRepo.ListByTenantUser(ctx, tenantID, tenantUserID, status, limit, offset)
}

func (s *walletService) ListNeedsReviewWithdrawals(ctx context.Context, tenantID *uuid.UUID, limit, offset int) ([]entity.Withdrawal, int64, error) {
	return s.withdrawalRepo.ListNeedsReview(ctx, tenantID, limit, offset)
}

func (s *walletService) ListLedgers(ctx context.Context, tenantID, tenantUserID uuid.UUID, ledgerType string, limit, offset int) ([]entity.WalletLedger, int64, error) {
	return s.walletRepo.ListLedgersByTenantUser(ctx, tenantID, tenantUserID, ledgerType, limit, offset)
}

func (s *walletService) AdminReviewWithdrawal(ctx context.Context, withdrawalID uuid.UUID, adminID uuid.UUID, approve bool, reason string) (*entity.Withdrawal, error) {
	var withdrawal *entity.Withdrawal

	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		w, err := s.withdrawalRepo.FindByID(txCtx, withdrawalID)
		if err != nil {
			return err
		}

		if w.Status != entity.WithdrawalStatusNeedsReview && w.Status != entity.WithdrawalStatusPending && w.Status != entity.WithdrawalStatusBroadcast {
			return fmt.Errorf("withdrawal in %s status cannot be reviewed", w.Status)
		}

		wallet, err := s.walletRepo.GetForUpdate(txCtx, w.TenantID, w.TenantUserID, "USD")
		if err != nil {
			return err
		}

		now := time.Now().UTC()
		w.ReviewedBy = &adminID
		w.CompletedAt = &now

		if approve {
			updatedWallet, err := s.walletRepo.UpdateBalances(
				txCtx,
				wallet.ID,
				wallet.RowVersion,
				decimal.Zero,
				w.Amount.Neg(), // Pending - W
				w.Amount,       // TotalWithdrawn + W
			)
			if err != nil {
				return err
			}

			w.Status = entity.WithdrawalStatusConfirmed
			if err := s.withdrawalRepo.ReviewWithdrawal(txCtx, w.ID, entity.WithdrawalStatusConfirmed, adminID, reason); err != nil {
				return err
			}

			ledger := &entity.WalletLedger{
				ID:              uuid.New(),
				TenantID:        w.TenantID,
				WalletAccountID: wallet.ID,
				Type:            entity.LedgerTypeWithdrawSuccess,
				Amount:          w.Amount,
				AvailableBefore: wallet.AvailableBalance,
				AvailableAfter:  updatedWallet.AvailableBalance,
				PendingBefore:   wallet.PendingBalance,
				PendingAfter:    updatedWallet.PendingBalance,
				ReferenceType:   entity.LedgerRefWithdrawal,
				ReferenceID:     w.ID,
				CreatedAt:       now,
			}
			withdrawal = w
			return s.walletRepo.CreateLedger(txCtx, ledger)
		}

		updatedWallet, err := s.walletRepo.UpdateBalances(
			txCtx,
			wallet.ID,
			wallet.RowVersion,
			w.Amount,       // Available + W (refund)
			w.Amount.Neg(), // Pending - W
			decimal.Zero,
		)
		if err != nil {
			return err
		}

		w.Status = entity.WithdrawalStatusFailed
		w.FailureReason = &reason
		if err := s.withdrawalRepo.ReviewWithdrawal(txCtx, w.ID, entity.WithdrawalStatusFailed, adminID, reason); err != nil {
			return err
		}

		ledger := &entity.WalletLedger{
			ID:              uuid.New(),
			TenantID:        w.TenantID,
			WalletAccountID: wallet.ID,
			Type:            entity.LedgerTypeWithdrawRefund,
			Amount:          w.Amount,
			AvailableBefore: wallet.AvailableBalance,
			AvailableAfter:  updatedWallet.AvailableBalance,
			PendingBefore:   wallet.PendingBalance,
			PendingAfter:    updatedWallet.PendingBalance,
			ReferenceType:   entity.LedgerRefWithdrawal,
			ReferenceID:     w.ID,
			CreatedAt:       now,
		}
		withdrawal = w
		return s.walletRepo.CreateLedger(txCtx, ledger)
	})

	return withdrawal, err
}
