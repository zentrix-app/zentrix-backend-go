package insight

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/ai-svc/internal/repository"
	"golang.org/x/text/unicode/norm"
)

// removed stands for every word that is not on the vocabulary list, so it says nothing about who is in the tenant.
const removed = "[removed]"

const minPartRunes = 3

// markBase starts a private-use range: a masked name is one such rune until the end, so later steps cannot match inside a label.
const markBase = 0xF0000

// trendDays is the length of the recent and prior windows behind the churn signals.
const trendDays = 7

var (
	emailPattern   = regexp.MustCompile(`[^\s@<>"',;]+@[^\s@<>"',;]+`)
	addressPattern = regexp.MustCompile(`(?i)0x[0-9a-f]{6,}|\b[0-9a-z]{25,}\b|\b[0-9a-f]{8}-[0-9a-f-]{27}\b`)
	accountPattern = regexp.MustCompile(`\d{5,}|\b\d(?:[\s.,/\\|_()+:\x{00a0}\x{2010}-\x{2015}-]{0,3}\d){7,}`)
	keptPattern    = regexp.MustCompile(`\[(?:email|address|number)\]|Branch-\d+`)
	labelPattern   = regexp.MustCompile(`(?i)Branch-(\d+)`)
	wordPattern    = regexp.MustCompile(`[\p{L}\p{M}\p{N}\p{Cf}_]+`)
	shortPattern   = regexp.MustCompile(`^(?:\d{1,4}|\d{1,3}[dD]|[rRfF][0-2])$`)
	nounBefore     = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:nhánh|branch|branches)\s+$`)
	nounAfter      = regexp.MustCompile(`(?i)^(?:['’]s)?\s+branch(?:$|[^\p{L}-])`)
	sentenceStart  = regexp.MustCompile(`(?:^|[.!?])\s*$`)
	repeatPattern  = regexp.MustCompile(`\[removed\](?:[\s.\-]*\[removed\])+`)
)

// Mask swaps the viewer's own branch names for neutral labels before text leaves the backend, and back afterwards.
type Mask struct {
	labels  []maskEntry
	parts   map[string]string
	exact   map[string]string
	symbols map[string]bool
	// noun precedes a restored name that would otherwise read as one person.
	noun string
}

type maskEntry struct{ id, name, code, label string }

// NewMask knows only names the viewer may see; symbols are the instruments in the viewer's own report.
func NewMask(branches []repository.Branch, symbols []string) *Mask {
	m := &Mask{parts: map[string]string{}, exact: map[string]string{}, symbols: map[string]bool{}}
	for i, b := range branches {
		e := maskEntry{b.ID.String(), strings.TrimSpace(b.Name), b.ReferralCode, "Branch-" + strconv.Itoa(i+1)}
		m.labels = append(m.labels, e)
		for _, part := range wordPattern.FindAllString(norm.NFC.String(e.name), -1) {
			key, known := foldText(part), m.parts
			if commonWords[strings.ToLower(part)] {
				// An ordinary word counts as this name only when written exactly like it.
				key, known = part, m.exact
			}
			if utf8.RuneCountInString(key) < minPartRunes {
				continue
			}
			// A part shared by two branches points to neither.
			if mark, taken := known[key]; taken && mark != markOf(i) {
				known[key] = removed
			} else {
				known[key] = markOf(i)
			}
		}
	}
	for _, s := range symbols {
		m.symbols[strings.ToUpper(s)] = true
	}
	return m
}

func markOf(i int) string { return string(rune(markBase + i)) }

func isMark(r rune) bool { return r >= markBase }

// ForViewer makes Restore say "branch" with every name shown to an F0, whose downline numbers are never one person's.
func (m *Mask) ForViewer(in Input) *Mask {
	if in.Viewer.Role == repository.RoleF0 {
		m.noun = "nhánh"
		if in.English {
			m.noun = "branch"
		}
	}
	return m
}

// Input returns a copy whose branches carry labels only, so a report built from it has no names.
func (m *Mask) Input(in Input) Input {
	branches := make([]repository.Branch, len(in.Branches))
	for i, b := range in.Branches {
		b.Name, b.ReferralCode = m.labels[i].label, m.labels[i].label
		branches[i] = b
	}
	in.Branches = branches
	return in
}

// Text keeps labels of the viewer's own branches, common words, short numbers and symbols, and removes everything else.
// It never consults other members' names, so an upline and an unknown name give the same result.
func (m *Mask) Text(s string) string {
	s = strings.Map(func(r rune) rune {
		if isMark(r) {
			return -1
		}
		return r
	}, norm.NFC.String(s))
	s = addressPattern.ReplaceAllString(emailPattern.ReplaceAllString(s, "[email]"), "[address]")
	type swap struct{ from, to string }
	swaps := make([]swap, 0, 2*len(m.labels))
	for i, e := range m.labels {
		swaps = append(swaps, swap{e.name, markOf(i)}, swap{e.code, markOf(i)})
	}
	// Longer names go first so "Lan Anh" is not split by "Lan".
	sort.SliceStable(swaps, func(i, j int) bool { return len(swaps[i].from) > len(swaps[j].from) })
	for _, w := range swaps {
		s = ReplaceWord(s, w.from, w.to)
	}
	s = accountPattern.ReplaceAllString(s, "[number]")

	var out strings.Builder
	last := 0
	for _, kept := range keptPattern.FindAllStringIndex(s, -1) {
		out.WriteString(m.words(s[last:kept[0]]))
		out.WriteString(s[kept[0]:kept[1]])
		last = kept[1]
	}
	out.WriteString(m.words(s[last:]))
	marked := repeatPattern.ReplaceAllString(out.String(), removed)
	out.Reset()
	for _, r := range marked {
		if isMark(r) {
			out.WriteString(m.labels[r-markBase].label)
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func (m *Mask) words(s string) string {
	at := wordPattern.FindAllStringIndex(s, -1)
	var out strings.Builder
	last := 0
	for i := 0; i < len(at); i++ {
		start, end := at[i][0], at[i][1]
		word := s[start:end]
		if label, own := m.exact[word]; own {
			word = label
		} else if i+1 < len(at) && s[end:at[i+1][0]] == " " && isPhrase(word, s[at[i+1][0]:at[i+1][1]]) {
			i++
			end = at[i][1]
			word = s[start:end]
		} else if label, own := m.parts[foldText(word)]; own {
			word = label
		} else if !isCommon(word) && !shortPattern.MatchString(word) && !m.symbols[strings.ToUpper(word)] {
			word = removed
		}
		out.WriteString(s[last:start])
		out.WriteString(word)
		last = end
	}
	out.WriteString(s[last:])
	return out.String()
}

// Restore puts the real branch names back in one pass, so a name that looks like a label is not replaced again.
func (m *Mask) Restore(s string) string {
	var out strings.Builder
	last := 0
	for _, at := range labelPattern.FindAllStringSubmatchIndex(s, -1) {
		i, err := strconv.Atoi(s[at[2]:at[3]])
		before, _ := utf8.DecodeLastRuneInString(s[:at[0]])
		if err != nil || i < 1 || i > len(m.labels) || s[at[2]] == '0' || unicode.IsLetter(before) || unicode.IsDigit(before) {
			continue
		}
		out.WriteString(s[last:at[0]])
		if m.noun != "" && !nounBefore.MatchString(s[:at[0]]) && !nounAfter.MatchString(s[at[1]:]) {
			noun := m.noun
			if sentenceStart.MatchString(s[:at[0]]) {
				noun = capital(noun)
			}
			out.WriteString(noun + " ")
		}
		out.WriteString(m.labels[i-1].name)
		last = at[1]
	}
	out.WriteString(s[last:])
	return out.String()
}

// Facts is the whole data set the model may see: aggregates, without ids, names or accounts.
type Facts struct {
	Role         string  `json:"viewer_role"`
	DownlineUnit string  `json:"downline_unit"`
	Days         int     `json:"period_days"`
	HealthScore  int     `json:"health_score"`
	HealthStatus string  `json:"health_status"`
	Summary      Summary `json:"summary"`
	// Every number the rule-based text uses must be a field here, because the output check reads nothing else.
	TrendDays      int             `json:"trend_days"`
	ProjectionDays int             `json:"projection_days"`
	AffectedTrades int             `json:"clawed_back_trades"`
	PerLot         decimal.Decimal `json:"average_per_lot_usd"`
	Downlines      int             `json:"downline_branches"`
	IdleBranches   int             `json:"idle_branches"`
	SignalCount    int             `json:"churn_signal_count"`
	Branches       []BranchFact    `json:"branches,omitempty"`
	Clawbacks      []SymbolFact    `json:"clawback_by_symbol,omitempty"`
	Symbols        []SymbolFact    `json:"top_symbols,omitempty"`
	Signals        []SignalFact    `json:"churn_signals,omitempty"`
	MinTrades      int             `json:"min_trades_per_product,omitempty"`
	Products       []ProductFact   `json:"products,omitempty"`
	Insights       []InsightFact   `json:"product_insights,omitempty"`
	Actions        []ActionFacts   `json:"actions,omitempty"`
}

type BranchFact struct {
	Label      string           `json:"label"`
	Lots       decimal.Decimal  `json:"lots"`
	Commission decimal.Decimal  `json:"total_commission_usd"`
	Clawback   decimal.Decimal  `json:"total_clawback_usd"`
	Share      decimal.Decimal  `json:"share_percent"`
	R1         *decimal.Decimal `json:"r1_rate,omitempty"`
	Health     string           `json:"health"`
}

type SymbolFact struct {
	Symbol   string          `json:"symbol"`
	Net      decimal.Decimal `json:"net_usd"`
	Clawback decimal.Decimal `json:"clawback_usd"`
	Trades   int             `json:"trades"`
}

type SignalFact struct {
	Label  string           `json:"label"`
	Type   string           `json:"type"`
	Drop   *decimal.Decimal `json:"drop_percent,omitempty"`
	AtRisk decimal.Decimal  `json:"viewer_commission_at_risk_usd"`
}

type ProductFact struct {
	Symbol         string           `json:"symbol"`
	Trades         int              `json:"trades"`
	PreviousTrades int              `json:"previous_trades"`
	Lots           decimal.Decimal  `json:"lots"`
	PreviousLots   decimal.Decimal  `json:"previous_lots"`
	Net            decimal.Decimal  `json:"net_usd"`
	PreviousNet    *decimal.Decimal `json:"previous_net_usd,omitempty"`
	Change         *decimal.Decimal `json:"change_percent,omitempty"`
	GrossPerLot    *decimal.Decimal `json:"gross_per_lot_usd,omitempty"`
	NetPerLot      *decimal.Decimal `json:"net_per_lot_usd,omitempty"`
	PreviousPerLot *decimal.Decimal `json:"previous_net_per_lot_usd,omitempty"`
	EnoughData     bool             `json:"enough_data"`
}

type InsightFact struct {
	Kind           string           `json:"kind"`
	Direction      string           `json:"direction,omitempty"`
	Cause          string           `json:"main_cause,omitempty"`
	Symbol         string           `json:"symbol"`
	Impact         decimal.Decimal  `json:"impact_usd"`
	Percent        *decimal.Decimal `json:"percent,omitempty"`
	Label          string           `json:"label,omitempty"`
	BranchUSD      *decimal.Decimal `json:"viewer_commission_from_label_usd,omitempty"`
	Recommendation string           `json:"recommendation"`
}

type ActionFacts struct {
	Severity string `json:"severity"`
	Title    string `json:"title"`
}

// Symbols lists the instruments of the viewer's own trades and commission.
func (r *Report) Symbols() []string { return r.symbols }

// Facts must be called on a report built from Mask.Input.
func (r *Report) Facts(focus *BranchNode) Facts {
	unit := "one trader"
	if r.Role == repository.RoleF0 {
		unit = "whole branch: the agent and all their traders"
	}
	b := r.Briefing
	f := Facts{Role: r.Role, DownlineUnit: unit, Days: r.Days, HealthScore: b.HealthScore, HealthStatus: b.HealthStatus, Summary: b.Summary,
		TrendDays: trendDays, ProjectionDays: int(month.IntPart()), AffectedTrades: b.Clawback.AffectedTradesCount, PerLot: r.perLot(),
		Downlines: len(r.AllBranches), IdleBranches: len(r.AllBranches) - b.Summary.ActiveBranchesCount, SignalCount: len(b.ChurnSignals)}
	branches := b.Branches
	if focus != nil {
		branches = []BranchNode{*focus}
	}
	for _, n := range branches {
		f.Branches = append(f.Branches, BranchFact{n.Name, n.VolumeLots, n.CommissionUSD, n.ClawbackUSD, n.SharePercent, n.R1Rate, n.Health})
	}
	for _, s := range b.Clawback.BySymbol {
		f.Clawbacks = append(f.Clawbacks, SymbolFact{s.Symbol, s.GrossUSD.Sub(s.ClawbackUSD), s.ClawbackUSD, s.ClawbackCount})
	}
	for _, s := range b.SymbolMix {
		f.Symbols = append(f.Symbols, SymbolFact{s.Symbol, s.NetRebateUSD, s.ClawbackUSD, s.TradesCount})
	}
	for _, s := range b.ChurnSignals {
		f.Signals = append(f.Signals, SignalFact{s.Name, s.Type, s.DropPercent, s.AtRiskUSD})
	}
	for _, p := range b.Playbook {
		f.Actions = append(f.Actions, ActionFacts{p.Severity, p.Title})
	}
	if a := b.Products; a != nil {
		f.MinTrades = a.MinTrades
		for _, m := range a.Products {
			f.Products = append(f.Products, ProductFact{m.Symbol, m.Trades, m.PreviousTrades, m.Lots, m.PreviousLots, m.NetUSD, m.PreviousNetUSD,
				m.ChangePercent, m.GrossPerLotUSD, m.NetPerLotUSD, m.PreviousNetPerLotUSD, m.EnoughData})
		}
		for _, i := range a.Insights {
			f.Insights = append(f.Insights, InsightFact{i.Kind, i.Direction, i.Cause, i.Symbol, i.ImpactUSD, i.Percent, i.BranchName, i.BranchUSD, i.Recommendation})
		}
	}
	return f
}
