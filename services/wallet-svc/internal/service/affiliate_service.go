package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

var (
	// Permanent errors: waiting for the same message to succeed is pointless.
	ErrInvalidTradeInput       = errors.New("invalid trade input")
	ErrClawbackExceedsOriginal = errors.New("clawback exceeds the rebate still left on the original trade")
	ErrTraderTenantMismatch    = errors.New("trader does not belong to the trade's tenant")
	ErrTransactionConflict     = errors.New("transaction id already used by a different transaction")
	ErrInvalidCurrency         = errors.New("currency must be USD or USC")
	ErrClawbackCurrency        = errors.New("clawback currency differs from the original trade")
	ErrTradingAccountMismatch  = errors.New("trading account does not match the trade's tenant and member")
	// ErrOriginalTradeNotFound counts as permanent because a trade always precedes its recall in the account's queue;
	// IngestFailureService.ApplyRecalls runs the recall if the trade still arrives.
	ErrOriginalTradeNotFound = errors.New("original trade not received")

	// ErrUplineNotF1 is a recorded tree that contradicts itself. No retry can mend it, and it must not hold back the account.
	ErrUplineNotF1 = errors.New("the trader's upline was no F1 at close time")
	// ErrOriginalTradePending refuses the recall of a trade nobody was paid for yet; it is applied once the trade is split.
	ErrOriginalTradePending = errors.New("original trade waits for its trader's place in the tree")
)

// IsPermanent reports whether the queue should record the event and move on instead of retrying it.
func IsPermanent(err error) bool {
	return errors.Is(err, ErrInvalidTradeInput) ||
		errors.Is(err, ErrClawbackExceedsOriginal) ||
		errors.Is(err, ErrTraderTenantMismatch) ||
		errors.Is(err, ErrTransactionConflict) ||
		errors.Is(err, ErrInvalidCurrency) ||
		errors.Is(err, ErrClawbackCurrency) ||
		errors.Is(err, ErrTradingAccountMismatch) ||
		errors.Is(err, ErrOriginalTradeNotFound) ||
		errors.Is(err, ErrOriginalTradePending) ||
		errors.Is(err, ErrUplineNotF1) ||
		isDataException(err)
}

// isDataException is SQLSTATE class 22: a value its column cannot hold, such as a NUL character.
func isDataException(err error) bool {
	return strings.HasPrefix(database.PgErrorCode(err), "22")
}

