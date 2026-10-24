package repository_impl

import (
	"context"
	"errors"

	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/repository"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type transactionContextKey struct{}

func dbFor(ctx context.Context, fallback *gorm.DB) *gorm.DB {
	if tx, ok := ctx.Value(transactionContextKey{}).(*gorm.DB); ok {
		return tx.WithContext(ctx)
	}
	return fallback.WithContext(ctx)
}

func createOnce(ctx context.Context, db *gorm.DB, value any) (bool, error) {
	result := dbFor(ctx, db).Clauses(clause.OnConflict{DoNothing: true}).Create(value)
	return result.RowsAffected == 1, result.Error
}

func mapNotFound(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return repository.ErrNotFound
	}
	return err
}

type gormTransactionManager struct {
	db *gorm.DB
}

func NewTransactionManager(db *gorm.DB) repository.TransactionManager {
	return &gormTransactionManager{db: db}
}

func (m *gormTransactionManager) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	if _, exists := ctx.Value(transactionContextKey{}).(*gorm.DB); exists {
		return fn(ctx)
	}
	return m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(context.WithValue(ctx, transactionContextKey{}, tx))
	})
}
