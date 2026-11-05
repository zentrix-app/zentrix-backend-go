package testutil

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
)

// ---------------------------------------------------------------------------
// Dimension 1: Hook Precedence & Isolation Matrix
// ---------------------------------------------------------------------------

func TestChallenger_HooksStrictPrecedenceOverSliceStore(t *testing.T) {
	ctx := context.Background()

	t.Run("MockUserRepository: hooks override populated slice store", func(t *testing.T) {
		seededUser := &entity.User{
			ID:     1,
			Email:  "seeded@zentrix.io",
			Name:   "Seeded User",
			Status: entity.UserStatusActive,
		}
		repo := NewMockUserRepository(seededUser)

		hookUser := &entity.User{
			ID:     999,
			Email:  "hook@zentrix.io",
			Name:   "Hook User",
			Status: entity.UserStatusActive,
		}
		customErr := errors.New("custom hook error")

		// 1. FindByEmail
		repo.FindByEmailFn = func(ctx context.Context, email string) (*entity.User, error) {
			return hookUser, customErr
		}
		res, err := repo.FindByEmail(ctx, seededUser.Email)
		if !errors.Is(err, customErr) || res.ID != 999 {
			t.Fatalf("FindByEmailFn did not override slice store: got %v, %v", res, err)
		}

		// 2. FindByID
		repo.FindByIDFn = func(ctx context.Context, id uint64) (*entity.User, error) {
			return hookUser, customErr
		}
		res, err = repo.FindByID(ctx, 1)
		if !errors.Is(err, customErr) || res.ID != 999 {
			t.Fatalf("FindByIDFn did not override slice store: got %v, %v", res, err)
		}

		// 3. FindByEmailAnyStatus
		repo.FindByEmailAnyStatusFn = func(ctx context.Context, email string) (*entity.User, error) {
			return hookUser, customErr
		}
		res, err = repo.FindByEmailAnyStatus(ctx, seededUser.Email)
		if !errors.Is(err, customErr) || res.ID != 999 {
			t.Fatalf("FindByEmailAnyStatusFn did not override slice store: got %v, %v", res, err)
		}

		// 4. FindByIDAnyStatus
		repo.FindByIDAnyStatusFn = func(ctx context.Context, id uint64) (*entity.User, error) {
			return hookUser, customErr
		}
		res, err = repo.FindByIDAnyStatus(ctx, 1)
		if !errors.Is(err, customErr) || res.ID != 999 {
			t.Fatalf("FindByIDAnyStatusFn did not override slice store: got %v, %v", res, err)
		}

		// 5. Create
		createCalled := false
		repo.CreateFn = func(ctx context.Context, user *entity.User) error {
			createCalled = true
			return customErr
		}
		err = repo.Create(ctx, &entity.User{Email: "test@zentrix.io"})
		if !errors.Is(err, customErr) || !createCalled {
			t.Fatalf("CreateFn did not override slice store: %v", err)
		}
		if repo.CreateCount != 0 {
			t.Fatalf("CreateCount should not increment when CreateFn is set: got %d", repo.CreateCount)
		}

		// 6. Update
		updateCalled := false
		repo.UpdateFn = func(ctx context.Context, user *entity.User) error {
			updateCalled = true
			return customErr
		}
		err = repo.Update(ctx, seededUser)
		if !errors.Is(err, customErr) || !updateCalled {
			t.Fatalf("UpdateFn did not override slice store: %v", err)
		}
		if repo.UpdateCount != 0 {
			t.Fatalf("UpdateCount should not increment when UpdateFn is set: got %d", repo.UpdateCount)
		}
	})

	t.Run("MockAdminRepository: hooks override populated slice store", func(t *testing.T) {
		adminID := uuid.New()
		seededAdmin := &entity.Admin{
			ID:     adminID,
			Email:  "admin@zentrix.io",
			Role:   entity.AdminRoleSuperAdmin,
			Status: entity.AdminStatusActive,
		}
		repo := NewMockAdminRepository(seededAdmin)

		hookAdmin := &entity.Admin{
			ID:     uuid.New(),
			Email:  "hookadmin@zentrix.io",
			Role:   entity.AdminRoleOperator,
			Status: entity.AdminStatusActive,
		}
		customErr := errors.New("admin hook error")

		repo.FindByEmailFn = func(ctx context.Context, email string) (*entity.Admin, error) {
			return hookAdmin, customErr
		}
		a, err := repo.FindByEmail(ctx, seededAdmin.Email)
		if !errors.Is(err, customErr) || a != hookAdmin {
			t.Fatalf("Admin FindByEmailFn failed hook override: %v, %v", a, err)
		}

		repo.FindByIDFn = func(ctx context.Context, id uuid.UUID) (*entity.Admin, error) {
			return hookAdmin, customErr
		}
		a, err = repo.FindByID(ctx, adminID)
		if !errors.Is(err, customErr) || a != hookAdmin {
			t.Fatalf("Admin FindByIDFn failed hook override: %v, %v", a, err)
		}

		repo.CreateFn = func(ctx context.Context, admin *entity.Admin) error {
			return customErr
		}
		err = repo.Create(ctx, &entity.Admin{Email: "create@admin.com"})
		if !errors.Is(err, customErr) || repo.CreateCount != 0 {
			t.Fatalf("Admin CreateFn failed hook override: %v", err)
		}

		repo.UpdateFn = func(ctx context.Context, admin *entity.Admin) error {
			return customErr
		}
		err = repo.Update(ctx, seededAdmin)
		if !errors.Is(err, customErr) || repo.UpdateCount != 0 {
			t.Fatalf("Admin UpdateFn failed hook override: %v", err)
		}
	})

	t.Run("MockTenantRepository: hooks override populated slice store", func(t *testing.T) {
		tenantID := uuid.New()
		seededTenant := &entity.Tenant{
			ID:     tenantID,
			Code:   "zentrix-broker",
			Name:   "Zentrix Broker",
			Status: entity.TenantStatusActive,
		}
		repo := NewMockTenantRepository(seededTenant)

		hookTenant := &entity.Tenant{
			ID:     uuid.New(),
			Code:   "hook-broker",
			Name:   "Hook Broker",
			Status: entity.TenantStatusActive,
		}
		customErr := errors.New("tenant hook error")

		repo.FindByCodeFn = func(ctx context.Context, code string) (*entity.Tenant, error) {
			return hookTenant, customErr
		}
		tn, err := repo.FindByCode(ctx, seededTenant.Code)
		if !errors.Is(err, customErr) || tn != hookTenant {
			t.Fatalf("Tenant FindByCodeFn failed hook override")
		}

		repo.FindByIDFn = func(ctx context.Context, id uuid.UUID) (*entity.Tenant, error) {
			return hookTenant, customErr
		}
		tn, err = repo.FindByID(ctx, tenantID)
		if !errors.Is(err, customErr) || tn != hookTenant {
			t.Fatalf("Tenant FindByIDFn failed hook override")
		}

		repo.CreateFn = func(ctx context.Context, tenant *entity.Tenant) error {
			return customErr
		}
		err = repo.Create(ctx, &entity.Tenant{Code: "new"})
		if !errors.Is(err, customErr) || repo.CreateCount != 0 {
			t.Fatalf("Tenant CreateFn failed hook override")
		}

		repo.UpdateFn = func(ctx context.Context, tenant *entity.Tenant) error {
			return customErr
		}
		err = repo.Update(ctx, seededTenant)
		if !errors.Is(err, customErr) || repo.UpdateCount != 0 {
			t.Fatalf("Tenant UpdateFn failed hook override")
		}
	})

	t.Run("MockTenantUserRepository: hooks override populated slice store", func(t *testing.T) {
		tuID := uuid.New()
		tenantID := uuid.New()
		seededTU := &entity.TenantUser{
			ID:               tuID,
			TenantID:         tenantID,
			UserID:           42,
			ExternalUserUUID: "ext-42",
			Role:             entity.RoleF1,
			Status:           entity.TenantUserStatusActive,
		}
		repo := NewMockTenantUserRepository(seededTU)

		hookTU := &entity.TenantUser{
			ID:               uuid.New(),
			TenantID:         uuid.New(),
			UserID:           999,
			ExternalUserUUID: "hook-ext",
			Role:             entity.RoleF0,
			Status:           entity.TenantUserStatusActive,
		}
		customErr := errors.New("tu hook error")

		repo.FindByIDFn = func(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error) {
			return hookTU, customErr
		}
		tu, err := repo.FindByID(ctx, tuID)
		if !errors.Is(err, customErr) || tu != hookTU {
			t.Fatalf("TenantUser FindByIDFn failed hook override")
		}

		repo.FindByExternalUUIDFn = func(ctx context.Context, tid uuid.UUID, ext string) (*entity.TenantUser, error) {
			return hookTU, customErr
		}
		tu, err = repo.FindByExternalUUID(ctx, tenantID, "ext-42")
		if !errors.Is(err, customErr) || tu != hookTU {
			t.Fatalf("TenantUser FindByExternalUUIDFn failed hook override")
		}

		repo.FindByUserIDFn = func(ctx context.Context, tid uuid.UUID, uid uint64) (*entity.TenantUser, error) {
			return hookTU, customErr
		}
		tu, err = repo.FindByUserID(ctx, tenantID, 42)
		if !errors.Is(err, customErr) || tu != hookTU {
			t.Fatalf("TenantUser FindByUserIDFn failed hook override")
		}

		repo.CreateFn = func(ctx context.Context, tu *entity.TenantUser) error {
			return customErr
		}
		err = repo.Create(ctx, &entity.TenantUser{})
		if !errors.Is(err, customErr) || repo.CreateCount != 0 {
			t.Fatalf("TenantUser CreateFn failed hook override")
		}

		repo.CreateMembershipFn = func(ctx context.Context, user *entity.User, membership *entity.TenantUser) error {
			return customErr
		}
		err = repo.CreateMembership(ctx, &entity.User{}, &entity.TenantUser{})
		if !errors.Is(err, customErr) || repo.CreateMembershipCount != 0 {
			t.Fatalf("TenantUser CreateMembershipFn failed hook override")
		}

		repo.UpdateFn = func(ctx context.Context, tu *entity.TenantUser) error {
			return customErr
		}
		err = repo.Update(ctx, seededTU)
		if !errors.Is(err, customErr) || repo.UpdateCount != 0 {
			t.Fatalf("TenantUser UpdateFn failed hook override")
		}
	})
}

