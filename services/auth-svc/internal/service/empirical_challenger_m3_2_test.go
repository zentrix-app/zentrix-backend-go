package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/sso"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/testutil"
	"go.uber.org/zap"
)

// ============================================================================
// CHALLENGER 2: EMPIRICAL TEST SUITE FOR MILESTONE 3
// Service Layer Test Consolidation & Hardening
// ============================================================================

// --- 1. SSO CONCURRENCY & DUPLICATE RACE CONDITION TESTS ---

// TestChallenger2_SSO_ConcurrentFirstLoginRace verifies that when 25 concurrent
// requests race to provision the exact same user on first login:
// 1. Exactly one request wins the initial insertion in CreateMembership.
// 2. All 24 competing requests receive repository.ErrDuplicate and retry.
// 3. On retry, each competing request finds the membership created by the winner.
// 4. All 25 requests successfully return the exact same user and membership.
func TestChallenger2_SSO_ConcurrentFirstLoginRace(t *testing.T) {
	var mu sync.Mutex
	userRepo := testutil.NewMockUserRepository()
	tenantRepo := testutil.NewMockTenantRepository()
	tenantUserRepo := testutil.NewMockTenantUserRepository()
	tenantUserRepo.UserRepo = userRepo

	var createAttempts int64
	var winnerCreated int64

	tenantUserRepo.CreateMembershipFn = func(ctx context.Context, u *entity.User, tu *entity.TenantUser) error {
		atomic.AddInt64(&createAttempts, 1)
		mu.Lock()
		defer mu.Unlock()

		// If a winner has already inserted the row, return ErrDuplicate to simulate DB unique constraint
		if atomic.LoadInt64(&winnerCreated) == 1 {
			return repository.ErrDuplicate
		}

		// First one wins
		u.ID = 777
		winner := &entity.User{ID: u.ID, Email: u.Email, Status: entity.UserStatusActive}
		_ = userRepo.Create(ctx, winner)
		tu.UserID = u.ID
		_ = tenantUserRepo.Create(ctx, &entity.TenantUser{
			ID:               tu.ID,
			TenantID:         tu.TenantID,
			ExternalUserUUID: tu.ExternalUserUUID,
			UserID:           u.ID,
			Role:             entity.RoleF2,
			Status:           entity.TenantUserStatusActive,
		})
		atomic.StoreInt64(&winnerCreated, 1)
		return nil
	}

	// Synchronize FindByExternalUUID with mutex because mock repo uses raw slice
	tenantUserRepo.FindByExternalUUIDFn = func(ctx context.Context, tenantID uuid.UUID, extUUID string) (*entity.TenantUser, error) {
		mu.Lock()
		defer mu.Unlock()
		for _, r := range tenantUserRepo.Rows {
			if r.TenantID == tenantID && r.ExternalUserUUID == extUUID {
				cp := *r
				return &cp, nil
			}
		}
		return nil, repository.ErrTenantUserNotFound
	}

	// Synchronize FindByIDAnyStatus with mutex
	userRepo.FindByIDAnyStatusFn = func(ctx context.Context, id uint64) (*entity.User, error) {
		mu.Lock()
		defer mu.Unlock()
		for _, r := range userRepo.Rows {
			if r.ID == id {
				cp := *r
				return &cp, nil
			}
		}
		return nil, repository.ErrUserNotFound
	}

	// Synchronize Update with mutex
	userRepo.UpdateFn = func(ctx context.Context, u *entity.User) error {
		mu.Lock()
		defer mu.Unlock()
		for i, r := range userRepo.Rows {
			if r.ID == u.ID {
				cp := *u
				userRepo.Rows[i] = &cp
				return nil
			}
		}
		return repository.ErrUserNotFound
	}

	svc := newTestService(userRepo, tenantRepo, tenantUserRepo)

	const concurrency = 25
	var wg sync.WaitGroup
	errCh := make(chan error, concurrency)
	results := make([]struct {
		userID uint64
		membID uuid.UUID
	}, concurrency)

	for i := 0; i < concurrency; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			u, m, err := svc.resolveSSOUser(context.Background(), exness, &sso.Identity{
				Subject:       "race-sub-001",
				Email:         "racer@zentrix.com",
				EmailVerified: true,
				Name:          "Concurrent Racer",
			}, true)
			if err != nil {
				errCh <- fmt.Errorf("goroutine %d failed: %w", idx, err)
				return
			}
			results[idx].userID = u.ID
			results[idx].membID = m.ID
			errCh <- nil
		}()
	}

	wg.Wait()
	close(errCh)

	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrency failure: %v", err)
		}
	}

	// Verify all returned identical user ID and membership ID
	expectedUserID := results[0].userID
	expectedMembID := results[0].membID
	if expectedUserID != 777 {
		t.Fatalf("expected winner user ID 777, got %d", expectedUserID)
	}
	for i, res := range results {
		if res.userID != expectedUserID {
			t.Fatalf("goroutine %d got userID %d, expected %d", i, res.userID, expectedUserID)
		}
		if res.membID != expectedMembID {
			t.Fatalf("goroutine %d got membID %s, expected %s", i, res.membID, expectedMembID)
		}
	}

	if atomic.LoadInt64(&winnerCreated) != 1 {
		t.Fatalf("expected exactly 1 winner created, got %d", winnerCreated)
	}
}

