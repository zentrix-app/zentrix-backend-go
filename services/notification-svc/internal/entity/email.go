package entity

import (
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/template"
)

type EmailStatus string

const (
	EmailSent    EmailStatus = "SENT"
	EmailFailed  EmailStatus = "FAILED"
	EmailSkipped EmailStatus = "SKIPPED"
)

// EmailOverride is what admins changed on one email; a nil Content means the default text.
type EmailOverride struct {
	Enabled        bool
	Content        *template.Content
	UpdatedAt      *time.Time
	UpdatedByEmail *string
}

// EmailSettings is the sender chosen by admins; empty values mean the server's own sender.
type EmailSettings struct {
	FromName       string     `json:"from_name"`
	FromEmail      string     `json:"from_email"`
	UpdatedAt      *time.Time `json:"updated_at"`
	UpdatedByEmail *string    `json:"updated_by_email"`
}

// EmailSettingsView also shows what is used when a field is empty.
type EmailSettingsView struct {
	EmailSettings
	DefaultFromName  string `json:"default_from_name"`
	DefaultFromEmail string `json:"default_from_email"`
	Provider         string `json:"provider"`
	// BrokerLinked is false until EMAIL_SERVICE_TOKEN is set, and then login emails ignore this page.
	BrokerLinked bool `json:"broker_linked"`
}

// EmailTemplateView is one email with its current and default text.
type EmailTemplateView struct {
	Key            string              `json:"key"`
	Name           string              `json:"name"`
	Description    string              `json:"description"`
	Source         template.Source     `json:"source"`
	Required       bool                `json:"required"`
	Enabled        bool                `json:"enabled"`
	Customized     bool                `json:"customized"`
	Content        template.Content    `json:"content"`
	DefaultContent template.Content    `json:"default_content"`
	Variables      []template.Variable `json:"variables"`
	UpdatedAt      *time.Time          `json:"updated_at"`
	UpdatedByEmail *string             `json:"updated_by_email"`
}

// EmailLog is one attempt to send an email.
type EmailLog struct {
	ID         uuid.UUID      `json:"id"`
	Template   string         `json:"template"`
	Recipient  string         `json:"recipient"`
	FromEmail  string         `json:"from_email"`
	Subject    string         `json:"subject"`
	Status     EmailStatus    `json:"status"`
	Error      string         `json:"error"`
	IsTest     bool           `json:"is_test"`
	Resendable bool           `json:"resendable"`
	ResentFrom *uuid.UUID     `json:"resent_from"`
	CreatedAt  time.Time      `json:"created_at"`
	Payload    map[string]any `json:"-"`
}

// EmailLogFilter narrows the history; empty fields match everything.
type EmailLogFilter struct {
	Template, Status, Search string
	Limit, Offset            int
}

// ServiceTemplate is what the broker needs to send a login email; a nil Content means its own default.
type ServiceTemplate struct {
	Content   *template.Content `json:"content"`
	FromName  string            `json:"from_name"`
	FromEmail string            `json:"from_email"`
}
