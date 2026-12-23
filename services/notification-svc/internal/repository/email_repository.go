package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/template"
)

const (
	maxLoggedSubject = 300
	maxLoggedError   = 500
)

// ErrEmailLogNotFound means the history has no such entry.
var ErrEmailLogNotFound = errors.New("email log not found")

// EmailDB can run queries and open transactions.
type EmailDB interface {
	database.DBTX
	database.Transactor
}

// EmailRepository stores the email content, sender and history managed by admins.
type EmailRepository struct{ db EmailDB }

func NewEmailRepository(db EmailDB) *EmailRepository { return &EmailRepository{db: db} }

const overrideColumns = `t.key, t.enabled, t.content, t.updated_at, a.email FROM email_templates t LEFT JOIN admins a ON a.id = t.updated_by`

func scanOverride(row pgx.Row) (string, entity.EmailOverride, error) {
	var key string
	var o entity.EmailOverride
	err := row.Scan(&key, &o.Enabled, &o.Content, &o.UpdatedAt, &o.UpdatedByEmail)
	return key, o, err
}

// Overrides returns every changed email by key.
func (r *EmailRepository) Overrides(ctx context.Context) (map[string]entity.EmailOverride, error) {
	rows, err := r.db.Query(ctx, `SELECT `+overrideColumns)
	if err != nil {
		return nil, fmt.Errorf("list email templates: %w", err)
	}
	defer rows.Close()
	out := map[string]entity.EmailOverride{}
	for rows.Next() {
		key, o, err := scanOverride(rows)
		if err != nil {
			return nil, fmt.Errorf("scan email template: %w", err)
		}
		out[key] = o
	}
	return out, rows.Err()
}

// Override returns the changes made to key, or the untouched state.
func (r *EmailRepository) Override(ctx context.Context, key string) (entity.EmailOverride, error) {
	return override(ctx, r.db, key, "")
}

func override(ctx context.Context, db database.DBTX, key, lock string) (entity.EmailOverride, error) {
	_, o, err := scanOverride(db.QueryRow(ctx, `SELECT `+overrideColumns+` WHERE t.key = $1`+lock, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return entity.EmailOverride{Enabled: true}, nil
	}
	if err != nil {
		return o, fmt.Errorf("read email template: %w", err)
	}
	return o, nil
}

// SaveOverride applies change to key and records it in the audit log in the same transaction.
func (r *EmailRepository) SaveOverride(ctx context.Context, admin uuid.UUID, key, action string, change func(*entity.EmailOverride)) error {
	return database.WithinTransaction(ctx, r.db, func(ctx context.Context) error {
		tx := database.TxFromContext(ctx)
		// The row must exist to be locked, so two admins saving together are applied one after the other.
		if _, err := tx.Exec(ctx, `INSERT INTO email_templates (key) VALUES ($1) ON CONFLICT (key) DO NOTHING`, key); err != nil {
			return fmt.Errorf("create email template: %w", err)
		}
		before, err := override(ctx, tx, key, ` FOR UPDATE OF t`)
		if err != nil {
			return err
		}
		after := before
		change(&after)
		if _, err := tx.Exec(ctx, `UPDATE email_templates SET enabled = $2, content = $3, updated_by = $4, updated_at = NOW() WHERE key = $1`,
			key, after.Enabled, after.Content, admin); err != nil {
			return fmt.Errorf("save email template: %w", err)
		}
		return adminaccess.Record(ctx, r.db, adminaccess.Entry{
			AdminID: admin, Action: action, Category: adminaccess.CategoryEmail, TargetType: "email_template", TargetID: key,
			OldValue: auditOverride(before), NewValue: auditOverride(after),
		})
	})
}

func auditOverride(o entity.EmailOverride) map[string]any {
	v := map[string]any{"enabled": o.Enabled}
	if o.Content != nil {
		v["subject"], v["title"], v["body"], v["note"] = o.Content.Subject, o.Content.Title, o.Content.Body, o.Content.Note
	}
	return v
}

// Settings returns the chosen sender, empty when none was set.
func (r *EmailRepository) Settings(ctx context.Context) (entity.EmailSettings, error) {
	var s entity.EmailSettings
	err := r.db.QueryRow(ctx, `SELECT s.from_name, s.from_email, s.updated_at, a.email
		FROM email_settings s LEFT JOIN admins a ON a.id = s.updated_by`).Scan(&s.FromName, &s.FromEmail, &s.UpdatedAt, &s.UpdatedByEmail)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return s, fmt.Errorf("read email settings: %w", err)
	}
	return s, nil
}