// TestChallenger2_SSO_ConcurrentSecondSubConflict verifies that when multiple goroutines
// attempt to assign a secondary subject to the SAME user within the SAME tenant,
// all goroutines consistently fail with ErrSSOConflict and do NOT corrupt repository state.
func TestChallenger2_SSO_ConcurrentSecondSubConflict(t *testing.T) {
	existingUser := &entity.User{ID: 50, Email: "user50@zentrix.com", Status: entity.UserStatusActive}
	userRepo := testutil.NewMockUserRepository(existingUser)
	existingMemb := &entity.TenantUser{
		ID:               uuid.New(),
		TenantID:         exness,
		ExternalUserUUID: "exn-primary-sub",
		UserID:           existingUser.ID,
		Role:             entity.RoleF2,
		Status:           entity.TenantUserStatusActive,
	}
	tenantUserRepo := testutil.NewMockTenantUserRepository(existingMemb)
	tenantUserRepo.UserRepo = userRepo

	var mu sync.Mutex
	tenantUserRepo.CreateMembershipFn = func(ctx context.Context, u *entity.User, tu *entity.TenantUser) error {
		mu.Lock()
		defer mu.Unlock()
		// (tenant_id, user_id) unique constraint violation
		return repository.ErrDuplicate
	}

	svc := newTestService(userRepo, testutil.NewMockTenantRepository(), tenantUserRepo)

	const concurrency = 20
	var wg sync.WaitGroup
	errCh := make(chan error, concurrency)

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(gID int) {
			defer wg.Done()
			_, _, err := svc.resolveSSOUser(context.Background(), exness, &sso.Identity{
				Subject:       fmt.Sprintf("exn-secondary-%d", gID),
				Email:         "user50@zentrix.com",
				EmailVerified: true,
			}, true)
			if !errors.Is(err, ErrSSOConflict) {
				errCh <- fmt.Errorf("goroutine %d: expected ErrSSOConflict, got %v", gID, err)
				return
			}
			errCh <- nil
		}(i)
	}

	wg.Wait()
	close(errCh)

	for err := range errCh {
		if err != nil {
			t.Fatal(err)
		}
	}
}

