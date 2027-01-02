package repository

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// feeVolumeDays is how far back PlatformFees looks for traded symbols.
const feeVolumeDays = 30

// Types of platform_ledgers rows.
const (
	PlatformLedgerFee          = "FEE"
	PlatformLedgerClawback     = "CLAWBACK"
	PlatformLedgerTransfer     = "TRANSFER"
	PlatformLedgerTransferVoid = "TRANSFER_VOID"
)

// PlatformFeeRate is Zentrix's fee per lot of one broker's symbol for trades closed in [EffectiveFrom, EffectiveTo).
type PlatformFeeRate struct {
	ID uuid.UUID `json:"id"`
	// Symbol is "*" for the broker's default.
	Symbol        string          `json:"symbol"`
	USDPerLot     decimal.Decimal `json:"usd_per_lot"`
	EffectiveFrom time.Time       `json:"effective_from"`
	// EffectiveTo is null while the rate is current.
	EffectiveTo *time.Time `json:"effective_to"`
	// CreatedBy is the email of the admin who set it.
	CreatedBy string `json:"created_by"`
}

// SymbolVolume is what one symbol traded in the last 30 days.
type SymbolVolume struct {
	// Symbol is in capitals, as rates are stored.
	Symbol string `json:"symbol"`
	// Lots are standard lots, the unit of the fee: a cent lot counts as 0.01.
	Lots decimal.Decimal `json:"lots"`
	// RebateUSD is what the broker pays, before the fee.
	RebateUSD decimal.Decimal `json:"rebate_usd"`
	// USDPerLot is the rate in force now, null when neither the symbol nor the default has one.
	USDPerLot *decimal.Decimal `json:"usd_per_lot"`
}

type PlatformFees struct {
	// Rates lists the current ones first, the default before the symbols, then the ended ones, newest first.
	Rates []PlatformFeeRate `json:"rates"`
	// Symbols are the ones traded in the last 30 days, most lots first.
	Symbols []SymbolVolume `json:"symbols"`
}

// PlatformFees returns one broker's fee rates and the symbols they apply to.
func (r *Repository) PlatformFees(ctx context.Context, tenantID uuid.UUID, now time.Time) (*PlatformFees, error) {
	rates, err := collect(ctx, r, `
		SELECT f.id, f.symbol, f.usd_per_lot, f.effective_from, f.effective_to, a.email
		FROM platform_fee_rates f JOIN admins a ON a.id = f.created_by WHERE f.tenant_id = $1
		ORDER BY f.effective_to IS NOT NULL, CASE WHEN f.effective_to IS NULL THEN NULLIF(f.symbol, '*') END NULLS FIRST, f.effective_from DESC, f.symbol`,
		[]any{tenantID}, func(row pgx.CollectableRow) (PlatformFeeRate, error) {
			var v PlatformFeeRate
			return v, row.Scan(&v.ID, &v.Symbol, &v.USDPerLot, &v.EffectiveFrom, &v.EffectiveTo, &v.CreatedBy)
		})
	if err != nil {
		return nil, err
	}
	symbols, err := collect(ctx, r, `
		SELECT v.symbol, v.lots, v.rebate,
		       (SELECT f.usd_per_lot FROM platform_fee_rates f
		        WHERE f.tenant_id = $1 AND f.symbol IN (v.symbol, '*') AND f.effective_from <= $3 AND (f.effective_to IS NULL OR f.effective_to > $3)
		        ORDER BY f.symbol = '*' LIMIT 1)
		FROM (SELECT UPPER(BTRIM(x.symbol)) AS symbol, SUM(CASE WHEN x.rebate_currency = 'USC' THEN x.lots / 100 ELSE x.lots END) AS lots, SUM(x.rebate_usd) AS rebate
		      FROM transactions x
		      WHERE x.tenant_id = $1 AND x.type = 'TRADE' AND x.status <> 'FAILED' AND x.close_time >= $2 AND x.close_time <= $3
		      GROUP BY 1) v
		ORDER BY v.lots DESC, v.symbol`, []any{tenantID, now.AddDate(0, 0, -feeVolumeDays), now}, func(row pgx.CollectableRow) (SymbolVolume, error) {
		var v SymbolVolume
		return v, row.Scan(&v.Symbol, &v.Lots, &v.RebateUSD, &v.USDPerLot)
	})
	if err != nil {
		return nil, err
	}
	return &PlatformFees{Rates: rates, Symbols: symbols}, nil
}

// unreleased selects the PROCESSED transactions whose settlement is not released yet, through the two settlement indexes.
const unreleased = `
  SELECT x.id, x.tenant_id, x.rebate_usd, x.platform_fee_usd, x.platform_fee_held FROM transactions x
  WHERE x.settlement_id IS NULL AND x.status = 'PROCESSED'
  UNION ALL
  SELECT x.id, x.tenant_id, x.rebate_usd, x.platform_fee_usd, x.platform_fee_held FROM broker_settlements s
  JOIN transactions x ON x.settlement_id = s.id
  WHERE s.status = 'OPEN' AND x.status = 'PROCESSED'`

