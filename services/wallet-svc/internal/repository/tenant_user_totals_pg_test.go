//go:build pgintegration

package repository

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

// referenceTotals states the rules with plain ORs; it is what every member lookup used to run.
const referenceTotals = `
	SELECT tu.id,
	       COALESCE((SELECT SUM(t.lots) FROM transactions t JOIN trading_accounts ta ON t.trading_account_id = ta.id WHERE (ta.tenant_user_id = tu.id OR (tu.role = 'F1' AND ta.tenant_user_id IN (SELECT id FROM tenant_users WHERE parent_tenant_user_id = tu.id))) AND t.type = 'TRADE'), 0),
	       COALESCE((SELECT SUM(t.lots) FROM transactions t JOIN trading_accounts ta ON t.trading_account_id = ta.id JOIN tenant_users o ON o.id = COALESCE(t.tenant_user_id, ta.tenant_user_id) WHERE (o.id = tu.id OR (tu.role = 'F1' AND o.parent_tenant_user_id = tu.id)) AND (o.role = 'F1' OR (t.close_time >= date_trunc('second', o.linked_at) AND COALESCE((SELECT bool_and(x.beneficiary_tenant_user_id = o.parent_tenant_user_id) FROM commission_transactions x WHERE x.role = 'F1' AND x.transaction_id = t.id), TRUE))) AND t.type = 'TRADE'), 0),
	       COALESCE((SELECT SUM(ct.commission_amount) FROM commission_transactions ct WHERE ct.beneficiary_tenant_user_id = tu.id AND ct.status = 'POSTED'), 0),
	       COALESCE((SELECT SUM(ct.commission_amount) FROM commission_transactions ct JOIN transactions t ON t.id = ct.transaction_id WHERE ct.beneficiary_tenant_user_id = tu.id AND ct.status = 'POSTED' AND (tu.role <> 'F2' OR (t.close_time >= date_trunc('second', tu.linked_at) AND COALESCE((SELECT bool_and(x.beneficiary_tenant_user_id = tu.parent_tenant_user_id) FROM commission_transactions x WHERE x.role = 'F1' AND x.transaction_id = COALESCE(t.original_transaction_id, t.id)), TRUE)))), 0)
	FROM tenant_users tu WHERE tu.tenant_id = $1`

// referenceIncome is what member $2 may see of each node: the trades that paid it as the F1, those of its own and of the members
// below it that paid no F1, and the clawbacks of both.
const referenceIncome = `
	WITH line AS (
		SELECT n.id AS node_id, t.id
		FROM tenant_users n
		JOIN transactions t ON t.tenant_id = n.tenant_id AND t.type = 'TRADE'
		JOIN trading_accounts ta ON ta.id = t.trading_account_id
		LEFT JOIN tenant_users o ON o.id = COALESCE(t.tenant_user_id, ta.tenant_user_id)
		LEFT JOIN commission_transactions f1 ON f1.transaction_id = t.id AND f1.role = 'F1' AND f1.status = 'POSTED'
		WHERE n.tenant_id = $1 AND CASE WHEN f1.id IS NOT NULL THEN f1.beneficiary_tenant_user_id = n.id
			ELSE t.status = 'PROCESSED' AND (o.id = n.id OR o.parent_tenant_user_id = n.id)
			     AND (t.close_time >= date_trunc('second', o.linked_at) OR (o.id = n.id AND o.linked_at IS NULL)) END
	), counted AS (
		SELECT l.node_id, CASE WHEN t.type = 'TRADE' THEN t.lots ELSE 0 END AS lots, t.rebate_usd,
		       (SELECT SUM(ct.commission_amount) FROM commission_transactions ct WHERE ct.transaction_id = t.id AND ct.role = 'F1' AND ct.status = 'POSTED') AS agent,
		       (SELECT SUM(ct.commission_amount) FROM commission_transactions ct WHERE ct.transaction_id = t.id AND ct.beneficiary_tenant_user_id = $2 AND ct.status = 'POSTED') AS viewer
		FROM line l JOIN transactions t ON t.id = l.id OR (t.original_transaction_id = l.id AND t.type = 'CLAWBACK')
	)
	SELECT n.id, n.role, COALESCE(SUM(c.rebate_usd), 0), COALESCE(SUM(c.viewer), 0), COALESCE(SUM(c.lots), 0), COALESCE(SUM(c.agent), 0)
	FROM tenant_users n LEFT JOIN counted c ON c.node_id = n.id WHERE n.tenant_id = $1 GROUP BY 1, 2`

