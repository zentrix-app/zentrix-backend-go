package testutil

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/repository"
)

// Compile-time interface assertion checks.
var (
	_ repository.TransactionManager       = (*MockTransactionManager)(nil)
	_ repository.TradingAccountRepository = (*MockTradingAccountRepository)(nil)
	_ repository.BrokerClientRepository    = (*MockBrokerClientRepository)(nil)
	_ repository.BrokerStatementRepository = (*MockBrokerStatementRepository)(nil)
	_ repository.TenantUserRepository      = (*MockTenantUserRepository)(nil)
	_ messaging.Publisher                 = (*MockPublisher)(nil)
)

// ============================================================================
// 1. MockTransactionManager
// ============================================================================

// MockTransactionManager executes transaction closures inline by default.
type MockTransactionManager struct {
	WithinTransactionFn func(ctx context.Context, fn func(context.Context) error) error
}

// NewMockTransactionManager creates a MockTransactionManager instance.
func NewMockTransactionManager() *MockTransactionManager {
	return &MockTransactionManager{}
}

// WithinTransaction executes fn synchronously or delegates to WithinTransactionFn if set.
func (m *MockTransactionManager) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	if m.WithinTransactionFn != nil {
		return m.WithinTransactionFn(ctx, fn)
	}
	return fn(ctx)
}

// ============================================================================
// 2. MockTradingAccountRepository
// ============================================================================

// MockTradingAccountRepository is a thread-safe mock for repository.TradingAccountRepository.
type MockTradingAccountRepository struct {
	mu sync.RWMutex

	// Function pointer overrides
	FindAccountFn           func(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error)
	FindAccountForUpdateFn  func(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error)
	FindByIDFn              func(ctx context.Context, id uuid.UUID) (*entity.TradingAccount, error)
	CreateAccountIfAbsentFn func(ctx context.Context, acc *entity.TradingAccount) (*entity.TradingAccount, error)
	SaveAccountFn           func(ctx context.Context, acc *entity.TradingAccount) error
	SaveAccountAtomicFn     func(ctx context.Context, acc *entity.TradingAccount) error

	// In-memory state
	Accounts map[string]*entity.TradingAccount // Key: accountNumber
	Tenants  []uuid.UUID                       // Audit log of tenants seen during creation
	FailWith error
}

// NewMockTradingAccountRepository creates an initialized MockTradingAccountRepository.
func NewMockTradingAccountRepository() *MockTradingAccountRepository {
	return &MockTradingAccountRepository{
		Accounts: make(map[string]*entity.TradingAccount),
		Tenants:  make([]uuid.UUID, 0),
	}
}

