package repository_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/sso"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/testutil"
)

// =============================================================================
// Challenger Adversarial Probe 1: Edge Cases in mockDBTX & Error Propagation
// =============================================================================

func TestAdversarial_Challenger_MockDBTX_EdgeCases(t *testing.T) {
	ctx := context.Background()

	t.Run("BeginTx Failure (Connection Pool Exhausted) Surfaces Unmasked Without Rollback Or Duplicate Translation", func(t *testing.T) {
		errPoolExhausted := errors.New("pgx: connection pool exhausted")
		dbtx := &mockDBTX{
			beginTxFn: func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
				return nil, errPoolExhausted
			},
		}

		tuRepo := repository.NewTenantUserRepository(dbtx)
		newUser := &entity.User{Email: "pool@zentrix.com"}
		membership := &entity.TenantUser{TenantID: uuid.New(), ExternalUserUUID: "pool-sub"}

		err := tuRepo.CreateMembership(ctx, newUser, membership)
		if err == nil {
			t.Fatal("expected error from BeginTx failure, got nil")
		}
		if !errors.Is(err, errPoolExhausted) {
			t.Fatalf("expected wrapped errPoolExhausted, got %v", err)
		}
		if errors.Is(err, repository.ErrDuplicate) {
			t.Fatal("BeginTx failure must not be translated to ErrDuplicate")
		}
		if dbtx.beginTxCalls.Load() != 1 {
			t.Fatalf("expected exactly 1 beginTx call, got %d", dbtx.beginTxCalls.Load())
		}
	})

	t.Run("mockTx Commit Failure with PG 23505 (Deferred Unique Constraint) Correctly Maps to ErrDuplicate", func(t *testing.T) {
		mockTxInstance := &mockTx{
			commitErr: newPg23505Error("Key (email)=(deferred@zentrix.com) already exists deferred"),
		}
		mockTxInstance.dbtx = &mockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &mockRow{
					scanFn: func(dest ...any) error {
						now := time.Now().UTC()
						for _, d := range dest {
							switch v := d.(type) {
							case *uint64:
								*v = 333
							case *time.Time:
								*v = now
							}
						}
						return nil
					},
				}
			},
		}

		dbtx := &mockDBTX{
			beginTxFn: func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
				return mockTxInstance, nil
			},
		}

		tuRepo := repository.NewTenantUserRepository(dbtx)
		newUser := &entity.User{Email: "deferred@zentrix.com"}
		membership := &entity.TenantUser{TenantID: uuid.New(), ExternalUserUUID: "deferred-sub"}

		err := tuRepo.CreateMembership(ctx, newUser, membership)
		if !errors.Is(err, repository.ErrDuplicate) {
			t.Fatalf("expected ErrDuplicate from deferred 23505 on commit, got %v", err)
		}
		if mockTxInstance.commitCalls.Load() != 1 {
			t.Fatalf("expected 1 commit call, got %d", mockTxInstance.commitCalls.Load())
		}
	})

	t.Run("mockTx Commit Failure with Generic Network Error Surfaces Unmasked", func(t *testing.T) {
		errNet := errors.New("read tcp: broken pipe during commit")
		mockTxInstance := &mockTx{
			commitErr: errNet,
		}
		mockTxInstance.dbtx = &mockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &mockRow{
					scanFn: func(dest ...any) error {
						now := time.Now().UTC()
						for _, d := range dest {
							switch v := d.(type) {
							case *uint64:
								*v = 444
							case *time.Time:
								*v = now
							}
						}
						return nil
					},
				}
			},
		}

		dbtx := &mockDBTX{
			beginTxFn: func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
				return mockTxInstance, nil
			},
		}

		tuRepo := repository.NewTenantUserRepository(dbtx)
		newUser := &entity.User{Email: "net@zentrix.com"}
		membership := &entity.TenantUser{TenantID: uuid.New(), ExternalUserUUID: "net-sub"}

		err := tuRepo.CreateMembership(ctx, newUser, membership)
		if err == nil {
			t.Fatal("expected commit error, got nil")
		}
		if !errors.Is(err, errNet) {
			t.Fatalf("expected errNet, got %v", err)
		}
		if errors.Is(err, repository.ErrDuplicate) {
			t.Fatal("network error must not be mapped to ErrDuplicate")
		}
	})

	t.Run("CreateMembership Fails on TenantUser with PG 23503 (Foreign Key Violation) -> Rolls Back User Insert & Returns Non-Duplicate Error", func(t *testing.T) {
		mockTxInstance := &mockTx{}
		step := 0
		pg23503Err := &pgconn.PgError{
			Code:           "23503",
			Severity:       "ERROR",
			Message:        "insert or update on table \"tenant_users\" violates foreign key constraint \"tenant_users_tenant_id_fkey\"",
			ConstraintName: "tenant_users_tenant_id_fkey",
		}

		dbtx := &mockDBTX{
			beginTxFn: func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
				mockTxInstance.dbtx = &mockDBTX{
					queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
						step++
						if step == 1 {
							// User insert succeeds
							return &mockRow{
								scanFn: func(dest ...any) error {
									*dest[0].(*uint64) = 888
									*dest[1].(*time.Time) = time.Now().UTC()
									*dest[2].(*time.Time) = time.Now().UTC()
									return nil
								},
							}
						}
						// TenantUser insert fails with foreign key violation
						return &mockRow{err: pg23503Err}
					},
				}
				return mockTxInstance, nil
			},
		}

		tuRepo := repository.NewTenantUserRepository(dbtx)
		newUser := &entity.User{Email: "fkey@zentrix.com"}
		membership := &entity.TenantUser{TenantID: uuid.New(), ExternalUserUUID: "fkey-sub"}

		err := tuRepo.CreateMembership(ctx, newUser, membership)
		if err == nil {
			t.Fatal("expected error on 23503 foreign key violation")
		}
		if errors.Is(err, repository.ErrDuplicate) {
			t.Fatalf("23503 must NOT be translated to ErrDuplicate, got %v", err)
		}
		if !errors.Is(err, pg23503Err) {
			t.Fatalf("expected pg23503Err, got %v", err)
		}
		if mockTxInstance.rollbackCalls.Load() != 1 {
			t.Fatalf("expected rollback on foreign key failure, got %d", mockTxInstance.rollbackCalls.Load())
		}
		if mockTxInstance.commitCalls.Load() != 0 {
			t.Fatalf("expected 0 commits, got %d", mockTxInstance.commitCalls.Load())
		}
	})

	t.Run("CreateMembership With Pre-Canceled Context Aborts Promptly", func(t *testing.T) {
		cancCtx, cancel := context.WithCancel(ctx)
		cancel() // Cancel before invocation

		dbtx := &mockDBTX{
			beginTxFn: func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return &mockTx{dbtx: &mockDBTX{}}, nil
			},
		}

		tuRepo := repository.NewTenantUserRepository(dbtx)
		newUser := &entity.User{Email: "canceled@zentrix.com"}
		membership := &entity.TenantUser{TenantID: uuid.New(), ExternalUserUUID: "canc-sub"}

		err := tuRepo.CreateMembership(cancCtx, newUser, membership)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})
}