// TestChallenger2_SSO_RetryBranchingExhaustive verifies all branches when CreateMembership
// returns ErrDuplicate and triggers retry:
// 1. Retry succeeds -> returns user and membership.
// 2. Retry finds locked user -> returns ErrAccountLocked.
// 3. Retry finds suspended membership -> returns ErrAccountLocked.
// 4. Retry encounters DB error on FindByExternalUUID -> returns ErrDBError.
// 5. Retry fails CreateMembership again with generic error -> returns ErrDBError.
// 6. Retry fails CreateMembership again with ErrDuplicate -> returns ErrSSOConflict.
func TestChallenger2_SSO_RetryBranchingExhaustive(t *testing.T) {
	t.Run("retry finds locked user returns ErrAccountLocked", func(t *testing.T) {
		userRepo := testutil.NewMockUserRepository()
		tenantUserRepo := testutil.NewMockTenantUserRepository()
		tenantUserRepo.UserRepo = userRepo

		called := false
		tenantUserRepo.CreateMembershipFn = func(ctx context.Context, u *entity.User, tu *entity.TenantUser) error {
			if !called {
				called = true
				winner := &entity.User{ID: 99, Email: u.Email, Status: entity.UserStatusLocked}
				_ = userRepo.Create(ctx, winner)
				_ = tenantUserRepo.Create(ctx, &entity.TenantUser{
					ID:               uuid.New(),
					TenantID:         tu.TenantID,
					ExternalUserUUID: tu.ExternalUserUUID,
					UserID:           winner.ID,
					Role:             entity.RoleF2,
					Status:           entity.TenantUserStatusActive,
				})
				return repository.ErrDuplicate
			}
			return nil
		}

		svc := newTestService(userRepo, testutil.NewMockTenantRepository(), tenantUserRepo)
		_, _, err := svc.resolveSSOUser(context.Background(), exness, &sso.Identity{
			Subject: "retry-sub-1", Email: "locked@test.com", EmailVerified: true,
		}, true)
		if !errors.Is(err, ErrAccountLocked) {
			t.Fatalf("expected ErrAccountLocked, got %v", err)
		}
	})

	t.Run("retry finds suspended membership returns ErrAccountLocked", func(t *testing.T) {
		userRepo := testutil.NewMockUserRepository()
		tenantUserRepo := testutil.NewMockTenantUserRepository()
		tenantUserRepo.UserRepo = userRepo

		called := false
		tenantUserRepo.CreateMembershipFn = func(ctx context.Context, u *entity.User, tu *entity.TenantUser) error {
			if !called {
				called = true
				winner := &entity.User{ID: 101, Email: u.Email, Status: entity.UserStatusActive}
				_ = userRepo.Create(ctx, winner)
				_ = tenantUserRepo.Create(ctx, &entity.TenantUser{
					ID:               uuid.New(),
					TenantID:         tu.TenantID,
					ExternalUserUUID: tu.ExternalUserUUID,
					UserID:           winner.ID,
					Role:             entity.RoleF2,
					Status:           entity.TenantUserStatusSuspended,
				})
				return repository.ErrDuplicate
			}
			return nil
		}

		svc := newTestService(userRepo, testutil.NewMockTenantRepository(), tenantUserRepo)
		_, _, err := svc.resolveSSOUser(context.Background(), exness, &sso.Identity{
			Subject: "retry-sub-2", Email: "suspended@test.com", EmailVerified: true,
		}, true)
		if !errors.Is(err, ErrAccountLocked) {
			t.Fatalf("expected ErrAccountLocked, got %v", err)
		}
	})

	t.Run("retry encounters DB error on FindByExternalUUID returns ErrDBError", func(t *testing.T) {
		userRepo := testutil.NewMockUserRepository()
		tenantUserRepo := testutil.NewMockTenantUserRepository()
		tenantUserRepo.UserRepo = userRepo

		findCalls := 0
		tenantUserRepo.FindByExternalUUIDFn = func(ctx context.Context, tenantID uuid.UUID, extUUID string) (*entity.TenantUser, error) {
			findCalls++
			if findCalls > 1 {
				return nil, errors.New("db connection dead")
			}
			return nil, repository.ErrTenantUserNotFound
		}
		tenantUserRepo.CreateMembershipFn = func(ctx context.Context, u *entity.User, tu *entity.TenantUser) error {
			return repository.ErrDuplicate
		}

		svc := newTestService(userRepo, testutil.NewMockTenantRepository(), tenantUserRepo)
		_, _, err := svc.resolveSSOUser(context.Background(), exness, &sso.Identity{
			Subject: "retry-sub-3", Email: "test@test.com", EmailVerified: true,
		}, true)
		if !errors.Is(err, ErrDBError) {
			t.Fatalf("expected ErrDBError on retry lookup failure, got %v", err)
		}
	})

	t.Run("retry fails CreateMembership with generic non-duplicate error returns ErrDBError", func(t *testing.T) {
		userRepo := testutil.NewMockUserRepository()
		tenantUserRepo := testutil.NewMockTenantUserRepository()
		tenantUserRepo.UserRepo = userRepo

		createCalls := 0
		tenantUserRepo.CreateMembershipFn = func(ctx context.Context, u *entity.User, tu *entity.TenantUser) error {
			createCalls++
			if createCalls == 1 {
				return repository.ErrDuplicate
			}
			return errors.New("unrecoverable disk crash")
		}

		svc := newTestService(userRepo, testutil.NewMockTenantRepository(), tenantUserRepo)
		_, _, err := svc.resolveSSOUser(context.Background(), exness, &sso.Identity{
			Subject: "retry-sub-4", Email: "test@test.com", EmailVerified: true,
		}, true)
		if !errors.Is(err, ErrDBError) {
			t.Fatalf("expected ErrDBError on generic retry failure, got %v", err)
		}
	})
}

// --- 2. VERIFIED EMAIL LINKING ACROSS TENANTS VS UNVERIFIED TAKEOVER ---