// ---------------------------------------------------------------------------
// Dimension 2: Slice Store Edge Cases (Empty, Nil, Deep Copy Isolation)
// ---------------------------------------------------------------------------

func TestChallenger_EmptySliceStoreOperations(t *testing.T) {
	ctx := context.Background()

	t.Run("MockUserRepository on empty store returns exact sentinels", func(t *testing.T) {
		repo := NewMockUserRepository()
		if len(repo.Rows) != 0 {
			t.Fatalf("expected empty rows, got %d", len(repo.Rows))
		}
		if repo.NextID != 1 {
			t.Fatalf("expected NextID 1, got %d", repo.NextID)
		}

		// Lookups return ErrUserNotFound
		_, err := repo.FindByEmail(ctx, "nonexistent@test.com")
		if !errors.Is(err, repository.ErrUserNotFound) {
			t.Fatalf("expected ErrUserNotFound, got %v", err)
		}

		_, err = repo.FindByID(ctx, 1)
		if !errors.Is(err, repository.ErrUserNotFound) {
			t.Fatalf("expected ErrUserNotFound, got %v", err)
		}

		_, err = repo.FindByEmailAnyStatus(ctx, "nonexistent@test.com")
		if !errors.Is(err, repository.ErrUserNotFound) {
			t.Fatalf("expected ErrUserNotFound, got %v", err)
		}

		_, err = repo.FindByIDAnyStatus(ctx, 1)
		if !errors.Is(err, repository.ErrUserNotFound) {
			t.Fatalf("expected ErrUserNotFound, got %v", err)
		}

		// Update on empty returns ErrUserNotFound
		err = repo.Update(ctx, &entity.User{ID: 1, Email: "test@test.com"})
		if !errors.Is(err, repository.ErrUserNotFound) {
			t.Fatalf("expected ErrUserNotFound, got %v", err)
		}

		// Create on empty succeeds and assigns ID 1
		newUser := &entity.User{Email: "first@test.com", Status: entity.UserStatusActive}
		err = repo.Create(ctx, newUser)
		if err != nil || newUser.ID != 1 {
			t.Fatalf("expected successful create with ID 1, got err %v, id %d", err, newUser.ID)
		}
		if len(repo.Rows) != 1 || repo.NextID != 2 {
			t.Fatalf("expected 1 row and NextID 2, got rows %d, NextID %d", len(repo.Rows), repo.NextID)
		}
	})

	t.Run("MockAdminRepository on empty store returns ErrAdminNotFound", func(t *testing.T) {
		repo := NewMockAdminRepository()
		_, err := repo.FindByEmail(ctx, "admin@test.com")
		if !errors.Is(err, repository.ErrAdminNotFound) {
			t.Fatalf("expected ErrAdminNotFound, got %v", err)
		}

		_, err = repo.FindByID(ctx, uuid.New())
		if !errors.Is(err, repository.ErrAdminNotFound) {
			t.Fatalf("expected ErrAdminNotFound, got %v", err)
		}

		err = repo.Update(ctx, &entity.Admin{ID: uuid.New(), Email: "admin@test.com"})
		if !errors.Is(err, repository.ErrAdminNotFound) {
			t.Fatalf("expected ErrAdminNotFound, got %v", err)
		}

		newAdmin := &entity.Admin{Email: "first@admin.com", Status: entity.AdminStatusActive}
		err = repo.Create(ctx, newAdmin)
		if err != nil || newAdmin.ID == uuid.Nil {
			t.Fatalf("expected successful create with generated UUID, got err %v, id %v", err, newAdmin.ID)
		}
	})

	t.Run("MockTenantRepository on empty store returns ErrTenantNotFound", func(t *testing.T) {
		repo := NewMockTenantRepository()
		_, err := repo.FindByCode(ctx, "none")
		if !errors.Is(err, repository.ErrTenantNotFound) {
			t.Fatalf("expected ErrTenantNotFound, got %v", err)
		}

		_, err = repo.FindByID(ctx, uuid.New())
		if !errors.Is(err, repository.ErrTenantNotFound) {
			t.Fatalf("expected ErrTenantNotFound, got %v", err)
		}

		err = repo.Update(ctx, &entity.Tenant{ID: uuid.New(), Code: "none"})
		if !errors.Is(err, repository.ErrTenantNotFound) {
			t.Fatalf("expected ErrTenantNotFound, got %v", err)
		}

		newTenant := &entity.Tenant{Code: "first", Status: entity.TenantStatusActive}
		err = repo.Create(ctx, newTenant)
		if err != nil || newTenant.ID == uuid.Nil {
			t.Fatalf("expected successful create with generated UUID, got err %v, id %v", err, newTenant.ID)
		}
	})

	t.Run("MockTenantUserRepository on empty store returns ErrTenantUserNotFound", func(t *testing.T) {
		repo := NewMockTenantUserRepository()
		_, err := repo.FindByID(ctx, uuid.New())
		if !errors.Is(err, repository.ErrTenantUserNotFound) {
			t.Fatalf("expected ErrTenantUserNotFound, got %v", err)
		}

		_, err = repo.FindByExternalUUID(ctx, uuid.New(), "ext")
		if !errors.Is(err, repository.ErrTenantUserNotFound) {
			t.Fatalf("expected ErrTenantUserNotFound, got %v", err)
		}

		_, err = repo.FindByUserID(ctx, uuid.New(), 1)
		if !errors.Is(err, repository.ErrTenantUserNotFound) {
			t.Fatalf("expected ErrTenantUserNotFound, got %v", err)
		}

		err = repo.Update(ctx, &entity.TenantUser{ID: uuid.New()})
		if !errors.Is(err, repository.ErrTenantUserNotFound) {
			t.Fatalf("expected ErrTenantUserNotFound, got %v", err)
		}

		newTU := &entity.TenantUser{TenantID: uuid.New(), UserID: 10, ExternalUserUUID: "sub-1"}
		err = repo.Create(ctx, newTU)
		if err != nil || newTU.ID == uuid.Nil {
			t.Fatalf("expected successful create with generated UUID, got err %v, id %v", err, newTU.ID)
		}
	})
}

