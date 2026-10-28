// Package contracts holds the Kafka message formats shared by producers and
// consumers. Both sides import these types, so a field rename breaks the build
// instead of silently zeroing fields on the consumer side.
package contracts

import (
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// TopicRebateEvents carries trades and clawbacks of every broker, keyed by
// tenant + account number. One topic (not one per type) keeps a clawback in
// the same partition as, and therefore after, the trade it reverses.
const TopicRebateEvents = "broker.rebate-events"

// RebateEventType discriminates RebateEvent.
type RebateEventType string

const (
	RebateEventTrade    RebateEventType = "TRADE"
	RebateEventClawback RebateEventType = "CLAWBACK"
)

// Currencies reported by brokers. Cent accounts report USC (100 USC = 1 USD).
const (
	CurrencyUSD = "USD"
	CurrencyUSC = "USC"
)

// RebateEvent is the message on TopicRebateEvents. Exactly one of Trade or
// Clawback is set, matching Type.
type RebateEvent struct {
	SchemaVersion int             `json:"schema_version"`
	Type          RebateEventType `json:"type"`
	TenantID      uuid.UUID       `json:"tenant_id"`
	Trade         *TradeClosed    `json:"trade,omitempty"`
	Clawback      *RebateClawback `json:"clawback,omitempty"`
}

// CurrentSchemaVersion is bumped on any incompatible change.
const CurrentSchemaVersion = 1

// TradeClosed is a closed trade the broker paid a rebate for.
type TradeClosed struct {
	// TenantUserID is nil when the trading account does not belong to a Zentrix
	// member yet; the tenant's F0 then keeps 100% (spec: unlinked trader).
	TenantUserID     *uuid.UUID      `json:"tenant_user_id,omitempty"`
	TradingAccountID uuid.UUID       `json:"trading_account_id"`
	AccountNumber    string          `json:"account_number"`
	Ticket           string          `json:"ticket"`
	Symbol           string          `json:"symbol"`
	Lots             decimal.Decimal `json:"lots"`
	OpenTime         *time.Time      `json:"open_time,omitempty"`
	CloseTime        time.Time       `json:"close_time"`
	RebateAmount     decimal.Decimal `json:"rebate_amount"`
	RebateCurrency   string          `json:"rebate_currency"`
}

// RebateClawback is a recall of (part of) the rebate of one earlier trade,
// reported on the broker's daily statement.
type RebateClawback struct {
	ClawbackID     string          `json:"clawback_id"`
	OriginalTicket string          `json:"original_ticket"`
	AccountNumber  string          `json:"account_number"`
	Amount         decimal.Decimal `json:"amount"` // positive amount recalled
	Currency       string          `json:"currency"`
	Reason         string          `json:"reason"`
	StatementDate  string          `json:"statement_date"` // YYYY-MM-DD
}

// Validate checks the invariants a consumer relies on.
func (e *RebateEvent) Validate() error {
	if e.SchemaVersion != CurrentSchemaVersion {
		return errors.New("unsupported rebate event schema_version")
	}
	if e.TenantID == uuid.Nil {
		return errors.New("tenant_id is required")
	}
	switch e.Type {
	case RebateEventTrade:
		if e.Trade == nil || e.Clawback != nil {
			return errors.New("TRADE event must carry only trade")
		}
		return e.Trade.validate()
	case RebateEventClawback:
		if e.Clawback == nil || e.Trade != nil {
			return errors.New("CLAWBACK event must carry only clawback")
		}
		return e.Clawback.validate()
	default:
		return errors.New("unknown rebate event type")
	}
}

func (t *TradeClosed) validate() error {
	switch {
	case t.TradingAccountID == uuid.Nil || strings.TrimSpace(t.AccountNumber) == "":
		return errors.New("trade: trading account is required")
	case strings.TrimSpace(t.Ticket) == "":
		return errors.New("trade: ticket is required")
	case t.CloseTime.IsZero():
		return errors.New("trade: close_time is required")
	case !t.Lots.IsPositive():
		return errors.New("trade: lots must be positive")
	case t.RebateAmount.IsNegative():
		return errors.New("trade: rebate_amount must not be negative (use a clawback)")
	case !validCurrency(t.RebateCurrency):
		return errors.New("trade: rebate_currency must be USD or USC")
	}
	return nil
}

func (c *RebateClawback) validate() error {
	switch {
	case strings.TrimSpace(c.ClawbackID) == "":
		return errors.New("clawback: clawback_id is required")
	case strings.TrimSpace(c.OriginalTicket) == "":
		return errors.New("clawback: original_ticket is required")
	case !c.Amount.IsPositive():
		return errors.New("clawback: amount must be positive")
	case !validCurrency(c.Currency):
		return errors.New("clawback: currency must be USD or USC")
	}
	return nil
}

func validCurrency(c string) bool { return c == CurrencyUSD || c == CurrencyUSC }

// PartitionKey keeps every event of one trading account in one partition.
func (e *RebateEvent) PartitionKey() string {
	account := ""
	switch {
	case e.Trade != nil:
		account = e.Trade.AccountNumber
	case e.Clawback != nil:
		account = e.Clawback.AccountNumber
	}
	return e.TenantID.String() + ":" + account
}
