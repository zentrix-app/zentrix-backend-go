//go:build pgintegration

package repository

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestPG_ListTradesFilters(t *testing.T) {
	dsn := os.Getenv("WALLET_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("WALLET_PG_TEST_DSN not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	insert := func(sql string, args ...any) (id uuid.UUID) {
		t.Helper()
		if err := tx.QueryRow(ctx, sql+" RETURNING id", args...).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	newTenant := func() uuid.UUID {
		return insert(`INSERT INTO tenants (code, name) VALUES ($1, 'pg')`, uuid.NewString())
	}
	// Letters only: a digit in an email could match a searched account number.
	noDigits := func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r - '0' + 'g'
		}
		return r
	}
	linked := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	member := func(tenant uuid.UUID, name, email, role string, parent *uuid.UUID) uuid.UUID {
		t.Helper()
		var user int64
		if err := tx.QueryRow(ctx, `INSERT INTO users (name, email) VALUES ($1, $2) RETURNING id`, "Global "+email, email+strings.Map(noDigits, uuid.NewString())+"@pg.test").Scan(&user); err != nil {
			t.Fatal(err)
		}
		// The global profile name differs from the one this broker sent, which is the only one the portal shows.
		return insert(`INSERT INTO tenant_users (tenant_id, user_id, external_user_uuid, display_name, role, parent_tenant_user_id, linked_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, tenant, user, "ext-"+email, name, role, parent, linked)
	}
	account := func(tenant uuid.UUID, owner *uuid.UUID, number string) uuid.UUID {
		return insert(`INSERT INTO trading_accounts (tenant_id, tenant_user_id, account_number) VALUES ($1, $2, $3)`, tenant, owner, number)
	}
	var master *uuid.UUID // the F0 of the trades that follow
	trade := func(tenant uuid.UUID, owner *uuid.UUID, acc uuid.UUID, ticket, symbol string, daysAfterLink int) {
		insert(`INSERT INTO transactions (tenant_id, tenant_user_id, trading_account_id, external_transaction_id, symbol, close_time, rebate_amount, rebate_usd, f0_tenant_user_id)
			VALUES ($1, $2, $3, $4, $5, $6, 1, 1, $7)`, tenant, owner, acc, ticket, symbol, linked.AddDate(0, 0, daysAfterLink), master)
	}

	tenant := newTenant()
	f0 := member(tenant, "Master", "master", "F0", nil)
	lan := member(tenant, "Lan Pham", "lan", "F1", &f0)
	minh := member(tenant, "Minh Tran", "minh", "F1", &f0)
	hoa := member(tenant, "Hoa_Nguyen", "secret", "F2", &lan)
	nameless := member(tenant, "", "noname", "F2", &minh)
	lanAcc, hoaAcc, minhAcc := account(tenant, &lan, "7001"), account(tenant, &hoa, "7002"), account(tenant, &nameless, "8001")
	loose := account(tenant, nil, "9001")

	master = &f0
	trade(tenant, &lan, lanAcc, "T-lan", "XAUUSD", 1)
	trade(tenant, &hoa, hoaAcc, "T-hoa", "EURUSD", 1)
	trade(tenant, nil, hoaAcc, "T-hoa-by-account", "XAUUSD", 2)
	trade(tenant, &hoa, hoaAcc, "T-hoa-before-link", "XAUUSD", -1)
	trade(tenant, &nameless, minhAcc, "T-nameless", "EURUSD", 1)
	trade(tenant, nil, loose, "T-loose", "BTCUSD", 1)

	// Another F0 of the same broker, and a trade that waits for its trader's place.
	f0b := member(tenant, "Second Master", "master2", "F0", nil)
	far := member(tenant, "Far", "far", "F1", &f0b)
	master = &f0b
	trade(tenant, &far, account(tenant, &far, "9101"), "T-far", "XAUUSD", 1)
	master = nil
	trade(tenant, nil, account(tenant, nil, "9102"), "T-waiting", "XAUUSD", 1)

	other := newTenant()
	stranger := member(other, "Lan Pham", "lan", "F2", nil)
	trade(other, &stranger, account(other, &stranger, "7001"), "T-other-tenant", "XAUUSD", 1)

	repo := NewTransactionRepository(tx)
	all := []string{"T-hoa", "T-hoa-before-link", "T-hoa-by-account", "T-lan", "T-loose", "T-nameless"}
	cases := []struct {
		name   string
		viewer *uuid.UUID
		filter TransactionListFilter
		want   []string
	}{
		{"no filter", &f0, TransactionListFilter{}, all},
		{"trader, also when only the account names the owner", &f0, TransactionListFilter{TraderID: &hoa}, []string{"T-hoa", "T-hoa-before-link", "T-hoa-by-account"}},
		{"agent counts the downline from its link time", &f0, TransactionListFilter{AgentID: &lan}, []string{"T-hoa", "T-hoa-by-account", "T-lan"}},
		{"agent with a trader", &f0, TransactionListFilter{AgentID: &lan, TraderID: &hoa}, []string{"T-hoa", "T-hoa-by-account"}},
		{"trader of another branch", &f0, TransactionListFilter{AgentID: &minh, TraderID: &hoa}, nil},
		{"account is exact", &f0, TransactionListFilter{Account: "700"}, nil},
		{"account", &f0, TransactionListFilter{Account: "7001"}, []string{"T-lan"}},
		{"search ticket", &f0, TransactionListFilter{Search: "t-LOO"}, []string{"T-loose"}},
		{"search symbol", &f0, TransactionListFilter{Search: "eur"}, []string{"T-hoa", "T-nameless"}},
		{"search account", &f0, TransactionListFilter{Search: "900"}, []string{"T-loose"}},
		{"search name", &f0, TransactionListFilter{Search: "lan p"}, []string{"T-lan"}},
		{"search broker id of a member shown without a name", &f0, TransactionListFilter{Search: "ext-noname"}, []string{"T-nameless"}},
		{"search does not reveal the name of another broker", &f0, TransactionListFilter{Search: "global"}, nil},
		{"search does not reveal a hidden email", &f0, TransactionListFilter{Search: "secret"}, nil},
		{"search wildcards are literal", &f0, TransactionListFilter{Search: "%"}, nil},
		{"search underscore is literal", &f0, TransactionListFilter{Search: "a_n"}, []string{"T-hoa", "T-hoa-before-link", "T-hoa-by-account"}},
		{"search with another filter", &f0, TransactionListFilter{Search: "xau", TraderID: &lan}, []string{"T-lan"}},
		{"another F0 has only his own trees", &f0b, TransactionListFilter{}, []string{"T-far"}},
		{"F0 cannot reach another F0's trades by trader", &f0, TransactionListFilter{TraderID: &far}, nil},
		{"F0 cannot reach another F0's trades by agent", &f0b, TransactionListFilter{AgentID: &lan}, nil},
		{"F0 cannot reach another F0's trades by search", &f0, TransactionListFilter{Search: "far"}, nil},
		{"F1 cannot reach another branch by trader", &lan, TransactionListFilter{TraderID: &nameless}, nil},
		{"F1 cannot reach another branch by agent", &lan, TransactionListFilter{AgentID: &minh}, nil},
		{"F1 cannot reach another branch by account", &lan, TransactionListFilter{Account: "8001"}, nil},
		{"F1 cannot reach another branch by search", &lan, TransactionListFilter{Search: "noname"}, nil},
		{"F1 filters inside its branch", &lan, TransactionListFilter{TraderID: &hoa}, []string{"T-hoa", "T-hoa-by-account"}},
		{"F2 cannot reach its agent", &hoa, TransactionListFilter{TraderID: &lan}, nil},
	}
	roles := map[uuid.UUID]string{f0: "F0", f0b: "F0", lan: "F1", hoa: "F2"}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rows, total, err := repo.ListTradesFiltered(ctx, tenant, TradeScope{Viewer: *tc.viewer, Role: roles[*tc.viewer]}, tc.filter, 50, 0)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, row := range rows {
				got = append(got, row.Transaction.ExternalTransactionID)
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) || total != int64(len(tc.want)) {
				t.Fatalf("got %v (total %d), want %v", got, total, tc.want)
			}
		})
	}
}