func TestChallenger_SeedingWithNilPointersDoesNotPanic(t *testing.T) {
	u1 := &entity.User{ID: 10, Email: "u1@test.com", Status: entity.UserStatusActive}
	u2 := &entity.User{ID: 30, Email: "u2@test.com", Status: entity.UserStatusActive}

	// Pass nil pointers among valid pointers
	repo := NewMockUserRepository(nil, u1, nil, u2, nil)
	if len(repo.Rows) != 2 {
		t.Fatalf("expected 2 filtered rows, got %d", len(repo.Rows))
	}
	if repo.NextID != 31 {
		t.Fatalf("expected NextID 31, got %d", repo.NextID)
	}

	a1 := &entity.Admin{ID: uuid.New(), Email: "a1@test.com"}
	adminRepo := NewMockAdminRepository(nil, a1, nil)
	if len(adminRepo.Rows) != 1 {
		t.Fatalf("expected 1 admin row, got %d", len(adminRepo.Rows))
	}

	t1 := &entity.Tenant{ID: uuid.New(), Code: "t1"}
	tenantRepo := NewMockTenantRepository(nil, t1, nil)
	if len(tenantRepo.Rows) != 1 {
		t.Fatalf("expected 1 tenant row, got %d", len(tenantRepo.Rows))
	}

	tu1 := &entity.TenantUser{ID: uuid.New(), ExternalUserUUID: "tu1"}
	tuRepo := NewMockTenantUserRepository(nil, tu1, nil)
	if len(tuRepo.Rows) != 1 {
		t.Fatalf("expected 1 tenant user row, got %d", len(tuRepo.Rows))
	}
}

