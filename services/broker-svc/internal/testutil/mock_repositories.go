// Package testutil holds in-memory doubles for broker-svc tests.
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

var _ messaging.Publisher = (*MockPublisher)(nil)

type key struct {
	tenant uuid.UUID
	id     string
}

// MockStore is an in-memory service.Store that mirrors repository.Store: rows
// are scoped by tenant, SaveAccount fails on a missing row, and transactions
// run one at a time (standing in for row locks).
type MockStore struct {
	txMu sync.Mutex
	mu   sync.Mutex

	accounts    map[key]*entity.TradingAccount
	clients     map[key]entity.BrokerClient
	memberships map[key]uuid.UUID
	statements  []entity.StatementRecord

	Partners []entity.PartnerView
	FailWith error
}

func NewMockStore() *MockStore {
	return &MockStore{
		accounts:    map[key]*entity.TradingAccount{},
		clients:     map[key]entity.BrokerClient{},
		memberships: map[key]uuid.UUID{},
	}
}

// SetMembership links a broker client id to a tenant user (tenant_users.external_user_uuid).
func (s *MockStore) SetMembership(tenantID uuid.UUID, clientID string, tenantUserID uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.memberships[key{tenantID, clientID}] = tenantUserID
}

// Account returns a copy of the stored account, or nil.
func (s *MockStore) Account(tenantID uuid.UUID, accountNumber string) *entity.TradingAccount {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a, ok := s.accounts[key{tenantID, accountNumber}]; ok {
		cp := *a
		return &cp
	}
	return nil
}

// Statements returns copies of the recorded statement runs, oldest first.
func (s *MockStore) Statements() []entity.StatementRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]entity.StatementRecord(nil), s.statements...)
}

func (s *MockStore) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	s.txMu.Lock()
	defer s.txMu.Unlock()
	return fn(ctx)
}

func (s *MockStore) UpsertClient(_ context.Context, tenantID uuid.UUID, c entity.ClientUpsert, reportedAt time.Time) error {
	if s.FailWith != nil {
		return s.FailWith
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key{tenantID, c.ClientID}
	if existing, ok := s.clients[k]; ok && reportedAt.Before(existing.ReportedAt) {
		return nil
	}
	var code *string
	if c.PartnerCode != "" {
		code = &c.PartnerCode
	}
	s.clients[k] = entity.BrokerClient{TenantID: tenantID, ExternalClientID: c.ClientID, IsPartner: c.IsPartner, PartnerCode: code, ReportedAt: reportedAt}
	return nil
}

func (s *MockStore) FindAccount(_ context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error) {
	if s.FailWith != nil {
		return nil, s.FailWith
	}
	return s.Account(tenantID, accountNumber), nil
}

func (s *MockStore) FindAccountForUpdate(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error) {
	return s.FindAccount(ctx, tenantID, accountNumber)
}

func (s *MockStore) CreateAccountIfAbsent(_ context.Context, acc *entity.TradingAccount) (*entity.TradingAccount, error) {
	if s.FailWith != nil {
		return nil, s.FailWith
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key{acc.TenantID, acc.AccountNumber}
	if _, ok := s.accounts[k]; !ok {
		cp := *acc
		if cp.ID == uuid.Nil {
			cp.ID = uuid.New()
		}
		cp.CreatedAt, cp.UpdatedAt = time.Now().UTC(), time.Now().UTC()
		s.accounts[k] = &cp
	}
	out := *s.accounts[k]
	return &out, nil
}

func (s *MockStore) SaveAccount(_ context.Context, acc *entity.TradingAccount) error {
	if s.FailWith != nil {
		return s.FailWith
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, a := range s.accounts {
		if a.ID == acc.ID {
			cp := *acc
			cp.UpdatedAt = time.Now().UTC()
			s.accounts[k] = &cp
			return nil
		}
	}
	return repository.ErrTradingAccountNotFound
}

func (s *MockStore) FindMembershipByClient(_ context.Context, tenantID uuid.UUID, clientID string) (*uuid.UUID, error) {
	if s.FailWith != nil {
		return nil, s.FailWith
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if id, ok := s.memberships[key{tenantID, clientID}]; ok {
		return &id, nil
	}
	return nil, nil
}

func (s *MockStore) RecordStatement(_ context.Context, rec *entity.StatementRecord) error {
	if s.FailWith != nil {
		return s.FailWith
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statements = append(s.statements, *rec)
	return nil
}

func (s *MockStore) StatementHistory(_ context.Context, tenantID uuid.UUID, from string) (string, map[string]bool, error) {
	if s.FailWith != nil {
		return "", nil, s.FailWith
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	earliest := ""
	done := map[string]bool{}
	for _, rec := range s.statements {
		if rec.TenantID != tenantID {
			continue
		}
		if earliest == "" || rec.StatementDate < earliest {
			earliest = rec.StatementDate
		}
		ok := rec.Status == entity.StatementProcessed || rec.Status == entity.StatementPartial
		if ok && rec.StatementDate >= from {
			done[rec.StatementDate] = true
		}
	}
	return earliest, done, nil
}

func (s *MockStore) ListPartners(context.Context, uuid.UUID) ([]entity.PartnerView, error) {
	if s.FailWith != nil {
		return nil, s.FailWith
	}
	return append([]entity.PartnerView{}, s.Partners...), nil
}

// MockPublisher records rebate events published to event bus.
type MockPublisher struct {
	mu     sync.Mutex
	Events []contracts.RebateEvent
	Keys   []string
	Err    error
}

func NewMockPublisher() *MockPublisher {
	return &MockPublisher{}
}

func (p *MockPublisher) Publish(_ context.Context, topic, key string, payload []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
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

func (p *MockPublisher) Close() error { return nil }
