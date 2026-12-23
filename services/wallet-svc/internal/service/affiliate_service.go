package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

var (
	// Permanent errors: retrying the same message can never succeed.
	ErrInvalidTradeInput       = errors.New("invalid trade input")
	ErrClawbackExceedsOriginal = errors.New("clawback exceeds the rebate still left on the original trade")
	ErrTraderTenantMismatch    = errors.New("trader does not belong to the trade's tenant")
	ErrTransactionConflict     = errors.New("transaction id already used by a different transaction")
	ErrInvalidCurrency         = errors.New("currency must be USD or USC")
	ErrClawbackCurrency        = errors.New("clawback currency differs from the original trade")
	ErrTradingAccountMismatch  = errors.New("trading account does not match the trade's tenant and member")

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
		errors.Is(err, ErrTraderTenantMismatch) ||
		errors.Is(err, ErrTransactionConflict) ||
		errors.Is(err, ErrInvalidCurrency) ||
		errors.Is(err, ErrClawbackCurrency) ||
		errors.Is(err, ErrTradingAccountMismatch)
}

// Column sizes of transactions.external_transaction_id and symbol, and its largest amounts.
const (
	maxExternalTransactionID = 120
	maxSymbol                = 20
)

var (
	maxRebateAmount = decimal.New(1, 14)
	maxLots         = decimal.New(1, 10)
)

// toUSD accepts only the currencies of the broker contract and returns the normalised code with the USD value.
func toUSD(currency string, amount decimal.Decimal) (string, decimal.Decimal, error) {
	switch code := strings.ToUpper(strings.TrimSpace(currency)); code {
	case contracts.CurrencyUSD:
		return code, entity.Truncate6(amount), nil
	case contracts.CurrencyUSC: // cent account: 100 USC = 1 USD
		return code, entity.Truncate6(amount.Div(entity.Hundred)), nil
	default:
		return "", decimal.Zero, ErrInvalidCurrency
	}
}

func validExternalID(id string) bool {
	return strings.TrimSpace(id) != "" && utf8.RuneCountInString(id) <= maxExternalTransactionID && !strings.ContainsRune(id, 0) && utf8.ValidString(id)
}

