package entity

import (
	"time"

	"github.com/google/uuid"
)

// MemberContact is where a member is emailed and whether they want to be.
type MemberContact struct {
	Email        string
	EmailEnabled bool
}

// NotificationPreferences is what a member chose; security notices are emailed regardless.
type NotificationPreferences struct {
	EmailEnabled bool `json:"email_enabled" example:"true"`
}

// UserNotification represents an in-app notification stored in database.
type UserNotification struct {
	ID           uuid.UUID      `json:"id"`
	TenantID     uuid.UUID      `json:"tenant_id"`
	TenantUserID uuid.UUID      `json:"tenant_user_id"`
	Topic        string         `json:"topic"`
	Title        string         `json:"title"`
	Message      string         `json:"message"`
	Channel      string         `json:"channel"`
	Metadata     map[string]any `json:"metadata"`
	Status       string         `json:"status"` // "UNREAD", "READ"
	CreatedAt    time.Time      `json:"created_at"`
	ReadAt       *time.Time     `json:"read_at,omitempty"`
}