// Column sizes of transactions.external_transaction_id and symbol, and its largest amounts.
const (
	maxExternalTransactionID = 120
	maxSymbol                = 20
	maxClawbackReason        = 32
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
	// AllowLateClaim gives a trade without a member to the account's owner: a broker event may predate his first login.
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
	RecallAmount                  decimal.Decimal // Positive amount being recalled by broker
	Currency                      string          // "USD" or "USC"
	Reason                        string          // broker's reason code, optional
	AccountNumber                 string          // account the broker names; empty skips the check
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
	// SplitWaiting splits a PENDING trade once its trader has a place in the tree; it returns nil while he has none or when the
	// trade was split already.
	SplitWaiting(ctx context.Context, tradeID uuid.UUID) (*entity.Transaction, error)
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

// WithAffiliateNotifier tells members about recalls and brokers about new trades.
func WithAffiliateNotifier(n *Notifier) AffiliateOption {
	return func(s *affiliateService) { s.notifier = n }
}

// TreeSyncer applies what the broker reported about its tree (TreeSyncService).
type TreeSyncer interface {
	SyncNew(ctx context.Context, tenantID uuid.UUID) error
}

// PlatformFees knows Zentrix's fee per lot and its wallet (PlatformRepository).
type PlatformFees interface {
	// RateAt is the fee per lot for a trade closed at closeTime, nil when none was set.
	RateAt(ctx context.Context, tenantID uuid.UUID, symbol string, closeTime time.Time) (*decimal.Decimal, error)
	// PostRecall takes the fee of a recall out of the wallet.
	PostRecall(ctx context.Context, clawback *entity.Transaction) error
}

type affiliateService struct {
	txManager      repository.TransactionManager
	tenantUserRepo repository.TenantUserRepository
	agreementRepo  repository.AgreementRepository
	txRepo         repository.TransactionRepository
	commRepo       repository.CommissionRepository
	walletRepo     repository.WalletRepository
	accountRepo    repository.TradingAccountRepository
	platformFees   PlatformFees
	tree           TreeSyncer
	notifier       *Notifier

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
	platformFees PlatformFees,
	tree TreeSyncer,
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
		platformFees:   platformFees,
		tree:           tree,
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

func validSymbol(symbol string) bool {
	return utf8.RuneCountInString(symbol) <= maxSymbol && !strings.ContainsRune(symbol, 0) && utf8.ValidString(symbol)
}

func (cmd IngestTradeCommand) validate() error {
	if cmd.TenantID == uuid.Nil || cmd.TradingAccountID == uuid.Nil || !validExternalID(cmd.ExternalTransactionID) || !validSymbol(cmd.Symbol) || cmd.CloseTime.IsZero() {
		return ErrInvalidTradeInput
	}
	// broker-data-contract 4.3: rebate_amount >= 0; recalls arrive as clawbacks.
	if cmd.RebateAmount.IsNegative() {
		return fmt.Errorf("%w: rebate amount must not be negative", ErrInvalidTradeInput)
	}
	if cmd.RebateAmount.GreaterThanOrEqual(maxRebateAmount) || cmd.Lots.IsNegative() || cmd.Lots.GreaterThanOrEqual(maxLots) {
		return fmt.Errorf("%w: rebate amount or lots out of range", ErrInvalidTradeInput)
	}
	return nil
}

func (s *affiliateService) processTrade(ctx context.Context, cmd IngestTradeCommand) (*entity.Transaction, []*entity.CommissionTransaction, error) {
	if err := cmd.validate(); err != nil {
		return nil, nil, err
	}
	// transactions.lots has 2 decimals: the fee must not depend on whether the trade waited before its split.
	cmd.Lots = cmd.Lots.Round(2)
	currency, rebateUsd, err := toUSD(cmd.RebateCurrency, cmd.RebateAmount)
	if err != nil {
		return nil, nil, err
	}

	// No trade may be split before the tree the broker reported ahead of it is in place.
	if err := s.tree.SyncNew(ctx, cmd.TenantID); err != nil {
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

		// The broker may date a change back, so positions and rates read one after the other must not change in between.
		if err := s.tenantUserRepo.LockTreeShared(txCtx, cmd.TenantID); err != nil {
			return err
		}
		ownerID, err := s.accountOwner(txCtx, cmd)
		if err != nil {
			return err
		}

		var trader *entity.TenantUser
		if ownerID != nil {
			trader, err = s.tenantUserRepo.FindByID(txCtx, *ownerID)
			if err != nil {
				return err
			}
			if trader.TenantID != cmd.TenantID {
				return ErrTraderTenantMismatch
			}
		}

		transaction = &entity.Transaction{
			ID:                    uuid.New(),
			TenantID:              cmd.TenantID,
			TenantUserID:          ownerID,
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
			Status:                entity.TransactionStatusPending,
			ReceivedAt:            time.Now().UTC(),
		}
		// nil keeps the trade waiting: nobody is paid before the broker says whose client the trader is.
		split, err := s.split(txCtx, transaction, trader)
		if err != nil {
			return err
		}
		err = s.txRepo.Create(txCtx, transaction)
		if errors.Is(err, repository.ErrTransactionExists) {
			transaction, commTxs, err = s.findProcessed(txCtx, cmd.TenantID, cmd.ExternalTransactionID, same)
			return err
		}
		if err != nil {
			return err
		}

		if split != nil {
			if commTxs, err = s.payTrade(txCtx, transaction, split); err != nil {
				return err
			}
		}
		return s.notifier.Partner(txCtx, contracts.PartnerEvent{
			Type: contracts.PartnerTradeCreated, TenantID: cmd.TenantID,
			Data: map[string]any{
				"ticket": transaction.ExternalTransactionID, "symbol": transaction.Symbol, "lots": transaction.Lots,
				"rebate_usd": transaction.RebateUsd, "close_time": transaction.CloseTime,
			},
		})
	})

	return transaction, commTxs, err
}

// split decides the platform fee and the shares of a trade and marks it PROCESSED. While its trader has no place in the tree
// it changes nothing and returns nil.
func (s *affiliateService) split(ctx context.Context, trade *entity.Transaction, trader *entity.TenantUser) (*CommissionSplitResult, error) {
	perLot, err := s.platformFees.RateAt(ctx, trade.TenantID, trade.Symbol, trade.CloseTime)
	if err != nil {
		// Brokers can read this text in the ingest failures, so it does not name the fee.
		return nil, fmt.Errorf("prepare split at %s: %w", trade.CloseTime, err)
	}
	fee := decimal.Zero
	if perLot != nil {
		fee = entity.PlatformFee(trade.RebateUsd, trade.Lots, trade.RebateCurrency, *perLot)
	}
	split, err := s.calculateTradeSplit(ctx, trader, trade.RebateUsd.Sub(fee), trade.CloseTime)
	if err != nil || split == nil {
		return nil, err
	}
	trade.PlatformFeeUsd, trade.PlatformFeePerLot, trade.PlatformFeeHeld = fee, perLot, fee.IsPositive()
	trade.Status, trade.F0TenantUserID, trade.F1TenantUserID = entity.TransactionStatusProcessed, &split.F0UserID, split.F1UserID
	return split, nil
}

// payTrade books the shares of a trade on the held balances.
func (s *affiliateService) payTrade(ctx context.Context, trade *entity.Transaction, split *CommissionSplitResult) ([]*entity.CommissionTransaction, error) {
	rows := heldCommissions(trade, split)
	if err := s.postToWallets(ctx, entity.LedgerTypeCommission, rows); err != nil {
		return nil, err
	}
	return rows, s.commRepo.CreateCommissionTransactions(ctx, rows)
}

func (s *affiliateService) SplitWaiting(ctx context.Context, tradeID uuid.UUID) (*entity.Transaction, error) {
	var done *entity.Transaction
	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		trade, err := s.txRepo.FindByID(txCtx, tradeID)
		if err != nil {
			return err
		}
		// The lock order of processTrade: the tree, then the trade, then the wallets.
		if err := s.tenantUserRepo.LockTreeShared(txCtx, trade.TenantID); err != nil {
			return err
		}
		if trade, err = s.txRepo.FindByExternalIDForUpdate(txCtx, trade.TenantID, trade.ExternalTransactionID); err != nil {
			return err
		}
		if trade.Status != entity.TransactionStatusPending {
			return nil
		}
		if trade.TenantUserID == nil {
			owner, err := s.accountRepo.FindOwner(txCtx, trade.TradingAccountID)
			if err != nil {
				return err
			}
			if trade.TenantUserID = owner.TenantUserID; owner.TenantUserID == nil && owner.ClientMemberID != nil {
				trade.TenantUserID = owner.ClientMemberID
				if err := s.accountRepo.BindOwner(txCtx, trade.TradingAccountID, *owner.ClientMemberID); err != nil {
					return err
				}
			}
		}
		if trade.TenantUserID == nil {
			return nil
		}
		trader, err := s.tenantUserRepo.FindByID(txCtx, *trade.TenantUserID)
		if err != nil {
			return err
		}
		split, err := s.split(txCtx, trade, trader)
		if err != nil || split == nil {
			return err
		}
		if err := s.txRepo.MarkSplit(txCtx, trade); err != nil {
			return err
		}
		done = trade
		_, err = s.payTrade(txCtx, trade, split)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("split waiting trade %s: %w", tradeID, err)
	}
	return done, nil
}

