package repository

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
)

const (
	queryBrokerStatementInsert = `
		INSERT INTO broker_statements (
			id, tenant_id, statement_date, source, status,
			lines_total, lines_accepted, lines_rejected, error, received_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`
)

// BrokerStatementRepository audits daily broker statement processing runs.
type BrokerStatementRepository interface {
	RecordStatement(ctx context.Context, rec *entity.StatementRecord) error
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