func TestChallenger_MemoryIsolationAgainstPointerMutation(t *testing.T) {
	ctx := context.Background()

	original := &entity.User{
		ID:     5,
		Name:   "Original Name",
		Email:  "iso@test.com",
		Status: entity.UserStatusActive,
	}

	repo := NewMockUserRepository(original)

	// 1. Modifying input struct after seeding should NOT alter internal store
	original.Name = "Directly Mutated Post Seed"
	found, err := repo.FindByID(ctx, 5)
	if err != nil || found.Name != "Original Name" {
		t.Fatalf("slice store was mutated via external seed reference: got %s, want Original Name", found.Name)
	}

	// 2. Modifying returned struct from Find should NOT alter internal store without calling Update
	found.Name = "Directly Mutated From Find"
	refetched, err := repo.FindByID(ctx, 5)
	if err != nil || refetched.Name != "Original Name" {
		t.Fatalf("slice store was mutated via returned pointer reference: got %s, want Original Name", refetched.Name)
	}

	// 3. Modifying input struct after Create should NOT alter internal store
	createdUser := &entity.User{
		Name:   "Created Initial",
		Email:  "created@test.com",
		Status: entity.UserStatusActive,
	}
	err = repo.Create(ctx, createdUser)
	if err != nil {
		t.Fatalf("unexpected create error: %v", err)
	}
	createdUser.Name = "Created Externally Mutated"

	checkCreated, err := repo.FindByEmail(ctx, "created@test.com")
	if err != nil || checkCreated.Name != "Created Initial" {
		t.Fatalf("slice store was mutated via Create argument reference: got %s, want Created Initial", checkCreated.Name)
	}
}

