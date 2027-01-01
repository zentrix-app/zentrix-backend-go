package testutil

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
)

var (
	_ repository.UserRepository       = (*MockUserRepository)(nil)
	_ repository.AdminRepository      = (*MockAdminRepository)(nil)
	_ repository.TenantRepository     = (*MockTenantRepository)(nil)
	_ repository.TenantUserRepository = (*MockTenantUserRepository)(nil)
)

// MockUserRepository is an in-memory mock implementation of repository.UserRepository.
type MockUserRepository struct {
	FindByEmailFn          func(ctx context.Context, email string) (*entity.User, error)
	FindByIDFn             func(ctx context.Context, id uint64) (*entity.User, error)
	FindByEmailAnyStatusFn func(ctx context.Context, email string) (*entity.User, error)
	FindByIDAnyStatusFn    func(ctx context.Context, id uint64) (*entity.User, error)
	CreateFn               func(ctx context.Context, user *entity.User) error
	UpdateFn               func(ctx context.Context, user *entity.User) error

	Rows        []*entity.User
	CreateCount int
	UpdateCount int
	NextID      uint64
}

// NewMockUserRepository creates a new MockUserRepository seeded with the provided rows.
func NewMockUserRepository(rows ...*entity.User) *MockUserRepository {
	var maxID uint64
	var copied []*entity.User
	for _, r := range rows {
		if r != nil {
			if r.ID > maxID {
				maxID = r.ID
			}
			cp := *r
			copied = append(copied, &cp)
		}
	}
	return &MockUserRepository{Rows: copied, NextID: maxID + 1}
}

func (m *MockUserRepository) FindByEmail(ctx context.Context, email string) (*entity.User, error) {
	if m.FindByEmailFn != nil {
		return m.FindByEmailFn(ctx, email)
	}
	trimmed := strings.TrimSpace(email)
	for _, r := range m.Rows {
		if strings.EqualFold(r.Email, trimmed) && r.Status == entity.UserStatusActive {
			cp := *r
			return &cp, nil
		}
	}
	return nil, repository.ErrUserNotFound
}

func (m *MockUserRepository) FindByID(ctx context.Context, id uint64) (*entity.User, error) {
	if m.FindByIDFn != nil {
		return m.FindByIDFn(ctx, id)
	}
	for _, r := range m.Rows {
		if r.ID == id && r.Status == entity.UserStatusActive {
			cp := *r
			return &cp, nil
		}
	}
	return nil, repository.ErrUserNotFound
}

func (m *MockUserRepository) FindByEmailAnyStatus(ctx context.Context, email string) (*entity.User, error) {
	if m.FindByEmailAnyStatusFn != nil {
		return m.FindByEmailAnyStatusFn(ctx, email)
	}
	trimmed := strings.TrimSpace(email)
	for _, r := range m.Rows {
		if strings.EqualFold(r.Email, trimmed) {
			cp := *r
			return &cp, nil
		}
	}
	return nil, repository.ErrUserNotFound
}

func (m *MockUserRepository) FindByIDAnyStatus(ctx context.Context, id uint64) (*entity.User, error) {
	if m.FindByIDAnyStatusFn != nil {
		return m.FindByIDAnyStatusFn(ctx, id)
	}
	for _, r := range m.Rows {
		if r.ID == id {
			cp := *r
			return &cp, nil
		}
	}
	return nil, repository.ErrUserNotFound
}

func (m *MockUserRepository) Create(ctx context.Context, user *entity.User) error {
	if m.CreateFn != nil {
		return m.CreateFn(ctx, user)
	}
	trimmed := strings.TrimSpace(user.Email)
	if trimmed != "" {
		for _, r := range m.Rows {
			if strings.EqualFold(r.Email, trimmed) {
				return repository.ErrDuplicate
			}
		}
	}
	m.CreateCount++
	if user.ID == 0 {
		if m.NextID == 0 {
			m.NextID = 1
		}
		user.ID = m.NextID
		m.NextID++
	}
	now := time.Now().UTC()
	if user.CreatedAt.IsZero() {
		user.CreatedAt = now
	}
	user.UpdatedAt = now
	cp := *user
	m.Rows = append(m.Rows, &cp)
	return nil
}

