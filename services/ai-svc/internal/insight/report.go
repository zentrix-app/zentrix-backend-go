// Package insight turns a viewer's scoped numbers into the rule-based briefing and chat answers.
package insight

import (
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/ai-svc/internal/repository"
)

const (
	currency = "USD"

	healthy  = "healthy"
	watch    = "watch"
	critical = "critical"

	severityPositive = "positive"
	severityInfo     = "info"
	severityWarning  = "warning"
	severityCritical = "critical"

	flagTop       = "topPerformer"
	flagHighRate  = "highRateLowVol"
	flagNoDeal    = "noDeal"
	flagBalanced  = "balanced"
	signalCooling = "cooling"
	signalSilent  = "silent"
	signalUnlink  = "unlinked"

	routeTrades  = "/dashboard/trades"
	routeNetwork = "/dashboard/network"
	routeWallet  = "/dashboard/wallet"

	maxBranches  = 10
	maxSymbols   = 6
	maxSignals   = 6
	maxOffenders = 5
	maxPlaybook  = 4
)

// Thresholds and penalties match constants.ts in the frontend, so its offline fallback scores the same way.
var (
	concentrationWarn = decimal.NewFromInt(65)
	clawbackWarn      = decimal.NewFromInt(10)
	clawbackCritical  = decimal.NewFromInt(20)
	churnDropWarn     = decimal.NewFromInt(40)
	highRate          = decimal.NewFromInt(65)
	lowVolume         = decimal.NewFromInt(10)
	topShare          = decimal.NewFromInt(30)
	topVolume         = decimal.NewFromInt(50)
	lockWarn          = decimal.NewFromInt(50)
	hundred           = decimal.NewFromInt(100)
	month             = decimal.NewFromInt(30)
)

const (
	scoreBase            = 86
	scoreMin             = 15
	scoreMax             = 100
	scoreWatch           = 75
	scoreCritical        = 45
	penaltyNegative      = 35
	penaltyClawback      = 18
	penaltyConcentration = 10
	penaltyChurn         = 12
	penaltyIdle          = 8
	penaltyPending       = 6
)

var periodDays = map[string]int{"7d": 7, "30d": 30, "90d": 90}

// PeriodDays returns 0 for an unknown period.
func PeriodDays(period string) int { return periodDays[period] }

// Input is everything read from the database for one viewer.
type Input struct {
	Viewer   *repository.Viewer
	Balance  repository.Balance
	Flows    []repository.SymbolFlow
	Volumes  []repository.SymbolVolume
	Branches []repository.Branch
	Products []repository.ProductFlow
	// FirstCommission is the viewer's oldest posting, or nil.
	FirstCommission *time.Time
	Unlinked        int
	Period          string
	English         bool
	Now             time.Time
}

// Report keeps all branches; the wire briefing carries only the top ones.
type Report struct {
	Briefing    Briefing
	AllBranches []BranchNode
	Role        string
	Days        int
	English     bool
	symbols     []string
	// closedTrades counts the trades behind the lots.
	closedTrades int
}

func Build(in Input) *Report {
	r := &Report{Role: in.Viewer.Role, Days: periodDays[in.Period], English: in.English}
	b := &r.Briefing
	b.GeneratedAt = in.Now.UTC().Format(time.RFC3339)
	b.Period = in.Period
	b.ViewerR2Rate = in.Viewer.R2

	for _, f := range in.Flows {
		r.symbols = append(r.symbols, f.Symbol)
	}
	for _, v := range in.Volumes {
		r.symbols = append(r.symbols, v.Symbol)
		r.closedTrades += v.Trades
	}
	for _, p := range in.Products {
		r.symbols = append(r.symbols, p.Symbol)
	}
	r.AllBranches = branchNodes(in)
	b.Clawback = clawback(in)
	b.SymbolMix = symbolMix(in)
	b.Products = r.products(in)
	b.Summary = r.summary(in)
	b.ChurnSignals = churnSignals(in)
	b.Branches = head(r.AllBranches, maxBranches)

	score := r.playbook()
	b.HealthScore = min(scoreMax, max(scoreMin, score))
	b.HealthStatus = healthOf(b.HealthScore)
	b.Headline = r.headline()
	b.SuggestedPrompts = suggestedPrompts(in.Viewer.Role, in.English)
	return r
}