// ---------------------------------------------------------------------------
// Dimension 3: Status Filtering Matrix
// ---------------------------------------------------------------------------

func TestChallenger_UserStatusFilteringMatrix(t *testing.T) {
	ctx := context.Background()

	statuses := []string{
		entity.UserStatusActive,
		entity.UserStatusLocked,
		entity.UserStatusDisabled,
		"SUSPENDED",
		"PENDING",
		"DELETED",
	}

	var users []*entity.User
	for i, st := range statuses {
		users = append(users, &entity.User{
			ID:     uint64(i + 1),
			Email:  fmt.Sprintf("status_%s@test.com", st),
			Name:   fmt.Sprintf("User %s", st),
			Status: st,
		})
	}

	repo := NewMockUserRepository(users...)

	for _, st := range statuses {
		email := fmt.Sprintf("status_%s@test.com", st)
		id := uint64(0)
		for _, u := range users {
			if u.Status == st {
				id = u.ID
				break
			}
		}

		// FindByEmail & FindByID: strictly ACTIVE only
		foundByEmail, errByEmail := repo.FindByEmail(ctx, email)
		foundByID, errByID := repo.FindByID(ctx, id)

		if st == entity.UserStatusActive {
			if errByEmail != nil || foundByEmail.ID != id {
				t.Fatalf("expected to find active user by email %s, got err: %v", email, errByEmail)
			}
			if errByID != nil || foundByID.ID != id {
				t.Fatalf("expected to find active user by ID %d, got err: %v", id, errByID)
			}
		} else {
			if !errors.Is(errByEmail, repository.ErrUserNotFound) {
				t.Fatalf("expected ErrUserNotFound for non-active status %s on FindByEmail, got %v", st, errByEmail)
			}
			if !errors.Is(errByID, repository.ErrUserNotFound) {
				t.Fatalf("expected ErrUserNotFound for non-active status %s on FindByID, got %v", st, errByID)
			}
		}

		// FindByEmailAnyStatus & FindByIDAnyStatus: MUST return all statuses
		anyByEmail, errAnyEmail := repo.FindByEmailAnyStatus(ctx, email)
		if errAnyEmail != nil || anyByEmail.ID != id || anyByEmail.Status != st {
			t.Fatalf("FindByEmailAnyStatus failed for status %s: got %v, err: %v", st, anyByEmail, errAnyEmail)
		}

		anyByID, errAnyID := repo.FindByIDAnyStatus(ctx, id)
		if errAnyID != nil || anyByID.ID != id || anyByID.Status != st {
			t.Fatalf("FindByIDAnyStatus failed for status %s: got %v, err: %v", st, anyByID, errAnyID)
		}
	}
}

func TestChallenger_AdminStatusFilteringMatrix(t *testing.T) {
	ctx := context.Background()

	adminActiveID := uuid.New()
	adminDisabledID := uuid.New()

	activeAdmin := &entity.Admin{
		ID:     adminActiveID,
		Email:  "active@admin.com",
		Role:   entity.AdminRoleSuperAdmin,
		Status: entity.AdminStatusActive,
	}
	disabledAdmin := &entity.Admin{
		ID:     adminDisabledID,
		Email:  "disabled@admin.com",
		Role:   entity.AdminRoleOperator,
		Status: entity.AdminStatusDisabled,
	}

	repo := NewMockAdminRepository(activeAdmin, disabledAdmin)

	// Active must be found
	found, err := repo.FindByEmail(ctx, "active@admin.com")
	if err != nil || found.ID != adminActiveID {
		t.Fatalf("expected active admin found by email, got %v, err: %v", found, err)
	}

	found, err = repo.FindByID(ctx, adminActiveID)
	if err != nil || found.ID != adminActiveID {
		t.Fatalf("expected active admin found by ID, got %v, err: %v", found, err)
	}

	// Disabled must return ErrAdminNotFound
	_, err = repo.FindByEmail(ctx, "disabled@admin.com")
	if !errors.Is(err, repository.ErrAdminNotFound) {
		t.Fatalf("expected ErrAdminNotFound for disabled admin by email, got %v", err)
	}

	_, err = repo.FindByID(ctx, adminDisabledID)
	if !errors.Is(err, repository.ErrAdminNotFound) {
		t.Fatalf("expected ErrAdminNotFound for disabled admin by ID, got %v", err)
	}
}

