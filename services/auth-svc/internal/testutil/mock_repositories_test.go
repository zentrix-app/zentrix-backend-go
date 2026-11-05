package testutil

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
)

func TestMockTransactionManager(t *testing.T) {
	t.Run("default inline execution success", func(t *testing.T) {
		tm := NewMockTransactionManager()
		executed := false
		err := tm.WithinTransaction(context.Background(), func(ctx context.Context) error {
			executed = true
			return nil
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !executed {
			t.Fatal("expected closure to be executed inline")
		}
	})

	t.Run("default inline execution error propagation", func(t *testing.T) {
		tm := NewMockTransactionManager()
		expectedErr := errors.New("tx failure")
		err := tm.WithinTransaction(context.Background(), func(ctx context.Context) error {
			return expectedErr
		})
		if !errors.Is(err, expectedErr) {
			t.Fatalf("expected error %v, got %v", expectedErr, err)
		}
	})

	t.Run("hook precedence", func(t *testing.T) {
		hookErr := errors.New("hook error")
		tm := &MockTransactionManager{
			WithinTransactionFn: func(ctx context.Context, fn func(context.Context) error) error {
				return hookErr
			},
		}
		err := tm.WithinTransaction(context.Background(), func(ctx context.Context) error {
			t.Fatal("inline closure should not run when hook is provided")
			return nil
		})
		if !errors.Is(err, hookErr) {
			t.Fatalf("expected hook error %v, got %v", hookErr, err)
		}
	})
}

func TestMockUserRepository_HooksPrecedence(t *testing.T) {
	ctx := context.Background()
	stubUser := &entity.User{ID: 100, Email: "stub@example.com", Status: entity.UserStatusActive}
	sentinelErr := errors.New("sentinel user error")

	repo := NewMockUserRepository(&entity.User{ID: 1, Email: "existing@example.com", Status: entity.UserStatusActive})

	// 1. FindByEmailFn
	repo.FindByEmailFn = func(ctx context.Context, email string) (*entity.User, error) {
		return stubUser, sentinelErr
	}
	u, err := repo.FindByEmail(ctx, "other@example.com")
	if !errors.Is(err, sentinelErr) || u != stubUser {
		t.Fatalf("FindByEmailFn hook was not called properly")
	}

	// 2. FindByIDFn
	repo.FindByIDFn = func(ctx context.Context, id uint64) (*entity.User, error) {
		return stubUser, sentinelErr
	}
	u, err = repo.FindByID(ctx, 999)
	if !errors.Is(err, sentinelErr) || u != stubUser {
		t.Fatalf("FindByIDFn hook was not called properly")
	}

	// 3. FindByEmailAnyStatusFn
	repo.FindByEmailAnyStatusFn = func(ctx context.Context, email string) (*entity.User, error) {
		return stubUser, sentinelErr
	}
	u, err = repo.FindByEmailAnyStatus(ctx, "any@example.com")
	if !errors.Is(err, sentinelErr) || u != stubUser {
		t.Fatalf("FindByEmailAnyStatusFn hook was not called properly")
	}

	// 4. FindByIDAnyStatusFn
	repo.FindByIDAnyStatusFn = func(ctx context.Context, id uint64) (*entity.User, error) {
		return stubUser, sentinelErr
	}
	u, err = repo.FindByIDAnyStatus(ctx, 888)
	if !errors.Is(err, sentinelErr) || u != stubUser {
		t.Fatalf("FindByIDAnyStatusFn hook was not called properly")
	}

	// 5. CreateFn
	repo.CreateFn = func(ctx context.Context, user *entity.User) error {
		return sentinelErr
	}
	err = repo.Create(ctx, &entity.User{Email: "create@example.com"})
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("CreateFn hook was not called properly")
	}

	// 6. UpdateFn
	repo.UpdateFn = func(ctx context.Context, user *entity.User) error {
		return sentinelErr
	}
	err = repo.Update(ctx, &entity.User{ID: 1})
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("UpdateFn hook was not called properly")
	}
}