// =============================================================================
// Challenger Adversarial Probe 2: First-Login Race, Retries & State Isolation
// =============================================================================

func TestAdversarial_Challenger_ConcurrentFirstLogin_EdgeCases(t *testing.T) {
	ctx := context.Background()
	keys := jwttest.NewPair(t)
	tenantID := uuid.MustParse("00000000-0000-0000-0000-00000000f001")

	t.Run("Non-Retryable Database Error During CreateMembership Fails Gracefully Without Entering Retry Loop", func(t *testing.T) {
		var createMembershipCalls atomic.Int64
		nonRetryableErr := &pgconn.PgError{Code: "23503", Message: "foreign key violation"}

		userRepo := testutil.NewMockUserRepository()
		tenantUserRepo := testutil.NewMockTenantUserRepository()
		tenantUserRepo.CreateMembershipFn = func(ctx context.Context, user *entity.User, membership *entity.TenantUser) error {
			createMembershipCalls.Add(1)
			return nonRetryableErr
		}
		tenantRepo := testutil.NewMockTenantRepository(&entity.Tenant{ID: tenantID, Status: entity.TenantStatusActive})
		adminRepo := testutil.NewMockAdminRepository()

		svc := service.NewAuthService(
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
			Subject:       "non-retry-sub",
			Email:         "nonretry@zentrix.com",
			EmailVerified: true,
		}

		// Call resolveSSOUser with retry = true
		_, _, err := service.ResolveSSOUser(svc, ctx, tenantID, identity, true)
		if !errors.Is(err, service.ErrDBError) {
			t.Fatalf("expected ErrDBError on non-retryable error, got %v", err)
		}
		// Must NOT have retried
		if createMembershipCalls.Load() != 1 {
			t.Fatalf("expected exactly 1 call to CreateMembership without retrying, got %d", createMembershipCalls.Load())
		}
	})

	t.Run("Retry Handles Secondary Lookup DB Error Gracefully", func(t *testing.T) {
		// First call to CreateMembership fails with ErrDuplicate.
		// On retry, FindByExternalUUID fails with ErrDBError (not ErrTenantUserNotFound).
		// Must return ErrDBError cleanly.
		var attempts atomic.Int64
		secondaryDBErr := errors.New("secondary lookup db connection dropped")

		userRepo := testutil.NewMockUserRepository()
		tenantUserRepo := testutil.NewMockTenantUserRepository()

		tenantUserRepo.FindByExternalUUIDFn = func(ctx context.Context, tid uuid.UUID, extUUID string) (*entity.TenantUser, error) {
			if attempts.Load() == 0 {
				return nil, repository.ErrTenantUserNotFound
			}
			// Secondary lookup fails with unexpected error
			return nil, secondaryDBErr
		}

		tenantUserRepo.CreateMembershipFn = func(ctx context.Context, user *entity.User, membership *entity.TenantUser) error {
			attempts.Add(1)
			return repository.ErrDuplicate
		}

		tenantRepo := testutil.NewMockTenantRepository(&entity.Tenant{ID: tenantID, Status: entity.TenantStatusActive})
		adminRepo := testutil.NewMockAdminRepository()

		svc := service.NewAuthService(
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
			Subject:       "secondary-err-sub",
			Email:         "secondary@zentrix.com",
			EmailVerified: true,
		}

		_, _, err := service.ResolveSSOUser(svc, ctx, tenantID, identity, true)
		if !errors.Is(err, service.ErrDBError) {
			t.Fatalf("expected ErrDBError on secondary lookup failure, got %v", err)
		}
		if attempts.Load() != 1 {
			t.Fatalf("expected 1 CreateMembership attempt before secondary failure, got %d", attempts.Load())
		}
	})

	t.Run("Retry Handles Secondary Ghost Collision Terminating At ErrSSOConflict Without Infinite Recursion", func(t *testing.T) {
		// First call to CreateMembership fails with ErrDuplicate.
		// On retry, FindByExternalUUID STILL returns ErrTenantUserNotFound (ghost collision),
		// so it attempts CreateMembership a second time which also returns ErrDuplicate.
		// Because retry == false on the second attempt, it must return ErrSSOConflict.
		var createCalls atomic.Int64

		userRepo := testutil.NewMockUserRepository()
		tenantUserRepo := testutil.NewMockTenantUserRepository()
		tenantUserRepo.FindByExternalUUIDFn = func(ctx context.Context, tid uuid.UUID, extUUID string) (*entity.TenantUser, error) {
			return nil, repository.ErrTenantUserNotFound
		}
		tenantUserRepo.CreateMembershipFn = func(ctx context.Context, user *entity.User, membership *entity.TenantUser) error {
			createCalls.Add(1)
			return repository.ErrDuplicate
		}

		tenantRepo := testutil.NewMockTenantRepository(&entity.Tenant{ID: tenantID, Status: entity.TenantStatusActive})
		adminRepo := testutil.NewMockAdminRepository()

		svc := service.NewAuthService(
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
			Subject:       "ghost-sub",
			Email:         "ghost@zentrix.com",
			EmailVerified: true,
		}

		_, _, err := service.ResolveSSOUser(svc, ctx, tenantID, identity, true)
		if !errors.Is(err, service.ErrSSOConflict) {
			t.Fatalf("expected ErrSSOConflict after failed retry, got %v", err)
		}
		// Exactly 2 attempts: initial + 1 retry
		if createCalls.Load() != 2 {
			t.Fatalf("expected exactly 2 CreateMembership calls before conflict termination, got %d", createCalls.Load())
		}
	})

	t.Run("Concurrent First Login Callers Receive Isolated Independent State (No Shared Pointer Corruption)", func(t *testing.T) {
		const numWorkers = 25
		identity := &sso.Identity{
			Subject:       "isolated-state-sub",
			Email:         "isolated@zentrix.com",
			EmailVerified: true,
			Name:          "Initial Name",
		}

		type sharedStore struct {
			mu         sync.Mutex
			user       *entity.User
			membership *entity.TenantUser
		}
		store := &sharedStore{}

		type workerCtxKey struct{}
		var firstCheck sync.Map

		userRepo := testutil.NewMockUserRepository()
		userRepo.FindByEmailAnyStatusFn = func(ctx context.Context, email string) (*entity.User, error) {
			wID := ctx.Value(workerCtxKey{})
			if wID != nil {
				if _, seen := firstCheck.LoadOrStore(wID, true); !seen {
					return nil, repository.ErrUserNotFound
				}
			}
			store.mu.Lock()
			defer store.mu.Unlock()
			if store.user != nil && store.user.Email == email {
				cp := *store.user
				return &cp, nil
			}
			return nil, repository.ErrUserNotFound
		}
		userRepo.FindByIDAnyStatusFn = func(ctx context.Context, id uint64) (*entity.User, error) {
			store.mu.Lock()
			defer store.mu.Unlock()
			if store.user != nil && store.user.ID == id {
				cp := *store.user
				return &cp, nil
			}
			return nil, repository.ErrUserNotFound
		}
		userRepo.UpdateFn = func(ctx context.Context, u *entity.User) error {
			store.mu.Lock()
			defer store.mu.Unlock()
			if store.user != nil && store.user.ID == u.ID {
				store.user.LastLoginAt = u.LastLoginAt
				store.user.Name = u.Name
				return nil
			}
			return repository.ErrUserNotFound
		}

		tenantUserRepo := testutil.NewMockTenantUserRepository()
		tenantUserRepo.FindByExternalUUIDFn = func(ctx context.Context, tid uuid.UUID, extUUID string) (*entity.TenantUser, error) {
			wID := ctx.Value(workerCtxKey{})
			if wID != nil {
				if _, seen := firstCheck.Load(wID); !seen {
					return nil, repository.ErrTenantUserNotFound
				}
			}
			store.mu.Lock()
			defer store.mu.Unlock()
			if store.membership != nil && store.membership.TenantID == tid && store.membership.ExternalUserUUID == extUUID {
				cp := *store.membership
				return &cp, nil
			}
			return nil, repository.ErrTenantUserNotFound
		}
		tenantUserRepo.CreateMembershipFn = func(ctx context.Context, user *entity.User, membership *entity.TenantUser) error {
			store.mu.Lock()
			defer store.mu.Unlock()
			if store.membership != nil || store.user != nil {
				return repository.ErrDuplicate
			}
			now := time.Now().UTC()
			user.ID = 7777
			user.CreatedAt = now
			user.UpdatedAt = now
			membership.UserID = user.ID
			membership.CreatedAt = now
			membership.UpdatedAt = now

			uCp := *user
			mCp := *membership
			store.user = &uCp
			store.membership = &mCp
			return nil
		}

		tenantRepo := testutil.NewMockTenantRepository(&entity.Tenant{ID: tenantID, Status: entity.TenantStatusActive})
		adminRepo := testutil.NewMockAdminRepository()

		svc := service.NewAuthService(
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
		startBarrier := make(chan struct{})
		var mutationCorruptions atomic.Int64

		for i := 0; i < numWorkers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				workerCtx := context.WithValue(ctx, workerCtxKey{}, idx)
				<-startBarrier

				u, m, err := service.ResolveSSOUser(svc, workerCtx, tenantID, identity, true)
				if err != nil {
					t.Errorf("worker %d unexpected error: %v", idx, err)
					return
				}
				if u == nil || m == nil {
					t.Errorf("worker %d received nil result", idx)
					return
				}

				// Mutate returned structs locally
				expectedName := fmt.Sprintf("WorkerName-%d", idx)
				expectedRole := fmt.Sprintf("ROLE-%d", idx)
				u.Name = expectedName
				m.Role = expectedRole

				// Introduce slight jitter to catch concurrency clobbers
				time.Sleep(200 * time.Microsecond)

				if u.Name != expectedName {
					mutationCorruptions.Add(1)
					t.Errorf("worker %d user.Name corrupted: expected %s, got %s", idx, expectedName, u.Name)
				}
				if m.Role != expectedRole {
					mutationCorruptions.Add(1)
					t.Errorf("worker %d membership.Role corrupted: expected %s, got %s", idx, expectedRole, m.Role)
				}
			}(i)
		}

		close(startBarrier)
		wg.Wait()

		if mutationCorruptions.Load() != 0 {
			t.Fatalf("detected %d caller state cross-contaminations", mutationCorruptions.Load())
		}
	})
}

