package repository

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
)

const (
	LevelWarn     = "warn"
	LevelCritical = "critical"

	NoticeQuota          = "quota"
	NoticeInvoiceOverdue = "invoice"
	NoticeStatement      = "statement"
	NoticeSilentFeed     = "silent"
	NoticeIngestFailure  = "ingest"
	NoticeSettlement     = "settlement"
	NoticeRelease        = "release"
	NoticeReconciliation = "reconciliation"
	NoticeVault          = "vault"
	NoticeWithdrawal     = "withdrawal"
	NoticeSubmission     = "submission"
	NoticeDeposit        = "deposit"
	NoticeRealtime       = "realtime"
	// These two go to monitoring only; the list of warnings never has them.
	NoticePlatformWallet = "platform_wallet"
	NoticeSplit          = "split"

	quotaWarnPct = 80
	// statementDueHourUTC leaves the puller, which starts at 02:00 UTC, two hours of retries before a statement is missing.
	statementDueHourUTC = 4
	silentFeed          = 6 * time.Hour
	settlementGrace     = 7 * 24 * time.Hour
	withdrawalWait      = 24 * time.Hour
	reconNoticeDays     = 7
	// reconGrace is how long the commission engine gets to work through a statement before a line counts as missing.
	reconGrace = time.Hour
	// depositSilence is how long the chain may go unread; it is read every 10 seconds.
	depositSilence = 10 * time.Minute
	// scanNoticesTTL is longer than the 5 minutes between monitoring runs, which refresh the result, so requests rarely scan.
	scanNoticesTTL = 10 * time.Minute
)

// Notice is a live warning computed from current data; it never blocks anything.
type Notice struct {
	Kind       string     `json:"-"`
	Key        string     `json:"key"`
	Level      string     `json:"level"`
	TenantID   *uuid.UUID `json:"tenant_id"`
	TenantCode *string    `json:"tenant_code"`
	Title      string     `json:"title"`
	Detail     string     `json:"detail"`
	Href       string     `json:"href"`
}

func tenantNotice(kind, level string, id uuid.UUID, code string) Notice {
	return Notice{Kind: kind, Key: kind + ":" + id.String(), Level: level, TenantID: &id, TenantCode: &code}
}

func vnTime(t time.Time) string { return t.In(reportLocation()).Format("15:04 02/01/2006") }

func vnDate(date string) string {
	t, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return date
	}
	return t.Format("02/01/2006")
}

// Platform is what only a super admin's notices look at; Vault is nil when the chain could not be read, Treasury when none is configured.
type Platform struct {
	Vault    *decimal.Decimal
	Treasury *contracts.DepositAccount
}

// scanNotices keeps the last result of the checks that read every trade of a week or a month, for all tenants.
type scanNotices struct {
	mu   sync.Mutex
	at   time.Time
	list []Notice
}

// scanned returns the reconciliation and quota warnings of the tenants in scope, at most scanNoticesTTL old unless fresh.
func (r *Repository) scanned(ctx context.Context, scope []uuid.UUID, now time.Time, fresh bool) ([]Notice, error) {
	r.scans.mu.Lock()
	defer r.scans.mu.Unlock()
	if age := now.Sub(r.scans.at); fresh || age < 0 || age >= scanNoticesTTL {
		recon, err := r.reconNotices(ctx, nil, now)
		if err != nil {
			return nil, err
		}
		quota, err := r.quotaNotices(ctx, nil, now)
		if err != nil {
			return nil, err
		}
		r.scans.at, r.scans.list = now, append(recon, quota...)
	}
	var out []Notice
	for _, n := range r.scans.list {
		if scope == nil || slices.Contains(scope, *n.TenantID) {
			out = append(out, n)
		}
	}
	return out, nil
}

