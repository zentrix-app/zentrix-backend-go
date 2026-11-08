package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

var (
	// Permanent errors: retrying the same message can never succeed.
	ErrInvalidTradeInput       = errors.New("invalid trade input")
	ErrClawbackExceedsOriginal = errors.New("clawback exceeds the rebate still left on the original trade")
	ErrTraderTenantMismatch    = errors.New("trader does not belong to the trade's tenant")

	// Transient errors: the message is retried (e.g. the original trade or the
	// tenant's F0 may not exist yet).
	ErrOriginalTradeNotFound = errors.New("original trade for clawback not found")
	ErrParentNotFound        = errors.New("parent tenant user not found in tree")
	ErrF0NotFound            = errors.New("master F0 not found for tenant")
)

// IsPermanent reports whether retrying the same input can never succeed.
func IsPermanent(err error) bool {
	return errors.Is(err, ErrInvalidTradeInput) ||
		errors.Is(err, ErrClawbackExceedsOriginal) ||
		errors.Is(err, ErrTraderTenantMismatch)
}

type IngestTradeCommand struct {
	TenantID uuid.UUID
	// TenantUserID is nil when the account has no Zentrix member yet.
	TenantUserID          *uuid.UUID
	TradingAccountID      uuid.UUID
	ExternalTransactionID string
	Symbol                string
	Lots                  decimal.Decimal
	OpenTime              *time.Time
	CloseTime             time.Time
	RebateAmount          decimal.Decimal
	RebateCurrency        string // "USD" or "USC"
}

type IngestClawbackCommand struct {
	TenantID                    uuid.UUID
	ExternalTransactionID       string
	OriginalExternalTransactionID string
	CloseTime                   time.Time
	RecallAmount                decimal.Decimal // Positive amount being recalled by broker
	Currency                    string          // "USD" or "USC"
}

type CommissionSplitResult struct {
	F0UserID      uuid.UUID
	F0Amount      decimal.Decimal
	F1UserID      *uuid.UUID
	F1Amount      decimal.Decimal
	F2UserID      *uuid.UUID
	F2Amount      decimal.Decimal
	R1AgreementID *uuid.UUID
	R2AgreementID *uuid.UUID
	R1Rate        *decimal.Decimal
	R2Rate        *decimal.Decimal
}

type AffiliateService interface {
	ProcessTrade(ctx context.Context, cmd IngestTradeCommand) (*entity.Transaction, []*entity.CommissionTransaction, error)
	ProcessClawback(ctx context.Context, cmd IngestClawbackCommand) (*entity.Transaction, []*entity.CommissionTransaction, error)
}

type affiliateService struct {
	txManager      repository.TransactionManager
	tenantUserRepo repository.TenantUserRepository
	agreementRepo  repository.AgreementRepository
	txRepo         repository.TransactionRepository
	commRepo       repository.CommissionRepository
	walletRepo     repository.WalletRepository
}

func NewAffiliateService(
	txManager repository.TransactionManager,
	tenantUserRepo repository.TenantUserRepository,
	agreementRepo repository.AgreementRepository,
	txRepo repository.TransactionRepository,
	commRepo repository.CommissionRepository,
	walletRepo repository.WalletRepository,
) AffiliateService {
	return &affiliateService{
		txManager:      txManager,
		tenantUserRepo: tenantUserRepo,
		agreementRepo:  agreementRepo,
		txRepo:         txRepo,
		commRepo:       commRepo,
		walletRepo:     walletRepo,
	}
}