// SaveSettings replaces the sender and records the change.
func (r *EmailRepository) SaveSettings(ctx context.Context, admin uuid.UUID, name, email string) error {
	before, err := r.Settings(ctx)
	if err != nil {
		return err
	}
	return database.WithinTransaction(ctx, r.db, func(ctx context.Context) error {
		if _, err := database.TxFromContext(ctx).Exec(ctx, `
			INSERT INTO email_settings (id, from_name, from_email, updated_by) VALUES (TRUE, $1, $2, $3)
			ON CONFLICT (id) DO UPDATE SET from_name = $1, from_email = $2, updated_by = $3, updated_at = NOW()`, name, email, admin); err != nil {
			return fmt.Errorf("save email settings: %w", err)
		}
		return adminaccess.Record(ctx, r.db, adminaccess.Entry{
			AdminID: admin, Action: "email.settings.update", Category: adminaccess.CategoryEmail, TargetType: "email_settings", TargetID: "sender",
			OldValue: map[string]any{"from_name": before.FromName, "from_email": before.FromEmail},
			NewValue: map[string]any{"from_name": name, "from_email": email},
		})
	})
}

// RecordAction logs an admin action that changes no stored setting, such as a test email.
func (r *EmailRepository) RecordAction(ctx context.Context, admin uuid.UUID, action, targetType, targetID string, detail map[string]any) error {
	return adminaccess.Record(ctx, r.db, adminaccess.Entry{
		AdminID: admin, Action: action, Category: adminaccess.CategoryEmail, TargetType: targetType, TargetID: targetID, NewValue: detail,
	})
}

func truncate(s string, max int) string {
	if r := []rune(s); len(r) > max {
		return string(r[:max])
	}
	return s
}

// InsertLog adds one attempt to the history.
func (r *EmailRepository) InsertLog(ctx context.Context, l entity.EmailLog) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO email_logs (template_key, recipient, from_email, subject, status, error, is_test, payload, resent_from)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		l.Template, truncate(l.Recipient, 254), l.FromEmail, truncate(l.Subject, maxLoggedSubject), l.Status,
		truncate(strings.ToValidUTF8(strings.ReplaceAll(l.Error, "\x00", ""), "?"), maxLoggedError), l.IsTest, l.Payload, l.ResentFrom)
	if err != nil {
		return fmt.Errorf("insert email log: %w", err)
	}
	return nil
}

const logColumns = `id, template_key, recipient, from_email, subject, status, error, is_test, payload, resent_from, created_at`

func scanLog(row pgx.Row) (entity.EmailLog, error) {
	var l entity.EmailLog
	err := row.Scan(&l.ID, &l.Template, &l.Recipient, &l.FromEmail, &l.Subject, &l.Status, &l.Error, &l.IsTest, &l.Payload, &l.ResentFrom, &l.CreatedAt)
	l.Resendable = l.Payload != nil
	return l, err
}

// Logs returns one page of the history, newest first, and the total count.
func (r *EmailRepository) Logs(ctx context.Context, f entity.EmailLogFilter) ([]entity.EmailLog, int64, error) {
	const where = ` FROM email_logs WHERE ($1 = '' OR template_key = $1) AND ($2 = '' OR status = $2)
		AND ($3 = '' OR strpos(lower(recipient), lower($3)) > 0)`
	var total int64
	if err := r.db.QueryRow(ctx, `SELECT count(*)`+where, f.Template, f.Status, f.Search).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count email logs: %w", err)
	}
	rows, err := r.db.Query(ctx, `SELECT `+logColumns+where+` ORDER BY created_at DESC, id LIMIT $4 OFFSET $5`,
		f.Template, f.Status, f.Search, f.Limit, f.Offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list email logs: %w", err)
	}
	defer rows.Close()
	out := []entity.EmailLog{}
	for rows.Next() {
		l, err := scanLog(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan email log: %w", err)
		}
		out = append(out, l)
	}
	return out, total, rows.Err()
}

// Log returns one entry with its payload.
func (r *EmailRepository) Log(ctx context.Context, id uuid.UUID) (entity.EmailLog, error) {
	l, err := scanLog(r.db.QueryRow(ctx, `SELECT `+logColumns+` FROM email_logs WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return l, ErrEmailLogNotFound
	}
	if err != nil {
		return l, fmt.Errorf("read email log: %w", err)
	}
	return l, nil
}

// CountManual counts test and resent emails since a moment, to cap what admins can send by hand.
func (r *EmailRepository) CountManual(ctx context.Context, since time.Time) (int, error) {
	var n int
	err := r.db.QueryRow(ctx, `SELECT count(*) FROM email_logs WHERE created_at > $1 AND (is_test OR resent_from IS NOT NULL)`, since).Scan(&n)
	return n, err
}

// PruneLogs deletes history older than before.
func (r *EmailRepository) PruneLogs(ctx context.Context, before time.Time) (int64, error) {
	tag, err := r.db.Exec(ctx, `DELETE FROM email_logs WHERE created_at < $1`, before)
	return tag.RowsAffected(), err
}

// EffectiveContent is the edited text, or the default when there is none.
func EffectiveContent(d template.Definition, o entity.EmailOverride) template.Content {
	if o.Content != nil {
		return *o.Content
	}
	return d.Default
}
