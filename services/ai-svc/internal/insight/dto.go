package insight

import "github.com/shopspring/decimal"

// The JSON shapes mirror zentrix-frontend/src/features/cashflow-agent/schema.ts, which is the contract.

type Briefing struct {
	GeneratedAt      string            `json:"generated_at"`
	Period           string            `json:"period"`
	HealthScore      int               `json:"health_score"`
	HealthStatus     string            `json:"health_status"`
	Headline         string            `json:"headline"`
	ViewerR2Rate     *decimal.Decimal  `json:"viewer_r2_rate"`
	Summary          Summary           `json:"summary"`
	Playbook         []PlaybookItem    `json:"playbook"`
	Branches         []BranchNode      `json:"branches"`
	Clawback         Clawback          `json:"clawback"`
	ChurnSignals     []ChurnSignal     `json:"churn_signals"`
	SymbolMix        []SymbolMixItem   `json:"symbol_mix"`
	Products         *ProductAnalysis  `json:"product_analysis"`
	SuggestedPrompts []SuggestedPrompt `json:"suggested_prompts"`
}

type Summary struct {
	TotalCommission     decimal.Decimal `json:"total_commission"`
	GrossCommission     decimal.Decimal `json:"gross_commission"`
	ClawbackLoss        decimal.Decimal `json:"clawback_loss"`
	ClawbackRatePercent decimal.Decimal `json:"clawback_rate_percent"`
	TotalVolumeLots     decimal.Decimal `json:"total_volume_lots"`
	AvailableBalance    decimal.Decimal `json:"available_balance"`
	PendingPayout       decimal.Decimal `json:"pending_payout"`
	WithdrawnTotal      decimal.Decimal `json:"withdrawn_total"`
	// HeldBalance is earned commission waiting for the broker's payment. NetCashflow leaves it out, the projection does not.
	HeldBalance         decimal.Decimal  `json:"held_balance"`
	NetCashflow         decimal.Decimal  `json:"net_cashflow"`
	DailyRunRateUSD     decimal.Decimal  `json:"daily_run_rate_usd"`
	Projected30dUSD     decimal.Decimal  `json:"projected_30d_usd"`
	MomentumPct         *decimal.Decimal `json:"momentum_pct"`
	ActiveBranchesCount int              `json:"active_branches_count"`
	UnlinkedCount       int              `json:"unlinked_count"`
	Currency            string           `json:"currency"`
}

type PlaybookItem struct {
	ID          string           `json:"id"`
	Severity    string           `json:"severity"`
	Category    string           `json:"category"`
	Title       string           `json:"title"`
	Summary     string           `json:"summary"`
	ImpactUSD   *decimal.Decimal `json:"impact_usd,omitempty"`
	MetricValue string           `json:"metric_value,omitempty"`
	Href        string           `json:"href,omitempty"`
	BranchID    string           `json:"branch_id,omitempty"`
	BranchName  string           `json:"branch_name,omitempty"`
}

type BranchNode struct {
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	Role          string          `json:"role"`
	VolumeLots    decimal.Decimal `json:"volume_lots"`
	CommissionUSD decimal.Decimal `json:"commission_usd"`
	ClawbackUSD   decimal.Decimal `json:"clawback_usd"`
	// SharePercent is the part of what the whole downline received; ViewerSharePercent the part of the viewer's own income.
	SharePercent        decimal.Decimal  `json:"share_percent"`
	ViewerCommissionUSD decimal.Decimal  `json:"viewer_commission_usd"`
	ViewerSharePercent  decimal.Decimal  `json:"viewer_share_percent"`
	R1Rate              *decimal.Decimal `json:"r1_rate"`
	R2Rate              *decimal.Decimal `json:"r2_rate"`
	SpreadMarginPct     *decimal.Decimal `json:"spread_margin_pct"`
	EfficiencyFlag      string           `json:"efficiency_flag"`
	Health              string           `json:"health"`
	SubMemberCount      int              `json:"sub_member_count"`
}

type Clawback struct {
	TotalLossUSD        decimal.Decimal    `json:"total_loss_usd"`
	GrossUSD            decimal.Decimal    `json:"gross_usd"`
	RatePercent         decimal.Decimal    `json:"rate_percent"`
	AffectedTradesCount int                `json:"affected_trades_count"`
	BySymbol            []ClawbackSymbol   `json:"by_symbol"`
	Offenders           []ClawbackOffender `json:"offenders"`
}

type ClawbackSymbol struct {
	Symbol         string          `json:"symbol"`
	ClawbackUSD    decimal.Decimal `json:"clawback_usd"`
	GrossUSD       decimal.Decimal `json:"gross_usd"`
	ErosionPercent decimal.Decimal `json:"erosion_percent"`
	ClawbackCount  int             `json:"clawback_count"`
	Href           string          `json:"href"`
}

type ClawbackOffender struct {
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	ClawbackUSD   decimal.Decimal `json:"clawback_usd"`
	ClawbackCount int             `json:"clawback_count"`
	Href          string          `json:"href"`
}

type ChurnSignal struct {
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	Type        string           `json:"type"`
	Recent7dUSD decimal.Decimal  `json:"recent_7d_usd"`
	Prior7dUSD  decimal.Decimal  `json:"prior_7d_usd"`
	DropPercent *decimal.Decimal `json:"drop_percent"`
	AtRiskUSD   decimal.Decimal  `json:"at_risk_usd"`
	Href        string           `json:"href"`
}

type SymbolMixItem struct {
	Symbol       string          `json:"symbol"`
	Lots         decimal.Decimal `json:"lots"`
	NetRebateUSD decimal.Decimal `json:"net_rebate_usd"`
	ClawbackUSD  decimal.Decimal `json:"clawback_usd"`
	SharePercent decimal.Decimal `json:"share_percent"`
	TradesCount  int             `json:"trades_count"`
	Href         string          `json:"href"`
}

type SuggestedPrompt struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Prompt string `json:"prompt"`
}

type ChatReply struct {
	ID         string      `json:"id"`
	Content    string      `json:"content"`
	CreatedAt  string      `json:"created_at"`
	Highlights []Highlight `json:"highlights,omitempty"`
	Table      *Table      `json:"table,omitempty"`
	FollowUps  []string    `json:"follow_ups,omitempty"`
}

type Highlight struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Tone  string `json:"tone"`
}

type Table struct {
	Title   string     `json:"title"`
	Columns []string   `json:"columns"`
	Rows    []TableRow `json:"rows"`
}

type TableRow struct {
	Cells []string `json:"cells"`
	Tone  string   `json:"tone,omitempty"`
}
