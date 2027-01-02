package insight

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/ai-svc/internal/repository"
)

// tr picks the language; both variants take the same arguments in the same order.
func (r *Report) tr(vi, en string, args ...any) string {
	if r.English {
		vi = en
	}
	if len(args) == 0 {
		return vi
	}
	return fmt.Sprintf(vi, args...)
}

// Amount prints 1,234.50, the format the wallet screens use.
func Amount(d decimal.Decimal) string {
	s := d.StringFixed(2)
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign, s = "-", s[1:]
	}
	whole, frac, _ := strings.Cut(s, ".")
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	return sign + whole + "." + frac
}

func usd(d decimal.Decimal) string { return Amount(d) + " " + currency }

func pct(d decimal.Decimal) string { return d.String() + "%" }

// unit and units name what a direct downline is: a whole branch for an F0, one trader for an F1.
func (r *Report) unit() string {
	if r.Role == repository.RoleF0 {
		return r.tr("nhánh", "branch")
	}
	return "trader"
}

func (r *Report) units() string {
	if r.Role == repository.RoleF0 {
		return r.tr("nhánh", "branches")
	}
	return r.tr("trader", "traders")
}

// downline keeps a branch apart from the agent it is named after, because its numbers include the traders.
func (r *Report) downline(name string) string {
	if r.English && r.Role == repository.RoleF0 {
		return name + "'s branch"
	}
	return r.unit() + " " + name
}

// sharedBy follows a branch amount and says who it is for; a trader's amount is their own.
func (r *Report) sharedBy() string {
	if r.Role == repository.RoleF0 {
		return r.tr(" cho đại lý và trader", " for the agent and traders together")
	}
	return ""
}

// ownPart follows a downline's amount with what the viewer earned from the same trades.
func (r *Report) ownPart(b BranchNode) string {
	return r.tr(" Phần của bạn từ %s này là %s.", " Your own part from this %s is %s.", r.unit(), usd(b.ViewerCommissionUSD))
}

func capital(s string) string {
	first, size := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(first)) + s[size:]
}

// trades counts trades; Vietnamese has no plural.
func (r *Report) trades(n int) string {
	if n == 1 {
		return r.tr("1 lệnh", "1 trade")
	}
	return r.tr("%d lệnh", "%d trades", n)
}

// headline says what happened in at most two sentences. The viewer's commission, its trend and the estimate stand next to it on
// the screen and every other amount in the wallet or in an action, so it holds counts only.
func (r *Report) headline() string {
	s := r.Briefing.Summary
	var out string
	switch {
	case r.closedTrades == 0:
		out = r.tr("Chưa có lệnh nào đóng trong %d ngày qua.", "No trades were closed in the last %d days.", r.Days)
	case r.Role == repository.RoleF2 || len(r.AllBranches) == 0:
		out = r.tr("Có %s đã đóng trong %d ngày qua.", "%s closed in the last %d days.", r.trades(r.closedTrades), r.Days)
	default:
		out = r.tr("%d trong %d %s có giao dịch trong %d ngày qua.", "%d of your %d %s traded in the last %d days.",
			s.ActiveBranchesCount, len(r.AllBranches), r.units(), r.Days)
	}
	switch {
	case s.AvailableBalance.IsNegative():
		out += r.tr(" Số dư ví đang âm.", " Your wallet balance is below zero.")
	case r.Briefing.Clawback.AffectedTradesCount > 0:
		out += r.tr(" Sàn đã thu hồi tiền của một số lệnh.", " The broker took back money on some trades.")
	case s.HeldBalance.IsPositive():
		out += r.tr(" Có tiền đang chờ sàn thanh toán, chưa rút được.", " Some money is waiting for the broker's payment and cannot be withdrawn yet.")
	}
	return out
}

// projection names what the estimate contains, because new commission is held until the broker pays.
func (r *Report) projection() string {
	return r.tr("Ước tính %s trong 30 ngày, gồm cả tiền còn chờ đối soát.", "That is an estimated %s over 30 days, including money that is still held.",
		usd(r.Briefing.Summary.Projected30dUSD))
}

