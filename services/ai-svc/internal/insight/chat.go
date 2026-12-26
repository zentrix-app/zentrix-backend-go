package insight

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/ai-svc/internal/repository"
)

const (
	toneUp   = "up"
	toneDown = "down"
	toneWarn = "warn"
	toneInfo = "info"
	tonePri  = "pri"
	toneNeu  = "neu"

	tableRows = 5
)

type intent int

const (
	intentSummary intent = iota
	intentClawback
	intentProduct
	intentTop
	intentRisk
	intentLiquidity
	intentEfficiency
)

// Same patterns and order as INTENT_PATTERNS in the frontend's analyzer.ts, plus products, which its offline fallback cannot answer.
var intents = []struct {
	pattern *regexp.Regexp
	intent  intent
}{
	{regexp.MustCompile(`(?i)clawback|thu hồi|trừ phí|toxic|lỗ|bị trừ`), intentClawback},
	{regexp.MustCompile(`(?i)sản phẩm|san pham|product|symbol|cặp nào|cặp tiền`), intentProduct},
	{regexp.MustCompile(`(?i)top|cao nhất|mạnh nhất|đóng góp|best|leader|rank|nhiều nhất|contribut`), intentTop},
	{regexp.MustCompile(`(?i)rủi ro|cảnh báo|âm|sụt|giảm|risk|alert|negative|idle|ngủ|yếu|churn`), intentRisk},
	{regexp.MustCompile(`(?i)rút|ví|thanh khoản|chờ|payout|withdraw|balance|available|khả dụng`), intentLiquidity},
	{regexp.MustCompile(`(?i)hiệu suất|tỷ lệ|r1|r2|efficiency|lot|commission|hoa hồng`), intentEfficiency},
}

var toneOfHealth = map[string]string{healthy: toneUp, watch: toneWarn, critical: toneDown}

// FindBranch resolves a selected branch id or a name in the text; ids outside the viewer's scope never match.
func (r *Report) FindBranch(branchID, message string) *BranchNode {
	for i := range r.AllBranches {
		if branchID != "" && r.AllBranches[i].ID == branchID {
			return &r.AllBranches[i]
		}
	}
	var found *BranchNode
	for i := range r.AllBranches {
		b := &r.AllBranches[i]
		if (ContainsWord(message, b.Name) || ContainsWord(message, b.Code)) && (found == nil || len(b.Name) > len(found.Name)) {
			found = b
		}
	}
	return found
}

// Reply answers from the report alone, without any model.
func (r *Report) Reply(message string, branch *BranchNode, now time.Time) ChatReply {
	var out ChatReply
	if branch != nil {
		out = r.replyBranch(branch)
	} else {
		out = r.replyIntent(detect(message))
	}
	out.ID, out.CreatedAt = uuid.NewString(), now.UTC().Format(time.RFC3339)
	for _, p := range r.Briefing.SuggestedPrompts {
		if p.Prompt != strings.TrimSpace(message) && len(out.FollowUps) < 3 {
			out.FollowUps = append(out.FollowUps, p.Prompt)
		}
	}
	return out
}

func detect(message string) intent {
	for _, i := range intents {
		if i.pattern.MatchString(message) {
			return i.intent
		}
	}
	return intentSummary
}

func (r *Report) replyIntent(i intent) ChatReply {
	switch i {
	case intentClawback:
		return r.replyClawback()
	case intentProduct:
		if r.Role != repository.RoleF2 {
			return r.replyProducts()
		}
	case intentTop:
		// An F2 has no branches, so a ranking question gets their own summary.
		if r.Role != repository.RoleF2 {
			return r.replyTop()
		}
	case intentRisk:
		return r.replyRisk()
	case intentLiquidity:
		return r.replyLiquidity()
	case intentEfficiency:
		return r.replyEfficiency()
	}
	return r.replySummary()
}