// PlatformTenantFee is what one broker's trades brought.
type PlatformTenantFee struct {
	TenantID   uuid.UUID       `json:"tenant_id"`
	TenantCode string          `json:"tenant_code"`
	TenantName string          `json:"tenant_name"`
	EarnedUSD  decimal.Decimal `json:"earned_usd"`
	HeldUSD    decimal.Decimal `json:"held_usd"`
}

// PlatformWallet is Zentrix's own balance: BalanceUSD = EarnedUSD - TransferredUSD, negative when a recall follows a transfer.
type PlatformWallet struct {
	BalanceUSD decimal.Decimal `json:"balance_usd"`
	// HeldUSD is the fee of trades whose settlement is not released; BalanceUSD does not include it.
	HeldUSD decimal.Decimal `json:"held_usd"`
	// EarnedUSD is the released fee less what recalls gave back.
	EarnedUSD decimal.Decimal `json:"earned_usd"`
	// TransferredUSD leaves out the voided transfers.
	TransferredUSD decimal.Decimal `json:"transferred_usd"`
	// Tenants lists the brokers with a fee, the most earned first.
	Tenants []PlatformTenantFee `json:"tenants"`
}

// PlatformWallet reads everything in one statement, so the figures belong to the same moment.
func (r *Repository) PlatformWallet(ctx context.Context) (*PlatformWallet, error) {
	v := &PlatformWallet{}
	err := r.q(ctx).QueryRow(ctx, `
		WITH earned AS (SELECT tenant_id, SUM(amount_usd) AS usd FROM platform_ledgers WHERE tenant_id IS NOT NULL GROUP BY 1),
		held AS (SELECT u.tenant_id, SUM(u.platform_fee_usd) AS usd FROM (`+unreleased+`) u WHERE u.platform_fee_held GROUP BY 1),
		tenant_fees AS (
		  SELECT t.id AS tenant_id, t.code AS tenant_code, t.name AS tenant_name, COALESCE(e.usd, 0) AS earned_usd, COALESCE(h.usd, 0) AS held_usd
		  FROM earned e FULL JOIN held h ON h.tenant_id = e.tenant_id JOIN tenants t ON t.id = COALESCE(e.tenant_id, h.tenant_id)
		  WHERE e.tenant_id IS NOT NULL OR h.usd <> 0)
		SELECT COALESCE((SELECT balance_usd FROM platform_wallet), 0),
		       (SELECT COALESCE(SUM(held_usd), 0) FROM tenant_fees), (SELECT COALESCE(SUM(earned_usd), 0) FROM tenant_fees),
		       (SELECT COALESCE(SUM(amount_usd), 0) FROM platform_transfers WHERE voided_at IS NULL),
		       COALESCE((SELECT jsonb_agg(to_jsonb(f) ORDER BY f.earned_usd DESC, f.tenant_code) FROM tenant_fees f), '[]')`).
		Scan(&v.BalanceUSD, &v.HeldUSD, &v.EarnedUSD, &v.TransferredUSD, &v.Tenants)
	return v, err
}

// PlatformLedgerEntry is one change of the platform wallet, signed; BalanceAfter is the sum of every row up to Seq.
type PlatformLedgerEntry struct {
	Seq          int64           `json:"seq"`
	Type         string          `json:"type" enums:"FEE,CLAWBACK,TRANSFER,TRANSFER_VOID"`
	AmountUSD    decimal.Decimal `json:"amount_usd"`
	BalanceAfter decimal.Decimal `json:"balance_after"`
	// TenantID and TenantCode are null for a transfer.
	TenantID   *uuid.UUID `json:"tenant_id"`
	TenantCode *string    `json:"tenant_code"`
	// SettlementID is set for FEE, Ticket (the recall's own, as in /admin/trades) for CLAWBACK, TxHash for both transfer types.
	SettlementID *uuid.UUID `json:"settlement_id"`
	Ticket       *string    `json:"ticket"`
	TxHash       *string    `json:"tx_hash"`
	CreatedAt    time.Time  `json:"created_at"`
}

