package testutil

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
)

// -----------------------------------------------------------------------------
// Compile-time Interface Verification for Challenger 2
// -----------------------------------------------------------------------------

var (
	_ repository.UserRepository       = (*MockUserRepository)(nil)
	_ repository.AdminRepository      = (*MockAdminRepository)(nil)
	_ repository.TenantRepository     = (*MockTenantRepository)(nil)
	_ repository.TenantUserRepository = (*MockTenantUserRepository)(nil)
)

// -----------------------------------------------------------------------------
// 1. MockTransactionManager Behavior, Errors, and Hook Overrides
// -----------------------------------------------------------------------------

func TestChallenger2_MockTransactionManager_DeepVerification(t *testing.T) {
	ctx := context.Background()

	t.Run("default inline execution and error propagation", func(t *testing.T) {
		tm := NewMockTransactionManager()

		// 1. Successful execution
		executed := false
		err := tm.WithinTransaction(ctx, func(txCtx context.Context) error {
			executed = true
			return nil
		})
		if err != nil {
			t.Fatalf("unexpected error on success: %v", err)
		}
		if !executed {
			t.Fatal("expected closure to run inline")
		}

		// 2. Custom sentinel error propagation
		sentinelErr := errors.New("database locked")
		err = tm.WithinTransaction(ctx, func(txCtx context.Context) error {
			return sentinelErr
		})
		if !errors.Is(err, sentinelErr) {
			t.Fatalf("expected sentinel error %v, got %v", sentinelErr, err)
		}

		// 3. Wrapped error propagation
		wrappedErr := fmt.Errorf("transaction failed: %w", sentinelErr)
		err = tm.WithinTransaction(ctx, func(txCtx context.Context) error {
			return wrappedErr
		})
		if !errors.Is(err, sentinelErr) {
			t.Fatalf("expected wrapped error to match sentinel, got %v", err)
		}
	})

	t.Run("hook overrides inline execution completely", func(t *testing.T) {
		hookErr := errors.New("simulated hook failure")
		hookCalled := false
		inlineCalled := false

		tm := &MockTransactionManager{
			WithinTransactionFn: func(hookCtx context.Context, fn func(context.Context) error) error {
				hookCalled = true
				return hookErr
			},
		}

		err := tm.WithinTransaction(ctx, func(txCtx context.Context) error {
			inlineCalled = true
			return nil
		})

		if !hookCalled {
			t.Fatal("expected WithinTransactionFn hook to be called")
		}
		if inlineCalled {
			t.Fatal("inline closure should NOT run when hook is provided and doesn't invoke it")
		}
		if !errors.Is(err, hookErr) {
			t.Fatalf("expected hookErr %v, got %v", hookErr, err)
		}
	})

	t.Run("hook context enrichment and rollback simulation", func(t *testing.T) {
		type txCtxMarker struct{}
		rolledBack := false
		committed := false

		tm := &MockTransactionManager{
			WithinTransactionFn: func(hookCtx context.Context, fn func(context.Context) error) error {
				txCtx := context.WithValue(hookCtx, txCtxMarker{}, "active_tx")
				err := fn(txCtx)
				if err != nil {
					rolledBack = true
					return err
				}
				committed = true
				return nil
			},
		}

		// Test failure case triggers rollback
		testErr := errors.New("logic error inside tx")
		err := tm.WithinTransaction(ctx, func(txCtx context.Context) error {
			if marker, ok := txCtx.Value(txCtxMarker{}).(string); !ok || marker != "active_tx" {
				t.Fatalf("expected context marker active_tx, got %v", marker)
			}
			return testErr
		})
		if !errors.Is(err, testErr) {
			t.Fatalf("expected error %v, got %v", testErr, err)
		}
		if !rolledBack || committed {
			t.Fatalf("expected rolledBack=true, committed=false; got rolledBack=%v, committed=%v", rolledBack, committed)
		}

		// Test success case triggers commit
		rolledBack = false
		committed = false
		err = tm.WithinTransaction(ctx, func(txCtx context.Context) error {
			return nil
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rolledBack || !committed {
			t.Fatalf("expected rolledBack=false, committed=true; got rolledBack=%v, committed=%v", rolledBack, committed)
		}
	})

	t.Run("nested WithinTransaction calls", func(t *testing.T) {
		tm := NewMockTransactionManager()
		depth := 0

		err := tm.WithinTransaction(ctx, func(ctx1 context.Context) error {
			depth++
			return tm.WithinTransaction(ctx1, func(ctx2 context.Context) error {
				depth++
				return tm.WithinTransaction(ctx2, func(ctx3 context.Context) error {
					depth++
					return nil
				})
			})
		})

		if err != nil {
			t.Fatalf("unexpected nested error: %v", err)
		}
		if depth != 3 {
			t.Fatalf("expected depth 3, got %d", depth)
		}
	})

	t.Run("context cancellation propagation", func(t *testing.T) {
		tm := NewMockTransactionManager()
		cancelCtx, cancel := context.WithCancel(ctx)
		cancel() // Cancel immediately

		err := tm.WithinTransaction(cancelCtx, func(txCtx context.Context) error {
			return txCtx.Err()
		})

		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})
}

// -----------------------------------------------------------------------------
// 2. MockTenantUserRepository.CreateMembership In-Depth Empirical Challenge
// -----------------------------------------------------------------------------

func TestChallenger2_CreateMembership_EmpiricalMatrix(t *testing.T) {
	ctx := context.Background()

	t.Run("with UserRepo - provisions user when user.ID == 0", func(t *testing.T) {
		userRepo := NewMockUserRepository()
		tuRepo := NewMockTenantUserRepository()
		tuRepo.UserRepo = userRepo

		tenantID := uuid.New()
		newUser := &entity.User{
			Name:   "Challenger User",
			Email:  "challenger@zentrix.io",
			Status: entity.UserStatusActive,
		}
		membership := &entity.TenantUser{
			TenantID:         tenantID,
			ExternalUserUUID: "ext-uuid-challenger-1",
			Role:             entity.RoleF2,
			Status:           entity.TenantUserStatusActive,
		}

		err := tuRepo.CreateMembership(ctx, newUser, membership)
		if err != nil {
			t.Fatalf("unexpected CreateMembership error: %v", err)
		}

		// Verify user was provisioned
		if newUser.ID != 1 {
			t.Fatalf("expected newUser.ID 1, got %d", newUser.ID)
		}
		if userRepo.CreateCount != 1 {
			t.Fatalf("expected userRepo.CreateCount 1, got %d", userRepo.CreateCount)
		}
		if tuRepo.CreateMembershipCount != 1 {
			t.Fatalf("expected tuRepo.CreateMembershipCount 1, got %d", tuRepo.CreateMembershipCount)
		}

		// Verify membership was linked
		if membership.UserID != 1 {
			t.Fatalf("expected membership.UserID 1, got %d", membership.UserID)
		}
		if membership.ID == uuid.Nil {
			t.Fatal("expected membership.ID to be assigned UUID")
		}

		// Verify querying back
		fetchedUser, err := userRepo.FindByID(ctx, 1)
		if err != nil || fetchedUser.Email != "challenger@zentrix.io" {
			t.Fatalf("failed to query back user: %v", err)
		}
		fetchedTU, err := tuRepo.FindByID(ctx, membership.ID)
		if err != nil || fetchedTU.UserID != 1 {
			t.Fatalf("failed to query back tenant user: %v", err)
		}
	})

	t.Run("with UserRepo - duplicate user email collision aborts without persisting membership", func(t *testing.T) {
		existingUser := &entity.User{
			ID:     10,
			Email:  "existing@zentrix.io",
			Status: entity.UserStatusActive,
		}
		userRepo := NewMockUserRepository(existingUser)
		tuRepo := NewMockTenantUserRepository()
		tuRepo.UserRepo = userRepo

		tenantID := uuid.New()
		newUser := &entity.User{
			ID:     0,
			Email:  "EXISTING@zentrix.io", // Case-insensitive collision
			Status: entity.UserStatusActive,
		}
		membership := &entity.TenantUser{
			TenantID:         tenantID,
			ExternalUserUUID: "ext-collision-sub",
			Role:             entity.RoleF2,
		}

		err := tuRepo.CreateMembership(ctx, newUser, membership)
		if !errors.Is(err, repository.ErrDuplicate) {
			t.Fatalf("expected ErrDuplicate from email collision, got %v", err)
		}
		if len(tuRepo.Rows) != 0 {
			t.Fatalf("expected tuRepo.Rows to be empty on collision, got %d rows", len(tuRepo.Rows))
		}
	})

	t.Run("with UserRepo - existing user.ID > 0 does NOT invoke UserRepo.Create", func(t *testing.T) {
		existingUser := &entity.User{
			ID:     88,
			Email:  "user88@zentrix.io",
			Status: entity.UserStatusActive,
		}
		userRepo := NewMockUserRepository(existingUser)
		tuRepo := NewMockTenantUserRepository()
		tuRepo.UserRepo = userRepo

		tenantID := uuid.New()
		membership := &entity.TenantUser{
			TenantID:         tenantID,
			ExternalUserUUID: "ext-uuid-88",
			Role:             entity.RoleF1,
			Status:           entity.TenantUserStatusActive,
		}

		err := tuRepo.CreateMembership(ctx, existingUser, membership)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if userRepo.CreateCount != 0 {
			t.Fatalf("expected userRepo.CreateCount to remain 0, got %d", userRepo.CreateCount)
		}
		if tuRepo.CreateMembershipCount != 1 {
			t.Fatalf("expected tuRepo.CreateMembershipCount 1, got %d", tuRepo.CreateMembershipCount)
		}
		if membership.UserID != 88 {
			t.Fatalf("expected membership.UserID 88, got %d", membership.UserID)
		}
	})

	t.Run("without UserRepo (nil) - generates non-zero user.ID and links membership", func(t *testing.T) {
		tuRepo := NewMockTenantUserRepository() // UserRepo is nil

		tenantID := uuid.New()
		user := &entity.User{ID: 0, Email: "orphan@zentrix.io"}
		membership := &entity.TenantUser{
			TenantID:         tenantID,
			ExternalUserUUID: "orphan-ext-uuid",
			Role:             entity.RoleF2,
		}

		err := tuRepo.CreateMembership(ctx, user, membership)
		if err != nil {
			t.Fatalf("unexpected CreateMembership error without UserRepo: %v", err)
		}

		if user.ID == 0 {
			t.Fatal("expected generated user.ID to be non-zero")
		}
		if membership.UserID != user.ID {
			t.Fatalf("expected membership.UserID %d == user.ID %d", membership.UserID, user.ID)
		}
		if membership.ID == uuid.Nil {
			t.Fatal("expected membership.ID to be assigned UUID")
		}
		if len(tuRepo.Rows) != 1 {
			t.Fatalf("expected 1 row in tuRepo.Rows, got %d", len(tuRepo.Rows))
		}
	})

	t.Run("preserves explicitly provided membership.ID", func(t *testing.T) {
		tuRepo := NewMockTenantUserRepository()
		tenantID := uuid.New()
		explicitID := uuid.New()

		user := &entity.User{ID: 55, Email: "explicit@zentrix.io"}
		membership := &entity.TenantUser{
			ID:               explicitID,
			TenantID:         tenantID,
			ExternalUserUUID: "explicit-sub",
			Role:             entity.RoleF0,
		}

		err := tuRepo.CreateMembership(ctx, user, membership)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if membership.ID != explicitID {
			t.Fatalf("expected explicit ID %s to be preserved, got %s", explicitID, membership.ID)
		}
	})

	t.Run("duplicate constraints matrix", func(t *testing.T) {
		tenantA := uuid.New()
		tenantB := uuid.New()

		existing := &entity.TenantUser{
			ID:               uuid.New(),
			TenantID:         tenantA,
			UserID:           100,
			ExternalUserUUID: "sub-100",
			Role:             entity.RoleF2,
			Status:           entity.TenantUserStatusActive,
		}
		tuRepo := NewMockTenantUserRepository(existing)

		// 1. Same tenant, same external UUID -> ErrDuplicate
		user1 := &entity.User{ID: 101, Email: "user1@zentrix.io"}
		m1 := &entity.TenantUser{
			TenantID:         tenantA,
			ExternalUserUUID: "sub-100", // collision
		}
		err := tuRepo.CreateMembership(ctx, user1, m1)
		if !errors.Is(err, repository.ErrDuplicate) {
			t.Fatalf("expected ErrDuplicate on same tenant external UUID, got %v", err)
		}

		// 2. Same tenant, same user ID -> ErrDuplicate
		user2 := &entity.User{ID: 100, Email: "user2@zentrix.io"} // user ID collision
		m2 := &entity.TenantUser{
			TenantID:         tenantA,
			ExternalUserUUID: "sub-different",
		}
		err = tuRepo.CreateMembership(ctx, user2, m2)
		if !errors.Is(err, repository.ErrDuplicate) {
			t.Fatalf("expected ErrDuplicate on same tenant user ID, got %v", err)
		}

		// 3. Different tenant, same external UUID -> SUCCESS
		user3 := &entity.User{ID: 102, Email: "user3@zentrix.io"}
		m3 := &entity.TenantUser{
			TenantID:         tenantB, // different tenant
			ExternalUserUUID: "sub-100",
		}
		err = tuRepo.CreateMembership(ctx, user3, m3)
		if err != nil {
			t.Fatalf("expected cross-tenant external UUID to succeed, got %v", err)
		}

		// 4. Different tenant, same user ID -> SUCCESS
		user4 := &entity.User{ID: 100, Email: "user4@zentrix.io"}
		m4 := &entity.TenantUser{
			TenantID:         tenantB, // different tenant
			ExternalUserUUID: "sub-tenantB-user100",
		}
		err = tuRepo.CreateMembership(ctx, user4, m4)
		if err != nil {
			t.Fatalf("expected cross-tenant user ID to succeed, got %v", err)
		}
	})

	t.Run("hook precedence - CreateMembershipFn overrides slice operations", func(t *testing.T) {
		tuRepo := NewMockTenantUserRepository()
		hookInvoked := false
		hookErr := errors.New("hook CreateMembership failure")

		tuRepo.CreateMembershipFn = func(ctx context.Context, user *entity.User, membership *entity.TenantUser) error {
			hookInvoked = true
			return hookErr
		}

		err := tuRepo.CreateMembership(ctx, &entity.User{}, &entity.TenantUser{})
		if !hookInvoked {
			t.Fatal("expected CreateMembershipFn to be called")
		}
		if !errors.Is(err, hookErr) {
			t.Fatalf("expected hookErr %v, got %v", hookErr, err)
		}
		if len(tuRepo.Rows) != 0 {
			t.Fatalf("expected 0 rows in slice store when hook is used, got %d", len(tuRepo.Rows))
		}
	})
}

// -----------------------------------------------------------------------------
// 3. Sentinel Error Identity & Pointer Equality Matrix
// -----------------------------------------------------------------------------

func TestChallenger2_SentinelErrorIdentity_PointerAndWrapped(t *testing.T) {
	ctx := context.Background()

	t.Run("exact pointer equality across all mock repositories", func(t *testing.T) {
		userRepo := NewMockUserRepository()
		adminRepo := NewMockAdminRepository()
		tenantRepo := NewMockTenantRepository()
		tuRepo := NewMockTenantUserRepository()

		// MockUserRepository: ErrUserNotFound
		_, err := userRepo.FindByID(ctx, 12345)
		if err != repository.ErrUserNotFound {
			t.Fatalf("expected exact pointer repository.ErrUserNotFound, got %v", err)
		}
		_, err = userRepo.FindByEmail(ctx, "none@zentrix.io")
		if err != repository.ErrUserNotFound {
			t.Fatalf("expected exact pointer repository.ErrUserNotFound, got %v", err)
		}
		_, err = userRepo.FindByIDAnyStatus(ctx, 12345)
		if err != repository.ErrUserNotFound {
			t.Fatalf("expected exact pointer repository.ErrUserNotFound, got %v", err)
		}
		_, err = userRepo.FindByEmailAnyStatus(ctx, "none@zentrix.io")
		if err != repository.ErrUserNotFound {
			t.Fatalf("expected exact pointer repository.ErrUserNotFound, got %v", err)
		}
		err = userRepo.Update(ctx, &entity.User{ID: 12345})
		if err != repository.ErrUserNotFound {
			t.Fatalf("expected exact pointer repository.ErrUserNotFound on Update, got %v", err)
		}

		// MockUserRepository: ErrDuplicate
		_ = userRepo.Create(ctx, &entity.User{Email: "dup@zentrix.io", Status: entity.UserStatusActive})
		err = userRepo.Create(ctx, &entity.User{Email: "dup@zentrix.io"})
		if err != repository.ErrDuplicate {
			t.Fatalf("expected exact pointer repository.ErrDuplicate on Create, got %v", err)
		}

		// MockAdminRepository: ErrAdminNotFound
		_, err = adminRepo.FindByID(ctx, uuid.New())
		if err != repository.ErrAdminNotFound {
			t.Fatalf("expected exact pointer repository.ErrAdminNotFound, got %v", err)
		}
		_, err = adminRepo.FindByEmail(ctx, "none@zentrix.io")
		if err != repository.ErrAdminNotFound {
			t.Fatalf("expected exact pointer repository.ErrAdminNotFound, got %v", err)
		}
		err = adminRepo.Update(ctx, &entity.Admin{ID: uuid.New()})
		if err != repository.ErrAdminNotFound {
			t.Fatalf("expected exact pointer repository.ErrAdminNotFound on Update, got %v", err)
		}

		// MockAdminRepository: ErrDuplicate
		adminID := uuid.New()
		_ = adminRepo.Create(ctx, &entity.Admin{ID: adminID, Email: "admin@zentrix.io", Status: entity.AdminStatusActive})
		err = adminRepo.Create(ctx, &entity.Admin{Email: "admin@zentrix.io"})
		if err != repository.ErrDuplicate {
			t.Fatalf("expected exact pointer repository.ErrDuplicate on Admin Create, got %v", err)
		}

		// MockTenantRepository: ErrTenantNotFound
		_, err = tenantRepo.FindByID(ctx, uuid.New())
		if err != repository.ErrTenantNotFound {
			t.Fatalf("expected exact pointer repository.ErrTenantNotFound, got %v", err)
		}
		_, err = tenantRepo.FindByCode(ctx, "missing_code")
		if err != repository.ErrTenantNotFound {
			t.Fatalf("expected exact pointer repository.ErrTenantNotFound, got %v", err)
		}
		err = tenantRepo.Update(ctx, &entity.Tenant{ID: uuid.New()})
		if err != repository.ErrTenantNotFound {
			t.Fatalf("expected exact pointer repository.ErrTenantNotFound on Update, got %v", err)
		}

		// MockTenantRepository: ErrDuplicate
		_ = tenantRepo.Create(ctx, &entity.Tenant{Code: "exness", Status: entity.TenantStatusActive})
		err = tenantRepo.Create(ctx, &entity.Tenant{Code: "EXNESS"})
		if err != repository.ErrDuplicate {
			t.Fatalf("expected exact pointer repository.ErrDuplicate on Tenant Create, got %v", err)
		}

		// MockTenantUserRepository: ErrTenantUserNotFound
		_, err = tuRepo.FindByID(ctx, uuid.New())
		if err != repository.ErrTenantUserNotFound {
			t.Fatalf("expected exact pointer repository.ErrTenantUserNotFound, got %v", err)
		}
		_, err = tuRepo.FindByExternalUUID(ctx, uuid.New(), "none")
		if err != repository.ErrTenantUserNotFound {
			t.Fatalf("expected exact pointer repository.ErrTenantUserNotFound, got %v", err)
		}
		_, err = tuRepo.FindByUserID(ctx, uuid.New(), 999)
		if err != repository.ErrTenantUserNotFound {
			t.Fatalf("expected exact pointer repository.ErrTenantUserNotFound, got %v", err)
		}
		err = tuRepo.Update(ctx, &entity.TenantUser{ID: uuid.New()})
		if err != repository.ErrTenantUserNotFound {
			t.Fatalf("expected exact pointer repository.ErrTenantUserNotFound on Update, got %v", err)
		}

		// MockTenantUserRepository: ErrDuplicate
		tid := uuid.New()
		_ = tuRepo.Create(ctx, &entity.TenantUser{TenantID: tid, ExternalUserUUID: "dup-sub", Status: entity.TenantUserStatusActive})
		err = tuRepo.Create(ctx, &entity.TenantUser{TenantID: tid, ExternalUserUUID: "dup-sub"})
		if err != repository.ErrDuplicate {
			t.Fatalf("expected exact pointer repository.ErrDuplicate on TenantUser Create, got %v", err)
		}
	})

	t.Run("wrapped error matching via errors.Is", func(t *testing.T) {
		sentinels := []error{
			repository.ErrUserNotFound,
			repository.ErrAdminNotFound,
			repository.ErrTenantNotFound,
			repository.ErrTenantUserNotFound,
			repository.ErrDuplicate,
		}

		for _, s := range sentinels {
			wrapped := fmt.Errorf("context failure: %w", s)
			if !errors.Is(wrapped, s) {
				t.Fatalf("errors.Is failed for wrapped sentinel: %v", s)
			}
			doubleWrapped := fmt.Errorf("outer wrapper: %w", wrapped)
			if !errors.Is(doubleWrapped, s) {
				t.Fatalf("errors.Is failed for double-wrapped sentinel: %v", s)
			}
		}
	})

	t.Run("IsUniqueViolation defense matrix", func(t *testing.T) {
		// Valid PG 23505
		pg23505 := &pgconn.PgError{Code: "23505"}
		if !repository.IsUniqueViolation(pg23505) {
			t.Fatal("expected IsUniqueViolation to be true for code 23505")
		}

		// PG 23503 (Foreign key)
		pg23503 := &pgconn.PgError{Code: "23503"}
		if repository.IsUniqueViolation(pg23503) {
			t.Fatal("expected IsUniqueViolation to be false for code 23503")
		}

		// Typed nil (*pgconn.PgError)(nil) - must not panic
		var typedNil *pgconn.PgError
		if repository.IsUniqueViolation(typedNil) {
			t.Fatal("expected IsUniqueViolation to be false for typed nil error")
		}

		// Untyped nil
		if repository.IsUniqueViolation(nil) {
			t.Fatal("expected IsUniqueViolation to be false for nil")
		}

		// Domain ErrDuplicate is NOT a pgconn.PgError
		if repository.IsUniqueViolation(repository.ErrDuplicate) {
			t.Fatal("expected IsUniqueViolation to be false for domain ErrDuplicate")
		}

		// Wrapped PG 23505
		wrappedPg := fmt.Errorf("insert failed: %w", pg23505)
		if !repository.IsUniqueViolation(wrappedPg) {
			t.Fatal("expected IsUniqueViolation to be true for wrapped 23505")
		}
	})
}

// -----------------------------------------------------------------------------
// 4. Pointer Mutation and Store Immutability Verification
// -----------------------------------------------------------------------------

func TestChallenger2_PointerMutationAndDataIsolation(t *testing.T) {
	ctx := context.Background()

	t.Run("modifying returned User pointer does not mutate mock store", func(t *testing.T) {
		repo := NewMockUserRepository(&entity.User{
			ID:     1,
			Name:   "Original User",
			Email:  "orig@zentrix.io",
			Status: entity.UserStatusActive,
		})

		user, err := repo.FindByID(ctx, 1)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		user.Name = "Malicious Mutated Name"
		user.Email = "mutated@zentrix.io"

		refetched, err := repo.FindByID(ctx, 1)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if refetched.Name != "Original User" || refetched.Email != "orig@zentrix.io" {
			t.Fatalf("store was mutated via returned pointer! got %s, %s", refetched.Name, refetched.Email)
		}
	})

	t.Run("modifying struct passed to Create does not mutate mock store", func(t *testing.T) {
		repo := NewMockUserRepository()
		u := &entity.User{
			Name:   "Before Create",
			Email:  "before@zentrix.io",
			Status: entity.UserStatusActive,
		}
		err := repo.Create(ctx, u)
		if err != nil {
			t.Fatalf("unexpected create error: %v", err)
		}

		// Mutate caller struct
		u.Name = "After Create Mutation"

		refetched, err := repo.FindByID(ctx, u.ID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if refetched.Name != "Before Create" {
			t.Fatalf("store was mutated via caller struct mutation! got %s", refetched.Name)
		}
	})

	t.Run("modifying returned TenantUser pointer does not mutate mock store", func(t *testing.T) {
		tuID := uuid.New()
		tenantID := uuid.New()
		repo := NewMockTenantUserRepository(&entity.TenantUser{
			ID:               tuID,
			TenantID:         tenantID,
			UserID:           10,
			ExternalUserUUID: "orig-sub",
			Role:             entity.RoleF2,
			Status:           entity.TenantUserStatusActive,
		})

		tu, err := repo.FindByID(ctx, tuID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		tu.Role = entity.RoleF0
		tu.ExternalUserUUID = "mutated-sub"

		refetched, err := repo.FindByID(ctx, tuID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if refetched.Role != entity.RoleF2 || refetched.ExternalUserUUID != "orig-sub" {
			t.Fatalf("tenant user store was mutated via returned pointer!")
		}
	})
}