func (r *Report) replyClawback() ChatReply {
	c := r.Briefing.Clawback
	if !c.TotalLossUSD.IsPositive() {
		return ChatReply{
			Content: r.tr("Không ghi nhận khoản thu hồi hoàn phí (clawback) nào trong %d ngày qua.",
				"No clawbacks were recorded in the last %d days.", r.Days),
			Highlights: []Highlight{{r.tr("Tỷ lệ Clawback", "Clawback Rate"), "0%", toneUp}},
		}
	}
	top := c.BySymbol[0]
	tone := toneInfo
	if c.RatePercent.GreaterThanOrEqual(clawbackWarn) {
		tone = toneWarn
	}
	t := &Table{Title: r.tr("Clawback theo cặp tiền", "Clawback by Symbol"),
		Columns: []string{r.tr("Cặp tiền", "Symbol"), r.tr("Số lệnh", "Trades"), r.tr("Bị trừ", "Clawback")}}
	for _, s := range c.BySymbol {
		t.Rows = append(t.Rows, TableRow{Cells: []string{s.Symbol, fmt.Sprint(s.ClawbackCount), usd(s.ClawbackUSD.Neg())}, Tone: toneDown})
	}
	return ChatReply{
		Content: r.tr("Bạn bị thu hồi %s (chiếm %s hoa hồng được ghi nhận) trên %d lệnh trong %d ngày qua. Cặp %s gây thất thoát nhiều nhất (%s).",
			"Clawbacks took %s (%s of your gross) across %d trade(s) in the last %d days. %s is the top source (%s).",
			usd(c.TotalLossUSD), pct(c.RatePercent), c.AffectedTradesCount, r.Days, top.Symbol, usd(top.ClawbackUSD)),
		Highlights: []Highlight{
			{r.tr("Thất thoát Clawback", "Clawback Loss"), usd(c.TotalLossUSD.Neg()), toneDown},
			{r.tr("Tỷ lệ ăn mòn", "Erosion Rate"), pct(c.RatePercent), tone},
		},
		Table: t,
	}
}

func (r *Report) replyTop() ChatReply {
	s := r.Briefing.Summary
	if s.ActiveBranchesCount == 0 {
		return ChatReply{
			Content: r.tr("Chưa có %s nào phát sinh volume hoặc hoa hồng trong %d ngày qua.",
				"None of your %s recorded volume or commission in the last %d days.", r.units(), r.Days),
			Highlights: []Highlight{{r.tr("Hoa hồng", "Commission"), usd(s.TotalCommission), toneNeu}},
		}
	}
	top := r.AllBranches[0]
	commission := r.tr("Hoa hồng", "Commission")
	if r.Role == repository.RoleF0 {
		commission = r.tr("Hoa hồng của nhánh", "Branch commission")
	}
	t := &Table{Title: r.tr("Bảng xếp hạng dòng tiền tuyến dưới", "Top Downline Contributors"),
		Columns: []string{capital(r.unit()), r.tr("Volume (Lot)", "Volume (Lots)"), commission, r.tr("Tỷ trọng", "Share")}}
	for _, b := range head(r.AllBranches, tableRows) {
		t.Rows = append(t.Rows, TableRow{
			Cells: []string{b.Name, Amount(b.VolumeLots), usd(b.CommissionUSD), pct(b.SharePercent)}, Tone: toneOfHealth[b.Health]})
	}
	return ChatReply{
		Content: r.tr("Dẫn đầu là %s, chiếm %s dòng hoa hồng tuyến dưới (%s%s) trong %d ngày qua.",
			"Top contributor is %s with %s of downline commission (%s%s) in the last %d days.",
			r.downline(top.Name), pct(top.SharePercent), usd(top.CommissionUSD), r.sharedBy(), r.Days),
		Highlights: []Highlight{
			{capital(r.downline(top.Name)), pct(top.SharePercent), tonePri},
			{r.tr("Đang hoạt động", "Active"), fmt.Sprintf("%d/%d", s.ActiveBranchesCount, len(r.AllBranches)), toneInfo},
		},
		Table: t,
	}
}

func (r *Report) replyRisk() ChatReply {
	b := r.Briefing
	balance := r.tr("Số dư khả dụng không âm.", "Available balance is not negative.")
	if b.Summary.AvailableBalance.IsNegative() {
		balance = r.tr("Cảnh báo: số dư khả dụng đang âm %s.", "Critical: available balance is negative by %s.", usd(b.Summary.AvailableBalance.Abs()))
	}
	out := ChatReply{
		Content: r.tr("Điểm sức khỏe dòng tiền là %d/100. ", "Health score is %d/100. ", b.HealthScore) + balance,
		Highlights: []Highlight{
			{r.tr("Điểm sức khỏe", "Health Score"), fmt.Sprintf("%d/100", b.HealthScore), toneOfHealth[b.HealthStatus]},
			{r.tr("Tỷ lệ Clawback", "Clawback Rate"), pct(b.Clawback.RatePercent), toneInfo},
		},
	}
	if r.Role == repository.RoleF2 {
		return out
	}
	quiet := len(r.AllBranches) - b.Summary.ActiveBranchesCount
	tone := toneUp
	if len(b.ChurnSignals) > 0 {
		tone = toneWarn
	}
	out.Content += r.tr(" Có %d tín hiệu sụt giảm và %d %s chưa phát sinh giao dịch.", " %d churn signal(s) found; %d of your %s had no trades.",
		len(b.ChurnSignals), quiet, r.units())
	out.Highlights = append(out.Highlights, Highlight{r.tr("Tín hiệu sụt giảm", "Churn Signals"), fmt.Sprint(len(b.ChurnSignals)), tone})
	return out
}

