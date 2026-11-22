package entity

import (
	"time"

	"github.com/google/uuid"
)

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
