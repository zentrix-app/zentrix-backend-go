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

// The order of INTENT_PATTERNS in the frontend's chat-intent.ts, plus products, which its offline fallback cannot answer.
// Users keep typing words the answers no longer use, such as clawback, volume or R2.
var intents = []struct {
	pattern *regexp.Regexp
	intent  intent
}{
	{regexp.MustCompile(`(?i)clawback|thu hồi|trừ phí|toxic|lỗ|bị trừ|recall|\bt(?:ake|ook|aken)\b.*\bback\b`), intentClawback},
	{regexp.MustCompile(`(?i)sản phẩm|san pham|product|symbol|cặp nào|cặp tiền`), intentProduct},
	{regexp.MustCompile(`(?i)top|cao nhất|mạnh nhất|đóng góp|best|leader|highest|rank|nhiều nhất|contribut`), intentTop},
	{regexp.MustCompile(`(?i)rủi ro|cảnh báo|âm|sụt|giảm|risk|alert|negative|idle|ngủ|yếu|churn`), intentRisk},
	{regexp.MustCompile(`(?i)rút|ví|thanh khoản|chờ|payout|withdraw|balance|available|khả dụng`), intentLiquidity},
	{regexp.MustCompile(`(?i)hiệu suất|tỷ lệ|r1|r2|efficiency|volume|khối lượng|deal|split|lot|commission|hoa hồng`), intentEfficiency},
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
		if ContainsWord(message, b.Name) && (found == nil || len(b.Name) > len(found.Name)) {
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
		return ChatReply{Content: r.tr("Sàn không thu hồi khoản nào của bạn trong %d ngày qua.", "The broker took nothing back from you in the last %d days.", r.Days)}
	}
	top := c.BySymbol[0]
	where := r.tr("Tất cả ở cặp %s.", "All of it was on %s.", top.Symbol)
	if len(c.BySymbol) > 1 {
		where = r.tr("Nhiều nhất ở cặp %s: %s.", "Most of it was on %s: %s.", top.Symbol, usd(top.ClawbackUSD))
	}
	t := &Table{Title: r.tr("Sàn thu hồi theo cặp tiền", "Taken back by the broker, by pair"),
		Columns: []string{r.tr("Cặp tiền", "Pair"), r.tr("Số lệnh", "Trades"), r.tr("Sàn thu hồi", "Taken back")}}
	for _, s := range c.BySymbol {
		t.Rows = append(t.Rows, TableRow{Cells: []string{s.Symbol, fmt.Sprint(s.ClawbackCount), usd(s.ClawbackUSD.Neg())}, Tone: toneDown})
	}
	return ChatReply{
		Content: r.tr("Sàn thu hồi %s của bạn từ %s trong %d ngày qua. ", "The broker took back %s of yours on %s in the last %d days. ",
			usd(c.TotalLossUSD), r.trades(c.AffectedTradesCount), r.Days) + where,
		Highlights: []Highlight{{r.tr("Sàn thu hồi", "Taken back"), usd(c.TotalLossUSD.Neg()), toneDown}},
		Table:      t,
	}
}

func (r *Report) replyTop() ChatReply {
	s := r.Briefing.Summary
	if s.ActiveBranchesCount == 0 {
		return ChatReply{Content: r.tr("Chưa có %s nào có giao dịch hoặc hoa hồng trong %d ngày qua.",
			"None of your %s had trades or commission in the last %d days.", r.units(), r.Days)}
	}
	top := r.AllBranches[0]
	commission := r.tr("Hoa hồng", "Commission")
	if r.Role == repository.RoleF0 {
		commission = r.tr("Hoa hồng của nhánh", "Branch commission")
	}
	t := &Table{Title: r.tr("Xếp hạng theo hoa hồng", "Ranked by commission"),
		Columns: []string{capital(r.unit()), r.tr("Lot", "Lots"), commission, r.tr("Tỷ trọng", "Share")}}
	for _, b := range head(r.AllBranches, tableRows) {
		t.Rows = append(t.Rows, TableRow{
			Cells: []string{b.Name, Amount(b.VolumeLots), usd(b.CommissionUSD), pct(b.SharePercent)}, Tone: toneOfHealth[b.Health]})
	}
	return ChatReply{
		Content: r.tr("Dẫn đầu là %s: %s hoa hồng%s trong %d ngày qua, bằng %s tổng của các %s.",
			"The leader is %s: %s commission%s in the last %d days, %s of the total for all %s.",
			r.downline(top.Name), usd(top.CommissionUSD), r.sharedBy(), r.Days, pct(top.SharePercent), r.units()),
		Highlights: []Highlight{
			{capital(r.downline(top.Name)), pct(top.SharePercent), tonePri},
			{r.tr("Có giao dịch", "With trades"), fmt.Sprintf("%d/%d", s.ActiveBranchesCount, len(r.AllBranches)), toneInfo},
		},
		Table: t,
	}
}

