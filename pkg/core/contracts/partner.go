package contracts

import (
	"time"

	"github.com/google/uuid"
)

// TopicPartnerEvents carries what a broker's own systems can subscribe to; partner-svc turns each into webhook deliveries.
const TopicPartnerEvents = "partner-events"

type PartnerEventType string

const (
	PartnerTradeCreated        PartnerEventType = "trade.created"
	PartnerCommissionSettled   PartnerEventType = "commission.settled"
	PartnerWithdrawalConfirmed PartnerEventType = "withdrawal.confirmed"
	PartnerMemberLinked        PartnerEventType = "member.linked"
	PartnerStatementProcessed  PartnerEventType = "statement.processed"
)

// PartnerEvent is the body of a partner webhook. ID stays the same across retries, so receivers can drop repeats.
type PartnerEvent struct {
	ID         uuid.UUID        `json:"id"`
	Type       PartnerEventType `json:"type"`
	TenantID   uuid.UUID        `json:"tenant_id"`
	OccurredAt time.Time        `json:"occurred_at"`
	Data       map[string]any   `json:"data"`
}