// RecordLogin updates only what the real query updates.
func (m *MockUserRepository) RecordLogin(_ context.Context, id uint64, at time.Time, emailVerified bool) error {
	for _, r := range m.Rows {
		if r.ID == id {
			r.LastLoginAt = &at
			r.EmailVerified = r.EmailVerified || emailVerified
		}
	}
	return nil
}

func (m *MockUserRepository) Update(ctx context.Context, user *entity.User) error {
	if m.UpdateFn != nil {
		return m.UpdateFn(ctx, user)
	}
	m.UpdateCount++
	trimmed := strings.TrimSpace(user.Email)
	for i, r := range m.Rows {
		if r.ID == user.ID {
			if trimmed != "" {
				for _, other := range m.Rows {
					if other.ID != user.ID && strings.EqualFold(other.Email, trimmed) {
						return repository.ErrDuplicate
					}
				}
			}
			user.UpdatedAt = time.Now().UTC()
			cp := *user
			m.Rows[i] = &cp
			return nil
		}
	}
	return repository.ErrUserNotFound
}

// MockAdminRepository is an in-memory mock implementation of repository.AdminRepository.
type MockAdminRepository struct {
	FindByEmailFn func(ctx context.Context, email string) (*entity.Admin, error)
	FindByIDFn    func(ctx context.Context, id uuid.UUID) (*entity.Admin, error)
	CreateFn      func(ctx context.Context, admin *entity.Admin) error
	UpdateFn      func(ctx context.Context, admin *entity.Admin) error

	Rows        []*entity.Admin
	CreateCount int
	UpdateCount int
}

// NewMockAdminRepository creates a new MockAdminRepository seeded with the provided rows.
func NewMockAdminRepository(rows ...*entity.Admin) *MockAdminRepository {
	var copied []*entity.Admin
	for _, r := range rows {
		if r != nil {
			cp := *r
			copied = append(copied, &cp)
		}
	}
	return &MockAdminRepository{Rows: copied}
}

func (m *MockAdminRepository) FindByEmail(ctx context.Context, email string) (*entity.Admin, error) {
	if m.FindByEmailFn != nil {
		return m.FindByEmailFn(ctx, email)
	}
	trimmed := strings.TrimSpace(email)
	for _, r := range m.Rows {
		if strings.EqualFold(r.Email, trimmed) && r.Status == entity.AdminStatusActive {
			cp := *r
			return &cp, nil
		}
	}
	return nil, repository.ErrAdminNotFound
}

func (m *MockAdminRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.Admin, error) {
	if m.FindByIDFn != nil {
		return m.FindByIDFn(ctx, id)
	}
	for _, r := range m.Rows {
		if r.ID == id && r.Status == entity.AdminStatusActive {
			cp := *r
			return &cp, nil
		}
	}
	return nil, repository.ErrAdminNotFound
}

func (m *MockAdminRepository) Create(ctx context.Context, admin *entity.Admin) error {
	if m.CreateFn != nil {
		return m.CreateFn(ctx, admin)
	}
	trimmed := strings.TrimSpace(admin.Email)
	for _, r := range m.Rows {
		if (admin.ID != uuid.Nil && r.ID == admin.ID) || (trimmed != "" && strings.EqualFold(r.Email, trimmed)) {
			return repository.ErrDuplicate
		}
	}
	m.CreateCount++
	if admin.ID == uuid.Nil {
		admin.ID = uuid.New()
	}
	now := time.Now().UTC()
	if admin.CreatedAt.IsZero() {
		admin.CreatedAt = now
	}
	admin.UpdatedAt = now
	cp := *admin
	m.Rows = append(m.Rows, &cp)
	return nil
}

func (m *MockAdminRepository) unchanged(admin *entity.Admin) *entity.Admin {
	for _, r := range m.Rows {
		sameCutoff := r.SessionsRevokedAt == admin.SessionsRevokedAt ||
			(r.SessionsRevokedAt != nil && admin.SessionsRevokedAt != nil && r.SessionsRevokedAt.Equal(*admin.SessionsRevokedAt))
		if r.ID == admin.ID && r.Status == entity.AdminStatusActive && r.PasswordHash == admin.PasswordHash && sameCutoff {
			return r
		}
	}
	return nil
}

