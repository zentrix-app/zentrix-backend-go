package repository

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
)

// --- Mock Infrastructure for Empirical Verification ---

type testMockRow struct {
	scanFn func(dest ...any) error
}

func (r *testMockRow) Scan(dest ...any) error {
	if r.scanFn != nil {
		return r.scanFn(dest...)
	}
	return nil
}

type testMockDBTX struct {
	queryRowFn func(ctx context.Context, sql string, args ...any) pgx.Row
	execFn     func(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	queryFn    func(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func (m *testMockDBTX) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if m.queryRowFn != nil {
		return m.queryRowFn(ctx, sql, args...)
	}
	return &testMockRow{}
}

func (m *testMockDBTX) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if m.execFn != nil {
		return m.execFn(ctx, sql, args...)
	}
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func (m *testMockDBTX) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if m.queryFn != nil {
		return m.queryFn(ctx, sql, args...)
	}
	return nil, nil
}

// testMockTransactor implements database.DBTX and database.Transactor
type testMockTransactor struct {
	testMockDBTX
	beginTxFn func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error)
}

func (m *testMockTransactor) BeginTx(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
	if m.beginTxFn != nil {
		return m.beginTxFn(ctx, txOptions)
	}
	return nil, errors.New("beginTx not configured")
}

type testMockTx struct {
	testMockDBTX
	commitCalled   int32
	rollbackCalled int32
	commitErr      error
	rollbackErr    error
}

func (tx *testMockTx) Begin(ctx context.Context) (pgx.Tx, error) {
	return nil, errors.New("nested begin not supported")
}

func (tx *testMockTx) Commit(ctx context.Context) error {
	atomic.AddInt32(&tx.commitCalled, 1)
	return tx.commitErr
}

func (tx *testMockTx) Rollback(ctx context.Context) error {
	atomic.AddInt32(&tx.rollbackCalled, 1)
	return tx.rollbackErr
}

func (tx *testMockTx) SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults {
	return nil
}

func (tx *testMockTx) LargeObjects() pgx.LargeObjects {
	return pgx.LargeObjects{}
}

func (tx *testMockTx) Prepare(ctx context.Context, name, sql string) (*pgconn.StatementDescription, error) {
	return nil, nil
}

func (tx *testMockTx) Conn() *pgx.Conn {
	return nil
}

func (tx *testMockTx) CopyFrom(ctx context.Context, tableName pgx.Identifier, columnNames []string, rowSrc pgx.CopyFromSource) (int64, error) {
	return 0, nil
}

// --- Test 1: Unique Violation Detection Empirical Matrix ---

func TestChallenger_IsUniqueViolation_Matrix(t *testing.T) {
	t.Run("nil error returns false", func(t *testing.T) {
		if IsUniqueViolation(nil) {
			t.Errorf("expected IsUniqueViolation(nil) == false")
		}
		if isUniqueViolation(nil) {
			t.Errorf("expected isUniqueViolation(nil) == false")
		}
	})

	t.Run("exact pg 23505 returns true", func(t *testing.T) {
		err := &pgconn.PgError{Code: "23505"}
		if !IsUniqueViolation(err) {
			t.Errorf("expected true for pg 23505")
		}
	})

	t.Run("other pg error codes return false", func(t *testing.T) {
		codes := []string{"23503", "23502", "42P01", "08006", "40001", "23514"}
		for _, code := range codes {
			err := &pgconn.PgError{Code: code}
			if IsUniqueViolation(err) {
				t.Errorf("expected false for pg code %s", code)
			}
		}
	})

	t.Run("deeply wrapped 23505 returns true", func(t *testing.T) {
		baseErr := &pgconn.PgError{Code: "23505"}
		err := fmt.Errorf("layer 1: %w", fmt.Errorf("layer 2: %w", fmt.Errorf("layer 3: %w", baseErr)))
		if !IsUniqueViolation(err) {
			t.Errorf("expected true for deeply wrapped 23505")
		}
	})

	t.Run("errors.Join containing 23505 returns true", func(t *testing.T) {
		err1 := errors.New("first error")
		err2 := &pgconn.PgError{Code: "23505"}
		joined := errors.Join(err1, err2)
		if !IsUniqueViolation(joined) {
			t.Errorf("expected true for joined error containing 23505")
		}
	})

	t.Run("typed nil pgerror edge case", func(t *testing.T) {
		// What happens when a typed nil *pgconn.PgError is passed as an error?
		var typedNil *pgconn.PgError = nil
		var ifaceErr error = typedNil

		// We check whether IsUniqueViolation handles typed nil safely without panic
		defer func() {
			if r := recover(); r != nil {
				t.Logf("Observed panic on typed nil *pgconn.PgError: %v", r)
			}
		}()
		res := IsUniqueViolation(ifaceErr)
		if res {
			t.Errorf("expected false for typed nil error, got true")
		}
	})
}