// ---------------------------------------------------------------------------
// Dimension 4: Multi-Tenant Isolation & Duplicate Matrix
// ---------------------------------------------------------------------------

func TestChallenger_MultiTenantIsolationAndDuplicateConstraints(t *testing.T) {
	ctx := context.Background()

	tenantA := uuid.New()
	tenantB := uuid.New()

	repo := NewMockTenantUserRepository()

	// 1. Create membership for ext-user-1 in Tenant A
	tuA := &entity.TenantUser{
		TenantID:         tenantA,
		UserID:           101,
		ExternalUserUUID: "shared-external-id",
		Role:             entity.RoleF1,
		Status:           entity.TenantUserStatusActive,
	}
	err := repo.Create(ctx, tuA)
	if err != nil {
		t.Fatalf("unexpected error creating tuA: %v", err)
	}

	// 2. Same external UUID in Tenant B MUST be allowed (multi-tenant isolation)
	tuB := &entity.TenantUser{
		TenantID:         tenantB,
		UserID:           102,
		ExternalUserUUID: "shared-external-id",
		Role:             entity.RoleF2,
		Status:           entity.TenantUserStatusActive,
	}
	err = repo.Create(ctx, tuB)
	if err != nil {
		t.Fatalf("same external UUID in different tenant should be allowed, got: %v", err)
	}

	// 3. FindByExternalUUID returns exact tenant match
	resA, err := repo.FindByExternalUUID(ctx, tenantA, "shared-external-id")
	if err != nil || resA.TenantID != tenantA || resA.UserID != 101 {
		t.Fatalf("failed to retrieve Tenant A membership: %v, err: %v", resA, err)
	}

	resB, err := repo.FindByExternalUUID(ctx, tenantB, "shared-external-id")
	if err != nil || resB.TenantID != tenantB || resB.UserID != 102 {
		t.Fatalf("failed to retrieve Tenant B membership: %v, err: %v", resB, err)
	}

	// 4. Duplicate external UUID in same Tenant A MUST return ErrDuplicate
	tuADup := &entity.TenantUser{
		TenantID:         tenantA,
		UserID:           103,
		ExternalUserUUID: "shared-external-id",
	}
	err = repo.Create(ctx, tuADup)
	if !errors.Is(err, repository.ErrDuplicate) {
		t.Fatalf("expected ErrDuplicate on duplicate external UUID in same tenant, got %v", err)
	}

	// 5. Duplicate UserID in same Tenant A MUST return ErrDuplicate
	tuAUserDup := &entity.TenantUser{
		TenantID:         tenantA,
		UserID:           101,
		ExternalUserUUID: "different-external-id",
	}
	err = repo.Create(ctx, tuAUserDup)
	if !errors.Is(err, repository.ErrDuplicate) {
		t.Fatalf("expected ErrDuplicate on duplicate UserID in same tenant, got %v", err)
	}
}

// ---------------------------------------------------------------------------
// Dimension 5: CreateMembership Edge Cases
// ---------------------------------------------------------------------------

func TestChallenger_CreateMembership_EdgeCases(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()

	t.Run("CreateMembership fails when UserRepo.Create fails", func(t *testing.T) {
		userRepo := NewMockUserRepository()
		userRepo.CreateFn = func(ctx context.Context, user *entity.User) error {
			return repository.ErrDuplicate
		}

		tuRepo := NewMockTenantUserRepository()
		tuRepo.UserRepo = userRepo

		u := &entity.User{Email: "dup@zentrix.io"}
		mem := &entity.TenantUser{TenantID: tenantID, ExternalUserUUID: "ext-dup"}

		err := tuRepo.CreateMembership(ctx, u, mem)
		if !errors.Is(err, repository.ErrDuplicate) {
			t.Fatalf("expected ErrDuplicate from UserRepo failure, got %v", err)
		}
		if len(tuRepo.Rows) != 0 {
			t.Fatalf("expected no membership saved on UserRepo error, got %d", len(tuRepo.Rows))
		}
	})

	t.Run("CreateMembership with existing non-zero user.ID does not invoke UserRepo.Create", func(t *testing.T) {
		userRepo := NewMockUserRepository()
		userRepo.CreateFn = func(ctx context.Context, user *entity.User) error {
			t.Fatal("UserRepo.Create should not be called when user.ID > 0")
			return nil
		}

		tuRepo := NewMockTenantUserRepository()
		tuRepo.UserRepo = userRepo

		existingUser := &entity.User{ID: 777, Email: "existing777@zentrix.io"}
		mem := &entity.TenantUser{TenantID: tenantID, ExternalUserUUID: "ext-777"}

		err := tuRepo.CreateMembership(ctx, existingUser, mem)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if mem.UserID != 777 {
			t.Fatalf("expected membership UserID 777, got %d", mem.UserID)
		}
	})
}

