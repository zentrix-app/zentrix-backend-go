package entity

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"
)

type EventDirection string

const (
	EventDirectionInbox  EventDirection = "INBOX"
	EventDirectionOutbox EventDirection = "OUTBOX"
)

type EventStatus string

const (
	EventStatusPending    EventStatus = "PENDING"
	EventStatusProcessing EventStatus = "PROCESSING"
	EventStatusCompleted  EventStatus = "COMPLETED"
	EventStatusFailed     EventStatus = "FAILED"
)

type IntegrationEvent struct {
	ID              string         `gorm:"type:char(36);primaryKey" json:"id"`
	Direction       EventDirection `gorm:"size:6;not null;uniqueIndex:ux_integration_events_external,priority:1;index:ix_integration_events_claim,priority:1" json:"direction"`
	ExternalEventID string         `gorm:"size:255;not null;uniqueIndex:ux_integration_events_external,priority:2" json:"external_event_id"`
	EventType       string         `gorm:"size:255;not null;index" json:"event_type"`
	AggregateID     string         `gorm:"size:255;index" json:"aggregate_id,omitempty"`
	Payload         []byte         `gorm:"type:jsonb;not null" json:"payload"`
	Status          EventStatus    `gorm:"size:16;not null;index:ix_integration_events_claim,priority:2" json:"status"`
	RetryCount      int            `gorm:"not null;default:0" json:"retry_count"`
	LastError       string         `gorm:"type:text" json:"last_error,omitempty"`
	LastErrorAt     *time.Time     `json:"last_error_at,omitempty"`
	NextRetryAt     *time.Time     `gorm:"index:ix_integration_events_claim,priority:3" json:"next_retry_at,omitempty"`
	ClaimedAt       *time.Time     `json:"claimed_at,omitempty"`
	CompletedAt     *time.Time     `json:"completed_at,omitempty"`
	CreatedAt       time.Time      `gorm:"index:ix_integration_events_claim,priority:4" json:"created_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
}

func (IntegrationEvent) TableName() string {
	return "integration_events"
}

func NewIntegrationEvent(direction EventDirection, externalID, eventType, aggregateID string, payload []byte) (*IntegrationEvent, error) {
	if direction != EventDirectionInbox && direction != EventDirectionOutbox {
		return nil, fmt.Errorf("invalid integration event direction %q", direction)
	}
	if externalID == "" || eventType == "" {
		return nil, fmt.Errorf("external event ID and event type are required")
	}
	id, err := newEventID()
	if err != nil {
		return nil, err
	}
	return &IntegrationEvent{
		ID: id, Direction: direction, ExternalEventID: externalID,
		EventType: eventType, AggregateID: aggregateID, Payload: append([]byte(nil), payload...),
		Status: EventStatusPending,
	}, nil
}

func newEventID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", fmt.Errorf("generate integration event ID: %w", err)
	}
	value[6] = (value[6] & 0x0f) | 0x40
	value[8] = (value[8] & 0x3f) | 0x80
	dst := make([]byte, 36)
	hex.Encode(dst[0:8], value[0:4])
	dst[8] = '-'
	hex.Encode(dst[9:13], value[4:6])
	dst[13] = '-'
	hex.Encode(dst[14:18], value[6:8])
	dst[18] = '-'
	hex.Encode(dst[19:23], value[8:10])
	dst[23] = '-'
	hex.Encode(dst[24:36], value[10:16])
	return string(dst), nil
}