// playbook fills the action items and returns the unclamped health score.
func (r *Report) playbook() int {
	b, s, score := &r.Briefing, r.Briefing.Summary, scoreBase
	items := []PlaybookItem{}

	if s.AvailableBalance.IsNegative() {
		score -= penaltyNegative
		debt := s.AvailableBalance.Abs()
		items = append(items, PlaybookItem{
			ID: "negative-balance", Severity: severityCritical, Category: "negativeBalance",
			Title: r.tr("Số dư ví đang âm %s", "Your wallet is short by %s", usd(debt)),
			Summary: r.tr("Sàn đã thu hồi nhiều hơn số tiền còn trong ví. Bạn rút được trở lại khi tiền mới bù đủ phần này.",
				"The broker took back more than was left in the wallet. You can withdraw again once new money covers it."),
			ImpactUSD: &debt, MetricValue: usd(s.AvailableBalance), Href: href(routeTrades, "type", "CLAWBACK"),
		})
	}

	if c := b.Clawback; c.TotalLossUSD.IsPositive() {
		severity := severityWarning
		if c.RatePercent.GreaterThanOrEqual(clawbackCritical) {
			severity = severityCritical
		}
		if c.RatePercent.GreaterThanOrEqual(clawbackWarn) {
			score -= penaltyClawback
		}
		loss, top := c.TotalLossUSD, c.BySymbol[0]
		where := r.tr("Nhiều nhất ở cặp %s.", "Most of it was on %s.", top.Symbol)
		if len(c.BySymbol) == 1 {
			where = r.tr("Tất cả ở cặp %s.", "All of it was on %s.", top.Symbol)
		}
		items = append(items, PlaybookItem{
			ID: "clawback-erosion", Severity: severity, Category: "clawbackErosion",
			Title:     r.tr("Sàn thu hồi %s của bạn từ %s", "The broker took back %s of yours on %s", usd(loss), r.trades(c.AffectedTradesCount)),
			Summary:   where + r.tr(" Mở từng lệnh để xem lý do.", " Open a trade to see the reason."),
			ImpactUSD: &loss, MetricValue: usd(loss.Neg()), Href: top.Href,
		})
	}

	for _, c := range b.ChurnSignals {
		if c.DropPercent == nil {
			continue
		}
		score -= penaltyChurn
		atRisk := c.AtRiskUSD
		items = append(items, PlaybookItem{
			ID: "churn-cooling", Severity: severityWarning, Category: "churnRisk",
			Title: r.tr("Bạn nhận ít hơn %s từ %s", "You earned %s less from %s", usd(atRisk), r.downline(c.Name)),
			Summary: r.tr("Tiền bạn nhận trong 7 ngày qua giảm %s so với 7 ngày trước đó. Nên hỏi xem có chuyện gì.",
				"What you earned in the last 7 days fell %s from the 7 days before. Ask what changed.", pct(*c.DropPercent)),
			ImpactUSD: &atRisk, MetricValue: "-" + pct(*c.DropPercent), Href: c.Href, BranchID: c.ID, BranchName: c.Name,
		})
		break
	}

	if s.UnlinkedCount > 0 {
		items = append(items, PlaybookItem{
			ID: "unlinked-pool", Severity: severityInfo, Category: "idleNetwork",
			Title: r.tr("%d trader chưa có đại lý", "Traders without an agent: %d", s.UnlinkedCount),
			Summary: r.tr("Bạn giữ %s hoa hồng để chia từ lệnh của họ, cho tới khi sàn gắn họ vào một đại lý.",
				"You keep %s of the commission to split from their trades, until the broker places them under an agent.", pct(hundred)),
			MetricValue: fmt.Sprint(s.UnlinkedCount), Href: routeNetwork,
		})
	}

	branchItems, penalty := r.branchItems()
	items, score = append(items, branchItems...), score-penalty

	if s.PendingPayout.IsPositive() {
		severity, ratio := severityInfo, hundred
		if s.AvailableBalance.IsPositive() {
			ratio = percent(s.PendingPayout, s.NetCashflow)
		}
		if ratio.GreaterThanOrEqual(lockWarn) {
			severity, score = severityWarning, score-penaltyPending
		}
		items = append(items, PlaybookItem{
			ID: "pending-liquidity", Severity: severity, Category: "withdrawalLiquidity",
			Title:       r.tr("%s đang được rút", "%s is being withdrawn", usd(s.PendingPayout)),
			Summary:     r.tr("Lệnh rút chưa xong. Mở ví để xem trạng thái.", "The withdrawal is not finished yet. Open your wallet to see its status."),
			MetricValue: usd(s.PendingPayout), Href: routeWallet,
		})
	}

	b.Playbook = head(items, maxPlaybook)
	return score
}

