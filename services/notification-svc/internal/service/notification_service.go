package service

import (
	"context"
	"errors"
	"fmt"
	"html"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/idempotency"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/sender"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/template"
)

// ErrPermanent marks failures that redelivering the same event cannot fix.
var ErrPermanent = errors.New("permanent notification failure")

const releaseTimeout = 2 * time.Second

// NotificationService defines the business logic contract for multi-channel notification delivery.
type NotificationService interface {
	ProcessNotification(ctx context.Context, event *contracts.NotificationEvent) error
	RenderPreview(templateID contracts.TemplateID, data map[string]interface{}) (*template.RenderedEmail, error)
	ListNotifications(ctx context.Context, tenantID, tenantUserID uuid.UUID, limit, offset int) ([]*entity.UserNotification, error)
	MarkAsRead(ctx context.Context, tenantID, tenantUserID, id uuid.UUID) error
	MarkAllAsRead(ctx context.Context, tenantID, tenantUserID uuid.UUID) error
	SetRepository(repo repository.NotificationRepository)
	SetAdminAlertConfig(webhookSender sender.WebhookSender, fallbackEmail string)
}

type notificationService struct {
	emailSender        sender.EmailSender
	telegramSender     sender.TelegramSender
	webhookSender      sender.WebhookSender
	deduplicator       idempotency.Deduplicator
	repo               repository.NotificationRepository
	adminChatID        string
	adminFallbackEmail string
	logger             logger.Logger
}

// NewNotificationService constructs a NotificationService with sender, telegram, deduplication, and logger dependencies.
func NewNotificationService(
	emailSender sender.EmailSender,
	telegramSender sender.TelegramSender,
	deduplicator idempotency.Deduplicator,
	adminChatID string,
	log logger.Logger,
) NotificationService {
	return &notificationService{
		emailSender:    emailSender,
		telegramSender: telegramSender,
		deduplicator:   deduplicator,
		adminChatID:    strings.TrimSpace(adminChatID),
		logger:         log,
	}
}

func (s *notificationService) SetRepository(repo repository.NotificationRepository) {
	s.repo = repo
}

func (s *notificationService) SetAdminAlertConfig(webhookSender sender.WebhookSender, fallbackEmail string) {
	s.webhookSender = webhookSender
	s.adminFallbackEmail = strings.TrimSpace(fallbackEmail)
}

func (s *notificationService) ListNotifications(ctx context.Context, tenantID, tenantUserID uuid.UUID, limit, offset int) ([]*entity.UserNotification, error) {
	if s.repo == nil {
		return []*entity.UserNotification{}, nil
	}
	return s.repo.ListByUser(ctx, tenantID, tenantUserID, limit, offset)
}

func (s *notificationService) MarkAsRead(ctx context.Context, tenantID, tenantUserID, id uuid.UUID) error {
	if s.repo == nil {
		return nil
	}
	return s.repo.MarkAsRead(ctx, tenantID, tenantUserID, id)
}

func (s *notificationService) MarkAllAsRead(ctx context.Context, tenantID, tenantUserID uuid.UUID) error {
	if s.repo == nil {
		return nil
	}
	return s.repo.MarkAllAsRead(ctx, tenantID, tenantUserID)
}

// ProcessNotification processes an incoming notification event with idempotency checking and multi-channel routing.
func (s *notificationService) ProcessNotification(ctx context.Context, event *contracts.NotificationEvent) error {
	if event == nil {
		return fmt.Errorf("%w: notification event is nil", ErrPermanent)
	}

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

	var dispatchErr error
	switch event.Channel {
	case contracts.ChannelEmail:
		dispatchErr = s.handleEmailNotification(ctx, event)
	case contracts.ChannelTelegram:
		dispatchErr = s.handleTelegramNotification(ctx, event)
	case contracts.ChannelDiscord, contracts.ChannelWebhook:
		dispatchErr = s.handleWebhookNotification(ctx, event)
	default:
		if s.logger != nil {
			s.logger.Warn("unsupported notification channel",
				logger.String("channel", string(event.Channel)),
				logger.String("event_id", event.ID),
			)
		}
		dispatchErr = fmt.Errorf("%w: unsupported notification channel: %s", ErrPermanent, event.Channel)
	}

	if dispatchErr != nil {
		if event.ID != "" && s.deduplicator != nil {
			// ctx may already be expired here; the release must still run so redelivery is not skipped.
			relCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
			relErr := s.deduplicator.Release(relCtx, event.ID)
			cancel()
			if relErr != nil && s.logger != nil {
				s.logger.Warn("failed to release idempotency key after dispatch failure",
					logger.String("event_id", event.ID),
					logger.Error(relErr),
				)
			}
		}
		return dispatchErr
	}

	s.saveToInbox(ctx, event)
	return nil
}

