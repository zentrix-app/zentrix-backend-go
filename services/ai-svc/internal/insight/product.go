package insight

import (
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/ai-svc/internal/repository"
)

const (
	kindTrend      = "trend"
	kindQuality    = "quality"
	kindDependency = "dependency"

	directionUp   = "up"
	directionDown = "down"

	causeVolume = "volume"
	causePerLot = "per_lot"

	// minProductTrades is how many trades a product needs in a period before anything is concluded from it.
	// A fall needs them only in the previous period, or a product that stopped trading would go unnoticed.
	minProductTrades = 20
	maxProducts      = 10
)

var trendWarn = decimal.NewFromInt(20)

// ProductAnalysis covers the viewer's own commission; an F2 has none.
type ProductAnalysis struct {
	MinTrades int `json:"min_trades"`
	// Comparable is false while the viewer's history does not cover the whole previous period.
	Comparable bool             `json:"comparable"`
	Products   []ProductMetric  `json:"products"`
	Insights   []ProductInsight `json:"insights"`
}

type ProductMetric struct {
	Symbol         string           `json:"symbol"`
	Trades         int              `json:"trades"`
	PreviousTrades int              `json:"previous_trades"`
	Lots           decimal.Decimal  `json:"lots"`
	PreviousLots   decimal.Decimal  `json:"previous_lots"`
	GrossUSD       decimal.Decimal  `json:"gross_usd"`
	ClawbackUSD    decimal.Decimal  `json:"clawback_usd"`
	NetUSD         decimal.Decimal  `json:"net_usd"`
	PreviousNetUSD *decimal.Decimal `json:"previous_net_usd"`
	// ChangePercent is null when there are too few trades to compare.
	ChangePercent        *decimal.Decimal `json:"change_percent"`
	GrossPerLotUSD       *decimal.Decimal `json:"gross_per_lot_usd"`
	NetPerLotUSD         *decimal.Decimal `json:"net_per_lot_usd"`
	PreviousNetPerLotUSD *decimal.Decimal `json:"previous_net_per_lot_usd"`
	EnoughData           bool             `json:"enough_data"`
	Href                 string           `json:"href"`
}

type ProductInsight struct {
	ID             string           `json:"id"`
	Kind           string           `json:"kind"`
	Severity       string           `json:"severity"`
	Direction      string           `json:"direction,omitempty"`
	Symbol         string           `json:"symbol"`
	Title          string           `json:"title"`
	Summary        string           `json:"summary"`
	Recommendation string           `json:"recommendation"`
	ImpactUSD      decimal.Decimal  `json:"impact_usd"`
	Percent        *decimal.Decimal `json:"percent,omitempty"`
	// Cause is the larger of the two effects, which add up to the whole change.
	Cause           string           `json:"cause,omitempty"`
	VolumeEffectUSD *decimal.Decimal `json:"volume_effect_usd,omitempty"`
	PerLotEffectUSD *decimal.Decimal `json:"per_lot_effect_usd,omitempty"`
	BranchID        string           `json:"branch_id,omitempty"`
	BranchName      string           `json:"branch_name,omitempty"`
	BranchUSD       *decimal.Decimal `json:"branch_usd,omitempty"`
	Href            string           `json:"href"`
}

func (r *Report) products(in Input) *ProductAnalysis {
	if in.Viewer.Role == repository.RoleF2 {
		return nil
	}
	a := &ProductAnalysis{MinTrades: minProductTrades, Insights: []ProductInsight{},
		Comparable: in.FirstCommission != nil && !in.FirstCommission.After(PreviousStart(in.Period, in.Now))}
	metrics := productMetrics(in.Products, a.Comparable)

	names := make(map[uuid.UUID]string, len(in.Branches))
	for _, b := range in.Branches {
		names[b.ID] = b.Name
	}
	for _, direction := range []string{directionDown, directionUp} {
		if i := r.trend(metrics, in.Products, names, direction); i != nil {
			a.Insights = append(a.Insights, *i)
		}
	}
	if i := r.quality(metrics); i != nil {
		a.Insights = append(a.Insights, *i)
	}
	if i := r.dependency(in.Products, names); i != nil {
		a.Insights = append(a.Insights, *i)
	}
	a.Products = head(metrics, maxProducts)
	return a
}