func (s *affiliateService) ProcessTrade(ctx context.Context, cmd IngestTradeCommand) (*entity.Transaction, []*entity.CommissionTransaction, error) {
	if cmd.TenantID == uuid.Nil || cmd.TradingAccountID == uuid.Nil || cmd.ExternalTransactionID == "" || cmd.CloseTime.IsZero() {
		return nil, nil, ErrInvalidTradeInput
	}

	// Normalize USC (cent account) to USD: 100 USC = 1 USD
	rebateUsd := cmd.RebateAmount
	if cmd.RebateCurrency == "USC" {
		rebateUsd = cmd.RebateAmount.Div(decimal.NewFromInt(100))
	}
	rebateUsd = entity.Truncate6(rebateUsd)
	if !rebateUsd.IsPositive() {
		return nil, nil, fmt.Errorf("%w: rebate amount must be positive", ErrInvalidTradeInput)
	}

	var transaction *entity.Transaction
	var commTxs []*entity.CommissionTransaction

	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		// Idempotency: check if already ingested
		existing, err := s.txRepo.FindByExternalID(txCtx, cmd.TenantID, cmd.ExternalTransactionID)
		if err == nil && existing != nil {
			transaction = existing
			commTxs, _ = s.commRepo.FindByTransactionID(txCtx, existing.ID)
			return nil
		}

		var trader *entity.TenantUser
		if cmd.TenantUserID != nil {
			trader, err = s.tenantUserRepo.FindByID(txCtx, *cmd.TenantUserID)
			if err != nil {
				return err
			}
			if trader.TenantID != cmd.TenantID {
				return ErrTraderTenantMismatch
			}
		}

		split, err := s.calculateTradeSplit(txCtx, trader, cmd.TenantID, rebateUsd, cmd.CloseTime)
		if err != nil {
			return err
		}

		// Persist Transaction
		transaction = &entity.Transaction{
			ID:                    uuid.New(),
			TenantID:              cmd.TenantID,
			TenantUserID:          cmd.TenantUserID,
			TradingAccountID:      cmd.TradingAccountID,
			ExternalTransactionID: cmd.ExternalTransactionID,
			Type:                  entity.TransactionTypeTrade,
			Symbol:                cmd.Symbol,
			Lots:                  cmd.Lots,
			OpenTime:              cmd.OpenTime,
			CloseTime:             cmd.CloseTime.UTC(),
			RebateAmount:          cmd.RebateAmount,
			RebateCurrency:        cmd.RebateCurrency,
			RebateUsd:             rebateUsd,
			Status:                entity.TransactionStatusProcessed,
			ReceivedAt:            time.Now().UTC(),
		}
		if err := s.txRepo.Create(txCtx, transaction); err != nil {
			return err
		}

		// Create commission transactions and post to wallets
		commTxs = make([]*entity.CommissionTransaction, 0, 3)

		// 1. F0
		if split.F0Amount.IsPositive() {
			f0Comm := &entity.CommissionTransaction{
				ID:                      uuid.New(),
				TenantID:                cmd.TenantID,
				TransactionID:           transaction.ID,
				BeneficiaryTenantUserID: split.F0UserID,
				Role:                    entity.RoleF0,
				R1AgreementID:           split.R1AgreementID,
				R2AgreementID:           split.R2AgreementID,
				R1Used:                  split.R1Rate,
				R2Used:                  split.R2Rate,
				BaseAmount:              rebateUsd,
				CommissionAmount:        split.F0Amount,
				Currency:                contracts.CurrencyUSD,
				Status:                  entity.CommissionStatusPosted,
			}
			commTxs = append(commTxs, f0Comm)
			if err := s.postCommissionToWallet(txCtx, cmd.TenantID, split.F0UserID, split.F0Amount, f0Comm.ID); err != nil {
				return err
			}
		}

		// 2. F1
		if split.F1UserID != nil && split.F1Amount.IsPositive() {
			f1Comm := &entity.CommissionTransaction{
				ID:                      uuid.New(),
				TenantID:                cmd.TenantID,
				TransactionID:           transaction.ID,
				BeneficiaryTenantUserID: *split.F1UserID,
				Role:                    entity.RoleF1,
				R1AgreementID:           split.R1AgreementID,
				R2AgreementID:           split.R2AgreementID,
				R1Used:                  split.R1Rate,
				R2Used:                  split.R2Rate,
				BaseAmount:              rebateUsd,
				CommissionAmount:        split.F1Amount,
				Currency:                contracts.CurrencyUSD,
				Status:                  entity.CommissionStatusPosted,
			}
			commTxs = append(commTxs, f1Comm)
			if err := s.postCommissionToWallet(txCtx, cmd.TenantID, *split.F1UserID, split.F1Amount, f1Comm.ID); err != nil {
				return err
			}
		}

		// 3. F2
		if split.F2UserID != nil && split.F2Amount.IsPositive() {
			f2Comm := &entity.CommissionTransaction{
				ID:                      uuid.New(),
				TenantID:                cmd.TenantID,
				TransactionID:           transaction.ID,
				BeneficiaryTenantUserID: *split.F2UserID,
				Role:                    entity.RoleF2,
				R1AgreementID:           split.R1AgreementID,
				R2AgreementID:           split.R2AgreementID,
				R1Used:                  split.R1Rate,
				R2Used:                  split.R2Rate,
				BaseAmount:              rebateUsd,
				CommissionAmount:        split.F2Amount,
				Currency:                contracts.CurrencyUSD,
				Status:                  entity.CommissionStatusPosted,
			}
			commTxs = append(commTxs, f2Comm)
			if err := s.postCommissionToWallet(txCtx, cmd.TenantID, *split.F2UserID, split.F2Amount, f2Comm.ID); err != nil {
				return err
			}
		}

		return s.commRepo.CreateCommissionTransactions(txCtx, commTxs)
	})

	return transaction, commTxs, err
}