func TestPG_ViewerIncomeMatchesTheReference(t *testing.T) {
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
	seed := time.Now().UnixNano()
	t.Logf("seed %d", seed)
	rnd := rand.New(rand.NewSource(seed))
	var withRebate, withCommission int
	for range 8 {
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		tenant := randomTree(t, tx, rnd)
		viewer := &entity.TenantUser{TenantID: tenant}
		if err := tx.QueryRow(ctx, `SELECT id FROM tenant_users WHERE tenant_id = $1 AND role = 'F0'`, tenant).Scan(&viewer.ID); err != nil {
			t.Fatal(err)
		}

		var nodes []*entity.TenantUser
		want := map[uuid.UUID][4]decimal.Decimal{}
		rows, err := tx.Query(ctx, referenceIncome, tenant, viewer.ID)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			n := &entity.TenantUser{}
			var w [4]decimal.Decimal
			if err := rows.Scan(&n.ID, &n.Role, &w[0], &w[1], &w[2], &w[3]); err != nil {
				t.Fatal(err)
			}
			want[n.ID] = w
			nodes = append(nodes, n)
		}
		if rows.Err() != nil {
			t.Fatal(rows.Err())
		}
		repo := NewTenantUserRepository(tx)
		check := func(how string, n *entity.TenantUser) {
			w := want[n.ID]
			if n.ViewerCommission == nil || !n.ViewerCommission.Equal(w[1]) || (n.BranchRebate != nil) != (n.Role == entity.RoleF1) ||
				(n.BranchRebate != nil && (!n.BranchRebate.Equal(w[0]) || !n.TotalLots.Equal(w[2]) || !n.TotalCommission.Equal(w[3]))) {
				t.Fatalf("seed %d %s %s %s: got %v/%v/%s/%s, want %v", seed, how, n.Role, n.ID, n.BranchRebate, n.ViewerCommission, n.TotalLots, n.TotalCommission, w)
			}
			if n.BranchRebate != nil && !w[0].IsZero() {
				withRebate++
			}
			if !w[1].IsZero() {
				withCommission++
			}
		}
		if err := repo.LoadViewerIncome(ctx, viewer, nodes...); err != nil {
			t.Fatal(err)
		}
		for _, n := range nodes {
			check("batch", n)
			single := &entity.TenantUser{ID: n.ID, Role: n.Role}
			if err := repo.LoadViewerIncome(ctx, viewer, single); err != nil {
				t.Fatal(err)
			}
			check("single", single)
		}
		_ = tx.Rollback(ctx)
	}
	if withRebate == 0 || withCommission == 0 {
		t.Fatal("the random data exercised nothing")
	}
}

func TestPG_TotalsMatchTheReference(t *testing.T) {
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
	seed := time.Now().UnixNano()
	t.Logf("seed %d", seed)
	rnd := rand.New(rand.NewSource(seed))
	var compared, withLots, narrower, lessCommission int
	for range 25 {
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		tenant := randomTree(t, tx, rnd)

		var users []*entity.TenantUser
		want := map[uuid.UUID][4]decimal.Decimal{}
		rows, err := tx.Query(ctx, referenceTotals, tenant)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var id uuid.UUID
			var w [4]decimal.Decimal
			if err := rows.Scan(&id, &w[0], &w[1], &w[2], &w[3]); err != nil {
				t.Fatal(err)
			}
			want[id] = w
			users = append(users, &entity.TenantUser{ID: id})
		}
		if rows.Err() != nil {
			t.Fatal(rows.Err())
		}
		repo := NewTenantUserRepository(tx)
		check := func(how string, u *entity.TenantUser) {
			w := want[u.ID]
			if !u.TotalLots.Equal(w[0]) || !u.BranchLots.Equal(w[1]) || !u.TotalCommission.Equal(w[2]) || !u.BranchCommission.Equal(w[3]) {
				t.Fatalf("seed %d %s %s: got %s/%s/%s/%s, want %v", seed, how, u.ID, u.TotalLots, u.BranchLots, u.TotalCommission, u.BranchCommission, w)
			}
			compared++
			if w[0].IsPositive() {
				withLots++
			}
			if !w[0].Equal(w[1]) {
				narrower++
			}
			if !w[2].Equal(w[3]) {
				lessCommission++
			}
		}
		if err := repo.LoadTotals(ctx, users...); err != nil {
			t.Fatal(err)
		}
		for _, u := range users {
			check("batch", u)
			single, err := repo.FindByID(ctx, u.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := repo.LoadTotals(ctx, single, single); err != nil {
				t.Fatal(err)
			}
			check("single", single)
		}
		_ = tx.Rollback(ctx)
	}
	t.Logf("%d comparisons, %d with lots, %d where the branch view differs", compared, withLots, narrower)
	if withLots == 0 || narrower == 0 || lessCommission == 0 {
		t.Fatal("the random data exercised nothing")
	}
}

