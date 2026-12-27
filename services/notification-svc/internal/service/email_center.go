package service

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/sender"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/template"
)

const (
	emailLogTimeout   = 3 * time.Second
	emailLogRetention = 90 * 24 * time.Hour
	emailPruneEvery   = 24 * time.Hour
	manualWindow      = time.Hour
	// maxManualPerHour keeps test and resent emails from using up the provider's daily quota.
	maxManualPerHour = 20
	maxSenderName    = 64
	maxEmailLength   = 254
	testPrefix       = "[Thử] "
	defaultSenderErr = "Địa chỉ gửi đã cài bị từ chối, đã dùng địa chỉ mặc định: "
)

// Errors an admin can fix; their messages are shown in the console.
var (
	ErrEmailUnknown       = errors.New("không có loại email này")
	ErrEmailRequired      = errors.New("email này bắt buộc phải gửi nên không tắt được")
	ErrEmailNotResendable = errors.New("email này không gửi lại được")
	ErrEmailInvalid       = errors.New("dữ liệu không hợp lệ")
	ErrEmailQuota         = fmt.Errorf("mỗi giờ chỉ gửi thử và gửi lại được %d email", maxManualPerHour)
)

// longDigits finds anything that could be a one-time code in a subject reported by another service.
var longDigits = regexp.MustCompile(`[0-9]{4,}`)

// EmailStore is what EmailCenter keeps in the database.
type EmailStore interface {
	Overrides(ctx context.Context) (map[string]entity.EmailOverride, error)
	Override(ctx context.Context, key string) (entity.EmailOverride, error)
	SaveOverride(ctx context.Context, admin uuid.UUID, key, action string, change func(*entity.EmailOverride)) error
	Settings(ctx context.Context) (entity.EmailSettings, error)
	SaveSettings(ctx context.Context, admin uuid.UUID, name, email string) error
	RecordAction(ctx context.Context, admin uuid.UUID, action, targetType, targetID string, detail map[string]any) error
	InsertLog(ctx context.Context, l entity.EmailLog) error
	Logs(ctx context.Context, f entity.EmailLogFilter) ([]entity.EmailLog, int64, error)
	Log(ctx context.Context, id uuid.UUID) (entity.EmailLog, error)
	CountManual(ctx context.Context, since time.Time) (int, error)
	PruneLogs(ctx context.Context, before time.Time) (int64, error)
}

// EmailCenter sends every email with the text and sender admins chose, and records each attempt.
type EmailCenter struct {
	store    EmailStore
	sender   sender.EmailSender
	fallback sender.Address
	log      logger.Logger
	now      func() time.Time
	total    *prometheus.CounterVec
}

// NewEmailCenter sends through s; fallback is the sender configured on the server.
func NewEmailCenter(store EmailStore, s sender.EmailSender, fallback sender.Address, log logger.Logger) *EmailCenter {
	return &EmailCenter{store: store, sender: s, fallback: fallback, log: log, now: time.Now}
}

// WithMetrics counts emails by template and status; without it nothing is counted.
func (c *EmailCenter) WithMetrics(m *telemetry.Metrics) *EmailCenter {
	if m == nil {
		return c
	}
	c.total = m.GetOrCreateCounterVec(prometheus.CounterOpts{
		Name: "zentrix_notification_emails_total",
		Help: "Emails by template and status (sent, failed, skipped), login codes sent by the broker included, test emails not.",
	}, []string{"template", "status"})
	for _, d := range template.Catalog() {
		for _, st := range []entity.EmailStatus{entity.EmailSent, entity.EmailFailed, entity.EmailSkipped} {
			c.total.WithLabelValues(string(d.Key), emailStatusLabel(st))
		}
	}
	return c
}

func (c *EmailCenter) count(l entity.EmailLog) {
	if c.total != nil && !l.IsTest {
		c.total.WithLabelValues(l.Template, emailStatusLabel(l.Status)).Inc()
	}
}

func emailStatusLabel(s entity.EmailStatus) string { return strings.ToLower(string(s)) }