func (s *affiliateService) calculateTradeSplit(
	ctx context.Context,
	trader *entity.TenantUser,
	tenantID uuid.UUID,
	p decimal.Decimal,
	closeTime time.Time,
) (*CommissionSplitResult, error) {
	// Case 0: the account has no Zentrix member yet -> the tenant's F0 keeps 100%
	if trader == nil {
		return s.tenantF0Keeps(ctx, tenantID, p)
	}

	// Case 1: Trader is F0 trading for themselves
	if trader.Role == entity.RoleF0 {
		return &CommissionSplitResult{
			F0UserID: trader.ID,
			F0Amount: p,
		}, nil
	}

	// Case 2: Trader is F1 trading for themselves (Section 4.2)
	// F1 receives P * R1, F0 keeps remainder P * (1 - R1)
	if trader.Role == entity.RoleF1 {
		if trader.ParentTenantUserID == nil {
			return nil, ErrParentNotFound
		}
		f0ID := *trader.ParentTenantUserID
		r1Ag, err := s.agreementRepo.FindEffectiveR1(ctx, tenantID, f0ID, trader.ID, closeTime)
		if err != nil {
			return nil, fmt.Errorf("lookup R1 for F1 self-trade: %w", err)
		}

		// Step 1 calculation
		f1Amount := entity.Truncate6(p.Mul(r1Ag.Rate).Div(entity.Hundred))
		f0Amount := p.Sub(f1Amount)

		return &CommissionSplitResult{
			F0UserID:      f0ID,
			F0Amount:      f0Amount,
			F1UserID:      &trader.ID,
			F1Amount:      f1Amount,
			R1AgreementID: &r1Ag.ID,
			R1Rate:        &r1Ag.Rate,
		}, nil
	}

	// Case 3: Trader is F2 (Standard 3-tier)
	// Rule: If trader is not linked or trade closed BEFORE LinkedAt -> F0 keeps 100%
	// (Section 2: "F0 của sàn đó giữ 100%", the unlinked trader has no upline to walk.)
	if trader.LinkedAt == nil || trader.ParentTenantUserID == nil || closeTime.Before(trader.LinkedAt.Truncate(time.Second)) {
		return s.tenantF0Keeps(ctx, tenantID, p)
	}

	// Trader is linked F2.
	f1ID := *trader.ParentTenantUserID
	f1, err := s.tenantUserRepo.FindByID(ctx, f1ID)
	if err != nil {
		return nil, fmt.Errorf("find F1 parent: %w", err)
	}
	if f1.ParentTenantUserID == nil {
		return nil, fmt.Errorf("F1 %s has no F0 parent", f1ID)
	}
	f0ID := *f1.ParentTenantUserID

	// Lookup effective rates at CloseTime
	r1Ag, err := s.agreementRepo.FindEffectiveR1(ctx, tenantID, f0ID, f1ID, closeTime)
	if err != nil {
		return nil, fmt.Errorf("lookup R1 agreement at %s: %w", closeTime, err)
	}

	r2Ag, err := s.agreementRepo.FindEffectiveR2(ctx, tenantID, f1ID, closeTime)
	if err != nil {
		return nil, fmt.Errorf("lookup R2 agreement at %s: %w", closeTime, err)
	}

	// 2-Step division per Section 4.1 & 4.4:
	// Step 1: F1 part = Truncate6(P * R1 / 100), F0 keeps remainder
	f1Part := entity.Truncate6(p.Mul(r1Ag.Rate).Div(entity.Hundred))
	f0Part := p.Sub(f1Part)

	// Step 2: F2 part = Truncate6(f1Part * R2 / 100), F1 keeps remainder
	f2Part := entity.Truncate6(f1Part.Mul(r2Ag.Rate).Div(entity.Hundred))
	f1PartFinal := f1Part.Sub(f2Part)

	return &CommissionSplitResult{
		F0UserID:      f0ID,
		F0Amount:      f0Part,
		F1UserID:      &f1ID,
		F1Amount:      f1PartFinal,
		F2UserID:      &trader.ID,
		F2Amount:      f2Part,
		R1AgreementID: &r1Ag.ID,
		R2AgreementID: &r2Ag.ID,
		R1Rate:        &r1Ag.Rate,
		R2Rate:        &r2Ag.Rate,
	}, nil
}

