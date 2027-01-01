package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/template"
)

const (
	defaultInboxTitle = "Thông báo hệ thống"
	// noticeEmailWindow bounds retries of a notice's email: the outbox holds back the member's later notices
	// while one keeps failing, and the notice itself is already in the inbox.
	noticeEmailWindow = 24 * time.Hour
)

var errNoRepository = errors.New("notifications need a database")

// inboxExcludedTemplates never reach a user inbox: OTPs are secrets and admin alerts are not user-facing.
var inboxExcludedTemplates = map[contracts.TemplateID]struct{}{
	contracts.TemplateLoginCode:    {},
	contracts.TemplateWalletOtp:    {},
	contracts.TemplateAdminAlert:   {},
	template.TemplateInvoiceIssued: {},
}

// inboxSecretKeys are stripped from stored metadata as defense in depth.
var inboxSecretKeys = map[string]struct{}{
	"otp":           {},
	"otp_code":      {},
	"otp_hash":      {},
	"code":          {},
	"secret":        {},
	"token":         {},
	"password":      {},
	"access_token":  {},
	"refresh_token": {},
}

// inboxRecipient reads the inbox owner from event data; both ids are required.
func inboxRecipient(data map[string]any) (uuid.UUID, uuid.UUID, bool) {
	rawT, _ := data["tenant_id"].(string)
	rawU, _ := data["tenant_user_id"].(string)
	tenantID, errT := uuid.Parse(rawT)
	tenantUserID, errU := uuid.Parse(rawU)
	if errT != nil || errU != nil || tenantID == uuid.Nil || tenantUserID == uuid.Nil {
		return uuid.Nil, uuid.Nil, false
	}
	return tenantID, tenantUserID, true
}

// inboxID is the same for every delivery of one event.
func inboxID(eventID string) uuid.UUID {
	if eventID == "" {
		return uuid.New()
	}
	if id, err := uuid.Parse(eventID); err == nil && id != uuid.Nil {
		return id
	}
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(eventID))
}

// noticeText reads a notice field without the NUL characters Postgres refuses.
func noticeText(data map[string]any, name string) string {
	v, _ := data[name].(string)
	return strings.TrimSpace(strings.ReplaceAll(v, "\x00", ""))
}

// acceptMemberNotice stores the notice in the member's inbox and returns the email to send, or nil when none is wanted or possible.
// It runs before the duplicate check: the inbox row is idempotent by itself and must survive a crash or a failed email.
func (s *notificationService) acceptMemberNotice(ctx context.Context, event *contracts.NotificationEvent) (*Email, error) {
	if s.repo == nil {
		return nil, fmt.Errorf("%w: %w", ErrPermanent, errNoRepository)
	}
	tenantID, tenantUserID, ok := inboxRecipient(event.Data)
	if !ok || event.ID == "" {
		return nil, fmt.Errorf("%w: member notice without an event id or a member", ErrPermanent)
	}
	contact, err := s.repo.MemberContact(ctx, tenantID, tenantUserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: the tenant has no member %s", ErrPermanent, tenantUserID)
	}
	if err != nil {
		return nil, fmt.Errorf("read member contact: %w", err)
	}

	title, message, kind := noticeText(event.Data, "title"), noticeText(event.Data, "message"), noticeText(event.Data, "kind")
	if title == "" {
		title = defaultInboxTitle
	}
	to := strings.TrimSpace(event.Recipient)
	if to == "" {
		if err := s.repo.Create(ctx, &entity.UserNotification{
			ID:           inboxID(event.ID),
			TenantID:     tenantID,
			TenantUserID: tenantUserID,
			Topic:        string(contracts.TemplateMemberNotice),
			Title:        title,
			Message:      message,
			Channel:      string(contracts.ChannelMember),
			Metadata:     map[string]any{"kind": kind, "ref": noticeText(event.Data, "ref")},
		}); err != nil {
			return nil, fmt.Errorf("save member notice: %w", err)
		}
		to = strings.TrimSpace(contact.Email)
	}

	if contracts.Undeliverable(to) {
		return nil, nil
	}
	security := contracts.NoticeKind(kind).Security()
	if !contact.EmailEnabled && !security {
		return nil, nil
	}
	if !ValidAddress(to) {
		return nil, fmt.Errorf("%w: member %s has no usable email address", ErrPermanent, tenantUserID)
	}
	return &Email{
		Key: contracts.TemplateMemberNotice, To: to, Force: security,
		Data: map[string]any{"title": title, "message": message},
	}, nil
}

// sendMemberNotice gives up on an email that kept failing for noticeEmailWindow.
func (s *notificationService) sendMemberNotice(ctx context.Context, event *contracts.NotificationEvent, m Email) error {
	err := s.sendEmail(ctx, m)
	if err == nil || errors.Is(err, ErrPermanent) {
		return err
	}
	if created, parseErr := time.Parse(time.RFC3339, event.CreatedAt); parseErr != nil || time.Since(created) > noticeEmailWindow {
		return fmt.Errorf("%w: member notice email given up: %w", ErrPermanent, err)
	}
	return err
}

func (s *notificationService) Preferences(ctx context.Context, tenantID, tenantUserID uuid.UUID) (entity.NotificationPreferences, error) {
	if s.repo == nil {
		return entity.NotificationPreferences{}, errNoRepository
	}
	contact, err := s.repo.MemberContact(ctx, tenantID, tenantUserID)
	return entity.NotificationPreferences{EmailEnabled: contact.EmailEnabled}, err
}

func (s *notificationService) SetEmailEnabled(ctx context.Context, tenantUserID uuid.UUID, enabled bool) error {
	if s.repo == nil {
		return errNoRepository
	}
	return s.repo.SetEmailEnabled(ctx, tenantUserID, enabled)
}

func inboxMetadata(data map[string]any) map[string]any {
	out := make(map[string]any, len(data))
	for k, v := range data {
		if _, secret := inboxSecretKeys[strings.ToLower(k)]; secret {
			continue
		}
		out[k] = v
	}
	return out
}