// Email is one email to send.
type Email struct {
	Key  contracts.TemplateID
	To   string
	Data map[string]any
	// Draft replaces the saved text; only test emails use it.
	Draft *template.Content
	Test  bool
	// Force sends even when an admin switched this email off; security notices use it.
	Force      bool
	ResentFrom *uuid.UUID
}

func (c *EmailCenter) warn(ctx context.Context, msg string, err error) {
	if c.log != nil {
		c.log.WithContext(ctx).Warn(msg, logger.Error(err))
	}
}

// Send never fails because of the console: without its database rows the default text and sender are used.
func (c *EmailCenter) Send(ctx context.Context, m Email) error {
	d, ok := template.Lookup(m.Key)
	if !ok {
		return fmt.Errorf("%w: %w: %s", ErrPermanent, ErrEmailUnknown, m.Key)
	}
	override, err := c.store.Override(ctx, string(m.Key))
	if err != nil {
		c.warn(ctx, "email text could not be read, using the default", err)
		override = entity.EmailOverride{Enabled: true}
	}
	settings, err := c.store.Settings(ctx)
	if err != nil {
		c.warn(ctx, "email sender could not be read, using the default", err)
	}
	content := repository.EffectiveContent(d, override)
	if m.Draft != nil {
		content = *m.Draft
	}
	data := template.Normalize(m.Key, m.Data)
	entry := entity.EmailLog{Template: string(m.Key), Recipient: m.To, IsTest: m.Test, ResentFrom: m.ResentFrom, Subject: d.LogSubject(content, data)}
	if d.Resendable() && !m.Test {
		entry.Payload = d.Pick(data)
	}
	manual := m.Test || m.ResentFrom != nil
	if !override.Enabled && !d.Required && !manual && !m.Force {
		entry.Status = entity.EmailSkipped
		c.record(ctx, entry)
		return nil
	}

	rendered, err := d.Render(content, data)
	if err != nil {
		entry.Status, entry.Error = entity.EmailFailed, err.Error()
		c.record(ctx, entry)
		return fmt.Errorf("%w: render email %s: %w", ErrPermanent, m.Key, err)
	}
	if m.Test {
		rendered.Subject, entry.Subject = testPrefix+rendered.Subject, testPrefix+entry.Subject
	}
	from, note, err := c.deliver(ctx, settings, m.To, rendered)
	entry.FromEmail, entry.Status, entry.Error = from.Email, entity.EmailSent, note
	if err != nil {
		entry.Status, entry.Error = entity.EmailFailed, err.Error()
	}
	c.record(ctx, entry)
	return err
}

// deliver retries with the server's own sender when the chosen address is refused, so codes still arrive.
func (c *EmailCenter) deliver(ctx context.Context, s entity.EmailSettings, to string, r *template.RenderedEmail) (from sender.Address, note string, err error) {
	from = c.fallback
	if s.FromName != "" {
		from.Name = s.FromName
	}
	if s.FromEmail != "" {
		from.Email = s.FromEmail
	}
	custom, ok := c.sender.(sender.FromSender)
	if !ok {
		return c.fallback, "", c.sender.SendEmail(ctx, to, r.Subject, r.HTMLBody, r.TextBody)
	}
	err = custom.SendEmailFrom(ctx, from, to, r.Subject, r.HTMLBody, r.TextBody)
	if err == nil || from.Email == c.fallback.Email || !sender.Rejected(err) {
		return from, "", err
	}
	c.warn(ctx, "the chosen email sender was refused, using the default", err)
	note = defaultSenderErr + err.Error()
	from.Email = c.fallback.Email
	return from, note, custom.SendEmailFrom(ctx, from, to, r.Subject, r.HTMLBody, r.TextBody)
}

// record outlives the caller's deadline; a lost history row must never fail a delivered email.
func (c *EmailCenter) record(ctx context.Context, l entity.EmailLog) {
	c.count(l)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), emailLogTimeout)
	defer cancel()
	if err := c.store.InsertLog(ctx, l); err != nil {
		c.warn(ctx, "email history row not saved", err)
	}
}