// --- Test 2: Repository Sentinel Errors on pgx.ErrNoRows & Arbitrary Errors ---

func TestChallenger_UserRepository_ErrorMapping(t *testing.T) {
	ctx := context.Background()

	t.Run("FindByEmail maps ErrNoRows to ErrUserNotFound", func(t *testing.T) {
		mockDB := &testMockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &testMockRow{scanFn: func(dest ...any) error { return pgx.ErrNoRows }}
			},
		}
		repo := NewUserRepository(mockDB)
		u, err := repo.FindByEmail(ctx, "test@example.com")
		if !errors.Is(err, ErrUserNotFound) {
			t.Fatalf("expected ErrUserNotFound, got %v", err)
		}
		if u != nil {
			t.Fatalf("expected nil user, got %+v", u)
		}
	})

	t.Run("FindByEmail propagates non-ErrNoRows db error", func(t *testing.T) {
		dbErr := errors.New("connection reset by peer")
		mockDB := &testMockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &testMockRow{scanFn: func(dest ...any) error { return dbErr }}
			},
		}
		repo := NewUserRepository(mockDB)
		_, err := repo.FindByEmail(ctx, "test@example.com")
		if !errors.Is(err, dbErr) {
			t.Fatalf("expected dbErr, got %v", err)
		}
	})

	t.Run("FindByID maps ErrNoRows to ErrUserNotFound", func(t *testing.T) {
		mockDB := &testMockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &testMockRow{scanFn: func(dest ...any) error { return pgx.ErrNoRows }}
			},
		}
		repo := NewUserRepository(mockDB)
		_, err := repo.FindByID(ctx, 999)
		if !errors.Is(err, ErrUserNotFound) {
			t.Fatalf("expected ErrUserNotFound, got %v", err)
		}
	})

	t.Run("FindByEmailAnyStatus maps ErrNoRows to ErrUserNotFound", func(t *testing.T) {
		mockDB := &testMockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &testMockRow{scanFn: func(dest ...any) error { return pgx.ErrNoRows }}
			},
		}
		repo := NewUserRepository(mockDB)
		_, err := repo.FindByEmailAnyStatus(ctx, "test@example.com")
		if !errors.Is(err, ErrUserNotFound) {
			t.Fatalf("expected ErrUserNotFound, got %v", err)
		}
	})

	t.Run("FindByIDAnyStatus maps ErrNoRows to ErrUserNotFound", func(t *testing.T) {
		mockDB := &testMockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &testMockRow{scanFn: func(dest ...any) error { return pgx.ErrNoRows }}
			},
		}
		repo := NewUserRepository(mockDB)
		_, err := repo.FindByIDAnyStatus(ctx, 999)
		if !errors.Is(err, ErrUserNotFound) {
			t.Fatalf("expected ErrUserNotFound, got %v", err)
		}
	})

	t.Run("Create maps 23505 to ErrDuplicate", func(t *testing.T) {
		mockDB := &testMockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &testMockRow{scanFn: func(dest ...any) error {
					return &pgconn.PgError{Code: "23505"}
				}}
			},
		}
		repo := NewUserRepository(mockDB)
		err := repo.Create(ctx, &entity.User{Email: "dup@example.com"})
		if !errors.Is(err, ErrDuplicate) {
			t.Fatalf("expected ErrDuplicate, got %v", err)
		}
	})

	t.Run("Update maps 0 rows affected to ErrUserNotFound", func(t *testing.T) {
		mockDB := &testMockDBTX{
			execFn: func(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
				return pgconn.NewCommandTag("UPDATE 0"), nil
			},
		}
		repo := NewUserRepository(mockDB)
		err := repo.Update(ctx, &entity.User{ID: 999})
		if !errors.Is(err, ErrUserNotFound) {
			t.Fatalf("expected ErrUserNotFound, got %v", err)
		}
	})

	t.Run("Update maps 23505 to ErrDuplicate", func(t *testing.T) {
		mockDB := &testMockDBTX{
			execFn: func(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
				return pgconn.CommandTag{}, &pgconn.PgError{Code: "23505"}
			},
		}
		repo := NewUserRepository(mockDB)
		err := repo.Update(ctx, &entity.User{ID: 999})
		if !errors.Is(err, ErrDuplicate) {
			t.Fatalf("expected ErrDuplicate, got %v", err)
		}
	})
}

