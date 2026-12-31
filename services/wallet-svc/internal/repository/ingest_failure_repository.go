package repository

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

var ErrIngestFailureNotFound = errors.New("ingest failure not found")

const (
	queryIngestFailureFind = `
		SELECT f.id, f.tenant_id, t.code, f.source, f.kind, f.ref, to_char(f.statement_date, 'YYYY-MM-DD'), f.payload, f.reason,
		       f.status, f.attempts, f.created_at, f.updated_at, f.resolved_note
		FROM ingest_failures f JOIN tenants t ON t.id = f.tenant_id
		WHERE f.id = $1
	`

	queryIngestFailureRecord = `
		INSERT INTO ingest_failures (tenant_id, source, kind, ref, statement_date, payload, reason)
		VALUES ($1, '` + entity.IngestSourceWallet + `', $2, $3, $4::text::date, $5::text::jsonb, $6)
		ON CONFLICT (tenant_id, source, kind, ref) WHERE status = 'OPEN' DO UPDATE
		SET payload = EXCLUDED.payload, reason = EXCLUDED.reason, statement_date = EXCLUDED.statement_date,
		    attempts = ingest_failures.attempts + 1, updated_at = NOW()
	`
)

// IngestFailureRepository stores broker data that was refused.
type IngestFailureRepository struct {
	db database.DBTX
}

func NewIngestFailureRepository(db database.DBTX) *IngestFailureRepository {
	return &IngestFailureRepository{db: db}
}

func (r *IngestFailureRepository) exec(ctx context.Context) database.DBTX {
	return database.ResolveExecutor(ctx, r.db, nil)
}

// RecordWallet adds an OPEN row, or updates the open one of the same line.
func (r *IngestFailureRepository) RecordWallet(ctx context.Context, tenantID uuid.UUID, kind, ref string, statementDate *string, payload json.RawMessage, reason string) error {
	_, err := r.exec(ctx).Exec(ctx, queryIngestFailureRecord, tenantID, kind, ref, statementDate, string(payload), reason)
	return err
}

// RunnableRecalls lists the OPEN clawbacks of a ticket, oldest first; none while the trade itself is missing or PENDING.
func (r *IngestFailureRepository) RunnableRecalls(ctx context.Context, tenantID uuid.UUID, ticket string) ([]uuid.UUID, error) {
	rows, err := r.exec(ctx).Query(ctx, `
		SELECT id FROM ingest_failures
		WHERE tenant_id = $1 AND source = '`+entity.IngestSourceWallet+`' AND kind = 'CLAWBACK' AND status = 'OPEN'
		  AND payload->'clawback'->>'original_ticket' = $2
		  AND EXISTS (SELECT 1 FROM transactions WHERE tenant_id = $1 AND external_transaction_id = $2 AND status <> '`+entity.TransactionStatusPending+`')
		ORDER BY created_at, id`, tenantID, ticket)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// MissedRecall names a trade with recorded recalls.
type MissedRecall struct {
	TenantID uuid.UUID
	Ticket   string
}

// MissedRecalls lists the trades that are split while a clawback of theirs is still OPEN for the given reason.
func (r *IngestFailureRepository) MissedRecalls(ctx context.Context, reason string) ([]MissedRecall, error) {
	rows, err := r.exec(ctx).Query(ctx, `
		SELECT DISTINCT f.tenant_id, t.external_transaction_id
		FROM ingest_failures f
		JOIN transactions t ON t.tenant_id = f.tenant_id AND t.external_transaction_id = f.payload->'clawback'->>'original_ticket'
		WHERE f.source = '`+entity.IngestSourceWallet+`' AND f.kind = 'CLAWBACK' AND f.status = 'OPEN' AND f.reason = $1
		  AND t.status <> '`+entity.TransactionStatusPending+`'`, reason)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[MissedRecall])
}

func (r *IngestFailureRepository) Find(ctx context.Context, id uuid.UUID) (*entity.IngestFailure, error) {
	return r.find(ctx, queryIngestFailureFind, id)
}

// FindForUpdate locks the row until commit.
func (r *IngestFailureRepository) FindForUpdate(ctx context.Context, id uuid.UUID) (*entity.IngestFailure, error) {
	return r.find(ctx, queryIngestFailureFind+` FOR UPDATE OF f`, id)
}

func (r *IngestFailureRepository) find(ctx context.Context, query string, id uuid.UUID) (*entity.IngestFailure, error) {
	var f entity.IngestFailure
	err := r.exec(ctx).QueryRow(ctx, query, id).Scan(&f.ID, &f.TenantID, &f.TenantCode, &f.Source, &f.Kind, &f.Ref, &f.StatementDate,
		&f.Payload, &f.Reason, &f.Status, &f.Attempts, &f.CreatedAt, &f.UpdatedAt, &f.ResolvedNote)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrIngestFailureNotFound
	}
	if err != nil {
		return nil, err
	}
	return &f, nil
}

// Close moves a failure to RESOLVED or IGNORED; adminID is nil when no admin was involved.
func (r *IngestFailureRepository) Close(ctx context.Context, id uuid.UUID, status, note string, adminID *uuid.UUID) error {
	_, err := r.exec(ctx).Exec(ctx, `
		UPDATE ingest_failures SET status = $2, resolved_note = $3, resolved_by = $4, resolved_at = NOW(), updated_at = NOW()
		WHERE id = $1`, id, status, note, adminID)
	return err
}

// MarkRefused counts one more failed attempt.
func (r *IngestFailureRepository) MarkRefused(ctx context.Context, id uuid.UUID, reason string) error {
	_, err := r.exec(ctx).Exec(ctx, `
		UPDATE ingest_failures SET attempts = attempts + 1, reason = $2, updated_at = NOW() WHERE id = $1`, id, reason)
	return err
}