// Templates lists every email with its current text.
func (c *EmailCenter) Templates(ctx context.Context) ([]entity.EmailTemplateView, error) {
	overrides, err := c.store.Overrides(ctx)
	if err != nil {
		return nil, err
	}
	var out []entity.EmailTemplateView
	for _, d := range template.Catalog() {
		o, changed := overrides[string(d.Key)]
		if !changed {
			o.Enabled = true
		}
		out = append(out, entity.EmailTemplateView{
			Key: string(d.Key), Name: d.Name, Description: d.Description, Source: d.Source, Required: d.Required,
			Enabled: o.Enabled || d.Required, Customized: o.Content != nil,
			Content: repository.EffectiveContent(d, o), DefaultContent: d.Default, Variables: d.Variables,
			UpdatedAt: o.UpdatedAt, UpdatedByEmail: o.UpdatedByEmail,
		})
	}
	return out, nil
}

func lookup(key string) (template.Definition, error) {
	d, ok := template.Lookup(contracts.TemplateID(key))
	if !ok {
		return d, ErrEmailUnknown
	}
	return d, nil
}

// SaveContent replaces the text of key; nil restores the default.
func (c *EmailCenter) SaveContent(ctx context.Context, admin uuid.UUID, key string, content *template.Content) error {
	d, err := lookup(key)
	if err != nil {
		return err
	}
	action := "email.template.reset"
	if content != nil {
		clean, err := d.Clean(*content)
		if err != nil {
			return err
		}
		content, action = &clean, "email.template.update"
	}
	return c.store.SaveOverride(ctx, admin, key, action, func(o *entity.EmailOverride) { o.Content = content })
}

// SetEnabled switches an optional email on or off.
func (c *EmailCenter) SetEnabled(ctx context.Context, admin uuid.UUID, key string, enabled bool) error {
	d, err := lookup(key)
	if err != nil {
		return err
	}
	if d.Required && !enabled {
		return ErrEmailRequired
	}
	return c.store.SaveOverride(ctx, admin, key, "email.template.toggle", func(o *entity.EmailOverride) { o.Enabled = enabled })
}

// Preview renders unsaved text with sample data.
func (c *EmailCenter) Preview(key string, content template.Content) (*template.RenderedEmail, error) {
	d, err := lookup(key)
	if err != nil {
		return nil, err
	}
	clean, err := d.Clean(content)
	if err != nil {
		return nil, err
	}
	return d.Render(clean, d.Samples())
}

// ValidAddress accepts one plain address without a display name.
func ValidAddress(email string) bool {
	addr, err := mail.ParseAddress(email)
	return err == nil && addr.Address == email && len(email) <= maxEmailLength && !strings.ContainsFunc(email, func(r rune) bool {
		return r > unicode.MaxASCII || unicode.IsControl(r) || unicode.IsSpace(r)
	})
}

func (c *EmailCenter) checkQuota(ctx context.Context) error {
	n, err := c.store.CountManual(ctx, c.now().Add(-manualWindow))
	if err != nil {
		return fmt.Errorf("count manual emails: %w", err)
	}
	if n >= maxManualPerHour {
		return ErrEmailQuota
	}
	return nil
}

// SendTest emails unsaved text with sample data.
func (c *EmailCenter) SendTest(ctx context.Context, admin uuid.UUID, key, to string, content template.Content) error {
	d, err := lookup(key)
	if err != nil {
		return err
	}
	to = strings.TrimSpace(to)
	if !ValidAddress(to) {
		return fmt.Errorf("%w: email nhận thử không đúng định dạng", ErrEmailInvalid)
	}
	clean, err := d.Clean(content)
	if err != nil {
		return err
	}
	if err := c.checkQuota(ctx); err != nil {
		return err
	}
	if err := c.store.RecordAction(ctx, admin, "email.test", "email_template", key, map[string]any{"recipient": to}); err != nil {
		return err
	}
	return c.Send(ctx, Email{Key: d.Key, To: to, Data: d.Samples(), Draft: &clean, Test: true})
}

