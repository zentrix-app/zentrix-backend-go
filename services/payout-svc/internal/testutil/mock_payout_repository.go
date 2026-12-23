// Package testutil provides thread-safe mock doubles for payout-svc unit testing.
package testutil

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/repository"
)

var _ repository.PayoutRepository = (*MockPayoutRepository)(nil)

// MockPayoutRepository implements repository.PayoutRepository in memory with thread safety.
type MockPayoutRepository struct {
	mu       sync.RWMutex
	signerMu sync.Mutex
	payouts  map[uuid.UUID]*entity.TrackedPayout
	// withdrawals are wallet-svc's records, seeded with Request.
	withdrawals map[uuid.UUID]*entity.WithdrawalRecord
	// SignerLockCalls counts WithSignerLock entries.
	SignerLockCalls int

	FailClaim         error
	FailLock          error
	FailSetTxHash     error
	FailTransition    error
	FailNextBroadcast error
	FailTouch         error
	FailFindByID      error
	FailCountActive   error
	FailSumSigned     error
	FailTx            error
	FailWithdrawal    error
}

func NewMockPayoutRepository() *MockPayoutRepository {
	return &MockPayoutRepository{
		payouts:     make(map[uuid.UUID]*entity.TrackedPayout),
		withdrawals: make(map[uuid.UUID]*entity.WithdrawalRecord),
	}
}

func (m *MockPayoutRepository) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	if m.FailTx != nil {
		return m.FailTx
	}
	return fn(ctx)
}

func (m *MockPayoutRepository) Claim(ctx context.Context, p *entity.TrackedPayout) (*entity.TrackedPayout, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.FailClaim != nil {
		return nil, m.FailClaim
	}

	if existing, ok := m.payouts[p.WithdrawalID]; ok {
		cp := *existing
		return &cp, nil
	}

	created := &entity.TrackedPayout{
		WithdrawalID:   p.WithdrawalID,
		TenantID:       p.TenantID,
		TenantUserID:   p.TenantUserID,
		RecipientEmail: p.RecipientEmail,
		ToAddress:      p.ToAddress,
		Amount:         p.Amount,
		Fee:            p.Fee,
		ReceiveAmount:  p.ReceiveAmount,
		TxHash:         "",
		Status:         entity.StatusSigning,
		BroadcastAt:    p.UpdatedAt,
		UpdatedAt:      p.UpdatedAt,
	}
	m.payouts[p.WithdrawalID] = created

	cp := *created
	return &cp, nil
}

func (m *MockPayoutRepository) Lock(ctx context.Context, withdrawalID uuid.UUID) (*entity.TrackedPayout, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.FailLock != nil {
		return nil, m.FailLock
	}

	p, ok := m.payouts[withdrawalID]
	if !ok {
		return nil, repository.ErrPayoutNotFound
	}
	cp := *p
	return &cp, nil
}

func (m *MockPayoutRepository) SetSigned(ctx context.Context, withdrawalID uuid.UUID, tx entity.SignedTransfer, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.FailSetTxHash != nil {
		return m.FailSetTxHash
	}

	p, ok := m.payouts[withdrawalID]
	if !ok {
		return repository.ErrPayoutNotFound
	}
	if p.Status != entity.StatusSigning || p.TxHash != "" {
		return repository.ErrStateConflict
	}
	p.TxHash, p.ExpiresAt, p.VaultAddress, p.ChainID = tx.TxHash, &tx.ExpiresAt, tx.VaultAddress, tx.ChainID
	p.UpdatedAt = at
	return nil
}

func (m *MockPayoutRepository) Transition(ctx context.Context, withdrawalID uuid.UUID, t repository.Transition) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.FailTransition != nil {
		return m.FailTransition
	}

	p, ok := m.payouts[withdrawalID]
	if !ok {
		return repository.ErrPayoutNotFound
	}

	matched := false
	for _, from := range t.From {
		if p.Status == from {
			matched = true
			break
		}
	}
	if !matched {
		return repository.ErrStateConflict
	}

	p.Status = t.Status
	if t.BroadcastAt != nil {
		p.BroadcastAt = *t.BroadcastAt
	}
	if t.ConfirmedBlock != nil {
		p.ConfirmedBlock = t.ConfirmedBlock
	}
	if t.FailureReason != nil {
		p.FailureReason = t.FailureReason
	}
	p.UpdatedAt = t.At
	return nil
}

