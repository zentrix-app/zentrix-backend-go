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
		return r.tr("nhánh", "downline branches")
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

func capital(s string) string {
	first, size := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(first)) + s[size:]
}

func (r *Report) headline() string {
	s := r.Briefing.Summary
	held := ""
	if s.HeldBalance.IsPositive() {
		held = r.tr("; %s đang chờ đối soát", "; %s is held until the broker pays", usd(s.HeldBalance))
	}
	if r.Role == repository.RoleF2 {
		return r.tr("Tài khoản ghi nhận %s hoàn phí trong %d ngày qua; tốc độ hiện tại dự phóng đạt %s/30 ngày%s.",
			"Your account recorded %s in rebates over the last %d days, projecting %s over 30 days at current velocity%s.",
			usd(s.TotalCommission), r.Days, usd(s.Projected30dUSD), held)
	}
	return r.tr("%d/%d %s đang phát sinh giao dịch; bạn được ghi nhận %s hoa hồng trong %d ngày qua, dự phóng đạt %s/30 ngày%s.",
		"%d/%d %s are active; you earned %s in commissions over the last %d days, projecting %s over 30 days%s.",
		s.ActiveBranchesCount, len(r.AllBranches), r.units(), usd(s.TotalCommission), r.Days, usd(s.Projected30dUSD), held)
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
			Title: r.tr("Số dư khả dụng đang âm", "Negative available balance"),
			Summary: r.tr("Tài khoản đang âm %s do thu hồi hoàn phí. Cần kiểm tra các lệnh clawback trước khi rút mới.",
				"Available balance is short by %s due to clawbacks. Audit affected trades before requesting payouts.", usd(debt)),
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
		items = append(items, PlaybookItem{
			ID: "clawback-erosion", Severity: severity, Category: "clawbackErosion",
			Title: r.tr("Rò rỉ %s do Clawback (%s)", "%s lost to Clawbacks (%s)", usd(loss), pct(c.RatePercent)),
			Summary: r.tr("Có %d lệnh bị thu hồi hoa hồng, tập trung mạnh nhất ở cặp %s. Cần rà soát các lệnh này.",
				"%d trade(s) suffered commission clawbacks, concentrated in %s. Review these trades.", c.AffectedTradesCount, top.Symbol),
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
			Title: r.tr("%s sụt giảm %s (nguy cơ mất %s)", "%s dropped %s (%s at risk)", capital(r.downline(c.Name)), pct(*c.DropPercent), usd(atRisk)),
			Summary: r.tr("Hoa hồng bạn nhận từ %s này trong 7 ngày gần nhất giảm mạnh so với 7 ngày trước đó. Nên liên hệ kiểm tra ngay.",
				"Your commission from this %s fell sharply in the last 7 days compared to the prior 7 days. Follow up soon.", r.unit()),
			ImpactUSD: &atRisk, MetricValue: "-" + pct(*c.DropPercent), Href: c.Href, BranchID: c.ID, BranchName: c.Name,
		})
		break
	}

	if s.UnlinkedCount > 0 {
		items = append(items, PlaybookItem{
			ID: "unlinked-pool", Severity: severityInfo, Category: "idleNetwork",
			Title: r.tr("%d trader F2 chưa được gắn vào nhánh", "%d unlinked F2 trader(s) outside tree", s.UnlinkedCount),
			Summary: r.tr("Các trader này chưa có đại lý tuyến trên trong cây, có nguy cơ bỏ lỡ phân bổ hoa hồng.",
				"These traders have no assigned upline agent yet and represent unplaced rebate flow."),
			MetricValue: fmt.Sprint(s.UnlinkedCount), Href: routeNetwork,
		})
	}

	if r.Role == repository.RoleF2 {
		items = append(items, PlaybookItem{
			ID: "personal-performance", Severity: severityPositive, Category: "personalPerformance",
			Title: r.tr("Tổng hợp hoàn phí cá nhân", "Personal rebate cashflow summary"),
			Summary: r.tr("Bạn được ghi nhận %s hoàn phí trong %d ngày qua; số dư khả dụng là %s.",
				"You earned %s in rebates over the last %d days; available balance is %s.",
				usd(s.TotalCommission), r.Days, usd(s.AvailableBalance)) + r.heldNote(),
			MetricValue: usd(s.TotalCommission), Href: routeTrades,
		})
	} else if len(r.AllBranches) > 0 {
		branchItems, penalty := r.branchItems()
		items, score = append(items, branchItems...), score-penalty
	}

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
			Title: r.tr("Tiền đang nằm trong lệnh rút", "Funds locked in withdrawals"),
			Summary: r.tr("Có %s đang trong lệnh rút chưa xong so với %s khả dụng.",
				"%s is locked in unfinished withdrawals compared to %s available.", usd(s.PendingPayout), usd(s.AvailableBalance)),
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
			Title: r.tr("%s nhận R1 %s nhưng mới chạy %s lot", "%s has %s R1 with only %s lots", capital(r.downline(n.Name)), pct(*n.R1Rate), Amount(n.VolumeLots)),
			Summary: r.tr("Mức chia đang cao hơn sản lượng thực tế. Dùng bộ giả lập bên dưới để tính biên lợi nhuận giữ lại nếu điều chỉnh R1.",
				"Deal split is high relative to volume delivered. Use the simulator below to model retained margin."),
			MetricValue: pct(*n.R1Rate) + " R1", Href: href(routeNetwork, "node", n.ID), BranchID: n.ID, BranchName: n.Name,
		})
	}
	top := r.AllBranches[0]
	switch {
	case !idle(top) && top.SharePercent.GreaterThanOrEqual(concentrationWarn) && len(r.AllBranches) > 1:
		penalty += penaltyConcentration
		items = append(items, PlaybookItem{
			ID: "branch-concentration", Severity: severityWarning, Category: "concentration",
			Title: r.tr("Phụ thuộc %s vào %s", "%s revenue concentration in %s", pct(top.SharePercent), r.downline(top.Name)),
			Summary: r.tr("Phần lớn dòng tiền tuyến dưới đến từ một %s duy nhất, rủi ro lớn nếu volume giảm.",
				"Most downline flow depends on one %s; diversify volume across the others.", r.unit()),
			MetricValue: pct(top.SharePercent), Href: href(routeNetwork, "node", top.ID), BranchID: top.ID, BranchName: top.Name,
		})
	case !idle(top):
		items = append(items, PlaybookItem{
			ID: "top-contributor", Severity: severityPositive, Category: "commissionSplit",
			Title: r.tr("Đóng góp cao nhất: %s", "Top cashflow contributor: %s", r.downline(top.Name)),
			Summary: r.tr("%s được ghi nhận %s hoa hồng%s, từ %s lot giao dịch.", "%s earned %s commission%s, across %s traded lots.",
				capital(r.downline(top.Name)), usd(top.CommissionUSD), r.sharedBy(), Amount(top.VolumeLots)),
			MetricValue: usd(top.CommissionUSD), Href: href(routeNetwork, "node", top.ID), BranchID: top.ID, BranchName: top.Name,
		})
	}
	if idleBranches {
		penalty += penaltyIdle
	}
	return items, penalty
}

