package entity

import (
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

const (
	SettlementStatusOpen     = "OPEN"
	SettlementStatusReleased = "RELEASED"
)

// Settlement is what one broker owes for the transactions it covers; the amounts are live sums.
type Settlement struct {
	ID             uuid.UUID           `json:"id"`
	TenantID       uuid.UUID           `json:"tenant_id"`
	TenantCode     string              `json:"tenant_code"`
	Cutoff         time.Time           `json:"cutoff"`
	Status         string              `json:"status"`
	Source         string              `json:"source"`
	ExpectedUsd    decimal.Decimal     `json:"expected_usd"`
	PaidUsd        decimal.Decimal     `json:"paid_usd"`
	CarriedUsd     decimal.Decimal     `json:"carried_usd"` // credit from earlier settlements the broker overpaid
	OutstandingUsd decimal.Decimal     `json:"outstanding_usd"`
	TradeCount     int64               `json:"trade_count"`
	ClawbackCount  int64               `json:"clawback_count"`
	Note           string              `json:"note"`
	CreatedAt      time.Time           `json:"created_at"`
	ReleasedAt     *time.Time          `json:"released_at"`
	Payments       []SettlementPayment `json:"payments"`
}

// SettlementPayment is money received from the broker: typed in by an admin, or a part of a transfer read from the chain.
type SettlementPayment struct {
	ID        uuid.UUID       `json:"id"`
	AmountUsd decimal.Decimal `json:"amount_usd"`
	Reference string          `json:"reference"`
	Note      string          `json:"note"`
	PaidAt    time.Time       `json:"paid_at"`
	CreatedAt time.Time       `json:"created_at"`
	// DepositID is set when the payment comes from the chain.
	DepositID *uuid.UUID `json:"deposit_id"`
}

// SettlementPaymentPlaces is the smallest unit an admin can type in: a cent.
const SettlementPaymentPlaces int32 = 2

// Covered is what the broker's payments and credit add up to.
func (s *Settlement) Covered() decimal.Decimal { return s.PaidUsd.Add(s.CarriedUsd) }

// PaidOnChain tells whether the server itself read every payment.
func (s *Settlement) PaidOnChain() bool {
	return !slices.ContainsFunc(s.Payments, func(p SettlementPayment) bool { return p.DepositID == nil })
}

// Outstanding is what is left to pay, rounded up to a cent: rebates have six decimals, a bank transfer has two.
func (s *Settlement) Outstanding() decimal.Decimal {
	return decimal.Max(decimal.Zero, s.ExpectedUsd.Sub(s.Covered())).RoundUp(SettlementPaymentPlaces)
}