func productMetrics(flows []repository.ProductFlow, comparable bool) []ProductMetric {
	index, previous := map[string]int{}, map[string]decimal.Decimal{}
	metrics := []ProductMetric{}
	for _, f := range flows {
		i, ok := index[f.Symbol]
		if !ok {
			i = len(metrics)
			index[f.Symbol] = i
			metrics = append(metrics, ProductMetric{Symbol: f.Symbol, Href: href(routeTrades, "q", f.Symbol)})
		}
		m := &metrics[i]
		m.Trades, m.PreviousTrades = m.Trades+f.Trades, m.PreviousTrades+f.PreviousTrades
		m.Lots, m.PreviousLots = m.Lots.Add(f.Lots), m.PreviousLots.Add(f.PreviousLots)
		m.GrossUSD, m.ClawbackUSD = m.GrossUSD.Add(f.Gross), m.ClawbackUSD.Add(f.Clawback)
		previous[f.Symbol] = previous[f.Symbol].Add(f.PreviousNet)
	}
	for i := range metrics {
		m := &metrics[i]
		m.NetUSD = m.GrossUSD.Sub(m.ClawbackUSD)
		m.EnoughData = m.Trades >= minProductTrades
		if m.Lots.IsPositive() {
			gross, net := m.GrossUSD.Div(m.Lots).Round(2), m.NetUSD.Div(m.Lots).Round(2)
			m.GrossPerLotUSD, m.NetPerLotUSD = &gross, &net
		}
		if comparable {
			before := previous[m.Symbol]
			m.PreviousNetUSD = &before
			if m.PreviousLots.IsPositive() {
				perLot := before.Div(m.PreviousLots).Round(2)
				m.PreviousNetPerLotUSD = &perLot
			}
			if before.IsPositive() && m.PreviousTrades >= minProductTrades && (m.EnoughData || m.NetUSD.LessThan(before)) {
				change := percent(m.NetUSD.Sub(before), before)
				m.ChangePercent = &change
			}
		}
	}
	sort.SliceStable(metrics, func(i, j int) bool { return metrics[i].NetUSD.GreaterThan(metrics[j].NetUSD) })
	return metrics
}