// heldCommissions are the rows of a new trade, one per member who gets a share.
func heldCommissions(trade *entity.Transaction, split *CommissionSplitResult) []*entity.CommissionTransaction {
	rows := make([]*entity.CommissionTransaction, 0, 3)
	for _, share := range []struct {
		role   string
		userID *uuid.UUID
		amount decimal.Decimal
	}{
		{entity.RoleF0, &split.F0UserID, split.F0Amount},
		{entity.RoleF1, split.F1UserID, split.F1Amount},
		{entity.RoleF2, split.F2UserID, split.F2Amount},
	} {
		if share.userID == nil || !share.amount.IsPositive() {
			continue
		}
		rows = append(rows, &entity.CommissionTransaction{
			ID:                      uuid.New(),
			TenantID:                trade.TenantID,
			TransactionID:           trade.ID,
			BeneficiaryTenantUserID: *share.userID,
			Role:                    share.role,
			R1AgreementID:           split.R1AgreementID,
			R2AgreementID:           split.R2AgreementID,
			R1Used:                  split.R1Rate,
			R2Used:                  split.R2Rate,
			BaseAmount:              trade.NetUsd(),
			CommissionAmount:        share.amount,
			Currency:                contracts.CurrencyUSD,
			Status:                  entity.CommissionStatusPosted,
			Held:                    true,
		})
	}
	return rows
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

// accountOwner is the member a trade belongs to, nil when the broker never named one. An account without an owner is given
// to the member with its client id. A trade is refused when its account belongs to another tenant or to a member other
// than the one named.
func (s *affiliateService) accountOwner(ctx context.Context, cmd IngestTradeCommand) (*uuid.UUID, error) {
	owner, err := s.accountRepo.FindOwner(ctx, cmd.TradingAccountID)
	if err != nil && !errors.Is(err, repository.ErrTradingAccountNotFound) {
		return nil, err
	}
	ok := err == nil && owner.TenantID == cmd.TenantID
	switch {
	case !ok:
	case cmd.TenantUserID == nil:
		ok = owner.TenantUserID == nil || cmd.AllowLateClaim
	case owner.TenantUserID == nil:
		ok = owner.ClientMemberID != nil && *owner.ClientMemberID == *cmd.TenantUserID
	default:
		ok = *owner.TenantUserID == *cmd.TenantUserID
	}
	if !ok {
		return nil, fmt.Errorf("%w: account %s, ticket %s", ErrTradingAccountMismatch, cmd.TradingAccountID, cmd.ExternalTransactionID)
	}
	if owner.TenantUserID == nil && owner.ClientMemberID != nil {
		return owner.ClientMemberID, s.accountRepo.BindOwner(ctx, cmd.TradingAccountID, *owner.ClientMemberID)
	}
	return owner.TenantUserID, nil
}

// calculateTradeSplit decides who gets what of p, the rebate without the platform fee, by the tree and the rates of the moment
// the trade closed, so data that arrives after a move still pays the upline of that moment. A trade closed before its trader
// had a place is split as if it had closed when he got one. The result is nil while he has none.
func (s *affiliateService) calculateTradeSplit(
	ctx context.Context,
	trader *entity.TenantUser,
	p decimal.Decimal,
	closeTime time.Time,
) (*CommissionSplitResult, error) {
	if trader == nil {
		return nil, nil
	}
	pos, err := s.tenantUserRepo.PlaceAt(ctx, trader.ID, closeTime)
	if err != nil {
		return nil, fmt.Errorf("find trader position at %s: %w", closeTime, err)
	}
	if pos == nil {
		return nil, nil
	}
	// Brokers report whole seconds, so a position counts from the second it began in.
	if pos.LinkedAt != nil && pos.LinkedAt.Truncate(time.Second).After(closeTime) {
		closeTime = *pos.LinkedAt
	}

	if pos.Role == entity.RoleF0 {
		return &CommissionSplitResult{F0UserID: trader.ID, F0Amount: p}, nil
	}
	// An F1 trading for himself is paid like a direct trader of the F0 (Section 4.2): no second step.
	f1ID, f1 := trader.ID, pos
	if pos.Role == entity.RoleF2 {
		f1ID = *pos.ParentTenantUserID
		if f1, err = s.tenantUserRepo.PositionAt(ctx, f1ID, closeTime); err != nil {
			return nil, fmt.Errorf("find upline: %w", err)
		}
		if f1.Role == entity.RoleF0 { // no agent in between: the F0 keeps everything
			return &CommissionSplitResult{F0UserID: f1ID, F0Amount: p}, nil
		}
		if f1.Role != entity.RoleF1 || f1.ParentTenantUserID == nil {
			return nil, fmt.Errorf("%w: %s at %s", ErrUplineNotF1, f1ID, closeTime)
		}
	}
	tenantID := trader.TenantID
	res := &CommissionSplitResult{F0UserID: *f1.ParentTenantUserID, F1UserID: &f1ID}

	r1, err := orNoDeal(s.agreementRepo.FindEffectiveR1(ctx, tenantID, res.F0UserID, f1ID, closeTime))
	if err != nil {
		return nil, fmt.Errorf("lookup R1 agreement at %s: %w", closeTime, err)
	}
	if r1 != nil {
		res.R1AgreementID, res.R1Rate = &r1.ID, &r1.Rate
	}
	if pos.Role == entity.RoleF2 {
		res.F2UserID = &trader.ID
		r2, err := orNoDeal(s.agreementRepo.FindEffectiveR2(ctx, tenantID, f1ID, closeTime))
		if err != nil {
			return nil, fmt.Errorf("lookup R2 agreement at %s: %w", closeTime, err)
		}
		if r2 != nil {
			res.R2AgreementID, res.R2Rate = &r2.ID, &r2.Rate
		}
	}

	f1Part, f2Part := splitRebate(p, res.R1Rate, res.R2Rate)
	res.F0Amount, res.F1Amount, res.F2Amount = p.Sub(f1Part), f1Part.Sub(f2Part), f2Part
	return res, nil
}

// splitRebate applies Sections 4.1 and 4.4: f1Part is R1 of the total and f2Part is R2 of f1Part, both rounded down, so
// the upline keeps the remainder of each step. No deal (nil) counts as 0%.
func splitRebate(total decimal.Decimal, r1, r2 *decimal.Decimal) (f1Part, f2Part decimal.Decimal) {
	if r1 != nil {
		f1Part = entity.Truncate6(total.Mul(*r1).Div(entity.Hundred))
	}
	if r2 != nil {
		f2Part = entity.Truncate6(f1Part.Mul(*r2).Div(entity.Hundred))
	}
	return f1Part, f2Part
}

// orNoDeal turns a missing agreement into nil.
func orNoDeal(ag *entity.CommissionAgreement, err error) (*entity.CommissionAgreement, error) {
	if errors.Is(err, repository.ErrAgreementNotFound) {
		return nil, nil
	}
	return ag, err
}

// postToWallets books the rows of one trade or recall in member id order, the order every writer locks wallets in: roles
// change when an F0 is replaced, so ordering by role could deadlock with a release.
func (s *affiliateService) postToWallets(ctx context.Context, ledgerType string, rows []*entity.CommissionTransaction) error {
	ordered := slices.SortedFunc(slices.Values(rows), func(a, b *entity.CommissionTransaction) int {
		return bytes.Compare(a.BeneficiaryTenantUserID[:], b.BeneficiaryTenantUserID[:])
	})
	for _, row := range ordered {
		if err := s.postToWallet(ctx, ledgerType, row); err != nil {
			return err
		}
	}
	return nil
}

// postToWallet books a commission row: a held one on held_balance, any other on available_balance, which may go negative.
func (s *affiliateService) postToWallet(ctx context.Context, ledgerType string, comm *entity.CommissionTransaction) error {
	delta := balanceDelta{available: comm.CommissionAmount}
	if comm.Held {
		delta = balanceDelta{held: comm.CommissionAmount}
	}
	wallet, err := s.walletRepo.ApplyDeltas(ctx, comm.TenantID, comm.BeneficiaryTenantUserID, contracts.CurrencyUSD, delta.available, delta.held)
	if err != nil {
		return fmt.Errorf("post %s to wallet: %w", strings.ToLower(ledgerType), err)
	}
	return s.walletRepo.CreateLedger(ctx, newLedger(wallet, ledgerType, comm.CommissionAmount.Abs(), delta, entity.LedgerRefCommissionTx, comm.ID))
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

	var reason *string
	if code := []rune(strings.TrimSpace(cmd.Reason)); len(code) > 0 {
		text := string(code[:min(len(code), maxClawbackReason)])
		reason = &text
	}

	var clawbackTx *entity.Transaction
	var commTxs []*entity.CommissionTransaction

	err = s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		// Lock order: new settlements out -> original trade -> its settlement -> wallets by member id; withdrawals never lock a trade.
		if err := s.txRepo.LockRecalls(txCtx, cmd.TenantID); err != nil {
			return err
		}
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
		if origTx.Status == entity.TransactionStatusPending {
			return ErrOriginalTradePending
		}
		if !strings.EqualFold(strings.TrimSpace(origTx.RebateCurrency), currency) {
			return ErrClawbackCurrency
		}
		if cmd.AccountNumber != "" {
			account, err := s.txRepo.GetTradingAccountNumber(txCtx, origTx.TradingAccountID)
			if err != nil {
				return err
			}
			if account != cmd.AccountNumber {
				return fmt.Errorf("%w: the recalled trade belongs to another account", ErrTradingAccountMismatch)
			}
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

		// Read the slices after this lock: a release running now has then moved them to available, or waits.
		if origTx.SettlementID != nil {
			if err := s.txRepo.LockSettlement(txCtx, *origTx.SettlementID); err != nil {
				return err
			}
		}
		origComms, err := s.commRepo.FindOriginalCommissionTransactions(txCtx, origTx.ID)
		if err != nil {
			return err
		}
		// The members split a trade without the platform fee, so only the rest of each recall is theirs.
		feeBefore := entity.PlatformFeeRecall(origTx.PlatformFeeUsd, origTx.RebateUsd, decimal.Zero, alreadyRecalled)
		fee := entity.PlatformFeeRecall(origTx.PlatformFeeUsd, origTx.RebateUsd, alreadyRecalled, recallAmount)
		netRecall := recallAmount.Sub(fee)
		if len(origComms) == 0 && netRecall.IsPositive() {
			return errors.New("no original commission slices found to reverse")
		}
		// Every slice of a trade and its fee are held or released together. A recall of held money lowers what the broker owes
		// for that settlement; a recall of released money is netted by the next one.
		held := origTx.PlatformFeeHeld
		if len(origComms) > 0 {
			held = origComms[0].Held
		}
		var settlementID *uuid.UUID
		if held {
			settlementID = origTx.SettlementID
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
			PlatformFeeUsd:        fee.Neg(),
			PlatformFeePerLot:     origTx.PlatformFeePerLot,
			PlatformFeeHeld:       held && fee.IsPositive(),
			Status:                entity.TransactionStatusProcessed,
			SettlementID:          settlementID,
			ClawbackReason:        reason,
			ReceivedAt:            time.Now().UTC(),
			F0TenantUserID:        origTx.F0TenantUserID,
			F1TenantUserID:        origTx.F1TenantUserID,
		}
		if err := s.txRepo.Create(txCtx, clawbackTx); err != nil {
			// The same recall would have waited for the lock above, so this id went to something else.
			if errors.Is(err, repository.ErrTransactionExists) {
				return fmt.Errorf("%w: %s", ErrTransactionConflict, cmd.ExternalTransactionID)
			}
			return err
		}

		if netRecall.IsPositive() {
			if commTxs, err = reversals(clawbackTx, origComms, alreadyRecalled.Sub(feeBefore), netRecall); err != nil {
				return err
			}
		}
		if err := s.saveRecall(txCtx, origTx, commTxs); err != nil {
			return err
		}
		// A held fee leaves with the release of its settlement. Everyone's wallet is locked last.
		if held || fee.IsZero() {
			return nil
		}
		return s.platformFees.PostRecall(txCtx, clawbackTx)
	})

	return clawbackTx, commTxs, err
}