// ---------------------------------------------------------------------------
// Dimension 6: Concurrency Safety with Custom Synchronized Hooks
// ---------------------------------------------------------------------------

func TestChallenger_ConcurrentHookUsageUnderHighLoad(t *testing.T) {
	ctx := context.Background()

	// Verify that callers using synchronized hooks (as designed for concurrent tests)
	// experience zero races and correct atomic tallying.
	repo := NewMockUserRepository()

	var counter int64
	var mu sync.Mutex
	createdEmails := make(map[string]bool)

	repo.CreateFn = func(ctx context.Context, user *entity.User) error {
		mu.Lock()
		defer mu.Unlock()
		if createdEmails[user.Email] {
			return repository.ErrDuplicate
		}
		createdEmails[user.Email] = true
		atomic.AddInt64(&counter, 1)
		return nil
	}

	const goroutines = 50
	var wg sync.WaitGroup
	wg.Add(goroutines)

	for i := 0; i < goroutines; i++ {
		email := fmt.Sprintf("concurrent_%d@zentrix.io", i)
		go func(e string) {
			defer wg.Done()
			_ = repo.Create(ctx, &entity.User{Email: e})
		}(email)
	}

	wg.Wait()

	if counter != int64(goroutines) {
		t.Fatalf("expected %d concurrent creations via hook, got %d", goroutines, counter)
	}
}

// ---------------------------------------------------------------------------
// Dimension 7: Case Insensitivity & Whitespace Trimming
// ---------------------------------------------------------------------------

func TestChallenger_CaseInsensitivityAndTrimmingOracle(t *testing.T) {
	ctx := context.Background()

	user := &entity.User{
		ID:     42,
		Email:  "User.Name+Tag@Example.COM",
		Status: entity.UserStatusActive,
	}
	repo := NewMockUserRepository(user)

	variations := []string{
		"user.name+tag@example.com",
		"USER.NAME+TAG@EXAMPLE.COM",
		"  User.Name+Tag@Example.COM  ",
		"\tuser.name+tag@example.com\n",
	}

	for _, v := range variations {
		found, err := repo.FindByEmail(ctx, v)
		if err != nil || found.ID != 42 {
			t.Fatalf("failed to match variation %q: %v, err: %v", v, found, err)
		}

		foundAny, errAny := repo.FindByEmailAnyStatus(ctx, v)
		if errAny != nil || foundAny.ID != 42 {
			t.Fatalf("failed to match variation in AnyStatus %q: %v, err: %v", v, foundAny, errAny)
		}
	}

	// Tenant code variation
	tenant := &entity.Tenant{
		ID:   uuid.New(),
		Code: "Broker_Code_123",
	}
	tenantRepo := NewMockTenantRepository(tenant)

	tVariations := []string{
		"broker_code_123",
		"BROKER_CODE_123",
		"  Broker_Code_123  ",
	}
	for _, tv := range tVariations {
		foundT, err := tenantRepo.FindByCode(ctx, tv)
		if err != nil || foundT.ID != tenant.ID {
			t.Fatalf("failed to match tenant code variation %q: %v, err: %v", tv, foundT, err)
		}
	}
}

// ---------------------------------------------------------------------------
// Dimension 8: Deep Integration between TenantUserRepository & UserRepository
// ---------------------------------------------------------------------------