// saveToInbox stores a delivered notification; failures are logged since delivery already succeeded.
func (s *notificationService) saveToInbox(ctx context.Context, event *contracts.NotificationEvent) {
	if s.repo == nil {
		return
	}
	if _, skip := inboxExcludedTemplates[event.Template]; skip {
		return
	}
	tenantID, tenantUserID, ok := inboxRecipient(event.Data)
	if !ok {
		if s.logger != nil {
			s.logger.Debug("notification has no tenant recipient, not saved to inbox",
				logger.String("event_id", event.ID),
				logger.String("template", string(event.Template)),
			)
		}
		return
	}

	title := event.Subject
	if title == "" {
		switch event.Template {
		case contracts.TemplatePayoutReceipt:
			title = "Giải ngân hoa hồng thành công"
		default:
			title = "Thông báo hệ thống"
		}
	}
	msg := title
	if m, ok := event.Data["message"].(string); ok && m != "" {
		msg = m
	}

	if err := s.repo.Create(ctx, &entity.UserNotification{
		ID:           uuid.New(),
		TenantID:     tenantID,
		TenantUserID: tenantUserID,
		Topic:        string(event.Template),
		Title:        title,
		Message:      msg,
		Channel:      string(event.Channel),
		Metadata:     inboxMetadata(event.Data),
		Status:       "UNREAD",
		CreatedAt:    time.Now().UTC(),
	}); err != nil && s.logger != nil {
		s.logger.Error("failed to save notification to inbox",
			logger.String("event_id", event.ID),
			logger.String("template", string(event.Template)),
			logger.Error(err),
		)
	}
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
			HTMLBody: "<p>" + html.EscapeString(message) + "</p>",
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
		return fmt.Errorf("%w: recipient email address cannot be empty", ErrPermanent)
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
			HTMLBody: "<p>" + html.EscapeString(message) + "</p>",
			TextBody: message,
		}
	}

	if err != nil {
		return fmt.Errorf("%w: render email template %s: %w", ErrPermanent, event.Template, err)
	}

	return s.emailSender.SendEmail(ctx, cleanRecipient, rendered.Subject, rendered.HTMLBody, rendered.TextBody)
}

// handleTelegramNotification renders Telegram alerts and dispatches via TelegramSender,
// falling back to Webhook or Email when Telegram is unavailable or fails.
func (s *notificationService) handleTelegramNotification(ctx context.Context, event *contracts.NotificationEvent) error {
	htmlText, mdText, err := s.renderChatAlert(event)
	if err != nil {
		return err
	}

	recipient := strings.TrimSpace(event.Recipient)
	if recipient == "" || recipient == "admin-alert-group" {
		recipient = s.adminChatID
	}

	var tgErr error
	if s.telegramSender == nil {
		tgErr = fmt.Errorf("telegram sender is not configured")
	} else if recipient == "" {
		tgErr = fmt.Errorf("%w: telegram chat ID is required: recipient is empty and adminChatID is not configured", ErrPermanent)
	} else {
		tgErr = s.telegramSender.SendMessage(ctx, recipient, htmlText)
		if tgErr == nil {
			return nil
		}
	}

	if fallbackErr := s.dispatchAdminFallback(ctx, event, mdText, tgErr); fallbackErr == nil {
		return nil
	}
	return tgErr
}

// handleWebhookNotification dispatches alerts to the configured Discord/Webhook sender,
// falling back to admin email if configured.
func (s *notificationService) handleWebhookNotification(ctx context.Context, event *contracts.NotificationEvent) error {
	_, mdText, err := s.renderChatAlert(event)
	if err != nil {
		return err
	}

	var whErr error
	if s.webhookSender == nil {
		whErr = fmt.Errorf("%w: webhook sender is not configured", ErrPermanent)
	} else {
		whErr = s.webhookSender.SendMessage(ctx, mdText)
		if whErr == nil {
			return nil
		}
	}

	if s.adminFallbackEmail != "" && s.emailSender != nil {
		if emailErr := s.sendAdminFallbackEmail(ctx, event); emailErr == nil {
			return nil
		}
	}
	return whErr
}

func (s *notificationService) renderChatAlert(event *contracts.NotificationEvent) (htmlText string, mdText string, err error) {
	switch event.Template {
	case contracts.TemplateAdminAlert:
		alert, renderErr := template.RenderAdminAlert(event.Data)
		if renderErr != nil {
			return "", "", fmt.Errorf("%w: render admin alert: %w", ErrPermanent, renderErr)
		}
		htmlText = alert.TelegramHTML
		if htmlText == "" {
			htmlText = alert.TextBody
		}
		mdText = alert.TextBody
		if mdText == "" {
			mdText = alert.Subject
		}
		return htmlText, mdText, nil
	default:
		if event.Data != nil {
			if msg, ok := event.Data["message"].(string); ok && msg != "" {
				return html.EscapeString(msg), msg, nil
			}
		}
		alert, renderErr := template.RenderAdminAlert(event.Data)
		if renderErr != nil {
			return "", "", fmt.Errorf("%w: render template %s: %w", ErrPermanent, event.Template, renderErr)
		}
		mdText = alert.TextBody
		if mdText == "" {
			mdText = alert.Subject
		}
		return alert.TelegramHTML, mdText, nil
	}
}

func (s *notificationService) dispatchAdminFallback(ctx context.Context, event *contracts.NotificationEvent, mdText string, primaryErr error) error {
	if s.webhookSender != nil {
		if s.logger != nil {
			s.logger.Warn("telegram delivery failed or unconfigured; falling back to webhook",
				logger.String("event_id", event.ID),
				logger.Error(primaryErr),
			)
		}
		if err := s.webhookSender.SendMessage(ctx, mdText); err == nil {
			return nil
		}
	}

	if s.adminFallbackEmail != "" && s.emailSender != nil {
		if s.logger != nil {
			s.logger.Warn("chat alert delivery failed; falling back to admin email",
				logger.String("event_id", event.ID),
				logger.String("fallback_email", s.adminFallbackEmail),
				logger.Error(primaryErr),
			)
		}
		return s.sendAdminFallbackEmail(ctx, event)
	}

	return primaryErr
}

func (s *notificationService) sendAdminFallbackEmail(ctx context.Context, event *contracts.NotificationEvent) error {
	alert, err := template.RenderAdminAlert(event.Data)
	if err != nil {
		return err
	}
	subject := alert.Subject
	if subject == "" {
		subject = "[Zentrix Admin Alert]"
	}
	return s.emailSender.SendEmail(ctx, s.adminFallbackEmail, subject, alert.HTMLBody, alert.TextBody)
}
