package repository_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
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

// -----------------------------------------------------------------------------
// Mock Database Infrastructure (satisfying database.DBTX and database.Transactor)
// -----------------------------------------------------------------------------

var (
	_ database.DBTX       = (*mockDBTX)(nil)
	_ database.Transactor = (*mockDBTX)(nil)
)

type mockRow struct {
	scanFn func(dest ...any) error
	err    error
}

func (r *mockRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if r.scanFn != nil {
		return r.scanFn(dest...)
	}
	return nil
}

type mockDBTX struct {
	mu         sync.RWMutex
	execFn     func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	queryRowFn func(ctx context.Context, sql string, args ...any) pgx.Row
	queryFn    func(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	beginTxFn  func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error)

	execCalls     atomic.Int64
	queryRowCalls atomic.Int64
	queryCalls    atomic.Int64
	beginTxCalls  atomic.Int64
}

func (m *mockDBTX) Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
	m.execCalls.Add(1)
	m.mu.RLock()
	fn := m.execFn
	m.mu.RUnlock()
	if fn != nil {
		return fn(ctx, sql, arguments...)
	}
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func (m *mockDBTX) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	m.queryRowCalls.Add(1)
	m.mu.RLock()
	fn := m.queryRowFn
	m.mu.RUnlock()
	if fn != nil {
		return fn(ctx, sql, args...)
	}
	return &mockRow{err: pgx.ErrNoRows}
}

func (m *mockDBTX) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	m.queryCalls.Add(1)
	m.mu.RLock()
	fn := m.queryFn
	m.mu.RUnlock()
	if fn != nil {
		return fn(ctx, sql, args...)
	}
	return nil, errors.New("not implemented")
}

func (m *mockDBTX) BeginTx(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
	m.beginTxCalls.Add(1)
	m.mu.RLock()
	fn := m.beginTxFn
	m.mu.RUnlock()
	if fn != nil {
		return fn(ctx, txOptions)
	}
	return &mockTx{dbtx: m}, nil
}

type mockTx struct {
	dbtx          *mockDBTX
	commitCalls   atomic.Int64
	rollbackCalls atomic.Int64
	commitErr     error
	rollbackErr   error
}

func (tx *mockTx) Begin(ctx context.Context) (pgx.Tx, error) { return tx, nil }
func (tx *mockTx) Commit(ctx context.Context) error {
	tx.commitCalls.Add(1)
	return tx.commitErr
}
func (tx *mockTx) Rollback(ctx context.Context) error {
	tx.rollbackCalls.Add(1)
	return tx.rollbackErr
}
func (tx *mockTx) CopyFrom(ctx context.Context, tableName pgx.Identifier, columnNames []string, rowSrc pgx.CopyFromSource) (int64, error) {
	return 0, nil
}
func (tx *mockTx) SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults { return nil }
func (tx *mockTx) LargeObjects() pgx.LargeObjects                               { return pgx.LargeObjects{} }
func (tx *mockTx) Prepare(ctx context.Context, name, sql string) (*pgconn.StatementDescription, error) {
	return nil, nil
}
func (tx *mockTx) Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
	return tx.dbtx.Exec(ctx, sql, arguments...)
}
func (tx *mockTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return tx.dbtx.Query(ctx, sql, args...)
}
func (tx *mockTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return tx.dbtx.QueryRow(ctx, sql, args...)
}
func (tx *mockTx) Conn() *pgx.Conn { return nil }

func newPg23505Error(detail string) *pgconn.PgError {
	return &pgconn.PgError{
		Code:           "23505",
		Severity:       "ERROR",
		Message:        "duplicate key value violates unique constraint",
		Detail:         detail,
		ConstraintName: "users_email_key",
	}
}

// -----------------------------------------------------------------------------
// Deliverable 1: Sentinel Error Mappings Across All 4 Domain Repositories
// -----------------------------------------------------------------------------

