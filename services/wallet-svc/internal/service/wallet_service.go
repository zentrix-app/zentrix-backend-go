package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

var (
	ErrInvalidWithdrawalAmount = errors.New("withdrawal amount must be at least 10 USDT")
	ErrInactiveWallet          = errors.New("user payout wallet is not in ACTIVE state")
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
}

type walletService struct {
	txManager      repository.TransactionManager
	walletRepo     repository.WalletRepository
	withdrawalRepo repository.WithdrawalRepository
	tenantUserRepo repository.TenantUserRepository
	userRepo       repository.UserRepository
	publisher      messaging.Publisher
	outboxRepo     database.OutboxRepository
}

func NewWalletService(
	txManager repository.TransactionManager,
	walletRepo repository.WalletRepository,
	withdrawalRepo repository.WithdrawalRepository,
	tenantUserRepo repository.TenantUserRepository,
	userRepo repository.UserRepository,
	publisher messaging.Publisher,
	outboxRepo database.OutboxRepository,
) WalletService {
	return &walletService{
		txManager:      txManager,
		walletRepo:     walletRepo,
		withdrawalRepo: withdrawalRepo,
		tenantUserRepo: tenantUserRepo,
		userRepo:       userRepo,
		publisher:      publisher,
		outboxRepo:     outboxRepo,
	}
}

func (s *walletService) GetWallet(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.WalletAccount, error) {
	return s.walletRepo.GetOrCreate(ctx, tenantID, tenantUserID, contracts.CurrencyUSD)
}

func (s *walletService) RequestWithdrawal(ctx context.Context, cmd RequestWithdrawalCommand) (*entity.Withdrawal, error) {
	minAmount := decimal.NewFromFloat(entity.MinWithdrawalAmountUSDT)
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

		wallet, err := s.walletRepo.GetOrCreateForUpdate(txCtx, cmd.TenantID, cmd.TenantUserID, contracts.CurrencyUSD)
		if err != nil {
			return err
		}

		// 2. Cannot withdraw if wallet account is frozen
		if wallet.Status == "FROZEN" {
			return repository.ErrWalletFrozen
		}

		// 3. Rule from Section 6 & 7:
		// Cannot withdraw if AvailableBalance is negative (due to clawbacks)
		if wallet.AvailableBalance.IsNegative() {
			return repository.ErrNegativeBalanceBlock
		}

		// 4. Must have sufficient available balance
		if wallet.AvailableBalance.LessThan(cmd.Amount) {
			return repository.ErrInsufficientBalance
		}

		// Calculate fixed fee 0.2 USDT per Section 6
		fee := decimal.NewFromFloat(entity.WithdrawalFeeUSDT)
		receiveAmount := cmd.Amount.Sub(fee)
		if !receiveAmount.IsPositive() {
			return fmt.Errorf("receive amount must be positive after 0.2 USDT fee")
		}

		// Step 1 of lifecycle: Available - W, Pending + W (atomic delta update protected by FOR UPDATE row lock)
		updatedWallet, err := s.walletRepo.UpdateBalances(
			txCtx,
			wallet.ID,
			0,                // atomic delta mode; row lock prevents race conditions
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
			Network:         entity.NetworkBEP20,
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
		if err := s.walletRepo.CreateLedger(txCtx, ledger); err != nil {
			return err
		}

		// Enqueue Transactional Outbox message atomically with balance deduction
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
	if err == nil && withdrawal != nil && s.outboxRepo == nil && s.publisher != nil {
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

		wallet, err := s.walletRepo.FindByTenantUser(txCtx, w.TenantID, w.TenantUserID, contracts.CurrencyUSD)
		if err != nil {
			return err
		}

		// Step 3 of lifecycle: Pending - W, TotalWithdrawn + W (atomic delta update)
		updatedWallet, err := s.walletRepo.UpdateBalances(
			txCtx,
			wallet.ID,
			0,              // atomic delta update without optimistic lock collision
			decimal.Zero,   // AvailDelta: 0
			w.Amount.Neg(), // PendDelta: -Amount
			w.Amount,       // WithDelta: +Amount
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

		wallet, err := s.walletRepo.FindByTenantUser(txCtx, w.TenantID, w.TenantUserID, contracts.CurrencyUSD)
		if err != nil {
			return err
		}

		// Step 4 of lifecycle: Pending - W, Available + W (refund via atomic delta update)
		updatedWallet, err := s.walletRepo.UpdateBalances(
			txCtx,
			wallet.ID,
			0,              // atomic delta update without optimistic lock collision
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