func (r *Report) replyRisk() ChatReply {
	b := r.Briefing
	loss := b.Clawback.TotalLossUSD
	content, tone := r.tr("Số dư ví không âm.", "Your wallet balance is not below zero."), toneUp
	if b.Summary.AvailableBalance.IsNegative() {
		content, tone = r.tr("Số dư ví đang âm %s.", "Your wallet is short by %s.", usd(b.Summary.AvailableBalance.Abs())), toneDown
	}
	out := ChatReply{Highlights: []Highlight{{r.tr("Khả dụng", "Available"), usd(b.Summary.AvailableBalance), tone}}}
	if loss.IsPositive() {
		content += r.tr(" Sàn thu hồi %s của bạn trong %d ngày qua.", " The broker took back %s of yours in the last %d days.", usd(loss), r.Days)
		out.Highlights = append(out.Highlights, Highlight{r.tr("Sàn thu hồi", "Taken back"), usd(loss.Neg()), toneDown})
	}
	if r.Role != repository.RoleF2 {
		content += r.tr(" Có %d %s đang mang về ít hơn tuần trước và %d chưa có giao dịch trong kỳ này.", " Bringing you less than the week before: %d of your %s; without trades in this period: %d.",
			r.falling(), r.units(), len(r.AllBranches)-b.Summary.ActiveBranchesCount)
	}
	out.Content = content
	return out
}

// falling counts the downlines that bring the viewer clearly less than in the week before.
func (r *Report) falling() (n int) {
	for _, c := range r.Briefing.ChurnSignals {
		if c.DropPercent != nil {
			n++
		}
	}
	return n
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
		Content: r.tr("Số dư khả dụng là %s, đang rút %s, đã rút từ trước đến nay %s.",
			"Your available balance is %s, %s is being withdrawn, and you have withdrawn %s so far.",
			usd(s.AvailableBalance), usd(s.PendingPayout), usd(s.WithdrawnTotal)) + r.heldNote(),
		Highlights: []Highlight{
			{r.tr("Khả dụng", "Available"), usd(s.AvailableBalance), available},
			{r.tr("Đang rút", "Being withdrawn"), usd(s.PendingPayout), pending},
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
	rate := ""
	if r.Role == repository.RoleF1 && r.Briefing.ViewerR2Rate != nil {
		rate = r.tr(" Bạn chia cho trader %s phần của nhánh.", " Your split rate for traders is %s of what you and they receive together.", pct(*r.Briefing.ViewerR2Rate))
	}
	return ChatReply{
		Content: r.tr("Trung bình mỗi lot bạn được ghi nhận %s, tính trên %s lot trong %d ngày qua. ",
			"You earned %s per lot on average, across %s lots in the last %d days. ",
			usd(perLot), Amount(s.TotalVolumeLots), r.Days) + r.projection() + rate,
		Highlights: []Highlight{
			{r.tr("Mỗi lot", "Per lot"), usd(perLot), tonePri},
			{r.tr("Ước tính 30 ngày, gồm tiền chờ đối soát", "30-day estimate incl. held"), usd(s.Projected30dUSD), toneInfo},
		},
	}
}

func (r *Report) replyBranch(b *BranchNode) ChatReply {
	commission := r.tr("Hoa hồng của trader", "Trader commission")
	if r.Role == repository.RoleF0 {
		commission = r.tr("Hoa hồng của nhánh", "Branch commission")
	}
	out := ChatReply{
		Content: r.tr("%s được ghi nhận %s hoa hồng%s, từ %s lot trong %d ngày qua.", "%s earned %s commission%s, from %s lots in the last %d days.",
			capital(r.downline(b.Name)), usd(b.CommissionUSD), r.sharedBy(), Amount(b.VolumeLots), r.Days),
		Highlights: []Highlight{
			{commission, usd(b.CommissionUSD), toneOfHealth[b.Health]},
			{r.tr("Lot", "Lots"), Amount(b.VolumeLots), toneInfo},
		},
	}
	if b.ClawbackUSD.IsPositive() {
		out.Content += r.tr(" Số này đã trừ %s sàn thu hồi.", " The broker took back %s, which is already deducted.", usd(b.ClawbackUSD))
		out.Highlights = append(out.Highlights, Highlight{r.tr("Sàn thu hồi", "Taken back"), usd(b.ClawbackUSD.Neg()), toneDown})
	}
	out.Content += r.ownPart(*b)
	if b.R1Rate != nil {
		out.Content += r.tr(" Mức chia cho nhánh là %s hoa hồng để chia.", " The branch's split rate is %s of the commission to split.", pct(*b.R1Rate))
	}
	return out
}

func (r *Report) replySummary() ChatReply {
	s := r.Briefing.Summary
	tone := toneUp
	if s.AvailableBalance.IsNegative() {
		tone = toneDown
	}
	earned := r.tr("Trong %d ngày qua bạn được ghi nhận %s.", "Over the last %d days you earned %s.", r.Days, usd(s.TotalCommission))
	if s.ClawbackLoss.IsPositive() {
		earned = r.tr("Trong %d ngày qua bạn được ghi nhận %s, đã trừ %s sàn thu hồi.", "Over the last %d days you earned %s, after the broker took back %s.",
			r.Days, usd(s.TotalCommission), usd(s.ClawbackLoss))
	}
	return ChatReply{
		Content: earned + " " + r.projection() + r.heldNote(),
		Highlights: []Highlight{
			{r.tr("Được ghi nhận", "Earned"), usd(s.TotalCommission), tonePri},
			{r.tr("Chờ đối soát", "Held"), usd(s.HeldBalance), toneNeu},
			{r.tr("Khả dụng", "Available"), usd(s.AvailableBalance), tone},
			{r.tr("Ước tính 30 ngày, gồm tiền chờ đối soát", "30-day estimate incl. held"), usd(s.Projected30dUSD), toneInfo},
		},
	}
}
