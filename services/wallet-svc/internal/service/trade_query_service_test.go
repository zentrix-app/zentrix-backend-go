package service

import (
	"context"
	"errors"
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
		ListByTenantFn: func(_ context.Context, _ uuid.UUID, _, _ int) ([]*entity.Transaction, error) {
			f.tenantListCalls++
			return tenantWide, nil
		},
		ListByTenantUserFn: func(_ context.Context, _ uuid.UUID, tuID uuid.UUID, _, _ int) ([]*entity.Transaction, error) {
			f.listUserIDs = []uuid.UUID{tuID}
			var out []*entity.Transaction
			for _, tx := range tenantWide {
				if *tx.TenantUserID == tuID {
					out = append(out, tx)
				}
			}
			return out, nil
		},
		ListByDownlinesFn: func(_ context.Context, _ uuid.UUID, ids []uuid.UUID, _, _ int) ([]*entity.Transaction, error) {
			f.listUserIDs = ids
			var out []*entity.Transaction
			for _, tx := range tenantWide {
				for _, id := range ids {
					if *tx.TenantUserID == id {
						out = append(out, tx)
					}
				}
			}
			return out, nil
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
		GetPeriodVolumeSumByUsersFn: func(_ context.Context, _ uuid.UUID, ids []uuid.UUID, _, _ time.Time) (decimal.Decimal, error) {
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
	f.svc = NewTradeQueryService(f.txRepo, commRepo, tuRepo, &testutil.MockWalletRepository{})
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
