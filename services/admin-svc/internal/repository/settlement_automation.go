package repository

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
)

// Deposit states, derived from the row.
const (
	DepositUnknown = "UNKNOWN" // the sender is no broker's wallet
	DepositWaiting = "WAITING" // some of the money pays no settlement yet
	DepositUsed    = "USED"
	DepositIgnored = "IGNORED"
)

const depositStatus = `CASE WHEN d.ignored_at IS NOT NULL THEN '` + DepositIgnored + `' WHEN d.tenant_id IS NULL THEN '` + DepositUnknown + `'
  WHEN d.remaining_usd > 0 THEN '` + DepositWaiting + `' ELSE '` + DepositUsed + `' END`

// Treasury is where brokers pay. CheckedAt is the last time the chain was read; nil before the first time.
type Treasury struct {
	Address   string     `json:"address"`
	Token     string     `json:"token"`
	ChainID   int64      `json:"chain_id"`
	CheckedAt *time.Time `json:"checked_at"`
}

type BrokerWallet struct {
	ID        uuid.UUID `json:"id"`
	Address   string    `json:"address"`
	Label     string    `json:"label"`
	CreatedAt time.Time `json:"created_at"`
}

// SettlementRule is how one broker is settled.
type SettlementRule struct {
	TenantID   uuid.UUID `json:"tenant_id"`
	TenantCode string    `json:"tenant_code"`
	Mode       string    `json:"mode" enums:"MANUAL,DAILY,WEEKLY,MONTHLY,REALTIME"`
	// BlockedDate is the day (UTC) whose statement stops the realtime release; null while nothing does.
	BlockedDate *string `json:"blocked_date"`
	// WaitingUSD was received and pays no settlement yet.
	WaitingUSD decimal.Decimal `json:"waiting_usd"`
	Wallets    []BrokerWallet  `json:"wallets"`
}

type SettlementAutomation struct {
	// Treasury is null when the server reads no treasury.
	Treasury *Treasury        `json:"treasury"`
	Tenants  []SettlementRule `json:"tenants"`
}

// ReadTreasury adds to the configured account when it was last read; nil stays nil.
func (r *Repository) ReadTreasury(ctx context.Context, account *contracts.DepositAccount) (*Treasury, error) {
	if account == nil {
		return nil, nil
	}
	t := Treasury{Address: account.Treasury, Token: account.Token, ChainID: account.ChainID}
	err := r.q(ctx).QueryRow(ctx, `SELECT (SELECT checked_at FROM deposit_cursors WHERE chain_id = $1 AND token = $2 AND treasury = $3)`,
		t.ChainID, t.Token, t.Address).Scan(&t.CheckedAt)
	return &t, err
}

