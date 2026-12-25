package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
)

const (
	InvoiceDraft = "DRAFT"
	InvoiceSent  = "SENT"
	InvoicePaid  = "PAID"
	InvoiceVoid  = "VOID"
	// InvoiceOverdue is derived from a SENT invoice past due_at and never stored.
	InvoiceOverdue = "OVERDUE"

	// paymentTermDays sets due_at when an invoice is sent.
	paymentTermDays = 14
)

type InvoicePayment struct {
	ID         uuid.UUID       `json:"id"`
	AmountUSD  decimal.Decimal `json:"amount_usd"`
	Method     string          `json:"method"`
	Reference  string          `json:"reference"`
	Note       *string         `json:"note"`
	PaidAt     time.Time       `json:"paid_at"`
	RecordedBy *uuid.UUID      `json:"recorded_by"`
	CreatedAt  time.Time       `json:"created_at"`
}

type Invoice struct {
	ID             uuid.UUID        `json:"id"`
	Number         string           `json:"number"`
	TenantID       uuid.UUID        `json:"tenant_id"`
	TenantCode     string           `json:"tenant_code"`
	SubscriptionID *uuid.UUID       `json:"subscription_id"`
	PeriodStart    time.Time        `json:"period_start"`
	PeriodEnd      time.Time        `json:"period_end"`
	Status         string           `json:"status"`
	Lines          []InvoiceLine    `json:"lines"`
	TotalUSD       decimal.Decimal  `json:"total_usd"`
	PaidUSD        decimal.Decimal  `json:"paid_usd"`
	OutstandingUSD decimal.Decimal  `json:"outstanding_usd"`
	Note           *string          `json:"note"`
	IssuedAt       *time.Time       `json:"issued_at"`
	DueAt          *time.Time       `json:"due_at"`
	CreatedAt      time.Time        `json:"created_at"`
	Payments       []InvoicePayment `json:"payments"`
	// RevenueShareCheck is filled only on the single-invoice read.
	RevenueShareCheck *RevenueShareCheck `json:"revenue_share_check,omitempty"`
}

// RevenueShareCheck compares the billed revenue share with one recomputed from today's transactions.
type RevenueShareCheck struct {
	BilledBaseUSD    decimal.Decimal `json:"billed_base_usd"`
	CurrentBaseUSD   decimal.Decimal `json:"current_base_usd"`
	BilledAmountUSD  decimal.Decimal `json:"billed_amount_usd"`
	CurrentAmountUSD decimal.Decimal `json:"current_amount_usd"`
	Mismatch         bool            `json:"mismatch"`
}

type PaymentInput struct {
	AmountUSD decimal.Decimal
	Method    string
	Reference string
	Note      *string
	PaidAt    time.Time
}

// invoiceStatus shows a SENT invoice past due_at as OVERDUE; placeholder $1 is now.
const invoiceStatus = `(CASE WHEN i.status = 'SENT' AND i.due_at <= $1 THEN 'OVERDUE' ELSE i.status END)`