func TestAdversarial_MockDBTX_SentinelErrorConversions(t *testing.T) {
	ctx := context.Background()
	errGeneric := errors.New("network socket closed")

	t.Run("UserRepository Sentinel Conversions", func(t *testing.T) {
		// 1. FindByEmail
		dbtxNoRows := &mockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &mockRow{err: pgx.ErrNoRows}
			},
		}
		userRepo := repository.NewUserRepository(dbtxNoRows)
		_, err := userRepo.FindByEmail(ctx, "nonexistent@zentrix.com")
		if !errors.Is(err, repository.ErrUserNotFound) {
			t.Fatalf("expected ErrUserNotFound, got %v", err)
		}

		// 2. FindByID
		_, err = userRepo.FindByID(ctx, 99999)
		if !errors.Is(err, repository.ErrUserNotFound) {
			t.Fatalf("expected ErrUserNotFound, got %v", err)
		}

		// 3. FindByEmailAnyStatus
		_, err = userRepo.FindByEmailAnyStatus(ctx, "locked@zentrix.com")
		if !errors.Is(err, repository.ErrUserNotFound) {
			t.Fatalf("expected ErrUserNotFound, got %v", err)
		}

		// 4. FindByIDAnyStatus
		_, err = userRepo.FindByIDAnyStatus(ctx, 88888)
		if !errors.Is(err, repository.ErrUserNotFound) {
			t.Fatalf("expected ErrUserNotFound, got %v", err)
		}

		// 5. Generic error passthrough (not masked)
		dbtxGeneric := &mockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &mockRow{err: errGeneric}
			},
		}
		userRepoGen := repository.NewUserRepository(dbtxGeneric)
		_, err = userRepoGen.FindByEmail(ctx, "test@zentrix.com")
		if !errors.Is(err, errGeneric) {
			t.Fatalf("expected raw generic error to pass through, got %v", err)
		}

		// 6. Create Unique Violation (PG 23505) -> ErrDuplicate
		dbtxDup := &mockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &mockRow{err: newPg23505Error("Key (email)=(dup@zentrix.com) already exists.")}
			},
		}
		userRepoDup := repository.NewUserRepository(dbtxDup)
		err = userRepoDup.Create(ctx, &entity.User{Email: "dup@zentrix.com"})
		if !errors.Is(err, repository.ErrDuplicate) {
			t.Fatalf("expected ErrDuplicate on 23505, got %v", err)
		}

		// 7. Update 0 rows affected -> ErrUserNotFound
		dbtxZero := &mockDBTX{
			execFn: func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
				return pgconn.NewCommandTag("UPDATE 0"), nil
			},
		}
		userRepoZero := repository.NewUserRepository(dbtxZero)
		err = userRepoZero.Update(ctx, &entity.User{ID: 10, Email: "missing@zentrix.com"})
		if !errors.Is(err, repository.ErrUserNotFound) {
			t.Fatalf("expected ErrUserNotFound on 0 rows affected, got %v", err)
		}

		// 8. Update Unique Violation -> ErrDuplicate
		dbtxUpdateDup := &mockDBTX{
			execFn: func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
				return pgconn.CommandTag{}, newPg23505Error("Key (email) collision")
			},
		}
		userRepoUpdateDup := repository.NewUserRepository(dbtxUpdateDup)
		err = userRepoUpdateDup.Update(ctx, &entity.User{ID: 10, Email: "dup2@zentrix.com"})
		if !errors.Is(err, repository.ErrDuplicate) {
			t.Fatalf("expected ErrDuplicate on update 23505, got %v", err)
		}
	})

	t.Run("AdminRepository Sentinel Conversions", func(t *testing.T) {
		dbtxNoRows := &mockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &mockRow{err: pgx.ErrNoRows}
			},
		}
		adminRepo := repository.NewAdminRepository(dbtxNoRows)

		_, err := adminRepo.FindByEmail(ctx, "admin@zentrix.com")
		if !errors.Is(err, repository.ErrAdminNotFound) {
			t.Fatalf("expected ErrAdminNotFound, got %v", err)
		}

		_, err = adminRepo.FindByID(ctx, uuid.New())
		if !errors.Is(err, repository.ErrAdminNotFound) {
			t.Fatalf("expected ErrAdminNotFound, got %v", err)
		}

		dbtxDup := &mockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &mockRow{err: newPg23505Error("Key (email) already exists.")}
			},
		}
		adminRepoDup := repository.NewAdminRepository(dbtxDup)
		err = adminRepoDup.Create(ctx, &entity.Admin{Email: "admin@zentrix.com"})
		if !errors.Is(err, repository.ErrDuplicate) {
			t.Fatalf("expected ErrDuplicate on admin create 23505, got %v", err)
		}

		dbtxZero := &mockDBTX{
			execFn: func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
				return pgconn.NewCommandTag("UPDATE 0"), nil
			},
		}
		adminRepoZero := repository.NewAdminRepository(dbtxZero)
		err = adminRepoZero.Update(ctx, &entity.Admin{ID: uuid.New(), Email: "missing@zentrix.com"})
		if !errors.Is(err, repository.ErrAdminNotFound) {
			t.Fatalf("expected ErrAdminNotFound on admin update 0 rows, got %v", err)
		}
	})

	t.Run("TenantRepository Sentinel Conversions", func(t *testing.T) {
		dbtxNoRows := &mockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &mockRow{err: pgx.ErrNoRows}
			},
		}
		tenantRepo := repository.NewTenantRepository(dbtxNoRows)

		_, err := tenantRepo.FindByCode(ctx, "UNKNOWN")
		if !errors.Is(err, repository.ErrTenantNotFound) {
			t.Fatalf("expected ErrTenantNotFound, got %v", err)
		}

		_, err = tenantRepo.FindByID(ctx, uuid.New())
		if !errors.Is(err, repository.ErrTenantNotFound) {
			t.Fatalf("expected ErrTenantNotFound, got %v", err)
		}

		dbtxDup := &mockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &mockRow{err: newPg23505Error("Key (code)=(exness) already exists.")}
			},
		}
		tenantRepoDup := repository.NewTenantRepository(dbtxDup)
		err = tenantRepoDup.Create(ctx, &entity.Tenant{Code: "exness"})
		if !errors.Is(err, repository.ErrDuplicate) {
			t.Fatalf("expected ErrDuplicate on tenant create 23505, got %v", err)
		}

		dbtxZero := &mockDBTX{
			execFn: func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
				return pgconn.NewCommandTag("UPDATE 0"), nil
			},
		}
		tenantRepoZero := repository.NewTenantRepository(dbtxZero)
		err = tenantRepoZero.Update(ctx, &entity.Tenant{ID: uuid.New(), Code: "unknown"})
		if !errors.Is(err, repository.ErrTenantNotFound) {
			t.Fatalf("expected ErrTenantNotFound on tenant update 0 rows, got %v", err)
		}
	})

	t.Run("TenantUserRepository Sentinel Conversions", func(t *testing.T) {
		dbtxNoRows := &mockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &mockRow{err: pgx.ErrNoRows}
			},
		}
		tuRepo := repository.NewTenantUserRepository(dbtxNoRows)

		_, err := tuRepo.FindByID(ctx, uuid.New())
		if !errors.Is(err, repository.ErrTenantUserNotFound) {
			t.Fatalf("expected ErrTenantUserNotFound, got %v", err)
		}

		_, err = tuRepo.FindByExternalUUID(ctx, uuid.New(), "ext-99")
		if !errors.Is(err, repository.ErrTenantUserNotFound) {
			t.Fatalf("expected ErrTenantUserNotFound, got %v", err)
		}

		_, err = tuRepo.FindByUserID(ctx, uuid.New(), 999)
		if !errors.Is(err, repository.ErrTenantUserNotFound) {
			t.Fatalf("expected ErrTenantUserNotFound, got %v", err)
		}

		dbtxDup := &mockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &mockRow{err: newPg23505Error("Key (tenant_id, external_user_uuid) already exists.")}
			},
		}
		tuRepoDup := repository.NewTenantUserRepository(dbtxDup)
		err = tuRepoDup.Create(ctx, &entity.TenantUser{TenantID: uuid.New(), ExternalUserUUID: "dup"})
		if !errors.Is(err, repository.ErrDuplicate) {
			t.Fatalf("expected ErrDuplicate on tenant_user create 23505, got %v", err)
		}

		dbtxZero := &mockDBTX{
			execFn: func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
				return pgconn.NewCommandTag("UPDATE 0"), nil
			},
		}
		tuRepoZero := repository.NewTenantUserRepository(dbtxZero)
		err = tuRepoZero.Update(ctx, &entity.TenantUser{ID: uuid.New()})
		if !errors.Is(err, repository.ErrTenantUserNotFound) {
			t.Fatalf("expected ErrTenantUserNotFound on tenant_user update 0 rows, got %v", err)
		}
	})
}

