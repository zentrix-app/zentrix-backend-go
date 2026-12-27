package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/testutil"
)

// overviewFixture is a tenant with F0 -> F1 -> {F2a, F2b} plus a foreign F1 branch.
type overviewFixture struct {
	tenantID              uuid.UUID
	f0, f1, f2a, f2b, f1x *entity.TenantUser
	foreignClawback       *entity.Transaction
	ownClawback           *entity.Transaction
	branchClawback        *entity.Transaction
	txRepo                *testutil.MockTransactionRepository
	svc                   TradeQueryService
	tenantListCalls       int
	tenantVolumeCalls     int
	listUserIDs           []uuid.UUID
	volumeUserIDs         []uuid.UUID
}

func newOverviewFixture(t *testing.T) *overviewFixture {
	t.Helper()
	f := &overviewFixture{tenantID: uuid.New()}
	mk := func(role string, parent *entity.TenantUser) *entity.TenantUser {
		tu := &entity.TenantUser{ID: uuid.New(), TenantID: f.tenantID, Role: role}
		if parent != nil {
			tu.ParentTenantUserID = &parent.ID
		}
		return tu
	}
	f.f0 = mk(entity.RoleF0, nil)
	f.f1 = mk(entity.RoleF1, f.f0)
	f.f2a = mk(entity.RoleF2, f.f1)
	f.f2b = mk(entity.RoleF2, f.f1)
	f.f1x = mk(entity.RoleF1, f.f0)

	clawback := func(owner *entity.TenantUser, ticket string, usd int64) *entity.Transaction {
		return &entity.Transaction{
			ID: uuid.New(), TenantID: f.tenantID, TenantUserID: &owner.ID, ExternalTransactionID: ticket,
			Type: entity.TransactionTypeClawback, RebateUsd: decimal.NewFromInt(-usd),
		}
	}
	f.foreignClawback = clawback(f.f1x, "CB-FOREIGN", 1000)
	f.ownClawback = clawback(f.f2a, "CB-OWN", 100)
	f.branchClawback = clawback(f.f2b, "CB-BRANCH", 100)

	tenantWide := []*entity.Transaction{f.foreignClawback, f.ownClawback, f.branchClawback}
	f.txRepo = &testutil.MockTransactionRepository{
		GetLatestClawbackFn: func(context.Context, uuid.UUID) (*entity.Transaction, error) {
			f.tenantListCalls++
			return tenantWide[0], nil
		},
		GetLatestClawbackByUsersFn: func(_ context.Context, _, _ uuid.UUID, ids []uuid.UUID) (*entity.Transaction, error) {
			f.listUserIDs = ids
			for _, tx := range tenantWide {
				for _, id := range ids {
					if *tx.TenantUserID == id {
						return tx, nil
					}
				}
			}
			return nil, repository.ErrTransactionNotFound
		},
		ListTradesFilteredFn: func(_ context.Context, _ uuid.UUID, scopeIDs []uuid.UUID, allTenant bool, _ repository.TransactionListFilter, _, _ int) ([]*repository.TransactionWithAccount, int64, error) {
			if allTenant {
				f.tenantListCalls++
				out := make([]*repository.TransactionWithAccount, 0, len(tenantWide))
				for _, tx := range tenantWide {
					out = append(out, &repository.TransactionWithAccount{Transaction: tx, TradingAccountNumber: "MT5-001"})
				}
				return out, int64(len(out)), nil
			}
			f.listUserIDs = scopeIDs
			var out []*repository.TransactionWithAccount
			for _, tx := range tenantWide {
				for _, id := range scopeIDs {
					if tx.TenantUserID != nil && *tx.TenantUserID == id {
						out = append(out, &repository.TransactionWithAccount{Transaction: tx, TradingAccountNumber: "MT5-001"})
						break
					}
				}
			}
			return out, int64(len(out)), nil
		},
		GetPeriodVolumeSumFn: func(_ context.Context, _ uuid.UUID, _, _ time.Time) (decimal.Decimal, error) {
			f.tenantVolumeCalls++
			return decimal.NewFromInt(500), nil
		},
		GetPeriodVolumeSumByUsersFn: func(_ context.Context, _, _ uuid.UUID, ids []uuid.UUID, _, _ time.Time) (decimal.Decimal, error) {
			f.volumeUserIDs = ids
			return decimal.NewFromInt(5), nil
		},
	}

	// Clawback slices: F0 70, F1 18, F2 12 for a 100 USD recall.
	slices := func(tx *entity.Transaction, f2 *entity.TenantUser) []*entity.CommissionTransaction {
		return []*entity.CommissionTransaction{
			{TransactionID: tx.ID, BeneficiaryTenantUserID: f.f0.ID, Role: entity.RoleF0, CommissionAmount: decimal.NewFromInt(-70)},
			{TransactionID: tx.ID, BeneficiaryTenantUserID: f.f1.ID, Role: entity.RoleF1, CommissionAmount: decimal.NewFromInt(-18)},
			{TransactionID: tx.ID, BeneficiaryTenantUserID: f2.ID, Role: entity.RoleF2, CommissionAmount: decimal.NewFromInt(-12)},
		}
	}
	commRepo := &testutil.MockCommissionRepository{
		FindByTransactionIDFn: func(_ context.Context, txID uuid.UUID) ([]*entity.CommissionTransaction, error) {
			switch txID {
			case f.ownClawback.ID:
				return slices(f.ownClawback, f.f2a), nil
			case f.branchClawback.ID:
				return slices(f.branchClawback, f.f2b), nil
			}
			return nil, nil
		},
	}

	tuRepo := testutil.NewMockTenantUserRepository(f.f0, f.f1, f.f2a, f.f2b, f.f1x)
	f.svc = NewTradeQueryService(f.txRepo, commRepo, tuRepo, &testutil.MockAgreementRepository{}, &testutil.MockWalletRepository{})
	return f
}

