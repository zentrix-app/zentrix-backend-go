package repository

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/tradesql"
)

var queryTrades = `
SELECT x.id, x.tenant_id, t.code, x.external_transaction_id, x.type, x.symbol, x.lots, x.open_time, x.close_time,
       x.rebate_amount, x.rebate_currency, x.rebate_usd,
       COALESCE((SELECT SUM(commission_amount) FROM commission_transactions ct WHERE ct.transaction_id = x.id), 0),
       x.status, x.received_at, ta.account_number, tu.id, ` + memberName("tu") + `, ` + memberEmail("tu", "u") + `, tu.role
FROM transactions x
JOIN tenants t ON t.id = x.tenant_id
JOIN trading_accounts ta ON ta.id = x.trading_account_id
LEFT JOIN tenant_users tu ON tu.id = ` + tradesql.Owner("x", "ta") + `
LEFT JOIN users u ON u.id = tu.user_id
`

func tradeWhere(f Filter) *where {
	w := &where{}
	w.scope("x.tenant_id", f)
	if f.Type != "" {
		w.add("x.type = %s", f.Type)
	}
	if f.Status != "" {
		w.add("x.status = %s", f.Status)
	}
	if f.Symbol != "" {
		w.add("UPPER(x.symbol) = %s", f.Symbol)
	}
	if f.From != nil {
		w.add("x.close_time >= %s", *f.From)
	}
	if f.To != nil {
		w.add("x.close_time < %s", *f.To)
	}
	w.search(f.Search, "x.external_transaction_id", "ta.account_number", memberEmail("tu", "u"), memberName("tu"))
	return w
}

// ListTrades returns broker trades and clawbacks across tenants, newest close first.
func (r *Repository) ListTrades(ctx context.Context, f Filter) ([]Trade, int64, error) {
	w := tradeWhere(f)
	var total int64
	count := `SELECT COUNT(*) FROM transactions x JOIN trading_accounts ta ON ta.id = x.trading_account_id
	          LEFT JOIN tenant_users tu ON tu.id = ` + tradesql.Owner("x", "ta") + ` LEFT JOIN users u ON u.id = tu.user_id ` + w.sql()
	if err := r.db.QueryRow(ctx, count, w.args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.db.Query(ctx, queryTrades+w.sql()+" ORDER BY x.close_time DESC, x.id "+w.page(f), w.args...)
	if err != nil {
		return nil, 0, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Trade, error) {
		var t Trade
		err := row.Scan(&t.ID, &t.TenantID, &t.TenantCode, &t.Ticket, &t.Type, &t.Symbol, &t.Lots, &t.OpenTime,
			&t.CloseTime, &t.RebateAmount, &t.RebateCurrency, &t.RebateUSD, &t.CommissionUSD, &t.Status,
			&t.ReceivedAt, &t.AccountNumber, &t.TenantUserID, &t.UserName, &t.UserEmail, &t.Role)
		return t, err
	})
	return list, total, err
}

var queryWithdrawals = `
SELECT w.id, w.tenant_id, t.code, w.tenant_user_id, ` + memberName("tu") + `, ` + memberEmail("tu", "u") + `, tu.role, w.amount, w.fee, w.receive_amount,
       w.network, w.wallet_address, w.status, w.tx_hash, w.requested_at, w.broadcast_at, w.confirmed_block,
       w.completed_at, w.failure_reason, w.reviewed_by, w.source, w.approved_by, w.approved_at,
       p.status, p.tx_hash, p.confirmed_block, p.failure_reason, p.broadcast_at, p.updated_at, p.queue_reason, p.next_attempt_at
FROM withdrawals w
JOIN tenants t ON t.id = w.tenant_id
JOIN tenant_users tu ON tu.id = w.tenant_user_id
JOIN users u ON u.id = tu.user_id
LEFT JOIN payout_transactions p ON p.withdrawal_id = w.id
`

// payoutQueued is an unsigned payout waiting for vault funds or the next daily limit.
const payoutQueued = "QUEUED"

func withdrawalWhere(f Filter) *where {
	w := &where{}
	w.scope("w.tenant_id", f)
	if f.Status != "" {
		w.add("w.status = %s", f.Status)
	}
	if f.From != nil {
		w.add("w.requested_at >= %s", *f.From)
	}
	if f.To != nil {
		w.add("w.requested_at < %s", *f.To)
	}
	w.search(f.Search, memberName("tu"), memberEmail("tu", "u"), "w.wallet_address", "w.tx_hash", "w.id::text")
	return w
}