// -----------------------------------------------------------------------------
// Deliverable 1b: Verify repository.IsUniqueViolation(err) Matrix
// -----------------------------------------------------------------------------

func TestAdversarial_IsUniqueViolation_Matrix(t *testing.T) {
	// 1. Direct pgconn.PgError with 23505
	errDirect := &pgconn.PgError{Code: "23505"}
	if !repository.IsUniqueViolation(errDirect) {
		t.Fatalf("expected true for direct 23505")
	}

	// 2. Single wrap
	errWrapped := fmt.Errorf("repository layer: %w", errDirect)
	if !repository.IsUniqueViolation(errWrapped) {
		t.Fatalf("expected true for single wrapped 23505")
	}

	// 3. Multi-level deep wrap
	errDeep := fmt.Errorf("service: %w", fmt.Errorf("repo: %w", fmt.Errorf("db: %w", errDirect)))
	if !repository.IsUniqueViolation(errDeep) {
		t.Fatalf("expected true for multi-wrapped 23505")
	}

	// 4. Joined error via errors.Join
	errJoined := errors.Join(errors.New("another error"), errDirect)
	if !repository.IsUniqueViolation(errJoined) {
		t.Fatalf("expected true for joined error with 23505")
	}

	// 5. Non-23505 PostgreSQL codes
	otherCodes := []string{"23503", "23502", "42P01", "08006", "40001", "23514", "XX000"}
	for _, code := range otherCodes {
		errOther := &pgconn.PgError{Code: code}
		if repository.IsUniqueViolation(errOther) {
			t.Fatalf("expected false for PG error code %s", code)
		}
	}

	// 6. Generic errors
	if repository.IsUniqueViolation(errors.New("db error")) {
		t.Fatalf("expected false for generic error")
	}
	if repository.IsUniqueViolation(pgx.ErrNoRows) {
		t.Fatalf("expected false for pgx.ErrNoRows")
	}
	if repository.IsUniqueViolation(nil) {
		t.Fatalf("expected false for nil")
	}

	// 7. Typed nil *pgconn.PgError passed as error interface (adversarial nil safety)
	var typedNil *pgconn.PgError = nil
	var ifaceErr error = typedNil
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("IsUniqueViolation panicked on typed nil pointer: %v", r)
		}
	}()
	if repository.IsUniqueViolation(ifaceErr) {
		t.Fatalf("expected false for typed nil *pgconn.PgError")
	}
}

