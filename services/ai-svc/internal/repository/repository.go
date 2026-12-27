// Package repository reads one viewer's cashflow numbers; every query is limited to what user-spec section 1 lets that role see.
package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/tradesql"
)

const (
	RoleF0 = "F0"
	RoleF1 = "F1"
	RoleF2 = "F2"
)

// ErrNoMembership means the token does not match an active user with an active membership in an active tenant.
var ErrNoMembership = errors.New("active tenant membership not found")

type Viewer struct {
	ID       uuid.UUID
	TenantID uuid.UUID
	Role     string
	// R2 is the rate an F1 gives its traders; nil for the other roles.
	R2 *decimal.Decimal
}

type Balance struct {
	Available decimal.Decimal
	Pending   decimal.Decimal
	Withdrawn decimal.Decimal
	// Held is commission earned but not yet paid by the broker, so it cannot be withdrawn.
	Held decimal.Decimal
}

// SymbolFlow is the viewer's own commission on one symbol, never the broker's gross rebate.
type SymbolFlow struct {
	Symbol    string
	Gross     decimal.Decimal
	Clawback  decimal.Decimal
	Clawbacks int
	Recent7d  decimal.Decimal
	Prior7d   decimal.Decimal
}

type SymbolVolume struct {
	Symbol string
	Lots   decimal.Decimal
	Trades int
}

// ProductFlow is the viewer's own commission on one symbol from one direct downline, in the current and the previous period.
// Trades, lots and money all follow the posting time, so amounts per lot compare the same trades.
type ProductFlow struct {
	// BranchID is nil for trades outside every branch, such as the viewer's own.
	BranchID       *uuid.UUID
	Symbol         string
	Trades         int
	PreviousTrades int
	Lots           decimal.Decimal
	PreviousLots   decimal.Decimal
	Gross          decimal.Decimal
	Clawback       decimal.Decimal
	Clawbacks      int
	PreviousNet    decimal.Decimal
	Recent7d       decimal.Decimal
	Prior7d        decimal.Decimal
}

// Branch is one direct downline with everyone below it.
type Branch struct {
	ID           uuid.UUID
	Name         string
	ReferralCode string
	R1           *decimal.Decimal
	R2           *decimal.Decimal
	SubMembers   int
	Lots         decimal.Decimal
	// Commission and Clawback total the member and everyone below, without the viewer's share; never one agent's own income.
	Commission decimal.Decimal
	Clawback   decimal.Decimal
	// Viewer* is what the viewer earned from, or lost to, this branch; Branches leaves it at zero and AddViewerFlows fills it.
	ViewerRecent7d  decimal.Decimal
	ViewerPrior7d   decimal.Decimal
	ViewerClawback  decimal.Decimal
	ViewerClawbacks int
}

// Window bounds a briefing: From starts the period, Previous the period before it, Prior the previous 7 days.
type Window struct {
	Previous, From, Prior, Recent, To time.Time
}

// tradeClosed is when the trade behind a row of transactions t closed; a clawback keeps the close time of its trade.
// Only clawbacks look that trade up, which a join would do for every row.
const tradeClosed = `CASE WHEN t.original_transaction_id IS NULL THEN t.close_time
			         ELSE COALESCE((SELECT o.close_time FROM transactions o WHERE o.id = t.original_transaction_id), t.close_time) END`

type Repository struct{ db database.DBTX }

func New(db database.DBTX) *Repository { return &Repository{db: db} }

// queryPeriod plans the query for its own arguments every time. A cached statement switches to a generic plan after five runs,
// which guesses how much of the period to read; that costs far more than the planning it saves.
func (r *Repository) queryPeriod(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return r.db.Query(ctx, sql, append([]any{pgx.QueryExecModeCacheDescribe}, args...)...)
}