// reversals takes a recall back from everyone the trade paid, at the original rates (Section 4.5); every slice of a trade
// carries the same rates. Both amounts are without the platform fee, like the slices.
func reversals(clawbackTx *entity.Transaction, origComms []*entity.CommissionTransaction, already, recall decimal.Decimal) ([]*entity.CommissionTransaction, error) {
	var r1Used, r2Used *decimal.Decimal
	origByRole := make(map[string]*entity.CommissionTransaction, len(origComms))
	for _, c := range origComms {
		origByRole[c.Role] = c
		if c.R1Used != nil {
			r1Used = c.R1Used
		}
		if c.R2Used != nil {
			r2Used = c.R2Used
		}
	}
	if r1Used == nil { // the F0 kept everything
		return []*entity.CommissionTransaction{reverseSlice(clawbackTx, origComms[0], recall, nil, nil)}, nil
	}

	rows := make([]*entity.CommissionTransaction, 0, len(origComms))
	for _, share := range clawbackShares(already, recall, r1Used, r2Used) {
		if !share.amount.IsPositive() {
			continue
		}
		orig := origByRole[share.role]
		if orig == nil {
			return nil, fmt.Errorf("clawback share %s for role %s has no original commission slice", share.amount, share.role)
		}
		rows = append(rows, reverseSlice(clawbackTx, orig, share.amount, r1Used, r2Used))
	}
	return rows, nil
}

