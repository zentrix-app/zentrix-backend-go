package testutil

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

// MockTransactionManager executes the transaction closure inline.
type MockTransactionManager struct {
	WithinTransactionFn func(ctx context.Context, fn func(context.Context) error) error
}

func (m *MockTransactionManager) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	if m.WithinTransactionFn != nil {
		return m.WithinTransactionFn(ctx, fn)
	}
	return fn(ctx)
}

// MockTenantUserRepository is a mock implementation of repository.TenantUserRepository.
type MockTenantUserRepository struct {
	repository.TreeHistoryRepository // unset methods panic

	IsActiveFn                func(ctx context.Context, id uuid.UUID) (bool, error)
	FindByIDFn                func(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error)
	FindByExternalUUIDFn      func(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error)
	FindByReferralCodeFn      func(ctx context.Context, tenantID uuid.UUID, referralCode string) (*entity.TenantUser, error)
	CreateFn                  func(ctx context.Context, user *entity.TenantUser) error
	PlaceFn                   func(ctx context.Context, user *entity.TenantUser) error
	FindByUserIDFn            func(ctx context.Context, tenantID uuid.UUID, userID uint64) (*entity.TenantUser, error)
	FindF0ByTenantFn          func(ctx context.Context, tenantID uuid.UUID) (*entity.TenantUser, error)
	FindChildrenFn            func(ctx context.Context, parentID uuid.UUID) ([]*entity.TenantUser, error)
	FindChildrenByParentIDsFn func(ctx context.Context, parentIDs []uuid.UUID) ([]*entity.TenantUser, error)
	FindUnlinkedByTenantFn    func(ctx context.Context, tenantID uuid.UUID) ([]*entity.TenantUser, error)
	IncomeFromFn              func(ctx context.Context, viewer *entity.TenantUser, members []*entity.TenantUser) (map[uuid.UUID]repository.TradeIncome, error)

	Rows        []*entity.TenantUser
	CreateCount int
}

func NewMockTenantUserRepository(rows ...*entity.TenantUser) *MockTenantUserRepository {
	return &MockTenantUserRepository{Rows: rows}
}

func (m *MockTenantUserRepository) IsActive(ctx context.Context, id uuid.UUID) (bool, error) {
	if m.IsActiveFn != nil {
		return m.IsActiveFn(ctx, id)
	}
	return true, nil
}

func (m *MockTenantUserRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error) {
	if m.FindByIDFn != nil {
		return m.FindByIDFn(ctx, id)
	}
	for _, r := range m.Rows {
		if r.ID == id {
			return r, nil
		}
	}
	return nil, repository.ErrTenantUserNotFound
}

func (m *MockTenantUserRepository) FindByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error) {
	if m.FindByExternalUUIDFn != nil {
		return m.FindByExternalUUIDFn(ctx, tenantID, externalUUID)
	}
	for _, r := range m.Rows {
		if r.TenantID == tenantID && r.ExternalUserUUID == externalUUID {
			return r, nil
		}
	}
	return nil, repository.ErrTenantUserNotFound
}

func (m *MockTenantUserRepository) FindByReferralCode(ctx context.Context, tenantID uuid.UUID, referralCode string) (*entity.TenantUser, error) {
	if m.FindByReferralCodeFn != nil {
		return m.FindByReferralCodeFn(ctx, tenantID, referralCode)
	}
	for _, r := range m.Rows {
		if r.TenantID == tenantID && r.ReferralCode != nil && strings.EqualFold(*r.ReferralCode, strings.TrimSpace(referralCode)) {
			return r, nil
		}
	}
	return nil, repository.ErrTenantUserNotFound
}

func (m *MockTenantUserRepository) Create(ctx context.Context, user *entity.TenantUser) error {
	if m.CreateFn != nil {
		return m.CreateFn(ctx, user)
	}
	m.CreateCount++
	m.Rows = append(m.Rows, user)
	return nil
}

func (m *MockTenantUserRepository) Place(ctx context.Context, user *entity.TenantUser) error {
	if m.PlaceFn != nil {
		return m.PlaceFn(ctx, user)
	}
	for i, existing := range m.Rows {
		if existing.ID == user.ID {
			m.Rows[i] = user
			return nil
		}
	}
	return nil
}

func (m *MockTenantUserRepository) FindByUserID(ctx context.Context, tenantID uuid.UUID, userID uint64) (*entity.TenantUser, error) {
	if m.FindByUserIDFn != nil {
		return m.FindByUserIDFn(ctx, tenantID, userID)
	}
	for _, r := range m.Rows {
		if r.TenantID == tenantID && r.UserID == userID {
			return r, nil
		}
	}
	return nil, repository.ErrTenantUserNotFound
}

func (m *MockTenantUserRepository) FindF0ByTenant(ctx context.Context, tenantID uuid.UUID) (*entity.TenantUser, error) {
	if m.FindF0ByTenantFn != nil {
		return m.FindF0ByTenantFn(ctx, tenantID)
	}
	for _, r := range m.Rows {
		if r.TenantID == tenantID && r.Role == entity.RoleF0 {
			return r, nil
		}
	}
	return nil, repository.ErrTenantUserNotFound
}