// invoices loads invoices with their payments; w.args[0] must be now.
func (r *Repository) invoices(ctx context.Context, w *where, tail string) ([]Invoice, error) {
	list, err := collect(ctx, r, `
		SELECT i.id, i.number, i.tenant_id, t.code, i.subscription_id, i.period_start, i.period_end, `+invoiceStatus+`,
		       i.lines, i.total_usd, i.note, i.issued_at, i.due_at, i.created_at
		FROM invoices i JOIN tenants t ON t.id = i.tenant_id `+w.sql()+" ORDER BY i.period_start DESC, i.number DESC "+tail, w.args,
		func(row pgx.CollectableRow) (Invoice, error) {
			v := Invoice{Payments: []InvoicePayment{}}
			return v, row.Scan(&v.ID, &v.Number, &v.TenantID, &v.TenantCode, &v.SubscriptionID, &v.PeriodStart, &v.PeriodEnd, &v.Status,
				&v.Lines, &v.TotalUSD, &v.Note, &v.IssuedAt, &v.DueAt, &v.CreatedAt)
		})
	if err != nil || len(list) == 0 {
		return list, err
	}
	ids := make([]uuid.UUID, len(list))
	index := make(map[uuid.UUID]*Invoice, len(list))
	for i := range list {
		ids[i], index[list[i].ID] = list[i].ID, &list[i]
	}
	rows, err := r.q(ctx).Query(ctx, `SELECT invoice_id, id, amount_usd, method, reference, note, paid_at, recorded_by, created_at
		FROM invoice_payments WHERE invoice_id = ANY($1) ORDER BY paid_at, created_at`, ids)
	if err != nil {
		return nil, err
	}
	if err := scanEach(rows, func(row pgx.Rows) error {
		var id uuid.UUID
		var p InvoicePayment
		if err := row.Scan(&id, &p.ID, &p.AmountUSD, &p.Method, &p.Reference, &p.Note, &p.PaidAt, &p.RecordedBy, &p.CreatedAt); err != nil {
			return err
		}
		v := index[id]
		v.Payments, v.PaidUSD = append(v.Payments, p), v.PaidUSD.Add(p.AmountUSD)
		return nil
	}); err != nil {
		return nil, err
	}
	for i := range list {
		list[i].OutstandingUSD = list[i].TotalUSD.Sub(list[i].PaidUSD)
	}
	return list, nil
}

// ListInvoices returns invoices newest month first; Status may be the derived OVERDUE.
func (r *Repository) ListInvoices(ctx context.Context, f Filter, now time.Time) ([]Invoice, int64, error) {
	w := &where{args: []any{now}}
	w.scope("i.tenant_id", f)
	if f.Status != "" {
		w.add(invoiceStatus+" = %s", f.Status)
	}
	if f.Issued {
		w.conds = append(w.conds, "i.issued_at IS NOT NULL")
	}
	var total int64
	// The first condition keeps $1 used when no status filter is set
	if err := r.q(ctx).QueryRow(ctx, "SELECT COUNT(*) FILTER (WHERE $1::timestamptz IS NOT NULL) FROM invoices i "+w.sql(), w.args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	cond := *w
	tail := cond.page(f)
	list, err := r.invoices(ctx, &cond, tail)
	return list, total, err
}

func (r *Repository) GetInvoice(ctx context.Context, id uuid.UUID, now time.Time) (*Invoice, error) {
	w := &where{args: []any{now}}
	w.add("i.id = %s", id)
	list, err := r.invoices(ctx, w, "")
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrNotFound
	}
	return &list[0], nil
}

// InvoiceDetail is GetInvoice plus the revenue share check, which shows data that arrived after the invoice was drafted.
func (r *Repository) InvoiceDetail(ctx context.Context, id uuid.UUID, now time.Time) (*Invoice, error) {
	v, err := r.GetInvoice(ctx, id, now)
	if err != nil {
		return nil, err
	}
	shares, err := r.revenueShares(ctx, []uuid.UUID{v.TenantID}, v.PeriodStart, v.PeriodEnd)
	if err != nil {
		return nil, err
	}
	c := &RevenueShareCheck{}
	for _, l := range v.Lines {
		if l.Kind == LineRevenueShare && l.BaseUSD != nil {
			c.BilledBaseUSD, c.BilledAmountUSD = c.BilledBaseUSD.Add(*l.BaseUSD), c.BilledAmountUSD.Add(l.AmountUSD)
		}
	}
	for _, s := range shares {
		c.CurrentBaseUSD, c.CurrentAmountUSD = c.CurrentBaseUSD.Add(s.BaseUSD), c.CurrentAmountUSD.Add(s.AmountUSD)
	}
	c.Mismatch = !c.BilledBaseUSD.Equal(c.CurrentBaseUSD) || !c.BilledAmountUSD.Equal(c.CurrentAmountUSD)
	v.RevenueShareCheck = c
	return v, nil
}

