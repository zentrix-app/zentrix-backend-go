package repository

import (
	"context"
	"errors"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/entity"
)

var ErrEffectiveAgreementNotFound = errors.New("effective commission agreement not found")

type CommissionRepository interface {
	FindEffectiveAgreement(ctx context.Context, agreementKey string, occurredAt time.Time) (*entity.CommissionAgreement, error)
	CreateTransaction(ctx context.Context, transaction *entity.CommissionTransaction) error
}

type ReconciliationRepository interface {
	CreateRunWithItems(ctx context.Context, run *entity.ReconciliationRun, items []entity.ReconciliationItem) error
}

// AuditLogBuilder is called while the repository serializes writers. This
// ensures the event is hashed against the actual latest persisted hash.
type AuditLogBuilder func(prevHash string) (*entity.AuditLog, error)

type AuditRepository interface {
	Append(ctx context.Context, build AuditLogBuilder) (*entity.AuditLog, error)
}