func TestMockUserRepository_SliceOperations(t *testing.T) {
	ctx := context.Background()

	u1 := &entity.User{ID: 10, Name: "Active User", Email: "Active@Example.com", Status: entity.UserStatusActive}
	u2 := &entity.User{ID: 20, Name: "Locked User", Email: "Locked@Example.com", Status: entity.UserStatusLocked}

	repo := NewMockUserRepository(u1, u2)

	// Check NextID calculation
	if repo.NextID != 21 {
		t.Fatalf("expected NextID 21, got %d", repo.NextID)
	}

	// FindByEmail: active matched case-insensitively and trimmed
	found, err := repo.FindByEmail(ctx, "  active@example.COM ")
	if err != nil || found.ID != 10 {
		t.Fatalf("expected to find active user, got err: %v, found: %+v", err, found)
	}

	// FindByEmail: locked user returns ErrUserNotFound
	_, err = repo.FindByEmail(ctx, "locked@example.com")
	if !errors.Is(err, repository.ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound for locked user, got %v", err)
	}

	// FindByEmail: nonexistent user returns ErrUserNotFound
	_, err = repo.FindByEmail(ctx, "nobody@example.com")
	if !errors.Is(err, repository.ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound, got %v", err)
	}

	// FindByID: active matched
	found, err = repo.FindByID(ctx, 10)
	if err != nil || found.Email != "Active@Example.com" {
		t.Fatalf("expected active user 10, got err: %v", err)
	}

	// FindByID: locked user returns ErrUserNotFound
	_, err = repo.FindByID(ctx, 20)
	if !errors.Is(err, repository.ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound for locked user ID, got %v", err)
	}

	// FindByID: nonexistent returns ErrUserNotFound
	_, err = repo.FindByID(ctx, 999)
	if !errors.Is(err, repository.ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound, got %v", err)
	}

	// FindByEmailAnyStatus: matches locked user
	found, err = repo.FindByEmailAnyStatus(ctx, "locked@example.com")
	if err != nil || found.ID != 20 {
		t.Fatalf("expected locked user from AnyStatus, got err: %v, found: %+v", err, found)
	}

	// FindByIDAnyStatus: matches locked user
	found, err = repo.FindByIDAnyStatus(ctx, 20)
	if err != nil || found.Email != "Locked@Example.com" {
		t.Fatalf("expected locked user from AnyStatus ID, got err: %v, found: %+v", err, found)
	}

	// Create: auto-increments NextID and sets timestamps
	newUser := &entity.User{Name: "New User", Email: "new@example.com", Status: entity.UserStatusActive}
	err = repo.Create(ctx, newUser)
	if err != nil {
		t.Fatalf("unexpected create error: %v", err)
	}
	if newUser.ID != 21 {
		t.Fatalf("expected assigned ID 21, got %d", newUser.ID)
	}
	if repo.CreateCount != 1 {
		t.Fatalf("expected CreateCount 1, got %d", repo.CreateCount)
	}
	if newUser.CreatedAt.IsZero() || newUser.UpdatedAt.IsZero() {
		t.Fatal("expected timestamps to be initialized on Create")
	}

	// Create: duplicate email returns ErrDuplicate
	dupUser := &entity.User{Email: "NEW@example.com"}
	err = repo.Create(ctx, dupUser)
	if !errors.Is(err, repository.ErrDuplicate) {
		t.Fatalf("expected ErrDuplicate on duplicate email, got %v", err)
	}

	// Update: success
	newUser.Name = "Updated New User"
	err = repo.Update(ctx, newUser)
	if err != nil {
		t.Fatalf("unexpected update error: %v", err)
	}
	if repo.UpdateCount != 1 {
		t.Fatalf("expected UpdateCount 1, got %d", repo.UpdateCount)
	}
	refetched, _ := repo.FindByID(ctx, 21)
	if refetched.Name != "Updated New User" {
		t.Fatalf("expected name to be updated, got %s", refetched.Name)
	}

	// Update: not found
	missingUser := &entity.User{ID: 9999, Email: "missing@example.com"}
	err = repo.Update(ctx, missingUser)
	if !errors.Is(err, repository.ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound on missing update, got %v", err)
	}

	// Update: duplicate email collision with another user
	collisionUser := &entity.User{ID: 21, Email: "active@example.com"}
	err = repo.Update(ctx, collisionUser)
	if !errors.Is(err, repository.ErrDuplicate) {
		t.Fatalf("expected ErrDuplicate on update email collision, got %v", err)
	}
}

