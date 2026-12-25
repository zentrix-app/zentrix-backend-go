package repository

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// Window selects one page of one tenant's rows; From is inclusive, To exclusive.
type Window struct {
	TenantID uuid.UUID
	From     *time.Time
	To       *time.Time
	Limit    int
	Offset   int
}

// read runs `SELECT cols FROM from WHERE tenant AND time window`, newest first. tenantCol keeps every query inside one tenant.
func read[T any](ctx context.Context, r *Repository, w Window, cols, from, tenantCol, timeCol, idCol string, scan pgx.RowToFunc[T]) ([]T, int64, error) {
	where := ` FROM ` + from + ` WHERE ` + tenantCol + ` = $1 AND ($2::timestamptz IS NULL OR ` + timeCol + ` >= $2) AND ($3::timestamptz IS NULL OR ` + timeCol + ` < $3)`
	list, err := collect(ctx, r, `SELECT `+cols+where+` ORDER BY `+timeCol+` DESC, `+idCol+` LIMIT $4 OFFSET $5`,
		[]any{w.TenantID, w.From, w.To, w.Limit, w.Offset}, scan)
	if err != nil {
		return nil, 0, err
	}
	var total int64
	err = r.db.QueryRow(ctx, `SELECT COUNT(*)`+where, w.TenantID, w.From, w.To).Scan(&total)
	return list, total, err
}

// Trade is one closed trade or clawback; a clawback has a negative rebate.
type Trade struct {
	Ticket         string          `json:"ticket"`
	Type           string          `json:"type"`
	OriginalTicket *string         `json:"original_ticket"`
	AccountNumber  string          `json:"account_number"`
	MemberID       *uuid.UUID      `json:"member_id"`
	Symbol         string          `json:"symbol"`
	Lots           decimal.Decimal `json:"lots"`
	RebateUSD      decimal.Decimal `json:"rebate_usd"`
	Status         string          `json:"status"`
	CloseTime      time.Time       `json:"close_time"`
	ReceivedAt     time.Time       `json:"received_at"`
}

// Trades is windowed by close_time.
func (r *Repository) Trades(ctx context.Context, w Window) ([]Trade, int64, error) {
	return read(ctx, r, w, `x.external_transaction_id, x.type,
		(SELECT o.external_transaction_id FROM transactions o WHERE o.id = x.original_transaction_id),
		(SELECT a.account_number FROM trading_accounts a WHERE a.id = x.trading_account_id),
		x.tenant_user_id, x.symbol, x.lots, x.rebate_usd, x.status, x.close_time, x.received_at`,
		`transactions x`, `x.tenant_id`, `x.close_time`, `x.id`, func(row pgx.CollectableRow) (Trade, error) {
			var t Trade
			err := row.Scan(&t.Ticket, &t.Type, &t.OriginalTicket, &t.AccountNumber, &t.MemberID, &t.Symbol, &t.Lots, &t.RebateUSD, &t.Status, &t.CloseTime, &t.ReceivedAt)
			return t, err
		})
}

// Member is one of the broker's clients in the referral tree. Contact details stay out: the broker already has them.
type Member struct {
	MemberID       uuid.UUID  `json:"member_id"`
	ExternalUUID   string     `json:"external_uuid"`
	Role           string     `json:"role"`
	ParentMemberID *uuid.UUID `json:"parent_member_id"`
	ReferralCode   *string    `json:"referral_code"`
	Status         string     `json:"status"`
	LinkedAt       *time.Time `json:"linked_at"`
	CreatedAt      time.Time  `json:"created_at"`
}

// Members is windowed by created_at.
func (r *Repository) Members(ctx context.Context, w Window) ([]Member, int64, error) {
	return read(ctx, r, w, `u.id, u.external_user_uuid, u.role, u.parent_tenant_user_id, u.referral_code, u.status, u.linked_at, u.created_at`,
		`tenant_users u`, `u.tenant_id`, `u.created_at`, `u.id`, func(row pgx.CollectableRow) (Member, error) {
			var m Member
			err := row.Scan(&m.MemberID, &m.ExternalUUID, &m.Role, &m.ParentMemberID, &m.ReferralCode, &m.Status, &m.LinkedAt, &m.CreatedAt)
			return m, err
		})
}

// Commission is one member's share of one trade; a reversal has a negative amount.
type Commission struct {
	ID        uuid.UUID       `json:"id"`
	Ticket    string          `json:"ticket"`
	MemberID  uuid.UUID       `json:"member_id"`
	Role      string          `json:"role"`
	AmountUSD decimal.Decimal `json:"amount_usd"`
	// Held is true until the broker's settlement covering the trade is paid.
	Held      bool      `json:"held"`
	CloseTime time.Time `json:"close_time"`
	CreatedAt time.Time `json:"created_at"`
}

// Commissions is windowed by the trade's close_time, like every commission report.
func (r *Repository) Commissions(ctx context.Context, w Window) ([]Commission, int64, error) {
	return read(ctx, r, w, `ct.id, x.external_transaction_id, ct.beneficiary_tenant_user_id, ct.role, ct.commission_amount, ct.held, x.close_time, ct.created_at`,
		`transactions x JOIN commission_transactions ct ON ct.transaction_id = x.id AND ct.tenant_id = x.tenant_id`,
		`x.tenant_id`, `x.close_time`, `ct.id`, func(row pgx.CollectableRow) (Commission, error) {
			var v Commission
			err := row.Scan(&v.ID, &v.Ticket, &v.MemberID, &v.Role, &v.AmountUSD, &v.Held, &v.CloseTime, &v.CreatedAt)
			return v, err
		})
}

type Withdrawal struct {
	WithdrawalID  uuid.UUID       `json:"withdrawal_id"`
	MemberID      uuid.UUID       `json:"member_id"`
	Amount        decimal.Decimal `json:"amount"`
	Fee           decimal.Decimal `json:"fee"`
	ReceiveAmount decimal.Decimal `json:"receive_amount"`
	Network       string          `json:"network"`
	Status        string          `json:"status"`
	TxHash        *string         `json:"tx_hash"`
	RequestedAt   time.Time       `json:"requested_at"`
	CompletedAt   *time.Time      `json:"completed_at"`
}

// Withdrawals is windowed by requested_at.
func (r *Repository) Withdrawals(ctx context.Context, w Window) ([]Withdrawal, int64, error) {
	return read(ctx, r, w, `w.id, w.tenant_user_id, w.amount, w.fee, w.receive_amount, w.network, w.status, w.tx_hash, w.requested_at, w.completed_at`,
		`withdrawals w`, `w.tenant_id`, `w.requested_at`, `w.id`, func(row pgx.CollectableRow) (Withdrawal, error) {
			var v Withdrawal
			err := row.Scan(&v.WithdrawalID, &v.MemberID, &v.Amount, &v.Fee, &v.ReceiveAmount, &v.Network, &v.Status, &v.TxHash, &v.RequestedAt, &v.CompletedAt)
			return v, err
		})
}
