package dto

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

// States of a member's share of a trade.
const (
	ShareHeld     = "held"
	ShareReleased = "released"
	ShareRecalled = "recalled" // taken back whole
	ShareNone     = "none"
)

// Reasons why a trade paid the viewer nothing.
const (
	ZeroNoDealR1      = "no_deal_r1"
	ZeroRate          = "zero_rate"
	ZeroNotLinked     = "not_linked"
	ZeroEarlierUpline = "earlier_upline"
	ZeroWaiting       = "waiting"   // the broker has not given the trader a place in the tree yet
	ZeroNoRebate      = "no_rebate" // all an F2 is told about rates; also a trade the broker paid nothing for
)

// TradeMineDTO is the viewer's own share. On a CLAWBACK row amount is negative and recalled 0.
type TradeMineDTO struct {
	Amount     decimal.Decimal `json:"amount"`
	Recalled   decimal.Decimal `json:"recalled"`
	Net        decimal.Decimal `json:"net"`
	State      string          `json:"state" enums:"held,released,recalled,none"`
	ZeroReason *string         `json:"zeroReason" enums:"no_deal_r1,no_deal_r2,zero_rate,not_linked,earlier_upline,waiting,no_rebate"`
}

type TradeDetailMineDTO struct {
	TradeMineDTO
	ReleasedAt *time.Time `json:"releasedAt"` // null while held
}

// TradeSplitDTO is how a trade was split, before clawbacks and at the rates of its close time. An F2 never gets it.
type TradeSplitDTO struct {
	Total  decimal.Decimal  `json:"total"`
	R1     *decimal.Decimal `json:"r1"` // of the total
	Branch decimal.Decimal  `json:"branch"`
	R2     *decimal.Decimal `json:"r2"` // of the branch
	Agent  decimal.Decimal  `json:"agent"`
	Trader decimal.Decimal  `json:"trader"`
	Master *decimal.Decimal `json:"master,omitempty"` // only for the F0
}

// TradeViewDTO is a trade as its viewer sees it: in the role in which it paid him, else in his current one.
type TradeViewDTO struct {
	ViewerRole string           `json:"viewerRole" enums:"F0,F1,F2"`
	Split      *TradeSplitDTO   `json:"split,omitempty"`
	PerLot     *decimal.Decimal `json:"perLot"` // only for an F2
}

type TradeRecipientDTO struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	ShortName    string          `json:"shortName"`
	Initials     string          `json:"initials"`
	AvatarTone   int             `json:"avatarTone"`
	Level        string          `json:"level"`
	Role         string          `json:"role"` // "self", "agent", "trader"
	SharePercent decimal.Decimal `json:"sharePercent"`
	Original     decimal.Decimal `json:"original"`
	Clawback     decimal.Decimal `json:"clawback"`
}

// TradeClawbackDTO sums every recall of the trade; Reference, Reason and At are those of the latest one.
type TradeClawbackDTO struct {
	RatePercent decimal.Decimal `json:"ratePercent"`
	Amount      decimal.Decimal `json:"amount"`
	Reference   string          `json:"reference"`
	Reason      string          `json:"reason"` // broker's code, "" for a recall from before it was stored
	At          time.Time       `json:"at"`     // when Zentrix recorded it
}

// SplitRatesDTO omits a rate that was not used for the trade.
type SplitRatesDTO struct {
	R1 *decimal.Decimal `json:"r1,omitempty"`
	R2 *decimal.Decimal `json:"r2,omitempty"`
}

type TradeDetailResponse struct {
	TradeViewDTO
	Mine                 TradeDetailMineDTO  `json:"mine"`
	Scope                string              `json:"scope"` // "exchange", "branch", "own"
	Ticket               string              `json:"ticket"`
	Symbol               string              `json:"symbol"`
	Volume               decimal.Decimal     `json:"volume"`
	MT5Account           string              `json:"mt5Account"`
	Broker               string              `json:"broker"`
	Currency             string              `json:"currency"`
	Status               string              `json:"status"` // "settled", "partialClawback", "fullClawback"
	ClosedAt             time.Time           `json:"closedAt"`
	StatementAt          time.Time           `json:"statementAt"` // when Zentrix recorded the trade
	Commission           *decimal.Decimal    `json:"commission,omitempty"`
	SplitRates           *SplitRatesDTO      `json:"splitRates,omitempty"`
	BranchAmount         *decimal.Decimal    `json:"branchAmount,omitempty"`
	TraderRate           *decimal.Decimal    `json:"traderRate,omitempty"`
	Rebate               *decimal.Decimal    `json:"rebate,omitempty"`
	RebateClawback       *decimal.Decimal    `json:"rebateClawback,omitempty"`
	BalanceAfterClawback *decimal.Decimal    `json:"balanceAfterClawback,omitempty"`
	Recipients           []TradeRecipientDTO `json:"recipients,omitempty"`
	Clawback             *TradeClawbackDTO   `json:"clawback"`
}