// tenantF0Keeps gives the whole rebate to the tenant's single F0.
func (s *affiliateService) tenantF0Keeps(ctx context.Context, tenantID uuid.UUID, p decimal.Decimal) (*CommissionSplitResult, error) {
	f0, err := s.tenantUserRepo.FindF0ByTenant(ctx, tenantID)
	if errors.Is(err, repository.ErrTenantUserNotFound) {
		return nil, ErrF0NotFound
	}
	if err != nil {
		return nil, err
	}
	return &CommissionSplitResult{F0UserID: f0.ID, F0Amount: p}, nil
}

func (s *affiliateService) postCommissionToWallet(
	ctx context.Context,
	tenantID, tenantUserID uuid.UUID,
	amount decimal.Decimal,
	commTxID uuid.UUID,
) error {
	var wallet *entity.WalletAccount
	var updatedWallet *entity.WalletAccount
	var lastErr error

	for attempt := range 5 {
		w, err := s.walletRepo.GetOrCreate(ctx, tenantID, tenantUserID, contracts.CurrencyUSD)
		if err != nil {
			return err
		}
		wallet = w

		// Update balance atomically: AvailableBalance += amount
		updatedWallet, err = s.walletRepo.UpdateBalances(ctx, wallet.ID, wallet.RowVersion, amount, decimal.Zero, decimal.Zero)
		if err == nil {
			lastErr = nil
			break
		}
		if errors.Is(err, repository.ErrOptimisticLockFailed) {
			lastErr = err
			time.Sleep(time.Duration(10*(attempt+1)) * time.Millisecond)
			continue
		}
		return err
	}
	if lastErr != nil {
		return fmt.Errorf("post commission to wallet failed after retries: %w", lastErr)
	}
	// Write immutable ledger entry
	ledger := &entity.WalletLedger{
		ID:              uuid.New(),
		TenantID:        tenantID,
		WalletAccountID: wallet.ID,
		Type:            entity.LedgerTypeCommission,
		Amount:          amount,
		AvailableBefore: wallet.AvailableBalance,
		AvailableAfter:  updatedWallet.AvailableBalance,
		PendingBefore:   wallet.PendingBalance,
		PendingAfter:    updatedWallet.PendingBalance,
		ReferenceType:   entity.LedgerRefCommissionTx,
		ReferenceID:     commTxID,
		CreatedAt:       time.Now().UTC(),
	}
	return s.walletRepo.CreateLedger(ctx, ledger)
}