// =============================================================================
// Challenger Adversarial Probe 3: Token Rotation Edge Cases Under Concurrency
// =============================================================================

func TestAdversarial_Challenger_TokenRotationConcurrency_EdgeCases(t *testing.T) {
	ctx := context.Background()
	keys := jwttest.NewPair(t)
	tenantID := uuid.MustParse("00000000-0000-0000-0000-00000000f002")

	user := &entity.User{ID: 88, Email: "token_racer@zentrix.com", Status: entity.UserStatusActive}
	membership := &entity.TenantUser{
		ID:               uuid.New(),
		TenantID:         tenantID,
		UserID:           user.ID,
		ExternalUserUUID: "exn-racer-88",
		Role:             entity.RoleF1,
		Status:           entity.TenantUserStatusActive,
	}
	tenant := &entity.Tenant{ID: tenantID, Code: "exness", Status: entity.TenantStatusActive}

	userRepo := testutil.NewMockUserRepository(user)
	tenantUserRepo := testutil.NewMockTenantUserRepository(membership)
	tenantRepo := testutil.NewMockTenantRepository(tenant)
	adminRepo := testutil.NewMockAdminRepository()

	svc := service.NewAuthService(
		userRepo,
		adminRepo,
		tenantRepo,
		tenantUserRepo,
		nil,
		nil,
		keys.Signer,
		logger.NewNopLogger(),
	)

	validRefresh, err := keys.Signer.GenerateRefreshToken(security.UserTokenClaims{
		UserID:       uint(user.ID),
		TenantID:     tenantID,
		TenantUserID: membership.ID,
		Role:         membership.Role,
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("50 Simultaneous Refresh Requests With IDENTICAL Valid Refresh Token All Succeed Without Interference", func(t *testing.T) {
		const numWorkers = 50
		var wg sync.WaitGroup
		startBarrier := make(chan struct{})
		var successes atomic.Int64
		var failures atomic.Int64

		for i := 0; i < numWorkers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-startBarrier

				res, err := svc.RefreshToken(ctx, &dto.RefreshTokenRequest{RefreshToken: validRefresh})
				if err != nil {
					failures.Add(1)
					t.Errorf("worker %d failed: %v", idx, err)
					return
				}
				if res == nil || res.AccessToken == "" || res.RefreshToken == "" {
					failures.Add(1)
					t.Errorf("worker %d got empty tokens", idx)
					return
				}

				// Verify validity of rotated token
				claims, err := keys.Verifier.ExtractRefreshUser(res.RefreshToken)
				if err != nil {
					failures.Add(1)
					t.Errorf("worker %d rotated token verification failed: %v", idx, err)
					return
				}
				if claims.UserID != uint(user.ID) || claims.TenantID != tenantID {
					failures.Add(1)
					t.Errorf("worker %d token claims mismatch", idx)
					return
				}
				successes.Add(1)
			}(i)
		}

		close(startBarrier)
		wg.Wait()

		if failures.Load() != 0 || successes.Load() != numWorkers {
			t.Fatalf("expected %d successes, got %d successes and %d failures", numWorkers, successes.Load(), failures.Load())
		}
	})

	t.Run("Concurrent Refresh With EXPIRED Refresh Token Returns ErrUnauthorized Across All Callers", func(t *testing.T) {
		const numWorkers = 30

		// Generate expired token manually using RS256 with past exp
		rogueKey, err := rsa.GenerateKey(rand.Reader, security.MinRSABitLength)
		if err != nil {
			t.Fatal(err)
		}
		privPEM := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rogueKey)}))
		signerWithKey, err := security.NewJWTManager(security.JWTConfig{
			PrivateKeyPEM: privPEM,
			KeyID:         security.DefaultKeyID,
		})
		if err != nil {
			t.Fatal(err)
		}

		// Re-create service using signerWithKey so verification checks signature with signer's public key
		svcWithKey := service.NewAuthService(
			userRepo,
			adminRepo,
			tenantRepo,
			tenantUserRepo,
			nil,
			nil,
			signerWithKey,
			logger.NewNopLogger(),
		)

		// Create expired token with exp = 1 hour ago
		now := time.Now()
		expiredClaims := jwt.MapClaims{
			"user_id":        uint(user.ID),
			"tenant_id":      tenantID.String(),
			"tenant_user_id": membership.ID.String(),
			"role":           membership.Role,
			"token_type":     security.TokenTypeRefresh,
			"iss":            security.DefaultKeyID,
			"iat":            now.Add(-2 * time.Hour).Unix(),
			"exp":            now.Add(-1 * time.Hour).Unix(),
		}
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, expiredClaims)
		tok.Header["kid"] = security.DefaultKeyID
		expiredTokenStr, err := tok.SignedString(rogueKey)
		if err != nil {
			t.Fatal(err)
		}

		var wg sync.WaitGroup
		startBarrier := make(chan struct{})
		var unauthorizedCount atomic.Int64

		for i := 0; i < numWorkers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-startBarrier

				_, err := svcWithKey.RefreshToken(ctx, &dto.RefreshTokenRequest{RefreshToken: expiredTokenStr})
				if errors.Is(err, service.ErrUnauthorized) {
					unauthorizedCount.Add(1)
				}
			}()
		}

		close(startBarrier)
		wg.Wait()

		if unauthorizedCount.Load() != numWorkers {
			t.Fatalf("expected all %d workers to get ErrUnauthorized on expired token, got %d", numWorkers, unauthorizedCount.Load())
		}
	})

	t.Run("Concurrent Refresh With Token Signed by Untrusted/Wrong Key Fails With ErrUnauthorized", func(t *testing.T) {
		const numWorkers = 25
		otherPair := jwttest.NewPair(t)
		foreignRefresh, err := otherPair.Signer.GenerateRefreshToken(security.UserTokenClaims{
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
		var unauthorizedCount atomic.Int64

		for i := 0; i < numWorkers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-startBarrier

				_, err := svc.RefreshToken(ctx, &dto.RefreshTokenRequest{RefreshToken: foreignRefresh})
				if errors.Is(err, service.ErrUnauthorized) {
					unauthorizedCount.Add(1)
				}
			}()
		}

		close(startBarrier)
		wg.Wait()

		if unauthorizedCount.Load() != numWorkers {
			t.Fatalf("expected %d unauthorized for foreign-signed token, got %d", numWorkers, unauthorizedCount.Load())
		}
	})

	t.Run("Concurrent Refresh With Access Token (Wrong TokenType) Rejected Immediately", func(t *testing.T) {
		const numWorkers = 20
		accessToken, err := keys.Signer.GenerateAccessToken(security.UserTokenClaims{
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
		var unauthorizedCount atomic.Int64

		for i := 0; i < numWorkers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-startBarrier

				_, err := svc.RefreshToken(ctx, &dto.RefreshTokenRequest{RefreshToken: accessToken})
				if errors.Is(err, service.ErrUnauthorized) {
					unauthorizedCount.Add(1)
				}
			}()
		}

		close(startBarrier)
		wg.Wait()

		if unauthorizedCount.Load() != numWorkers {
			t.Fatalf("expected %d unauthorized for access token replay, got %d", numWorkers, unauthorizedCount.Load())
		}
	})

	t.Run("Refresh With Malformed Tokens Or Mismatched Tenant Mappings", func(t *testing.T) {
		malformedCases := []struct {
			name  string
			token string
		}{
			{"Empty Token", ""},
			{"Whitespace Token", "   "},
			{"Random Garbage", "not.a.valid.jwt"},
			{"Incomplete Header", "eyJhbGciOiJSUzI1NiJ9"},
		}

		for _, tc := range malformedCases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := svc.RefreshToken(ctx, &dto.RefreshTokenRequest{RefreshToken: tc.token})
				if !errors.Is(err, service.ErrUnauthorized) {
					t.Fatalf("expected ErrUnauthorized for %s, got %v", tc.name, err)
				}
			})
		}

		t.Run("Claims Mismatched Tenant ID Against Membership", func(t *testing.T) {
			wrongTenantID := uuid.New()
			mismatchedToken, err := keys.Signer.GenerateRefreshToken(security.UserTokenClaims{
				UserID:       uint(user.ID),
				TenantID:     wrongTenantID, // Mismatched tenant
				TenantUserID: membership.ID,
				Role:         membership.Role,
			})
			if err != nil {
				t.Fatal(err)
			}

			_, err = svc.RefreshToken(ctx, &dto.RefreshTokenRequest{RefreshToken: mismatchedToken})
			if !errors.Is(err, service.ErrUnauthorized) {
				t.Fatalf("expected ErrUnauthorized for tenant mismatch, got %v", err)
			}
		})
	})
}