// saveRecall books the reversal rows and tells each member only their own part.
func (s *affiliateService) saveRecall(ctx context.Context, trade *entity.Transaction, rows []*entity.CommissionTransaction) error {
	if err := s.postToWallets(ctx, entity.LedgerTypeClawback, rows); err != nil {
		return err
	}
	if err := s.commRepo.CreateCommissionTransactions(ctx, rows); err != nil {
		return err
	}
	notices := make([]contracts.MemberNotice, len(rows))
	for i, c := range rows {
		from := "số dư khả dụng"
		if c.Held {
			from = "số dư chờ đối soát"
		}
		notices[i] = contracts.MemberNotice{
			TenantID: c.TenantID, TenantUserID: c.BeneficiaryTenantUserID, Kind: contracts.NoticeClawback,
			Title: "Sàn thu hồi hoa hồng",
			Message: fmt.Sprintf("Sàn thu hồi hoa hồng của lệnh %[2]s. Phần của bạn là %[1]s USD, được trừ vào %[3]s.",
				moneyText(c.CommissionAmount.Abs()), trade.ExternalTransactionID, from),
			Ref: trade.ExternalTransactionID,
		}
	}
	return s.notifier.Members(ctx, notices)
}

type clawbackShare struct {
	role   string
	amount decimal.Decimal
}