// Notices returns the live warnings of the tenants in scope (nil = all), critical ones first; a nil platform leaves
// out the checks that concern Zentrix itself. fresh repeats the expensive checks instead of using their last result.
func (r *Repository) Notices(ctx context.Context, scope []uuid.UUID, platform *Platform, now time.Time, fresh bool) ([]Notice, error) {
	checks := []func(context.Context, []uuid.UUID, time.Time) ([]Notice, error){
		r.statementNotices, r.silentNotices, r.failureNotices, r.withdrawalNotices, r.settlementNotices, r.realtimeNotices, r.invoiceNotices,
	}
	var out []Notice
	if platform != nil {
		checks = append(checks, r.submissionNotices, r.releaseNotices)
		if platform.Vault != nil {
			s, err := r.Solvency(ctx, platform.Vault)
			if err != nil {
				return nil, err
			}
			if !s.Covered {
				out = append(out, Notice{Kind: NoticeVault, Key: NoticeVault, Level: LevelCritical, Href: "/vault", Title: "Vault không đủ tiền trả thành viên",
					Detail: fmt.Sprintf("Vault có %s USDT, cần %s USDT cho số dư khả dụng và đang rút.", platform.Vault.StringFixed(2), s.PayableUSD.StringFixed(2))})
			}
		}
	}
	if platform != nil {
		deposits, err := r.depositNotices(ctx, platform.Treasury, now)
		if err != nil {
			return nil, err
		}
		out = append(out, deposits...)
	}
	list, err := r.scanned(ctx, scope, now, fresh)
	if err != nil {
		return nil, err
	}
	out = append(out, list...)
	for _, check := range checks {
		if list, err = check(ctx, scope, now); err != nil {
			return nil, err
		}
		out = append(out, list...)
	}
	// "critical" sorts before "warn"; within a level the order of the checks stays.
	slices.SortStableFunc(out, func(a, b Notice) int { return strings.Compare(a.Level, b.Level) })
	return out, nil
}

var quotaNames = map[string]string{"members": "thành viên", "trades": "lệnh giao dịch", "payouts": "lệnh rút", "operators": "vận hành viên"}

func (r *Repository) quotaNotices(ctx context.Context, scope []uuid.UUID, now time.Time) ([]Notice, error) {
	usage, err := r.ListUsage(ctx, scope, MonthOf(now), now)
	if err != nil {
		return nil, err
	}
	var out []Notice
	for _, u := range usage {
		used := map[string]int64{"members": u.Members, "trades": u.Trades, "payouts": u.Payouts, "operators": u.Operators}
		for _, name := range MeteredLimits {
			limit := u.Limits[name]
			if limit == nil || used[name] == 0 || used[name]*100 < *limit*quotaWarnPct {
				continue
			}
			n := tenantNotice(NoticeQuota, LevelWarn, u.TenantID, u.TenantCode)
			n.Key += ":" + name
			n.Title, n.Href = "Sắp hết hạn mức "+quotaNames[name], "/usage"
			if used[name] >= *limit {
				n.Level, n.Title = LevelCritical, "Đã hết hạn mức "+quotaNames[name]
			}
			n.Detail = fmt.Sprintf("Đã dùng %d trên %d của gói trong tháng %s.", used[name], *limit, MonthOf(now).Format("01/2006"))
			out = append(out, n)
		}
	}
	return out, nil
}

func (r *Repository) invoiceNotices(ctx context.Context, scope []uuid.UUID, now time.Time) ([]Notice, error) {
	return collect(ctx, r, `
		SELECT i.id, i.number, i.tenant_id, t.code, i.due_at,
		       i.total_usd - (SELECT COALESCE(SUM(p.amount_usd), 0) FROM invoice_payments p WHERE p.invoice_id = i.id)
		FROM invoices i JOIN tenants t ON t.id = i.tenant_id
		WHERE i.status = 'SENT' AND i.due_at <= $2 AND `+inScope("i.tenant_id", 1)+` ORDER BY i.due_at, i.id`, []any{scope, now},
		func(row pgx.CollectableRow) (Notice, error) {
			var id, tenant uuid.UUID
			var number, code string
			var due time.Time
			var left decimal.Decimal
			err := row.Scan(&id, &number, &tenant, &code, &due, &left)
			n := tenantNotice(NoticeInvoiceOverdue, LevelWarn, tenant, code)
			n.Key += ":" + id.String()
			n.Title, n.Href = "Hóa đơn "+number+" quá hạn", "/billing"
			n.Detail = fmt.Sprintf("Còn thiếu %s USD, hạn thanh toán %s.", left.StringFixed(2), due.In(reportLocation()).Format("02/01/2006"))
			return n, err
		})
}

