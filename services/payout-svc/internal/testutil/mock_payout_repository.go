package testutil

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/repository"
)

// MockPayoutRepository implements repository.PayoutRepository thread-safely in-memory for testing.
type MockPayoutRepository struct {
	mu          sync.RWMutex
	payouts     map[uuid.UUID]*entity.TrackedPayout
	findByIDErr error
}

// NewMockPayoutRepository creates a thread-safe MockPayoutRepository.
func NewMockPayoutRepository() *MockPayoutRepository {
	return &MockPayoutRepository{
		payouts: make(map[uuid.UUID]*entity.TrackedPayout),
	}
}

// SetFindByIDError injects an artificial error into FindByID (e.g. simulated DB failure).
func (m *MockPayoutRepository) SetFindByIDError(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.findByIDErr = err
}

// Create inserts or updates a payout transaction (matching ON CONFLICT semantics).
func (m *MockPayoutRepository) Create(ctx context.Context, item *entity.TrackedPayout) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	cp := *item
	if existing, ok := m.payouts[item.WithdrawalID]; ok {
		existing.TxHash = item.TxHash
		existing.Status = item.Status
		existing.BroadcastAt = item.BroadcastAt
		existing.UpdatedAt = item.UpdatedAt
		if item.ConfirmedBlock != nil {
			existing.ConfirmedBlock = item.ConfirmedBlock
		}
		if item.FailureReason != nil {
			existing.FailureReason = item.FailureReason
		}
		return nil
	}
	m.payouts[item.WithdrawalID] = &cp
	return nil
}

// UpdateStatus updates the status, confirmedBlock, failureReason, and updatedAt fields.
func (m *MockPayoutRepository) UpdateStatus(
	ctx context.Context,
	withdrawalID uuid.UUID,
	status string,
	confirmedBlock *int64,
	failureReason *string,
	updatedAt time.Time,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	item, ok := m.payouts[withdrawalID]
	if !ok {
		return repository.ErrPayoutNotFound
	}
	item.Status = status
	if confirmedBlock != nil {
		item.ConfirmedBlock = confirmedBlock
	}
	if failureReason != nil {
		item.FailureReason = failureReason
	}
	item.UpdatedAt = updatedAt
	return nil
}

// GetPendingBroadcast returns all payouts currently in BROADCAST status.
func (m *MockPayoutRepository) GetPendingBroadcast(ctx context.Context) ([]*entity.TrackedPayout, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var result []*entity.TrackedPayout
	for _, p := range m.payouts {
		if p.Status == contracts.WithdrawalStatusBroadcast || p.Status == "BROADCAST" {
			cp := *p
			result = append(result, &cp)
		}
	}
	return result, nil
}

// FindByID returns a payout by withdrawalID or repository.ErrPayoutNotFound if missing.
func (m *MockPayoutRepository) FindByID(ctx context.Context, withdrawalID uuid.UUID) (*entity.TrackedPayout, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.findByIDErr != nil {
		return nil, m.findByIDErr
	}

	item, ok := m.payouts[withdrawalID]
	if !ok {
		return nil, repository.ErrPayoutNotFound
	}
	cp := *item
	return &cp, nil
}

// GetAll returns a copy of all tracked payouts for inspection in tests.
func (m *MockPayoutRepository) GetAll() map[uuid.UUID]*entity.TrackedPayout {
	m.mu.RLock()
	defer m.mu.RUnlock()

	res := make(map[uuid.UUID]*entity.TrackedPayout, len(m.payouts))
	for k, v := range m.payouts {
		cp := *v
		res[k] = &cp
	}
	return res
}
