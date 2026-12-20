package dto

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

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

type TradeClawbackDTO struct {
	RatePercent decimal.Decimal `json:"ratePercent"`
	Amount      decimal.Decimal `json:"amount"`
	Reason      string          `json:"reason"`
	Reference   string          `json:"reference"`
	At          time.Time       `json:"at"`
}

type SplitRatesDTO struct {
	R1 decimal.Decimal `json:"r1"`
	R2 decimal.Decimal `json:"r2"`
}

type TradeDetailResponse struct {
	Scope                string              `json:"scope"` // "exchange", "branch", "own"
	Ticket               string              `json:"ticket"`
	Symbol               string              `json:"symbol"`
	Volume               decimal.Decimal     `json:"volume"`
	MT5Account           string              `json:"mt5Account"`
	Broker               string              `json:"broker"`
	BrokerURL            string              `json:"brokerUrl"`
	Currency             string              `json:"currency"`
	Status               string              `json:"status"` // "settled", "partialClawback", "fullClawback"
	ClosedAt             time.Time           `json:"closedAt"`
	StatementAt          time.Time           `json:"statementAt"`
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
	From     *time.Time
	To       *time.Time
}

type TradeListItem struct {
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

type ExchangeMetricItem struct {
	Name     string          `json:"name,omitempty"`
	Exchange string          `json:"exchange,omitempty"`
	Value    decimal.Decimal `json:"value,omitempty"`
	Volume   decimal.Decimal `json:"volume,omitempty"`
	Fill     string          `json:"fill"`
}

type OverviewMetricsDTO struct {
	TotalVolume           decimal.Decimal `json:"totalVolume"`
	TotalVolumeChangePct  decimal.Decimal `json:"totalVolumeChangePercent"`
	ActualProfit          decimal.Decimal `json:"actualProfit"`
	ActualProfitChangePct decimal.Decimal `json:"actualProfitChangePercent"`
	AccumulatedCommission decimal.Decimal `json:"accumulatedCommissionF0"`
	F1MembersCount        int             `json:"f1MembersCount"`
	F2MembersCount        int             `json:"f2MembersCount"`
	AvailableBalance      decimal.Decimal `json:"availableBalance"`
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
	ChangePct decimal.Decimal      `json:"changePct"`
	Today     decimal.Decimal      `json:"today"`
	AvgPerDay decimal.Decimal      `json:"avgPerDay"`
	Points    []CommissionPointDTO `json:"points"`
	ChartMax  *decimal.Decimal     `json:"chartMax,omitempty"`
}

type TopAgentDTO struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Initials   string          `json:"initials"`
	Tone       int             `json:"tone"`
	R1Rate     decimal.Decimal `json:"r1Rate"`
	Lots       decimal.Decimal `json:"lots"`
	KeepAmount decimal.Decimal `json:"keepAmount"`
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

type CommissionSplitDTO struct {
	Total        decimal.Decimal `json:"total"`
	Currency     string          `json:"currency"`
	SampleTicket string          `json:"sampleTicket"`
	R2Rate       decimal.Decimal `json:"r2Rate,omitempty"`
	You          SplitPartDTO    `json:"you"`
	F1           *SplitPartDTO   `json:"f1,omitempty"`
	F2           *SplitPartDTO   `json:"f2,omitempty"`
	Traders      *SplitPartDTO   `json:"traders,omitempty"`
}

type ActionItemDTO struct {
	ID                    string           `json:"id"`
	Kind                  string           `json:"kind"`
	Count                 int              `json:"count,omitempty"`
	KeepPct               decimal.Decimal  `json:"keepPct,omitempty"`
	Amount                *decimal.Decimal `json:"amount,omitempty"`
	Currency              string           `json:"currency,omitempty"`
	Ticket                string           `json:"ticket,omitempty"`
	Reason                string           `json:"reason,omitempty"`
	Asset                 string           `json:"asset,omitempty"`
	Confirmations         int              `json:"confirmations,omitempty"`
	RequiredConfirmations int              `json:"requiredConfirmations,omitempty"`
	Code                  string           `json:"code,omitempty"`
	LinkedThisMonth       int              `json:"linkedThisMonth,omitempty"`
}

type OverviewAnalyticsResponse struct {
	Metrics          OverviewMetricsDTO    `json:"metrics"`
	ProfitByExchange []ExchangeMetricItem  `json:"profitByExchange"`
	VolumeByExchange []ExchangeMetricItem  `json:"volumeByExchange"`
	Commission       *CommissionSummaryDTO `json:"commission,omitempty"`
	TopAgents        []TopAgentDTO         `json:"topAgents,omitempty"`
	TopTraders       []TopTraderDTO        `json:"topTraders,omitempty"`
	Split            *CommissionSplitDTO   `json:"split,omitempty"`
	Actions          []ActionItemDTO       `json:"actions,omitempty"`
}