// Role comes from the database: the token only snapshots it at login.
func (r *Repository) Viewer(ctx context.Context, tenantID, tenantUserID uuid.UUID, now time.Time) (*Viewer, error) {
	v := Viewer{ID: tenantUserID, TenantID: tenantID}
	err := r.db.QueryRow(ctx, `
		SELECT tu.role,
		       CASE WHEN tu.role = 'F1' THEN (
		           SELECT rate FROM commission_agreements
		           WHERE tenant_id = tu.tenant_id AND parent_tenant_user_id = tu.id AND child_tenant_user_id IS NULL
		             AND effective_from <= $3 AND (effective_to IS NULL OR effective_to > $3)
		           ORDER BY effective_from DESC LIMIT 1) END
		FROM tenant_users tu JOIN users u ON u.id = tu.user_id JOIN tenants t ON t.id = tu.tenant_id
		WHERE tu.tenant_id = $1 AND tu.id = $2 AND tu.status = 'ACTIVE' AND u.status = 'ACTIVE' AND t.status = 'ACTIVE'`,
		tenantID, tenantUserID, now).Scan(&v.Role, &v.R2)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoMembership
	}
	if err != nil {
		return nil, fmt.Errorf("read viewer: %w", err)
	}
	return &v, nil
}

func (r *Repository) Balance(ctx context.Context, v *Viewer) (Balance, error) {
	var b Balance
	err := r.db.QueryRow(ctx, `
		SELECT available_balance, pending_balance, total_withdrawn, held_balance FROM wallet_accounts
		WHERE tenant_id = $1 AND tenant_user_id = $2 AND currency = 'USD'`, v.TenantID, v.ID).
		Scan(&b.Available, &b.Pending, &b.Withdrawn, &b.Held)
	if errors.Is(err, pgx.ErrNoRows) {
		return Balance{}, nil
	}
	if err != nil {
		return Balance{}, fmt.Errorf("read balance: %w", err)
	}
	return b, nil
}

// SymbolFlows sums the viewer's own slices by posting time, the same clock the overview uses for commission.
func (r *Repository) SymbolFlows(ctx context.Context, v *Viewer, w Window) ([]SymbolFlow, error) {
	rows, err := r.db.Query(ctx, `
		SELECT UPPER(t.symbol),
		       COALESCE(SUM(ct.commission_amount) FILTER (WHERE ct.commission_amount > 0 AND ct.created_at >= $3), 0),
		       COALESCE(-SUM(ct.commission_amount) FILTER (WHERE ct.commission_amount < 0 AND ct.created_at >= $3), 0),
		       COUNT(DISTINCT COALESCE(t.original_transaction_id, t.id)) FILTER (WHERE ct.commission_amount < 0 AND ct.created_at >= $3),
		       COALESCE(SUM(ct.commission_amount) FILTER (WHERE ct.commission_amount > 0 AND ct.created_at >= $5), 0),
		       COALESCE(SUM(ct.commission_amount) FILTER (WHERE ct.commission_amount > 0 AND ct.created_at >= $4 AND ct.created_at < $5), 0)
		FROM commission_transactions ct JOIN transactions t ON t.id = ct.transaction_id
		WHERE ct.tenant_id = $1 AND ct.beneficiary_tenant_user_id = $2 AND ct.status = 'POSTED'
		  AND ct.created_at >= LEAST($3::timestamptz, $4::timestamptz) AND ct.created_at < $6
		GROUP BY 1 ORDER BY 1`, v.TenantID, v.ID, w.From, w.Prior, w.Recent, w.To)
	if err != nil {
		return nil, fmt.Errorf("read commission by symbol: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (s SymbolFlow, err error) {
		err = row.Scan(&s.Symbol, &s.Gross, &s.Clawback, &s.Clawbacks, &s.Recent7d, &s.Prior7d)
		return s, err
	})
}