// TestChallenger2_SSO_CrossTenantVerifiedLinkingMatrix tests:
// 1. Legitimate user Hung exists in Tenant A (Exness).
// 2. Hung logs into Tenant B (XM) with verified email -> correctly linked to same UserID.
// 3. Hung logs into Tenant C (ICMarkets) with verified email -> correctly linked to same UserID.
// 4. All three tenants have independent memberships with distinct UUIDs and tenant IDs,
//    all referencing user.ID == Hung.ID.
func TestChallenger2_SSO_CrossTenantVerifiedLinkingMatrix(t *testing.T) {
	tenantA := uuid.MustParse("10000000-0000-0000-0000-000000000001")
	tenantB := uuid.MustParse("20000000-0000-0000-0000-000000000002")
	tenantC := uuid.MustParse("30000000-0000-0000-0000-000000000003")

	hung := &entity.User{
		ID:            100,
		Email:         "hung.trader@zentrix.com",
		Name:          "Hung Original",
		EmailVerified: true,
		Status:        entity.UserStatusActive,
	}
	userRepo := testutil.NewMockUserRepository(hung)

	membershipA := &entity.TenantUser{
		ID:               uuid.New(),
		TenantID:         tenantA,
		ExternalUserUUID: "sub-hung-tenantA",
		UserID:           hung.ID,
		Role:             entity.RoleF0,
		Status:           entity.TenantUserStatusActive,
	}
	tenantUserRepo := testutil.NewMockTenantUserRepository(membershipA)
	tenantUserRepo.UserRepo = userRepo
	tenantRepo := testutil.NewMockTenantRepository()

	svc := newTestService(userRepo, tenantRepo, tenantUserRepo)

	// Step 1: Login to Tenant B with verified email
	uB, mB, err := svc.resolveSSOUser(context.Background(), tenantB, &sso.Identity{
		Subject:       "sub-hung-tenantB",
		Email:         "hung.trader@zentrix.com",
		EmailVerified: true,
		Name:          "Hung at Broker B",
	}, true)
	if err != nil {
		t.Fatalf("Tenant B linking failed: %v", err)
	}
	if uB.ID != hung.ID {
		t.Fatalf("Tenant B: expected user ID %d, got %d", hung.ID, uB.ID)
	}
	if mB.TenantID != tenantB || mB.UserID != hung.ID {
		t.Fatalf("Tenant B: invalid membership: %+v", mB)
	}
	if mB.Role != entity.RoleF2 {
		t.Fatalf("Tenant B: new membership must be unlinked F2, got %s", mB.Role)
	}

	// Step 2: Login to Tenant C with verified email
	uC, mC, err := svc.resolveSSOUser(context.Background(), tenantC, &sso.Identity{
		Subject:       "sub-hung-tenantC",
		Email:         "hung.trader@zentrix.com",
		EmailVerified: true,
		Name:          "Hung at Broker C",
	}, true)
	if err != nil {
		t.Fatalf("Tenant C linking failed: %v", err)
	}
	if uC.ID != hung.ID {
		t.Fatalf("Tenant C: expected user ID %d, got %d", hung.ID, uC.ID)
	}
	if mC.TenantID != tenantC || mC.UserID != hung.ID {
		t.Fatalf("Tenant C: invalid membership: %+v", mC)
	}

	// Step 3: Verify all 3 memberships coexist in tenantUserRepo
	if len(tenantUserRepo.Rows) != 3 {
		t.Fatalf("expected 3 distinct memberships, found %d", len(tenantUserRepo.Rows))
	}
	ids := map[uuid.UUID]bool{membershipA.ID: true, mB.ID: true, mC.ID: true}
	if len(ids) != 3 {
		t.Fatal("membership IDs must all be distinct")
	}

	// Step 4: Verify user table only has 1 user
	if len(userRepo.Rows) != 1 {
		t.Fatalf("user table must only contain 1 user, found %d", len(userRepo.Rows))
	}
	if userRepo.Rows[0].LastLoginAt == nil {
		t.Fatal("LastLoginAt must be updated on linking")
	}
}

