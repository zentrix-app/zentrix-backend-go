package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

// In-memory repositories for the affiliate flow. They reuse memTenantUsers
// and inlineTx from tree_service_test.go.

type memAgreements struct {
	repository.AgreementRepository
	r1, r2 *entity.CommissionAgreement
}

func (m *memAgreements) FindEffectiveR1(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, time.Time) (*entity.CommissionAgreement, error) {
	return m.r1, nil
}

func (m *memAgreements) FindEffectiveR2(context.Context, uuid.UUID, uuid.UUID, time.Time) (*entity.CommissionAgreement, error) {
	return m.r2, nil
}

type memTxs struct {
	repository.TransactionRepository
	rows []*entity.Transaction
}

func (m *memTxs) FindByExternalID(_ context.Context, tenantID uuid.UUID, ext string) (*entity.Transaction, error) {
	for _, t := range m.rows {
		if t.TenantID == tenantID && t.ExternalTransactionID == ext {
			return t, nil
		}
	}
	return nil, repository.ErrTransactionNotFound
}

func (m *memTxs) Create(_ context.Context, t *entity.Transaction) error {
	m.rows = append(m.rows, t)
	return nil
}

func (m *memTxs) SumClawbackUsd(_ context.Context, originalID uuid.UUID) (decimal.Decimal, error) {
	sum := decimal.Zero
	for _, t := range m.rows {
		if t.OriginalTransactionID != nil && *t.OriginalTransactionID == originalID {
			sum = sum.Sub(t.RebateUsd)
		}
	}
	return sum, nil
}

type memComms struct {
	repository.CommissionRepository
	rows []*entity.CommissionTransaction
}

func (m *memComms) CreateCommissionTransactions(_ context.Context, items []*entity.CommissionTransaction) error {
	m.rows = append(m.rows, items...)
	return nil
}

func (m *memComms) FindByTransactionID(_ context.Context, txID uuid.UUID) ([]*entity.CommissionTransaction, error) {
	var out []*entity.CommissionTransaction
	for _, c := range m.rows {
		if c.TransactionID == txID {
			out = append(out, c)
		}
	}
	return out, nil
}

func (m *memComms) FindOriginalCommissionTransactions(ctx context.Context, txID uuid.UUID) ([]*entity.CommissionTransaction, error) {
	return m.FindByTransactionID(ctx, txID)
}

type memWallets struct {
	repository.WalletRepository
	byUser map[uuid.UUID]*entity.WalletAccount
}

func (m *memWallets) GetOrCreate(_ context.Context, tenantID, tuID uuid.UUID, _ string) (*entity.WalletAccount, error) {
	if w, ok := m.byUser[tuID]; ok {
		cp := *w
		return &cp, nil
	}
	w := &entity.WalletAccount{ID: uuid.New(), TenantID: tenantID, TenantUserID: tuID, RowVersion: 1}
	m.byUser[tuID] = w
	cp := *w
	return &cp, nil
}

func (m *memWallets) GetForUpdate(ctx context.Context, tenantID, tuID uuid.UUID, currency string) (*entity.WalletAccount, error) {
	return m.GetOrCreate(ctx, tenantID, tuID, currency)
}

func (m *memWallets) UpdateBalances(_ context.Context, walletID uuid.UUID, _ int64, avail, pend, with decimal.Decimal) (*entity.WalletAccount, error) {
	for _, w := range m.byUser {
		if w.ID == walletID {
			w.AvailableBalance = w.AvailableBalance.Add(avail)
			w.PendingBalance = w.PendingBalance.Add(pend)
			w.TotalWithdrawn = w.TotalWithdrawn.Add(with)
			w.RowVersion++
			cp := *w
			return &cp, nil
		}
	}
	return nil, repository.ErrWalletNotFound
}

func (m *memWallets) CreateLedger(context.Context, *entity.WalletLedger) error { return nil }
func (m *memWallets) ListLedgersByTenantUser(context.Context, uuid.UUID, uuid.UUID, string, int, int) ([]entity.WalletLedger, int64, error) {
	return nil, 0, nil
}