func (m *MockTenantUserRepository) FindChildren(ctx context.Context, parentID uuid.UUID) ([]*entity.TenantUser, error) {
	if m.FindChildrenFn != nil {
		return m.FindChildrenFn(ctx, parentID)
	}
	var out []*entity.TenantUser
	for _, r := range m.Rows {
		if r.ParentTenantUserID != nil && *r.ParentTenantUserID == parentID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *MockTenantUserRepository) FindChildrenByParentIDs(ctx context.Context, parentIDs []uuid.UUID) ([]*entity.TenantUser, error) {
	if m.FindChildrenByParentIDsFn != nil {
		return m.FindChildrenByParentIDsFn(ctx, parentIDs)
	}
	if len(parentIDs) == 0 {
		return nil, nil
	}
	idMap := make(map[uuid.UUID]bool, len(parentIDs))
	for _, id := range parentIDs {
		idMap[id] = true
	}
	var out []*entity.TenantUser
	for _, r := range m.Rows {
		if r.ParentTenantUserID != nil && idMap[*r.ParentTenantUserID] {
			out = append(out, r)
		}
	}
	return out, nil
}

// PositionAt answers with the current position: the mock keeps no history.
func (m *MockTenantUserRepository) PositionAt(ctx context.Context, id uuid.UUID, _ time.Time) (*entity.TreePosition, error) {
	tu, err := m.FindByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return &entity.TreePosition{Role: tu.Role, ParentTenantUserID: tu.ParentTenantUserID, LinkedAt: tu.LinkedAt}, nil
}

func (m *MockTenantUserRepository) F0At(ctx context.Context, tenantID uuid.UUID, _ time.Time) (uuid.UUID, error) {
	f0, err := m.FindF0ByTenant(ctx, tenantID)
	if err != nil {
		return uuid.Nil, err
	}
	return f0.ID, nil
}

func (m *MockTenantUserRepository) LockTree(context.Context, uuid.UUID) error { return nil }

// LoadTotals keeps whatever totals the test put on its members.
func (m *MockTenantUserRepository) LoadTotals(context.Context, ...*entity.TenantUser) error {
	return nil
}

func (m *MockTenantUserRepository) LoadViewerIncome(context.Context, *entity.TenantUser, ...*entity.TenantUser) error {
	return nil
}

func (m *MockTenantUserRepository) IncomeFrom(ctx context.Context, viewer *entity.TenantUser, members []*entity.TenantUser) (map[uuid.UUID]repository.TradeIncome, error) {
	if m.IncomeFromFn != nil {
		return m.IncomeFromFn(ctx, viewer, members)
	}
	return nil, nil
}

func (m *MockTenantUserRepository) FindUnlinkedByTenant(ctx context.Context, tenantID uuid.UUID) ([]*entity.TenantUser, error) {
	if m.FindUnlinkedByTenantFn != nil {
		return m.FindUnlinkedByTenantFn(ctx, tenantID)
	}
	var out []*entity.TenantUser
	for _, r := range m.Rows {
		if r.TenantID == tenantID && r.ParentTenantUserID == nil && r.Role == entity.RoleF2 {
			out = append(out, r)
		}
	}
	return out, nil
}

// MockWalletRepository is an in-memory repository.WalletRepository; Fn fields override methods.
// Like the DB CHECKs, negative pending/withdrawn returns ErrBalanceInvariant. Reads return copies.
type MockWalletRepository struct {
	FindByTenantUserFn     func(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error)
	GetOrCreateFn          func(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error)
	GetOrCreateForUpdateFn func(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error)
	AdjustBalancesFn       func(ctx context.Context, walletID uuid.UUID, availDelta, pendDelta, withDelta decimal.Decimal) (*entity.WalletAccount, error)
	ApplyDeltasFn          func(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string, availDelta, heldDelta decimal.Decimal) (*entity.WalletAccount, error)
	CreateLedgerFn         func(ctx context.Context, ledger *entity.WalletLedger) error
	ListLedgersFn          func(ctx context.Context, walletAccountID uuid.UUID, limit, offset int) ([]entity.WalletLedger, error)

	mu      sync.Mutex
	Wallets map[uuid.UUID]*entity.WalletAccount // keyed by wallet ID
	Ledgers []*entity.WalletLedger

	Adjustments []*entity.WalletAdjustment
}

func (m *MockWalletRepository) ListLedgerPage(ctx context.Context, walletAccountID uuid.UUID, limit, offset int) ([]entity.LedgerEntry, int64, error) {
	rows, err := m.ListLedgers(ctx, walletAccountID, limit, offset)
	entries := make([]entity.LedgerEntry, len(rows))
	for i, l := range rows {
		entries[i].WalletLedger = l
	}
	return entries, int64(len(entries)), err
}

func (m *MockWalletRepository) SetFreeze(_ context.Context, walletID uuid.UUID, f *repository.WalletFreeze) (*entity.WalletAccount, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.Wallets[walletID]
	if !ok {
		return nil, repository.ErrWalletNotFound
	}
	w.Status, w.FrozenReason = entity.WalletStatusActive, nil
	if f != nil {
		w.Status, w.FrozenReason = entity.WalletStatusFrozen, &f.Reason
	}
	cp := *w
	return &cp, nil
}

func (m *MockWalletRepository) FindAdjustment(_ context.Context, tenantID uuid.UUID, idempotencyKey string) (*entity.WalletAdjustment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.Adjustments {
		if a.TenantID == tenantID && a.IdempotencyKey == idempotencyKey {
			return a, nil
		}
	}
	return nil, nil
}

func (m *MockWalletRepository) CreateAdjustment(_ context.Context, a *entity.WalletAdjustment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Adjustments = append(m.Adjustments, a)
	return nil
}

// NewMockWalletRepository returns an in-memory wallet repository seeded with wallets.
func NewMockWalletRepository(wallets ...*entity.WalletAccount) *MockWalletRepository {
	m := &MockWalletRepository{}
	for _, w := range wallets {
		m.Add(w)
	}
	return m
}

// Add stores w as-is (tests may keep the pointer to inspect balances later).
func (m *MockWalletRepository) Add(w *entity.WalletAccount) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Wallets == nil {
		m.Wallets = make(map[uuid.UUID]*entity.WalletAccount)
	}
	m.Wallets[w.ID] = w
}