type SkippedTenant struct {
	TenantID   uuid.UUID `json:"tenant_id"`
	TenantCode string    `json:"tenant_code"`
}

// GenerateResult reports what one generation run did.
type GenerateResult struct {
	Month    string          `json:"month"`
	Created  []Invoice       `json:"created"`
	Existing int             `json:"existing"`
	Skipped  []SkippedTenant `json:"skipped"`
}

// revenueShares sums net rebate per paid subscription, month and rate for trades closed in [from, to) of the tenants in scope (nil = all).
func (r *Repository) revenueShares(ctx context.Context, scope []uuid.UUID, from, to time.Time) ([]RevenueShare, error) {
	rows, err := collect(ctx, r, `
		SELECT to_char(x.close_time AT TIME ZONE '`+ReportTimeZone+`', 'YYYY-MM'), s.tenant_id, t.code, s.revenue_share_pct, SUM(x.rebate_usd)
		FROM subscriptions s
		JOIN tenants t ON t.id = s.tenant_id
		JOIN transactions x ON x.tenant_id = s.tenant_id
		  AND x.close_time >= GREATEST(s.started_at, s.trial_ends_at) AND (s.ended_at IS NULL OR x.close_time < s.ended_at)
		WHERE x.status = 'PROCESSED' AND x.close_time >= $1 AND x.close_time < $2 AND s.revenue_share_pct > 0 AND `+inScope("s.tenant_id", 3)+`
		GROUP BY 1, 2, 3, 4 HAVING SUM(x.rebate_usd) <> 0 ORDER BY 1, 3, 2, 4`, []any{from, to, scope},
		func(row pgx.CollectableRow) (RevenueShare, error) {
			var s RevenueShare
			return s, row.Scan(&s.Month, &s.TenantID, &s.TenantCode, &s.RatePct, &s.BaseUSD)
		})
	if err != nil {
		return nil, err
	}
	for i := 0; i < len(rows); {
		j := i
		for j < len(rows) && rows[j].Month == rows[i].Month && rows[j].TenantID == rows[i].TenantID {
			j++
		}
		applyShare(rows[i:j])
		i = j
	}
	return rows, nil
}