func (s *affiliateService) ProcessClawback(ctx context.Context, cmd IngestClawbackCommand) (*entity.Transaction, []*entity.CommissionTransaction, error) {
	if cmd.TenantID == uuid.Nil || cmd.ExternalTransactionID == "" || cmd.OriginalExternalTransactionID == "" {
		return nil, nil, ErrInvalidTradeInput
	}

	recallAmount := cmd.RecallAmount
	if cmd.Currency == "USC" {
		recallAmount = cmd.RecallAmount.Div(decimal.NewFromInt(100))
	}
	recallAmount = entity.Truncate6(recallAmount)
	if !recallAmount.IsPositive() {
		return nil, nil, fmt.Errorf("%w: clawback amount must be positive", ErrInvalidTradeInput)
	}

	var clawbackTx *entity.Transaction
	var commTxs []*entity.CommissionTransaction

	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		// Idempotency: check if clawback already processed
		existing, err := s.txRepo.FindByExternalID(txCtx, cmd.TenantID, cmd.ExternalTransactionID)
		if err == nil && existing != nil {
			clawbackTx = existing
			commTxs, _ = s.commRepo.FindByTransactionID(txCtx, existing.ID)
			return nil
		}

		// Find original trade
		origTx, err := s.txRepo.FindByExternalID(txCtx, cmd.TenantID, cmd.OriginalExternalTransactionID)
		if err != nil {
			return ErrOriginalTradeNotFound
		}

		// The broker can recall in several statements, never more than was paid.
		alreadyRecalled, err := s.txRepo.SumClawbackUsd(txCtx, origTx.ID)
		if err != nil {
			return err
		}
		if alreadyRecalled.Add(recallAmount).GreaterThan(origTx.RebateUsd) {
			return fmt.Errorf("%w: original %s, already recalled %s, requested %s",
				ErrClawbackExceedsOriginal, origTx.RebateUsd, alreadyRecalled, recallAmount)
		}

		// Find original commission slices
		origComms, err := s.commRepo.FindOriginalCommissionTransactions(txCtx, origTx.ID)
		if err != nil || len(origComms) == 0 {
			return errors.New("no original commission slices found to reverse")
		}

		// Create CLAWBACK Transaction record (RebateAmount and RebateUsd stored as negative)
		negativeRebate := recallAmount.Neg()
		clawbackTx = &entity.Transaction{
			ID:                    uuid.New(),
			TenantID:              cmd.TenantID,
			TenantUserID:          origTx.TenantUserID,
			TradingAccountID:      origTx.TradingAccountID,
			ExternalTransactionID: cmd.ExternalTransactionID,
			Type:                  entity.TransactionTypeClawback,
			OriginalTransactionID: &origTx.ID,
			Symbol:                origTx.Symbol,
			Lots:                  decimal.Zero,
			CloseTime:             origTx.CloseTime, // retain original close time for auditing
			RebateAmount:          negativeRebate,
			RebateCurrency:        contracts.CurrencyUSD,
			RebateUsd:             negativeRebate,
			Status:                entity.TransactionStatusProcessed,
			ReceivedAt:            time.Now().UTC(),
		}
		if err := s.txRepo.Create(txCtx, clawbackTx); err != nil {
			return err
		}

		// Per Section 4.5:
		// Reverse proportionally using original rates (R1Used, R2Used)
		var r1Used, r2Used *decimal.Decimal
		var f0Comm, f1Comm, f2Comm *entity.CommissionTransaction

		for _, c := range origComms {
			switch c.Role {
			case entity.RoleF0:
				f0Comm = c
				r1Used = c.R1Used
			case entity.RoleF1:
				f1Comm = c
				if r1Used == nil {
					r1Used = c.R1Used
				}
				r2Used = c.R2Used
			case entity.RoleF2:
				f2Comm = c
				if r2Used == nil {
					r2Used = c.R2Used
				}
			}
		}

		commTxs = make([]*entity.CommissionTransaction, 0, len(origComms))

		// If rates were used, calculate clawback slices identically to original formula
		if r1Used != nil {
			// Step 1: F1 clawback = Truncate6(recallAmount * R1 / 100), F0 gets remainder
			f1Claw := entity.Truncate6(recallAmount.Mul(*r1Used).Div(entity.Hundred))
			f0Claw := recallAmount.Sub(f1Claw)

			var f2Claw decimal.Decimal
			var f1ClawFinal decimal.Decimal = f1Claw

			if r2Used != nil && f2Comm != nil {
				// Step 2: F2 clawback = Truncate6(f1Claw * R2 / 100), F1 gets remainder
				f2Claw = entity.Truncate6(f1Claw.Mul(*r2Used).Div(entity.Hundred))
				f1ClawFinal = f1Claw.Sub(f2Claw)
			}

			// 1. F0 deduction
			f0Rev := &entity.CommissionTransaction{
				ID:                      uuid.New(),
				TenantID:                cmd.TenantID,
				TransactionID:           clawbackTx.ID,
				BeneficiaryTenantUserID: f0Comm.BeneficiaryTenantUserID,
				Role:                    entity.RoleF0,
				R1AgreementID:           f0Comm.R1AgreementID,
				R2AgreementID:           f0Comm.R2AgreementID,
				R1Used:                  r1Used,
				R2Used:                  r2Used,
				BaseAmount:              negativeRebate,
				CommissionAmount:        f0Claw.Neg(), // negative
				Currency:                contracts.CurrencyUSD,
				Status:                  entity.CommissionStatusPosted,
				ReversalOfID:            &f0Comm.ID,
			}
			commTxs = append(commTxs, f0Rev)
			if err := s.postClawbackToWallet(txCtx, cmd.TenantID, f0Comm.BeneficiaryTenantUserID, f0Claw, f0Rev.ID); err != nil {
				return err
			}

			// 2. F1 deduction
			if f1Comm != nil {
				f1Rev := &entity.CommissionTransaction{
					ID:                      uuid.New(),
					TenantID:                cmd.TenantID,
					TransactionID:           clawbackTx.ID,
					BeneficiaryTenantUserID: f1Comm.BeneficiaryTenantUserID,
					Role:                    entity.RoleF1,
					R1AgreementID:           f1Comm.R1AgreementID,
					R2AgreementID:           f1Comm.R2AgreementID,
					R1Used:                  r1Used,
					R2Used:                  r2Used,
					BaseAmount:              negativeRebate,
					CommissionAmount:        f1ClawFinal.Neg(), // negative
					Currency:                contracts.CurrencyUSD,
					Status:                  entity.CommissionStatusPosted,
					ReversalOfID:            &f1Comm.ID,
				}
				commTxs = append(commTxs, f1Rev)
				if err := s.postClawbackToWallet(txCtx, cmd.TenantID, f1Comm.BeneficiaryTenantUserID, f1ClawFinal, f1Rev.ID); err != nil {
					return err
				}
			}

			// 3. F2 deduction
			if f2Comm != nil {
				f2Rev := &entity.CommissionTransaction{
					ID:                      uuid.New(),
					TenantID:                cmd.TenantID,
					TransactionID:           clawbackTx.ID,
					BeneficiaryTenantUserID: f2Comm.BeneficiaryTenantUserID,
					Role:                    entity.RoleF2,
					R1AgreementID:           f2Comm.R1AgreementID,
					R2AgreementID:           f2Comm.R2AgreementID,
					R1Used:                  r1Used,
					R2Used:                  r2Used,
					BaseAmount:              negativeRebate,
					CommissionAmount:        f2Claw.Neg(), // negative
					Currency:                contracts.CurrencyUSD,
					Status:                  entity.CommissionStatusPosted,
					ReversalOfID:            &f2Comm.ID,
				}
				commTxs = append(commTxs, f2Rev)
				if err := s.postClawbackToWallet(txCtx, cmd.TenantID, f2Comm.BeneficiaryTenantUserID, f2Claw, f2Rev.ID); err != nil {
					return err
				}
			}
		} else {
			// Single beneficiary (F0 only)
			single := origComms[0]
			rev := &entity.CommissionTransaction{
				ID:                      uuid.New(),
				TenantID:                cmd.TenantID,
				TransactionID:           clawbackTx.ID,
				BeneficiaryTenantUserID: single.BeneficiaryTenantUserID,
				Role:                    single.Role,
				BaseAmount:              negativeRebate,
				CommissionAmount:        recallAmount.Neg(),
				Currency:                contracts.CurrencyUSD,
				Status:                  entity.CommissionStatusPosted,
				ReversalOfID:            &single.ID,
			}
			commTxs = append(commTxs, rev)
			if err := s.postClawbackToWallet(txCtx, cmd.TenantID, single.BeneficiaryTenantUserID, recallAmount, rev.ID); err != nil {
				return err
			}
		}

		return s.commRepo.CreateCommissionTransactions(txCtx, commTxs)
	})

	return clawbackTx, commTxs, err
}