func TestChallenger_AdminRepository_ErrorMapping(t *testing.T) {
	ctx := context.Background()

	t.Run("FindByEmail maps ErrNoRows to ErrAdminNotFound", func(t *testing.T) {
		mockDB := &testMockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &testMockRow{scanFn: func(dest ...any) error { return pgx.ErrNoRows }}
			},
		}
		repo := NewAdminRepository(mockDB)
		_, err := repo.FindByEmail(ctx, "admin@example.com")
		if !errors.Is(err, ErrAdminNotFound) {
			t.Fatalf("expected ErrAdminNotFound, got %v", err)
		}
	})

	t.Run("FindByID maps ErrNoRows to ErrAdminNotFound", func(t *testing.T) {
		mockDB := &testMockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &testMockRow{scanFn: func(dest ...any) error { return pgx.ErrNoRows }}
			},
		}
		repo := NewAdminRepository(mockDB)
		_, err := repo.FindByID(ctx, uuid.New())
		if !errors.Is(err, ErrAdminNotFound) {
			t.Fatalf("expected ErrAdminNotFound, got %v", err)
		}
	})

	t.Run("Create maps 23505 to ErrDuplicate", func(t *testing.T) {
		mockDB := &testMockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &testMockRow{scanFn: func(dest ...any) error {
					return &pgconn.PgError{Code: "23505"}
				}}
			},
		}
		repo := NewAdminRepository(mockDB)
		err := repo.Create(ctx, &entity.Admin{Email: "admin@example.com"})
		if !errors.Is(err, ErrDuplicate) {
			t.Fatalf("expected ErrDuplicate, got %v", err)
		}
	})

	t.Run("Update maps 0 rows affected to ErrAdminNotFound", func(t *testing.T) {
		mockDB := &testMockDBTX{
			execFn: func(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
				return pgconn.NewCommandTag("UPDATE 0"), nil
			},
		}
		repo := NewAdminRepository(mockDB)
		err := repo.Update(ctx, &entity.Admin{ID: uuid.New()})
		if !errors.Is(err, ErrAdminNotFound) {
			t.Fatalf("expected ErrAdminNotFound, got %v", err)
		}
	})
}

func TestChallenger_TenantRepository_ErrorMapping(t *testing.T) {
	ctx := context.Background()

	t.Run("FindByCode maps ErrNoRows to ErrTenantNotFound", func(t *testing.T) {
		mockDB := &testMockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &testMockRow{scanFn: func(dest ...any) error { return pgx.ErrNoRows }}
			},
		}
		repo := NewTenantRepository(mockDB)
		_, err := repo.FindByCode(ctx, "nonexistent")
		if !errors.Is(err, ErrTenantNotFound) {
			t.Fatalf("expected ErrTenantNotFound, got %v", err)
		}
	})

	t.Run("FindByID maps ErrNoRows to ErrTenantNotFound", func(t *testing.T) {
		mockDB := &testMockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &testMockRow{scanFn: func(dest ...any) error { return pgx.ErrNoRows }}
			},
		}
		repo := NewTenantRepository(mockDB)
		_, err := repo.FindByID(ctx, uuid.New())
		if !errors.Is(err, ErrTenantNotFound) {
			t.Fatalf("expected ErrTenantNotFound, got %v", err)
		}
	})

	t.Run("Create maps 23505 to ErrDuplicate", func(t *testing.T) {
		mockDB := &testMockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &testMockRow{scanFn: func(dest ...any) error {
					return &pgconn.PgError{Code: "23505"}
				}}
			},
		}
		repo := NewTenantRepository(mockDB)
		err := repo.Create(ctx, &entity.Tenant{Code: "exness"})
		if !errors.Is(err, ErrDuplicate) {
			t.Fatalf("expected ErrDuplicate, got %v", err)
		}
	})

	t.Run("Update maps 0 rows affected to ErrTenantNotFound", func(t *testing.T) {
		mockDB := &testMockDBTX{
			execFn: func(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
				return pgconn.NewCommandTag("UPDATE 0"), nil
			},
		}
		repo := NewTenantRepository(mockDB)
		err := repo.Update(ctx, &entity.Tenant{ID: uuid.New()})
		if !errors.Is(err, ErrTenantNotFound) {
			t.Fatalf("expected ErrTenantNotFound, got %v", err)
		}
	})
}