func TestMockAdminRepository_HooksPrecedence(t *testing.T) {
	ctx := context.Background()
	adminID := uuid.New()
	stubAdmin := &entity.Admin{ID: adminID, Email: "admin@example.com", Status: entity.AdminStatusActive}
	sentinelErr := errors.New("admin hook error")

	repo := NewMockAdminRepository()

	repo.FindByEmailFn = func(ctx context.Context, email string) (*entity.Admin, error) {
		return stubAdmin, sentinelErr
	}
	a, err := repo.FindByEmail(ctx, "x@example.com")
	if !errors.Is(err, sentinelErr) || a != stubAdmin {
		t.Fatalf("FindByEmailFn hook failure")
	}

	repo.FindByIDFn = func(ctx context.Context, id uuid.UUID) (*entity.Admin, error) {
		return stubAdmin, sentinelErr
	}
	a, err = repo.FindByID(ctx, uuid.New())
	if !errors.Is(err, sentinelErr) || a != stubAdmin {
		t.Fatalf("FindByIDFn hook failure")
	}

	repo.CreateFn = func(ctx context.Context, admin *entity.Admin) error {
		return sentinelErr
	}
	err = repo.Create(ctx, &entity.Admin{Email: "create@example.com"})
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("CreateFn hook failure")
	}

	repo.UpdateFn = func(ctx context.Context, admin *entity.Admin) error {
		return sentinelErr
	}
	err = repo.Update(ctx, &entity.Admin{ID: adminID})
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("UpdateFn hook failure")
	}
}

func TestMockAdminRepository_SliceOperations(t *testing.T) {
	ctx := context.Background()
	admin1ID := uuid.New()
	admin2ID := uuid.New()

	admin1 := &entity.Admin{ID: admin1ID, Email: "ActiveAdmin@example.com", Role: entity.AdminRoleOperator, Status: entity.AdminStatusActive}
	admin2 := &entity.Admin{ID: admin2ID, Email: "DisabledAdmin@example.com", Role: entity.AdminRoleSuperAdmin, Status: entity.AdminStatusDisabled}

	repo := NewMockAdminRepository(admin1, admin2)

	// FindByEmail: active matched case-insensitively
	found, err := repo.FindByEmail(ctx, "activeadmin@example.com")
	if err != nil || found.ID != admin1ID {
		t.Fatalf("expected to find active admin, got err: %v, found: %+v", err, found)
	}

	// FindByEmail: disabled returns ErrAdminNotFound
	_, err = repo.FindByEmail(ctx, "disabledadmin@example.com")
	if !errors.Is(err, repository.ErrAdminNotFound) {
		t.Fatalf("expected ErrAdminNotFound for disabled admin, got %v", err)
	}

	// FindByID: active matched
	found, err = repo.FindByID(ctx, admin1ID)
	if err != nil || found.Email != "ActiveAdmin@example.com" {
		t.Fatalf("expected to find active admin by ID, got %v", err)
	}

	// FindByID: disabled returns ErrAdminNotFound
	_, err = repo.FindByID(ctx, admin2ID)
	if !errors.Is(err, repository.ErrAdminNotFound) {
		t.Fatalf("expected ErrAdminNotFound for disabled admin ID, got %v", err)
	}

	// Create: assigns UUID if nil, sets timestamps
	newAdmin := &entity.Admin{Email: "newadmin@example.com", Status: entity.AdminStatusActive}
	err = repo.Create(ctx, newAdmin)
	if err != nil {
		t.Fatalf("unexpected create admin error: %v", err)
	}
	if newAdmin.ID == uuid.Nil {
		t.Fatal("expected assigned UUID on new admin")
	}
	if repo.CreateCount != 1 {
		t.Fatalf("expected CreateCount 1, got %d", repo.CreateCount)
	}

	// Create: duplicate email returns ErrDuplicate
	dupAdmin := &entity.Admin{Email: "newadmin@example.com"}
	err = repo.Create(ctx, dupAdmin)
	if !errors.Is(err, repository.ErrDuplicate) {
		t.Fatalf("expected ErrDuplicate on duplicate admin email, got %v", err)
	}

	// Update: success
	newAdmin.Role = entity.AdminRoleSuperAdmin
	err = repo.Update(ctx, newAdmin)
	if err != nil {
		t.Fatalf("unexpected update admin error: %v", err)
	}
	if repo.UpdateCount != 1 {
		t.Fatalf("expected UpdateCount 1, got %d", repo.UpdateCount)
	}

	// Update: not found
	missingAdmin := &entity.Admin{ID: uuid.New(), Email: "missing@example.com"}
	err = repo.Update(ctx, missingAdmin)
	if !errors.Is(err, repository.ErrAdminNotFound) {
		t.Fatalf("expected ErrAdminNotFound on missing admin update, got %v", err)
	}

	// Update: duplicate collision
	collisionAdmin := &entity.Admin{ID: newAdmin.ID, Email: "activeadmin@example.com"}
	err = repo.Update(ctx, collisionAdmin)
	if !errors.Is(err, repository.ErrDuplicate) {
		t.Fatalf("expected ErrDuplicate on admin email collision, got %v", err)
	}
}