func (m *MockPayoutRepository) NextBroadcast(ctx context.Context, before, staleBefore time.Time) (*entity.TrackedPayout, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.FailNextBroadcast != nil {
		return nil, m.FailNextBroadcast
	}

	var oldest *entity.TrackedPayout
	for _, p := range m.payouts {
		if !p.UpdatedAt.Before(before) {
			continue
		}
		isEligible := p.Status == "BROADCAST" || (p.Status == entity.StatusSigning && p.TxHash != "" && p.UpdatedAt.Before(staleBefore))
		if !isEligible {
			continue
		}
		if oldest == nil || p.UpdatedAt.Before(oldest.UpdatedAt) {
			oldest = p
		}
	}

	if oldest == nil {
		return nil, nil
	}
	cp := *oldest
	return &cp, nil
}

func (m *MockPayoutRepository) Touch(ctx context.Context, withdrawalID uuid.UUID, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.FailTouch != nil {
		return m.FailTouch
	}

	p, ok := m.payouts[withdrawalID]
	if !ok {
		return repository.ErrPayoutNotFound
	}
	p.UpdatedAt = at
	return nil
}

func (m *MockPayoutRepository) FindByID(ctx context.Context, withdrawalID uuid.UUID) (*entity.TrackedPayout, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.FailFindByID != nil {
		return nil, m.FailFindByID
	}

	p, ok := m.payouts[withdrawalID]
	if !ok {
		return nil, repository.ErrPayoutNotFound
	}
	cp := *p
	return &cp, nil
}

func (m *MockPayoutRepository) FindWithdrawal(_ context.Context, id uuid.UUID) (*entity.WithdrawalRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.FailWithdrawal != nil {
		return nil, m.FailWithdrawal
	}
	w, ok := m.withdrawals[id]
	if !ok {
		return nil, repository.ErrWithdrawalNotFound
	}
	cp := *w
	return &cp, nil
}

// Request seeds the PENDING withdrawal that wallet-svc records before sending req, and returns req.
func (m *MockPayoutRepository) Request(req *entity.WithdrawalRequestEvent) *entity.WithdrawalRequestEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.withdrawals[req.WithdrawalID] = &entity.WithdrawalRecord{
		TenantID: req.TenantID, TenantUserID: req.TenantUserID, Amount: req.Amount, Fee: req.Fee,
		ReceiveAmount: req.ReceiveAmount, WalletAddress: req.ToAddress, Status: "PENDING",
	}
	return req
}

func (m *MockPayoutRepository) CountActive(ctx context.Context) (int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.FailCountActive != nil {
		return 0, m.FailCountActive
	}

	count := 0
	for _, p := range m.payouts {
		if p.Status == entity.StatusSigning || p.Status == "BROADCAST" {
			count++
		}
	}
	return count, nil
}

func (m *MockPayoutRepository) SumSignedSince(ctx context.Context, since time.Time) (decimal.Decimal, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.FailSumSigned != nil {
		return decimal.Zero, m.FailSumSigned
	}
	total := decimal.Zero
	for _, p := range m.payouts {
		if p.TxHash != "" && p.Status != "FAILED" && !p.BroadcastAt.Before(since) {
			total = total.Add(p.Amount)
		}
	}
	return total, nil
}

func (m *MockPayoutRepository) WithSignerLock(ctx context.Context, fn func(ctx context.Context) error) error {
	m.signerMu.Lock()
	defer m.signerMu.Unlock()
	m.SignerLockCalls++
	return fn(ctx)
}

// SetPayout manually seeds a payout for testing.
func (m *MockPayoutRepository) SetPayout(p *entity.TrackedPayout) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *p
	m.payouts[p.WithdrawalID] = &cp
}