// ListWithdrawals returns withdrawals of every member with their payout transaction, newest first.
func (r *Repository) ListWithdrawals(ctx context.Context, f Filter) ([]Withdrawal, int64, error) {
	w := withdrawalWhere(f)
	var total int64
	count := `SELECT COUNT(*) FROM withdrawals w JOIN tenant_users tu ON tu.id = w.tenant_user_id
	          JOIN users u ON u.id = tu.user_id ` + w.sql()
	if err := r.db.QueryRow(ctx, count, w.args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.db.Query(ctx, queryWithdrawals+w.sql()+" ORDER BY w.requested_at DESC, w.id "+w.page(f), w.args...)
	if err != nil {
		return nil, 0, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Withdrawal, error) {
		var d Withdrawal
		var pStatus, pTx *string
		var pBlock *int64
		var pReason *string
		var pAt, pUpdated, pNext *time.Time
		var pQueue *string
		err := row.Scan(&d.ID, &d.TenantID, &d.TenantCode, &d.TenantUserID, &d.UserName, &d.UserEmail, &d.Role,
			&d.Amount, &d.Fee, &d.ReceiveAmount, &d.Network, &d.WalletAddress, &d.Status, &d.TxHash,
			&d.RequestedAt, &d.BroadcastAt, &d.ConfirmedBlock, &d.CompletedAt, &d.FailureReason, &d.ReviewedBy,
			&d.Source, &d.ApprovedBy, &d.ApprovedAt,
			&pStatus, &pTx, &pBlock, &pReason, &pAt, &pUpdated, &pQueue, &pNext)
		if pStatus != nil && pAt != nil {
			d.Payout = &PayoutState{Status: *pStatus, TxHash: deref(pTx), ConfirmedBlock: pBlock,
				FailureReason: pReason, BroadcastAt: *pAt, UpdatedAt: pUpdated}
			if *pStatus == payoutQueued {
				d.Payout.QueueReason, d.Payout.NextAttemptAt = pQueue, pNext
			}
		}
		return d, err
	})
	return list, total, err
}

// WithdrawalSummary counts withdrawals and sums their amount per status.
func (r *Repository) WithdrawalSummary(ctx context.Context, f Filter) ([]WithdrawalStatusCount, error) {
	w := &where{}
	w.scope("tenant_id", f)
	rows, err := r.db.Query(ctx, "SELECT status, COUNT(*), COALESCE(SUM(amount), 0) FROM withdrawals "+w.sql()+
		" GROUP BY status ORDER BY status", w.args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (WithdrawalStatusCount, error) {
		var s WithdrawalStatusCount
		err := row.Scan(&s.Status, &s.Count, &s.Amount)
		return s, err
	})
}

// latestStatements is the newest receipt per tenant and day; a re-pull or upload supersedes earlier ones.
const latestStatements = `(SELECT DISTINCT ON (tenant_id, statement_date) * FROM broker_statements
  ORDER BY tenant_id, statement_date, received_at DESC, id DESC)`

// ListStatements returns daily statements the brokers sent, newest date first.
func (r *Repository) ListStatements(ctx context.Context, f Filter) ([]Statement, int64, error) {
	w := &where{}
	w.scope("s.tenant_id", f)
	if f.Status != "" {
		w.add("s.status = %s", f.Status)
	}
	if f.From != nil {
		w.add("s.statement_date >= (%s::timestamptz AT TIME ZONE '"+ReportTimeZone+"')::date", *f.From)
	}
	if f.To != nil {
		w.add("s.statement_date < (%s::timestamptz AT TIME ZONE '"+ReportTimeZone+"')::date", *f.To)
	}
	src := "broker_statements"
	if f.Latest {
		src = latestStatements
	}
	var total int64
	if err := r.db.QueryRow(ctx, "SELECT COUNT(*) FROM "+src+" s "+w.sql(), w.args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.db.Query(ctx, `
		SELECT s.id, s.tenant_id, t.code, t.name, s.statement_date::text, s.source, s.status, s.lines_total,
		       s.lines_accepted, s.lines_rejected, s.error, s.received_at
		FROM `+src+` s JOIN tenants t ON t.id = s.tenant_id `+w.sql()+
		" ORDER BY s.statement_date DESC, s.received_at DESC, s.id "+w.page(f), w.args...)
	if err != nil {
		return nil, 0, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Statement, error) {
		var s Statement
		err := row.Scan(&s.ID, &s.TenantID, &s.TenantCode, &s.TenantName, &s.Date, &s.Source, &s.Status,
			&s.LinesTotal, &s.LinesAccepted, &s.LinesRejected, &s.Error, &s.ReceivedAt)
		return s, err
	})
	return list, total, err
}