// statementNotices covers yesterday (UTC) for brokers that have a statement source or have sent a statement before.
func (r *Repository) statementNotices(ctx context.Context, scope []uuid.UUID, now time.Time) ([]Notice, error) {
	now = now.UTC()
	yesterday := now.AddDate(0, 0, -1).Format(time.DateOnly)
	return collect(ctx, r, `
		SELECT t.id, t.code, st.status
		FROM tenants t
		LEFT JOIN LATERAL (
		  SELECT status FROM broker_statements bs WHERE bs.tenant_id = t.id AND bs.statement_date = $2::date
		  ORDER BY received_at DESC, id DESC LIMIT 1) st ON TRUE
		WHERE t.status = 'ACTIVE' AND `+inScope("t.id", 1)+` AND (st.status = 'FAILED' OR (st.status IS NULL AND $3
		  AND (EXISTS (SELECT 1 FROM broker_connections bc WHERE bc.tenant_id = t.id AND bc.enabled AND bc.statement_url <> '')
		    OR EXISTS (SELECT 1 FROM broker_statements bs WHERE bs.tenant_id = t.id AND bs.statement_date < $2::date))))
		ORDER BY t.code`, []any{scope, yesterday, now.Hour() >= statementDueHourUTC}, func(row pgx.CollectableRow) (Notice, error) {
		var id uuid.UUID
		var code string
		var status *string
		err := row.Scan(&id, &code, &status)
		n := tenantNotice(NoticeStatement, LevelWarn, id, code)
		n.Key += ":" + yesterday
		n.Title, n.Detail, n.Href = "Thiếu sao kê ngày "+vnDate(yesterday), "Chưa nhận được sao kê của sàn cho ngày này.", "/statements"
		if status != nil {
			n.Title, n.Detail = "Sao kê ngày "+vnDate(yesterday)+" bị lỗi", "Sao kê không xử lý được nên chưa dòng nào được ghi nhận."
		}
		return n, err
	})
}

func weekday(t time.Time) bool { return t.Weekday() != time.Saturday && t.Weekday() != time.Sunday }

// silentNotices finds brokers that used to send trades and stopped while the market was open.
func (r *Repository) silentNotices(ctx context.Context, scope []uuid.UUID, now time.Time) ([]Notice, error) {
	since := now.UTC().Add(-silentFeed)
	if !weekday(now.UTC()) || !weekday(since) {
		return nil, nil
	}
	return collect(ctx, r, `
		SELECT t.id, t.code, lt.received_at
		FROM tenants t
		CROSS JOIN LATERAL (SELECT x.received_at FROM transactions x WHERE x.tenant_id = t.id ORDER BY x.close_time DESC LIMIT 1) lt
		WHERE t.status = 'ACTIVE' AND `+inScope("t.id", 1)+`
		  AND t.id NOT IN (SELECT x.tenant_id FROM transactions x WHERE x.received_at >= $2)
		ORDER BY t.code`, []any{scope, since}, func(row pgx.CollectableRow) (Notice, error) {
		var id uuid.UUID
		var code string
		var last time.Time
		err := row.Scan(&id, &code, &last)
		n := tenantNotice(NoticeSilentFeed, LevelWarn, id, code)
		n.Title, n.Href = "Không nhận được lệnh trong 6 giờ qua", "/tenants/"+code
		n.Detail = "Lệnh gần nhất nhận lúc " + vnTime(last) + ". Hãy kiểm tra kết nối với sàn."
		return n, err
	})
}

func (r *Repository) failureNotices(ctx context.Context, scope []uuid.UUID, _ time.Time) ([]Notice, error) {
	return r.countNotices(ctx, `
		SELECT t.id, t.code, COUNT(*), MIN(i.created_at)
		FROM ingest_failures i JOIN tenants t ON t.id = i.tenant_id
		WHERE i.status = 'OPEN' AND `+inScope("i.tenant_id", 1)+` GROUP BY t.id ORDER BY t.code`, []any{scope},
		func(n *Notice, count int64, oldest time.Time) {
			n.Kind, n.Title, n.Href = NoticeIngestFailure, "Dữ liệu sàn bị từ chối", "/ingest-failures"
			n.Detail = fmt.Sprintf("%d dòng chưa xử lý, cũ nhất từ %s.", count, vnTime(oldest))
		})
}

func (r *Repository) withdrawalNotices(ctx context.Context, scope []uuid.UUID, now time.Time) ([]Notice, error) {
	return r.countNotices(ctx, `
		SELECT t.id, t.code, COUNT(*), MIN(w.requested_at)
		FROM withdrawals w JOIN tenants t ON t.id = w.tenant_id
		WHERE w.status IN ('PENDING_APPROVAL', 'PENDING', 'BROADCAST', 'NEEDS_REVIEW') AND w.requested_at < $2 AND `+inScope("w.tenant_id", 1)+`
		GROUP BY t.id ORDER BY t.code`, []any{scope, now.Add(-withdrawalWait)},
		func(n *Notice, count int64, oldest time.Time) {
			n.Kind, n.Title, n.Href = NoticeWithdrawal, "Lệnh rút chờ quá 24 giờ", "/withdrawals"
			n.Detail = fmt.Sprintf("%d lệnh chưa xong, cũ nhất từ %s.", count, vnTime(oldest))
		})
}