// clawbackShares splits a recall exactly like the original trade (Sections 4.4, 4.5). It splits the running total and
// takes the difference, so however many partial recalls there are, rounding never takes more than a slice holds.
func clawbackShares(already, recall decimal.Decimal, r1, r2 *decimal.Decimal) []clawbackShare {
	f1Before, f2Before := splitRebate(already, r1, r2)
	f1After, f2After := splitRebate(already.Add(recall), r1, r2)
	f1Claw, f2Claw := f1After.Sub(f1Before), f2After.Sub(f2Before)
	return []clawbackShare{
		{entity.RoleF0, recall.Sub(f1Claw)},
		{entity.RoleF1, f1Claw.Sub(f2Claw)},
		{entity.RoleF2, f2Claw},
	}
}

func reverseSlice(
	clawbackTx *entity.Transaction,
	orig *entity.CommissionTransaction,
	amount decimal.Decimal,
	r1Used, r2Used *decimal.Decimal,
) *entity.CommissionTransaction {
	return &entity.CommissionTransaction{
		ID:                      uuid.New(),
		TenantID:                clawbackTx.TenantID,
		TransactionID:           clawbackTx.ID,
		BeneficiaryTenantUserID: orig.BeneficiaryTenantUserID,
		Role:                    orig.Role,
		R1AgreementID:           orig.R1AgreementID,
		R2AgreementID:           orig.R2AgreementID,
		R1Used:                  r1Used,
		R2Used:                  r2Used,
		BaseAmount:              clawbackTx.NetUsd(),
		CommissionAmount:        amount.Neg(),
		Currency:                contracts.CurrencyUSD,
		Status:                  entity.CommissionStatusPosted,
		ReversalOfID:            &orig.ID,
		Held:                    orig.Held,
	}
}