// trend reports the product whose commission moved most in one direction, and the downline behind most of that move.
func (r *Report) trend(metrics []ProductMetric, flows []repository.ProductFlow, names map[uuid.UUID]string, direction string) *ProductInsight {
	sign := decimal.NewFromInt(1)
	if direction == directionDown {
		sign = sign.Neg()
	}
	var top *ProductMetric
	move := decimal.Zero
	for i := range metrics {
		m := &metrics[i]
		if m.ChangePercent == nil || m.ChangePercent.Mul(sign).LessThan(trendWarn) {
			continue
		}
		if change := m.NetUSD.Sub(*m.PreviousNetUSD).Mul(sign); change.GreaterThan(move) {
			top, move = m, change
		}
	}
	if top == nil {
		return nil
	}
	size := top.ChangePercent.Abs()
	i := &ProductInsight{ID: "product-" + direction, Kind: kindTrend, Direction: direction, Symbol: top.Symbol, ImpactUSD: move, Percent: &size, Href: top.Href}

	var driver *repository.ProductFlow
	share := decimal.Zero
	for k := range flows {
		f := &flows[k]
		if f.Symbol != top.Symbol || f.BranchID == nil || names[*f.BranchID] == "" {
			continue
		}
		if change := f.Gross.Sub(f.Clawback).Sub(f.PreviousNet).Mul(sign); change.GreaterThan(share) {
			driver, share = f, change
		}
	}
	name := ""
	if driver != nil {
		name = names[*driver.BranchID]
		i.BranchID, i.BranchName, i.BranchUSD = driver.BranchID.String(), name, &share
		i.Href = href(routeTrades, memberKey(r.Role), i.BranchID, "q", top.Symbol)
	}

	cause := r.explain(i, top, sign)
	target := top.Symbol
	if driver != nil {
		target = r.downline(name)
	}
	if direction == directionDown {
		i.Severity = severityWarning
		i.Title = r.tr("Hoa hồng từ %s giảm %s", "%s commission fell %s", top.Symbol, pct(size))
		i.Summary = r.tr("Bạn được ghi nhận %s trong %d ngày qua, trước đó là %s.",
			"You earned %s in the last %d days, compared with %s before.", usd(top.NetUSD), r.Days, usd(*top.PreviousNetUSD)) + cause
		if driver != nil {
			i.Summary += r.tr(" Phần giảm lớn nhất đến từ %s: %s.", " The largest fall came from %s: %s.", target, usd(share))
		}
		switch {
		case i.Cause == causePerLot:
			i.Recommendation = r.tr("Kiểm tra lệnh bị sàn thu hồi và mức chia của %s.", "Check the split rate and the trades the broker took back for %s.", target)
		case driver != nil:
			i.Recommendation = r.tr("Liên hệ %s để hỏi lý do giảm giao dịch %s.", "Ask %s why %s trading fell.", target, top.Symbol)
		default:
			i.Recommendation = r.tr("Tìm hiểu vì sao khối lượng %s giảm.", "Find out why %s trading fell.", target)
		}
		return i
	}
	i.Severity = severityPositive
	i.Title = r.tr("Hoa hồng từ %s tăng %s", "%s commission rose %s", top.Symbol, pct(size))
	i.Summary = r.tr("Bạn được ghi nhận %s trong %d ngày qua, trước đó là %s.",
		"You earned %s in the last %d days, compared with %s before.", usd(top.NetUSD), r.Days, usd(*top.PreviousNetUSD)) + cause
	i.Recommendation = r.tr("Xem điều gì giúp %s tăng để áp dụng cho nơi khác.", "See what lifted %s and repeat it elsewhere.", top.Symbol)
	if driver != nil {
		i.Summary += r.tr(" Phần tăng lớn nhất đến từ %s: %s.", " The largest rise came from %s: %s.", target, usd(share))
		i.Recommendation = r.tr("Tìm hiểu cách làm của %s với %s để áp dụng cho nơi khác.", "Learn what %s does with %s and repeat it elsewhere.", target, top.Symbol)
	}
	return i
}

// explain splits a change into traded volume at the old commission per lot, and the change per lot on today's volume.
func (r *Report) explain(i *ProductInsight, m *ProductMetric, sign decimal.Decimal) string {
	if !m.PreviousLots.IsPositive() {
		return ""
	}
	before := m.PreviousNetUSD.Div(m.PreviousLots)
	volume := m.Lots.Sub(m.PreviousLots).Mul(before).Round(2)
	perLot := m.NetUSD.Sub(*m.PreviousNetUSD).Sub(volume)
	i.VolumeEffectUSD, i.PerLotEffectUSD, i.Cause = &volume, &perLot, causeVolume
	down := sign.IsNegative()
	if m.NetPerLotUSD != nil && perLot.Mul(sign).GreaterThan(volume.Mul(sign)) {
		i.Cause = causePerLot
		if down {
			return r.tr(" Nguyên nhân chính: mỗi lot chỉ còn %s, trước đó là %s.", " Main cause: each lot kept %s, compared with %s before.",
				usd(*m.NetPerLotUSD), usd(before))
		}
		return r.tr(" Nguyên nhân chính: mỗi lot còn lại %s, trước đó là %s.", " Main cause: each lot kept %s, compared with %s before.",
			usd(*m.NetPerLotUSD), usd(before))
	}
	if down {
		return r.tr(" Nguyên nhân chính: khối lượng giảm từ %s xuống %s lot.", " Main cause: trading fell from %s to %s lots.", Amount(m.PreviousLots), Amount(m.Lots))
	}
	return r.tr(" Nguyên nhân chính: khối lượng tăng từ %s lên %s lot.", " Main cause: trading rose from %s to %s lots.", Amount(m.PreviousLots), Amount(m.Lots))
}