func (r *Repository) submissionNotices(ctx context.Context, scope []uuid.UUID, _ time.Time) ([]Notice, error) {
	return r.countNotices(ctx, `
		SELECT t.id, t.code, COUNT(*), MIN(s.created_at)
		FROM statement_submissions s JOIN tenants t ON t.id = s.tenant_id
		WHERE s.status = 'PENDING' AND `+inScope("s.tenant_id", 1)+` GROUP BY t.id ORDER BY t.code`, []any{scope},
		func(n *Notice, count int64, oldest time.Time) {
			n.Kind, n.Title, n.Href = NoticeSubmission, "Sàn gửi sao kê chờ duyệt", "/statements"
			n.Detail = fmt.Sprintf("%d sao kê chờ duyệt, cũ nhất từ %s.", count, vnTime(oldest))
		})
}

// countNotices maps rows of (tenant id, code, count, oldest) to one warning per tenant; fill sets the kind and texts.
func (r *Repository) countNotices(ctx context.Context, sql string, args []any, fill func(n *Notice, count int64, oldest time.Time)) ([]Notice, error) {
	return collect(ctx, r, sql, args, func(row pgx.CollectableRow) (Notice, error) {
		var id uuid.UUID
		var code string
		var count int64
		var oldest time.Time
		if err := row.Scan(&id, &code, &count, &oldest); err != nil {
			return Notice{}, err
		}
		n := Notice{Level: LevelWarn, TenantID: &id, TenantCode: &code}
		fill(&n, count, oldest)
		n.Key = n.Kind + ":" + id.String()
		return n, nil
	})
}

func (r *Repository) settlementNotices(ctx context.Context, scope []uuid.UUID, now time.Time) ([]Notice, error) {
	return collect(ctx, r, `
		SELECT o.tenant_id, t.code, o.id, o.cutoff, `+outstandingOf+`
		FROM (`+openSettlements+` AND s.cutoff < $2 AND `+inScope("s.tenant_id", 1)+`) o JOIN tenants t ON t.id = o.tenant_id
		WHERE o.expected > o.carried + o.paid ORDER BY o.cutoff, o.id`, []any{scope, now.Add(-settlementGrace)}, func(row pgx.CollectableRow) (Notice, error) {
		var tenant, id uuid.UUID
		var code string
		var cutoff time.Time
		var left decimal.Decimal
		err := row.Scan(&tenant, &code, &id, &cutoff, &left)
		n := tenantNotice(NoticeSettlement, LevelWarn, tenant, code)
		n.Key += ":" + id.String()
		n.Title, n.Href = "Sàn chưa thanh toán hoa hồng", "/settlements"
		n.Detail = fmt.Sprintf("Kỳ đến %s còn thiếu %s USD.", periodEnd(cutoff), left.StringFixed(2))
		return n, err
	})
}

// releaseNotices lists the open settlements that are fully covered: members are paid only once a super admin approves them.
func (r *Repository) releaseNotices(ctx context.Context, scope []uuid.UUID, _ time.Time) ([]Notice, error) {
	return collect(ctx, r, `
		SELECT o.tenant_id, t.code, o.id, o.cutoff, o.expected
		FROM (`+openSettlements+` AND `+inScope("s.tenant_id", 1)+`) o JOIN tenants t ON t.id = o.tenant_id
		WHERE o.expected <= o.carried + o.paid ORDER BY o.cutoff, o.id`, []any{scope}, func(row pgx.CollectableRow) (Notice, error) {
		var tenant, id uuid.UUID
		var code string
		var cutoff time.Time
		var expected decimal.Decimal
		err := row.Scan(&tenant, &code, &id, &cutoff, &expected)
		n := tenantNotice(NoticeRelease, LevelWarn, tenant, code)
		n.Key += ":" + id.String()
		n.Title, n.Href = "Kỳ đối soát đủ tiền, chờ bạn duyệt", "/settlements?settlement="+id.String()
		n.Detail = fmt.Sprintf("Kỳ đến %s (%s USD) chưa giải ngân, thành viên chưa rút được.", periodEnd(cutoff), expected.StringFixed(2))
		return n, err
	})
}