type TradeListQuery struct {
	Page     int
	PageSize int
	Limit    int
	Offset   int
	HasPage  bool
	Type     string
	Status   string
	Symbol   string
	Search   string
	TraderID *uuid.UUID
	AgentID  *uuid.UUID
	Account  string
	From     *time.Time
	To       *time.Time
}

type TradeListItem struct {
	TradeViewDTO
	Mine                 TradeMineDTO    `json:"mine"`
	Ticket               string          `json:"ticket"`
	Symbol               string          `json:"symbol"`
	Lots                 decimal.Decimal `json:"lots"`
	Type                 string          `json:"type"`
	RebateUSD            decimal.Decimal `json:"rebateUsd"`
	Status               string          `json:"status"`
	CloseTime            time.Time       `json:"closeTime"`
	TradingAccountNumber string          `json:"tradingAccountNumber"`
	TenantUserID         *uuid.UUID      `json:"tenant_user_id,omitempty"`
}

type EarningsMineDTO struct {
	Earned   decimal.Decimal `json:"earned"`
	Recalled decimal.Decimal `json:"recalled"`
	Net      decimal.Decimal `json:"net"` // earned - recalled = held + released
	Held     decimal.Decimal `json:"held"`
	Released decimal.Decimal `json:"released"`
}

type EarningsGroupDTO struct {
	Kind string `json:"kind" enums:"downline,agent_own,own,unsplit"`
	entity.TradeFlow
}

// EarningsSummaryResponse covers only trades that paid the viewer, net of clawbacks. An F2 gets perLot instead of sum and groups.
type EarningsSummaryResponse struct {
	Role   string             `json:"role" enums:"F0,F1,F2"`
	Days   int                `json:"days"` // 0 = all time
	Mine   EarningsMineDTO    `json:"mine"`
	Trades int                `json:"trades"`
	Lots   decimal.Decimal    `json:"lots"`
	PerLot *decimal.Decimal   `json:"perLot"`
	Sum    *entity.TradeFlow  `json:"sum,omitempty"`
	Groups []EarningsGroupDTO `json:"groups,omitzero"`
}

type ExchangeMetricItem struct {
	Name     string          `json:"name,omitempty"`
	Exchange string          `json:"exchange,omitempty"`
	Value    decimal.Decimal `json:"value,omitempty"`
	Volume   decimal.Decimal `json:"volume,omitempty"`
	Fill     string          `json:"fill"`
}

type OverviewMetricsDTO struct {
	// TotalVolume and ActualProfit (commission earned minus clawbacks, held money included) cover the last 30 days; the
	// change percentages compare them with the 30 days before and are omitted without a base.
	TotalVolume           decimal.Decimal  `json:"totalVolume"`
	TotalVolumeChangePct  *decimal.Decimal `json:"totalVolumeChangePercent,omitempty"`
	ActualProfit          decimal.Decimal  `json:"actualProfit"`
	ActualProfitChangePct *decimal.Decimal `json:"actualProfitChangePercent,omitempty"`
	AccumulatedCommission decimal.Decimal  `json:"accumulatedCommissionF0"`
	F1MembersCount        int              `json:"f1MembersCount"`
	F2MembersCount        int              `json:"f2MembersCount"`
	AvailableBalance      decimal.Decimal  `json:"availableBalance"`
}

type CommissionPointDTO struct {
	Date          string          `json:"date"`
	Weekday       string          `json:"weekday"`
	Value         decimal.Decimal `json:"value"`
	PreviousDate  string          `json:"previousDate"`
	PreviousValue decimal.Decimal `json:"previousValue"`
	IsToday       bool            `json:"isToday,omitempty"`
}