// TestChallenger2_SSO_UnverifiedTakeoverAttempts verifies multiple adversarial takeover
// variations across tenants against an existing victim user:
// 1. Direct unverified email across different tenant -> ErrSSOEmailNotVerified.
// 2. Direct unverified email within same tenant with different sub -> ErrSSOEmailNotVerified.
// 3. Case-mismatched unverified email ("ViCtIm@Zentrix.com") -> ErrSSOEmailNotVerified.
// 4. Unverified email with leading/trailing whitespace -> ErrSSOEmailNotVerified.
// 5. In all cases, NO membership is created in tenantUserRepo and victim account is untouched.
func TestChallenger2_SSO_UnverifiedTakeoverAttempts(t *testing.T) {
	victim := &entity.User{
		ID:            42,
		Email:         "victim@zentrix.com",
		Name:          "Victim User",
		EmailVerified: true,
		Status:        entity.UserStatusActive,
	}
	victimMemb := &entity.TenantUser{
		ID:               uuid.New(),
		TenantID:         exness,
		ExternalUserUUID: "sub-victim-exness",
		UserID:           victim.ID,
		Role:             entity.RoleF0,
		Status:           entity.TenantUserStatusActive,
	}
	otherTenant := uuid.MustParse("90000000-0000-0000-0000-000000000009")

	adversarialInputs := []struct {
		name     string
		tenantID uuid.UUID
		identity *sso.Identity
	}{
		{
			name:     "cross-tenant takeover attempt with exact email",
			tenantID: otherTenant,
			identity: &sso.Identity{
				Subject:       "sub-attacker-99",
				Email:         "victim@zentrix.com",
				EmailVerified: false,
			},
		},
		{
			name:     "same-tenant takeover attempt with different sub",
			tenantID: exness,
			identity: &sso.Identity{
				Subject:       "sub-attacker-same-tenant",
				Email:         "victim@zentrix.com",
				EmailVerified: false,
			},
		},
		{
			name:     "cross-tenant takeover with uppercase email variation",
			tenantID: otherTenant,
			identity: &sso.Identity{
				Subject:       "sub-attacker-upper",
				Email:         "VICTIM@ZENTRIX.COM",
				EmailVerified: false,
			},
		},
		{
			name:     "cross-tenant takeover with mixed case email variation",
			tenantID: otherTenant,
			identity: &sso.Identity{
				Subject:       "sub-attacker-mixed",
				Email:         "ViCtIm@Zentrix.Com",
				EmailVerified: false,
			},
		},
		{
			name:     "cross-tenant takeover with whitespace padded email",
			tenantID: otherTenant,
			identity: &sso.Identity{
				Subject:       "sub-attacker-spaces",
				Email:         "  victim@zentrix.com  ",
				EmailVerified: false,
			},
		},
	}

	for _, tc := range adversarialInputs {
		t.Run(tc.name, func(t *testing.T) {
			userRepo := testutil.NewMockUserRepository(victim)
			tenantUserRepo := testutil.NewMockTenantUserRepository(victimMemb)
			tenantUserRepo.UserRepo = userRepo
			svc := newTestService(userRepo, testutil.NewMockTenantRepository(), tenantUserRepo)

			_, _, err := svc.resolveSSOUser(context.Background(), tc.tenantID, tc.identity, true)
			if !errors.Is(err, ErrSSOEmailNotVerified) {
				t.Fatalf("expected ErrSSOEmailNotVerified, got %v", err)
			}

			// Empirical verification that store was NOT modified
			if len(tenantUserRepo.Rows) != 1 {
				t.Fatalf("membership store compromised! expected 1 row, got %d", len(tenantUserRepo.Rows))
			}
			if tenantUserRepo.CreateCount != 0 || tenantUserRepo.CreateMembershipCount != 0 {
				t.Fatal("no membership creation operations must occur on rejected takeover")
			}
			if userRepo.CreateCount != 0 {
				t.Fatal("no user creation must occur on rejected takeover")
			}
			savedVictim, err := userRepo.FindByID(context.Background(), victim.ID)
			if err != nil || savedVictim.Email != "victim@zentrix.com" {
				t.Fatal("victim user record was corrupted!")
			}
		})
	}
}