// realtimeNotices lists the brokers whose automatic release waits because a statement differs from the recorded trades.
func (r *Repository) realtimeNotices(ctx context.Context, scope []uuid.UUID, _ time.Time) ([]Notice, error) {
	return collect(ctx, r, `
		SELECT t.id, t.code, s.blocked_date::text FROM settlement_rules s JOIN tenants t ON t.id = s.tenant_id
		WHERE s.mode = 'REALTIME' AND s.blocked_date IS NOT NULL AND `+inScope("t.id", 1)+` ORDER BY t.code`, []any{scope}, func(row pgx.CollectableRow) (Notice, error) {
		var id uuid.UUID
		var code, day string
		err := row.Scan(&id, &code, &day)
		n := tenantNotice(NoticeRealtime, LevelCritical, id, code)
		n.Title, n.Href = "Giải ngân realtime đang tạm dừng", "/reconciliation?date="+day
		n.Detail = "Sao kê ngày " + vnDate(day) + " lệch với hệ thống. Sửa dữ liệu, hoặc tạo kỳ đến ngày đó và duyệt kèm lý do."
		return n, err
	})
}

// depositNotices concern the treasury itself: money of an unknown sender, and a chain nobody reads.
func (r *Repository) depositNotices(ctx context.Context, account *contracts.DepositAccount, now time.Time) ([]Notice, error) {
	var out []Notice
	var count int64
	var sum decimal.Decimal
	if err := r.q(ctx).QueryRow(ctx, `SELECT COUNT(*), COALESCE(SUM(amount_usd), 0) FROM broker_deposits WHERE tenant_id IS NULL AND ignored_at IS NULL`).
		Scan(&count, &sum); err != nil {
		return nil, err
	}
	if count > 0 {
		out = append(out, Notice{Kind: NoticeDeposit, Key: NoticeDeposit + ":unknown", Level: LevelWarn, Href: "/settlements", Title: "USDT đến từ ví chưa đăng ký",
			Detail: fmt.Sprintf("%d khoản, tổng %s USDT. Gán ví cho sàn hoặc bỏ qua.", count, sum.StringFixed(2))})
	}
	treasury, err := r.ReadTreasury(ctx, account)
	if err != nil {
		return nil, err
	}
	if treasury != nil && (treasury.CheckedAt == nil || now.Sub(*treasury.CheckedAt) > depositSilence) {
		detail := "Chưa đọc được lần nào."
		if treasury.CheckedAt != nil {
			detail = "Lần cuối đọc được lúc " + vnTime(*treasury.CheckedAt) + "."
		}
		out = append(out, Notice{Kind: NoticeDeposit, Key: NoticeDeposit + ":silent", Level: LevelCritical, Href: "/settlements", Title: "Không đọc được USDT sàn chuyển đến",
			Detail: detail + " Hoa hồng của sàn realtime không được giải ngân. Kiểm tra SETTLEMENT_RPC_URL."})
	}
	return out, nil
}

// periodEnd names an exclusive cutoff: the last day it covers, or the time when it is inside a day.
func periodEnd(cutoff time.Time) string {
	cutoff = cutoff.UTC()
	if cutoff.Equal(cutoff.Truncate(24 * time.Hour)) {
		return "hết ngày " + cutoff.AddDate(0, 0, -1).Format("02/01/2006")
	}
	return cutoff.Format("15:04 02/01/2006") + " (UTC)"
}

// reconNotices checks the days of the last week that have a statement.
func (r *Repository) reconNotices(ctx context.Context, scope []uuid.UUID, now time.Time) ([]Notice, error) {
	days := make([]string, reconNoticeDays)
	for i := range days {
		days[i] = now.UTC().AddDate(0, 0, -1-i).Format(time.DateOnly)
	}
	pendingSince := now.Add(-reconGrace)
	list, err := r.reconDays(ctx, scope, days, &pendingSince)
	if err != nil {
		return nil, err
	}
	var out []Notice
	for _, v := range list {
		c := v.differences()
		if c == (ReconCounts{}) {
			continue
		}
		n := tenantNotice(NoticeReconciliation, LevelCritical, v.TenantID, v.TenantCode)
		n.Key += ":" + v.Date
		n.Title, n.Href = "Sao kê ngày "+vnDate(v.Date)+" lệch với hệ thống", "/reconciliation?date="+v.Date
		n.Detail = fmt.Sprintf("%d dòng chưa ghi nhận, %d dòng sai số tiền, %d lệnh không có trong sao kê.", c.Missing, c.Mismatched, c.NotInStatement)
		out = append(out, n)
	}
	return out, nil
}