// FindAccount returns (nil, nil) if the account is unknown, matching service.Store semantics.
func (m *MockTradingAccountRepository) FindAccount(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error) {
	if m.FindAccountFn != nil {
		return m.FindAccountFn(ctx, tenantID, accountNumber)
	}
	if m.FailWith != nil {
		return nil, m.FailWith
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if acc, ok := m.Accounts[accountNumber]; ok {
		cp := *acc
		return &cp, nil
	}
	return nil, nil
}

// FindAccountForUpdate returns ErrTradingAccountNotFound if the account is unknown.
func (m *MockTradingAccountRepository) FindAccountForUpdate(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error) {
	if m.FindAccountForUpdateFn != nil {
		return m.FindAccountForUpdateFn(ctx, tenantID, accountNumber)
	}
	if m.FailWith != nil {
		return nil, m.FailWith
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if acc, ok := m.Accounts[accountNumber]; ok {
		cp := *acc
		return &cp, nil
	}
	return nil, repository.ErrTradingAccountNotFound
}

// FindByID returns the account or ErrTradingAccountNotFound.
func (m *MockTradingAccountRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.TradingAccount, error) {
	if m.FindByIDFn != nil {
		return m.FindByIDFn(ctx, id)
	}
	if m.FailWith != nil {
		return nil, m.FailWith
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, acc := range m.Accounts {
		if acc.ID == id {
			cp := *acc
			return &cp, nil
		}
	}
	return nil, repository.ErrTradingAccountNotFound
}

// CreateAccountIfAbsent safely inserts acc if absent, or returns the existing row.
func (m *MockTradingAccountRepository) CreateAccountIfAbsent(ctx context.Context, acc *entity.TradingAccount) (*entity.TradingAccount, error) {
	if m.CreateAccountIfAbsentFn != nil {
		return m.CreateAccountIfAbsentFn(ctx, acc)
	}
	if m.FailWith != nil {
		return nil, m.FailWith
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.Tenants = append(m.Tenants, acc.TenantID)

	if existing, ok := m.Accounts[acc.AccountNumber]; ok {
		cp := *existing
		return &cp, nil
	}

	cp := *acc
	if cp.ID == uuid.Nil {
		cp.ID = uuid.New()
	}
	now := time.Now().UTC()
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = now
	}
	if cp.UpdatedAt.IsZero() {
		cp.UpdatedAt = now
	}
	m.Accounts[acc.AccountNumber] = &cp
	out := cp
	return &out, nil
}

// SaveAccount delegates to SaveAccountAtomic.
func (m *MockTradingAccountRepository) SaveAccount(ctx context.Context, acc *entity.TradingAccount) error {
	if m.SaveAccountFn != nil {
		return m.SaveAccountFn(ctx, acc)
	}
	return m.SaveAccountAtomic(ctx, acc)
}

// SaveAccountAtomic updates account fields guarded against owner conflict.
func (m *MockTradingAccountRepository) SaveAccountAtomic(ctx context.Context, acc *entity.TradingAccount) error {
	if m.SaveAccountAtomicFn != nil {
		return m.SaveAccountAtomicFn(ctx, acc)
	}
	if m.FailWith != nil {
		return m.FailWith
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, ok := m.Accounts[acc.AccountNumber]
	if !ok {
		for _, a := range m.Accounts {
			if a.ID == acc.ID {
				existing = a
				ok = true
				break
			}
		}
	}

	if !ok {
		// New account inserted directly via SaveAccount
		cp := *acc
		if cp.ID == uuid.Nil {
			cp.ID = uuid.New()
		}
		now := time.Now().UTC()
		if cp.CreatedAt.IsZero() {
			cp.CreatedAt = now
		}
		cp.UpdatedAt = now
		m.Accounts[acc.AccountNumber] = &cp
		return nil
	}

	// Owner conflict check matching database constraint
	if existing.ExternalClientID != nil && acc.ExternalClientID != nil && *existing.ExternalClientID != *acc.ExternalClientID {
		return repository.ErrAccountOwnerConflict
	}
	if existing.TenantUserID != nil && acc.TenantUserID != nil && *existing.TenantUserID != *acc.TenantUserID {
		return repository.ErrAccountOwnerConflict
	}

	if acc.TenantUserID != nil {
		existing.TenantUserID = acc.TenantUserID
	}
	if acc.ExternalClientID != nil {
		existing.ExternalClientID = acc.ExternalClientID
	}
	if acc.Platform != nil {
		existing.Platform = acc.Platform
	}
	existing.Status = acc.Status
	existing.UpdatedAt = time.Now().UTC()
	m.Accounts[existing.AccountNumber] = existing
	return nil
}

// ============================================================================
// 3. MockBrokerClientRepository
// ============================================================================

// MockBrokerClientRepository is a thread-safe mock for repository.BrokerClientRepository.
type MockBrokerClientRepository struct {
	mu sync.RWMutex

	UpsertClientFn            func(ctx context.Context, tenantID uuid.UUID, c entity.ClientUpsert, reportedAt time.Time) error
	FindByClientIDFn          func(ctx context.Context, tenantID uuid.UUID, clientID string) (*entity.BrokerClient, error)
	FindByClientIDForUpdateFn func(ctx context.Context, tenantID uuid.UUID, clientID string) (*entity.BrokerClient, error)
	ListPartnersFn            func(ctx context.Context, tenantID uuid.UUID) ([]entity.PartnerView, error)

	Clients  map[string]entity.BrokerClient // Key: clientID
	Partners []entity.PartnerView
	FailWith error
}

// NewMockBrokerClientRepository creates an initialized MockBrokerClientRepository.
func NewMockBrokerClientRepository() *MockBrokerClientRepository {
	return &MockBrokerClientRepository{
		Clients:  make(map[string]entity.BrokerClient),
		Partners: make([]entity.PartnerView, 0),
	}
}

// UpsertClient inserts or monotonically updates a broker client record.
func (m *MockBrokerClientRepository) UpsertClient(ctx context.Context, tenantID uuid.UUID, c entity.ClientUpsert, reportedAt time.Time) error {
	if m.UpsertClientFn != nil {
		return m.UpsertClientFn(ctx, tenantID, c, reportedAt)
	}
	if m.FailWith != nil {
		return m.FailWith
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	var code *string
	if c.PartnerCode != "" {
		code = &c.PartnerCode
	}
	now := time.Now().UTC()

	existing, exists := m.Clients[c.ClientID]
	if !exists {
		m.Clients[c.ClientID] = entity.BrokerClient{
			TenantID:         tenantID,
			ExternalClientID: c.ClientID,
			IsPartner:        c.IsPartner,
			PartnerCode:      code,
			ReportedAt:       reportedAt,
			CreatedAt:        now,
			UpdatedAt:        now,
		}
	} else {
		if reportedAt.After(existing.ReportedAt) || reportedAt.Equal(existing.ReportedAt) {
			existing.IsPartner = c.IsPartner
			existing.PartnerCode = code
			existing.ReportedAt = reportedAt
		}
		existing.UpdatedAt = now
		m.Clients[c.ClientID] = existing
	}
	return nil
}

// FindByClientID returns the client or ErrBrokerClientNotFound.
func (m *MockBrokerClientRepository) FindByClientID(ctx context.Context, tenantID uuid.UUID, clientID string) (*entity.BrokerClient, error) {
	if m.FindByClientIDFn != nil {
		return m.FindByClientIDFn(ctx, tenantID, clientID)
	}
	if m.FailWith != nil {
		return nil, m.FailWith
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if c, ok := m.Clients[clientID]; ok {
		cp := c
		return &cp, nil
	}
	return nil, repository.ErrBrokerClientNotFound
}

// FindByClientIDForUpdate delegates to FindByClientID.
func (m *MockBrokerClientRepository) FindByClientIDForUpdate(ctx context.Context, tenantID uuid.UUID, clientID string) (*entity.BrokerClient, error) {
	if m.FindByClientIDForUpdateFn != nil {
		return m.FindByClientIDForUpdateFn(ctx, tenantID, clientID)
	}
	return m.FindByClientID(ctx, tenantID, clientID)
}

// ListPartners returns a copy of the configured partners slice.
func (m *MockBrokerClientRepository) ListPartners(ctx context.Context, tenantID uuid.UUID) ([]entity.PartnerView, error) {
	if m.ListPartnersFn != nil {
		return m.ListPartnersFn(ctx, tenantID)
	}
	if m.FailWith != nil {
		return nil, m.FailWith
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]entity.PartnerView, len(m.Partners))
	copy(out, m.Partners)
	return out, nil
}

// ============================================================================
// 4. MockBrokerStatementRepository
// ============================================================================

// MockBrokerStatementRepository is a thread-safe mock for repository.BrokerStatementRepository.
type MockBrokerStatementRepository struct {
	mu sync.RWMutex

	RecordStatementFn func(ctx context.Context, rec *entity.StatementRecord) error
	FindByIDFn        func(ctx context.Context, id uuid.UUID) (*entity.StatementRecord, error)
	ListByTenantFn    func(ctx context.Context, tenantID uuid.UUID) ([]*entity.StatementRecord, error)

	Statements []*entity.StatementRecord
	FailWith   error
}

// NewMockBrokerStatementRepository creates an initialized MockBrokerStatementRepository.
func NewMockBrokerStatementRepository() *MockBrokerStatementRepository {
	return &MockBrokerStatementRepository{
		Statements: make([]*entity.StatementRecord, 0),
	}
}

// RecordStatement appends a copy of the statement record.
func (m *MockBrokerStatementRepository) RecordStatement(ctx context.Context, rec *entity.StatementRecord) error {
	if m.RecordStatementFn != nil {
		return m.RecordStatementFn(ctx, rec)
	}
	if m.FailWith != nil {
		return m.FailWith
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	cp := *rec
	if cp.ID == uuid.Nil {
		cp.ID = uuid.New()
	}
	if cp.ReceivedAt.IsZero() {
		cp.ReceivedAt = time.Now().UTC()
	}
	m.Statements = append(m.Statements, &cp)
	return nil
}

// FindByID returns the statement record or ErrBrokerStatementNotFound.
func (m *MockBrokerStatementRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.StatementRecord, error) {
	if m.FindByIDFn != nil {
		return m.FindByIDFn(ctx, id)
	}
	if m.FailWith != nil {
		return nil, m.FailWith
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, s := range m.Statements {
		if s.ID == id {
			cp := *s
			return &cp, nil
		}
	}
	return nil, repository.ErrBrokerStatementNotFound
}

// ListByTenant returns statements matching tenantID.
func (m *MockBrokerStatementRepository) ListByTenant(ctx context.Context, tenantID uuid.UUID) ([]*entity.StatementRecord, error) {
	if m.ListByTenantFn != nil {
		return m.ListByTenantFn(ctx, tenantID)
	}
	if m.FailWith != nil {
		return nil, m.FailWith
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []*entity.StatementRecord
	for _, s := range m.Statements {
		if s.TenantID == tenantID {
			cp := *s
			out = append(out, &cp)
		}
	}
	if out == nil {
		out = []*entity.StatementRecord{}
	}
	return out, nil
}

// ============================================================================
// 5. MockTenantUserRepository
// ============================================================================

// MockTenantUserRepository is a thread-safe mock for repository.TenantUserRepository.
type MockTenantUserRepository struct {
	mu sync.RWMutex

	FindMembershipByClientFn func(ctx context.Context, tenantID uuid.UUID, clientID string) (*uuid.UUID, error)
	FindByIDFn               func(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error)

	Memberships map[string]uuid.UUID // Key: clientID -> tenantUserID
	Users       map[uuid.UUID]*entity.TenantUser
	FailWith    error
}

// NewMockTenantUserRepository creates an initialized MockTenantUserRepository.
func NewMockTenantUserRepository() *MockTenantUserRepository {
	return &MockTenantUserRepository{
		Memberships: make(map[string]uuid.UUID),
		Users:       make(map[uuid.UUID]*entity.TenantUser),
	}
}

// FindMembershipByClient returns (*uuid.UUID, nil) or (nil, nil) if unknown.
func (m *MockTenantUserRepository) FindMembershipByClient(ctx context.Context, tenantID uuid.UUID, clientID string) (*uuid.UUID, error) {
	if m.FindMembershipByClientFn != nil {
		return m.FindMembershipByClientFn(ctx, tenantID, clientID)
	}
	if m.FailWith != nil {
		return nil, m.FailWith
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if id, ok := m.Memberships[clientID]; ok {
		cp := id
		return &cp, nil
	}
	return nil, nil
}

// FindByID returns the tenant user or ErrTenantUserNotFound.
func (m *MockTenantUserRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error) {
	if m.FindByIDFn != nil {
		return m.FindByIDFn(ctx, id)
	}
	if m.FailWith != nil {
		return nil, m.FailWith
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if u, ok := m.Users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, repository.ErrTenantUserNotFound
}

// SetMembership thread-safely associates a clientID with a tenantUserID.
func (m *MockTenantUserRepository) SetMembership(clientID string, tenantUserID uuid.UUID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Memberships[clientID] = tenantUserID
}

// SetUser thread-safely stores a tenant user record.
func (m *MockTenantUserRepository) SetUser(u *entity.TenantUser) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Users[u.ID] = u
}


// ============================================================================
// 6. MockStore (Composite service.Store)
// ============================================================================

// MockStore satisfies service.Store by composing all four domain mock repositories.
// It also provides direct map/slice aliases for compatibility with processor_test.go.
type MockStore struct {
	mu               sync.RWMutex
	TradingAccounts  *MockTradingAccountRepository
	BrokerClients    *MockBrokerClientRepository
	BrokerStatements *MockBrokerStatementRepository
	TenantUsers      *MockTenantUserRepository
	FailWith         error

	// Direct aliases for seamless test migration
	Accounts    map[string]*entity.TradingAccount
	Clients     map[string]entity.BrokerClient
	Memberships map[string]uuid.UUID
	Tenants     []uuid.UUID
}

// NewMockStore initializes a composite MockStore with clean mock repositories.
func NewMockStore() *MockStore {
	ta := NewMockTradingAccountRepository()
	bc := NewMockBrokerClientRepository()
	bs := NewMockBrokerStatementRepository()
	tu := NewMockTenantUserRepository()

	return &MockStore{
		TradingAccounts:  ta,
		BrokerClients:    bc,
		BrokerStatements: bs,
		TenantUsers:      tu,
		Accounts:         ta.Accounts,
		Clients:          bc.Clients,
		Memberships:      tu.Memberships,
		Tenants:          make([]uuid.UUID, 0),
	}
}

// UpsertClient delegates to BrokerClients.
func (s *MockStore) UpsertClient(ctx context.Context, tenantID uuid.UUID, c entity.ClientUpsert, reportedAt time.Time) error {
	if s.FailWith != nil {
		return s.FailWith
	}
	return s.BrokerClients.UpsertClient(ctx, tenantID, c, reportedAt)
}

// FindAccount delegates to TradingAccounts.
func (s *MockStore) FindAccount(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error) {
	if s.FailWith != nil {
		return nil, s.FailWith
	}
	return s.TradingAccounts.FindAccount(ctx, tenantID, accountNumber)
}

// FindAccountForUpdate delegates to TradingAccounts.
func (s *MockStore) FindAccountForUpdate(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error) {
	if s.FailWith != nil {
		return nil, s.FailWith
	}
	return s.TradingAccounts.FindAccountForUpdate(ctx, tenantID, accountNumber)
}

// CreateAccountIfAbsent delegates to TradingAccounts.
func (s *MockStore) CreateAccountIfAbsent(ctx context.Context, acc *entity.TradingAccount) (*entity.TradingAccount, error) {
	if s.FailWith != nil {
		return nil, s.FailWith
	}
	created, err := s.TradingAccounts.CreateAccountIfAbsent(ctx, acc)
	if err == nil {
		s.mu.Lock()
		s.Tenants = append(s.Tenants, acc.TenantID)
		s.mu.Unlock()
	}
	return created, err
}

// SaveAccount delegates to TradingAccounts.
func (s *MockStore) SaveAccount(ctx context.Context, acc *entity.TradingAccount) error {
	if s.FailWith != nil {
		return s.FailWith
	}
	return s.TradingAccounts.SaveAccount(ctx, acc)
}

// FindMembershipByClient delegates to TenantUsers.
func (s *MockStore) FindMembershipByClient(ctx context.Context, tenantID uuid.UUID, clientID string) (*uuid.UUID, error) {
	if s.FailWith != nil {
		return nil, s.FailWith
	}
	return s.TenantUsers.FindMembershipByClient(ctx, tenantID, clientID)
}

// RecordStatement delegates to BrokerStatements.
func (s *MockStore) RecordStatement(ctx context.Context, rec *entity.StatementRecord) error {
	if s.FailWith != nil {
		return s.FailWith
	}
	return s.BrokerStatements.RecordStatement(ctx, rec)
}

// ListPartners delegates to BrokerClients.
func (s *MockStore) ListPartners(ctx context.Context, tenantID uuid.UUID) ([]entity.PartnerView, error) {
	if s.FailWith != nil {
		return nil, s.FailWith
	}
	return s.BrokerClients.ListPartners(ctx, tenantID)
}

// Statements returns the underlying statements recorded in BrokerStatements.
func (s *MockStore) Statements() []*entity.StatementRecord {
	s.BrokerStatements.mu.RLock()
	defer s.BrokerStatements.mu.RUnlock()
	out := make([]*entity.StatementRecord, len(s.BrokerStatements.Statements))
	for i, stmt := range s.BrokerStatements.Statements {
		if stmt != nil {
			cp := *stmt
			out[i] = &cp
		}
	}
	return out
}

// ============================================================================
// 7. MockPublisher
// ============================================================================

// MockPublisher is a thread-safe test double implementing messaging.Publisher.
type MockPublisher struct {
	mu     sync.Mutex
	Events []contracts.RebateEvent
	Keys   []string
	Err    error
	Closed bool

	PublishFn func(ctx context.Context, topic string, key string, payload []byte) error
}

// NewMockPublisher creates an initialized MockPublisher.
func NewMockPublisher() *MockPublisher {
	return &MockPublisher{
		Events: make([]contracts.RebateEvent, 0),
		Keys:   make([]string, 0),
	}
}

// Publish stores the unmarshaled RebateEvent and key in thread-safe memory.
func (p *MockPublisher) Publish(ctx context.Context, topic, key string, payload []byte) error {
	if p.PublishFn != nil {
		return p.PublishFn(ctx, topic, key, payload)
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.Closed {
		return messaging.ErrPublisherClosed
	}
	if p.Err != nil {
		return p.Err
	}
	if topic != contracts.TopicRebateEvents {
		return errors.New("wrong topic " + topic)
	}

	var ev contracts.RebateEvent
	if err := json.Unmarshal(payload, &ev); err != nil {
		return err
	}

	p.Events = append(p.Events, ev)
	p.Keys = append(p.Keys, key)
	return nil
}

// Close marks the publisher as closed.
func (p *MockPublisher) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.Closed = true
	return nil
}