func (s *affiliateService) postClawbackToWallet(
	ctx context.Context,
	tenantID, tenantUserID uuid.UUID,
	deductAmount decimal.Decimal,
	commTxID uuid.UUID,
) error {
	var wallet *entity.WalletAccount
	var updatedWallet *entity.WalletAccount
	var lastErr error

	for attempt := range 5 {
		w, err := s.walletRepo.GetOrCreate(ctx, tenantID, tenantUserID, contracts.CurrencyUSD)
		if err != nil {
			return err
		}
		wallet = w

		// Update balance: AvailableBalance -= deductAmount (can go negative!)
		updatedWallet, err = s.walletRepo.UpdateBalances(ctx, wallet.ID, wallet.RowVersion, deductAmount.Neg(), decimal.Zero, decimal.Zero)
		if err == nil {
			lastErr = nil
			break
		}
		if errors.Is(err, repository.ErrOptimisticLockFailed) {
			lastErr = err
			time.Sleep(time.Duration(10*(attempt+1)) * time.Millisecond)
			continue
		}
		return err
	}
	if lastErr != nil {
		return fmt.Errorf("post clawback to wallet failed after retries: %w", lastErr)
	}
	// Write immutable ledger entry
	ledger := &entity.WalletLedger{
		ID:              uuid.New(),
		TenantID:        tenantID,
		WalletAccountID: wallet.ID,
		Type:            entity.LedgerTypeClawback,
		Amount:          deductAmount, // stored positive
		AvailableBefore: wallet.AvailableBalance,
		AvailableAfter:  updatedWallet.AvailableBalance,
		PendingBefore:   wallet.PendingBalance,
		PendingAfter:    updatedWallet.PendingBalance,
		ReferenceType:   entity.LedgerRefCommissionTx,
		ReferenceID:     commTxID,
		CreatedAt:       time.Now().UTC(),
	}
	return s.walletRepo.CreateLedger(ctx, ledger)
}
