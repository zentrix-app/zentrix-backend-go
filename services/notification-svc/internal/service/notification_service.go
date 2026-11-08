package service

import (
	"context"
	"fmt"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/template"
)

type NotificationService interface {
	ProcessNotification(ctx context.Context, event *contracts.NotificationEvent) error
	SendCustomEmail(ctx context.Context, recipient, subject, htmlBody, textBody string) error
	RenderPreview(templateID contracts.TemplateID, data map[string]interface{}) (*template.RenderedEmail, error)
}

type notificationService struct {
	emailSender EmailSender
	logger      logger.Logger
}

func NewNotificationService(emailSender EmailSender, log logger.Logger) NotificationService {
	return &notificationService{
		emailSender: emailSender,
		logger:      log,
	}
}

func (s *notificationService) ProcessNotification(ctx context.Context, event *contracts.NotificationEvent) error {
	if event == nil {
		return fmt.Errorf("notification event is nil")
	}

	switch event.Channel {
	case contracts.ChannelEmail:
		return s.handleEmailNotification(ctx, event)
	default:
		if s.logger != nil {
			s.logger.Warn("unsupported notification channel", logger.String("channel", string(event.Channel)))
		}
		return nil
	}
}

func (s *notificationService) SendCustomEmail(ctx context.Context, recipient, subject, htmlBody, textBody string) error {
	return s.emailSender.SendEmail(ctx, recipient, subject, htmlBody, textBody)
}

func (s *notificationService) RenderPreview(templateID contracts.TemplateID, data map[string]interface{}) (*template.RenderedEmail, error) {
	switch templateID {
	case contracts.TemplateWalletOtp:
		return template.RenderWalletOtp(data)
	case contracts.TemplatePayoutReceipt:
		return template.RenderPayoutReceipt(data)
	default:
		message := "Thông báo mẫu Zentrix"
		if m, ok := data["message"].(string); ok && m != "" {
			message = m
		}
		return &template.RenderedEmail{
			Subject:  "Thông báo mẫu Zentrix",
			HTMLBody: fmt.Sprintf("<p>%s</p>", message),
			TextBody: message,
		}, nil
	}
}

func (s *notificationService) handleEmailNotification(ctx context.Context, event *contracts.NotificationEvent) error {
	var rendered *template.RenderedEmail
	var err error

	switch event.Template {
	case contracts.TemplateWalletOtp:
		rendered, err = template.RenderWalletOtp(event.Data)
	case contracts.TemplatePayoutReceipt:
		rendered, err = template.RenderPayoutReceipt(event.Data)
	default:
		subject := event.Subject
		if subject == "" {
			subject = "Thông báo từ hệ thống Zentrix"
		}
		rendered = &template.RenderedEmail{
			Subject:  subject,
			HTMLBody: fmt.Sprintf("<p>%v</p>", event.Data["message"]),
			TextBody: fmt.Sprintf("%v", event.Data["message"]),
		}
	}

	if err != nil {
		return fmt.Errorf("failed to render email template for %s: %w", event.Template, err)
	}

	return s.emailSender.SendEmail(ctx, event.Recipient, rendered.Subject, rendered.HTMLBody, rendered.TextBody)
}