func TestMockTenantRepository_HooksPrecedence(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	stubTenant := &entity.Tenant{ID: tenantID, Code: "exness", Name: "Exness"}
	sentinelErr := errors.New("tenant hook error")

	repo := NewMockTenantRepository()

	repo.FindByCodeFn = func(ctx context.Context, code string) (*entity.Tenant, error) {
		return stubTenant, sentinelErr
	}
	tn, err := repo.FindByCode(ctx, "xm")
	if !errors.Is(err, sentinelErr) || tn != stubTenant {
		t.Fatalf("FindByCodeFn hook failure")
	}

	repo.FindByIDFn = func(ctx context.Context, id uuid.UUID) (*entity.Tenant, error) {
		return stubTenant, sentinelErr
	}
	tn, err = repo.FindByID(ctx, uuid.New())
	if !errors.Is(err, sentinelErr) || tn != stubTenant {
		t.Fatalf("FindByIDFn hook failure")
	}

	repo.CreateFn = func(ctx context.Context, tenant *entity.Tenant) error {
		return sentinelErr
	}
	err = repo.Create(ctx, &entity.Tenant{Code: "new"})
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("CreateFn hook failure")
	}

	repo.UpdateFn = func(ctx context.Context, tenant *entity.Tenant) error {
		return sentinelErr
	}
	err = repo.Update(ctx, &entity.Tenant{ID: tenantID})
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("UpdateFn hook failure")
	}
}

func TestMockTenantRepository_SliceOperations(t *testing.T) {
	ctx := context.Background()
	t1ID := uuid.New()
	t1 := &entity.Tenant{ID: t1ID, Code: "EXNESS", Name: "Exness Broker", Status: entity.TenantStatusActive}

	repo := NewMockTenantRepository(t1)

	// FindByCode: case-insensitive
	found, err := repo.FindByCode(ctx, "exness")
	if err != nil || found.ID != t1ID {
		t.Fatalf("expected to find tenant by code, got err: %v, found: %+v", err, found)
	}

	// FindByCode: not found
	_, err = repo.FindByCode(ctx, "xm")
	if !errors.Is(err, repository.ErrTenantNotFound) {
		t.Fatalf("expected ErrTenantNotFound, got %v", err)
	}

	// FindByID: success
	found, err = repo.FindByID(ctx, t1ID)
	if err != nil || found.Code != "EXNESS" {
		t.Fatalf("expected to find tenant by ID, got err: %v", err)
	}

	// FindByID: not found
	_, err = repo.FindByID(ctx, uuid.New())
	if !errors.Is(err, repository.ErrTenantNotFound) {
		t.Fatalf("expected ErrTenantNotFound, got %v", err)
	}

	// Create: success
	newTenant := &entity.Tenant{Code: "xm", Name: "XM Global", Status: entity.TenantStatusActive}
	err = repo.Create(ctx, newTenant)
	if err != nil {
		t.Fatalf("unexpected create tenant error: %v", err)
	}
	if newTenant.ID == uuid.Nil {
		t.Fatal("expected UUID assigned on new tenant")
	}
	if repo.CreateCount != 1 {
		t.Fatalf("expected CreateCount 1, got %d", repo.CreateCount)
	}

	// Create: duplicate code
	dupTenant := &entity.Tenant{Code: "XM"}
	err = repo.Create(ctx, dupTenant)
	if !errors.Is(err, repository.ErrDuplicate) {
		t.Fatalf("expected ErrDuplicate on duplicate code, got %v", err)
	}

	// Update: success
	newTenant.Name = "XM Global Markets"
	err = repo.Update(ctx, newTenant)
	if err != nil {
		t.Fatalf("unexpected update tenant error: %v", err)
	}
	if repo.UpdateCount != 1 {
		t.Fatalf("expected UpdateCount 1, got %d", repo.UpdateCount)
	}

	// Update: not found
	missingTenant := &entity.Tenant{ID: uuid.New(), Code: "missing"}
	err = repo.Update(ctx, missingTenant)
	if !errors.Is(err, repository.ErrTenantNotFound) {
		t.Fatalf("expected ErrTenantNotFound on missing tenant update, got %v", err)
	}

	// Update: duplicate code collision
	collisionTenant := &entity.Tenant{ID: newTenant.ID, Code: "exness"}
	err = repo.Update(ctx, collisionTenant)
	if !errors.Is(err, repository.ErrDuplicate) {
		t.Fatalf("expected ErrDuplicate on tenant code collision, got %v", err)
	}
}