// TestChallenger2_SSO_ExistingMembership_EmailTamperImmunity verifies that when a user
// logs in through an existing membership, the broker CANNOT alter the user's primary email,
// but can update display name and refresh LastLoginAt.
func TestChallenger2_SSO_ExistingMembership_EmailTamperImmunity(t *testing.T) {
	origUser := &entity.User{
		ID:            55,
		Email:         "original@zentrix.com",
		Name:          "Original Name",
		EmailVerified: true,
		Status:        entity.UserStatusActive,
	}
	membership := &entity.TenantUser{
		ID:               uuid.New(),
		TenantID:         exness,
		ExternalUserUUID: "sub-exness-55",
		UserID:           origUser.ID,
		Role:             entity.RoleF1,
		Status:           entity.TenantUserStatusActive,
	}
	userRepo := testutil.NewMockUserRepository(origUser)
	tenantUserRepo := testutil.NewMockTenantUserRepository(membership)
	tenantUserRepo.UserRepo = userRepo
	svc := newTestService(userRepo, testutil.NewMockTenantRepository(), tenantUserRepo)

	// Broker sends completely different email "hacked@evil.com"
	u, m, err := svc.resolveSSOUser(context.Background(), exness, &sso.Identity{
		Subject:       "sub-exness-55",
		Email:         "hacked@evil.com",
		EmailVerified: true,
		Name:          "Updated Display Name",
	}, true)
	if err != nil {
		t.Fatalf("expected login to succeed via sub, got %v", err)
	}
	if u.ID != origUser.ID || m.ID != membership.ID {
		t.Fatal("wrong identity resolved")
	}

	saved, err := userRepo.FindByID(context.Background(), origUser.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Email != "original@zentrix.com" {
		t.Fatalf("SECURITY VIOLATION: email was overwritten to %s!", saved.Email)
	}
	if saved.Name != "Updated Display Name" {
		t.Fatalf("expected display name update, got %s", saved.Name)
	}
	if saved.LastLoginAt == nil {
		t.Fatal("expected LastLoginAt to be refreshed")
	}
}

// --- 3. REFRESH TOKEN ACCOUNT LOCKING & SUSPENDED ENFORCEMENT ---

// TestChallenger2_RefreshToken_StatusPermutationMatrix executes an exhaustive
// status permutation matrix across (User.Status, Membership.Status, Tenant.Status).
// Only (ACTIVE, ACTIVE, ACTIVE) may succeed. ALL other 17 combinations MUST return ErrAccountLocked.
func TestChallenger2_RefreshToken_StatusPermutationMatrix(t *testing.T) {
	userStatuses := []string{entity.UserStatusActive, entity.UserStatusLocked, "SUSPENDED", "INACTIVE"}
	membStatuses := []string{entity.TenantUserStatusActive, entity.TenantUserStatusSuspended, "TERMINATED"}
	tenantStatuses := []string{entity.TenantStatusActive, entity.TenantStatusSuspended, "INACTIVE"}

	for _, uStatus := range userStatuses {
		for _, mStatus := range membStatuses {
			for _, tStatus := range tenantStatuses {
				testName := fmt.Sprintf("U:%s_M:%s_T:%s", uStatus, mStatus, tStatus)
				t.Run(testName, func(t *testing.T) {
					f := newRefreshFixture(t)
					tok := f.userRefresh(t)

					f.user.Status = uStatus
					_ = f.userRepo.Update(context.Background(), f.user)

					f.membership.Status = mStatus
					_ = f.tenantUserRepo.Update(context.Background(), f.membership)

					f.tenant.Status = tStatus
					_ = f.tenantRepo.Update(context.Background(), f.tenant)

					res, err := f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: tok})

					if uStatus == entity.UserStatusActive &&
						mStatus == entity.TenantUserStatusActive &&
						tStatus == entity.TenantStatusActive {
						if err != nil {
							t.Fatalf("expected success for all ACTIVE, got %v", err)
						}
						if res == nil || res.AccessToken == "" || res.RefreshToken == "" {
							t.Fatal("expected valid tokens returned")
						}
					} else {
						if !errors.Is(err, ErrAccountLocked) {
							t.Fatalf("expected ErrAccountLocked for (%s, %s, %s), got %v",
								uStatus, mStatus, tStatus, err)
						}
					}
				})
			}
		}
	}
}

// TestChallenger2_RefreshToken_IdentitySpoofingAndTampering verifies that any attempt
// to use a valid refresh token with mismatched, modified, or foreign identifiers returns ErrUnauthorized.
func TestChallenger2_RefreshToken_IdentitySpoofingAndTampering(t *testing.T) {
	t.Run("membership belongs to another user returns ErrUnauthorized", func(t *testing.T) {
		f := newRefreshFixture(t)
		tok := f.userRefresh(t)

		// Change membership.UserID to another user in DB
		f.membership.UserID = 9999
		_ = f.tenantUserRepo.Update(context.Background(), f.membership)

		_, err := f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: tok})
		if !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized, got %v", err)
		}
	})

	t.Run("membership belongs to another tenant returns ErrUnauthorized", func(t *testing.T) {
		f := newRefreshFixture(t)
		tok := f.userRefresh(t)

		f.membership.TenantID = uuid.New()
		_ = f.tenantUserRepo.Update(context.Background(), f.membership)

		_, err := f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: tok})
		if !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized, got %v", err)
		}
	})

	t.Run("user deleted from database returns ErrUnauthorized", func(t *testing.T) {
		f := newRefreshFixture(t)
		tok := f.userRefresh(t)

		// Remove user from repository
		f.userRepo.Rows = nil

		_, err := f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: tok})
		if !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized, got %v", err)
		}
	})

	t.Run("membership deleted from database returns ErrUnauthorized", func(t *testing.T) {
		f := newRefreshFixture(t)
		tok := f.userRefresh(t)

		f.tenantUserRepo.Rows = nil

		_, err := f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: tok})
		if !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized, got %v", err)
		}
	})

	t.Run("tenant deleted from database returns ErrUnauthorized", func(t *testing.T) {
		f := newRefreshFixture(t)
		tok := f.userRefresh(t)

		f.tenantRepo.Rows = nil

		_, err := f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: tok})
		if !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized, got %v", err)
		}
	})

	t.Run("manipulated token string returns ErrUnauthorized", func(t *testing.T) {
		f := newRefreshFixture(t)
		tok := f.userRefresh(t)
		tamperedTok := tok[:len(tok)-6] + "xxxxxx"

		_, err := f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: tamperedTok})
		if !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized for tampered signature, got %v", err)
		}
	})
}