func (m *MockAdminRepository) TouchLogin(_ context.Context, admin *entity.Admin, at time.Time) error {
	r := m.unchanged(admin)
	if r == nil {
		return repository.ErrAdminNotFound
	}
	r.LastLoginAt = &at
	return nil
}

func (m *MockAdminRepository) ConfirmActive(_ context.Context, admin *entity.Admin) error {
	if m.unchanged(admin) == nil {
		return repository.ErrAdminNotFound
	}
	return nil
}

func (m *MockAdminRepository) Update(ctx context.Context, admin *entity.Admin) error {
	if m.UpdateFn != nil {
		return m.UpdateFn(ctx, admin)
	}
	m.UpdateCount++
	trimmed := strings.TrimSpace(admin.Email)
	for i, r := range m.Rows {
		if r.ID == admin.ID {
			if trimmed != "" {
				for _, other := range m.Rows {
					if other.ID != admin.ID && strings.EqualFold(other.Email, trimmed) {
						return repository.ErrDuplicate
					}
				}
			}
			admin.UpdatedAt = time.Now().UTC()
			cp := *admin
			m.Rows[i] = &cp
			return nil
		}
	}
	return repository.ErrAdminNotFound
}

// MockTenantRepository is an in-memory mock implementation of repository.TenantRepository.
type MockTenantRepository struct {
	FindByCodeFn func(ctx context.Context, code string) (*entity.Tenant, error)
	FindByIDFn   func(ctx context.Context, id uuid.UUID) (*entity.Tenant, error)
	CreateFn     func(ctx context.Context, tenant *entity.Tenant) error
	UpdateFn     func(ctx context.Context, tenant *entity.Tenant) error

	Rows        []*entity.Tenant
	CreateCount int
	UpdateCount int
}

// NewMockTenantRepository creates a new MockTenantRepository seeded with the provided rows.
func NewMockTenantRepository(rows ...*entity.Tenant) *MockTenantRepository {
	var copied []*entity.Tenant
	for _, r := range rows {
		if r != nil {
			cp := *r
			copied = append(copied, &cp)
		}
	}
	return &MockTenantRepository{Rows: copied}
}

func (m *MockTenantRepository) FindByCode(ctx context.Context, code string) (*entity.Tenant, error) {
	if m.FindByCodeFn != nil {
		return m.FindByCodeFn(ctx, code)
	}
	trimmed := strings.TrimSpace(code)
	for _, r := range m.Rows {
		if strings.EqualFold(r.Code, trimmed) {
			cp := *r
			return &cp, nil
		}
	}
	return nil, repository.ErrTenantNotFound
}

func (m *MockTenantRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.Tenant, error) {
	if m.FindByIDFn != nil {
		return m.FindByIDFn(ctx, id)
	}
	for _, r := range m.Rows {
		if r.ID == id {
			cp := *r
			return &cp, nil
		}
	}
	return nil, repository.ErrTenantNotFound
}

func (m *MockTenantRepository) ConfirmUnchanged(_ context.Context, t *entity.Tenant) error {
	for _, r := range m.Rows {
		sameCutoff := (r.SessionsRevokedAt == nil && t.SessionsRevokedAt == nil) ||
			(r.SessionsRevokedAt != nil && t.SessionsRevokedAt != nil && r.SessionsRevokedAt.Equal(*t.SessionsRevokedAt))
		if r.ID == t.ID && r.Status == entity.TenantStatusActive && r.SsoIssuer == t.SsoIssuer && r.SsoClientID == t.SsoClientID && sameCutoff {
			return nil
		}
	}
	return repository.ErrTenantChanged
}

func (m *MockTenantRepository) ActiveSSOCodes(context.Context) ([]string, error) {
	var codes []string
	for _, r := range m.Rows {
		if r.Status == entity.TenantStatusActive && r.SsoIssuer != "" && r.SsoClientID != "" {
			codes = append(codes, strings.ToLower(r.Code))
		}
	}
	return codes, nil
}