func TestMockTenantUserRepository_HooksPrecedence(t *testing.T) {
	ctx := context.Background()
	tuID := uuid.New()
	tenantID := uuid.New()
	stubTU := &entity.TenantUser{ID: tuID, TenantID: tenantID, ExternalUserUUID: "ext-1", UserID: 10}
	sentinelErr := errors.New("tu hook error")

	repo := NewMockTenantUserRepository()

	repo.FindByIDFn = func(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error) {
		return stubTU, sentinelErr
	}
	tu, err := repo.FindByID(ctx, uuid.New())
	if !errors.Is(err, sentinelErr) || tu != stubTU {
		t.Fatalf("FindByIDFn hook failure")
	}

	repo.FindByExternalUUIDFn = func(ctx context.Context, tid uuid.UUID, extUUID string) (*entity.TenantUser, error) {
		return stubTU, sentinelErr
	}
	tu, err = repo.FindByExternalUUID(ctx, tenantID, "ext-1")
	if !errors.Is(err, sentinelErr) || tu != stubTU {
		t.Fatalf("FindByExternalUUIDFn hook failure")
	}

	repo.FindByUserIDFn = func(ctx context.Context, tid uuid.UUID, uid uint64) (*entity.TenantUser, error) {
		return stubTU, sentinelErr
	}
	tu, err = repo.FindByUserID(ctx, tenantID, 10)
	if !errors.Is(err, sentinelErr) || tu != stubTU {
		t.Fatalf("FindByUserIDFn hook failure")
	}

	repo.CreateFn = func(ctx context.Context, tu *entity.TenantUser) error {
		return sentinelErr
	}
	err = repo.Create(ctx, &entity.TenantUser{TenantID: tenantID})
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("CreateFn hook failure")
	}

	repo.CreateMembershipFn = func(ctx context.Context, user *entity.User, membership *entity.TenantUser) error {
		return sentinelErr
	}
	err = repo.CreateMembership(ctx, &entity.User{}, &entity.TenantUser{})
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("CreateMembershipFn hook failure")
	}

	repo.UpdateFn = func(ctx context.Context, tu *entity.TenantUser) error {
		return sentinelErr
	}
	err = repo.Update(ctx, &entity.TenantUser{ID: tuID})
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("UpdateFn hook failure")
	}
}

