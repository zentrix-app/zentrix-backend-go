package dto

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

// CreateSettlementRequest settles everything a broker owes up to and including cutoff_date (UTC), or until now when it is left out.
type CreateSettlementRequest struct {
	TenantID   string `json:"tenant_id" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`
	CutoffDate string `json:"cutoff_date,omitempty" example:"2026-10-31"`
	Note       string `json:"note" example:"October"`
}

// SettlementPaymentRequest is one bank transfer from the broker.
type SettlementPaymentRequest struct {
	AmountUsd string `json:"amount_usd" example:"12500.50"`
	Reference string `json:"reference" example:"FT26300123456"`
	Note      string `json:"note" example:"First half"`
	PaidAt    string `json:"paid_at" example:"2026-11-03T08:00:00Z"`
	// AllowOverpaid confirms an amount above the outstanding one; the excess is credit for the next settlement.
	AllowOverpaid bool `json:"allow_overpaid" example:"false"`
}

// MemberLedgerRow is one wallet movement as its member sees it.
type MemberLedgerRow struct {
	ID              uuid.UUID       `json:"id"`
	Type            string          `json:"type"`
	Amount          decimal.Decimal `json:"amount"` // always positive
	AvailableBefore decimal.Decimal `json:"available_before"`
	AvailableAfter  decimal.Decimal `json:"available_after"`
	PendingBefore   decimal.Decimal `json:"pending_before"`
	PendingAfter    decimal.Decimal `json:"pending_after"`
	HeldBefore      decimal.Decimal `json:"held_before"`
	HeldAfter       decimal.Decimal `json:"held_after"`
	ReferenceType   string          `json:"reference_type"`
	Ref             string          `json:"ref"`
	Reason          string          `json:"reason"`
	CreatedAt       time.Time       `json:"created_at"`
}

func NewMemberLedgerRow(e entity.LedgerEntry) MemberLedgerRow {
	return MemberLedgerRow{
		ID: e.ID, Type: e.Type, Amount: e.Amount, AvailableBefore: e.AvailableBefore, AvailableAfter: e.AvailableAfter,
		PendingBefore: e.PendingBefore, PendingAfter: e.PendingAfter, HeldBefore: e.HeldBefore, HeldAfter: e.HeldAfter,
		ReferenceType: e.ReferenceType, Ref: e.Ref, Reason: e.Reason, CreatedAt: e.CreatedAt,
	}
}