func TestChallenger_TenantUserRepository_ErrorMapping(t *testing.T) {
	ctx := context.Background()

	t.Run("FindByID maps ErrNoRows to ErrTenantUserNotFound", func(t *testing.T) {
		mockDB := &testMockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &testMockRow{scanFn: func(dest ...any) error { return pgx.ErrNoRows }}
			},
		}
		repo := NewTenantUserRepository(mockDB)
		_, err := repo.FindByID(ctx, uuid.New())
		if !errors.Is(err, ErrTenantUserNotFound) {
			t.Fatalf("expected ErrTenantUserNotFound, got %v", err)
		}
	})

	t.Run("FindByExternalUUID maps ErrNoRows to ErrTenantUserNotFound", func(t *testing.T) {
		mockDB := &testMockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &testMockRow{scanFn: func(dest ...any) error { return pgx.ErrNoRows }}
			},
		}
		repo := NewTenantUserRepository(mockDB)
		_, err := repo.FindByExternalUUID(ctx, uuid.New(), "ext-1")
		if !errors.Is(err, ErrTenantUserNotFound) {
			t.Fatalf("expected ErrTenantUserNotFound, got %v", err)
		}
	})

	t.Run("FindByUserID maps ErrNoRows to ErrTenantUserNotFound", func(t *testing.T) {
		mockDB := &testMockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &testMockRow{scanFn: func(dest ...any) error { return pgx.ErrNoRows }}
			},
		}
		repo := NewTenantUserRepository(mockDB)
		_, err := repo.FindByUserID(ctx, uuid.New(), 42)
		if !errors.Is(err, ErrTenantUserNotFound) {
			t.Fatalf("expected ErrTenantUserNotFound, got %v", err)
		}
	})

	t.Run("Create maps 23505 to ErrDuplicate", func(t *testing.T) {
		mockDB := &testMockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &testMockRow{scanFn: func(dest ...any) error {
					return &pgconn.PgError{Code: "23505"}
				}}
			},
		}
		repo := NewTenantUserRepository(mockDB)
		err := repo.Create(ctx, &entity.TenantUser{TenantID: uuid.New(), UserID: 1})
		if !errors.Is(err, ErrDuplicate) {
			t.Fatalf("expected ErrDuplicate, got %v", err)
		}
	})

	t.Run("Update maps 0 rows affected to ErrTenantUserNotFound", func(t *testing.T) {
		mockDB := &testMockDBTX{
			execFn: func(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
				return pgconn.NewCommandTag("UPDATE 0"), nil
			},
		}
		repo := NewTenantUserRepository(mockDB)
		err := repo.Update(ctx, &entity.TenantUser{ID: uuid.New()})
		if !errors.Is(err, ErrTenantUserNotFound) {
			t.Fatalf("expected ErrTenantUserNotFound, got %v", err)
		}
	})
}

// --- Test 3: CreateMembership Transaction Atomicity & Conflict Handling ---

