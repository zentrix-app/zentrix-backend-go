package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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
	svc                   TradeQueryService
	listCalls             int
	tenantVolumeCalls     int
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

	txRepo := &testutil.MockTransactionRepository{
		ListTradesFilteredFn: func(_ context.Context, _ uuid.UUID, scope repository.TradeScope, _ repository.TransactionListFilter, _, _ int) ([]*repository.TransactionWithAccount, int64, error) {
			f.listCalls++
			tx := &entity.Transaction{ID: uuid.New(), TenantUserID: &scope.Viewer, Type: entity.TransactionTypeTrade}
			return []*repository.TransactionWithAccount{{Transaction: tx, TradingAccountNumber: "MT5-001"}}, 1, nil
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
	f.svc = NewTradeQueryService(txRepo, &testutil.MockCommissionRepository{}, testutil.NewMockTenantUserRepository(f.f0, f.f1, f.f2a, f.f2b, f.f1x), &testutil.MockWalletRepository{})
	return f
}

func TestGetOverviewAnalytics_ScopesVolumePerRole(t *testing.T) {
	f := newOverviewFixture(t)
	for name, tc := range map[string]struct {
		viewer *entity.TenantUser
		want   []uuid.UUID // nil reads the whole tenant
		f2s    int
	}{
		"F0": {f.f0, nil, 2},
		"F1": {f.f1, []uuid.UUID{f.f1.ID, f.f2a.ID, f.f2b.ID}, 2},
		"F2": {f.f2a, []uuid.UUID{f.f2a.ID}, 0},
	} {
		f.tenantVolumeCalls, f.volumeUserIDs = 0, nil
		out, err := f.svc.GetOverviewAnalytics(context.Background(), f.tenantID, tc.viewer.ID)
		if err != nil {
			t.Fatal(name, err)
		}
		if !slices.Equal(f.volumeUserIDs, tc.want) || (f.tenantVolumeCalls > 0) != (tc.want == nil) || out.Metrics.F2MembersCount != tc.f2s {
			t.Errorf("%s: volume of %v, %d tenant-wide reads, %d F2s", name, f.volumeUserIDs, f.tenantVolumeCalls, out.Metrics.F2MembersCount)
		}
	}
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
	if _, err := f.svc.GetEarningsSummary(ctx, otherTenant, f.f0.ID, 30); !errors.Is(err, ErrTradeAccessDenied) {
		t.Fatalf("earnings: got %v, want ErrTradeAccessDenied", err)
	}
	if f.listCalls != 0 {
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
	shares := map[uuid.UUID][]*entity.CommissionTransaction{paid.ID: split(paid, 300, 420, 280), recalled.ID: split(recalled, -150, -210, -140)}
	txRepo := &testutil.MockTransactionRepository{
		ListTradesFilteredFn: func(context.Context, uuid.UUID, repository.TradeScope, repository.TransactionListFilter, int, int) (rows []*repository.TransactionWithAccount, n int64, err error) {
			for _, tx := range []*entity.Transaction{paid, recalled, pending, failed} {
				rows = append(rows, &repository.TransactionWithAccount{Transaction: tx})
			}
			return rows, int64(len(rows)), nil
		},
		FindByExternalIDFn: func(context.Context, uuid.UUID, string) (*entity.Transaction, error) { return paid, nil },
	}
	commRepo := &testutil.MockCommissionRepository{FindByTransactionIDFn: func(_ context.Context, id uuid.UUID) ([]*entity.CommissionTransaction, error) { return shares[id], nil }}
	members := testutil.NewMockTenantUserRepository(f0, f1, f2)
	svc := NewTradeQueryService(txRepo, commRepo, members, testutil.NewMockWalletRepository())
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

// The example of user-spec 4.7: 1000 from the broker, 125 of it the fee; members split 875 and lose 175 of a recall of 200.
func TestTrades_NeverRevealThePlatformFee(t *testing.T) {
	n := decimal.RequireFromString
	tenantID := uuid.New()
	f0 := &entity.TenantUser{ID: uuid.New(), TenantID: tenantID, Role: entity.RoleF0}
	f1 := &entity.TenantUser{ID: uuid.New(), TenantID: tenantID, Role: entity.RoleF1, ParentTenantUserID: &f0.ID}
	f2 := &entity.TenantUser{ID: uuid.New(), TenantID: tenantID, Role: entity.RoleF2, ParentTenantUserID: &f1.ID}
	members := []*entity.TenantUser{f0, f1, f2}
	tx := func(kind, rebate, fee string) *entity.Transaction {
		perLot := n("2.5")
		return &entity.Transaction{ID: uuid.New(), TenantID: tenantID, TenantUserID: &f2.ID, F0TenantUserID: &f0.ID, F1TenantUserID: &f1.ID, ExternalTransactionID: kind,
			Type: kind, Status: entity.TransactionStatusProcessed, RebateAmount: n(rebate), RebateUsd: n(rebate), PlatformFeeUsd: n(fee), PlatformFeePerLot: &perLot}
	}
	r1, r2 := n("70"), n("40")
	var paid []*entity.CommissionTransaction
	for i, amount := range []string{"262.5", "367.5", "245"} {
		paid = append(paid, &entity.CommissionTransaction{BeneficiaryTenantUserID: members[i].ID, Role: members[i].Role, R1Used: &r1, R2Used: &r2, CommissionAmount: n(amount), Held: true})
	}
	split := func(linked bool, recalled ...string) repository.TradeSlices {
		out := repository.TradeSlices{Paid: paid, Linked: linked, Recalled: map[uuid.UUID]decimal.Decimal{}}
		for i, amount := range recalled {
			out.Recalled[members[i].ID] = n(amount)
		}
		return out
	}
	for name, tc := range map[string]struct {
		trade  *entity.Transaction
		recall *entity.Transaction
		slices repository.TradeSlices
		want   [3]string // what F0, F1 and F2 read
	}{
		"no recall": {tx("TRADE", "1000", "125"), nil, split(true), [3]string{
			"settled, mine 262.5 held, listed 875, all 875, 30%=262.5-0 42%=367.5-0 28%=245-0",
			"settled, mine 367.5 held, listed 612.5, all 875, 60%=367.5-0 40%=245-0",
			"settled, mine 245 held, listed 245"}},
		"part recalled": {tx("TRADE", "1000", "125"), tx("CLAWBACK", "-200", "-25"), split(true, "52.5", "73.5", "49"), [3]string{
			"partialClawback 20% 175, mine 210 held, listed 875, all 875, 30%=262.5-52.5 42%=367.5-73.5 28%=245-49",
			"partialClawback 20% 122.5, mine 294 held, listed 612.5, all 875, 60%=367.5-73.5 40%=245-49",
			"partialClawback 0% 49, mine 196 held, listed 245"}},
		"all recalled": {tx("TRADE", "1000", "125"), tx("CLAWBACK", "-1000", "-125"), split(true, "262.5", "367.5", "245"), [3]string{
			"fullClawback 100% 875, mine 0 recalled, listed 875, all 875, 30%=262.5-262.5 42%=367.5-367.5 28%=245-245",
			"fullClawback 100% 612.5, mine 0 recalled, listed 612.5, all 875, 60%=367.5-367.5 40%=245-245",
			"fullClawback 0% 245, mine 0 recalled, listed 245"}},
		"the fee took it all": {tx("TRADE", "1000", "1000"), tx("CLAWBACK", "-200", "-200"), repository.TradeSlices{Linked: true}, [3]string{
			"settled, mine 0 no_rebate, listed 0, all 0,", "settled, mine 0 no_rebate, listed 0, all 0,", "settled, mine 0 no_rebate, listed 0"}},
		"the fee took it all, not linked": {tx("TRADE", "1000", "1000"), nil, repository.TradeSlices{}, [3]string{
			"settled, mine 0 no_rebate, listed 0, all 0,", "settled, mine 0 no_rebate, listed 0, all 0,", "settled, mine 0 no_rebate, listed 0"}},
	} {
		txRepo := &testutil.MockTransactionRepository{
			FindByExternalIDFn: func(context.Context, uuid.UUID, string) (*entity.Transaction, error) { return tc.trade, nil },
			ListClawbacksFn: func(context.Context, uuid.UUID, uuid.UUID) ([]*entity.Transaction, error) {
				if tc.recall == nil {
					return nil, nil
				}
				return []*entity.Transaction{tc.recall}, nil
			},
			ListTradesFilteredFn: func(context.Context, uuid.UUID, repository.TradeScope, repository.TransactionListFilter, int, int) ([]*repository.TransactionWithAccount, int64, error) {
				return []*repository.TransactionWithAccount{{Transaction: tc.trade}}, 1, nil
			},
		}
		commRepo := &testutil.MockCommissionRepository{FindTradeSlicesFn: func(context.Context, []uuid.UUID) (map[uuid.UUID]*repository.TradeSlices, error) {
			return map[uuid.UUID]*repository.TradeSlices{tc.trade.ID: &tc.slices}, nil
		}}
		svc := NewTradeQueryService(txRepo, commRepo, testutil.NewMockTenantUserRepository(f0, f1, f2), testutil.NewMockWalletRepository())
		for i, viewer := range members {
			d, err := svc.GetTradeDetail(context.Background(), tenantID, viewer.ID, "TRADE")
			if err != nil {
				t.Fatal(name, err)
			}
			items, _, err := svc.ListTrades(context.Background(), tenantID, viewer.ID, dto.TradeListQuery{})
			if err != nil {
				t.Fatal(name, err)
			}
			asAdmin, _, err := svc.ListTrades(WithAdminViewer(context.Background()), tenantID, viewer.ID, dto.TradeListQuery{})
			if err != nil {
				t.Fatal(name, err)
			}

			got := d.Status
			if d.Clawback != nil {
				got += fmt.Sprintf(" %s%% %s", d.Clawback.RatePercent, d.Clawback.Amount)
			}
			state := d.Mine.State
			if d.Mine.ZeroReason != nil {
				state = *d.Mine.ZeroReason
			}
			got += fmt.Sprintf(", mine %s %s, listed %s", d.Mine.Net, state, items[0].RebateUSD)
			if d.Split != nil {
				got += fmt.Sprintf(", all %s,", d.Split.Total)
				whole := d.Commission
				if viewer == f1 {
					whole = d.BranchAmount
				}
				sum := decimal.Zero
				for _, r := range d.Recipients {
					got += fmt.Sprintf(" %s%%=%s-%s", r.SharePercent, r.Original, r.Clawback)
					sum = sum.Add(r.Original)
				}
				if !whole.Equal(sum) || !whole.Equal(items[0].RebateUSD) {
					t.Errorf("%s: %s reads %s of %s", name, viewer.Role, sum, whole)
				}
			}
			if got != tc.want[i] {
				t.Errorf("%s:\n got %s\nwant %s", name, got, tc.want[i])
			}

			raw, err := json.Marshal([]any{d, items, asAdmin})
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range []string{"platform", `"1000"`, `"125"`, `"2.5"`, `"200"`, `"25"`, `"-200"`, `"-1000"`} {
				if strings.Contains(strings.ToLower(string(raw)), secret) {
					t.Errorf("%s: %s reads %s in %s", name, viewer.Role, secret, raw)
				}
			}
		}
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
	noFlows := func(context.Context, uuid.UUID, uuid.UUID, *time.Time, bool) ([]entity.PaidFlow, error) {
		return nil, down
	}
	older := func(from time.Time) bool { return time.Since(from) > 40*24*time.Hour }
	type repos struct {
		tx     *testutil.MockTransactionRepository
		comm   *testutil.MockCommissionRepository
		member *testutil.MockTenantUserRepository
		wallet *testutil.MockWalletRepository
	}
	for name, tc := range map[string]struct {
		role   string
		breaks func(r repos)
	}{
		"wallet": {"F2", func(r repos) {
			r.wallet.FindByTenantUserFn = func(context.Context, uuid.UUID, uuid.UUID, string) (*entity.WalletAccount, error) { return nil, down }
		}},
		"latest clawback": {"F2", func(r repos) {
			r.comm.FindLatestRecallFn = func(context.Context, uuid.UUID, uuid.UUID) (string, decimal.Decimal, error) {
				return "", decimal.Zero, down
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
		"agents": {"F0", func(r repos) {
			r.comm.ListAgentsFn = func(context.Context, uuid.UUID, uuid.UUID) ([]dto.TopAgentDTO, error) { return nil, down }
		}},
		"traders": {"F1", func(r repos) {
			r.comm.ListTradersFn = func(context.Context, uuid.UUID, uuid.UUID, []uuid.UUID) ([]dto.TopTraderDTO, error) { return nil, down }
		}},
		"F0 split": {"F0", func(r repos) { r.comm.ListPaidFlowsFn = noFlows }},
		"F1 split": {"F1", func(r repos) { r.comm.ListPaidFlowsFn = noFlows }},
		"sample trade": {"F0", func(r repos) {
			r.comm.GetSampleTicketFn = func(context.Context, *entity.TenantUser) (string, error) { return "", down }
		}},
		"R2": {"F1", func(r repos) {
			r.comm.GetCurrentR2Fn = func(context.Context, uuid.UUID, uuid.UUID) (*decimal.Decimal, error) { return nil, down }
		}},
		"network report": {"F0", func(r repos) {
			r.tx.GetNetworkReportFn = func(context.Context, uuid.UUID, time.Time, time.Time) (*dto.NetworkReportDTO, error) {
				return nil, down
			}
		}},
		"unlinked count": {"F0", func(r repos) {
			r.comm.GetDirectTraderCountFn = func(context.Context, uuid.UUID) (int, error) { return 0, down }
		}},
		"nothing": {"F0", nil},
	} {
		t.Run(name, func(t *testing.T) {
			viewer := &entity.TenantUser{ID: uuid.New(), TenantID: uuid.New(), Role: tc.role}
			r := repos{&testutil.MockTransactionRepository{}, &testutil.MockCommissionRepository{}, testutil.NewMockTenantUserRepository(viewer), testutil.NewMockWalletRepository()}
			if tc.breaks != nil {
				tc.breaks(r)
			}
			_, err := NewTradeQueryService(r.tx, r.comm, r.member, r.wallet).GetOverviewAnalytics(context.Background(), viewer.TenantID, viewer.ID)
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
		tx := &testutil.MockTransactionRepository{GetNetworkReportFn: func(_ context.Context, f0ID uuid.UUID, from, to time.Time) (*dto.NetworkReportDTO, error) {
			if f0ID != viewer.ID || !from.Equal(to.AddDate(0, 0, -30)) {
				t.Errorf("tenant %s from %s to %s", f0ID, from, to)
			}
			return report, nil
		}}
		svc := NewTradeQueryService(tx, &testutil.MockCommissionRepository{}, testutil.NewMockTenantUserRepository(viewer), testutil.NewMockWalletRepository())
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
	svc := NewTradeQueryService(&testutil.MockTransactionRepository{}, comm, testutil.NewMockTenantUserRepository(viewer), wallets)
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