func clawbackActions(t *testing.T, actions []string, tickets ...string) {
	t.Helper()
	if len(actions) != len(tickets) {
		t.Fatalf("clawback actions %v, want %v", actions, tickets)
	}
	for i := range tickets {
		if actions[i] != tickets[i] {
			t.Fatalf("clawback actions %v, want %v", actions, tickets)
		}
	}
}

func TestGetOverviewAnalytics_ScopesPerRole(t *testing.T) {
	ctx := context.Background()

	t.Run("F2 sees only own trades and own clawback share", func(t *testing.T) {
		f := newOverviewFixture(t)
		out, err := f.svc.GetOverviewAnalytics(ctx, f.tenantID, f.f2a.ID)
		if err != nil {
			t.Fatal(err)
		}
		if f.tenantListCalls != 0 || f.tenantVolumeCalls != 0 {
			t.Fatal("F2 overview must not read tenant-wide data")
		}
		if len(f.listUserIDs) != 1 || f.listUserIDs[0] != f.f2a.ID {
			t.Fatalf("listed trades of %v, want only the F2", f.listUserIDs)
		}
		if len(f.volumeUserIDs) != 1 || f.volumeUserIDs[0] != f.f2a.ID {
			t.Fatalf("volume of %v, want only the F2", f.volumeUserIDs)
		}
		var tickets []string
		for _, a := range out.Actions {
			if a.Kind == "clawback" {
				tickets = append(tickets, a.Ticket)
				if a.Amount == nil || !a.Amount.Equal(decimal.NewFromInt(-12)) {
					t.Fatalf("F2 clawback amount %v, want its own slice -12", a.Amount)
				}
			}
		}
		clawbackActions(t, tickets, "CB-OWN")
	})

	t.Run("F1 sees self plus own F2s and the branch share", func(t *testing.T) {
		f := newOverviewFixture(t)
		out, err := f.svc.GetOverviewAnalytics(ctx, f.tenantID, f.f1.ID)
		if err != nil {
			t.Fatal(err)
		}
		if f.tenantListCalls != 0 || f.tenantVolumeCalls != 0 {
			t.Fatal("F1 overview must not read tenant-wide data")
		}
		want := map[uuid.UUID]bool{f.f1.ID: true, f.f2a.ID: true, f.f2b.ID: true}
		for name, ids := range map[string][]uuid.UUID{"list": f.listUserIDs, "volume": f.volumeUserIDs} {
			if len(ids) != len(want) {
				t.Fatalf("%s scope %v, want F1 + its F2s", name, ids)
			}
			for _, id := range ids {
				if !want[id] {
					t.Fatalf("%s scope has foreign user %s", name, id)
				}
			}
		}
		if out.Metrics.F2MembersCount != 2 {
			t.Fatalf("F2 count %d, want 2", out.Metrics.F2MembersCount)
		}
		for _, a := range out.Actions {
			if a.Kind == "clawback" {
				if a.Ticket == "CB-FOREIGN" {
					t.Fatal("F1 must not see another branch's clawback")
				}
				if a.Amount == nil || !a.Amount.Equal(decimal.NewFromInt(-30)) {
					t.Fatalf("F1 clawback amount %v, want branch share -30", a.Amount)
				}
			}
		}
	})

	t.Run("F0 sees the whole tenant", func(t *testing.T) {
		f := newOverviewFixture(t)
		out, err := f.svc.GetOverviewAnalytics(ctx, f.tenantID, f.f0.ID)
		if err != nil {
			t.Fatal(err)
		}
		if f.tenantListCalls != 1 || f.tenantVolumeCalls != 2 || f.volumeUserIDs != nil {
			t.Fatal("F0 overview must use tenant-wide data")
		}
		for _, a := range out.Actions {
			if a.Kind == "clawback" && (a.Ticket != "CB-FOREIGN" || !a.Amount.Equal(decimal.NewFromInt(-1000))) {
				t.Fatalf("F0 clawback action %+v, want gross CB-FOREIGN", a)
			}
		}
	})
}

