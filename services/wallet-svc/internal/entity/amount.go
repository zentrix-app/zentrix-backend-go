package entity

import (
	"github.com/shopspring/decimal"
)

// Amount represents monetary values with arbitrary precision, backed by shopspring/decimal.
// It directly supports PostgreSQL NUMERIC(20,6) and allows negative values (e.g. for clawbacks).
type Amount = decimal.Decimal

var (
	// ZeroAmount represents 0.000000
	ZeroAmount = decimal.Zero
	// Hundred represents 100 for percentage calculations
	Hundred = decimal.NewFromInt(100)
)

// Truncate6 truncates a decimal to exactly 6 decimal places (round down / floor).
func Truncate6(d decimal.Decimal) decimal.Decimal {
	return d.Truncate(6)
}