type affiliateFixture struct {
	svc             *affiliateService
	txs             *memTxs
	wallets         *memWallets
	minh, lan, hung *entity.TenantUser
	unlinked        *entity.TenantUser
	accountID       uuid.UUID
}

// Spec example: Minh (F0) -> Lan (F1, R1 = 70%) -> Hùng (F2, R2 = 40%), linked 05/10.
func newAffiliateFixture() *affiliateFixture {
	linkedAt := time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC)
	minh := &entity.TenantUser{ID: uuid.New(), TenantID: exnessID, UserID: 1001, Role: entity.RoleF0}
	lan := &entity.TenantUser{ID: uuid.New(), TenantID: exnessID, UserID: 1002, Role: entity.RoleF1, ParentTenantUserID: &minh.ID, LinkedAt: &linkedAt}
	hung := &entity.TenantUser{ID: uuid.New(), TenantID: exnessID, UserID: 1003, Role: entity.RoleF2, ParentTenantUserID: &lan.ID, LinkedAt: &linkedAt}
	unlinked := unlinked(1004, "exn-new")

	r1 := &entity.CommissionAgreement{ID: uuid.New(), Rate: decimal.RequireFromString("70")}
	r2 := &entity.CommissionAgreement{ID: uuid.New(), Rate: decimal.RequireFromString("40")}
	txs := &memTxs{}
	wallets := &memWallets{byUser: map[uuid.UUID]*entity.WalletAccount{}}
	svc := &affiliateService{
		txManager:      inlineTx{},
		tenantUserRepo: &memTenantUsers{rows: []*entity.TenantUser{minh, lan, hung, unlinked}},
		agreementRepo:  &memAgreements{r1: r1, r2: r2},
		txRepo:         txs,
		commRepo:       &memComms{},
		walletRepo:     wallets,
	}
	return &affiliateFixture{svc, txs, wallets, minh, lan, hung, unlinked, uuid.New()}
}

func (f *affiliateFixture) balance(tu *entity.TenantUser) string {
	w, ok := f.wallets.byUser[tu.ID]
	if !ok {
		return "0"
	}
	return w.AvailableBalance.String()
}

func (f *affiliateFixture) trade(trader *entity.TenantUser, ticket string, closeTime time.Time) error {
	var tuID *uuid.UUID
	if trader != nil {
		tuID = &trader.ID
	}
	_, _, err := f.svc.ProcessTrade(context.Background(), IngestTradeCommand{
		TenantID: exnessID, TenantUserID: tuID, TradingAccountID: f.accountID,
		ExternalTransactionID: ticket, Symbol: "XAUUSD", Lots: decimal.RequireFromString("125"),
		CloseTime: closeTime, RebateAmount: decimal.RequireFromString("1000"), RebateCurrency: "USD",
	})
	return err
}

func (f *affiliateFixture) clawback(id, original, amount string) error {
	_, _, err := f.svc.ProcessClawback(context.Background(), IngestClawbackCommand{
		TenantID: exnessID, ExternalTransactionID: id, OriginalExternalTransactionID: original,
		RecallAmount: decimal.RequireFromString(amount), Currency: "USD",
	})
	return err
}

var oct10 = time.Date(2026, 10, 10, 9, 0, 0, 0, time.UTC)

func TestThreeTierSplitAndClawbackMatchSpec(t *testing.T) {
	f := newAffiliateFixture()
	if err := f.trade(f.hung, "88812345", oct10); err != nil {
		t.Fatal(err)
	}
	if f.balance(f.minh) != "300" || f.balance(f.lan) != "420" || f.balance(f.hung) != "280" {
		t.Fatalf("split = %s / %s / %s, want 300 / 420 / 280", f.balance(f.minh), f.balance(f.lan), f.balance(f.hung))
	}

	// Section 4.5: recall 200 -> 60 / 84 / 56.
	if err := f.clawback("CB-2026-10-22-88812345", "88812345", "200"); err != nil {
		t.Fatal(err)
	}
	if f.balance(f.minh) != "240" || f.balance(f.lan) != "336" || f.balance(f.hung) != "224" {
		t.Fatalf("after clawback = %s / %s / %s", f.balance(f.minh), f.balance(f.lan), f.balance(f.hung))
	}
}