type CommissionSummaryDTO struct {
	Total     decimal.Decimal      `json:"total"`
	Currency  string               `json:"currency"`
	ChangePct *decimal.Decimal     `json:"changePct,omitempty"`
	Today     decimal.Decimal      `json:"today"`
	AvgPerDay decimal.Decimal      `json:"avgPerDay"`
	Points    []CommissionPointDTO `json:"points"`
	ChartMax  *decimal.Decimal     `json:"chartMax,omitempty"`
}

type TopAgentDTO struct {
	ID         string           `json:"id"`
	Name       string           `json:"name"`
	Initials   string           `json:"initials"`
	Tone       int              `json:"tone"`
	R1Rate     *decimal.Decimal `json:"r1Rate,omitempty"` // omitted without a deal
	Lots       decimal.Decimal  `json:"lots"`
	KeepAmount decimal.Decimal  `json:"keepAmount"`
}

type TopTraderDTO struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Initials     string          `json:"initials"`
	Tone         int             `json:"tone"`
	Lots         decimal.Decimal `json:"lots"`
	TraderAmount decimal.Decimal `json:"traderAmount"`
	KeepAmount   decimal.Decimal `json:"keepAmount"`
	IsNew        bool            `json:"isNew,omitempty"`
}

type SplitPartDTO struct {
	Amount decimal.Decimal `json:"amount"`
	Pct    decimal.Decimal `json:"pct"`
	Count  int             `json:"count,omitempty"`
}

// CommissionSplitDTO splits the trades that paid the viewer, except his own ones: those are in OwnAmount.
type CommissionSplitDTO struct {
	Total        decimal.Decimal  `json:"total"`
	Currency     string           `json:"currency"`
	SampleTicket string           `json:"sampleTicket,omitempty"`
	R2Rate       *decimal.Decimal `json:"r2Rate,omitempty"` // omitted without a deal
	OwnAmount    decimal.Decimal  `json:"ownAmount"`
	You          SplitPartDTO     `json:"you"`
	F1           *SplitPartDTO    `json:"f1,omitempty"`
	F2           *SplitPartDTO    `json:"f2,omitempty"`
	Traders      *SplitPartDTO    `json:"traders,omitempty"`
}

type ActionItemDTO struct {
	ID                    string           `json:"id"`
	Kind                  string           `json:"kind"`
	Count                 int              `json:"count,omitempty"`
	KeepPct               *decimal.Decimal `json:"keepPct,omitempty"`
	Amount                *decimal.Decimal `json:"amount,omitempty"`
	Currency              string           `json:"currency,omitempty"`
	Ticket                string           `json:"ticket,omitempty"`
	Asset                 string           `json:"asset,omitempty"`
	Confirmations         int              `json:"confirmations,omitempty"`
	RequiredConfirmations int              `json:"requiredConfirmations,omitempty"`
}

// NetworkReportDTO covers the last 30 days of the whole tenant. Only an F0 viewer gets it.
type NetworkReportDTO struct {
	// Traders counts active F2s, linked or not; ActiveTraders are those with a trade closed in the period.
	Traders       int `json:"traders"`
	ActiveTraders int `json:"activeTraders"`
	// ClawbackAmount is the gross rebate the broker recalled in the period, whenever the trade closed; never negative.
	ClawbackAmount decimal.Decimal `json:"clawbackAmount"`
}

type OverviewAnalyticsResponse struct {
	Metrics          OverviewMetricsDTO    `json:"metrics"`
	Network          *NetworkReportDTO     `json:"network,omitempty"`
	ProfitByExchange []ExchangeMetricItem  `json:"profitByExchange"`
	VolumeByExchange []ExchangeMetricItem  `json:"volumeByExchange"`
	Commission       *CommissionSummaryDTO `json:"commission,omitempty"`
	TopAgents        []TopAgentDTO         `json:"topAgents,omitempty"`
	TopTraders       []TopTraderDTO        `json:"topTraders,omitempty"`
	Split            *CommissionSplitDTO   `json:"split,omitempty"`
	Actions          []ActionItemDTO       `json:"actions,omitempty"`
}

// Initials are the first letters of the first and last word of a name.
func Initials(fullName string) string {
	parts := strings.Fields(fullName)
	switch len(parts) {
	case 0:
		return "MB"
	case 1:
		return strings.ToUpper(firstRune(parts[0]))
	}
	return strings.ToUpper(firstRune(parts[0]) + firstRune(parts[len(parts)-1]))
}

// firstRune keeps letters such as "Đ" whole, which a byte slice would cut in half.
func firstRune(s string) string {
	r, _ := utf8.DecodeRuneInString(s)
	return string(r)
}