// SymbolVolumes counts closed trades: the whole tenant for F0, self and own traders since they linked for F1, self for F2.
func (r *Repository) SymbolVolumes(ctx context.Context, v *Viewer, w Window) ([]SymbolVolume, error) {
	rows, err := r.queryPeriod(ctx, `
		SELECT UPPER(t.symbol), SUM(t.lots), COUNT(*)
		FROM transactions t
		JOIN trading_accounts ta ON ta.id = t.trading_account_id
		LEFT JOIN tenant_users o ON o.id = `+tradesql.Owner("t", "ta")+`
		WHERE t.tenant_id = $1 AND t.type = 'TRADE' AND t.close_time >= $4 AND t.close_time < $5
		  AND ($3 = 'F0' OR o.id = $2 OR ($3 = 'F1' AND o.parent_tenant_user_id = $2
		       AND `+tradesql.SinceLink("t", "o")+`))
		GROUP BY 1 ORDER BY 1`, v.TenantID, v.ID, v.Role, w.From, w.To)
	if err != nil {
		return nil, fmt.Errorf("read volume by symbol: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (s SymbolVolume, err error) {
		err = row.Scan(&s.Symbol, &s.Lots, &s.Trades)
		return s, err
	})
}

// Branches lists every direct downline. Like affiliate_service.go, a trade belongs to a branch only if its trader was linked at close time.
// Names come from this tenant's display_name; users.name is shared with the person's other tenants.
// An F1's cut held by F0 is not selected at all, so it cannot leak.
func (r *Repository) Branches(ctx context.Context, v *Viewer, w Window) ([]Branch, error) {
	if v.Role != RoleF0 && v.Role != RoleF1 {
		return nil, nil
	}
	rows, err := r.queryPeriod(ctx, `
		WITH member AS (
			SELECT tu.id, CASE WHEN tu.parent_tenant_user_id = $2 THEN tu.id ELSE tu.parent_tenant_user_id END AS branch_id,
			       date_trunc('second', CASE WHEN tu.role = 'F1' THEN COALESCE(tu.linked_at, '-infinity') ELSE tu.linked_at END) AS linked_at
			FROM tenant_users tu LEFT JOIN tenant_users p ON p.id = tu.parent_tenant_user_id
			WHERE tu.tenant_id = $1 AND (tu.parent_tenant_user_id = $2 OR p.parent_tenant_user_id = $2)
		), volume AS (
			-- The left join and the filter keep the planner from reading the whole period again for every member.
			SELECT m.branch_id, SUM(t.lots) FILTER (WHERE t.close_time >= m.linked_at) AS lots
			FROM transactions t
			JOIN trading_accounts ta ON ta.id = t.trading_account_id
			LEFT JOIN member m ON m.id = `+tradesql.Owner("t", "ta")+`
			WHERE t.tenant_id = $1 AND t.type = 'TRADE' AND t.close_time >= $3 AND t.close_time < $4
			GROUP BY 1
		), flow AS (
			-- A trade without a named owner only ever paid the F0, whose slices are left out, so its account is not looked up.
			SELECT m.branch_id, SUM(ct.commission_amount) AS received, -SUM(ct.commission_amount) FILTER (WHERE ct.commission_amount < 0) AS recalled
			FROM commission_transactions ct
			JOIN transactions t ON t.id = ct.transaction_id
			LEFT JOIN member m ON m.id = t.tenant_user_id AND `+tradeClosed+` >= m.linked_at
			WHERE ct.tenant_id = $1 AND ct.status = 'POSTED' AND ct.role <> 'F0' AND ct.beneficiary_tenant_user_id <> $2
			  AND ct.created_at >= $3 AND ct.created_at < $4
			GROUP BY 1
		)
		SELECT b.id, COALESCE(NULLIF(BTRIM(b.display_name), ''), b.role || ' #' || LEFT(b.id::text, 8)), COALESCE(b.referral_code, ''),
		       (SELECT rate FROM commission_agreements a
		        WHERE a.tenant_id = $1 AND a.parent_tenant_user_id = $2 AND a.child_tenant_user_id = b.id
		          AND a.effective_from <= $4 AND (a.effective_to IS NULL OR a.effective_to > $4)
		        ORDER BY a.effective_from DESC LIMIT 1),
		       (SELECT rate FROM commission_agreements a
		        WHERE a.tenant_id = $1 AND a.parent_tenant_user_id = b.id AND a.child_tenant_user_id IS NULL
		          AND a.effective_from <= $4 AND (a.effective_to IS NULL OR a.effective_to > $4)
		        ORDER BY a.effective_from DESC LIMIT 1),
		       (SELECT COUNT(*) FROM member m WHERE m.branch_id = b.id AND m.id <> b.id),
		       COALESCE(v.lots, 0), COALESCE(f.received, 0), COALESCE(f.recalled, 0)
		FROM tenant_users b
		LEFT JOIN volume v ON v.branch_id = b.id
		LEFT JOIN flow f ON f.branch_id = b.id
		WHERE b.tenant_id = $1 AND b.parent_tenant_user_id = $2
		ORDER BY COALESCE(f.received, 0) DESC, COALESCE(v.lots, 0) DESC, b.id`,
		v.TenantID, v.ID, w.From, w.To)
	if err != nil {
		return nil, fmt.Errorf("read branches: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (b Branch, err error) {
		err = row.Scan(&b.ID, &b.Name, &b.ReferralCode, &b.R1, &b.R2, &b.SubMembers, &b.Lots, &b.Commission, &b.Clawback)
		return b, err
	})
}