// SettlementAutomation returns one rule per tenant in scope (nil = all).
func (r *Repository) SettlementAutomation(ctx context.Context, scope []uuid.UUID, account *contracts.DepositAccount) (*SettlementAutomation, error) {
	treasury, err := r.ReadTreasury(ctx, account)
	if err != nil {
		return nil, err
	}
	rules, err := collect(ctx, r, `
		SELECT t.id, t.code, COALESCE(s.mode, 'MANUAL'), s.blocked_date::text,
		       (SELECT COALESCE(SUM(d.remaining_usd), 0) FROM broker_deposits d WHERE d.tenant_id = t.id AND d.remaining_usd > 0)
		FROM tenants t LEFT JOIN settlement_rules s ON s.tenant_id = t.id
		WHERE `+inScope("t.id", 1)+` ORDER BY t.code`, []any{scope}, func(row pgx.CollectableRow) (SettlementRule, error) {
		v := SettlementRule{Wallets: []BrokerWallet{}}
		return v, row.Scan(&v.TenantID, &v.TenantCode, &v.Mode, &v.BlockedDate, &v.WaitingUSD)
	})
	if err != nil {
		return nil, err
	}
	index := make(map[uuid.UUID]*SettlementRule, len(rules))
	for i := range rules {
		index[rules[i].TenantID] = &rules[i]
	}
	rows, err := r.q(ctx).Query(ctx, `SELECT tenant_id, id, address, label, created_at FROM broker_wallets w
		WHERE `+inScope("w.tenant_id", 1)+` ORDER BY created_at, id`, scope)
	if err != nil {
		return nil, err
	}
	if err := scanEach(rows, func(row pgx.Rows) error {
		var tenant uuid.UUID
		var w BrokerWallet
		if err := row.Scan(&tenant, &w.ID, &w.Address, &w.Label, &w.CreatedAt); err != nil {
			return err
		}
		if rule := index[tenant]; rule != nil {
			rule.Wallets = append(rule.Wallets, w)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return &SettlementAutomation{Treasury: treasury, Tenants: rules}, nil
}

// Deposit is one confirmed USDT transfer to the treasury.
type Deposit struct {
	ID uuid.UUID `json:"id"`
	// TenantID and TenantCode are null while the sender is no broker's wallet.
	TenantID   *uuid.UUID `json:"tenant_id"`
	TenantCode *string    `json:"tenant_code"`
	ChainID    int64      `json:"chain_id"`
	TxHash     string     `json:"tx_hash"`
	From       string     `json:"from_address"`
	// RemainingUSD pays no settlement yet.
	AmountUSD    decimal.Decimal `json:"amount_usd"`
	RemainingUSD decimal.Decimal `json:"remaining_usd"`
	ReceivedAt   time.Time       `json:"received_at"`
	Status       string          `json:"status" enums:"UNKNOWN,WAITING,USED,IGNORED"`
	IgnoreReason string          `json:"ignore_reason"`
}

// ListDeposits returns transfers, newest first; those of no broker are left out for an admin limited to some brokers.
func (r *Repository) ListDeposits(ctx context.Context, f Filter) ([]Deposit, int64, error) {
	w := &where{}
	w.scope("d.tenant_id", f)
	if f.Status != "" {
		w.add(depositStatus+" = %s", f.Status)
	}
	var total int64
	if err := r.q(ctx).QueryRow(ctx, "SELECT COUNT(*) FROM broker_deposits d "+w.sql(), w.args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	list, err := collect(ctx, r, `
		SELECT d.id, d.tenant_id, t.code, d.chain_id, d.tx_hash, d.from_address, d.amount_usd, d.remaining_usd, d.received_at, `+depositStatus+`, d.ignore_reason
		FROM broker_deposits d LEFT JOIN tenants t ON t.id = d.tenant_id `+w.sql()+" ORDER BY d.received_at DESC, d.id "+w.page(f), w.args,
		func(row pgx.CollectableRow) (Deposit, error) {
			var v Deposit
			return v, row.Scan(&v.ID, &v.TenantID, &v.TenantCode, &v.ChainID, &v.TxHash, &v.From, &v.AmountUSD, &v.RemainingUSD, &v.ReceivedAt, &v.Status, &v.IgnoreReason)
		})
	return list, total, err
}

// StatementMismatches returns those of days (UTC) whose statement differs from the recorded trades, oldest first. A day
// without a processed statement has nothing to differ from, and one received before the day ended lacks its later trades.
func (r *Repository) StatementMismatches(ctx context.Context, tenantID uuid.UUID, days []string, now time.Time) ([]string, error) {
	complete, err := collect(ctx, r, `
		SELECT d.day::text FROM unnest($2::date[]) AS d(day)
		WHERE EXISTS (SELECT 1 FROM broker_statements bs WHERE bs.tenant_id = $1 AND bs.statement_date = d.day
		  AND bs.received_at >= (d.day + 1)::timestamp AT TIME ZONE 'UTC')`, []any{tenantID, days}, pgx.RowTo[string])
	if err != nil || len(complete) == 0 {
		return nil, err
	}
	pendingSince := now.Add(-reconGrace)
	list, err := r.reconDays(ctx, []uuid.UUID{tenantID}, complete, &pendingSince)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, v := range list {
		if v.differences() != (ReconCounts{}) {
			out = append(out, v.Date)
		}
	}
	slices.Sort(out)
	return out, nil
}