// Resend sends a recorded email again with today's text.
func (c *EmailCenter) Resend(ctx context.Context, admin uuid.UUID, id uuid.UUID) error {
	l, err := c.store.Log(ctx, id)
	if err != nil {
		return err
	}
	if l.Payload == nil {
		return ErrEmailNotResendable
	}
	if err := c.checkQuota(ctx); err != nil {
		return err
	}
	if err := c.store.RecordAction(ctx, admin, "email.resend", "email_log", id.String(), map[string]any{"recipient": l.Recipient, "template": l.Template}); err != nil {
		return err
	}
	return c.Send(ctx, Email{Key: contracts.TemplateID(l.Template), To: l.Recipient, Data: l.Payload, ResentFrom: &id})
}

// Logs returns one page of the history.
func (c *EmailCenter) Logs(ctx context.Context, f entity.EmailLogFilter) ([]entity.EmailLog, int64, error) {
	return c.store.Logs(ctx, f)
}

// Settings returns the chosen sender and the server's own.
func (c *EmailCenter) Settings(ctx context.Context) (entity.EmailSettingsView, error) {
	s, err := c.store.Settings(ctx)
	return entity.EmailSettingsView{EmailSettings: s, DefaultFromName: c.fallback.Name, DefaultFromEmail: c.fallback.Email}, err
}

// SaveSettings changes the sender; empty values go back to the server's own.
func (c *EmailCenter) SaveSettings(ctx context.Context, admin uuid.UUID, name, email string) error {
	name, email = strings.TrimSpace(name), strings.ToLower(strings.TrimSpace(email))
	if utf8.RuneCountInString(name) > maxSenderName || strings.ContainsFunc(name, func(r rune) bool {
		return unicode.IsControl(r) || strings.ContainsRune(`<>"@`, r)
	}) {
		return fmt.Errorf("%w: tên người gửi quá dài hoặc có ký tự không hợp lệ", ErrEmailInvalid)
	}
	if email != "" && !ValidAddress(email) {
		return fmt.Errorf("%w: địa chỉ gửi không đúng định dạng", ErrEmailInvalid)
	}
	return c.store.SaveSettings(ctx, admin, name, email)
}

// ForBroker returns the text and sender of an email the broker sends itself.
func (c *EmailCenter) ForBroker(ctx context.Context, key string) (entity.ServiceTemplate, error) {
	var out entity.ServiceTemplate
	d, err := lookup(key)
	if err != nil || d.Source != template.SourceBroker {
		return out, ErrEmailUnknown
	}
	o, err := c.store.Override(ctx, key)
	if err != nil {
		return out, err
	}
	s, err := c.store.Settings(ctx)
	return entity.ServiceTemplate{Content: o.Content, FromName: s.FromName, FromEmail: s.FromEmail}, err
}

// RecordBroker stores an attempt made by the broker; possible codes are masked again here.
func (c *EmailCenter) RecordBroker(ctx context.Context, l entity.EmailLog) error {
	d, err := lookup(l.Template)
	if err != nil || d.Source != template.SourceBroker {
		return ErrEmailUnknown
	}
	if !ValidAddress(l.Recipient) || (l.FromEmail != "" && !ValidAddress(l.FromEmail)) || (l.Status != entity.EmailSent && l.Status != entity.EmailFailed) {
		return ErrEmailInvalid
	}
	if err := c.store.InsertLog(ctx, entity.EmailLog{
		Template: l.Template, Recipient: l.Recipient, FromEmail: l.FromEmail, Status: l.Status, Error: l.Error,
		Subject: longDigits.ReplaceAllString(l.Subject, "••••••"),
	}); err != nil {
		return err // not counted: the broker may report it again
	}
	c.count(l)
	return nil
}

// PruneLoop deletes old history once a day until ctx ends.
func (c *EmailCenter) PruneLoop(ctx context.Context) {
	ticker := time.NewTicker(emailPruneEvery)
	defer ticker.Stop()
	for {
		if _, err := c.store.PruneLogs(ctx, c.now().Add(-emailLogRetention)); err != nil && ctx.Err() == nil {
			c.warn(ctx, "old email history not deleted", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
