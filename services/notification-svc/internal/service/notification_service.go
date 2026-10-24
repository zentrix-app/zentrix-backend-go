package service

import (
	"context"
	"fmt"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/domain"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/template"
)

type NotificationService interface {
	ProcessNotification(ctx context.Context, event *domain.NotificationEvent) error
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

func (s *notificationService) ProcessNotification(ctx context.Context, event *domain.NotificationEvent) error {
	if event == nil {
		return fmt.Errorf("notification event is nil")
	}

	switch event.Channel {
	case domain.ChannelEmail:
		return s.handleEmailNotification(ctx, event)
	default:
		if s.logger != nil {
			s.logger.Warn("unsupported notification channel", logger.String("channel", string(event.Channel)))
		}
		return nil
	}
}

func (s *notificationService) handleEmailNotification(ctx context.Context, event *domain.NotificationEvent) error {
	var rendered *template.RenderedEmail
	var err error

	switch event.Template {
	case domain.TemplateWalletOtp:
		rendered, err = template.RenderWalletOtp(event.Data)
	case domain.TemplatePayoutReceipt:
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
