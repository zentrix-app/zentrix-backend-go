// Package brokerv1 is the inbound broker data contract v1
// (docs/business/broker-data-contract.md). broker-svc consumes it and the
// broker simulator (tools/broker-sim) produces it, so both share one definition.
package brokerv1

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
)

// Brokers deliver the contract two ways:
//   - push: webhook events (CLIENT_UPSERT, ACCOUNT_UPSERT, TRADE_CLOSED), near real time;
//   - daily statement: pulled by Zentrix or uploaded by an admin. It repeats
//     the day's trades (filling any webhook gap) and is the only channel for
//     clawbacks, which the broker settles per order on each statement.
//
// The F0/F1/F2 tree is never set by the broker; partner status is a hint only.

const SchemaVersion = "1.0"

// Event types of a webhook.
const (
	EventClientUpsert  = "CLIENT_UPSERT"
	EventAccountUpsert = "ACCOUNT_UPSERT"
	EventTradeClosed   = "TRADE_CLOSED"
)

const (
	PlatformMT4 = "MT4"
	PlatformMT5 = "MT5"

	AccountTypeStandard = "STANDARD"
	AccountTypeCent     = "CENT"

	AccountStatusActive   = "ACTIVE"
	AccountStatusArchived = "ARCHIVED"
)

// Limits keep one request from monopolising the service.
const (
	MaxWebhookEvents  = 1000
	MaxStatementLines = 200000
)

var clawbackReasons = map[string]bool{"SCALPING": true, "FRAUD": true, "CHARGEBACK": true, "OTHER": true}

// ClientUpsert reports who a client is on the broker side.
type ClientUpsert struct {
	ClientID    string `json:"client_id"`
	IsPartner   bool   `json:"is_partner"`
	PartnerCode string `json:"partner_code,omitempty"`
}

// AccountUpsert reports that a trading account belongs to a client.
type AccountUpsert struct {
	ClientID      string     `json:"client_id"`
	AccountNumber string     `json:"account_number"`
	Platform      string     `json:"platform"`
	AccountType   string     `json:"account_type"`
	Currency      string     `json:"currency"`
	Status        string     `json:"status"`
	OpenedAt      *time.Time `json:"opened_at,omitempty"`
}

// TradeLine is a closed trade with the rebate the broker pays for it.
type TradeLine struct {
	Ticket         string          `json:"ticket"`
	AccountNumber  string          `json:"account_number"`
	Symbol         string          `json:"symbol"`
	Lots           decimal.Decimal `json:"lots"`
	OpenTime       *time.Time      `json:"open_time,omitempty"`
	CloseTime      time.Time       `json:"close_time"`
	RebateAmount   decimal.Decimal `json:"rebate_amount"`
	RebateCurrency string          `json:"rebate_currency"`
}

// ClawbackLine recalls (part of) the rebate of one earlier trade.
type ClawbackLine struct {
	// ClawbackID is optional; without it the line is identified by statement
	// date + original ticket (one recall per order per statement).
	ClawbackID     string          `json:"clawback_id,omitempty"`
	OriginalTicket string          `json:"original_ticket"`
	AccountNumber  string          `json:"account_number"`
	Amount         decimal.Decimal `json:"amount"`
	Currency       string          `json:"currency"`
	Reason         string          `json:"reason"`
}

// WebhookEnvelope is the body of POST /webhooks/:broker.
type WebhookEnvelope struct {
	SchemaVersion string         `json:"schema_version"`
	Events        []WebhookEvent `json:"events"`
}

// WebhookEvent wraps one typed payload.
type WebhookEvent struct {
	EventID    string          `json:"event_id"`
	EventType  string          `json:"event_type"`
	OccurredAt time.Time       `json:"occurred_at"`
	Data       json.RawMessage `json:"data"`
}

// Statement is the broker's daily statement.
type Statement struct {
	SchemaVersion string          `json:"schema_version"`
	StatementDate string          `json:"statement_date"` // YYYY-MM-DD
	Clients       []ClientUpsert  `json:"clients"`
	Accounts      []AccountUpsert `json:"accounts"`
	Trades        []TradeLine     `json:"trades"`
	Clawbacks     []ClawbackLine  `json:"clawbacks"`
	Totals        StatementTotals `json:"totals"`
}

// StatementTotals let Zentrix detect a truncated or altered statement. Amounts
// are in USD (USC lines divided by 100).
type StatementTotals struct {
	TradeCount       int             `json:"trade_count"`
	ClawbackCount    int             `json:"clawback_count"`
	RebateTotalUsd   decimal.Decimal `json:"rebate_total_usd"`
	ClawbackTotalUsd decimal.Decimal `json:"clawback_total_usd"`
}

// --- validation ---

func (c ClientUpsert) Validate() error {
	if strings.TrimSpace(c.ClientID) == "" {
		return errors.New("client_id is required")
	}
	return nil
}

func (a AccountUpsert) Validate() error {
	switch {
	case strings.TrimSpace(a.ClientID) == "":
		return errors.New("client_id is required")
	case strings.TrimSpace(a.AccountNumber) == "":
		return errors.New("account_number is required")
	case a.Platform != PlatformMT4 && a.Platform != PlatformMT5:
		return errors.New("platform must be MT4 or MT5")
	case a.Status != AccountStatusActive && a.Status != AccountStatusArchived:
		return errors.New("status must be ACTIVE or ARCHIVED")
	}
	return checkTypeCurrency(a.AccountType, a.Currency)
}

