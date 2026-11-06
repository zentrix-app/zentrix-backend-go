package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/idempotency"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/sender"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/template"
)

// Deprecated: EmailSender is an alias for sender.EmailSender for backwards compatibility.
type EmailSender = sender.EmailSender

// Deprecated: SentRecord is an alias for sender.SentRecord for backwards compatibility.
type SentRecord = sender.SentRecord

// Deprecated: MockEmailSender is an alias for sender.MockEmailSender for backwards compatibility.
type MockEmailSender = sender.MockEmailSender

// Deprecated: SMTPEmailSender is an alias for sender.SMTPEmailSender for backwards compatibility.
type SMTPEmailSender = sender.SMTPEmailSender

// Deprecated: NewMockEmailSender aliases sender.NewMockEmailSender for backwards compatibility until M3.
func NewMockEmailSender(log logger.Logger) *sender.MockEmailSender {
	return sender.NewMockEmailSender(log)
}

// Deprecated: NewSMTPEmailSender aliases sender.NewSMTPEmailSender for backwards compatibility until M3.
func NewSMTPEmailSender(host, port, user, pass, fromEmail, fromName string, log logger.Logger) *sender.SMTPEmailSender {
	return sender.NewSMTPEmailSender(host, port, user, pass, fromEmail, fromName, log)
}

// NotificationService defines the business logic contract for multi-channel notification delivery.
type NotificationService interface {
	ProcessNotification(ctx context.Context, event *contracts.NotificationEvent) error
	RenderPreview(templateID contracts.TemplateID, data map[string]interface{}) (*template.RenderedEmail, error)
	SendCustomEmail(ctx context.Context, recipient, subject, htmlBody, textBody string) error
}

type notificationService struct {
	emailSender    sender.EmailSender
	telegramSender sender.TelegramSender
	deduplicator   idempotency.Deduplicator
	adminChatID    string
	logger         logger.Logger
}

// NewNotificationService constructs a NotificationService with sender, telegram, deduplication, and logger dependencies.
// It supports both:
// 1. Full 5-parameter call: NewNotificationService(emailSender, tgSender, deduplicator, adminChatID, log)
// 2. Backward-compatible 2-parameter call: NewNotificationService(emailSender, log)
func NewNotificationService(
	emailSender sender.EmailSender,
	firstArg any,
	rest ...any,
) NotificationService {
	s := &notificationService{
		emailSender: emailSender,
	}

	if len(rest) == 0 {
		// Legacy call: NewNotificationService(emailSender, log)
		if l, ok := firstArg.(logger.Logger); ok {
			s.logger = l
		}
		return s
	}

	// Full call: NewNotificationService(emailSender, tgSender, dedup, adminChatID, log)
	if tg, ok := firstArg.(sender.TelegramSender); ok {
		s.telegramSender = tg
	}
	if len(rest) > 0 {
		if d, ok := rest[0].(idempotency.Deduplicator); ok {
			s.deduplicator = d
		}
	}
	if len(rest) > 1 {
		if chatID, ok := rest[1].(string); ok {
			s.adminChatID = strings.TrimSpace(chatID)
		}
	}
	if len(rest) > 2 {
		if l, ok := rest[2].(logger.Logger); ok {
			s.logger = l
		}
	}
	return s
}

// ProcessNotification processes an incoming notification event with idempotency checking and multi-channel routing.
func (s *notificationService) ProcessNotification(ctx context.Context, event *contracts.NotificationEvent) error {
	if event == nil {
		return fmt.Errorf("notification event is nil")
	}

	// Step 1: Idempotency deduplication check
	if event.ID != "" && s.deduplicator != nil {
		shouldProcess, err := s.deduplicator.ShouldProcess(ctx, event.ID)
		if err != nil {
			if s.logger != nil {
				s.logger.Error("deduplication check error",
					logger.String("event_id", event.ID),
					logger.Error(err),
				)
			}
			return fmt.Errorf("idempotency check failed for event %s: %w", event.ID, err)
		}

		if !shouldProcess {
			if s.logger != nil {
				s.logger.Info("duplicate notification skipped",
					logger.String("event_id", event.ID),
					logger.String("channel", string(event.Channel)),
					logger.String("template", string(event.Template)),
				)
			}
			return nil
		}
	}

	// Step 2: Channel-based routing
	switch event.Channel {
	case contracts.ChannelEmail:
		return s.handleEmailNotification(ctx, event)
	case contracts.ChannelTelegram:
		return s.handleTelegramNotification(ctx, event)
	default:
		if s.logger != nil {
			s.logger.Warn("unsupported notification channel",
				logger.String("channel", string(event.Channel)),
				logger.String("event_id", event.ID),
			)
		}
		return fmt.Errorf("unsupported notification channel: %s", event.Channel)
	}
}