func TestMockTenantUserRepository_SliceOperations(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	tuID := uuid.New()

	tu1 := &entity.TenantUser{
		ID:               tuID,
		TenantID:         tenantID,
		UserID:           100,
		ExternalUserUUID: "sub-100",
		Role:             entity.RoleF2,
		Status:           entity.TenantUserStatusActive,
	}

	userRepo := NewMockUserRepository(&entity.User{ID: 100, Email: "user100@example.com", Status: entity.UserStatusActive})
	repo := NewMockTenantUserRepository(tu1)
	repo.UserRepo = userRepo

	// FindByID
	found, err := repo.FindByID(ctx, tuID)
	if err != nil || found.UserID != 100 {
		t.Fatalf("expected to find tenant user by ID, got err: %v, found: %+v", err, found)
	}

	// FindByID: not found
	_, err = repo.FindByID(ctx, uuid.New())
	if !errors.Is(err, repository.ErrTenantUserNotFound) {
		t.Fatalf("expected ErrTenantUserNotFound, got %v", err)
	}

	// FindByExternalUUID
	found, err = repo.FindByExternalUUID(ctx, tenantID, "sub-100")
	if err != nil || found.ID != tuID {
		t.Fatalf("expected to find tenant user by external uuid, got err: %v", err)
	}

	// FindByExternalUUID: not found
	_, err = repo.FindByExternalUUID(ctx, tenantID, "nonexistent-sub")
	if !errors.Is(err, repository.ErrTenantUserNotFound) {
		t.Fatalf("expected ErrTenantUserNotFound, got %v", err)
	}

	// FindByUserID
	found, err = repo.FindByUserID(ctx, tenantID, 100)
	if err != nil || found.ID != tuID {
		t.Fatalf("expected to find tenant user by user id, got err: %v", err)
	}

	// FindByUserID: not found
	_, err = repo.FindByUserID(ctx, tenantID, 999)
	if !errors.Is(err, repository.ErrTenantUserNotFound) {
		t.Fatalf("expected ErrTenantUserNotFound, got %v", err)
	}

	// Create: success
	newTU := &entity.TenantUser{
		TenantID:         tenantID,
		UserID:           200,
		ExternalUserUUID: "sub-200",
		Role:             entity.RoleF1,
		Status:           entity.TenantUserStatusActive,
	}
	err = repo.Create(ctx, newTU)
	if err != nil {
		t.Fatalf("unexpected create error: %v", err)
	}
	if newTU.ID == uuid.Nil {
		t.Fatal("expected UUID assigned on create")
	}
	if repo.CreateCount != 1 {
		t.Fatalf("expected CreateCount 1, got %d", repo.CreateCount)
	}

	// Create: duplicate external UUID in same tenant
	dupTU := &entity.TenantUser{
		TenantID:         tenantID,
		UserID:           201,
		ExternalUserUUID: "sub-200",
	}
	err = repo.Create(ctx, dupTU)
	if !errors.Is(err, repository.ErrDuplicate) {
		t.Fatalf("expected ErrDuplicate on duplicate external UUID, got %v", err)
	}

	// CreateMembership: provisions user via UserRepo when user.ID == 0
	newUser := &entity.User{Name: "Provisioned User", Email: "prov@example.com", Status: entity.UserStatusActive}
	newMembership := &entity.TenantUser{
		TenantID:         tenantID,
		ExternalUserUUID: "sub-300",
		Role:             entity.RoleF2,
		Status:           entity.TenantUserStatusActive,
	}
	err = repo.CreateMembership(ctx, newUser, newMembership)
	if err != nil {
		t.Fatalf("unexpected create membership error: %v", err)
	}
	if newUser.ID == 0 {
		t.Fatal("expected newUser.ID to be assigned via UserRepo.Create")
	}
	if newMembership.UserID != newUser.ID {
		t.Fatalf("expected membership UserID %d, got %d", newUser.ID, newMembership.UserID)
	}
	if newMembership.ID == uuid.Nil {
		t.Fatal("expected membership ID to be assigned")
	}
	if repo.CreateMembershipCount != 1 {
		t.Fatalf("expected CreateMembershipCount 1, got %d", repo.CreateMembershipCount)
	}

	// CreateMembership: duplicate detection returns ErrDuplicate
	anotherUser := &entity.User{Email: "another@example.com"}
	conflictMembership := &entity.TenantUser{
		TenantID:         tenantID,
		ExternalUserUUID: "sub-300", // already exists
	}
	err = repo.CreateMembership(ctx, anotherUser, conflictMembership)
	if !errors.Is(err, repository.ErrDuplicate) {
		t.Fatalf("expected ErrDuplicate on conflicting membership, got %v", err)
	}

	// CreateMembership: without UserRepo generates non-zero user.ID
	repoNoUserRepo := NewMockTenantUserRepository()
	orphanedUser := &entity.User{Email: "orphan@example.com"}
	orphanedMembership := &entity.TenantUser{
		TenantID:         tenantID,
		ExternalUserUUID: "sub-orphan",
	}
	err = repoNoUserRepo.CreateMembership(ctx, orphanedUser, orphanedMembership)
	if err != nil {
		t.Fatalf("unexpected error without UserRepo: %v", err)
	}
	if orphanedUser.ID == 0 || orphanedMembership.UserID != orphanedUser.ID {
		t.Fatalf("expected generated user ID linked to membership")
	}

	// Update: success
	newTU.Role = entity.RoleF0
	err = repo.Update(ctx, newTU)
	if err != nil {
		t.Fatalf("unexpected update error: %v", err)
	}
	if repo.UpdateCount != 1 {
		t.Fatalf("expected UpdateCount 1, got %d", repo.UpdateCount)
	}

	// Update: not found
	missingTU := &entity.TenantUser{ID: uuid.New(), TenantID: tenantID}
	err = repo.Update(ctx, missingTU)
	if !errors.Is(err, repository.ErrTenantUserNotFound) {
		t.Fatalf("expected ErrTenantUserNotFound on missing update, got %v", err)
	}

	// Update: duplicate collision
	collisionTU := &entity.TenantUser{
		ID:               newTU.ID,
		TenantID:         tenantID,
		ExternalUserUUID: "sub-100", // collisions with tu1
	}
	err = repo.Update(ctx, collisionTU)
	if !errors.Is(err, repository.ErrDuplicate) {
		t.Fatalf("expected ErrDuplicate on update collision, got %v", err)
	}
}
