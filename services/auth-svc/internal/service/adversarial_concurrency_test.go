package service

import (
	"context"
	"errors"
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
)

// -----------------------------------------------------------------------------
// Deliverable 2: Concurrent First Login Race Condition (PG 23505) & Retry Logic
// -----------------------------------------------------------------------------

func TestAdversarial_ConcurrentFirstLoginRace(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.MustParse("00000000-0000-0000-0000-00000000e001")
	keys := jwttest.NewPair(t)

	t.Run("Simultaneous First Login Goroutines Compete: One Wins Race, Others Catch 23505 and Retry Successfully", func(t *testing.T) {
		const numWorkers = 20
		identity := &sso.Identity{
			Subject:       "concurrent-first-login-sub-99",
			Email:         "racer@zentrix.com",
			EmailVerified: true,
			Name:          "Racer User",
		}

		// Thread-safe in-memory store simulating real Postgres concurrent unique constraints
		type sharedState struct {
			mu           sync.Mutex
			user         *entity.User
			membership   *entity.TenantUser
			insertRaces  atomic.Int64
			retryMatches atomic.Int64
		}
		state := &sharedState{}

		type workerContextKey struct{}
		var firstLookupSeen sync.Map
		var firstEmailSeen sync.Map

		// Custom UserRepository wired to sharedState
		userRepo := testutil.NewMockUserRepository()
		userRepo.FindByEmailAnyStatusFn = func(ctx context.Context, email string) (*entity.User, error) {
			if wID := ctx.Value(workerContextKey{}); wID != nil {
				if _, seen := firstEmailSeen.LoadOrStore(wID, true); !seen {
					// First attempt for this worker: simulate user not yet created
					return nil, repository.ErrUserNotFound
				}
			}
			state.mu.Lock()
			defer state.mu.Unlock()
			if state.user != nil && state.user.Email == email {
				cp := *state.user
				return &cp, nil
			}
			return nil, repository.ErrUserNotFound
		}
		userRepo.FindByIDAnyStatusFn = func(ctx context.Context, id uint64) (*entity.User, error) {
			state.mu.Lock()
			defer state.mu.Unlock()
			if state.user != nil && state.user.ID == id {
				cp := *state.user
				return &cp, nil
			}
			return nil, repository.ErrUserNotFound
		}
		userRepo.UpdateFn = func(ctx context.Context, u *entity.User) error {
			state.mu.Lock()
			defer state.mu.Unlock()
			if state.user != nil && state.user.ID == u.ID {
				state.user.LastLoginAt = u.LastLoginAt
				return nil
			}
			return repository.ErrUserNotFound
		}

		// Custom TenantUserRepository wired to sharedState
		tenantUserRepo := testutil.NewMockTenantUserRepository()
		tenantUserRepo.FindByExternalUUIDFn = func(ctx context.Context, tid uuid.UUID, extUUID string) (*entity.TenantUser, error) {
			if wID := ctx.Value(workerContextKey{}); wID != nil {
				if _, seen := firstLookupSeen.LoadOrStore(wID, true); !seen {
					// Phase 1: Initial check for this worker returns not found before insert commits
					return nil, repository.ErrTenantUserNotFound
				}
			}
			// Phase 2: On retry after 23505 race, find the committed membership
			state.mu.Lock()
			defer state.mu.Unlock()
			if state.membership != nil && state.membership.TenantID == tid && state.membership.ExternalUserUUID == extUUID {
				state.retryMatches.Add(1)
				cp := *state.membership
				return &cp, nil
			}
			return nil, repository.ErrTenantUserNotFound
		}

		// CreateMembership simulates Postgres atomic insert with 23505 unique violation
		tenantUserRepo.CreateMembershipFn = func(ctx context.Context, user *entity.User, membership *entity.TenantUser) error {
			state.mu.Lock()
			defer state.mu.Unlock()

			// If another goroutine already inserted user or membership, PostgreSQL throws code 23505
			if state.membership != nil || state.user != nil {
				state.insertRaces.Add(1)
				// Return repository.ErrDuplicate which simulates CreateMembership catching 23505
				return repository.ErrDuplicate
			}

			// First goroutine to acquire lock wins
			now := time.Now().UTC()
			user.ID = 1001
			user.CreatedAt = now
			user.UpdatedAt = now
			membership.UserID = user.ID
			membership.CreatedAt = now
			membership.UpdatedAt = now

			uCopy := *user
			mCopy := *membership
			state.user = &uCopy
			state.membership = &mCopy
			return nil
		}

		tenantRepo := testutil.NewMockTenantRepository(&entity.Tenant{
			ID:     tenantID,
			Code:   "exness",
			Status: entity.TenantStatusActive,
		})
		adminRepo := testutil.NewMockAdminRepository()

		svc := NewAuthService(
			userRepo,
			adminRepo,
			tenantRepo,
			tenantUserRepo,
			nil,
			nil,
			keys.Signer,
			logger.NewNopLogger(),
		)

		var wg sync.WaitGroup
		type result struct {
			user       *entity.User
			membership *entity.TenantUser
			err        error
		}
		results := make([]result, numWorkers)
		startBarrier := make(chan struct{})

		for i := 0; i < numWorkers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				workerCtx := context.WithValue(ctx, workerContextKey{}, idx)
				<-startBarrier // Synchronize all goroutines to hit resolveSSOUser simultaneously

				u, m, err := svc.(*authService).resolveSSOUser(workerCtx, tenantID, identity, true)
				results[idx] = result{user: u, membership: m, err: err}
			}(i)
		}

		// Fire all goroutines simultaneously
		close(startBarrier)
		wg.Wait()

		// Verification:
		// 1. All workers must succeed cleanly (zero login errors)
		for i, res := range results {
			if res.err != nil {
				t.Fatalf("worker %d failed first-login race: %v", i, res.err)
			}
			if res.user == nil || res.user.ID != 1001 {
				t.Fatalf("worker %d got invalid user: %+v", i, res.user)
			}
			if res.membership == nil || res.membership.ExternalUserUUID != identity.Subject {
				t.Fatalf("worker %d got invalid membership: %+v", i, res.membership)
			}
		}

		// 2. Exactly (numWorkers - 1) duplicate key races were caught and handled
		if state.insertRaces.Load() != int64(numWorkers-1) {
			t.Fatalf("expected exactly %d 23505 race conditions, got %d", numWorkers-1, state.insertRaces.Load())
		}

		// 3. Exactly (numWorkers - 1) retries successfully recovered via FindByExternalUUID
		if state.retryMatches.Load() != int64(numWorkers-1) {
			t.Fatalf("expected exactly %d retry recoveries, got %d", numWorkers-1, state.retryMatches.Load())
		}
	})

	t.Run("Non-Retry Path Deterministically Returns ErrSSOConflict", func(t *testing.T) {
		// When retry == false and CreateMembership returns ErrDuplicate, resolveSSOUser must fail with ErrSSOConflict
		userRepo := testutil.NewMockUserRepository()
		tenantUserRepo := testutil.NewMockTenantUserRepository()
		tenantUserRepo.CreateMembershipFn = func(ctx context.Context, user *entity.User, membership *entity.TenantUser) error {
			return repository.ErrDuplicate
		}
		tenantRepo := testutil.NewMockTenantRepository(&entity.Tenant{ID: tenantID, Status: entity.TenantStatusActive})
		adminRepo := testutil.NewMockAdminRepository()

		svc := NewAuthService(
			userRepo,
			adminRepo,
			tenantRepo,
			tenantUserRepo,
			nil,
			nil,
			keys.Signer,
			logger.NewNopLogger(),
		)

		identity := &sso.Identity{
			Subject:       "conflict-sub",
			Email:         "conflict@zentrix.com",
			EmailVerified: true,
		}

		// Call with retry: false
		_, _, err := svc.(*authService).resolveSSOUser(ctx, tenantID, identity, false)
		if !errors.Is(err, ErrSSOConflict) {
			t.Fatalf("expected ErrSSOConflict on non-retry duplicate, got %v", err)
		}
	})
}