func TestTradeQueries_RejectViewerFromAnotherTenant(t *testing.T) {
	f := newOverviewFixture(t)
	ctx := context.Background()
	otherTenant := uuid.New()

	if _, err := f.svc.GetOverviewAnalytics(ctx, otherTenant, f.f0.ID); !errors.Is(err, ErrTradeAccessDenied) {
		t.Fatalf("overview: got %v, want ErrTradeAccessDenied", err)
	}
	if _, err := f.svc.GetTradeDetail(ctx, otherTenant, f.f0.ID, "CB-OWN"); !errors.Is(err, ErrTradeAccessDenied) {
		t.Fatalf("trade detail: got %v, want ErrTradeAccessDenied", err)
	}
	if _, _, err := f.svc.ListTrades(ctx, otherTenant, f.f0.ID, dto.TradeListQuery{Limit: 10}); !errors.Is(err, ErrTradeAccessDenied) {
		t.Fatalf("list trades: got %v, want ErrTradeAccessDenied", err)
	}
	if f.tenantListCalls != 0 {
		t.Fatal("no trade data may be read for a foreign-tenant viewer")
	}
	if _, err := f.svc.GetOverviewAnalytics(ctx, f.tenantID, uuid.New()); !errors.Is(err, ErrViewerNotFound) {
		t.Fatalf("unknown viewer: got %v, want ErrViewerNotFound", err)
	}
}

func TestListTrades_IncludesTenantUserIDAndPagination(t *testing.T) {
	f := newOverviewFixture(t)
	items, pg, err := f.svc.ListTrades(context.Background(), f.tenantID, f.f2a.ID, dto.TradeListQuery{
		Page:     1,
		PageSize: 10,
		HasPage:  true,
	})
	if err != nil {
		t.Fatalf("ListTrades failed: %v", err)
	}
	if len(items) != 1 || items[0].TenantUserID == nil || *items[0].TenantUserID != f.f2a.ID {
		t.Fatalf("expected tenant_user_id %s in trade item, got %+v", f.f2a.ID, items)
	}
	if items[0].TradingAccountNumber != "MT5-001" {
		t.Fatalf("expected trading account number MT5-001, got %q", items[0].TradingAccountNumber)
	}
	if pg.Page != 1 || pg.PageSize != 10 || pg.TotalItems != 1 || pg.TotalPages != 1 {
		t.Fatalf("unexpected pagination: %+v", pg)
	}
}