// ProductFlows assigns a trade to a branch by the same linking rule as Branches. A member gets at most one share of a trade,
// so each row is one trade and its lots count once.
func (r *Repository) ProductFlows(ctx context.Context, v *Viewer, w Window) ([]ProductFlow, error) {
	if v.Role != RoleF0 && v.Role != RoleF1 {
		return nil, nil
	}
	rows, err := r.queryPeriod(ctx, `
		WITH member AS (
			SELECT tu.id, CASE WHEN tu.parent_tenant_user_id = $2 THEN tu.id ELSE tu.parent_tenant_user_id END AS branch_id,
			       date_trunc('second', CASE WHEN tu.role = 'F1' THEN COALESCE(tu.linked_at, '-infinity') ELSE tu.linked_at END) AS linked_at
			FROM tenant_users tu LEFT JOIN tenant_users p ON p.id = tu.parent_tenant_user_id
			WHERE tu.tenant_id = $1 AND (tu.parent_tenant_user_id = $2 OR p.parent_tenant_user_id = $2)
		), entry AS (
			-- Few groups and three plain sums; the FILTERs below then run per group instead of per commission row.
			SELECT m.branch_id, t.symbol, t.type = 'TRADE' AS is_trade, ct.commission_amount > 0 AS is_gain,
			       ct.created_at >= $4 AS is_current, ct.created_at >= $5 AS since_prior, ct.created_at >= $6 AS is_recent,
			       COUNT(*) AS n, SUM(t.lots) AS lots, SUM(ct.commission_amount) AS amount
			FROM commission_transactions ct
			JOIN transactions t ON t.id = ct.transaction_id
			JOIN trading_accounts ta ON ta.id = t.trading_account_id
			LEFT JOIN member m ON m.id = `+tradesql.Owner("t", "ta")+` AND `+tradeClosed+` >= m.linked_at
			WHERE ct.tenant_id = $1 AND ct.beneficiary_tenant_user_id = $2 AND ct.status = 'POSTED'
			  AND ct.created_at >= $3 AND ct.created_at < $7
			GROUP BY 1, 2, 3, 4, 5, 6, 7
		), recall AS (
			-- Recalled trades, not recall rows; kept apart because counting them needs a sort.
			SELECT m.branch_id, UPPER(t.symbol) AS symbol, COUNT(DISTINCT COALESCE(t.original_transaction_id, t.id)) AS trades
			FROM commission_transactions ct
			JOIN transactions t ON t.id = ct.transaction_id
			JOIN trading_accounts ta ON ta.id = t.trading_account_id
			LEFT JOIN member m ON m.id = `+tradesql.Owner("t", "ta")+` AND `+tradeClosed+` >= m.linked_at
			WHERE ct.tenant_id = $1 AND ct.beneficiary_tenant_user_id = $2 AND ct.status = 'POSTED' AND ct.commission_amount < 0
			  AND ct.created_at >= $4 AND ct.created_at < $7
			GROUP BY 1, 2
		), flow AS (
			SELECT branch_id, UPPER(symbol) AS symbol,
			       COALESCE(SUM(n) FILTER (WHERE is_trade AND is_current), 0)::bigint AS trades,
			       COALESCE(SUM(n) FILTER (WHERE is_trade AND NOT is_current), 0)::bigint AS previous_trades,
			       COALESCE(SUM(lots) FILTER (WHERE is_trade AND is_current), 0) AS lots,
			       COALESCE(SUM(lots) FILTER (WHERE is_trade AND NOT is_current), 0) AS previous_lots,
			       COALESCE(SUM(amount) FILTER (WHERE is_gain AND is_current), 0) AS gross,
			       COALESCE(-SUM(amount) FILTER (WHERE NOT is_gain AND is_current), 0) AS clawback,
			       COALESCE(SUM(amount) FILTER (WHERE NOT is_current), 0) AS previous_net,
			       COALESCE(SUM(amount) FILTER (WHERE is_gain AND is_recent), 0) AS recent,
			       COALESCE(SUM(amount) FILTER (WHERE is_gain AND since_prior AND NOT is_recent), 0) AS prior
			FROM entry GROUP BY 1, 2
		)
		SELECT f.branch_id, f.symbol, f.trades, f.previous_trades, f.lots, f.previous_lots, f.gross, f.clawback, COALESCE(r.trades, 0),
		       f.previous_net, f.recent, f.prior
		FROM flow f LEFT JOIN recall r ON r.symbol = f.symbol AND r.branch_id IS NOT DISTINCT FROM f.branch_id
		ORDER BY f.symbol, f.branch_id`, v.TenantID, v.ID, w.Previous, w.From, w.Prior, w.Recent, w.To)
	if err != nil {
		return nil, fmt.Errorf("read commission by product: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (p ProductFlow, err error) {
		err = row.Scan(&p.BranchID, &p.Symbol, &p.Trades, &p.PreviousTrades, &p.Lots, &p.PreviousLots, &p.Gross, &p.Clawback, &p.Clawbacks,
			&p.PreviousNet, &p.Recent7d, &p.Prior7d)
		return p, err
	})
}

// FirstCommission tells how far back the viewer's history goes; nil means there is none.
func (r *Repository) FirstCommission(ctx context.Context, v *Viewer) (*time.Time, error) {
	var at *time.Time
	err := r.db.QueryRow(ctx, `
		SELECT MIN(created_at) FROM commission_transactions
		WHERE tenant_id = $1 AND beneficiary_tenant_user_id = $2 AND status = 'POSTED'`, v.TenantID, v.ID).Scan(&at)
	if err != nil {
		return nil, fmt.Errorf("read first commission: %w", err)
	}
	return at, nil
}

// UnlinkedCount is tenant-wide knowledge, so only F0 gets it.
func (r *Repository) UnlinkedCount(ctx context.Context, v *Viewer) (int, error) {
	if v.Role != RoleF0 {
		return 0, nil
	}
	var n int
	err := r.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM tenant_users
		WHERE tenant_id = $1 AND role = 'F2' AND parent_tenant_user_id IS NULL AND status = 'ACTIVE'`, v.TenantID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count unlinked traders: %w", err)
	}
	return n, nil
}