// checkTypeCurrency enforces CENT <=> USC and STANDARD <=> USD.
func checkTypeCurrency(accountType, currency string) error {
	switch {
	case accountType == AccountTypeStandard && currency == contracts.CurrencyUSD,
		accountType == AccountTypeCent && currency == contracts.CurrencyUSC:
		return nil
	case accountType != AccountTypeStandard && accountType != AccountTypeCent:
		return errors.New("account_type must be STANDARD or CENT")
	default:
		return errors.New("currency must be USD for STANDARD and USC for CENT accounts")
	}
}

// AccountTypeFor derives the account type from the rebate currency.
func AccountTypeFor(currency string) string {
	if currency == contracts.CurrencyUSC {
		return AccountTypeCent
	}
	return AccountTypeStandard
}

func (t TradeLine) Validate() error {
	switch {
	case strings.TrimSpace(t.Ticket) == "":
		return errors.New("ticket is required")
	case strings.TrimSpace(t.AccountNumber) == "":
		return errors.New("account_number is required")
	case strings.TrimSpace(t.Symbol) == "":
		return errors.New("symbol is required")
	case !t.Lots.IsPositive() || t.Lots.Exponent() < -2:
		return errors.New("lots must be positive with at most 2 decimals")
	case t.CloseTime.IsZero():
		// Never default to "now": the close time decides the % and the link check.
		return errors.New("close_time is required")
	case t.RebateAmount.IsNegative():
		return errors.New("rebate_amount must not be negative (clawbacks come on the statement)")
	case t.RebateAmount.Exponent() < -6:
		return errors.New("rebate_amount has more than 6 decimals")
	case t.RebateCurrency != contracts.CurrencyUSD && t.RebateCurrency != contracts.CurrencyUSC:
		return errors.New("rebate_currency must be USD or USC")
	}
	return nil
}

func (c ClawbackLine) Validate() error {
	switch {
	case strings.TrimSpace(c.OriginalTicket) == "":
		return errors.New("original_ticket is required")
	case strings.TrimSpace(c.AccountNumber) == "":
		return errors.New("account_number is required")
	case !c.Amount.IsPositive():
		return errors.New("amount must be positive")
	case c.Amount.Exponent() < -6:
		return errors.New("amount has more than 6 decimals")
	case c.Currency != contracts.CurrencyUSD && c.Currency != contracts.CurrencyUSC:
		return errors.New("currency must be USD or USC")
	case !clawbackReasons[c.Reason]:
		return errors.New("reason must be SCALPING, FRAUD, CHARGEBACK or OTHER")
	}
	return nil
}

// ID returns the clawback's idempotency key.
func (c ClawbackLine) ID(statementDate string) string {
	if c.ClawbackID != "" {
		return c.ClawbackID
	}
	return "CB-" + statementDate + "-" + c.OriginalTicket
}

// ToUsd converts a broker amount to USD (100 USC = 1 USD).
func ToUsd(amount decimal.Decimal, currency string) decimal.Decimal {
	if currency == contracts.CurrencyUSC {
		return amount.Div(decimal.NewFromInt(100))
	}
	return amount
}

// ValidateHeader checks the statement envelope and that its totals match its
// lines. A mismatch means the file is truncated or altered, so nothing in it
// is processed.
func (s *Statement) ValidateHeader() error {
	if s.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported schema_version %q", s.SchemaVersion)
	}
	if _, err := time.Parse(time.DateOnly, s.StatementDate); err != nil {
		return errors.New("statement_date must be YYYY-MM-DD")
	}
	lines := len(s.Clients) + len(s.Accounts) + len(s.Trades) + len(s.Clawbacks)
	if lines > MaxStatementLines {
		return fmt.Errorf("statement has %d lines, limit is %d", lines, MaxStatementLines)
	}

	rebate, clawback := decimal.Zero, decimal.Zero
	for _, t := range s.Trades {
		rebate = rebate.Add(ToUsd(t.RebateAmount, t.RebateCurrency))
	}
	for _, c := range s.Clawbacks {
		clawback = clawback.Add(ToUsd(c.Amount, c.Currency))
	}
	switch {
	case s.Totals.TradeCount != len(s.Trades):
		return fmt.Errorf("totals.trade_count is %d but the statement has %d trades", s.Totals.TradeCount, len(s.Trades))
	case s.Totals.ClawbackCount != len(s.Clawbacks):
		return fmt.Errorf("totals.clawback_count is %d but the statement has %d clawbacks", s.Totals.ClawbackCount, len(s.Clawbacks))
	case !s.Totals.RebateTotalUsd.Equal(rebate):
		return fmt.Errorf("totals.rebate_total_usd is %s but the trades add up to %s", s.Totals.RebateTotalUsd, rebate)
	case !s.Totals.ClawbackTotalUsd.Equal(clawback):
		return fmt.Errorf("totals.clawback_total_usd is %s but the clawbacks add up to %s", s.Totals.ClawbackTotalUsd, clawback)
	}
	return nil
}
