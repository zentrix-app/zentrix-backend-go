package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/sender"
)

// AlertMessage carries pre-rendered multi-format content for admin alert delivery.
type AlertMessage struct {
	Subject           string
	Markdown          string
	TelegramHTML      string
	EmailHTML         string
	TextBody          string
	TelegramRecipient string
}

// AlertTarget represents a single pluggable delivery channel in an ordered alert chain.
type AlertTarget interface {
	Name() string
	Send(ctx context.Context, msg AlertMessage) error
}

// AdminAlertDispatcher tries configured AlertTargets in priority order until one succeeds.
type AdminAlertDispatcher struct {
	targets []AlertTarget
	logger  logger.Logger
}

// NewAdminAlertDispatcher constructs an ordered alert dispatcher.
func NewAdminAlertDispatcher(log logger.Logger, targets ...AlertTarget) *AdminAlertDispatcher {
	filtered := make([]AlertTarget, 0, len(targets))
	for _, t := range targets {
		if t != nil {
			filtered = append(filtered, t)
		}
	}
	return &AdminAlertDispatcher{
		targets: filtered,
		logger:  log,
	}
}

// Dispatch attempts each target in order, returning nil on the first success.
func (d *AdminAlertDispatcher) Dispatch(ctx context.Context, eventID string, msg AlertMessage) error {
	if len(d.targets) == 0 {
		return fmt.Errorf("%w: no alert targets configured", ErrPermanent)
	}

	var errs []error
	for idx, target := range d.targets {
		err := target.Send(ctx, msg)
		if err == nil {
			return nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", target.Name(), err))
		if d.logger != nil && idx < len(d.targets)-1 {
			d.logger.WithContext(ctx).Warn("alert target failed; trying next fallback target",
				logger.String("event_id", eventID),
				logger.String("failed_target", target.Name()),
				logger.String("next_target", d.targets[idx+1].Name()),
				logger.Error(err),
			)
		}
	}
	return errors.Join(errs...)
}

type webhookAlertTarget struct {
	sender sender.WebhookSender
}

func (t *webhookAlertTarget) Name() string { return "webhook" }

func (t *webhookAlertTarget) Send(ctx context.Context, msg AlertMessage) error {
	text := msg.Markdown
	if text == "" {
		text = msg.TextBody
	}
	return t.sender.SendMessage(ctx, text)
}

type telegramAlertTarget struct {
	sender      sender.TelegramSender
	adminChatID string
}

func (t *telegramAlertTarget) Name() string { return "telegram" }

func (t *telegramAlertTarget) Send(ctx context.Context, msg AlertMessage) error {
	recipient := strings.TrimSpace(msg.TelegramRecipient)
	if recipient == "" || recipient == "admin-alert-group" {
		recipient = t.adminChatID
	}
	if recipient == "" {
		return fmt.Errorf("%w: telegram chat ID is required: recipient is empty and adminChatID is not configured", ErrPermanent)
	}
	text := msg.TelegramHTML
	if text == "" {
		text = msg.TextBody
	}
	return t.sender.SendMessage(ctx, recipient, text)
}

type emailAlertTarget struct {
	sender    sender.EmailSender
	recipient string
	emails    *EmailCenter
	data      map[string]any
}

func (t *emailAlertTarget) Name() string { return "email_fallback" }

func (t *emailAlertTarget) Send(ctx context.Context, msg AlertMessage) error {
	if t.emails != nil {
		return t.emails.Send(ctx, Email{Key: contracts.TemplateAdminAlert, To: t.recipient, Data: t.data})
	}
	subject := msg.Subject
	if subject == "" {
		subject = "[Zentrix Admin Alert]"
	}
	return t.sender.SendEmail(ctx, t.recipient, subject, msg.EmailHTML, msg.TextBody)
}