type prompt struct{ id, viLabel, viText, enLabel, enText string }

var (
	promptClawback = prompt{"clawback-audit", "Kiểm toán Clawback", "Phân tích chi tiết các lệnh bị clawback và cặp tiền gây thất thoát nhiều nhất",
		"Clawback audit", "Analyze clawback trades and highest-leakage symbols in detail"}
	promptProduct = prompt{"product-analysis", "Phân tích sản phẩm", "Sản phẩm nào đang tăng, giảm và nên làm gì tiếp theo?",
		"Product analysis", "Which products are growing or falling, and what should I do next?"}
	promptTop = prompt{"top-branches", "Xếp hạng đóng góp", "Nhánh tuyến dưới nào đang đóng góp dòng tiền lớn nhất?",
		"Top contributors", "Which downline branches contribute the largest cashflow?"}
	promptRisk = prompt{"risk-anomalies", "Rủi ro & Rời bỏ", "Có nhánh nào sụt giảm volume, ngủ đông hoặc rủi ro số dư không?",
		"Churn & risks", "Are there any cooling branches, idle accounts, or balance risks?"}
	promptLiquidity = prompt{"liquidity-check", "Thanh khoản & chờ rút", "Kiểm tra số dư khả dụng và các lệnh rút tiền đang chờ xử lý",
		"Payout liquidity", "Check available balance and pending payout withdrawals"}
	promptPersonal = prompt{"personal-summary", "Tóm tắt dòng tiền", "Tóm tắt tình hình hoàn phí, clawback và tốc độ dự phóng 30 ngày của tôi",
		"Cashflow summary", "Summarize my rebates, clawbacks, and 30-day projected run-rate"}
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