func TestChallenger_CreateMembership_Transaction_Atomicity(t *testing.T) {
	ctx := context.Background()

	t.Run("happy path with Transactor starts tx, inserts user & membership, commits", func(t *testing.T) {
		mockTx := &testMockTx{}
		now := time.Now().UTC()

		userQueryExecuted := false
		membershipQueryExecuted := false

		mockTx.queryRowFn = func(ctx context.Context, sql string, args ...any) pgx.Row {
			if sql == queryUserCreate {
				userQueryExecuted = true
				return &testMockRow{scanFn: func(dest ...any) error {
					*(dest[0].(*uint64)) = 777
					*(dest[1].(*time.Time)) = now
					*(dest[2].(*time.Time)) = now
					return nil
				}}
			}
			if sql == queryTenantUserCreate {
				membershipQueryExecuted = true
				return &testMockRow{scanFn: func(dest ...any) error {
					*(dest[0].(*time.Time)) = now
					*(dest[1].(*time.Time)) = now
					return nil
				}}
			}
			return &testMockRow{}
		}

		mockTransactor := &testMockTransactor{
			beginTxFn: func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
				return mockTx, nil
			},
		}

		repo := NewTenantUserRepository(mockTransactor)
		user := &entity.User{Email: "trader@exness.com", Name: "Trader"}
		membership := &entity.TenantUser{TenantID: uuid.New(), ExternalUserUUID: "ext-123"}

		err := repo.CreateMembership(ctx, user, membership)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if !userQueryExecuted {
			t.Errorf("expected user query to execute")
		}
		if !membershipQueryExecuted {
			t.Errorf("expected membership query to execute")
		}
		if user.ID != 777 {
			t.Errorf("expected user.ID == 777, got %d", user.ID)
		}
		if membership.UserID != 777 {
			t.Errorf("expected membership.UserID == 777, got %d", membership.UserID)
		}
		if membership.ID == uuid.Nil {
			t.Errorf("expected non-nil membership.ID")
		}
		if atomic.LoadInt32(&mockTx.commitCalled) != 1 {
			t.Errorf("expected Commit to be called once, got %d", mockTx.commitCalled)
		}
		if atomic.LoadInt32(&mockTx.rollbackCalled) != 0 {
			t.Errorf("expected Rollback NOT to be called, got %d", mockTx.rollbackCalled)
		}
	})

	t.Run("existing user (user.ID > 0) skips user insert and only inserts membership", func(t *testing.T) {
		mockTx := &testMockTx{}
		now := time.Now().UTC()

		userQueryExecuted := false
		membershipQueryExecuted := false

		mockTx.queryRowFn = func(ctx context.Context, sql string, args ...any) pgx.Row {
			if sql == queryUserCreate {
				userQueryExecuted = true
			}
			if sql == queryTenantUserCreate {
				membershipQueryExecuted = true
				return &testMockRow{scanFn: func(dest ...any) error {
					*(dest[0].(*time.Time)) = now
					*(dest[1].(*time.Time)) = now
					return nil
				}}
			}
			return &testMockRow{}
		}

		mockTransactor := &testMockTransactor{
			beginTxFn: func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
				return mockTx, nil
			},
		}

		repo := NewTenantUserRepository(mockTransactor)
		user := &entity.User{ID: 555, Email: "existing@exness.com"}
		membership := &entity.TenantUser{TenantID: uuid.New(), ExternalUserUUID: "ext-555"}

		err := repo.CreateMembership(ctx, user, membership)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if userQueryExecuted {
			t.Errorf("expected user query NOT to be executed when user.ID > 0")
		}
		if !membershipQueryExecuted {
			t.Errorf("expected membership query to execute")
		}
		if membership.UserID != 555 {
			t.Errorf("expected membership.UserID == 555, got %d", membership.UserID)
		}
		if atomic.LoadInt32(&mockTx.commitCalled) != 1 {
			t.Errorf("expected commit to be called")
		}
	})

	t.Run("failure on user insert with 23505 rolls back and returns ErrDuplicate", func(t *testing.T) {
		mockTx := &testMockTx{}
		mockTx.queryRowFn = func(ctx context.Context, sql string, args ...any) pgx.Row {
			if sql == queryUserCreate {
				return &testMockRow{scanFn: func(dest ...any) error {
					return &pgconn.PgError{Code: "23505"}
				}}
			}
			return &testMockRow{}
		}

		mockTransactor := &testMockTransactor{
			beginTxFn: func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
				return mockTx, nil
			},
		}

		repo := NewTenantUserRepository(mockTransactor)
		user := &entity.User{Email: "dup@exness.com"}
		membership := &entity.TenantUser{TenantID: uuid.New(), ExternalUserUUID: "ext-dup"}

		err := repo.CreateMembership(ctx, user, membership)
		if !errors.Is(err, ErrDuplicate) {
			t.Fatalf("expected ErrDuplicate, got %v", err)
		}
		if atomic.LoadInt32(&mockTx.rollbackCalled) != 1 {
			t.Errorf("expected Rollback to be called once, got %d", mockTx.rollbackCalled)
		}
		if atomic.LoadInt32(&mockTx.commitCalled) != 0 {
			t.Errorf("expected Commit NOT to be called, got %d", mockTx.commitCalled)
		}
	})

	t.Run("failure on membership insert with 23505 rolls back and returns ErrDuplicate", func(t *testing.T) {
		mockTx := &testMockTx{}
		now := time.Now().UTC()

		mockTx.queryRowFn = func(ctx context.Context, sql string, args ...any) pgx.Row {
			if sql == queryUserCreate {
				return &testMockRow{scanFn: func(dest ...any) error {
					*(dest[0].(*uint64)) = 999
					*(dest[1].(*time.Time)) = now
					*(dest[2].(*time.Time)) = now
					return nil
				}}
			}
			if sql == queryTenantUserCreate {
				return &testMockRow{scanFn: func(dest ...any) error {
					return &pgconn.PgError{Code: "23505"}
				}}
			}
			return &testMockRow{}
		}

		mockTransactor := &testMockTransactor{
			beginTxFn: func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
				return mockTx, nil
			},
		}

		repo := NewTenantUserRepository(mockTransactor)
		user := &entity.User{Email: "new@exness.com"}
		membership := &entity.TenantUser{TenantID: uuid.New(), ExternalUserUUID: "ext-existing-sub"}

		err := repo.CreateMembership(ctx, user, membership)
		if !errors.Is(err, ErrDuplicate) {
			t.Fatalf("expected ErrDuplicate, got %v", err)
		}
		if atomic.LoadInt32(&mockTx.rollbackCalled) != 1 {
			t.Errorf("expected Rollback to be called once, got %d", mockTx.rollbackCalled)
		}
		if atomic.LoadInt32(&mockTx.commitCalled) != 0 {
			t.Errorf("expected Commit NOT to be called on failure")
		}
	})

	t.Run("non-unique db error on membership insert rolls back and returns raw error", func(t *testing.T) {
		mockTx := &testMockTx{}
		now := time.Now().UTC()
		customErr := errors.New("foreign key violation or connection loss")

		mockTx.queryRowFn = func(ctx context.Context, sql string, args ...any) pgx.Row {
			if sql == queryUserCreate {
				return &testMockRow{scanFn: func(dest ...any) error {
					*(dest[0].(*uint64)) = 888
					*(dest[1].(*time.Time)) = now
					*(dest[2].(*time.Time)) = now
					return nil
				}}
			}
			if sql == queryTenantUserCreate {
				return &testMockRow{scanFn: func(dest ...any) error {
					return customErr
				}}
			}
			return &testMockRow{}
		}

		mockTransactor := &testMockTransactor{
			beginTxFn: func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
				return mockTx, nil
			},
		}

		repo := NewTenantUserRepository(mockTransactor)
		user := &entity.User{Email: "new2@exness.com"}
		membership := &entity.TenantUser{TenantID: uuid.New(), ExternalUserUUID: "ext-err"}

		err := repo.CreateMembership(ctx, user, membership)
		if !errors.Is(err, customErr) {
			t.Fatalf("expected customErr, got %v", err)
		}
		if atomic.LoadInt32(&mockTx.rollbackCalled) != 1 {
			t.Errorf("expected Rollback to be called once, got %d", mockTx.rollbackCalled)
		}
	})

	t.Run("context already carries tx reuses existing tx without calling BeginTx", func(t *testing.T) {
		contextTx := &testMockTx{}
		now := time.Now().UTC()

		contextTx.queryRowFn = func(ctx context.Context, sql string, args ...any) pgx.Row {
			return &testMockRow{scanFn: func(dest ...any) error {
				if len(dest) == 3 {
					*(dest[0].(*uint64)) = 111
					*(dest[1].(*time.Time)) = now
					*(dest[2].(*time.Time)) = now
				} else if len(dest) == 2 {
					*(dest[0].(*time.Time)) = now
					*(dest[1].(*time.Time)) = now
				}
				return nil
			}}
		}

		beginTxCalled := false
		mockTransactor := &testMockTransactor{
			beginTxFn: func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
				beginTxCalled = true
				return nil, errors.New("should not be called")
			},
		}

		ctxWithTx := database.ContextWithTx(ctx, contextTx)
		repo := NewTenantUserRepository(mockTransactor)
		user := &entity.User{Email: "ctx@exness.com"}
		membership := &entity.TenantUser{TenantID: uuid.New(), ExternalUserUUID: "ext-ctx"}

		err := repo.CreateMembership(ctxWithTx, user, membership)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if beginTxCalled {
			t.Errorf("expected BeginTx NOT to be called when Tx already in context")
		}
	})
}