func (r *Report) summary(in Input) Summary {
	gross, loss, recent, prior, lots := decimal.Zero, decimal.Zero, decimal.Zero, decimal.Zero, decimal.Zero
	for _, f := range in.Flows {
		gross, loss = gross.Add(f.Gross), loss.Add(f.Clawback)
		recent, prior = recent.Add(f.Recent7d), prior.Add(f.Prior7d)
	}
	for _, v := range in.Volumes {
		lots = lots.Add(v.Lots)
	}
	active := 0
	for _, b := range r.AllBranches {
		if !idle(b) {
			active++
		}
	}
	total := gross.Sub(loss)
	days := decimal.NewFromInt(int64(r.Days))
	s := Summary{
		TotalCommission:     total,
		GrossCommission:     gross,
		ClawbackLoss:        loss,
		ClawbackRatePercent: lossRate(loss, gross),
		TotalVolumeLots:     lots,
		AvailableBalance:    in.Balance.Available,
		PendingPayout:       in.Balance.Pending,
		WithdrawnTotal:      in.Balance.Withdrawn,
		HeldBalance:         in.Balance.Held,
		NetCashflow:         in.Balance.Available.Add(in.Balance.Pending),
		DailyRunRateUSD:     total.Div(days).Round(2),
		Projected30dUSD:     total.Mul(month).Div(days).Round(2),
		ActiveBranchesCount: active,
		UnlinkedCount:       in.Unlinked,
		Currency:            currency,
	}
	if prior.IsPositive() {
		m := percent(recent.Sub(prior), prior)
		s.MomentumPct = &m
	}
	return s
}

func branchNodes(in Input) []BranchNode {
	isF0 := in.Viewer.Role == repository.RoleF0
	totalCommission, totalLots := decimal.Zero, decimal.Zero
	for _, b := range in.Branches {
		totalCommission = totalCommission.Add(decimal.Max(b.Commission, decimal.Zero))
		totalLots = totalLots.Add(b.Lots)
	}
	income := viewerIncome(in)
	nodes := make([]BranchNode, 0, len(in.Branches))
	for _, b := range in.Branches {
		n := BranchNode{
			ID: b.ID.String(), Name: strings.TrimSpace(b.Name), Role: repository.RoleF2,
			VolumeLots: b.Lots, CommissionUSD: b.Commission, ClawbackUSD: b.Clawback,
			ViewerCommissionUSD: b.ViewerCommission, R2Rate: in.Viewer.R2, SubMemberCount: b.SubMembers, Health: healthy,
		}
		if b.ViewerCommission.IsPositive() {
			n.ViewerSharePercent = percent(b.ViewerCommission, income)
		}
		rate := in.Viewer.R2
		if isF0 {
			n.Role, n.R1Rate, n.R2Rate, rate = repository.RoleF1, b.R1, b.R2, b.R1
		}
		if rate != nil {
			margin := hundred.Sub(*rate).Round(1)
			n.SpreadMarginPct = &margin
		}
		if totalCommission.IsPositive() {
			n.SharePercent = percent(decimal.Max(b.Commission, decimal.Zero), totalCommission)
		} else if totalLots.IsPositive() {
			n.SharePercent = percent(b.Lots, totalLots)
		}
		n.EfficiencyFlag = efficiency(isF0, rate, n)
		// Commission is already net, so compare the clawback with what was paid before it.
		if b.Clawback.IsPositive() && lossRate(b.Clawback, b.Commission.Add(b.Clawback)).GreaterThanOrEqual(clawbackCritical) {
			n.Health = critical
		} else if idle(n) {
			n.Health = watch
		}
		nodes = append(nodes, n)
	}
	return nodes
}

// viewerIncome sums the viewer's positive income from every branch and from outside them, such as their own trades.
func viewerIncome(in Input) decimal.Decimal {
	outside, sum := decimal.Zero, decimal.Zero
	for _, f := range in.Flows {
		outside = outside.Add(f.Gross).Sub(f.Clawback)
	}
	for _, b := range in.Branches {
		outside = outside.Sub(b.ViewerCommission)
		sum = sum.Add(decimal.Max(b.ViewerCommission, decimal.Zero))
	}
	return sum.Add(decimal.Max(outside, decimal.Zero))
}

func efficiency(isF0 bool, rate *decimal.Decimal, n BranchNode) string {
	switch {
	case isF0 && rate == nil:
		return flagNoDeal
	case rate != nil && rate.GreaterThanOrEqual(highRate) && n.VolumeLots.LessThan(lowVolume):
		return flagHighRate
	case !idle(n) && (n.SharePercent.GreaterThanOrEqual(topShare) || n.VolumeLots.GreaterThanOrEqual(topVolume)):
		return flagTop
	}
	return flagBalanced
}

func clawback(in Input) Clawback {
	c := Clawback{BySymbol: []ClawbackSymbol{}, Offenders: []ClawbackOffender{}}
	for _, f := range in.Flows {
		c.GrossUSD, c.TotalLossUSD = c.GrossUSD.Add(f.Gross), c.TotalLossUSD.Add(f.Clawback)
		c.AffectedTradesCount += f.Clawbacks
		if f.Clawback.IsPositive() {
			c.BySymbol = append(c.BySymbol, ClawbackSymbol{
				Symbol: f.Symbol, ClawbackUSD: f.Clawback, GrossUSD: f.Gross, ErosionPercent: lossRate(f.Clawback, f.Gross),
				ClawbackCount: f.Clawbacks, Href: href(routeTrades, "type", "CLAWBACK", "q", f.Symbol),
			})
		}
	}
	c.RatePercent = lossRate(c.TotalLossUSD, c.GrossUSD)
	for _, b := range in.Branches {
		if b.ViewerClawback.IsPositive() {
			c.Offenders = append(c.Offenders, ClawbackOffender{
				ID: b.ID.String(), Name: b.Name, ClawbackUSD: b.ViewerClawback, ClawbackCount: b.ViewerClawbacks,
				Href: href(routeTrades, "type", "CLAWBACK", memberKey(in.Viewer.Role), b.ID.String()),
			})
		}
	}
	sort.SliceStable(c.BySymbol, func(i, j int) bool { return c.BySymbol[i].ClawbackUSD.GreaterThan(c.BySymbol[j].ClawbackUSD) })
	sort.SliceStable(c.Offenders, func(i, j int) bool { return c.Offenders[i].ClawbackUSD.GreaterThan(c.Offenders[j].ClawbackUSD) })
	c.BySymbol, c.Offenders = head(c.BySymbol, maxSymbols), head(c.Offenders, maxOffenders)
	return c
}