type IngestTradeCommand struct {
	TenantID uuid.UUID
	// TenantUserID is nil when the account has no Zentrix member yet.
	TenantUserID *uuid.UUID
	// AllowLateClaim accepts a nil member on an owned account: a broker event may predate the owner's first login.
	AllowLateClaim        bool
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
	TenantID                      uuid.UUID
	ExternalTransactionID         string
	OriginalExternalTransactionID string
	CloseTime                     time.Time
	RecallAmount                  decimal.Decimal // Positive amount being recalled by broker
	Currency                      string          // "USD" or "USC"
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

// AffiliateOption configures optional AffiliateService behaviour.
type AffiliateOption func(*affiliateService)

// WithAffiliateMetrics attaches Prometheus collectors to AffiliateService.
func WithAffiliateMetrics(m *telemetry.Metrics) AffiliateOption {
	return func(s *affiliateService) {
		if m == nil {
			return
		}
		s.tradesTotal = m.GetOrCreateCounterVec(prometheus.CounterOpts{
			Name: "zentrix_wallet_trades_ingested_total",
			Help: "Total ingested broker trades partitioned by status.",
		}, []string{"status"})
		s.clawbacksTotal = m.GetOrCreateCounterVec(prometheus.CounterOpts{
			Name: "zentrix_wallet_clawbacks_total",
			Help: "Total broker clawbacks partitioned by status.",
		}, []string{"status"})
		s.commissionDuration = m.GetOrCreateHistogramVec(prometheus.HistogramOpts{
			Name:    "zentrix_wallet_commission_duration_seconds",
			Help:    "Commission calculation and ledger posting duration in seconds.",
			Buckets: telemetry.DurationBuckets,
		}, []string{"operation"})
		for _, st := range []string{"success", "error"} {
			s.tradesTotal.WithLabelValues(st)
			s.clawbacksTotal.WithLabelValues(st)
		}
	}
}

type affiliateService struct {
	txManager      repository.TransactionManager
	tenantUserRepo repository.TenantUserRepository
	agreementRepo  repository.AgreementRepository
	txRepo         repository.TransactionRepository
	commRepo       repository.CommissionRepository
	walletRepo     repository.WalletRepository
	accountRepo    repository.TradingAccountRepository

	tradesTotal        *prometheus.CounterVec
	clawbacksTotal     *prometheus.CounterVec
	commissionDuration *prometheus.HistogramVec
}

func NewAffiliateService(
	txManager repository.TransactionManager,
	tenantUserRepo repository.TenantUserRepository,
	agreementRepo repository.AgreementRepository,
	txRepo repository.TransactionRepository,
	commRepo repository.CommissionRepository,
	walletRepo repository.WalletRepository,
	accountRepo repository.TradingAccountRepository,
	opts ...AffiliateOption,
) AffiliateService {
	s := &affiliateService{
		txManager:      txManager,
		tenantUserRepo: tenantUserRepo,
		agreementRepo:  agreementRepo,
		txRepo:         txRepo,
		commRepo:       commRepo,
		walletRepo:     walletRepo,
		accountRepo:    accountRepo,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func (s *affiliateService) observeAffiliate(op string, counter *prometheus.CounterVec, started time.Time, err error) {
	if s.commissionDuration != nil {
		s.commissionDuration.WithLabelValues(op).Observe(time.Since(started).Seconds())
	}
	if counter != nil {
		status := "success"
		if err != nil {
			status = "error"
		}
		counter.WithLabelValues(status).Inc()
	}
}

func (s *affiliateService) ProcessTrade(ctx context.Context, cmd IngestTradeCommand) (*entity.Transaction, []*entity.CommissionTransaction, error) {
	started := time.Now()
	tx, comms, err := s.processTrade(ctx, cmd)
	s.observeAffiliate("trade", s.tradesTotal, started, err)
	return tx, comms, err
}

func (s *affiliateService) processTrade(ctx context.Context, cmd IngestTradeCommand) (*entity.Transaction, []*entity.CommissionTransaction, error) {
	if cmd.TenantID == uuid.Nil || cmd.TradingAccountID == uuid.Nil || !validExternalID(cmd.ExternalTransactionID) || utf8.RuneCountInString(cmd.Symbol) > maxSymbol || cmd.CloseTime.IsZero() {
		return nil, nil, ErrInvalidTradeInput
	}

	// broker-data-contract 4.3: rebate_amount >= 0; recalls arrive as clawbacks.
	if cmd.RebateAmount.IsNegative() {
		return nil, nil, fmt.Errorf("%w: rebate amount must not be negative", ErrInvalidTradeInput)
	}

	if cmd.RebateAmount.GreaterThanOrEqual(maxRebateAmount) || cmd.Lots.IsNegative() || cmd.Lots.GreaterThanOrEqual(maxLots) {
		return nil, nil, fmt.Errorf("%w: rebate amount or lots out of range", ErrInvalidTradeInput)
	}
	currency, rebateUsd, err := toUSD(cmd.RebateCurrency, cmd.RebateAmount)
	if err != nil {
		return nil, nil, err
	}

	var transaction *entity.Transaction
	var commTxs []*entity.CommissionTransaction
	same := func(t *entity.Transaction) bool {
		return t.Type == entity.TransactionTypeTrade && t.TradingAccountID == cmd.TradingAccountID && t.RebateUsd.Equal(rebateUsd)
	}

	err = s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		var err error
		if transaction, commTxs, err = s.findProcessed(txCtx, cmd.TenantID, cmd.ExternalTransactionID, same); err != nil || transaction != nil {
			return err
		}

		if err := s.checkAccountOwner(txCtx, cmd); err != nil {
			return err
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

		// A zero-rebate trade is still recorded for volume/history, with nothing to split.
		split := &CommissionSplitResult{}
		if rebateUsd.IsPositive() {
			split, err = s.calculateTradeSplit(txCtx, trader, cmd.TenantID, rebateUsd, cmd.CloseTime)
			if err != nil {
				return err
			}
		}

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
			RebateCurrency:        currency,
			RebateUsd:             rebateUsd,
			Status:                entity.TransactionStatusProcessed,
			ReceivedAt:            time.Now().UTC(),
		}
		err = s.txRepo.Create(txCtx, transaction)
		if errors.Is(err, repository.ErrTransactionExists) {
			transaction, commTxs, err = s.findProcessed(txCtx, cmd.TenantID, cmd.ExternalTransactionID, same)
			return err
		}
		if err != nil {
			return err
		}

		commTxs = make([]*entity.CommissionTransaction, 0, 3)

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

// findProcessed returns the transaction already stored under an external id, nil if none, or a conflict if it is a different one.
func (s *affiliateService) findProcessed(
	ctx context.Context,
	tenantID uuid.UUID,
	externalID string,
	same func(*entity.Transaction) bool,
) (*entity.Transaction, []*entity.CommissionTransaction, error) {
	existing, err := s.txRepo.FindByExternalID(ctx, tenantID, externalID)
	if errors.Is(err, repository.ErrTransactionNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if !same(existing) {
		return nil, nil, fmt.Errorf("%w: %s", ErrTransactionConflict, externalID)
	}
	comms, err := s.commRepo.FindByTransactionID(ctx, existing.ID)
	return existing, comms, err
}

// checkAccountOwner refuses a trade whose account belongs to another tenant or to a member other than the one named.
func (s *affiliateService) checkAccountOwner(ctx context.Context, cmd IngestTradeCommand) error {
	owner, err := s.accountRepo.FindOwner(ctx, cmd.TradingAccountID)
	if err != nil && !errors.Is(err, repository.ErrTradingAccountNotFound) {
		return err
	}
	ok := err == nil && owner.TenantID == cmd.TenantID
	switch {
	case !ok:
	case cmd.TenantUserID == nil:
		ok = owner.TenantUserID == nil || cmd.AllowLateClaim
	default:
		ok = owner.TenantUserID != nil && *owner.TenantUserID == *cmd.TenantUserID
	}
	if !ok {
		return fmt.Errorf("%w: account %s, ticket %s", ErrTradingAccountMismatch, cmd.TradingAccountID, cmd.ExternalTransactionID)
	}
	return nil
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
		// Section 2: a trade closed before the user joined the tree is not split.
		if trader.LinkedAt != nil && closeTime.Before(trader.LinkedAt.Truncate(time.Second)) {
			return &CommissionSplitResult{F0UserID: f0ID, F0Amount: p}, nil
		}
		r1Ag, err := s.effectiveR1(ctx, tenantID, f0ID, trader.ID, closeTime)
		if err != nil {
			return nil, fmt.Errorf("lookup R1 for F1 self-trade: %w", err)
		}

		// Step 1 calculation
		f1Amount := entity.Truncate6(p.Mul(agreementRate(r1Ag)).Div(entity.Hundred))
		f0Amount := p.Sub(f1Amount)

		res := &CommissionSplitResult{
			F0UserID: f0ID,
			F0Amount: f0Amount,
			F1UserID: &trader.ID,
			F1Amount: f1Amount,
		}
		if r1Ag != nil {
			res.R1AgreementID, res.R1Rate = &r1Ag.ID, &r1Ag.Rate
		}
		return res, nil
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
	r1Ag, err := s.effectiveR1(ctx, tenantID, f0ID, f1ID, closeTime)
	if err != nil {
		return nil, fmt.Errorf("lookup R1 agreement at %s: %w", closeTime, err)
	}

	r2Ag, err := s.effectiveR2(ctx, tenantID, f1ID, closeTime)
	if err != nil {
		return nil, fmt.Errorf("lookup R2 agreement at %s: %w", closeTime, err)
	}

	// 2-Step division per Section 4.1 & 4.4:
	// Step 1: F1 part = Truncate6(P * R1 / 100), F0 keeps remainder
	f1Part := entity.Truncate6(p.Mul(agreementRate(r1Ag)).Div(entity.Hundred))
	f0Part := p.Sub(f1Part)

	// Step 2: F2 part = Truncate6(f1Part * R2 / 100), F1 keeps remainder
	f2Part := entity.Truncate6(f1Part.Mul(agreementRate(r2Ag)).Div(entity.Hundred))
	f1PartFinal := f1Part.Sub(f2Part)

	res := &CommissionSplitResult{
		F0UserID: f0ID,
		F0Amount: f0Part,
		F1UserID: &f1ID,
		F1Amount: f1PartFinal,
		F2UserID: &trader.ID,
		F2Amount: f2Part,
	}
	if r1Ag != nil {
		res.R1AgreementID, res.R1Rate = &r1Ag.ID, &r1Ag.Rate
	}
	if r2Ag != nil {
		res.R2AgreementID, res.R2Rate = &r2Ag.ID, &r2Ag.Rate
	}
	return res, nil
}

// effectiveR1 returns the R1 in force at closeTime, or nil when none was set yet.
func (s *affiliateService) effectiveR1(ctx context.Context, tenantID, f0ID, f1ID uuid.UUID, closeTime time.Time) (*entity.CommissionAgreement, error) {
	ag, err := s.agreementRepo.FindEffectiveR1(ctx, tenantID, f0ID, f1ID, closeTime)
	if errors.Is(err, repository.ErrAgreementNotFound) {
		return nil, nil
	}
	return ag, err
}

// effectiveR2 returns the R2 in force at closeTime, or nil when none was set yet.
func (s *affiliateService) effectiveR2(ctx context.Context, tenantID, f1ID uuid.UUID, closeTime time.Time) (*entity.CommissionAgreement, error) {
	ag, err := s.agreementRepo.FindEffectiveR2(ctx, tenantID, f1ID, closeTime)
	if errors.Is(err, repository.ErrAgreementNotFound) {
		return nil, nil
	}
	return ag, err
}

// agreementRate treats "no agreement at close time" as 0%: the upline keeps the share (Section 3).
func agreementRate(ag *entity.CommissionAgreement) decimal.Decimal {
	if ag == nil {
		return decimal.Zero
	}
	return ag.Rate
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
	// Create-or-credit in one statement: AvailableBalance += amount
	updatedWallet, err := s.walletRepo.ApplyAvailableDelta(ctx, tenantID, tenantUserID, contracts.CurrencyUSD, amount)
	if err != nil {
		return fmt.Errorf("post commission to wallet failed: %w", err)
	}

	ledger := &entity.WalletLedger{
		ID:              uuid.New(),
		TenantID:        tenantID,
		WalletAccountID: updatedWallet.ID,
		Type:            entity.LedgerTypeCommission,
		Amount:          amount,
		AvailableBefore: updatedWallet.AvailableBalance.Sub(amount),
		AvailableAfter:  updatedWallet.AvailableBalance,
		PendingBefore:   updatedWallet.PendingBalance,
		PendingAfter:    updatedWallet.PendingBalance,
		ReferenceType:   entity.LedgerRefCommissionTx,
		ReferenceID:     commTxID,
		CreatedAt:       time.Now().UTC(),
	}
	return s.walletRepo.CreateLedger(ctx, ledger)
}

func (s *affiliateService) ProcessClawback(ctx context.Context, cmd IngestClawbackCommand) (*entity.Transaction, []*entity.CommissionTransaction, error) {
	started := time.Now()
	tx, comms, err := s.processClawback(ctx, cmd)
	s.observeAffiliate("clawback", s.clawbacksTotal, started, err)
	return tx, comms, err
}

func (s *affiliateService) processClawback(ctx context.Context, cmd IngestClawbackCommand) (*entity.Transaction, []*entity.CommissionTransaction, error) {
	if cmd.TenantID == uuid.Nil || !validExternalID(cmd.ExternalTransactionID) || !validExternalID(cmd.OriginalExternalTransactionID) {
		return nil, nil, ErrInvalidTradeInput
	}

	currency, recallAmount, err := toUSD(cmd.Currency, cmd.RecallAmount)
	if err != nil {
		return nil, nil, err
	}
	if !recallAmount.IsPositive() {
		return nil, nil, fmt.Errorf("%w: clawback amount must be positive", ErrInvalidTradeInput)
	}

	var clawbackTx *entity.Transaction
	var commTxs []*entity.CommissionTransaction

	err = s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		// Lock order: original trade -> wallets F0, F1, F2; withdrawals never lock a trade.
		origTx, err := s.txRepo.FindByExternalIDForUpdate(txCtx, cmd.TenantID, cmd.OriginalExternalTransactionID)
		if errors.Is(err, repository.ErrTransactionNotFound) {
			return ErrOriginalTradeNotFound
		}
		if err != nil {
			return err
		}
		if origTx.Type != entity.TransactionTypeTrade {
			return fmt.Errorf("%w: %s is not a trade", ErrTransactionConflict, cmd.OriginalExternalTransactionID)
		}
		if !strings.EqualFold(strings.TrimSpace(origTx.RebateCurrency), currency) {
			return ErrClawbackCurrency
		}

		same := func(t *entity.Transaction) bool {
			return t.Type == entity.TransactionTypeClawback && t.OriginalTransactionID != nil &&
				*t.OriginalTransactionID == origTx.ID && t.RebateUsd.Equal(recallAmount.Neg())
		}
		if clawbackTx, commTxs, err = s.findProcessed(txCtx, cmd.TenantID, cmd.ExternalTransactionID, same); err != nil || clawbackTx != nil {
			return err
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
			// The same recall would have waited for the lock above, so this id went to something else.
			if errors.Is(err, repository.ErrTransactionExists) {
				return fmt.Errorf("%w: %s", ErrTransactionConflict, cmd.ExternalTransactionID)
			}
			return err
		}

		// Section 4.5: reverse with the original rates; every slice of a trade carries the same rates.
		var r1Used, r2Used *decimal.Decimal
		slices := make(map[string]*entity.CommissionTransaction, len(origComms))
		for _, c := range origComms {
			slices[c.Role] = c
			if c.R1Used != nil {
				r1Used = c.R1Used
			}
			if c.R2Used != nil {
				r2Used = c.R2Used
			}
		}

		commTxs = make([]*entity.CommissionTransaction, 0, len(origComms))

		if r1Used == nil {
			// Single beneficiary (F0 kept 100%)
			rev, err := s.reverseSlice(txCtx, clawbackTx, origComms[0], recallAmount, nil, nil)
			if err != nil {
				return err
			}
			commTxs = append(commTxs, rev)
			return s.commRepo.CreateCommissionTransactions(txCtx, commTxs)
		}

		for _, share := range clawbackShares(recallAmount, *r1Used, r2Used) {
			if !share.amount.IsPositive() {
				continue
			}
			orig := slices[share.role]
			if orig == nil {
				return fmt.Errorf("clawback share %s for role %s has no original commission slice", share.amount, share.role)
			}
			rev, err := s.reverseSlice(txCtx, clawbackTx, orig, share.amount, r1Used, r2Used)
			if err != nil {
				return err
			}
			commTxs = append(commTxs, rev)
		}

		return s.commRepo.CreateCommissionTransactions(txCtx, commTxs)
	})

	return clawbackTx, commTxs, err
}

type clawbackShare struct {
	role   string
	amount decimal.Decimal
}

// clawbackShares splits a recall exactly like the original trade (Sections 4.4, 4.5).
func clawbackShares(recall, r1 decimal.Decimal, r2 *decimal.Decimal) []clawbackShare {
	f1Claw := entity.Truncate6(recall.Mul(r1).Div(entity.Hundred))
	f2Claw := decimal.Zero
	if r2 != nil {
		f2Claw = entity.Truncate6(f1Claw.Mul(*r2).Div(entity.Hundred))
	}
	return []clawbackShare{
		{entity.RoleF0, recall.Sub(f1Claw)},
		{entity.RoleF1, f1Claw.Sub(f2Claw)},
		{entity.RoleF2, f2Claw},
	}
}

func (s *affiliateService) reverseSlice(
	ctx context.Context,
	clawbackTx *entity.Transaction,
	orig *entity.CommissionTransaction,
	amount decimal.Decimal,
	r1Used, r2Used *decimal.Decimal,
) (*entity.CommissionTransaction, error) {
	rev := &entity.CommissionTransaction{
		ID:                      uuid.New(),
		TenantID:                clawbackTx.TenantID,
		TransactionID:           clawbackTx.ID,
		BeneficiaryTenantUserID: orig.BeneficiaryTenantUserID,
		Role:                    orig.Role,
		R1AgreementID:           orig.R1AgreementID,
		R2AgreementID:           orig.R2AgreementID,
		R1Used:                  r1Used,
		R2Used:                  r2Used,
		BaseAmount:              clawbackTx.RebateUsd,
		CommissionAmount:        amount.Neg(),
		Currency:                contracts.CurrencyUSD,
		Status:                  entity.CommissionStatusPosted,
		ReversalOfID:            &orig.ID,
	}
	if err := s.postClawbackToWallet(ctx, clawbackTx.TenantID, orig.BeneficiaryTenantUserID, amount, rev.ID); err != nil {
		return nil, err
	}
	return rev, nil
}

func (s *affiliateService) postClawbackToWallet(
	ctx context.Context,
	tenantID, tenantUserID uuid.UUID,
	deductAmount decimal.Decimal,
	commTxID uuid.UUID,
) error {
	// Create-or-debit in one statement: AvailableBalance -= deductAmount (can go negative!)
	updatedWallet, err := s.walletRepo.ApplyAvailableDelta(ctx, tenantID, tenantUserID, contracts.CurrencyUSD, deductAmount.Neg())
	if err != nil {
		return fmt.Errorf("post clawback to wallet failed: %w", err)
	}

	ledger := &entity.WalletLedger{
		ID:              uuid.New(),
		TenantID:        tenantID,
		WalletAccountID: updatedWallet.ID,
		Type:            entity.LedgerTypeClawback,
		Amount:          deductAmount, // stored positive
		AvailableBefore: updatedWallet.AvailableBalance.Add(deductAmount),
		AvailableAfter:  updatedWallet.AvailableBalance,
		PendingBefore:   updatedWallet.PendingBalance,
		PendingAfter:    updatedWallet.PendingBalance,
		ReferenceType:   entity.LedgerRefCommissionTx,
		ReferenceID:     commTxID,
		CreatedAt:       time.Now().UTC(),
	}
	return s.walletRepo.CreateLedger(ctx, ledger)
}