// ByTenantUser returns the stored wallet of a user, or nil. It is a test helper.
func (m *MockWalletRepository) ByTenantUser(tenantUserID uuid.UUID) *entity.WalletAccount {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.findLocked(uuid.Nil, tenantUserID, "")
}

// findLocked matches on tenantUserID and, when non-zero, tenantID and currency.
func (m *MockWalletRepository) findLocked(tenantID, tenantUserID uuid.UUID, currency string) *entity.WalletAccount {
	for _, w := range m.Wallets {
		if w.TenantUserID != tenantUserID {
			continue
		}
		if tenantID != uuid.Nil && w.TenantID != tenantID {
			continue
		}
		if currency != "" && w.Currency != "" && w.Currency != currency {
			continue
		}
		return w
	}
	return nil
}

func (m *MockWalletRepository) getOrCreateLocked(tenantID, tenantUserID uuid.UUID, currency string) *entity.WalletAccount {
	if w := m.findLocked(tenantID, tenantUserID, currency); w != nil {
		return w
	}
	now := time.Now().UTC()
	w := &entity.WalletAccount{
		ID:           uuid.New(),
		TenantID:     tenantID,
		TenantUserID: tenantUserID,
		Currency:     currency,
		Status:       entity.WalletStatusActive,
		RowVersion:   1,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if m.Wallets == nil {
		m.Wallets = make(map[uuid.UUID]*entity.WalletAccount)
	}
	m.Wallets[w.ID] = w
	return w
}

func (m *MockWalletRepository) adjustLocked(w *entity.WalletAccount, availDelta, pendDelta, withDelta decimal.Decimal) (*entity.WalletAccount, error) {
	newPend := w.PendingBalance.Add(pendDelta)
	newWith := w.TotalWithdrawn.Add(withDelta)
	if newPend.IsNegative() || newWith.IsNegative() {
		return nil, repository.ErrBalanceInvariant
	}
	w.AvailableBalance = w.AvailableBalance.Add(availDelta)
	w.PendingBalance = newPend
	w.TotalWithdrawn = newWith
	w.RowVersion++
	w.UpdatedAt = time.Now().UTC()
	cp := *w
	return &cp, nil
}

func (m *MockWalletRepository) FindByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error) {
	if m.FindByTenantUserFn != nil {
		return m.FindByTenantUserFn(ctx, tenantID, tenantUserID, currency)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if w := m.findLocked(tenantID, tenantUserID, currency); w != nil {
		cp := *w
		return &cp, nil
	}
	return nil, repository.ErrWalletNotFound
}

func (m *MockWalletRepository) GetOrCreate(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error) {
	if m.GetOrCreateFn != nil {
		return m.GetOrCreateFn(ctx, tenantID, tenantUserID, currency)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *m.getOrCreateLocked(tenantID, tenantUserID, currency)
	return &cp, nil
}

func (m *MockWalletRepository) GetOrCreateForUpdate(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error) {
	if m.GetOrCreateForUpdateFn != nil {
		return m.GetOrCreateForUpdateFn(ctx, tenantID, tenantUserID, currency)
	}
	return m.GetOrCreate(ctx, tenantID, tenantUserID, currency)
}

func (m *MockWalletRepository) AdjustBalances(ctx context.Context, walletID uuid.UUID, availDelta, pendDelta, withDelta decimal.Decimal) (*entity.WalletAccount, error) {
	if m.AdjustBalancesFn != nil {
		return m.AdjustBalancesFn(ctx, walletID, availDelta, pendDelta, withDelta)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.Wallets[walletID]
	if !ok {
		return nil, repository.ErrWalletNotFound
	}
	return m.adjustLocked(w, availDelta, pendDelta, withDelta)
}

func (m *MockWalletRepository) ApplyDeltas(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string, availDelta, heldDelta decimal.Decimal) (*entity.WalletAccount, error) {
	if m.ApplyDeltasFn != nil {
		return m.ApplyDeltasFn(ctx, tenantID, tenantUserID, currency, availDelta, heldDelta)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.getOrCreateLocked(tenantID, tenantUserID, currency)
	held := w.HeldBalance.Add(heldDelta)
	if held.IsNegative() {
		return nil, repository.ErrBalanceInvariant
	}
	w.HeldBalance = held
	return m.adjustLocked(w, availDelta, decimal.Zero, decimal.Zero)
}

func (m *MockWalletRepository) CreateLedger(ctx context.Context, ledger *entity.WalletLedger) error {
	if m.CreateLedgerFn != nil {
		return m.CreateLedgerFn(ctx, ledger)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Ledgers = append(m.Ledgers, ledger)
	return nil
}

func (m *MockWalletRepository) ListLedgers(ctx context.Context, walletAccountID uuid.UUID, limit, offset int) ([]entity.WalletLedger, error) {
	if m.ListLedgersFn != nil {
		return m.ListLedgersFn(ctx, walletAccountID, limit, offset)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []entity.WalletLedger
	for _, l := range m.Ledgers {
		if l.WalletAccountID == walletAccountID {
			out = append(out, *l)
		}
	}
	if offset > 0 {
		if offset >= len(out) {
			return nil, nil
		}
		out = out[offset:]
	}
	if limit > 0 && limit < len(out) {
		out = out[:limit]
	}
	return out, nil
}

// MockUserWalletRepository is a mock implementation of repository.UserWalletRepository.
type MockUserWalletRepository struct {
	repository.UserWalletRepository // unset methods panic

	FindByIDFn          func(ctx context.Context, id uuid.UUID) (*entity.UserWallet, error)
	FindByTenantUserFn  func(ctx context.Context, tenantID, tenantUserID uuid.UUID) ([]*entity.UserWallet, error)
	FindActiveDefaultFn func(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.UserWallet, error)
	FindByAddressFn     func(ctx context.Context, tenantID, tenantUserID uuid.UUID, address string) (*entity.UserWallet, error)
	CreateFn            func(ctx context.Context, w *entity.UserWallet) error
	UpdateFn            func(ctx context.Context, w *entity.UserWallet) error
	ClearDefaultsFn     func(ctx context.Context, tenantID, tenantUserID, exceptWalletID uuid.UUID) error
	LockByTenantUserFn  func(ctx context.Context, tenantID, tenantUserID uuid.UUID) error

	Wallets []*entity.UserWallet
}

func NewMockUserWalletRepository(wallets ...*entity.UserWallet) *MockUserWalletRepository {
	return &MockUserWalletRepository{Wallets: wallets}
}

func (m *MockUserWalletRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.UserWallet, error) {
	if m.FindByIDFn != nil {
		return m.FindByIDFn(ctx, id)
	}
	for _, w := range m.Wallets {
		if w.ID == id {
			return w, nil
		}
	}
	return nil, repository.ErrWalletNotFound
}

func (m *MockUserWalletRepository) FindByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID) ([]*entity.UserWallet, error) {
	if m.FindByTenantUserFn != nil {
		return m.FindByTenantUserFn(ctx, tenantID, tenantUserID)
	}
	var out []*entity.UserWallet
	for _, w := range m.Wallets {
		if w.TenantID == tenantID && w.TenantUserID == tenantUserID {
			out = append(out, w)
		}
	}
	return out, nil
}

func (m *MockUserWalletRepository) FindActiveDefault(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.UserWallet, error) {
	if m.FindActiveDefaultFn != nil {
		return m.FindActiveDefaultFn(ctx, tenantID, tenantUserID)
	}
	for _, w := range m.Wallets {
		if w.TenantID == tenantID && w.TenantUserID == tenantUserID && w.Status == entity.UserWalletStatusActive && w.IsDefault {
			return w, nil
		}
	}
	for _, w := range m.Wallets {
		if w.TenantID == tenantID && w.TenantUserID == tenantUserID && w.Status == entity.UserWalletStatusActive {
			return w, nil
		}
	}
	return nil, repository.ErrWalletNotFound
}

func (m *MockUserWalletRepository) FindByAddress(ctx context.Context, tenantID, tenantUserID uuid.UUID, address string) (*entity.UserWallet, error) {
	if m.FindByAddressFn != nil {
		return m.FindByAddressFn(ctx, tenantID, tenantUserID, address)
	}
	for _, w := range m.Wallets {
		if w.TenantID == tenantID && w.TenantUserID == tenantUserID && strings.EqualFold(w.WalletAddress, address) {
			return w, nil
		}
	}
	return nil, nil
}

func (m *MockUserWalletRepository) HasOtherVerified(_ context.Context, tenantID, tenantUserID, walletID uuid.UUID) (bool, error) {
	for _, w := range m.Wallets {
		if w.TenantID == tenantID && w.TenantUserID == tenantUserID && w.ID != walletID && (w.VerifiedAt != nil || w.Status == entity.UserWalletStatusActive) {
			return true, nil
		}
	}
	return false, nil
}

func (m *MockUserWalletRepository) Create(ctx context.Context, w *entity.UserWallet) error {
	if m.CreateFn != nil {
		return m.CreateFn(ctx, w)
	}
	m.Wallets = append(m.Wallets, w)
	return nil
}

func (m *MockUserWalletRepository) Update(ctx context.Context, w *entity.UserWallet) error {
	if m.UpdateFn != nil {
		return m.UpdateFn(ctx, w)
	}
	for i, existing := range m.Wallets {
		if existing.ID == w.ID {
			m.Wallets[i] = w
			return nil
		}
	}
	return nil
}

func (m *MockUserWalletRepository) ClearDefaults(ctx context.Context, tenantID, tenantUserID, exceptWalletID uuid.UUID) error {
	if m.ClearDefaultsFn != nil {
		return m.ClearDefaultsFn(ctx, tenantID, tenantUserID, exceptWalletID)
	}
	for _, w := range m.Wallets {
		if w.TenantID == tenantID && w.TenantUserID == tenantUserID && w.ID != exceptWalletID {
			w.IsDefault = false
		}
	}
	return nil
}

func (m *MockUserWalletRepository) LockByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID) error {
	if m.LockByTenantUserFn != nil {
		return m.LockByTenantUserFn(ctx, tenantID, tenantUserID)
	}
	return nil
}

// MockWalletOtpRepository is a mock implementation of repository.WalletOtpRepository.
type MockWalletOtpRepository struct {
	FindLatestActiveFn func(ctx context.Context, userWalletID uuid.UUID) (*entity.WalletOtp, error)
	CreateFn           func(ctx context.Context, otp *entity.WalletOtp) error
	UpdateFn           func(ctx context.Context, otp *entity.WalletOtp) error

	Otps []*entity.WalletOtp
}

func NewMockWalletOtpRepository(otps ...*entity.WalletOtp) *MockWalletOtpRepository {
	return &MockWalletOtpRepository{Otps: otps}
}

// UsageSince counts every stored code, as if they all belonged to one member.
func (m *MockWalletOtpRepository) UsageSince(_ context.Context, _, _ uuid.UUID, since time.Time) (repository.OtpUsage, error) {
	var u repository.OtpUsage
	for _, o := range m.Otps {
		if !o.CreatedAt.After(since) {
			continue
		}
		u.Codes++
		u.FailedAttempts += o.FailedAttempts
		if u.LastSentAt == nil || o.CreatedAt.After(*u.LastSentAt) {
			u.LastSentAt = &o.CreatedAt
		}
	}
	return u, nil
}

func (m *MockWalletOtpRepository) FindLatestActive(ctx context.Context, userWalletID uuid.UUID) (*entity.WalletOtp, error) {
	if m.FindLatestActiveFn != nil {
		return m.FindLatestActiveFn(ctx, userWalletID)
	}
	now := time.Now().UTC()
	for i := len(m.Otps) - 1; i >= 0; i-- {
		o := m.Otps[i]
		if o.UserWalletID == userWalletID && o.UsedAt == nil && o.ExpiresAt.After(now) {
			return o, nil
		}
	}
	return nil, repository.ErrOtpExpired
}

func (m *MockWalletOtpRepository) Create(ctx context.Context, otp *entity.WalletOtp) error {
	if m.CreateFn != nil {
		return m.CreateFn(ctx, otp)
	}
	m.Otps = append(m.Otps, otp)
	return nil
}

func (m *MockWalletOtpRepository) Update(ctx context.Context, otp *entity.WalletOtp) error {
	if m.UpdateFn != nil {
		return m.UpdateFn(ctx, otp)
	}
	for i, existing := range m.Otps {
		if existing.ID == otp.ID {
			m.Otps[i] = otp
			return nil
		}
	}
	return nil
}

// MockWithdrawalRepository is a mock implementation of repository.WithdrawalRepository.
type MockWithdrawalRepository struct {
	SumUnapprovedSinceFn   func(ctx context.Context, tenantID, tenantUserID uuid.UUID, since time.Time) (decimal.Decimal, error)
	FindByIDFn             func(ctx context.Context, id uuid.UUID) (*entity.Withdrawal, error)
	FindByIDForUpdateFn    func(ctx context.Context, id uuid.UUID) (*entity.Withdrawal, error)
	FindByIdempotencyKeyFn func(ctx context.Context, tenantID uuid.UUID, key string) (*entity.Withdrawal, error)
	CreateFn               func(ctx context.Context, w *entity.Withdrawal) error
	ListByTenantUserIDFn   func(ctx context.Context, tenantID, tenantUserID uuid.UUID, limit, offset int) ([]entity.Withdrawal, error)
	CountByTenantUserIDFn  func(ctx context.Context, tenantID, tenantUserID uuid.UUID) (int64, error)
	TransitionStatusFn     func(ctx context.Context, id uuid.UUID, from []string, t repository.WithdrawalTransition) error
	RecordBroadcastFn      func(ctx context.Context, id uuid.UUID, txHash *string, broadcastAt time.Time) error

	KYC bool // every member's identity check
}

func (m *MockWithdrawalRepository) HasInFlight(context.Context, uuid.UUID, uuid.UUID) (bool, error) {
	return false, nil
}

func (m *MockWithdrawalRepository) KYCApproved(context.Context, uuid.UUID) (bool, error) {
	return m.KYC, nil
}

func (m *MockWithdrawalRepository) SumUnapprovedSince(ctx context.Context, tenantID, tenantUserID uuid.UUID, since time.Time) (decimal.Decimal, error) {
	if m.SumUnapprovedSinceFn != nil {
		return m.SumUnapprovedSinceFn(ctx, tenantID, tenantUserID, since)
	}
	return decimal.Zero, nil
}

func (m *MockWithdrawalRepository) ListByTenantUserID(ctx context.Context, tenantID, tenantUserID uuid.UUID, limit, offset int) ([]entity.Withdrawal, error) {
	if m.ListByTenantUserIDFn != nil {
		return m.ListByTenantUserIDFn(ctx, tenantID, tenantUserID, limit, offset)
	}
	return []entity.Withdrawal{}, nil
}

func (m *MockWithdrawalRepository) CountByTenantUserID(ctx context.Context, tenantID, tenantUserID uuid.UUID) (int64, error) {
	if m.CountByTenantUserIDFn != nil {
		return m.CountByTenantUserIDFn(ctx, tenantID, tenantUserID)
	}
	return 0, nil
}

func (m *MockWithdrawalRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.Withdrawal, error) {
	if m.FindByIDFn != nil {
		return m.FindByIDFn(ctx, id)
	}
	return nil, repository.ErrWithdrawalNotFound
}

func (m *MockWithdrawalRepository) FindByIDForUpdate(ctx context.Context, id uuid.UUID) (*entity.Withdrawal, error) {
	if m.FindByIDForUpdateFn != nil {
		return m.FindByIDForUpdateFn(ctx, id)
	}
	return m.FindByID(ctx, id)
}

func (m *MockWithdrawalRepository) FindByIdempotencyKey(ctx context.Context, tenantID uuid.UUID, key string) (*entity.Withdrawal, error) {
	if m.FindByIdempotencyKeyFn != nil {
		return m.FindByIdempotencyKeyFn(ctx, tenantID, key)
	}
	return nil, nil
}

func (m *MockWithdrawalRepository) Create(ctx context.Context, w *entity.Withdrawal) error {
	if m.CreateFn != nil {
		return m.CreateFn(ctx, w)
	}
	return nil
}

func (m *MockWithdrawalRepository) TransitionStatus(ctx context.Context, id uuid.UUID, from []string, t repository.WithdrawalTransition) error {
	if m.TransitionStatusFn != nil {
		return m.TransitionStatusFn(ctx, id, from, t)
	}
	return nil
}

func (m *MockWithdrawalRepository) RecordBroadcast(ctx context.Context, id uuid.UUID, txHash *string, broadcastAt time.Time) error {
	if m.RecordBroadcastFn != nil {
		return m.RecordBroadcastFn(ctx, id, txHash, broadcastAt)
	}
	return nil
}

// MockTransactionRepository is a mock implementation of repository.TransactionRepository.
type MockTransactionRepository struct {
	FindByIDFn                  func(ctx context.Context, id uuid.UUID) (*entity.Transaction, error)
	FindByExternalIDFn          func(ctx context.Context, tenantID uuid.UUID, externalID string) (*entity.Transaction, error)
	ListClawbacksFn             func(ctx context.Context, tenantID uuid.UUID, originalID uuid.UUID) ([]*entity.Transaction, error)
	GetLatestClawbackFn         func(ctx context.Context, tenantID uuid.UUID) (*entity.Transaction, error)
	GetLatestClawbackByUsersFn  func(ctx context.Context, tenantID, viewerID uuid.UUID, tenantUserIDs []uuid.UUID) (*entity.Transaction, error)
	GetLatestDownlineTicketFn   func(ctx context.Context, tenantID, f1ID uuid.UUID) (string, error)
	ListTradesFilteredFn        func(ctx context.Context, tenantID uuid.UUID, scopeUserIDs []uuid.UUID, allTenant bool, filter repository.TransactionListFilter, limit, offset int) ([]*repository.TransactionWithAccount, int64, error)
	GetTradingAccountNumberFn   func(ctx context.Context, tradingAccountID uuid.UUID) (string, error)
	CreateFn                    func(ctx context.Context, tx *entity.Transaction) error
	SumClawbackUsdFn            func(ctx context.Context, originalTxID uuid.UUID) (decimal.Decimal, error)
	UpdateStatusFn              func(ctx context.Context, id uuid.UUID, status string) error
	GetPeriodVolumeSumFn        func(ctx context.Context, tenantID uuid.UUID, from, to time.Time) (decimal.Decimal, error)
	GetPeriodVolumeSumByUsersFn func(ctx context.Context, tenantID, viewerID uuid.UUID, tenantUserIDs []uuid.UUID, from, to time.Time) (decimal.Decimal, error)
	GetNetworkReportFn          func(ctx context.Context, tenantID uuid.UUID, from, to time.Time) (*dto.NetworkReportDTO, error)
}

func (m *MockTransactionRepository) GetNetworkReport(ctx context.Context, tenantID uuid.UUID, from, to time.Time) (*dto.NetworkReportDTO, error) {
	if m.GetNetworkReportFn != nil {
		return m.GetNetworkReportFn(ctx, tenantID, from, to)
	}
	return &dto.NetworkReportDTO{}, nil
}

func (m *MockTransactionRepository) GetPeriodVolumeSumByUsers(ctx context.Context, tenantID, viewerID uuid.UUID, tenantUserIDs []uuid.UUID, from, to time.Time) (decimal.Decimal, error) {
	if m.GetPeriodVolumeSumByUsersFn != nil {
		return m.GetPeriodVolumeSumByUsersFn(ctx, tenantID, viewerID, tenantUserIDs, from, to)
	}
	return decimal.Zero, nil
}

func (m *MockTransactionRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.Transaction, error) {
	if m.FindByIDFn != nil {
		return m.FindByIDFn(ctx, id)
	}
	return nil, repository.ErrTransactionNotFound
}

func (m *MockTransactionRepository) FindByExternalID(ctx context.Context, tenantID uuid.UUID, externalID string) (*entity.Transaction, error) {
	if m.FindByExternalIDFn != nil {
		return m.FindByExternalIDFn(ctx, tenantID, externalID)
	}
	return nil, repository.ErrTransactionNotFound
}

func (m *MockTransactionRepository) FindByExternalIDForUpdate(ctx context.Context, tenantID uuid.UUID, externalID string) (*entity.Transaction, error) {
	return m.FindByExternalID(ctx, tenantID, externalID)
}

func (m *MockTransactionRepository) LockRecalls(context.Context, uuid.UUID) error { return nil }

func (m *MockTransactionRepository) LockSettlement(context.Context, uuid.UUID) error { return nil }

func (m *MockTransactionRepository) ListClawbacks(ctx context.Context, tenantID uuid.UUID, originalID uuid.UUID) ([]*entity.Transaction, error) {
	if m.ListClawbacksFn != nil {
		return m.ListClawbacksFn(ctx, tenantID, originalID)
	}
	return nil, nil
}

func (m *MockTransactionRepository) GetLatestClawback(ctx context.Context, tenantID uuid.UUID) (*entity.Transaction, error) {
	if m.GetLatestClawbackFn != nil {
		return m.GetLatestClawbackFn(ctx, tenantID)
	}
	return nil, repository.ErrTransactionNotFound
}

func (m *MockTransactionRepository) GetLatestClawbackByUsers(ctx context.Context, tenantID, viewerID uuid.UUID, tenantUserIDs []uuid.UUID) (*entity.Transaction, error) {
	if m.GetLatestClawbackByUsersFn != nil {
		return m.GetLatestClawbackByUsersFn(ctx, tenantID, viewerID, tenantUserIDs)
	}
	return nil, repository.ErrTransactionNotFound
}

func (m *MockTransactionRepository) GetLatestDownlineTicket(ctx context.Context, tenantID, f1ID uuid.UUID) (string, error) {
	if m.GetLatestDownlineTicketFn != nil {
		return m.GetLatestDownlineTicketFn(ctx, tenantID, f1ID)
	}
	return "", nil
}

func (m *MockTransactionRepository) ListTradesFiltered(ctx context.Context, tenantID uuid.UUID, scopeUserIDs []uuid.UUID, allTenant bool, filter repository.TransactionListFilter, limit, offset int) ([]*repository.TransactionWithAccount, int64, error) {
	if m.ListTradesFilteredFn != nil {
		return m.ListTradesFilteredFn(ctx, tenantID, scopeUserIDs, allTenant, filter, limit, offset)
	}
	return []*repository.TransactionWithAccount{}, 0, nil
}

func (m *MockTransactionRepository) GetBroker(context.Context, uuid.UUID) (code, name string, err error) {
	return "mock", "Mock Broker", nil
}

func (m *MockTransactionRepository) GetTradingAccountNumber(ctx context.Context, tradingAccountID uuid.UUID) (string, error) {
	if m.GetTradingAccountNumberFn != nil {
		return m.GetTradingAccountNumberFn(ctx, tradingAccountID)
	}
	return "", nil
}

func (m *MockTransactionRepository) Create(ctx context.Context, tx *entity.Transaction) error {
	if m.CreateFn != nil {
		return m.CreateFn(ctx, tx)
	}
	return nil
}

func (m *MockTransactionRepository) SumClawbackUsd(ctx context.Context, originalTxID uuid.UUID) (decimal.Decimal, error) {
	if m.SumClawbackUsdFn != nil {
		return m.SumClawbackUsdFn(ctx, originalTxID)
	}
	return decimal.Zero, nil
}

func (m *MockTransactionRepository) UpdateStatus(ctx context.Context, id uuid.UUID, status string) error {
	if m.UpdateStatusFn != nil {
		return m.UpdateStatusFn(ctx, id, status)
	}
	return nil
}

func (m *MockTransactionRepository) GetPeriodVolumeSum(ctx context.Context, tenantID uuid.UUID, from, to time.Time) (decimal.Decimal, error) {
	if m.GetPeriodVolumeSumFn != nil {
		return m.GetPeriodVolumeSumFn(ctx, tenantID, from, to)
	}
	return decimal.Zero, nil
}

// MockCommissionRepository is a mock implementation of repository.CommissionRepository.
type MockCommissionRepository struct {
	CreateCommissionTransactionsFn       func(ctx context.Context, items []*entity.CommissionTransaction) error
	FindByTransactionIDFn                func(ctx context.Context, transactionID uuid.UUID) ([]*entity.CommissionTransaction, error)
	FindOriginalCommissionTransactionsFn func(ctx context.Context, originalTxID uuid.UUID) ([]*entity.CommissionTransaction, error)
	GetDailyCommissionSumsFn             func(ctx context.Context, tenantID, tenantUserID uuid.UUID, since time.Time) (map[string]decimal.Decimal, error)
	GetEarnedSinceLinkFn                 func(ctx context.Context, f2IDs []uuid.UUID) (map[uuid.UUID]decimal.Decimal, error)
	GetCommissionSplitF0Fn               func(ctx context.Context, tenantID, viewerID uuid.UUID) (*dto.CommissionSplitDTO, error)
	GetUnlinkedCountFn                   func(ctx context.Context, tenantID uuid.UUID) (int, error)
	GetAccumulatedCommissionFn           func(ctx context.Context, tenantID, tenantUserID uuid.UUID) (decimal.Decimal, error)
	GetPeriodCommissionSumFn             func(ctx context.Context, tenantID, tenantUserID uuid.UUID, from, to time.Time) (decimal.Decimal, error)
}

func (m *MockCommissionRepository) CreateCommissionTransactions(ctx context.Context, items []*entity.CommissionTransaction) error {
	if m.CreateCommissionTransactionsFn != nil {
		return m.CreateCommissionTransactionsFn(ctx, items)
	}
	return nil
}

func (m *MockCommissionRepository) FindByTransactionID(ctx context.Context, transactionID uuid.UUID) ([]*entity.CommissionTransaction, error) {
	if m.FindByTransactionIDFn != nil {
		return m.FindByTransactionIDFn(ctx, transactionID)
	}
	return nil, nil
}

// SumSlices derives its answer from FindByTransactionIDFn.
func (m *MockCommissionRepository) SumSlices(ctx context.Context, viewerID uuid.UUID, transactionIDs, beneficiaryIDs []uuid.UUID) (map[uuid.UUID]decimal.Decimal, error) {
	sums := map[uuid.UUID]decimal.Decimal{}
	for _, id := range transactionIDs {
		slices, err := m.FindByTransactionID(ctx, id)
		if err != nil {
			return nil, err
		}
		for _, c := range slices {
			for _, b := range beneficiaryIDs {
				if c.BeneficiaryTenantUserID == b && (c.Role != entity.RoleF0 || b == viewerID) {
					sums[id] = sums[id].Add(c.CommissionAmount)
				}
			}
		}
	}
	return sums, nil
}

func (m *MockCommissionRepository) FindOriginalCommissionTransactions(ctx context.Context, originalTxID uuid.UUID) ([]*entity.CommissionTransaction, error) {
	if m.FindOriginalCommissionTransactionsFn != nil {
		return m.FindOriginalCommissionTransactionsFn(ctx, originalTxID)
	}
	return nil, nil
}

func (m *MockCommissionRepository) GetDailyCommissionSums(ctx context.Context, tenantID, tenantUserID uuid.UUID, since time.Time) (map[string]decimal.Decimal, error) {
	if m.GetDailyCommissionSumsFn != nil {
		return m.GetDailyCommissionSumsFn(ctx, tenantID, tenantUserID, since)
	}
	return make(map[string]decimal.Decimal), nil
}

func (m *MockCommissionRepository) GetEarnedSinceLink(ctx context.Context, f2IDs []uuid.UUID) (map[uuid.UUID]decimal.Decimal, error) {
	if m.GetEarnedSinceLinkFn != nil {
		return m.GetEarnedSinceLinkFn(ctx, f2IDs)
	}
	return nil, nil
}

func (m *MockCommissionRepository) GetCommissionSplitF0(ctx context.Context, tenantID, viewerID uuid.UUID) (*dto.CommissionSplitDTO, error) {
	if m.GetCommissionSplitF0Fn != nil {
		return m.GetCommissionSplitF0Fn(ctx, tenantID, viewerID)
	}
	return nil, nil
}

func (m *MockCommissionRepository) GetUnlinkedCount(ctx context.Context, tenantID uuid.UUID) (int, error) {
	if m.GetUnlinkedCountFn != nil {
		return m.GetUnlinkedCountFn(ctx, tenantID)
	}
	return 0, nil
}

func (m *MockCommissionRepository) GetAccumulatedCommission(ctx context.Context, tenantID, tenantUserID uuid.UUID) (decimal.Decimal, error) {
	if m.GetAccumulatedCommissionFn != nil {
		return m.GetAccumulatedCommissionFn(ctx, tenantID, tenantUserID)
	}
	return decimal.Zero, nil
}

func (m *MockCommissionRepository) GetPeriodCommissionSum(ctx context.Context, tenantID, tenantUserID uuid.UUID, from, to time.Time) (decimal.Decimal, error) {
	if m.GetPeriodCommissionSumFn != nil {
		return m.GetPeriodCommissionSumFn(ctx, tenantID, tenantUserID, from, to)
	}
	return decimal.Zero, nil
}

// MockAgreementRepository is a mock implementation of repository.AgreementRepository.
type MockAgreementRepository struct {
	repository.AgreementRepository // unset methods panic

	FindEffectiveR1Fn func(ctx context.Context, tenantID, f0ID, f1ID uuid.UUID, closeTime time.Time) (*entity.CommissionAgreement, error)
	FindEffectiveR2Fn func(ctx context.Context, tenantID, f1ID uuid.UUID, closeTime time.Time) (*entity.CommissionAgreement, error)
	CreateFn          func(ctx context.Context, agreement *entity.CommissionAgreement) error
	CloseAgreementFn  func(ctx context.Context, id uuid.UUID, effectiveTo time.Time) error
	FindCurrentR1Fn   func(ctx context.Context, tenantID, f0ID, f1ID uuid.UUID) (*entity.CommissionAgreement, error)
	FindCurrentR2Fn   func(ctx context.Context, tenantID, f1ID uuid.UUID) (*entity.CommissionAgreement, error)
	RatesInForceFn    func(ctx context.Context, tenantID uuid.UUID, givers []uuid.UUID, at time.Time) (repository.Rates, error)
	ListHistoryFn     func(ctx context.Context, tenantID, parentID uuid.UUID, limit, offset int) ([]*entity.CommissionAgreement, error)
}

func (m *MockAgreementRepository) FindEffectiveR1(ctx context.Context, tenantID, f0ID, f1ID uuid.UUID, closeTime time.Time) (*entity.CommissionAgreement, error) {
	if m.FindEffectiveR1Fn != nil {
		return m.FindEffectiveR1Fn(ctx, tenantID, f0ID, f1ID, closeTime)
	}
	return nil, nil
}

func (m *MockAgreementRepository) FindEffectiveR2(ctx context.Context, tenantID, f1ID uuid.UUID, closeTime time.Time) (*entity.CommissionAgreement, error) {
	if m.FindEffectiveR2Fn != nil {
		return m.FindEffectiveR2Fn(ctx, tenantID, f1ID, closeTime)
	}
	return nil, nil
}

func (m *MockAgreementRepository) Create(ctx context.Context, agreement *entity.CommissionAgreement) error {
	if m.CreateFn != nil {
		return m.CreateFn(ctx, agreement)
	}
	return nil
}

func (m *MockAgreementRepository) CloseAgreement(ctx context.Context, id uuid.UUID, effectiveTo time.Time) error {
	if m.CloseAgreementFn != nil {
		return m.CloseAgreementFn(ctx, id, effectiveTo)
	}
	return nil
}

func (m *MockAgreementRepository) FindCurrentR1(ctx context.Context, tenantID, f0ID, f1ID uuid.UUID) (*entity.CommissionAgreement, error) {
	if m.FindCurrentR1Fn != nil {
		return m.FindCurrentR1Fn(ctx, tenantID, f0ID, f1ID)
	}
	return nil, repository.ErrAgreementNotFound
}

func (m *MockAgreementRepository) FindCurrentR2(ctx context.Context, tenantID, f1ID uuid.UUID) (*entity.CommissionAgreement, error) {
	if m.FindCurrentR2Fn != nil {
		return m.FindCurrentR2Fn(ctx, tenantID, f1ID)
	}
	return nil, repository.ErrAgreementNotFound
}

func (m *MockAgreementRepository) RatesInForce(ctx context.Context, tenantID uuid.UUID, givers []uuid.UUID, at time.Time) (repository.Rates, error) {
	if m.RatesInForceFn != nil {
		return m.RatesInForceFn(ctx, tenantID, givers, at)
	}
	return repository.Rates{}, nil
}

func (m *MockAgreementRepository) ListHistory(ctx context.Context, tenantID, parentID uuid.UUID, limit, offset int) ([]*entity.CommissionAgreement, error) {
	if m.ListHistoryFn != nil {
		return m.ListHistoryFn(ctx, tenantID, parentID, limit, offset)
	}
	return nil, nil
}