func symbolMix(in Input) []SymbolMixItem {
	index := map[string]int{}
	items := []SymbolMixItem{}
	at := func(symbol string) *SymbolMixItem {
		i, ok := index[symbol]
		if !ok {
			i = len(items)
			index[symbol] = i
			items = append(items, SymbolMixItem{Symbol: symbol, Href: href(routeTrades, "q", symbol)})
		}
		return &items[i]
	}
	totalNet, totalLots := decimal.Zero, decimal.Zero
	for _, v := range in.Volumes {
		it := at(v.Symbol)
		it.Lots, it.TradesCount = v.Lots, v.Trades
		totalLots = totalLots.Add(v.Lots)
	}
	for _, f := range in.Flows {
		if f.Gross.IsZero() && f.Clawback.IsZero() {
			continue
		}
		it := at(f.Symbol)
		it.NetRebateUSD, it.ClawbackUSD = f.Gross.Sub(f.Clawback), f.Clawback
		totalNet = totalNet.Add(decimal.Max(it.NetRebateUSD, decimal.Zero))
	}
	for i := range items {
		if totalNet.IsPositive() {
			items[i].SharePercent = percent(decimal.Max(items[i].NetRebateUSD, decimal.Zero), totalNet)
		} else if totalLots.IsPositive() {
			items[i].SharePercent = percent(items[i].Lots, totalLots)
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if c := items[i].NetRebateUSD.Cmp(items[j].NetRebateUSD); c != 0 {
			return c > 0
		}
		return items[i].Lots.GreaterThan(items[j].Lots)
	})
	return head(items, maxSymbols)
}

func churnSignals(in Input) []ChurnSignal {
	signals := []ChurnSignal{}
	if in.Unlinked > 0 {
		signals = append(signals, ChurnSignal{ID: "unlinked-pool", Name: strconv.Itoa(in.Unlinked), Type: signalUnlink, Href: routeNetwork})
	}
	for _, b := range in.Branches {
		s := ChurnSignal{ID: b.ID.String(), Name: b.Name, Recent7dUSD: b.ViewerRecent7d, Prior7dUSD: b.ViewerPrior7d}
		if b.ViewerPrior7d.IsPositive() {
			atRisk := b.ViewerPrior7d.Sub(b.ViewerRecent7d)
			drop := atRisk.Mul(hundred).Div(b.ViewerPrior7d).Round(0)
			if drop.LessThan(churnDropWarn) {
				continue
			}
			s.Type, s.DropPercent, s.AtRiskUSD = signalCooling, &drop, atRisk
			if b.ViewerRecent7d.IsZero() {
				s.Type = signalSilent
			}
			s.Href = href(routeTrades, memberKey(in.Viewer.Role), s.ID)
			signals = append(signals, s)
		} else if b.Lots.IsZero() && b.Commission.IsZero() {
			s.Type, s.Href = signalSilent, href(routeNetwork, "node", s.ID)
			signals = append(signals, s)
		}
	}
	sort.SliceStable(signals, func(i, j int) bool { return signals[i].AtRiskUSD.GreaterThan(signals[j].AtRiskUSD) })
	return head(signals, maxSignals)
}

func memberKey(role string) string {
	if role == repository.RoleF0 {
		return "agentId"
	}
	return "traderId"
}

func href(route string, kv ...string) string {
	q := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		q.Set(kv[i], kv[i+1])
	}
	if len(q) == 0 {
		return route
	}
	return route + "?" + q.Encode()
}

func idle(b BranchNode) bool { return b.VolumeLots.IsZero() && b.CommissionUSD.IsZero() }

func percent(part, whole decimal.Decimal) decimal.Decimal {
	return part.Mul(hundred).Div(whole).Round(1)
}

// lossRate reports 100% when a clawback lands in a window with no income.
func lossRate(loss, gross decimal.Decimal) decimal.Decimal {
	if gross.IsPositive() {
		return percent(loss, gross)
	}
	if loss.IsPositive() {
		return hundred
	}
	return decimal.Zero
}

func healthOf(score int) string {
	switch {
	case score <= scoreCritical:
		return critical
	case score <= scoreWatch:
		return watch
	}
	return healthy
}

func head[T any](items []T, n int) []T {
	if len(items) > n {
		return items[:n]
	}
	return items
}