func (m *MockTenantRepository) Create(ctx context.Context, tenant *entity.Tenant) error {
	if m.CreateFn != nil {
		return m.CreateFn(ctx, tenant)
	}
	trimmed := strings.TrimSpace(tenant.Code)
	for _, r := range m.Rows {
		if (tenant.ID != uuid.Nil && r.ID == tenant.ID) || (trimmed != "" && strings.EqualFold(r.Code, trimmed)) {
			return repository.ErrDuplicate
		}
	}
	m.CreateCount++
	if tenant.ID == uuid.Nil {
		tenant.ID = uuid.New()
	}
	now := time.Now().UTC()
	if tenant.CreatedAt.IsZero() {
		tenant.CreatedAt = now
	}
	tenant.UpdatedAt = now
	cp := *tenant
	m.Rows = append(m.Rows, &cp)
	return nil
}

func (m *MockTenantRepository) Update(ctx context.Context, tenant *entity.Tenant) error {
	if m.UpdateFn != nil {
		return m.UpdateFn(ctx, tenant)
	}
	m.UpdateCount++
	trimmed := strings.TrimSpace(tenant.Code)
	for i, r := range m.Rows {
		if r.ID == tenant.ID {
			if trimmed != "" {
				for _, other := range m.Rows {
					if other.ID != tenant.ID && strings.EqualFold(other.Code, trimmed) {
						return repository.ErrDuplicate
					}
				}
			}
			tenant.UpdatedAt = time.Now().UTC()
			cp := *tenant
			m.Rows[i] = &cp
			return nil
		}
	}
	return repository.ErrTenantNotFound
}

// MockTenantUserRepository is an in-memory mock implementation of repository.TenantUserRepository.
type MockTenantUserRepository struct {
	FindByIDFn           func(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error)
	FindByExternalUUIDFn func(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error)
	CreateFn             func(ctx context.Context, tu *entity.TenantUser) error
	CreateMembershipFn   func(ctx context.Context, user *entity.User, membership *entity.TenantUser) error
	UpdateFn             func(ctx context.Context, tu *entity.TenantUser) error

	Rows                  []*entity.TenantUser
	CreateCount           int
	UpdateCount           int
	CreateMembershipCount int
	UserRepo              *MockUserRepository
}

// NewMockTenantUserRepository creates a new MockTenantUserRepository seeded with the provided rows.
func NewMockTenantUserRepository(rows ...*entity.TenantUser) *MockTenantUserRepository {
	var copied []*entity.TenantUser
	for _, r := range rows {
		if r != nil {
			cp := *r
			copied = append(copied, &cp)
		}
	}
	return &MockTenantUserRepository{Rows: copied}
}

func (m *MockTenantUserRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error) {
	if m.FindByIDFn != nil {
		return m.FindByIDFn(ctx, id)
	}
	for _, r := range m.Rows {
		if r.ID == id {
			cp := *r
			return &cp, nil
		}
	}
	return nil, repository.ErrTenantUserNotFound
}

func (m *MockTenantUserRepository) FindProfileByID(ctx context.Context, id uuid.UUID) (*entity.TenantUserProfile, error) {
	tu, err := m.FindByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return &entity.TenantUserProfile{
		ID:               tu.ID,
		TenantID:         tu.TenantID,
		UserID:           tu.UserID,
		ExternalUserUUID: tu.ExternalUserUUID,
		Role:             tu.Role,
		DisplayName:      tu.DisplayName,
	}, nil
}

func (m *MockTenantUserRepository) FindByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error) {
	if m.FindByExternalUUIDFn != nil {
		return m.FindByExternalUUIDFn(ctx, tenantID, externalUUID)
	}
	for _, r := range m.Rows {
		if r.TenantID == tenantID && r.ExternalUserUUID == externalUUID {
			cp := *r
			return &cp, nil
		}
	}
	return nil, repository.ErrTenantUserNotFound
}