// ListPlatformLedger returns the platform wallet's changes, newest first; a tenant filter leaves out transfers.
func (r *Repository) ListPlatformLedger(ctx context.Context, f Filter) ([]PlatformLedgerEntry, int64, error) {
	w := &where{}
	w.scope("l.tenant_id", f)
	if f.Type != "" {
		w.add("l.type = %s", f.Type)
	}
	var total int64
	if err := r.q(ctx).QueryRow(ctx, "SELECT COUNT(*) FROM platform_ledgers l "+w.sql(), w.args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	list, err := collect(ctx, r, `
		SELECT l.seq, l.type, l.amount_usd, l.balance_after, l.tenant_id, t.code, l.settlement_id, x.external_transaction_id, p.tx_hash, l.created_at
		FROM platform_ledgers l
		LEFT JOIN tenants t ON t.id = l.tenant_id
		LEFT JOIN transactions x ON x.id = l.transaction_id
		LEFT JOIN platform_transfers p ON p.id = l.transfer_id `+w.sql()+" ORDER BY l.seq DESC "+w.page(f), w.args,
		func(row pgx.CollectableRow) (PlatformLedgerEntry, error) {
			var v PlatformLedgerEntry
			return v, row.Scan(&v.Seq, &v.Type, &v.AmountUSD, &v.BalanceAfter, &v.TenantID, &v.TenantCode, &v.SettlementID, &v.Ticket, &v.TxHash, &v.CreatedAt)
		})
	return list, total, err
}

// PlatformTransfer is money a person sent from the treasury to Zentrix's own wallet.
type PlatformTransfer struct {
	ID            uuid.UUID       `json:"id"`
	AmountUSD     decimal.Decimal `json:"amount_usd"`
	ToAddress     string          `json:"to_address"`
	TxHash        string          `json:"tx_hash"`
	Note          string          `json:"note"`
	TransferredAt time.Time       `json:"transferred_at"`
	CreatedAt     time.Time       `json:"created_at"`
	// VoidedAt is null unless the transfer was recorded by mistake.
	VoidedAt   *time.Time `json:"voided_at"`
	VoidReason string     `json:"void_reason"`
	// RecordedBy is the email of the admin who recorded it.
	RecordedBy string `json:"recorded_by"`
}

// ListPlatformTransfers returns every recorded transfer, voided ones included, newest first.
func (r *Repository) ListPlatformTransfers(ctx context.Context, f Filter) ([]PlatformTransfer, int64, error) {
	var total int64
	if err := r.q(ctx).QueryRow(ctx, "SELECT COUNT(*) FROM platform_transfers").Scan(&total); err != nil {
		return nil, 0, err
	}
	list, err := collect(ctx, r, `
		SELECT p.id, p.amount_usd, p.to_address, p.tx_hash, p.note, p.transferred_at, p.created_at, p.voided_at, p.void_reason, a.email
		FROM platform_transfers p JOIN admins a ON a.id = p.recorded_by
		ORDER BY p.transferred_at DESC, p.created_at DESC, p.id LIMIT $1 OFFSET $2`, []any{f.Limit, f.Offset},
		func(row pgx.CollectableRow) (PlatformTransfer, error) {
			var v PlatformTransfer
			return v, row.Scan(&v.ID, &v.AmountUSD, &v.ToAddress, &v.TxHash, &v.Note, &v.TransferredAt, &v.CreatedAt, &v.VoidedAt, &v.VoidReason, &v.RecordedBy)
		})
	return list, total, err
}

// SplitError is a broker with unreleased trades whose rebate is not the platform fee plus the members' commission.
type SplitError struct {
	TenantID   uuid.UUID
	TenantCode string
	Trades     int64
	// Example is the ticket of one of them.
	Example string
}

// FeeChecks is the state of the two fee invariants.
type FeeChecks struct {
	// WalletBroken is true when the platform balance is not the sum of its ledger.
	WalletBroken bool
	BalanceUSD   decimal.Decimal
	Splits       []SplitError
}

// CheckPlatformFee reads the whole platform ledger and every unreleased trade, so it is for monitoring runs, not for requests.
func (r *Repository) CheckPlatformFee(ctx context.Context) (*FeeChecks, error) {
	c := &FeeChecks{}
	if err := r.q(ctx).QueryRow(ctx, `
		SELECT w.balance, w.balance <> (SELECT COALESCE(SUM(amount_usd), 0) FROM platform_ledgers)
		    OR w.balance <> COALESCE((SELECT balance_after FROM platform_ledgers ORDER BY seq DESC LIMIT 1), 0)
		FROM (SELECT COALESCE((SELECT balance_usd FROM platform_wallet), 0) AS balance) w`).Scan(&c.BalanceUSD, &c.WalletBroken); err != nil {
		return nil, err
	}
	var err error
	c.Splits, err = collect(ctx, r, `
		SELECT t.id, t.code, COUNT(*), MIN(x.external_transaction_id)
		FROM (SELECT u.id, u.tenant_id FROM (`+unreleased+`) u LEFT JOIN commission_transactions ct ON ct.transaction_id = u.id
		      GROUP BY u.id, u.tenant_id, u.rebate_usd, u.platform_fee_usd
		      HAVING u.rebate_usd <> u.platform_fee_usd + COALESCE(SUM(ct.commission_amount), 0)) bad
		JOIN transactions x ON x.id = bad.id JOIN tenants t ON t.id = bad.tenant_id
		GROUP BY t.id ORDER BY t.code`, nil, func(row pgx.CollectableRow) (SplitError, error) {
		var v SplitError
		return v, row.Scan(&v.TenantID, &v.TenantCode, &v.Trades, &v.Example)
	})
	return c, err
}
