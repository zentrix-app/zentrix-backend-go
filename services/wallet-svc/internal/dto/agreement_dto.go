package dto

import (
	"time"

	"github.com/shopspring/decimal"
)

// What a rate is a share of.
const (
	RateOfTotal  = "total"  // the broker's payment
	RateOfBranch = "branch" // what the F1's branch receives
)

// MyRate is one deal the member is part of.
type MyRate struct {
	Rate  decimal.Decimal `json:"rate" swaggertype:"string" example:"70"`
	Of    string          `json:"of" enums:"total,branch" example:"total"`
	Since time.Time       `json:"since"`
}

// MyRatesResponse is what a member may know about his own rates. An F2 never gets a rate, only Earns and RecentPerLot.
type MyRatesResponse struct {
	Role     string  `json:"role" example:"F1"`
	Received *MyRate `json:"received"` // F1: his R1, null without a deal
	Given    *MyRate `json:"given"`    // F1: his R2, null without a deal
	Earns    bool    `json:"earns"`    // false when the current deals pay him nothing
	// RecentPerLot is an F2's net rebate per lot over the last 30 days, null without trades.
	RecentPerLot *decimal.Decimal `json:"recentPerLot" swaggertype:"string" example:"33.6"`
}

// SetR1Request represents agreement rate from F0 to F1.
type SetR1Request struct {
	TenantID       string `json:"tenant_id" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`
	F0TenantUserID string `json:"f0_tenant_user_id" example:"f0-uuid"`
	F1TenantUserID string `json:"f1_tenant_user_id" example:"f1-uuid"`
	Rate           string `json:"rate" example:"70.00"`
}

// SetR2Request represents agreement rate from F1 to F2.
type SetR2Request struct {
	TenantID       string `json:"tenant_id" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`
	F1TenantUserID string `json:"f1_tenant_user_id" example:"f1-uuid"`
	Rate           string `json:"rate" example:"40.00"`
}