// P=1000, R1=70%, R2=40%: F0 keeps 300, F1 keeps 420, F2 gets 280.
func TestTrades_NeverRevealUplineIncome(t *testing.T) {
	tenantID := uuid.New()
	f0 := &entity.TenantUser{ID: uuid.New(), TenantID: tenantID, Role: entity.RoleF0}
	f1 := &entity.TenantUser{ID: uuid.New(), TenantID: tenantID, Role: entity.RoleF1, ParentTenantUserID: &f0.ID}
	f2 := &entity.TenantUser{ID: uuid.New(), TenantID: tenantID, Role: entity.RoleF2, ParentTenantUserID: &f1.ID, TreePath: f0.ID.String() + "/" + f1.ID.String()}
	trade := func(ticket, kind, status string, usd int64) *entity.Transaction {
		return &entity.Transaction{ID: uuid.New(), TenantID: tenantID, TenantUserID: &f2.ID, ExternalTransactionID: ticket, Type: kind, Status: status, RebateUsd: decimal.NewFromInt(usd)}
	}
	paid := trade("paid", entity.TransactionTypeTrade, entity.TransactionStatusProcessed, 1000)
	recalled := trade("recalled", entity.TransactionTypeClawback, entity.TransactionStatusProcessed, -500)
	pending := trade("pending", entity.TransactionTypeTrade, entity.TransactionStatusPending, 1000)
	failed := trade("failed", entity.TransactionTypeTrade, entity.TransactionStatusFailed, 1000)
	split := func(tx *entity.Transaction, a0, a1, a2 int64) (out []*entity.CommissionTransaction) {
		for _, s := range []struct {
			u      *entity.TenantUser
			amount int64
		}{{f0, a0}, {f1, a1}, {f2, a2}} {
			out = append(out, &entity.CommissionTransaction{TransactionID: tx.ID, BeneficiaryTenantUserID: s.u.ID, Role: s.u.Role, BaseAmount: tx.RebateUsd, CommissionAmount: decimal.NewFromInt(s.amount)})
		}
		return out
	}
	slices := map[uuid.UUID][]*entity.CommissionTransaction{paid.ID: split(paid, 300, 420, 280), recalled.ID: split(recalled, -150, -210, -140)}
	txRepo := &testutil.MockTransactionRepository{
		ListTradesFilteredFn: func(context.Context, uuid.UUID, []uuid.UUID, bool, repository.TransactionListFilter, int, int) (rows []*repository.TransactionWithAccount, n int64, err error) {
			for _, tx := range []*entity.Transaction{paid, recalled, pending, failed} {
				rows = append(rows, &repository.TransactionWithAccount{Transaction: tx})
			}
			return rows, int64(len(rows)), nil
		},
		FindByExternalIDFn: func(context.Context, uuid.UUID, string) (*entity.Transaction, error) { return paid, nil },
	}
	commRepo := &testutil.MockCommissionRepository{FindByTransactionIDFn: func(_ context.Context, id uuid.UUID) ([]*entity.CommissionTransaction, error) { return slices[id], nil }}
	members := testutil.NewMockTenantUserRepository(f0, f1, f2)
	svc := NewTradeQueryService(txRepo, commRepo, members, &testutil.MockAgreementRepository{}, testutil.NewMockWalletRepository())
	ctx := context.Background()

	for name, tc := range map[string]struct {
		ctx    context.Context
		viewer *entity.TenantUser
		want   [4]int64
	}{
		"F0":          {ctx, f0, [4]int64{1000, -500, 1000, 1000}},
		"F1":          {ctx, f1, [4]int64{700, -350, 0, 0}},
		"F2":          {ctx, f2, [4]int64{280, -140, 0, 0}},
		"admin as F2": {WithAdminViewer(ctx), f2, [4]int64{1000, -500, 1000, 1000}},
	} {
		items, _, err := svc.ListTrades(tc.ctx, tenantID, tc.viewer.ID, dto.TradeListQuery{Limit: 10})
		if err != nil || len(items) != len(tc.want) {
			t.Fatalf("%s: %d items, %v", name, len(items), err)
		}
		for i, want := range tc.want {
			if !items[i].RebateUSD.Equal(decimal.NewFromInt(want)) {
				t.Errorf("%s sees %s on %s, want %d", name, items[i].RebateUSD, items[i].Ticket, want)
			}
		}
	}

	// Percentages in an F1's detail are of the branch amount: of P they would add up to R1.
	detail, err := svc.GetTradeDetail(ctx, tenantID, f1.ID, "paid")
	if err != nil {
		t.Fatal(err)
	}
	total := decimal.Zero
	for _, r := range detail.Recipients {
		total = total.Add(r.SharePercent)
	}
	if len(detail.Recipients) != 2 || !total.Equal(decimal.NewFromInt(100)) || detail.Commission != nil || detail.SplitRates != nil {
		t.Fatalf("F1 detail reveals the F0 cut: %+v", detail)
	}

	members.IsActiveFn = func(context.Context, uuid.UUID) (bool, error) { return false, nil }
	if _, _, err := svc.ListTrades(ctx, tenantID, f2.ID, dto.TradeListQuery{}); !errors.Is(err, ErrTradeAccessDenied) {
		t.Fatalf("inactive viewer list: %v", err)
	}
	if _, err := svc.GetTradeDetail(ctx, tenantID, f2.ID, "paid"); !errors.Is(err, ErrTradeAccessDenied) {
		t.Fatalf("inactive viewer detail: %v", err)
	}
	if _, err := svc.GetOverviewAnalytics(ctx, tenantID, f2.ID); !errors.Is(err, ErrTradeAccessDenied) {
		t.Fatalf("inactive viewer overview: %v", err)
	}
	if _, err := svc.GetTradeDetail(WithAdminViewer(ctx), tenantID, f2.ID, "paid"); err != nil {
		t.Fatalf("an admin may still inspect an inactive member: %v", err)
	}
}

