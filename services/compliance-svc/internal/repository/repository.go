// Package repository stores encrypted identity checks and support tickets.
package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/api"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

// NotificationOutboxService is the outbox queue of this module's member notices.
const NotificationOutboxService = "compliance-svc-notifications"

var (
	errNoCipher     = api.Refuse(http.StatusServiceUnavailable, "encryption_not_configured", "DATA_ENCRYPTION_KEY is not configured, identity data cannot be stored")
	errKYCState     = api.Refuse(http.StatusConflict, "kyc_state_changed", "the profile is not in a state that allows this")
	errTicketClosed = api.Refuse(http.StatusConflict, "ticket_closed", "the ticket is closed")
	errTooManyOpen  = api.Refuse(http.StatusConflict, "too_many_open_tickets", "too many tickets are waiting for an answer")
	errFeedbackCap  = api.Refuse(http.StatusTooManyRequests, "too_much_feedback", "too much feedback in the last 24 hours")
)

// DB is a pool that can also open transactions, as *pgxpool.Pool does.
type DB interface {
	database.DBTX
	database.Transactor
}

type Repository struct {
	db     DB
	outbox database.OutboxRepository
	cipher *security.Cipher
}

// New returns a repository; without a cipher identity data can be neither stored nor read.
func New(db DB, outbox database.OutboxRepository, cipher *security.Cipher) *Repository {
	return &Repository{db: db, outbox: outbox, cipher: cipher}
}

func (r *Repository) q(ctx context.Context) database.DBTX {
	return database.ResolveExecutor(ctx, r.db, nil)
}

func (r *Repository) inTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return database.WithinTransaction(ctx, r.db, fn)
}

func collect[T any](ctx context.Context, r *Repository, sql string, args []any, scan pgx.RowToFunc[T]) ([]T, error) {
	rows, err := r.q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, scan)
	if err != nil {
		return nil, err
	}
	if list == nil {
		list = []T{}
	}
	return list, nil
}

// one returns the single row of sql, or api.ErrNotFound.
func one[T any](ctx context.Context, r *Repository, sql string, args []any, scan pgx.RowToFunc[T]) (*T, error) {
	list, err := collect(ctx, r, sql, args, scan)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, api.ErrNotFound
	}
	return &list[0], nil
}

// notify queues a member notice on the transaction in ctx.
func (r *Repository) notify(ctx context.Context, n contracts.MemberNotice) error {
	payload, err := json.Marshal(n.Event(time.Now()))
	if err != nil {
		return fmt.Errorf("marshal member notice: %w", err)
	}
	return r.outbox.Save(ctx, nil, &database.OutboxMessage{Service: NotificationOutboxService, Topic: contracts.TopicNotificationEvents,
		Key: n.TenantUserID.String(), Payload: payload})
}

// audit records an admin action. Values must never carry identity data or message text.
func (r *Repository) audit(ctx context.Context, admin, tenant uuid.UUID, action, category, targetType string, target uuid.UUID, before, after any) error {
	return adminaccess.Record(ctx, r.db, adminaccess.Entry{AdminID: admin, Action: action, Category: category,
		TenantID: &tenant, TargetType: targetType, TargetID: target.String(), OldValue: before, NewValue: after})
}

// Filter narrows an admin list.
type Filter struct {
	// Tenants is the allow list; nil means every tenant, empty means none.
	Tenants []uuid.UUID
	Status  string
	// Category narrows support tickets; other lists ignore it.
	Category string
	Limit    int
	Offset   int
}

// memberName is the name this tenant's own identity provider gave the member.
const memberName = `COALESCE(NULLIF(tu.display_name, ''), tu.external_user_uuid)`