func TestTradeOfAccountWithoutMemberGoesToTenantF0(t *testing.T) {
	f := newAffiliateFixture()
	if err := f.trade(nil, "T-1", oct10); err != nil {
		t.Fatal(err)
	}
	if f.balance(f.minh) != "1000" {
		t.Fatalf("F0 got %s, want 1000", f.balance(f.minh))
	}
	if f.txs.rows[0].TenantUserID != nil {
		t.Fatal("transaction must record that no trader owned the account")
	}
}

func TestTradeOfUnlinkedTraderGoesToTenantF0(t *testing.T) {
	f := newAffiliateFixture()
	// Before this fix the unlinked trader (no upline) failed with ErrF0NotFound.
	if err := f.trade(f.unlinked, "T-2", oct10); err != nil {
		t.Fatal(err)
	}
	if f.balance(f.minh) != "1000" || f.balance(f.unlinked) != "0" {
		t.Fatalf("F0 %s, trader %s", f.balance(f.minh), f.balance(f.unlinked))
	}
}

func TestTradeClosedBeforeLinkGoesToTenantF0(t *testing.T) {
	f := newAffiliateFixture()
	if err := f.trade(f.hung, "T-3", time.Date(2026, 10, 5, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if f.balance(f.minh) != "1000" || f.balance(f.hung) != "0" {
		t.Fatalf("F0 %s, F2 %s", f.balance(f.minh), f.balance(f.hung))
	}
}

func TestTradeWithoutTenantF0IsRetried(t *testing.T) {
	f := newAffiliateFixture()
	f.minh.Role = entity.RoleF1 // the tenant has no F0 yet
	err := f.trade(nil, "T-4", oct10)
	if !errors.Is(err, ErrF0NotFound) || IsPermanent(err) {
		t.Fatalf("want transient ErrF0NotFound, got %v", err)
	}
}

func TestTraderFromAnotherTenantIsRejected(t *testing.T) {
	f := newAffiliateFixture()
	f.hung.TenantID = uuid.New()
	if err := f.trade(f.hung, "T-5", oct10); !errors.Is(err, ErrTraderTenantMismatch) || !IsPermanent(err) {
		t.Fatalf("got %v", err)
	}
}

func TestClawbacksAcrossStatementsAreCappedAtOriginal(t *testing.T) {
	f := newAffiliateFixture()
	if err := f.trade(f.hung, "88812345", oct10); err != nil {
		t.Fatal(err)
	}
	if err := f.clawback("CB-day1", "88812345", "600"); err != nil {
		t.Fatal(err)
	}
	if err := f.clawback("CB-day2", "88812345", "400"); err != nil {
		t.Fatalf("recalling exactly the rest must pass: %v", err)
	}
	err := f.clawback("CB-day3", "88812345", "0.000001")
	if !errors.Is(err, ErrClawbackExceedsOriginal) || !IsPermanent(err) {
		t.Fatalf("want permanent ErrClawbackExceedsOriginal, got %v", err)
	}
	// The same clawback line delivered twice is applied once.
	if err := f.clawback("CB-day1", "88812345", "600"); err != nil {
		t.Fatalf("duplicate must be a no-op: %v", err)
	}
	if f.balance(f.minh) != "0" || f.balance(f.lan) != "0" || f.balance(f.hung) != "0" {
		t.Fatalf("fully recalled = %s / %s / %s", f.balance(f.minh), f.balance(f.lan), f.balance(f.hung))
	}
}

func TestClawbackBeforeItsTradeIsRetried(t *testing.T) {
	f := newAffiliateFixture()
	err := f.clawback("CB-1", "not-yet-ingested", "10")
	if !errors.Is(err, ErrOriginalTradeNotFound) || IsPermanent(err) {
		t.Fatalf("want transient ErrOriginalTradeNotFound, got %v", err)
	}
}