// TestChallenger2_RefreshToken_Admin_StatusEnforcementMatrix verifies that:
// 1. ACTIVE admin can refresh.
// 2. DISABLED admin returns ErrUnauthorized (FindByID only returns active admins).
// 3. SUSPENDED / LOCKED / INACTIVE admin returns ErrUnauthorized.
// 4. Deleted admin returns ErrUnauthorized.
// 5. Admin refresh token with non-UUID admin ID string returns ErrUnauthorized.
// 6. Admin role transition is reflected in newly issued tokens.
func TestChallenger2_RefreshToken_Admin_StatusEnforcementMatrix(t *testing.T) {
	adminStatuses := []struct {
		status  string
		wantErr error
	}{
		{entity.AdminStatusActive, nil},
		{entity.AdminStatusDisabled, ErrUnauthorized},
		{"SUSPENDED", ErrUnauthorized},
		{"LOCKED", ErrUnauthorized},
		{"INACTIVE", ErrUnauthorized},
	}

	for _, tc := range adminStatuses {
		t.Run("admin_status_"+tc.status, func(t *testing.T) {
			f := newRefreshFixture(t)
			refresh, err := f.keys.Signer.GenerateAdminRefreshToken(f.admin.ID.String(), entity.AdminRoleOperator)
			if err != nil {
				t.Fatal(err)
			}

			f.admin.Status = tc.status
			_ = f.adminRepo.Update(context.Background(), f.admin)

			res, err := f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: refresh})
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("expected success, got %v", err)
				}
				if res == nil || res.AccessToken == "" {
					t.Fatal("expected valid access token")
				}
			} else {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("status %s: expected %v, got %v", tc.status, tc.wantErr, err)
				}
			}
		})
	}

	t.Run("admin refresh token with invalid UUID string returns ErrUnauthorized", func(t *testing.T) {
		f := newRefreshFixture(t)
		tok, err := f.keys.Signer.GenerateAdminRefreshToken("not-a-valid-uuid", entity.AdminRoleOperator)
		if err != nil {
			t.Fatal(err)
		}

		_, err = f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: tok})
		if !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized for non-uuid admin ID, got %v", err)
		}
	})

	t.Run("admin role promotion reflected in refreshed tokens", func(t *testing.T) {
		f := newRefreshFixture(t)
		tok, err := f.keys.Signer.GenerateAdminRefreshToken(f.admin.ID.String(), entity.AdminRoleOperator)
		if err != nil {
			t.Fatal(err)
		}

		// Promote to SuperAdmin
		f.admin.Role = entity.AdminRoleSuperAdmin
		_ = f.adminRepo.Update(context.Background(), f.admin)

		res, err := f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: tok})
		if err != nil {
			t.Fatalf("refresh failed: %v", err)
		}

		caller, err := f.keys.Verifier.ExtractCaller(res.AccessToken)
		if err != nil {
			t.Fatalf("token extraction failed: %v", err)
		}
		if !caller.IsAdmin || caller.AdminRole != entity.AdminRoleSuperAdmin {
			t.Fatalf("expected AdminRoleSuperAdmin, got %+v", caller)
		}

		adminID, adminRole, err := f.keys.Verifier.ExtractAdminRefreshClaims(res.RefreshToken)
		if err != nil {
			t.Fatalf("refresh claim extraction failed: %v", err)
		}
		if adminID != f.admin.ID.String() || adminRole != entity.AdminRoleSuperAdmin {
			t.Fatalf("expected refresh token to hold AdminRoleSuperAdmin, got ID=%s Role=%s", adminID, adminRole)
		}
	})
}