// quality reports the product of which the broker takes back the largest part, or else the one that keeps the most per lot.
func (r *Report) quality(metrics []ProductMetric) *ProductInsight {
	var worst, best *ProductMetric
	worstRate, rated := decimal.Zero, 0
	for i := range metrics {
		m := &metrics[i]
		if !m.EnoughData || m.NetPerLotUSD == nil {
			continue
		}
		rated++
		if rate := lossRate(m.ClawbackUSD, m.GrossUSD); rate.GreaterThan(worstRate) {
			worst, worstRate = m, rate
		}
		if best == nil || m.NetPerLotUSD.GreaterThan(*best.NetPerLotUSD) {
			best = m
		}
	}
	if worst != nil && worstRate.GreaterThanOrEqual(clawbackWarn) {
		severity := severityWarning
		if worstRate.GreaterThanOrEqual(clawbackCritical) {
			severity = severityCritical
		}
		return &ProductInsight{
			ID: "product-quality", Kind: kindQuality, Severity: severity, Symbol: worst.Symbol, ImpactUSD: worst.ClawbackUSD, Percent: &worstRate,
			Title: r.tr("Sàn thu hồi %s của bạn ở %s", "The broker took back %s of yours on %s", usd(worst.ClawbackUSD), worst.Symbol),
			Summary: r.tr("Trong %d ngày qua, mỗi lot %s mang về %s nhưng chỉ còn %s sau khi sàn thu hồi.",
				"Over the last %d days, each lot of %s earned %s but kept %s after the broker took its part back.", r.Days, worst.Symbol, usd(*worst.GrossPerLotUSD), usd(*worst.NetPerLotUSD)),
			Recommendation: r.tr("Mở các lệnh %s bị thu hồi để xem lý do.", "Open the %s trades that were taken back to see why.", worst.Symbol),
			Href:           href(routeTrades, "type", "CLAWBACK", "q", worst.Symbol),
		}
	}
	// One product alone has nothing to be better than.
	if rated < 2 || !best.NetPerLotUSD.IsPositive() {
		return nil
	}
	return &ProductInsight{
		ID: "product-quality", Kind: kindQuality, Severity: severityInfo, Symbol: best.Symbol, ImpactUSD: best.NetUSD,
		Title: r.tr("%s giữ lại nhiều nhất trên mỗi lot", "%s keeps the most per lot", best.Symbol),
		Summary: r.tr("Trong %d ngày qua, mỗi lot %s mang về cho bạn %s, cao nhất trong các sản phẩm đủ dữ liệu.",
			"Over the last %d days, each lot of %s kept %s for you, the most among products with enough data.", r.Days, best.Symbol, usd(*best.NetPerLotUSD)),
		Recommendation: r.tr("Ưu tiên giữ khối lượng giao dịch %s.", "Keep your %s trading going first.", best.Symbol),
		Href:           best.Href,
	}
}