// SendCustomEmail sends an ad-hoc email directly via the configured email sender.
func (s *notificationService) SendCustomEmail(ctx context.Context, recipient, subject, htmlBody, textBody string) error {
	if s.emailSender == nil {
		return fmt.Errorf("email sender is not configured")
	}
	return s.emailSender.SendEmail(ctx, recipient, subject, htmlBody, textBody)
}

// RenderPreview renders an email preview for admin inspection.
func (s *notificationService) RenderPreview(templateID contracts.TemplateID, data map[string]interface{}) (*template.RenderedEmail, error) {
	switch templateID {
	case contracts.TemplateWalletOtp:
		return template.RenderWalletOtp(data)
	case contracts.TemplatePayoutReceipt:
		return template.RenderPayoutReceipt(data)
	case contracts.TemplateAdminAlert:
		alert, err := template.RenderAdminAlert(data)
		if err != nil {
			return nil, err
		}
		return alert.ToRenderedEmail(), nil
	default:
		message := "Thông báo mẫu Zentrix"
		if data != nil {
			if m, ok := data["message"].(string); ok && m != "" {
				message = m
			}
		}
		return &template.RenderedEmail{
			Subject:  "Thông báo mẫu Zentrix",
			HTMLBody: fmt.Sprintf("<p>%s</p>", message),
			TextBody: message,
		}, nil
	}
}

// handleEmailNotification renders email templates and dispatches via EmailSender.
func (s *notificationService) handleEmailNotification(ctx context.Context, event *contracts.NotificationEvent) error {
	if s.emailSender == nil {
		return fmt.Errorf("email sender is not configured")
	}

	cleanRecipient := strings.TrimSpace(event.Recipient)
	if cleanRecipient == "" {
		return fmt.Errorf("recipient email address cannot be empty")
	}

	var rendered *template.RenderedEmail
	var err error

	switch event.Template {
	case contracts.TemplateWalletOtp:
		rendered, err = template.RenderWalletOtp(event.Data)
	case contracts.TemplatePayoutReceipt:
		rendered, err = template.RenderPayoutReceipt(event.Data)
	case contracts.TemplateAdminAlert:
		alert, alertErr := template.RenderAdminAlert(event.Data)
		if alertErr != nil {
			err = alertErr
		} else {
			rendered = alert.ToRenderedEmail()
		}
	default:
		subject := event.Subject
		if subject == "" {
			subject = "Thông báo từ hệ thống Zentrix"
		}
		var message string
		if event.Data != nil {
			if m, ok := event.Data["message"].(string); ok {
				message = m
			} else if mVal, ok := event.Data["message"]; ok && mVal != nil {
				message = fmt.Sprintf("%v", mVal)
			}
		}
		rendered = &template.RenderedEmail{
			Subject:  subject,
			HTMLBody: fmt.Sprintf("<p>%s</p>", message),
			TextBody: message,
		}
	}

	if err != nil {
		return fmt.Errorf("failed to render email template for %s: %w", event.Template, err)
	}

	return s.emailSender.SendEmail(ctx, cleanRecipient, rendered.Subject, rendered.HTMLBody, rendered.TextBody)
}

// handleTelegramNotification renders Telegram alerts and dispatches via TelegramSender.
func (s *notificationService) handleTelegramNotification(ctx context.Context, event *contracts.NotificationEvent) error {
	if s.telegramSender == nil {
		return fmt.Errorf("telegram sender is not configured")
	}

	recipient := strings.TrimSpace(event.Recipient)
	if recipient == "" || recipient == "admin-alert-group" {
		recipient = s.adminChatID
	}
	if recipient == "" {
		return fmt.Errorf("telegram chat ID is required: recipient is empty and adminChatID is not configured")
	}

	var text string
	switch event.Template {
	case contracts.TemplateAdminAlert:
		alert, err := template.RenderAdminAlert(event.Data)
		if err != nil {
			return fmt.Errorf("failed to render admin alert for telegram: %w", err)
		}
		text = alert.TelegramHTML
		if text == "" {
			text = alert.TextBody
		}
	default:
		if event.Data != nil {
			if msg, ok := event.Data["message"].(string); ok && msg != "" {
				text = msg
			}
		}
		if text == "" {
			alert, err := template.RenderAdminAlert(event.Data)
			if err != nil {
				return fmt.Errorf("failed to render telegram template %s: %w", event.Template, err)
			}
			text = alert.TelegramHTML
		}
	}

	return s.telegramSender.SendMessage(ctx, recipient, text)
}