// GenerateInvoices drafts one invoice per tenant that had a paid subscription in month; running it again adds nothing.
func (r *Repository) GenerateInvoices(ctx context.Context, admin uuid.UUID, month time.Time, clock func() time.Time) (*GenerateResult, error) {
	from, to := month, addMonths(month, 1)
	res := &GenerateResult{Month: month.Format(MonthLayout), Created: []Invoice{}, Skipped: []SkippedTenant{}}
	err := r.inTx(ctx, func(ctx context.Context) error {
		if err := r.lockBilling(ctx); err != nil {
			return err
		}
		now := clock()
		if now.Before(to) {
			return fmt.Errorf("%w: month %s has not ended", ErrInvalid, res.Month)
		}
		subs, err := r.subscriptionRows(ctx, "s.started_at < $2 AND (s.ended_at IS NULL OR s.ended_at > $1)", from, to)
		if err != nil {
			return err
		}
		billed, err := collect(ctx, r, `SELECT tenant_id FROM invoices WHERE period_start = $1 AND status <> 'VOID'`, []any{from}, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		shares, err := r.revenueShares(ctx, nil, from, to)
		if err != nil {
			return err
		}
		shareOf := map[uuid.UUID][]RevenueShare{}
		for _, s := range shares {
			shareOf[s.TenantID] = append(shareOf[s.TenantID], s)
		}
		subs = slices.DeleteFunc(subs, func(s subRow) bool { return !s.paidWithin(from, to) })
		for i := 0; i < len(subs); {
			var lines []InvoiceLine
			last := &subs[i]
			for ; i < len(subs) && subs[i].TenantID == last.TenantID; i++ {
				last = &subs[i]
				lines = append(lines, planFeeLines(last, from, to)...)
			}
			if slices.Contains(billed, last.TenantID) {
				res.Existing++
				continue
			}
			lines = append(lines, revenueShareLines(shareOf[last.TenantID], from)...)
			total := decimal.Zero
			for _, l := range lines {
				total = total.Add(l.AmountUSD)
			}
			if !total.IsPositive() {
				res.Skipped = append(res.Skipped, SkippedTenant{last.TenantID, last.TenantCode})
				continue
			}
			inv, err := r.createInvoice(ctx, admin, last, from, to, lines, total, now)
			if err != nil {
				return err
			}
			res.Created = append(res.Created, *inv)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (r *Repository) createInvoice(ctx context.Context, admin uuid.UUID, s *subRow, from, to time.Time, lines []InvoiceLine, total decimal.Decimal, now time.Time) (*Invoice, error) {
	id := uuid.New()
	if _, err := r.q(ctx).Exec(ctx, `
		INSERT INTO invoices (id, number, tenant_id, subscription_id, period_start, period_end, status, lines, total_usd)
		VALUES ($1, $2 || lpad(nextval('invoice_number_seq')::text, 6, '0'), $3, $4, $5, $6, 'DRAFT', $7, $8)`,
		id, fmt.Sprintf("INV-%s-", from.Format("200601")), s.TenantID, s.ID, from, to, lines, total); err != nil {
		return nil, err
	}
	inv, err := r.GetInvoice(ctx, id, now)
	if err != nil {
		return nil, err
	}
	return inv, r.auditInvoice(ctx, admin, "invoice.generate", inv, nil, inv.brief())
}

func (v *Invoice) brief() map[string]any {
	return map[string]any{"number": v.Number, "status": v.Status, "total_usd": v.TotalUSD, "paid_usd": v.PaidUSD}
}

func (r *Repository) auditInvoice(ctx context.Context, admin uuid.UUID, action string, v *Invoice, before, after any) error {
	return adminaccess.Record(ctx, r.db, adminaccess.Entry{AdminID: admin, Action: action, Category: adminaccess.CategoryBilling,
		TenantID: &v.TenantID, TargetType: "INVOICE", TargetID: v.ID.String(), OldValue: before, NewValue: after})
}

// changeInvoice locks one invoice, lets fn check and change it, and audits the result.
func (r *Repository) changeInvoice(ctx context.Context, admin, id uuid.UUID, action string, clock func() time.Time,
	fn func(ctx context.Context, v *Invoice, now time.Time) (extra map[string]any, err error)) (*Invoice, error) {
	var out *Invoice
	err := r.inTx(ctx, func(ctx context.Context) error {
		if err := r.q(ctx).QueryRow(ctx, `SELECT id FROM invoices WHERE id = $1 FOR UPDATE`, id).Scan(&id); err != nil {
			if isNoRows(err) {
				return ErrNotFound
			}
			return err
		}
		now := clock()
		cur, err := r.GetInvoice(ctx, id, now)
		if err != nil {
			return err
		}
		extra, err := fn(ctx, cur, now)
		if err != nil {
			return err
		}
		if out, err = r.GetInvoice(ctx, id, now); err != nil {
			return err
		}
		after := out.brief()
		for k, v := range extra {
			after[k] = v
		}
		return r.auditInvoice(ctx, admin, action, cur, cur.brief(), after)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SentInvoice is an issued invoice; Emailed is false when its tenant has no billing email.
type SentInvoice struct {
	Invoice
	Emailed bool `json:"emailed"`
}

const (
	templateInvoiceIssued contracts.TemplateID = "INVOICE_ISSUED"
	// notificationOutbox is the notice queue wallet-svc's worker publishes; admin-svc has no event bus of its own.
	notificationOutbox = contracts.ServiceWallet + "-notifications"
)

// queueInvoiceEmail commits with the invoice's new status, so an email never announces an invoice that was not issued.
func (r *Repository) queueInvoiceEmail(ctx context.Context, v *Invoice, to string, now, due time.Time) error {
	lines := make([]string, len(v.Lines))
	for i, l := range v.Lines {
		lines[i] = l.Description + ": " + l.AmountUSD.StringFixed(2) + " USD"
	}
	payload, err := json.Marshal(contracts.NotificationEvent{
		ID: uuid.NewString(), Channel: contracts.ChannelEmail, Template: templateInvoiceIssued, Recipient: to,
		Data: map[string]any{"number": v.Number, "period": v.PeriodStart.In(reportLocation()).Format("01/2006"), "total_usd": v.TotalUSD.StringFixed(2),
			"due_at": due.In(reportLocation()).Format("02/01/2006"), "lines_text": strings.Join(lines, "\n")},
		CreatedAt: now.UTC().Format(time.RFC3339),
	})
	if err != nil {
		return err
	}
	return r.outbox.Save(ctx, r.q(ctx), &database.OutboxMessage{Service: notificationOutbox, Topic: contracts.TopicNotificationEvents,
		Key: v.ID.String(), Payload: payload})
}

// SendInvoice marks a draft as issued and emails it to the tenant's billing address when there is one.
func (r *Repository) SendInvoice(ctx context.Context, admin, id uuid.UUID, clock func() time.Time) (*SentInvoice, error) {
	emailed := false
	v, err := r.changeInvoice(ctx, admin, id, "invoice.send", clock, func(ctx context.Context, v *Invoice, now time.Time) (map[string]any, error) {
		if v.Status != InvoiceDraft {
			return nil, fmt.Errorf("%w: invoice is %s, only a DRAFT can be sent", ErrConflict, v.Status)
		}
		due := now.AddDate(0, 0, paymentTermDays)
		if _, err := r.q(ctx).Exec(ctx, `UPDATE invoices SET status = 'SENT', issued_at = $2, due_at = $3, updated_at = NOW() WHERE id = $1`,
			id, now, due); err != nil {
			return nil, err
		}
		var to string
		if err := r.q(ctx).QueryRow(ctx, `SELECT billing_email FROM tenants WHERE id = $1`, v.TenantID).Scan(&to); err != nil {
			return nil, err
		}
		if emailed = to != ""; emailed {
			if err := r.queueInvoiceEmail(ctx, v, to, now, due); err != nil {
				return nil, err
			}
		}
		return map[string]any{"emailed": emailed}, nil
	})
	if err != nil {
		return nil, err
	}
	return &SentInvoice{Invoice: *v, Emailed: emailed}, nil
}

// VoidInvoice cancels an invoice that has collected nothing, which frees its month for generation.
func (r *Repository) VoidInvoice(ctx context.Context, admin, id uuid.UUID, clock func() time.Time) (*Invoice, error) {
	return r.changeInvoice(ctx, admin, id, "invoice.void", clock, func(ctx context.Context, v *Invoice, _ time.Time) (map[string]any, error) {
		if v.Status == InvoicePaid || v.Status == InvoiceVoid || len(v.Payments) > 0 {
			return nil, fmt.Errorf("%w: invoice is %s with %d payment(s), it cannot be voided", ErrConflict, v.Status, len(v.Payments))
		}
		_, err := r.q(ctx).Exec(ctx, `UPDATE invoices SET status = 'VOID', updated_at = NOW() WHERE id = $1`, id)
		return nil, err
	})
}

// AddPayment records money received; the invoice becomes PAID once nothing is outstanding.
func (r *Repository) AddPayment(ctx context.Context, admin, id uuid.UUID, in PaymentInput, clock func() time.Time) (*Invoice, error) {
	return r.changeInvoice(ctx, admin, id, "invoice.payment", clock, func(ctx context.Context, v *Invoice, _ time.Time) (map[string]any, error) {
		if v.Status != InvoiceSent && v.Status != InvoiceOverdue {
			return nil, fmt.Errorf("%w: invoice is %s, it takes no payment", ErrConflict, v.Status)
		}
		if in.AmountUSD.GreaterThan(v.OutstandingUSD) {
			return nil, fmt.Errorf("%w: amount_usd exceeds the outstanding %s", ErrInvalid, v.OutstandingUSD)
		}
		if _, err := r.q(ctx).Exec(ctx, `
			INSERT INTO invoice_payments (invoice_id, amount_usd, method, reference, note, paid_at, recorded_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, in.AmountUSD, in.Method, in.Reference, in.Note, in.PaidAt, admin); err != nil {
			if database.IsUniqueViolation(err) {
				return nil, fmt.Errorf("%w: reference is already recorded on this invoice", ErrConflict)
			}
			return nil, err
		}
		if in.AmountUSD.Equal(v.OutstandingUSD) {
			if _, err := r.q(ctx).Exec(ctx, `UPDATE invoices SET status = 'PAID', updated_at = NOW() WHERE id = $1`, id); err != nil {
				return nil, err
			}
		}
		return map[string]any{"payment": map[string]any{"amount_usd": in.AmountUSD, "method": in.Method, "reference": in.Reference, "paid_at": in.PaidAt}}, nil
	})
}

type MRRPoint struct {
	Month           string          `json:"month"`
	SubscriptionUSD decimal.Decimal `json:"subscription_usd"`
	RevenueShareUSD decimal.Decimal `json:"revenue_share_usd"`
	TotalUSD        decimal.Decimal `json:"total_usd"`
}

// MRRSegment is a span during which a tenant paid one monthly price; To is nil while it runs.
type MRRSegment struct {
	TenantID   uuid.UUID       `json:"tenant_id"`
	TenantCode string          `json:"tenant_code"`
	PlanID     uuid.UUID       `json:"plan_id"`
	MonthlyUSD decimal.Decimal `json:"monthly_usd"`
	From       time.Time       `json:"from"`
	To         *time.Time      `json:"to"`
}

type BillingOverview struct {
	AsOf         string         `json:"as_of"`
	Months       []string       `json:"months"`
	MRR          []MRRPoint     `json:"mrr"`
	Segments     []MRRSegment   `json:"segments"`
	RevenueShare []RevenueShare `json:"revenue_share"`
}

// BillingOverview reports MRR at each month end (now for the running month) and the revenue share earned in it.
func (r *Repository) BillingOverview(ctx context.Context, months int, now time.Time) (*BillingOverview, error) {
	current := MonthOf(now)
	from := addMonths(current, 1-months)
	subs, err := r.subscriptionRows(ctx, "s.ended_at IS NULL OR s.ended_at > $1", from)
	if err != nil {
		return nil, err
	}
	subs = slices.DeleteFunc(subs, func(s subRow) bool { return !s.paidWithin(from, now) })
	shares, err := r.revenueShares(ctx, nil, from, now)
	if err != nil {
		return nil, err
	}
	out := &BillingOverview{AsOf: now.In(reportLocation()).Format(time.DateOnly), Segments: []MRRSegment{}, RevenueShare: shares}
	for i := range months {
		start := addMonths(from, i)
		at := now
		if end := addMonths(start, 1); !end.After(now) {
			at = end.Add(-time.Microsecond)
		}
		p := MRRPoint{Month: start.Format(MonthLayout)}
		for j := range subs {
			if subs[j].paidAt(at) {
				p.SubscriptionUSD = p.SubscriptionUSD.Add(subs[j].monthlyPrice())
			}
		}
		for _, s := range shares {
			if s.Month == p.Month {
				p.RevenueShareUSD = p.RevenueShareUSD.Add(s.AmountUSD)
			}
		}
		p.TotalUSD = p.SubscriptionUSD.Add(p.RevenueShareUSD)
		out.Months, out.MRR = append(out.Months, p.Month), append(out.MRR, p)
	}
	for i := range subs {
		s := &subs[i]
		out.Segments = append(out.Segments, MRRSegment{s.TenantID, s.TenantCode, s.PlanID, s.monthlyPrice(), s.paidFrom(), s.EndedAt})
	}
	return out, nil
}