// dependency reports the downline with the most commission resting on a single product.
func (r *Report) dependency(flows []repository.ProductFlow, names map[uuid.UUID]string) *ProductInsight {
	gross, all := map[uuid.UUID]decimal.Decimal{}, decimal.Zero
	for _, f := range flows {
		all = all.Add(f.Gross)
		if f.BranchID != nil {
			gross[*f.BranchID] = gross[*f.BranchID].Add(f.Gross)
		}
	}
	var top *repository.ProductFlow
	for k := range flows {
		f := &flows[k]
		if f.BranchID == nil || names[*f.BranchID] == "" || f.Trades < minProductTrades || !f.Gross.IsPositive() ||
			percent(f.Gross, gross[*f.BranchID]).LessThan(concentrationWarn) {
			continue
		}
		if top == nil || f.Gross.GreaterThan(top.Gross) {
			top = f
		}
	}
	if top == nil {
		return nil
	}
	name, share := names[*top.BranchID], percent(top.Gross, gross[*top.BranchID])
	severity := severityInfo
	if percent(gross[*top.BranchID], all).GreaterThanOrEqual(topShare) {
		severity = severityWarning
	}
	amount := top.Gross
	return &ProductInsight{
		ID: "product-dependency", Kind: kindDependency, Severity: severity, Symbol: top.Symbol, ImpactUSD: amount, Percent: &share,
		BranchID: top.BranchID.String(), BranchName: name, BranchUSD: &amount,
		Title: r.tr("%s chủ yếu giao dịch %s", "%s mostly trades %s", capital(r.downline(name)), top.Symbol),
		Summary: r.tr("%s chiếm %s số tiền bạn được ghi nhận từ đây trong %d ngày qua: %s, chưa trừ phần sàn thu hồi.",
			"%s makes up %s of what you earned from there in the last %d days: %s, before anything the broker took back.", top.Symbol, pct(share), r.Days, usd(amount)),
		Recommendation: r.tr("Gợi ý %s giao dịch thêm sản phẩm khác.", "Encourage %s to trade other products too.", r.downline(name)),
		Href:           href(routeTrades, memberKey(r.Role), top.BranchID.String(), "q", top.Symbol),
	}
}

func (r *Report) replyProducts() ChatReply {
	a := r.Briefing.Products
	if len(a.Products) == 0 {
		return ChatReply{Content: r.tr("Chưa có hoa hồng từ sản phẩm nào trong %d ngày qua.", "No product earned commission in the last %d days.", r.Days)}
	}
	out := ChatReply{Table: &Table{Title: r.tr("Hoa hồng theo sản phẩm", "Commission by product"),
		Columns: []string{r.tr("Sản phẩm", "Product"), r.tr("Số lệnh", "Trades"), r.tr("Bạn được ghi nhận", "You earned"), r.tr("So với kỳ trước", "Change")}}}
	for _, m := range head(a.Products, tableRows) {
		row := TableRow{Cells: []string{m.Symbol, decimal.NewFromInt(int64(m.Trades)).String(), usd(m.NetUSD), "—"}, Tone: toneNeu}
		if m.ChangePercent != nil {
			row.Cells[3] = pct(*m.ChangePercent)
			if m.ChangePercent.IsNegative() {
				row.Tone = toneDown
			} else if m.ChangePercent.IsPositive() {
				row.Tone = toneUp
			}
		}
		out.Table.Rows = append(out.Table.Rows, row)
	}
	if len(a.Insights) == 0 {
		top := a.Products[0]
		out.Content = r.tr("%s mang về nhiều nhất: %s trong %d ngày qua. Chưa có thay đổi nào đủ rõ để kết luận; mỗi sản phẩm cần ít nhất %d lệnh.",
			"%s earned the most: %s in the last %d days. Nothing is clear enough to conclude yet; a product needs at least %d trades.",
			top.Symbol, usd(top.NetUSD), r.Days, a.MinTrades)
		return out
	}
	for k, i := range head(a.Insights, 2) {
		if k > 0 {
			out.Content += " "
		}
		out.Content += i.Summary + " " + i.Recommendation
	}
	for _, i := range head(a.Insights, 3) {
		tone := toneInfo
		switch i.Severity {
		case severityPositive:
			tone = toneUp
		case severityWarning:
			tone = toneWarn
		case severityCritical:
			tone = toneDown
		}
		out.Highlights = append(out.Highlights, Highlight{i.Title, usd(i.ImpactUSD), tone})
	}
	return out
}

// PreviousStart is where the period before the current one begins.
func PreviousStart(period string, now time.Time) time.Time {
	return now.AddDate(0, 0, -2*periodDays[period])
}