func (r *Report) replyLiquidity() ChatReply {
	s := r.Briefing.Summary
	available, pending := toneUp, toneNeu
	if s.AvailableBalance.IsNegative() {
		available = toneDown
	}
	if s.PendingPayout.IsPositive() {
		pending = toneWarn
	}
	return ChatReply{
		Content: r.tr("Số dư khả dụng hiện là %s, đang có %s trong lệnh rút chưa xong và tổng đã rút %s.",
			"Available balance is %s, with %s locked in unfinished withdrawals and %s withdrawn so far.",
			usd(s.AvailableBalance), usd(s.PendingPayout), usd(s.WithdrawnTotal)) + r.heldNote(),
		Highlights: []Highlight{
			{r.tr("Khả dụng", "Available"), usd(s.AvailableBalance), available},
			{r.tr("Đang chờ rút", "Pending"), usd(s.PendingPayout), pending},
			{r.tr("Chờ đối soát", "Held"), usd(s.HeldBalance), toneNeu},
			{r.tr("Đã rút", "Withdrawn"), usd(s.WithdrawnTotal), toneInfo},
		},
	}
}

// heldNote keeps earned commission that the broker has not paid from reading as money received.
func (r *Report) heldNote() string {
	held := r.Briefing.Summary.HeldBalance
	if !held.IsPositive() {
		return ""
	}
	return r.tr(" Hiện có %s đang chờ đối soát, chưa rút được cho đến khi sàn thanh toán.",
		" %s is still held: it cannot be withdrawn until the broker pays.", usd(held))
}

func (r *Report) perLot() decimal.Decimal {
	s := r.Briefing.Summary
	if !s.TotalVolumeLots.IsPositive() {
		return decimal.Zero
	}
	return s.TotalCommission.Div(s.TotalVolumeLots).Round(2)
}

func (r *Report) replyEfficiency() ChatReply {
	s := r.Briefing.Summary
	perLot := r.perLot()
	return ChatReply{
		Content: r.tr("Trên %s lot trong %d ngày qua, bạn đạt trung bình %s/lot, dự phóng 30 ngày khoảng %s.",
			"Across %s lots in the last %d days you earned %s/lot on average, projecting %s over 30 days.",
			Amount(s.TotalVolumeLots), r.Days, usd(perLot), usd(s.Projected30dUSD)),
		Highlights: []Highlight{
			{r.tr("Hoa hồng / Lot", "Yield / Lot"), usd(perLot), tonePri},
			{r.tr("Dự phóng 30 ngày", "30D Run-Rate"), usd(s.Projected30dUSD), toneInfo},
		},
	}
}

func (r *Report) replyBranch(b *BranchNode) ChatReply {
	deal := ""
	if b.R1Rate != nil {
		deal = r.tr(" với mức deal R1 %s", " at a %s R1 deal", pct(*b.R1Rate))
	}
	commission := r.tr("Hoa hồng của trader", "Trader commission")
	if r.Role == repository.RoleF0 {
		commission = r.tr("Hoa hồng của nhánh", "Branch commission")
	}
	tone := toneUp
	if b.ClawbackUSD.IsPositive() {
		tone = toneDown
	}
	return ChatReply{
		Content: r.tr("%s (%s) được ghi nhận %s hoa hồng%s, từ %s lot trong %d ngày qua (chiếm %s tỷ trọng)%s; bị thu hồi %s.",
			"%s (%s) earned %s commission%s, from %s lots in the last %d days (%s share)%s; clawbacks were %s.",
			capital(r.downline(b.Name)), b.Code, usd(b.CommissionUSD), r.sharedBy(), Amount(b.VolumeLots), r.Days, pct(b.SharePercent), deal, usd(b.ClawbackUSD)),
		Highlights: []Highlight{
			{commission, usd(b.CommissionUSD), toneOfHealth[b.Health]},
			{"Volume", Amount(b.VolumeLots) + " lots", toneInfo},
			{r.tr("Thu hồi", "Clawback"), usd(b.ClawbackUSD), tone},
		},
	}
}

func (r *Report) replySummary() ChatReply {
	s := r.Briefing.Summary
	tone := toneUp
	if s.NetCashflow.IsNegative() {
		tone = toneDown
	}
	return ChatReply{
		Content: r.tr("Trong %d ngày qua bạn được ghi nhận %s hoa hồng sau khi trừ clawback %s; dự phóng 30 ngày đạt %s.",
			"Over the last %d days you earned %s after %s in clawbacks, projecting %s over 30 days.",
			r.Days, usd(s.TotalCommission), usd(s.ClawbackLoss), usd(s.Projected30dUSD)) + r.heldNote(),
		Highlights: []Highlight{
			{r.tr("Dòng tiền ròng", "Net Cashflow"), usd(s.NetCashflow), tone},
			{r.tr("Dự phóng 30N", "30D Projected"), usd(s.Projected30dUSD), tonePri},
		},
	}
}