func (m *MockTenantUserRepository) Create(ctx context.Context, tu *entity.TenantUser) error {
	if m.CreateFn != nil {
		return m.CreateFn(ctx, tu)
	}
	for _, r := range m.Rows {
		if (tu.ID != uuid.Nil && r.ID == tu.ID) ||
			(r.TenantID == tu.TenantID && r.ExternalUserUUID != "" && r.ExternalUserUUID == tu.ExternalUserUUID) ||
			(tu.UserID > 0 && r.TenantID == tu.TenantID && r.UserID == tu.UserID) {
			return repository.ErrDuplicate
		}
	}
	m.CreateCount++
	if tu.ID == uuid.Nil {
		tu.ID = uuid.New()
	}
	now := time.Now().UTC()
	if tu.CreatedAt.IsZero() {
		tu.CreatedAt = now
	}
	tu.UpdatedAt = now
	cp := *tu
	m.Rows = append(m.Rows, &cp)
	return nil
}

func (m *MockTenantUserRepository) SetDisplayName(_ context.Context, id uuid.UUID, name string) error {
	for _, r := range m.Rows {
		if r.ID == id {
			r.DisplayName = name
		}
	}
	return nil
}

func (m *MockTenantUserRepository) SetContactEmail(_ context.Context, _ *entity.Tenant, id uuid.UUID, email string, _ func(string) contracts.MemberNotice) error {
	for _, r := range m.Rows {
		if r.ID == id {
			r.ContactEmail = email
		}
	}
	return nil
}

func (m *MockTenantUserRepository) CreateMembership(ctx context.Context, _ *entity.Tenant, user *entity.User, membership *entity.TenantUser) error {
	if m.CreateMembershipFn != nil {
		return m.CreateMembershipFn(ctx, user, membership)
	}
	m.CreateMembershipCount++
	for _, r := range m.Rows {
		if r.TenantID == membership.TenantID && r.ExternalUserUUID == membership.ExternalUserUUID {
			return repository.ErrDuplicate
		}
		if user.ID > 0 && r.TenantID == membership.TenantID && r.UserID == user.ID {
			return repository.ErrDuplicate
		}
	}
	if user.ID == 0 && m.UserRepo != nil {
		if err := m.UserRepo.Create(ctx, user); err != nil {
			return err
		}
	} else if user.ID == 0 {
		user.ID = uint64(time.Now().UnixNano())
	}
	membership.UserID = user.ID
	if membership.ID == uuid.Nil {
		membership.ID = uuid.New()
	}
	now := time.Now().UTC()
	if membership.CreatedAt.IsZero() {
		membership.CreatedAt = now
	}
	membership.UpdatedAt = now
	cp := *membership
	m.Rows = append(m.Rows, &cp)
	return nil
}

func (m *MockTenantUserRepository) Update(ctx context.Context, tu *entity.TenantUser) error {
	if m.UpdateFn != nil {
		return m.UpdateFn(ctx, tu)
	}
	m.UpdateCount++
	for i, r := range m.Rows {
		if r.ID == tu.ID {
			for _, other := range m.Rows {
				if other.ID != tu.ID {
					if other.TenantID == tu.TenantID && other.ExternalUserUUID == tu.ExternalUserUUID {
						return repository.ErrDuplicate
					}
					if tu.UserID > 0 && other.TenantID == tu.TenantID && other.UserID == tu.UserID {
						return repository.ErrDuplicate
					}
				}
			}
			tu.UpdatedAt = time.Now().UTC()
			cp := *tu
			m.Rows[i] = &cp
			return nil
		}
	}
	return repository.ErrTenantUserNotFound
}

func (m *MockTenantUserRepository) ClaimMembership(_ context.Context, _ *entity.Tenant, user *entity.User, membership *entity.TenantUser) error {
	if user.ID == 0 {
		user.ID = membership.UserID
	}
	for _, r := range m.Rows {
		if r.ID == membership.ID {
			r.UserID, r.DisplayName, r.ContactEmail = user.ID, membership.DisplayName, membership.ContactEmail
		}
	}
	membership.UserID = user.ID
	return nil
}