func (r *Report) branchItems() (items []PlaybookItem, penalty int) {
	idleBranches := false
	overpaid := -1
	for i, n := range r.AllBranches {
		idleBranches = idleBranches || idle(n)
		if overpaid < 0 && n.EfficiencyFlag == flagHighRate {
			overpaid = i
		}
	}
	// Only F0 sets a rate per branch; an F1 has one rate for everybody.
	if r.Role == repository.RoleF0 && overpaid >= 0 {
		n := r.AllBranches[overpaid]
		items = append(items, PlaybookItem{
			ID: "deal-efficiency", Severity: severityWarning, Category: "commissionSplit",
			Title: r.tr("%s nhận %s hoa hồng để chia nhưng mới có %s lot", "%s gets %s of the commission to split, with only %s lots",
				capital(r.downline(n.Name)), pct(*n.R1Rate), Amount(n.VolumeLots)),
			Summary: r.tr("Mức chia này cao so với lượng giao dịch. Hãy thử mức khác trong mục Thử mức chia khác bên dưới trước khi đổi.",
				"This split rate is high for so little trading. Try another rate in the rate simulator below before you change it."),
			MetricValue: pct(*n.R1Rate), Href: href(routeNetwork, "node", n.ID), BranchID: n.ID, BranchName: n.Name,
		})
	}
	var main BranchNode
	for _, n := range r.AllBranches {
		if n.ViewerSharePercent.GreaterThan(main.ViewerSharePercent) {
			main = n
		}
	}
	if main.ViewerSharePercent.GreaterThanOrEqual(concentrationWarn) && len(r.AllBranches) > 1 {
		penalty += penaltyConcentration
		items = append(items, PlaybookItem{
			ID: "branch-concentration", Severity: severityWarning, Category: "concentration",
			Title: r.tr("%s số tiền của bạn đến từ %s", "%s of your money comes from %s", pct(main.ViewerSharePercent), r.downline(main.Name)),
			Summary: r.tr("Bạn được ghi nhận %s từ đây trong %d ngày qua. Nếu nơi này giao dịch ít đi, thu nhập của bạn giảm theo.",
				"You earned %s from there in the last %d days. If trading there slows down, your income falls with it.", usd(main.ViewerCommissionUSD), r.Days),
			MetricValue: pct(main.ViewerSharePercent), Href: href(routeNetwork, "node", main.ID), BranchID: main.ID, BranchName: main.Name,
		})
	}
	if idleBranches {
		penalty += penaltyIdle
	}
	return items, penalty
}

type prompt struct{ id, viLabel, viText, enLabel, enText string }

var (
	promptClawback = prompt{"clawback-audit", "Sàn thu hồi", "Sàn đã thu hồi tiền của lệnh nào, nhiều nhất ở cặp nào?",
		"Money taken back", "On which trades and pairs did the broker take money back?"}
	promptProduct = prompt{"product-analysis", "Phân tích sản phẩm", "Sản phẩm nào đang tăng, giảm và nên làm gì tiếp theo?",
		"Product analysis", "Which products are growing or falling, and what should I do next?"}
	promptTop = prompt{"top-branches", "Ai dẫn đầu", "Ai có hoa hồng cao nhất?",
		"Who leads", "Who has the highest commission?"}
	promptRisk = prompt{"risk-anomalies", "Cần để ý", "Ai đang giảm giao dịch, và có rủi ro nào không?",
		"Needs attention", "Who is trading less, and is there any risk?"}
	promptLiquidity = prompt{"liquidity-check", "Tiền rút được", "Tôi rút được bao nhiêu, và lệnh rút nào đang chờ?",
		"Money I can withdraw", "How much can I withdraw, and which withdrawals are pending?"}
	promptPersonal = prompt{"personal-summary", "Tóm tắt", "Tóm tắt số tiền tôi nhận trong kỳ này",
		"Summary", "Summarize what I earned in this period"}
)

func suggestedPrompts(role string, english bool) []SuggestedPrompt {
	list := []prompt{promptProduct, promptClawback, promptTop, promptRisk, promptLiquidity}
	if role == repository.RoleF2 {
		list = []prompt{promptPersonal, promptClawback, promptLiquidity}
	}
	out := make([]SuggestedPrompt, 0, len(list))
	for _, p := range list {
		if english {
			out = append(out, SuggestedPrompt{ID: p.id, Label: p.enLabel, Prompt: p.enText})
		} else {
			out = append(out, SuggestedPrompt{ID: p.id, Label: p.viLabel, Prompt: p.viText})
		}
	}
	return out
}