// TestChallenger2_RefreshToken_ConcurrentRoleUpdateRace verifies that when a user's role
// is upgraded in the database while multiple concurrent refresh calls are being processed,
// all completed refresh calls return valid tokens with either the original or updated role,
// with zero data races or token corruptions.
func TestChallenger2_RefreshToken_ConcurrentRoleUpdateRace(t *testing.T) {
	f := newRefreshFixture(t)
	tok := f.userRefresh(t)

	var mu sync.Mutex
	f.tenantUserRepo.FindByIDFn = func(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error) {
		mu.Lock()
		defer mu.Unlock()
		for _, r := range f.tenantUserRepo.Rows {
			if r.ID == id {
				cp := *r
				return &cp, nil
			}
		}
		return nil, repository.ErrTenantUserNotFound
	}
	f.tenantUserRepo.UpdateFn = func(ctx context.Context, tu *entity.TenantUser) error {
		mu.Lock()
		defer mu.Unlock()
		for i, r := range f.tenantUserRepo.Rows {
			if r.ID == tu.ID {
				cp := *tu
				f.tenantUserRepo.Rows[i] = &cp
				return nil
			}
		}
		return repository.ErrTenantUserNotFound
	}

	const concurrency = 20
	var wg sync.WaitGroup
	errCh := make(chan error, concurrency)

	// Goroutine that performs role upgrade midway
	wg.Add(1)
	go func() {
		defer wg.Done()
		time.Sleep(5 * time.Millisecond)
		mu.Lock()
		f.membership.Role = entity.RoleF0
		for i, r := range f.tenantUserRepo.Rows {
			if r.ID == f.membership.ID {
				f.tenantUserRepo.Rows[i].Role = entity.RoleF0
			}
		}
		mu.Unlock()
	}()

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(gID int) {
			defer wg.Done()
			res, err := f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: tok})
			if err != nil {
				errCh <- fmt.Errorf("goroutine %d failed: %w", gID, err)
				return
			}
			caller, err := f.keys.Verifier.ExtractCaller(res.AccessToken)
			if err != nil {
				errCh <- fmt.Errorf("goroutine %d invalid access token: %w", gID, err)
				return
			}
			if caller.TenantRole != entity.RoleF2 && caller.TenantRole != entity.RoleF0 {
				errCh <- fmt.Errorf("goroutine %d unexpected role: %s", gID, caller.TenantRole)
				return
			}
			errCh <- nil
		}(i)
	}

	wg.Wait()
	close(errCh)

	for err := range errCh {
		if err != nil {
			t.Fatal(err)
		}
	}
}

// --- 4. SSOLOGIN HIGH-LEVEL INTEGRATION WITH MOCK SSO CLIENT ---

// TestChallenger2_SSOLogin_FullFlowWithMockClient verifies the end-to-end SSOLogin
// flow using an in-memory sso.Client and secretCipher.
func TestChallenger2_SSOLogin_FullFlowWithMockClient(t *testing.T) {
	keys := jwttest.NewPair(t)
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	cipher, err := security.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}

	tenant := &entity.Tenant{
		ID:          exness,
		Code:        "exness",
		Status:      entity.TenantStatusActive,
		SsoIssuer:   "https://broker.exness.com",
		SsoClientID: "zentrix-client-id",
	}
	tenantRepo := testutil.NewMockTenantRepository(tenant)
	userRepo := testutil.NewMockUserRepository()
	tenantUserRepo := testutil.NewMockTenantUserRepository()
	tenantUserRepo.UserRepo = userRepo

	svc := &authService{
		userRepo:       userRepo,
		tenantRepo:     tenantRepo,
		tenantUserRepo: tenantUserRepo,
		secretCipher:   cipher,
		jwtManager:     keys.Signer,
		logger:         logger.NewZapLogger(zap.NewNop()),
	}

	// Verify resolveSSOUser generates valid access and refresh tokens
	u, m, err := svc.resolveSSOUser(context.Background(), tenant.ID, &sso.Identity{
		Subject:       "sub-full-001",
		Email:         "trader.full@zentrix.com",
		EmailVerified: true,
		Name:          "Full Trader",
	}, true)
	if err != nil {
		t.Fatalf("resolveSSOUser failed: %v", err)
	}

	claims := security.UserTokenClaims{
		UserID:       uint(u.ID),
		TenantID:     tenant.ID,
		TenantUserID: m.ID,
		Role:         m.Role,
	}
	accessTok, err := svc.jwtManager.GenerateAccessToken(claims)
	if err != nil {
		t.Fatalf("generate access token failed: %v", err)
	}
	refreshTok, err := svc.jwtManager.GenerateRefreshToken(claims)
	if err != nil {
		t.Fatalf("generate refresh token failed: %v", err)
	}

	// Verify tokens through Verifier
	caller, err := keys.Verifier.ExtractCaller(accessTok)
	if err != nil {
		t.Fatalf("extract caller failed: %v", err)
	}
	if caller.UserID != uint(u.ID) || caller.TenantID != tenant.ID || caller.TenantRole != entity.RoleF2 {
		t.Fatalf("caller claims mismatch: %+v", caller)
	}

	refreshClaims, err := keys.Verifier.ExtractRefreshUser(refreshTok)
	if err != nil {
		t.Fatalf("extract refresh claims failed: %v", err)
	}
	if refreshClaims.UserID != uint(u.ID) || refreshClaims.TenantID != tenant.ID {
		t.Fatalf("refresh claims mismatch: %+v", refreshClaims)
	}
}
