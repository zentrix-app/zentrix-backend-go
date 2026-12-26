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
	PreviousNet    decimal.Decimal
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
	// Viewer* is what the viewer earned from, or lost to, this branch.
	ViewerRecent7d  decimal.Decimal
	ViewerPrior7d   decimal.Decimal
	ViewerClawback  decimal.Decimal
	ViewerClawbacks int
}

// Window bounds a briefing; Prior marks the start of the previous 7 days.
type Window struct {
	From, Prior, Recent, To time.Time
}

type Repository struct{ db database.DBTX }

func New(db database.DBTX) *Repository { return &Repository{db: db} }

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
	rows, err := r.db.Query(ctx, `
		SELECT UPPER(t.symbol), SUM(t.lots), COUNT(*)
		FROM transactions t
		JOIN trading_accounts ta ON ta.id = t.trading_account_id
		LEFT JOIN tenant_users o ON o.id = COALESCE(t.tenant_user_id, ta.tenant_user_id)
		WHERE t.tenant_id = $1 AND t.type = 'TRADE' AND t.close_time >= $4 AND t.close_time < $5
		  AND ($3 = 'F0' OR o.id = $2 OR ($3 = 'F1' AND o.parent_tenant_user_id = $2
		       AND t.close_time >= date_trunc('second', o.linked_at)))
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
	rows, err := r.db.Query(ctx, `
		WITH member AS (
			SELECT tu.id, CASE WHEN tu.parent_tenant_user_id = $2 THEN tu.id ELSE tu.parent_tenant_user_id END AS branch_id,
			       date_trunc('second', CASE WHEN tu.role = 'F1' THEN COALESCE(tu.linked_at, '-infinity') ELSE tu.linked_at END) AS linked_at
			FROM tenant_users tu LEFT JOIN tenant_users p ON p.id = tu.parent_tenant_user_id
			WHERE tu.tenant_id = $1 AND (tu.parent_tenant_user_id = $2 OR p.parent_tenant_user_id = $2)
		), volume AS (
			SELECT m.branch_id, SUM(t.lots) AS lots
			FROM transactions t
			JOIN trading_accounts ta ON ta.id = t.trading_account_id
			JOIN member m ON m.id = COALESCE(t.tenant_user_id, ta.tenant_user_id)
			WHERE t.tenant_id = $1 AND t.type = 'TRADE' AND t.close_time >= $3 AND t.close_time < $6
			  AND t.close_time >= m.linked_at
			GROUP BY 1
		), flow AS (
			SELECT m.branch_id,
			       SUM(ct.commission_amount) FILTER (WHERE ct.role <> 'F0' AND ct.beneficiary_tenant_user_id <> $2 AND ct.created_at >= $3) AS received,
			       -SUM(ct.commission_amount) FILTER (WHERE ct.role <> 'F0' AND ct.beneficiary_tenant_user_id <> $2 AND ct.commission_amount < 0 AND ct.created_at >= $3) AS recalled,
			       SUM(ct.commission_amount) FILTER (WHERE ct.beneficiary_tenant_user_id = $2 AND ct.commission_amount > 0 AND ct.created_at >= $5) AS own_recent,
			       SUM(ct.commission_amount) FILTER (WHERE ct.beneficiary_tenant_user_id = $2 AND ct.commission_amount > 0 AND ct.created_at >= $4 AND ct.created_at < $5) AS own_prior,
			       -SUM(ct.commission_amount) FILTER (WHERE ct.beneficiary_tenant_user_id = $2 AND ct.commission_amount < 0 AND ct.created_at >= $3) AS own_loss,
			       COUNT(DISTINCT COALESCE(t.original_transaction_id, t.id)) FILTER (WHERE ct.beneficiary_tenant_user_id = $2 AND ct.commission_amount < 0 AND ct.created_at >= $3) AS own_losses
			FROM commission_transactions ct
			JOIN transactions t ON t.id = ct.transaction_id
			LEFT JOIN transactions original ON original.id = t.original_transaction_id
			JOIN member m ON m.id = t.tenant_user_id AND COALESCE(original.close_time, t.close_time) >= m.linked_at
			WHERE ct.tenant_id = $1 AND ct.status = 'POSTED'
			  AND ct.created_at >= LEAST($3::timestamptz, $4::timestamptz) AND ct.created_at < $6
			GROUP BY 1
		)
		SELECT b.id, COALESCE(NULLIF(BTRIM(b.display_name), ''), b.role || ' #' || LEFT(b.id::text, 8)), COALESCE(b.referral_code, ''),
		       (SELECT rate FROM commission_agreements a
		        WHERE a.tenant_id = $1 AND a.parent_tenant_user_id = $2 AND a.child_tenant_user_id = b.id
		          AND a.effective_from <= $6 AND (a.effective_to IS NULL OR a.effective_to > $6)
		        ORDER BY a.effective_from DESC LIMIT 1),
		       (SELECT rate FROM commission_agreements a
		        WHERE a.tenant_id = $1 AND a.parent_tenant_user_id = b.id AND a.child_tenant_user_id IS NULL
		          AND a.effective_from <= $6 AND (a.effective_to IS NULL OR a.effective_to > $6)
		        ORDER BY a.effective_from DESC LIMIT 1),
		       (SELECT COUNT(*) FROM member m WHERE m.branch_id = b.id AND m.id <> b.id),
		       COALESCE(v.lots, 0), COALESCE(f.received, 0), COALESCE(f.recalled, 0),
		       COALESCE(f.own_recent, 0), COALESCE(f.own_prior, 0), COALESCE(f.own_loss, 0), COALESCE(f.own_losses, 0)
		FROM tenant_users b
		LEFT JOIN volume v ON v.branch_id = b.id
		LEFT JOIN flow f ON f.branch_id = b.id
		WHERE b.tenant_id = $1 AND b.parent_tenant_user_id = $2
		ORDER BY COALESCE(f.received, 0) DESC, COALESCE(v.lots, 0) DESC, b.id`,
		v.TenantID, v.ID, w.From, w.Prior, w.Recent, w.To)
	if err != nil {
		return nil, fmt.Errorf("read branches: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (b Branch, err error) {
		err = row.Scan(&b.ID, &b.Name, &b.ReferralCode, &b.R1, &b.R2, &b.SubMembers, &b.Lots, &b.Commission, &b.Clawback,
			&b.ViewerRecent7d, &b.ViewerPrior7d, &b.ViewerClawback, &b.ViewerClawbacks)
		return b, err
	})
}

// ProductFlows assigns a trade to a branch by the same linking rule as Branches.
func (r *Repository) ProductFlows(ctx context.Context, v *Viewer, previous, from, to time.Time) ([]ProductFlow, error) {
	if v.Role != RoleF0 && v.Role != RoleF1 {
		return nil, nil
	}
	rows, err := r.db.Query(ctx, `
		WITH member AS (
			SELECT tu.id, CASE WHEN tu.parent_tenant_user_id = $2 THEN tu.id ELSE tu.parent_tenant_user_id END AS branch_id,
			       date_trunc('second', CASE WHEN tu.role = 'F1' THEN COALESCE(tu.linked_at, '-infinity') ELSE tu.linked_at END) AS linked_at
			FROM tenant_users tu LEFT JOIN tenant_users p ON p.id = tu.parent_tenant_user_id
			WHERE tu.tenant_id = $1 AND (tu.parent_tenant_user_id = $2 OR p.parent_tenant_user_id = $2)
		), entry AS (
			SELECT ct.transaction_id, ct.commission_amount AS amount, ct.created_at >= $4 AS is_current
			FROM commission_transactions ct
			WHERE ct.tenant_id = $1 AND ct.beneficiary_tenant_user_id = $2 AND ct.status = 'POSTED'
			  AND ct.created_at >= $3 AND ct.created_at < $5
		), slice AS (
			-- One row per trade, so its lots count once even if the viewer holds two slices of it.
			SELECT transaction_id, is_current, SUM(amount) AS amount FROM entry GROUP BY 1, 2
		)
		SELECT m.branch_id, UPPER(t.symbol),
		       COUNT(*) FILTER (WHERE t.type = 'TRADE' AND s.is_current),
		       COUNT(*) FILTER (WHERE t.type = 'TRADE' AND NOT s.is_current),
		       COALESCE(SUM(t.lots) FILTER (WHERE t.type = 'TRADE' AND s.is_current), 0),
		       COALESCE(SUM(t.lots) FILTER (WHERE t.type = 'TRADE' AND NOT s.is_current), 0),
		       COALESCE(SUM(s.amount) FILTER (WHERE s.amount > 0 AND s.is_current), 0),
		       COALESCE(-SUM(s.amount) FILTER (WHERE s.amount < 0 AND s.is_current), 0),
		       COALESCE(SUM(s.amount) FILTER (WHERE NOT s.is_current), 0)
		FROM slice s
		JOIN transactions t ON t.id = s.transaction_id
		LEFT JOIN transactions original ON original.id = t.original_transaction_id
		LEFT JOIN member m ON m.id = t.tenant_user_id AND COALESCE(original.close_time, t.close_time) >= m.linked_at
		GROUP BY 1, 2 ORDER BY 2, 1`, v.TenantID, v.ID, previous, from, to)
	if err != nil {
		return nil, fmt.Errorf("read commission by product: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (p ProductFlow, err error) {
		err = row.Scan(&p.BranchID, &p.Symbol, &p.Trades, &p.PreviousTrades, &p.Lots, &p.PreviousLots, &p.Gross, &p.Clawback, &p.PreviousNet)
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