func TestGetOverviewAnalytics_FailsInsteadOfShowingZeros(t *testing.T) {
	down := errors.New("db down")
	sum := func(when bool) (decimal.Decimal, error) {
		if when {
			return decimal.Zero, down
		}
		return decimal.Zero, nil
	}
	older := func(from time.Time) bool { return time.Since(from) > 40*24*time.Hour }
	type repos struct {
		tx     *testutil.MockTransactionRepository
		comm   *testutil.MockCommissionRepository
		member *testutil.MockTenantUserRepository
		deals  *testutil.MockAgreementRepository
		wallet *testutil.MockWalletRepository
	}
	noIncome := func(r repos) {
		r.member.IncomeFromFn = func(context.Context, *entity.TenantUser, []*entity.TenantUser) (map[uuid.UUID]repository.TradeIncome, error) {
			return nil, down
		}
	}
	noRates := func(r repos) {
		r.deals.RatesInForceFn = func(context.Context, uuid.UUID, []uuid.UUID, time.Time) (repository.Rates, error) {
			return repository.Rates{}, down
		}
	}
	for name, tc := range map[string]struct {
		role   string
		breaks func(r repos)
	}{
		"wallet": {"F2", func(r repos) {
			r.wallet.FindByTenantUserFn = func(context.Context, uuid.UUID, uuid.UUID, string) (*entity.WalletAccount, error) { return nil, down }
		}},
		"latest clawback": {"F0", func(r repos) {
			r.tx.GetLatestClawbackFn = func(context.Context, uuid.UUID) (*entity.Transaction, error) { return nil, down }
		}},
		"latest branch clawback": {"F1", func(r repos) {
			r.tx.GetLatestClawbackByUsersFn = func(context.Context, uuid.UUID, uuid.UUID, []uuid.UUID) (*entity.Transaction, error) {
				return nil, down
			}
		}},
		"accumulated commission": {"F2", func(r repos) {
			r.comm.GetAccumulatedCommissionFn = func(context.Context, uuid.UUID, uuid.UUID) (decimal.Decimal, error) { return sum(true) }
		}},
		"volume": {"F0", func(r repos) {
			r.tx.GetPeriodVolumeSumFn = func(_ context.Context, _ uuid.UUID, from, _ time.Time) (decimal.Decimal, error) {
				return sum(!older(from))
			}
		}},
		"previous volume": {"F0", func(r repos) {
			r.tx.GetPeriodVolumeSumFn = func(_ context.Context, _ uuid.UUID, from, _ time.Time) (decimal.Decimal, error) {
				return sum(older(from))
			}
		}},
		"period commission": {"F2", func(r repos) {
			r.comm.GetPeriodCommissionSumFn = func(_ context.Context, _, _ uuid.UUID, from, _ time.Time) (decimal.Decimal, error) {
				return sum(!older(from))
			}
		}},
		"previous commission": {"F2", func(r repos) {
			r.comm.GetPeriodCommissionSumFn = func(_ context.Context, _, _ uuid.UUID, from, _ time.Time) (decimal.Decimal, error) {
				return sum(older(from))
			}
		}},
		"daily commission": {"F2", func(r repos) {
			r.comm.GetDailyCommissionSumsFn = func(context.Context, uuid.UUID, uuid.UUID, time.Time) (map[string]decimal.Decimal, error) {
				return nil, down
			}
		}},
		"top agents":  {"F0", noIncome},
		"F0 rates":    {"F0", noRates},
		"top traders": {"F1", noIncome},
		"F1 rates":    {"F1", noRates},
		"trader commission": {"F1", func(r repos) {
			r.comm.GetEarnedSinceLinkFn = func(context.Context, []uuid.UUID) (map[uuid.UUID]decimal.Decimal, error) { return nil, down }
		}},
		"F0 split": {"F0", func(r repos) {
			r.comm.GetCommissionSplitF0Fn = func(context.Context, uuid.UUID, uuid.UUID) (*dto.CommissionSplitDTO, error) { return nil, down }
		}},
		"F1 split": {"F1", func(r repos) {
			r.tx.GetLatestDownlineTicketFn = func(context.Context, uuid.UUID, uuid.UUID) (string, error) { return "", down }
		}},
		"network report": {"F0", func(r repos) {
			r.tx.GetNetworkReportFn = func(context.Context, uuid.UUID, time.Time, time.Time) (*dto.NetworkReportDTO, error) {
				return nil, down
			}
		}},
		"unlinked count": {"F0", func(r repos) {
			r.comm.GetUnlinkedCountFn = func(context.Context, uuid.UUID) (int, error) { return 0, down }
		}},
		"nothing": {"F0", nil},
	} {
		t.Run(name, func(t *testing.T) {
			viewer := &entity.TenantUser{ID: uuid.New(), TenantID: uuid.New(), Role: tc.role}
			r := repos{&testutil.MockTransactionRepository{}, &testutil.MockCommissionRepository{}, testutil.NewMockTenantUserRepository(viewer), &testutil.MockAgreementRepository{}, testutil.NewMockWalletRepository()}
			if tc.breaks != nil {
				tc.breaks(r)
			}
			_, err := NewTradeQueryService(r.tx, r.comm, r.member, r.deals, r.wallet).GetOverviewAnalytics(context.Background(), viewer.TenantID, viewer.ID)
			if (tc.breaks != nil) != errors.Is(err, down) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestGetOverviewAnalytics_NetworkReportIsForF0Only(t *testing.T) {
	report := &dto.NetworkReportDTO{Traders: 9, ActiveTraders: 4, ClawbackAmount: decimal.NewFromInt(12)}
	for role, want := range map[string]*dto.NetworkReportDTO{entity.RoleF0: report, entity.RoleF1: nil, entity.RoleF2: nil} {
		viewer := &entity.TenantUser{ID: uuid.New(), TenantID: uuid.New(), Role: role}
		tx := &testutil.MockTransactionRepository{GetNetworkReportFn: func(_ context.Context, tenantID uuid.UUID, from, to time.Time) (*dto.NetworkReportDTO, error) {
			if tenantID != viewer.TenantID || !from.Equal(to.AddDate(0, 0, -30)) {
				t.Errorf("tenant %s from %s to %s", tenantID, from, to)
			}
			return report, nil
		}}
		svc := NewTradeQueryService(tx, &testutil.MockCommissionRepository{}, testutil.NewMockTenantUserRepository(viewer), &testutil.MockAgreementRepository{}, testutil.NewMockWalletRepository())
		out, err := svc.GetOverviewAnalytics(context.Background(), viewer.TenantID, viewer.ID)
		if err != nil {
			t.Fatal(err)
		}
		if out.Network != want {
			t.Errorf("%s got %+v", role, out.Network)
		}
	}
}

func TestGetOverviewAnalytics_OmitsWhatItCannotCompute(t *testing.T) {
	viewer := &entity.TenantUser{ID: uuid.New(), TenantID: uuid.New(), Role: entity.RoleF2}
	previous := decimal.Zero
	comm := &testutil.MockCommissionRepository{GetPeriodCommissionSumFn: func(_ context.Context, _, _ uuid.UUID, from, _ time.Time) (decimal.Decimal, error) {
		if time.Since(from) > 40*24*time.Hour {
			return previous, nil
		}
		return decimal.NewFromInt(30), nil
	}}
	wallets := &testutil.MockWalletRepository{FindByTenantUserFn: func(context.Context, uuid.UUID, uuid.UUID, string) (*entity.WalletAccount, error) {
		return &entity.WalletAccount{AvailableBalance: decimal.NewFromInt(77)}, nil
	}}
	svc := NewTradeQueryService(&testutil.MockTransactionRepository{}, comm, testutil.NewMockTenantUserRepository(viewer), &testutil.MockAgreementRepository{}, wallets)
	out, err := svc.GetOverviewAnalytics(context.Background(), viewer.TenantID, viewer.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Metrics.AccumulatedCommission.IsZero() || !out.Metrics.AvailableBalance.Equal(decimal.NewFromInt(77)) {
		t.Fatalf("the balance is not the commission: %+v", out.Metrics)
	}
	if !out.Metrics.ActualProfit.Equal(decimal.NewFromInt(30)) {
		t.Fatalf("the profit must be the figure its change is computed from: %+v", out.Metrics)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"totalVolumeChangePercent", "actualProfitChangePercent", "changePct"} {
		if strings.Contains(string(raw), key) {
			t.Errorf("%s has no base to compare with: %s", key, raw)
		}
	}
	previous = decimal.NewFromInt(20)
	if out, err = svc.GetOverviewAnalytics(context.Background(), viewer.TenantID, viewer.ID); err != nil || out.Metrics.ActualProfitChangePct == nil || !out.Metrics.ActualProfitChangePct.Equal(decimal.NewFromInt(50)) {
		t.Fatalf("%+v %v", out, err)
	}
}

// Eight days ago is 30 March here, a month before it is 2 March, but 1 April compares with 1 March.
func TestCommissionSummary_ComparesEveryDayAcrossAShortMonth(t *testing.T) {
	booked := map[string]decimal.Decimal{"2026-03-01": decimal.NewFromInt(50), "2026-04-01": decimal.NewFromInt(100)}
	comm := &testutil.MockCommissionRepository{GetDailyCommissionSumsFn: func(_ context.Context, _, _ uuid.UUID, since time.Time) (map[string]decimal.Decimal, error) {
		sums := map[string]decimal.Decimal{}
		for day, amount := range booked {
			if day >= since.Format(time.DateOnly) {
				sums[day] = amount
			}
		}
		return sums, nil
	}}
	out, err := (&tradeQueryService{commRepo: comm}).commissionSummary(context.Background(), uuid.New(), uuid.New(), time.Date(2026, 4, 6, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if p := out.Points[2]; p.Date != "01/04" || p.PreviousDate != "01/03" || !p.PreviousValue.Equal(decimal.NewFromInt(50)) {
		t.Fatalf("%+v", p)
	}
	if out.ChangePct == nil || !out.ChangePct.Equal(decimal.NewFromInt(100)) {
		t.Fatalf("change %v, want 100", out.ChangePct)
	}
}

func TestLinkedInMonth_UsesVietnamTime(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	var members []*entity.TenantUser
	for _, s := range []string{"2026-11-30T16:59:59Z", "2026-11-30T17:00:00Z", "2026-12-31T16:59:59Z", "2026-12-31T17:00:00Z", "2025-12-10T00:00:00Z"} {
		linked := at(s)
		members = append(members, &entity.TenantUser{LinkedAt: &linked})
	}
	members = append(members, &entity.TenantUser{})
	for now, want := range map[string]int{"2026-12-15T00:00:00Z": 2, "2026-11-30T17:00:00Z": 2, "2026-11-30T16:00:00Z": 1, "2026-10-01T00:00:00Z": 0} {
		if got := linkedInMonth(members, at(now)); got != want {
			t.Errorf("at %s: %d, want %d", now, got, want)
		}
	}
}
