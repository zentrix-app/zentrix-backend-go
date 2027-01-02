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

// ReleaseSettlementRequest may be empty.
type ReleaseSettlementRequest struct {
	// OverrideReason is needed when a statement of the settlement's days differs from the recorded trades.
	OverrideReason string `json:"override_reason" example:"Broker confirmed the two missing trades by email"`
}

// SettlementRuleRequest sets how a broker is settled.
type SettlementRuleRequest struct {
	Mode string `json:"mode" enums:"MANUAL,DAILY,WEEKLY,MONTHLY,REALTIME" example:"REALTIME"`
}

type SettlementRuleResponse struct {
	TenantID uuid.UUID `json:"tenant_id"`
	Mode     string    `json:"mode" enums:"MANUAL,DAILY,WEEKLY,MONTHLY,REALTIME"`
}

// BrokerWalletRequest registers an address a broker pays from.
type BrokerWalletRequest struct {
	TenantID string `json:"tenant_id" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`
	Address  string `json:"address" example:"0x52908400098527886E0F7030069857D2E4169EE7"`
	Label    string `json:"label" example:"Main wallet"`
}

type IgnoreDepositRequest struct {
	Reason string `json:"reason" example:"Our own top-up"`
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
