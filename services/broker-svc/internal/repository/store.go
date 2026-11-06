// Package repository implements service.Store on the shared PostgreSQL database.
package repository

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
)

// Store composes domain repositories into a unified facade.
type Store struct {
	TradingAccounts  TradingAccountRepository
	BrokerClients    BrokerClientRepository
	BrokerStatements BrokerStatementRepository
	TenantUsers      TenantUserRepository
	db               database.DBTX
}

// NewStore initializes a composite Store with default domain repository implementations.
// Preserves exact signature for compatibility with cmd/main.go.
func NewStore(db database.DBTX) *Store {
	return &Store{
		TradingAccounts:  NewTradingAccountRepository(db),
		BrokerClients:    NewBrokerClientRepository(db),
		BrokerStatements: NewBrokerStatementRepository(db),
		TenantUsers:      NewTenantUserRepository(db),
		db:               db,
	}
}

// NewCompositeStore builds a Store with explicitly provided domain repository instances.
func NewCompositeStore(
	tradingAccounts TradingAccountRepository,
	brokerClients BrokerClientRepository,
	brokerStatements BrokerStatementRepository,
	tenantUsers TenantUserRepository,
) *Store {
	return &Store{
		TradingAccounts:  tradingAccounts,
		BrokerClients:    brokerClients,
		BrokerStatements: brokerStatements,
		TenantUsers:      tenantUsers,
	}
}

// DB returns the underlying DBTX handle.
func (s *Store) DB() database.DBTX {
	return s.db
}

// UpsertClient delegates to BrokerClients.
func (s *Store) UpsertClient(ctx context.Context, tenantID uuid.UUID, c entity.ClientUpsert, reportedAt time.Time) error {
	return s.BrokerClients.UpsertClient(ctx, tenantID, c, reportedAt)
}

// FindAccount delegates to TradingAccounts.
func (s *Store) FindAccount(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error) {
	return s.TradingAccounts.FindAccount(ctx, tenantID, accountNumber)
}

// FindAccountForUpdate delegates to TradingAccounts.
func (s *Store) FindAccountForUpdate(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error) {
	return s.TradingAccounts.FindAccountForUpdate(ctx, tenantID, accountNumber)
}

// CreateAccountIfAbsent delegates to TradingAccounts.
func (s *Store) CreateAccountIfAbsent(ctx context.Context, acc *entity.TradingAccount) (*entity.TradingAccount, error) {
	return s.TradingAccounts.CreateAccountIfAbsent(ctx, acc)
}

// SaveAccount delegates to TradingAccounts.
func (s *Store) SaveAccount(ctx context.Context, acc *entity.TradingAccount) error {
	return s.TradingAccounts.SaveAccount(ctx, acc)
}

// FindMembershipByClient delegates to TenantUsers.
func (s *Store) FindMembershipByClient(ctx context.Context, tenantID uuid.UUID, clientID string) (*uuid.UUID, error) {
	return s.TenantUsers.FindMembershipByClient(ctx, tenantID, clientID)
}

// RecordStatement delegates to BrokerStatements.
func (s *Store) RecordStatement(ctx context.Context, rec *entity.StatementRecord) error {
	return s.BrokerStatements.RecordStatement(ctx, rec)
}

// ListPartners delegates to BrokerClients.
func (s *Store) ListPartners(ctx context.Context, tenantID uuid.UUID) ([]entity.PartnerView, error) {
	return s.BrokerClients.ListPartners(ctx, tenantID)
}
