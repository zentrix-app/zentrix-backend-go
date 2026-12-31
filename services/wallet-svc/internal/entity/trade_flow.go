package entity

import (
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Kinds of trades that paid a member, as he sees them.
const (
	FlowDownline = "downline"  // an F2's trade under an F1
	FlowAgentOwn = "agent_own" // for an F0: an F1's own trade
	FlowOwn      = "own"       // the viewer's own trade
	FlowUnsplit  = "unsplit"   // for an F0: he kept 100%, the trader was not linked or had no R1 above him
)

// TradeFlow is where the rebate of one set of trades went, net of clawbacks: Total = Master + Agent + Trader and
// Branch = Agent + Trader.
type TradeFlow struct {
	Trades int             `json:"trades"`
	Lots   decimal.Decimal `json:"lots"`
	Total  decimal.Decimal `json:"total"`
	// Master is the F0's share. It is only ever the viewer's own; nil when he was the F0 of none of these trades.
	Master *decimal.Decimal `json:"master,omitempty"`
	Branch decimal.Decimal  `json:"branch"`
	Agent  decimal.Decimal  `json:"agent"`
	Trader decimal.Decimal  `json:"trader"`
	Mine   decimal.Decimal  `json:"mine"`
}

func (f *TradeFlow) Add(o TradeFlow) {
	f.Trades += o.Trades
	f.Lots, f.Total = f.Lots.Add(o.Lots), f.Total.Add(o.Total)
	f.Branch, f.Agent, f.Trader = f.Branch.Add(o.Branch), f.Agent.Add(o.Agent), f.Trader.Add(o.Trader)
	f.Mine = f.Mine.Add(o.Mine)
	if o.Master != nil {
		master := *o.Master
		if f.Master != nil {
			master = master.Add(*f.Master)
		}
		f.Master = &master
	}
}

// PaidFlow is a TradeFlow of trades that paid the viewer, of one kind.
type PaidFlow struct {
	TradeFlow
	Kind string
	// AgentID is the F1 the trades were made under and OwnerID who made them; both nil when not grouped by member.
	AgentID *uuid.UUID
	OwnerID *uuid.UUID
	// Earned is the viewer's share before clawbacks, Held the part of Mine that waits for the broker's payment.
	Earned decimal.Decimal
	Held   decimal.Decimal
}
