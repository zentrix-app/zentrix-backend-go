// Package repository implements service.Store on the shared PostgreSQL database.
package repository

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
)

// Store composes the domain repositories into service.Store.
type Store struct {
	TradingAccounts  TradingAccountRepository
	BrokerClients    BrokerClientRepository
	BrokerStatements BrokerStatementRepository
	TenantUsers      TenantUserRepository
	tx               database.Transactor
}

func NewStore(pool *pgxpool.Pool) *Store {
	s := &Store{
		TradingAccounts:  NewTradingAccountRepository(pool),
		BrokerClients:    NewBrokerClientRepository(pool),
		BrokerStatements: NewBrokerStatementRepository(pool),
		TenantUsers:      NewTenantUserRepository(pool),
	}
	if pool != nil {
		s.tx = pool
	}
	return s
}

// WithinTransaction runs fn in one transaction; repositories pick it up from ctx.
func (s *Store) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	return database.WithinTransaction(ctx, s.tx, fn)
}

func (s *Store) UpsertClient(ctx context.Context, tenantID uuid.UUID, c entity.ClientUpsert, reportedAt time.Time) error {
	return s.BrokerClients.UpsertClient(ctx, tenantID, c, reportedAt)
}

func (s *Store) FindAccount(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error) {
	return s.TradingAccounts.FindAccount(ctx, tenantID, accountNumber)
}

func (s *Store) FindAccountForUpdate(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error) {
	return s.TradingAccounts.FindAccountForUpdate(ctx, tenantID, accountNumber)
}

func (s *Store) CreateAccountIfAbsent(ctx context.Context, acc *entity.TradingAccount) (*entity.TradingAccount, error) {
	return s.TradingAccounts.CreateAccountIfAbsent(ctx, acc)
}

func (s *Store) SaveAccount(ctx context.Context, acc *entity.TradingAccount) error {
	return s.TradingAccounts.SaveAccount(ctx, acc)
}

func (s *Store) FindMembershipByClient(ctx context.Context, tenantID uuid.UUID, clientID string) (*uuid.UUID, error) {
	return s.TenantUsers.FindMembershipByClient(ctx, tenantID, clientID)
}

func (s *Store) RecordStatement(ctx context.Context, rec *entity.StatementRecord) error {
	return s.BrokerStatements.RecordStatement(ctx, rec)
}

func (s *Store) StatementHistory(ctx context.Context, tenantID uuid.UUID, from string) (string, map[string]bool, error) {
	return s.BrokerStatements.StatementHistory(ctx, tenantID, from)
}

func (s *Store) ListPartners(ctx context.Context, tenantID uuid.UUID) ([]entity.PartnerView, error) {
	return s.BrokerClients.ListPartners(ctx, tenantID)
}