// -----------------------------------------------------------------------------
// Deliverable 1c: CreateMembership Transaction Atomicity with PG 23505
// -----------------------------------------------------------------------------

func TestAdversarial_CreateMembership_TransactionAtomicity_23505(t *testing.T) {
	ctx := context.Background()

	t.Run("Fails on User Insert with 23505 -> Rolls Back Tx & Returns ErrDuplicate", func(t *testing.T) {
		mockTxInstance := &mockTx{}
		dbtx := &mockDBTX{
			beginTxFn: func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
				mockTxInstance.dbtx = &mockDBTX{
					queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
						// User insert fails with duplicate email
						return &mockRow{err: newPg23505Error("Key (email)=(existing@zentrix.com) already exists.")}
					},
				}
				return mockTxInstance, nil
			},
		}

		tuRepo := repository.NewTenantUserRepository(dbtx)
		newUser := &entity.User{Email: "existing@zentrix.com"}
		membership := &entity.TenantUser{TenantID: uuid.New(), ExternalUserUUID: "sub-1"}

		err := tuRepo.CreateMembership(ctx, newUser, membership)
		if !errors.Is(err, repository.ErrDuplicate) {
			t.Fatalf("expected ErrDuplicate, got %v", err)
		}
		if mockTxInstance.rollbackCalls.Load() != 1 {
			t.Fatalf("expected rollback to be called exactly once, got %d", mockTxInstance.rollbackCalls.Load())
		}
		if mockTxInstance.commitCalls.Load() != 0 {
			t.Fatalf("expected commit NOT to be called, got %d", mockTxInstance.commitCalls.Load())
		}
	})

	t.Run("Fails on TenantUser Insert with 23505 -> Rolls Back Preceding User Insert", func(t *testing.T) {
		mockTxInstance := &mockTx{}
		userInsertExecuted := false
		dbtx := &mockDBTX{
			beginTxFn: func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
				mockTxInstance.dbtx = &mockDBTX{
					queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
						if !userInsertExecuted {
							// Step 1: User insert succeeds and assigns ID
							userInsertExecuted = true
							return &mockRow{
								scanFn: func(dest ...any) error {
									*dest[0].(*uint64) = 555
									*dest[1].(*time.Time) = time.Now().UTC()
									*dest[2].(*time.Time) = time.Now().UTC()
									return nil
								},
							}
						}
						// Step 2: TenantUser insert hits PG 23505 duplicate external_uuid
						return &mockRow{err: newPg23505Error("Key (tenant_id, external_user_uuid) duplicate")}
					},
				}
				return mockTxInstance, nil
			},
		}

		tuRepo := repository.NewTenantUserRepository(dbtx)
		newUser := &entity.User{Email: "new@zentrix.com"}
		membership := &entity.TenantUser{TenantID: uuid.New(), ExternalUserUUID: "existing-sub"}

		err := tuRepo.CreateMembership(ctx, newUser, membership)
		if !errors.Is(err, repository.ErrDuplicate) {
			t.Fatalf("expected ErrDuplicate, got %v", err)
		}
		if mockTxInstance.rollbackCalls.Load() != 1 {
			t.Fatalf("expected rollback to be called on tenant user failure, got %d", mockTxInstance.rollbackCalls.Load())
		}
		if mockTxInstance.commitCalls.Load() != 0 {
			t.Fatalf("expected commit NOT to be called, got %d", mockTxInstance.commitCalls.Load())
		}
	})

	t.Run("Happy Path -> Commits Atomically", func(t *testing.T) {
		mockTxInstance := &mockTx{}
		step := 0
		dbtx := &mockDBTX{
			beginTxFn: func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
				mockTxInstance.dbtx = &mockDBTX{
					queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
						step++
						if step == 1 {
							return &mockRow{
								scanFn: func(dest ...any) error {
									*dest[0].(*uint64) = 777
									*dest[1].(*time.Time) = time.Now().UTC()
									*dest[2].(*time.Time) = time.Now().UTC()
									return nil
								},
							}
						}
						return &mockRow{
							scanFn: func(dest ...any) error {
								*dest[0].(*time.Time) = time.Now().UTC()
								*dest[1].(*time.Time) = time.Now().UTC()
								return nil
							},
						}
					},
				}
				return mockTxInstance, nil
			},
		}

		tuRepo := repository.NewTenantUserRepository(dbtx)
		newUser := &entity.User{Email: "happy@zentrix.com"}
		membership := &entity.TenantUser{TenantID: uuid.New(), ExternalUserUUID: "happy-sub"}

		err := tuRepo.CreateMembership(ctx, newUser, membership)
		if err != nil {
			t.Fatalf("expected nil err, got %v", err)
		}
		if mockTxInstance.commitCalls.Load() != 1 {
			t.Fatalf("expected commit to be called exactly once, got %d", mockTxInstance.commitCalls.Load())
		}
		if mockTxInstance.rollbackCalls.Load() != 0 {
			t.Fatalf("expected 0 rollbacks, got %d", mockTxInstance.rollbackCalls.Load())
		}
		if newUser.ID != 777 {
			t.Fatalf("expected user ID 777, got %d", newUser.ID)
		}
		if membership.UserID != 777 {
			t.Fatalf("expected membership UserID 777, got %d", membership.UserID)
		}
	})
}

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

				u, m, err := service.ResolveSSOUser(svc, workerCtx, tenantID, identity, true)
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
			Subject:       "conflict-sub",
			Email:         "conflict@zentrix.com",
			EmailVerified: true,
		}

		// Call with retry: false
		_, _, err := service.ResolveSSOUser(svc, ctx, tenantID, identity, false)
		if !errors.Is(err, service.ErrSSOConflict) {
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
				} else if errors.Is(err, service.ErrAccountLocked) {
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
		if !errors.Is(err, service.ErrAccountLocked) {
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
				} else if errors.Is(err, service.ErrUnauthorized) {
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
		if !errors.Is(err, service.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized after admin disable, got %v", err)
		}
	})
}