func TestChallenger_CreateMembership_UserRepoCrossStoreIntegration(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()

	userRepo := NewMockUserRepository()
	tuRepo := NewMockTenantUserRepository()
	tuRepo.UserRepo = userRepo

	newUser := &entity.User{
		Name:   "Cross-Repo Trader",
		Email:  "trader_cross@zentrix.io",
		Status: entity.UserStatusActive,
	}
	membership := &entity.TenantUser{
		TenantID:         tenantID,
		ExternalUserUUID: "broker-sub-999",
		Role:             entity.RoleF2,
		Status:           entity.TenantUserStatusActive,
	}

	err := tuRepo.CreateMembership(ctx, newUser, membership)
	if err != nil {
		t.Fatalf("unexpected error during CreateMembership: %v", err)
	}

	// 1. Verify user received NextID from userRepo
	if newUser.ID != 1 {
		t.Fatalf("expected newUser.ID 1, got %d", newUser.ID)
	}

	// 2. Verify membership received matching UserID and generated UUID
	if membership.UserID != 1 || membership.ID == uuid.Nil {
		t.Fatalf("membership not linked correctly: UserID=%d, ID=%v", membership.UserID, membership.ID)
	}

	// 3. Verify user is retrievable via userRepo.FindByID and FindByEmail
	foundUserByID, err := userRepo.FindByID(ctx, 1)
	if err != nil || foundUserByID.Email != "trader_cross@zentrix.io" {
		t.Fatalf("created user not found in userRepo by ID: %v, err: %v", foundUserByID, err)
	}

	foundUserByEmail, err := userRepo.FindByEmail(ctx, "trader_cross@zentrix.io")
	if err != nil || foundUserByEmail.ID != 1 {
		t.Fatalf("created user not found in userRepo by Email: %v, err: %v", foundUserByEmail, err)
	}

	// 4. Verify membership is retrievable via tuRepo.FindByID, FindByExternalUUID, and FindByUserID
	foundMemByID, err := tuRepo.FindByID(ctx, membership.ID)
	if err != nil || foundMemByID.UserID != 1 {
		t.Fatalf("membership not found by ID: %v, err: %v", foundMemByID, err)
	}

	foundMemByExt, err := tuRepo.FindByExternalUUID(ctx, tenantID, "broker-sub-999")
	if err != nil || foundMemByExt.ID != membership.ID {
		t.Fatalf("membership not found by ExternalUUID: %v, err: %v", foundMemByExt, err)
	}

	foundMemByUID, err := tuRepo.FindByUserID(ctx, tenantID, 1)
	if err != nil || foundMemByUID.ID != membership.ID {
		t.Fatalf("membership not found by UserID: %v, err: %v", foundMemByUID, err)
	}
}

// ---------------------------------------------------------------------------
// Dimension 9: IsUniqueViolation Robustness Matrix
// ---------------------------------------------------------------------------

func TestChallenger_IsUniqueViolation_RobustnessMatrix(t *testing.T) {
	// 1. Standard 23505
	pg23505 := &pgconn.PgError{Code: "23505"}
	if !repository.IsUniqueViolation(pg23505) {
		t.Fatal("expected IsUniqueViolation to be true for pgconn 23505")
	}

	// 2. Other SQL state
	pg42P01 := &pgconn.PgError{Code: "42P01"}
	if repository.IsUniqueViolation(pg42P01) {
		t.Fatal("expected IsUniqueViolation to be false for pgconn 42P01")
	}

	// 3. Wrapped pgconn error
	wrapped23505 := fmt.Errorf("query failed: %w", pg23505)
	if !repository.IsUniqueViolation(wrapped23505) {
		t.Fatal("expected IsUniqueViolation to be true for wrapped 23505")
	}

	// 4. Typed nil pointer (*pgconn.PgError)(nil) wrapped in generic error
	var typedNilPgErr *pgconn.PgError
	wrappedTypedNil := fmt.Errorf("wrapper: %w", typedNilPgErr)
	if repository.IsUniqueViolation(wrappedTypedNil) {
		t.Fatal("expected IsUniqueViolation to be false for typed nil pgerror")
	}

	// 5. Generic nil error
	if repository.IsUniqueViolation(nil) {
		t.Fatal("expected IsUniqueViolation to be false for nil error")
	}

	// 6. Generic unrelated error
	if repository.IsUniqueViolation(errors.New("connection reset by peer")) {
		t.Fatal("expected IsUniqueViolation to be false for generic error")
	}
}

// ---------------------------------------------------------------------------
// Dimension 10: MockTransactionManager Edge Cases
// ---------------------------------------------------------------------------

func TestChallenger_MockTransactionManager_EdgeCases(t *testing.T) {
	ctx := context.Background()

	t.Run("Context propagation to inline closure", func(t *testing.T) {
		tm := NewMockTransactionManager()
		type ctxKey struct{}
		ctxVal := context.WithValue(ctx, ctxKey{}, "zentrix-tx-val")

		err := tm.WithinTransaction(ctxVal, func(txCtx context.Context) error {
			val := txCtx.Value(ctxKey{})
			if val != "zentrix-tx-val" {
				t.Fatalf("expected context value propagated, got %v", val)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("unexpected tx error: %v", err)
		}
	})

	t.Run("Hook can simulate retry on transient failure", func(t *testing.T) {
		attempts := 0
		tm := &MockTransactionManager{
			WithinTransactionFn: func(txCtx context.Context, fn func(context.Context) error) error {
				for i := 0; i < 3; i++ {
					attempts++
					err := fn(txCtx)
					if err == nil {
						return nil
					}
				}
				return errors.New("retries exhausted")
			},
		}

		closureCount := 0
		err := tm.WithinTransaction(ctx, func(txCtx context.Context) error {
			closureCount++
			if closureCount < 3 {
				return errors.New("transient lock error")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("expected eventual success via hook retry, got err: %v", err)
		}
		if attempts != 3 || closureCount != 3 {
			t.Fatalf("expected 3 attempts, got attempts=%d, closures=%d", attempts, closureCount)
		}
	})
}