// -----------------------------------------------------------------------------
// Deliverable 3: Token Rotation & Refresh Concurrency
// -----------------------------------------------------------------------------

func TestAdversarial_TokenRotationConcurrency(t *testing.T) {
	ctx := context.Background()
	keys := jwttest.NewPair(t)
	tenantID := uuid.MustParse("00000000-0000-0000-0000-00000000e001")

	t.Run("High Concurrency User Token Refresh With Simultaneous State Transition to Locked", func(t *testing.T) {
		const numWorkers = 50

		user := &entity.User{ID: 42, Email: "concurrent@zentrix.com", Status: entity.UserStatusActive}
		membership := &entity.TenantUser{
			ID:               uuid.New(),
			TenantID:         tenantID,
			UserID:           user.ID,
			ExternalUserUUID: "exn-concurrent-42",
			Role:             entity.RoleF2,
			Status:           entity.TenantUserStatusActive,
		}
		tenant := &entity.Tenant{ID: tenantID, Code: "exness", Status: entity.TenantStatusActive}

		// Thread-safe state
		var mu sync.RWMutex
		userRepo := testutil.NewMockUserRepository(user)
		userRepo.FindByIDAnyStatusFn = func(ctx context.Context, id uint64) (*entity.User, error) {
			mu.RLock()
			defer mu.RUnlock()
			cp := *user
			return &cp, nil
		}

		tenantUserRepo := testutil.NewMockTenantUserRepository(membership)
		tenantUserRepo.FindByIDFn = func(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error) {
			mu.RLock()
			defer mu.RUnlock()
			cp := *membership
			return &cp, nil
		}

		tenantRepo := testutil.NewMockTenantRepository(tenant)
		tenantRepo.FindByIDFn = func(ctx context.Context, id uuid.UUID) (*entity.Tenant, error) {
			mu.RLock()
			defer mu.RUnlock()
			cp := *tenant
			return &cp, nil
		}

		adminRepo := testutil.NewMockAdminRepository()

		svc := NewAuthService(
			userRepo,
			adminRepo,
			tenantRepo,
			tenantUserRepo,
			nil,
			nil,
			keys.Signer,
			logger.NewNopLogger(),
		)

		// Generate initial refresh token
		initToken, err := keys.Signer.GenerateRefreshToken(security.UserTokenClaims{
			UserID:       uint(user.ID),
			TenantID:     tenantID,
			TenantUserID: membership.ID,
			Role:         membership.Role,
		})
		if err != nil {
			t.Fatal(err)
		}

		var wg sync.WaitGroup
		startBarrier := make(chan struct{})
		var successCount atomic.Int64
		var lockedCount atomic.Int64

		// 50 goroutines refreshing token concurrently
		for i := 0; i < numWorkers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-startBarrier

				res, err := svc.RefreshToken(ctx, &dto.RefreshTokenRequest{RefreshToken: initToken})
				if err == nil {
					successCount.Add(1)
					if !res.Status || res.AccessToken == "" || res.RefreshToken == "" {
						t.Errorf("worker %d returned empty tokens", idx)
					}
					// Validate rotated token format
					claims, err := keys.Verifier.ExtractRefreshUser(res.RefreshToken)
					if err != nil {
						t.Errorf("worker %d rotated refresh token invalid: %v", idx, err)
					}
					if claims.UserID != uint(user.ID) {
						t.Errorf("worker %d claims userID mismatch: got %d", idx, claims.UserID)
					}
				} else if errors.Is(err, ErrAccountLocked) {
					lockedCount.Add(1)
				} else {
					t.Errorf("unexpected error on refresh: %v", err)
				}
			}(i)
		}

		// Concurrently toggle user status to locked midway
		go func() {
			<-startBarrier
			time.Sleep(100 * time.Microsecond)
			mu.Lock()
			user.Status = entity.UserStatusLocked
			mu.Unlock()
		}()

		close(startBarrier)
		wg.Wait()

		// Total operations must equal numWorkers
		total := successCount.Load() + lockedCount.Load()
		if total != numWorkers {
			t.Fatalf("expected sum of success (%d) + locked (%d) == %d, got %d", successCount.Load(), lockedCount.Load(), numWorkers, total)
		}

		// After user is locked, subsequent refresh must deterministically fail with ErrAccountLocked
		_, err = svc.RefreshToken(ctx, &dto.RefreshTokenRequest{RefreshToken: initToken})
		if !errors.Is(err, ErrAccountLocked) {
			t.Fatalf("expected ErrAccountLocked once locked, got %v", err)
		}
	})

	t.Run("Concurrent Admin Refresh With Simultaneous State Transition to Disabled", func(t *testing.T) {
		const numWorkers = 40
		adminID := uuid.New()
		admin := &entity.Admin{
			ID:     adminID,
			Email:  "ops@zentrix.com",
			Role:   entity.AdminRoleOperator,
			Status: entity.AdminStatusActive,
		}

		var mu sync.RWMutex
		adminRepo := testutil.NewMockAdminRepository(admin)
		adminRepo.FindByIDFn = func(ctx context.Context, id uuid.UUID) (*entity.Admin, error) {
			mu.RLock()
			defer mu.RUnlock()
			if admin.Status != entity.AdminStatusActive {
				// FindByID in admin_repository filters WHERE status = 'ACTIVE'
				return nil, repository.ErrAdminNotFound
			}
			cp := *admin
			return &cp, nil
		}

		userRepo := testutil.NewMockUserRepository()
		tenantRepo := testutil.NewMockTenantRepository()
		tenantUserRepo := testutil.NewMockTenantUserRepository()

		svc := NewAuthService(
			userRepo,
			adminRepo,
			tenantRepo,
			tenantUserRepo,
			nil,
			nil,
			keys.Signer,
			logger.NewNopLogger(),
		)

		adminRefresh, err := keys.Signer.GenerateAdminRefreshToken(adminID.String(), entity.AdminRoleOperator)
		if err != nil {
			t.Fatal(err)
		}

		var wg sync.WaitGroup
		startBarrier := make(chan struct{})
		var successCount atomic.Int64
		var unauthorizedCount atomic.Int64

		for i := 0; i < numWorkers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-startBarrier

				res, err := svc.RefreshToken(ctx, &dto.RefreshTokenRequest{RefreshToken: adminRefresh})
				if err == nil {
					successCount.Add(1)
					if res.AccessToken == "" || res.RefreshToken == "" {
						t.Errorf("empty admin token")
					}
				} else if errors.Is(err, ErrUnauthorized) {
					unauthorizedCount.Add(1)
				} else {
					t.Errorf("unexpected error: %v", err)
				}
			}()
		}

		go func() {
			<-startBarrier
			time.Sleep(50 * time.Microsecond)
			mu.Lock()
			admin.Status = entity.AdminStatusDisabled
			mu.Unlock()
		}()

		close(startBarrier)
		wg.Wait()

		total := successCount.Load() + unauthorizedCount.Load()
		if total != numWorkers {
			t.Fatalf("expected total %d, got %d", numWorkers, total)
		}

		// Subsequent calls must be denied deterministically
		_, err = svc.RefreshToken(ctx, &dto.RefreshTokenRequest{RefreshToken: adminRefresh})
		if !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized after admin disable, got %v", err)
		}
	})
}
