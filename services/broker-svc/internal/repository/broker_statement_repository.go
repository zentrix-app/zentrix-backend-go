package repository

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
)

// SQL query constants for broker statements.
const (
	queryBrokerStatementInsert = `
		INSERT INTO broker_statements (
			id, tenant_id, statement_date, source, status,
			lines_total, lines_accepted, lines_rejected, error, received_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`

	queryBrokerStatementFindByID = `
		SELECT id, tenant_id, statement_date, source, status,
		       lines_total, lines_accepted, lines_rejected, error, received_at
		FROM broker_statements
		WHERE id = $1
		LIMIT 1
	`

	queryBrokerStatementList = `
		SELECT id, tenant_id, statement_date, source, status,
		       lines_total, lines_accepted, lines_rejected, error, received_at
		FROM broker_statements
		WHERE tenant_id = $1
		ORDER BY received_at DESC
	`
)

// BrokerStatementRepository audits daily broker statement processing runs.
type BrokerStatementRepository interface {
	RecordStatement(ctx context.Context, rec *entity.StatementRecord) error
	FindByID(ctx context.Context, id uuid.UUID) (*entity.StatementRecord, error)
	ListByTenant(ctx context.Context, tenantID uuid.UUID) ([]*entity.StatementRecord, error)
}

type brokerStatementRepository struct {
	db database.DBTX
}

// NewBrokerStatementRepository creates a new BrokerStatementRepository instance.
func NewBrokerStatementRepository(db database.DBTX) BrokerStatementRepository {
	return &brokerStatementRepository{db: db}
}

func (r *brokerStatementRepository) RecordStatement(ctx context.Context, rec *entity.StatementRecord) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if rec.ID == uuid.Nil {
		rec.ID = uuid.New()
	}
	if rec.ReceivedAt.IsZero() {
		rec.ReceivedAt = time.Now().UTC()
	}

	_, err := executor.Exec(ctx, queryBrokerStatementInsert,
		rec.ID,
		rec.TenantID,
		rec.StatementDate,
		rec.Source,
		rec.Status,
		rec.LinesTotal,
		rec.LinesAccepted,
		rec.LinesRejected,
		rec.Error,
		rec.ReceivedAt,
	)
	return err
}

func (r *brokerStatementRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.StatementRecord, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	return scanBrokerStatement(executor.QueryRow(ctx, queryBrokerStatementFindByID, id))
}

func (r *brokerStatementRepository) ListByTenant(ctx context.Context, tenantID uuid.UUID) ([]*entity.StatementRecord, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	rows, err := executor.Query(ctx, queryBrokerStatementList, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*entity.StatementRecord
	for rows.Next() {
		rec, err := scanBrokerStatement(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if out == nil {
		out = []*entity.StatementRecord{}
	}
	return out, nil
}