// randomTree also builds shapes the application never writes, so the rewrite is equal and not merely equal on good data.
func randomTree(t *testing.T, tx pgx.Tx, rnd *rand.Rand) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	scan := func(dest any, sql string, args ...any) {
		if err := tx.QueryRow(ctx, sql, args...).Scan(dest); err != nil {
			t.Fatal(err)
		}
	}
	tenant := uuid.New()
	scan(&tenant, `INSERT INTO tenants (id, code, name) VALUES ($1::uuid, $1::uuid::text, 'pg') RETURNING id`, tenant)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var members []uuid.UUID
	pick := func() *uuid.UUID {
		if len(members) == 0 || rnd.Intn(5) == 0 {
			return nil
		}
		return &members[rnd.Intn(len(members))]
	}
	for i := range 25 {
		role := []string{"F1", "F2", "F1", "F2", "F2"}[rnd.Intn(5)]
		if i == 0 {
			role = "F0"
		}
		var linked *time.Time
		if rnd.Intn(4) > 0 {
			at := base.Add(time.Duration(rnd.Intn(20_000)) * time.Millisecond)
			linked = &at
		}
		var user int64
		scan(&user, `INSERT INTO users (email) VALUES ($1) RETURNING id`, uuid.NewString()+"@pg.test")
		id := uuid.New()
		scan(&id, `INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role, parent_tenant_user_id, linked_at)
			VALUES ($1::uuid, $2, $3, $1::uuid::text, $4, $5, $6) RETURNING id`, id, tenant, user, role, pick(), linked)
		members = append(members, id)
		if rnd.Intn(15) == 0 {
			scan(&id, `UPDATE tenant_users SET parent_tenant_user_id = id WHERE id = $1 RETURNING id`, id)
		}
	}
	var accounts []uuid.UUID
	for i := range 30 {
		var id uuid.UUID
		scan(&id, `INSERT INTO trading_accounts (tenant_id, tenant_user_id, account_number) VALUES ($1, $2, $3) RETURNING id`, tenant, pick(), fmt.Sprint(i))
		accounts = append(accounts, id)
	}
	var trades []uuid.UUID
	for i := range 150 {
		kind := "TRADE"
		var original *uuid.UUID
		if rnd.Intn(6) == 0 {
			kind = "CLAWBACK"
			if len(trades) > 0 && rnd.Intn(4) > 0 {
				original = &trades[rnd.Intn(len(trades))]
			}
		}
		owner := pick()
		if rnd.Intn(2) == 0 {
			owner = nil
		}
		var id uuid.UUID
		rebate := decimal.New(int64(rnd.Intn(3_000_000)-500_000), -6)
		scan(&id, `INSERT INTO transactions (tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type, symbol, lots, close_time, rebate_amount, rebate_usd, status, original_transaction_id)
			VALUES ($1, $2, $3, $4, $5, 'X', $6, $7, $8, $8, $9, $10) RETURNING id`, tenant, owner, accounts[rnd.Intn(len(accounts))], fmt.Sprint(i), kind,
			decimal.New(int64(rnd.Intn(500)), -2), base.Add(time.Duration(rnd.Intn(40))*500*time.Millisecond),
			rebate, []string{"PROCESSED", "PROCESSED", "PENDING"}[rnd.Intn(3)], original)
		if kind == "TRADE" {
			trades = append(trades, id)
		}
		paid := id
		if rnd.Intn(2) == 0 {
			scan(&id, `INSERT INTO commission_transactions (tenant_id, transaction_id, beneficiary_tenant_user_id, role, base_amount, commission_amount, status)
				VALUES ($1, $2, $3, 'F0', 1, $4, 'POSTED') RETURNING id`, tenant, paid, members[0], decimal.New(int64(rnd.Intn(2_000_000)-500_000), -6))
		}
		if b := pick(); b != nil {
			scan(&id, `INSERT INTO commission_transactions (tenant_id, transaction_id, beneficiary_tenant_user_id, role, base_amount, commission_amount, status)
				VALUES ($1, $2, $3, 'F1', 1, $4, $5) RETURNING id`, tenant, paid, *b, decimal.New(int64(rnd.Intn(2_000_000)-500_000), -6), []string{"POSTED", "REVERSED"}[rnd.Intn(2)])
		}
	}
	return tenant
}
