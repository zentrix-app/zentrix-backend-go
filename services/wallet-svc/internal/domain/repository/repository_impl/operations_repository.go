package repository_impl

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/repository"
	"gorm.io/gorm"
)

type commissionRepository struct{ db *gorm.DB }

func NewCommissionRepository(db *gorm.DB) repository.CommissionRepository {
	return &commissionRepository{db: db}
}

func (r *commissionRepository) FindEffectiveAgreement(
	ctx context.Context,
	agreementKey string,
	occurredAt time.Time,
) (*entity.CommissionAgreement, error) {
	var agreement entity.CommissionAgreement
	err := r.db.WithContext(ctx).
		Where("agreement_key = ? AND effective_from <= ? AND (effective_to IS NULL OR effective_to > ?)",
			agreementKey, occurredAt, occurredAt).
		Order("effective_from DESC, version DESC").
		First(&agreement).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, repository.ErrEffectiveAgreementNotFound
	}
	if err != nil {
		return nil, err
	}
	return &agreement, nil
}

func (r *commissionRepository) CreateTransaction(
	ctx context.Context,
	transaction *entity.CommissionTransaction,
) error {
	return r.db.WithContext(ctx).Create(transaction).Error
}

type reconciliationRepository struct{ db *gorm.DB }

func NewReconciliationRepository(db *gorm.DB) repository.ReconciliationRepository {
	return &reconciliationRepository{db: db}
}

func (r *reconciliationRepository) CreateRunWithItems(
	ctx context.Context,
	run *entity.ReconciliationRun,
	items []entity.ReconciliationItem,
) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if run.ID == uuid.Nil {
			run.ID = uuid.New()
		}
		if err := tx.Create(run).Error; err != nil {
			return err
		}
		for i := range items {
			if items[i].ID == uuid.Nil {
				items[i].ID = uuid.New()
			}
			items[i].RunID = run.ID
		}
		if len(items) == 0 {
			return nil
		}
		return tx.Create(&items).Error
	})
}

type auditRepository struct{ db *gorm.DB }

func NewAuditRepository(db *gorm.DB) repository.AuditRepository {
	return &auditRepository{db: db}
}

func (r *auditRepository) Append(
	ctx context.Context,
	build repository.AuditLogBuilder,
) (*entity.AuditLog, error) {
	var appended *entity.AuditLog
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Auth-svc uses PostgreSQL. The transaction-scoped lock prevents two
		// writers from deriving events from the same previous hash.
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", "audit_logs_hash_chain").Error; err != nil {
			return err
		}

		var latest entity.AuditLog
		prevHash := ""
		err := tx.Select("event_hash").
			Order("created_at DESC, id DESC").
			First(&latest).Error
		if err == nil {
			prevHash = latest.EventHash
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		event, err := build(prevHash)
		if err != nil {
			return err
		}
		if event.ID == uuid.Nil {
			event.ID = uuid.New()
		}
		if err := tx.Create(event).Error; err != nil {
			return err
		}
		appended = event
		return nil
	})
	return appended, err
}