// -----------------------------------------------------------------------------
// Deliverable 4: General Repository Thread Safety Under High Concurrency
// -----------------------------------------------------------------------------

func TestAdversarial_RepositoryThreadSafety(t *testing.T) {
	ctx := context.Background()
	const numGoroutines = 80

	// Thread-safe mock DBTX with artificial jitter simulating concurrent network roundtrips
	dbtx := &mockDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			time.Sleep(100 * time.Nanosecond)
			return &mockRow{
				scanFn: func(dest ...any) error {
					now := time.Now().UTC()
					for _, d := range dest {
						switch v := d.(type) {
						case *uint64:
							*v = 100
						case *uuid.UUID:
							*v = uuid.New()
						case *string:
							*v = "thread-safe-val"
						case *bool:
							*v = true
						case *time.Time:
							*v = now
						case **time.Time:
							*v = &now
						}
					}
					return nil
				},
			}
		},
		execFn: func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
			time.Sleep(100 * time.Nanosecond)
			return pgconn.NewCommandTag("UPDATE 1"), nil
		},
		beginTxFn: func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
			return &mockTx{dbtx: &mockDBTX{
				queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
					return &mockRow{
						scanFn: func(dest ...any) error {
							now := time.Now().UTC()
							for _, d := range dest {
								switch v := d.(type) {
								case *uint64:
									*v = 200
								case *time.Time:
									*v = now
								}
							}
							return nil
						},
					}
				},
			}}, nil
		},
	}

	userRepo := repository.NewUserRepository(dbtx)
	adminRepo := repository.NewAdminRepository(dbtx)
	tenantRepo := repository.NewTenantRepository(dbtx)
	tenantUserRepo := repository.NewTenantUserRepository(dbtx)

	var wg sync.WaitGroup
	startBarrier := make(chan struct{})
	var opErrors atomic.Int64

	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			<-startBarrier

			// Execute mixed operations on UserRepository
			if _, err := userRepo.FindByEmail(ctx, fmt.Sprintf("user%d@zentrix.com", id)); err != nil {
				opErrors.Add(1)
			}
			if _, err := userRepo.FindByID(ctx, uint64(id)); err != nil {
				opErrors.Add(1)
			}
			if err := userRepo.Create(ctx, &entity.User{Name: "U", Email: fmt.Sprintf("u%d@zentrix.com", id)}); err != nil {
				opErrors.Add(1)
			}
			if err := userRepo.Update(ctx, &entity.User{ID: uint64(id), Email: "up@zentrix.com"}); err != nil {
				opErrors.Add(1)
			}

			// Execute mixed operations on AdminRepository
			admID := uuid.New()
			if _, err := adminRepo.FindByEmail(ctx, fmt.Sprintf("adm%d@zentrix.com", id)); err != nil {
				opErrors.Add(1)
			}
			if _, err := adminRepo.FindByID(ctx, admID); err != nil {
				opErrors.Add(1)
			}
			if err := adminRepo.Create(ctx, &entity.Admin{Email: fmt.Sprintf("adm%d@zentrix.com", id)}); err != nil {
				opErrors.Add(1)
			}
			if err := adminRepo.Update(ctx, &entity.Admin{ID: admID, Email: "up@zentrix.com"}); err != nil {
				opErrors.Add(1)
			}

			// Execute mixed operations on TenantRepository
			tID := uuid.New()
			if _, err := tenantRepo.FindByCode(ctx, fmt.Sprintf("code%d", id)); err != nil {
				opErrors.Add(1)
			}
			if _, err := tenantRepo.FindByID(ctx, tID); err != nil {
				opErrors.Add(1)
			}
			if err := tenantRepo.Create(ctx, &entity.Tenant{Code: fmt.Sprintf("code%d", id)}); err != nil {
				opErrors.Add(1)
			}
			if err := tenantRepo.Update(ctx, &entity.Tenant{ID: tID, Code: "up"}); err != nil {
				opErrors.Add(1)
			}

			// Execute mixed operations on TenantUserRepository
			tuID := uuid.New()
			if _, err := tenantUserRepo.FindByID(ctx, tuID); err != nil {
				opErrors.Add(1)
			}
			if _, err := tenantUserRepo.FindByExternalUUID(ctx, tID, fmt.Sprintf("ext%d", id)); err != nil {
				opErrors.Add(1)
			}
			if _, err := tenantUserRepo.FindByUserID(ctx, tID, uint64(id)); err != nil {
				opErrors.Add(1)
			}
			if err := tenantUserRepo.Create(ctx, &entity.TenantUser{ID: tuID, TenantID: tID}); err != nil {
				opErrors.Add(1)
			}
			if err := tenantUserRepo.CreateMembership(ctx, &entity.User{Email: "m@zentrix.com"}, &entity.TenantUser{TenantID: tID}); err != nil {
				opErrors.Add(1)
			}
			if err := tenantUserRepo.Update(ctx, &entity.TenantUser{ID: tuID}); err != nil {
				opErrors.Add(1)
			}
		}(i)
	}

	close(startBarrier)
	wg.Wait()

	if opErrors.Load() != 0 {
		t.Fatalf("expected 0 concurrent operation errors, got %d", opErrors.Load())
	}
	if dbtx.queryRowCalls.Load() == 0 || dbtx.execCalls.Load() == 0 {
		t.Fatalf("expected non-zero database calls, got queryRow: %d, exec: %d", dbtx.queryRowCalls.Load(), dbtx.execCalls.Load())
	}
}
