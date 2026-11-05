package repository

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
)

// --- Mock DBTX & Transactor for empirical testing ---

type mockDBTX struct {
	execFn     func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	queryRowFn func(ctx context.Context, sql string, args ...any) pgx.Row
	queryFn    func(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func (m *mockDBTX) Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
	if m.execFn != nil {
		return m.execFn(ctx, sql, arguments...)
	}
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func (m *mockDBTX) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if m.queryRowFn != nil {
		return m.queryRowFn(ctx, sql, args...)
	}
	return &mockRow{err: pgx.ErrNoRows}
}

func (m *mockDBTX) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if m.queryFn != nil {
		return m.queryFn(ctx, sql, args...)
	}
	return nil, errors.New("not implemented")
}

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

type mockTransactorDBTX struct {
	mockDBTX
	beginTxFn func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error)
}

func (m *mockTransactorDBTX) BeginTx(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
	if m.beginTxFn != nil {
		return m.beginTxFn(ctx, txOptions)
	}
	return &mockTx{dbtx: &m.mockDBTX}, nil
}

type mockTx struct {
	dbtx *mockDBTX
}

func (tx *mockTx) Begin(ctx context.Context) (pgx.Tx, error) { return tx, nil }
func (tx *mockTx) Commit(ctx context.Context) error         { return nil }
func (tx *mockTx) Rollback(ctx context.Context) error       { return nil }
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

// --- 1. Adversarial Challenge: Scan Helpers ---

func TestScanHelpers_NilScannerPanic(t *testing.T) {
	// Verify that passing nil to rowScanner causes a predictable panic rather than silent corruption
	panics := func(fn func()) (panicked bool) {
		defer func() {
			if r := recover(); r != nil {
				panicked = true
			}
		}()
		fn()
		return false
	}

	if !panics(func() { _, _ = scanUser(nil) }) {
		t.Error("expected scanUser(nil) to panic")
	}
	if !panics(func() { _, _ = scanAdmin(nil) }) {
		t.Error("expected scanAdmin(nil) to panic")
	}
	if !panics(func() { _, _ = scanTenant(nil) }) {
		t.Error("expected scanTenant(nil) to panic")
	}
	if !panics(func() { _, _ = scanTenantUser(nil) }) {
		t.Error("expected scanTenantUser(nil) to panic")
	}
}

func TestScanAdmin_NullableLastLoginAt(t *testing.T) {
	// Test Admin with LastLoginAt = nil (newly registered admin)
	adminID := uuid.New()
	now := time.Now().UTC()

	s := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 9 {
				t.Fatalf("expected 9 destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = adminID
			*(dest[1].(*string)) = "admin@zentrix.io"
			*(dest[2].(*string)) = "hash123"
			*(dest[3].(*string)) = "totp123"
			*(dest[4].(*string)) = entity.AdminRoleOperator
			*(dest[5].(*string)) = entity.AdminStatusActive
			*(dest[6].(**time.Time)) = nil // NULL in DB
			*(dest[7].(*time.Time)) = now
			*(dest[8].(*time.Time)) = now
			return nil
		},
	}

	admin, err := scanAdmin(s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if admin == nil {
		t.Fatal("expected non-nil admin")
	}
	if admin.LastLoginAt != nil {
		t.Errorf("expected LastLoginAt to be nil, got: %v", admin.LastLoginAt)
	}
	if admin.Role != entity.AdminRoleOperator || admin.Status != entity.AdminStatusActive {
		t.Errorf("admin roles/status mismatch: %+v", admin)
	}
}

func TestScanHelpers_CorruptTypesAndScannerErrors(t *testing.T) {
	scanErr := errors.New("pgx: cannot scan type timestamp into *uint64")

	errorScanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			return scanErr
		},
	}

	u, err := scanUser(errorScanner)
	if u != nil || !errors.Is(err, scanErr) {
		t.Errorf("scanUser error handling failed: u=%v, err=%v", u, err)
	}

	a, err := scanAdmin(errorScanner)
	if a != nil || !errors.Is(err, scanErr) {
		t.Errorf("scanAdmin error handling failed: a=%v, err=%v", a, err)
	}

	tn, err := scanTenant(errorScanner)
	if tn != nil || !errors.Is(err, scanErr) {
		t.Errorf("scanTenant error handling failed: tn=%v, err=%v", tn, err)
	}

	tu, err := scanTenantUser(errorScanner)
	if tu != nil || !errors.Is(err, scanErr) {
		t.Errorf("scanTenantUser error handling failed: tu=%v, err=%v", tu, err)
	}
}

func TestScanHelpers_ObjectMemoryIsolation(t *testing.T) {
	// Ensure successive scans yield separate memory allocations
	counter := uint64(1)
	s := &mockRowScanner{
		scanFn: func(dest ...any) error {
			*(dest[0].(*uint64)) = counter
			counter++
			*(dest[1].(*string)) = "Test"
			*(dest[2].(*string)) = "test@example.com"
			*(dest[3].(*bool)) = true
			*(dest[4].(*string)) = entity.UserStatusActive
			*(dest[5].(**time.Time)) = nil
			*(dest[6].(*time.Time)) = time.Now()
			*(dest[7].(*time.Time)) = time.Now()
			return nil
		},
	}

	u1, err1 := scanUser(s)
	u2, err2 := scanUser(s)
	if err1 != nil || err2 != nil {
		t.Fatalf("scan error: %v, %v", err1, err2)
	}
	if u1 == u2 {
		t.Fatal("expected distinct pointers for u1 and u2")
	}
	if u1.ID != 1 || u2.ID != 2 {
		t.Errorf("unexpected IDs: u1.ID=%d, u2.ID=%d", u1.ID, u2.ID)
	}
	u1.Name = "Modified"
	if u2.Name == "Modified" {
		t.Error("modifying u1 mutated u2 — memory shared unexpectedly")
	}
}

// --- 2. Adversarial Challenge: Sentinel Error Identity, Wrapping & PG Violations ---

func TestSentinelErrors_ExclusivityAndHierarchy(t *testing.T) {
	sentinels := []struct {
		name string
		err  error
		msg  string
	}{
		{"ErrUserNotFound", ErrUserNotFound, "user not found"},
		{"ErrAdminNotFound", ErrAdminNotFound, "admin not found"},
		{"ErrTenantNotFound", ErrTenantNotFound, "tenant not found"},
		{"ErrTenantUserNotFound", ErrTenantUserNotFound, "tenant user not found"},
		{"ErrDuplicate", ErrDuplicate, "duplicate record"},
	}

	// 1. Verify exact error messages
	for _, s := range sentinels {
		if s.err == nil {
			t.Fatalf("%s is nil", s.name)
		}
		if s.err.Error() != s.msg {
			t.Errorf("%s message mismatch: expected %q, got %q", s.name, s.msg, s.err.Error())
		}
	}

	// 2. Verify pairwise mutual exclusivity
	for i := 0; i < len(sentinels); i++ {
		for j := 0; j < len(sentinels); j++ {
			if i == j {
				if !errors.Is(sentinels[i].err, sentinels[j].err) {
					t.Errorf("%s should equal itself via errors.Is", sentinels[i].name)
				}
			} else {
				if errors.Is(sentinels[i].err, sentinels[j].err) {
					t.Errorf("%s mistakenly matched %s via errors.Is", sentinels[i].name, sentinels[j].name)
				}
			}
		}
	}

	// 3. Deep wrapping (3 layers)
	for _, s := range sentinels {
		l1 := fmt.Errorf("l1: %w", s.err)
		l2 := fmt.Errorf("l2: %w", l1)
		l3 := fmt.Errorf("l3: %w", l2)
		if !errors.Is(l3, s.err) {
			t.Errorf("%s failed 3-layer unwrap: %v", s.name, l3)
		}
	}

	// 4. errors.Join
	for _, s := range sentinels {
		joined := errors.Join(errors.New("other context error"), s.err)
		if !errors.Is(joined, s.err) {
			t.Errorf("%s failed errors.Join check", s.name)
		}
	}

	// 5. Multi-sentinel Join
	multiJoin := errors.Join(ErrUserNotFound, ErrDuplicate)
	if !errors.Is(multiJoin, ErrUserNotFound) {
		t.Error("multiJoin should contain ErrUserNotFound")
	}
	if !errors.Is(multiJoin, ErrDuplicate) {
		t.Error("multiJoin should contain ErrDuplicate")
	}
	if errors.Is(multiJoin, ErrAdminNotFound) {
		t.Error("multiJoin should NOT contain ErrAdminNotFound")
	}
}

func TestIsUniqueViolation_AdversarialCodes(t *testing.T) {
	testCases := []struct {
		name     string
		err      error
		expected bool
	}{
		{"exact 23505", &pgconn.PgError{Code: "23505"}, true},
		{"wrapped 23505", fmt.Errorf("insert failed: %w", &pgconn.PgError{Code: "23505"}), true},
		{"deep wrapped 23505", fmt.Errorf("outer: %w", fmt.Errorf("mid: %w", &pgconn.PgError{Code: "23505"})), true},
		{"joined with 23505", errors.Join(errors.New("db error"), &pgconn.PgError{Code: "23505"}), true},
		{"foreign key 23503", &pgconn.PgError{Code: "23503"}, false},
		{"not null 23502", &pgconn.PgError{Code: "23502"}, false},
		{"check violation 23514", &pgconn.PgError{Code: "23514"}, false},
		{"syntax error 42601", &pgconn.PgError{Code: "42601"}, false},
		{"undefined table 42P01", &pgconn.PgError{Code: "42P01"}, false},
		{"generic error with 23505 in text", errors.New("ERROR: duplicate key value violates unique constraint (SQLSTATE 23505)"), false},
		{"nil error", nil, false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			actual := IsUniqueViolation(tc.err)
			if actual != tc.expected {
				t.Errorf("IsUniqueViolation(%v) = %v, expected %v", tc.err, actual, tc.expected)
			}
			internalActual := isUniqueViolation(tc.err)
			if internalActual != tc.expected {
				t.Errorf("isUniqueViolation(%v) = %v, expected %v", tc.err, internalActual, tc.expected)
			}
		})
	}
}

// --- 3. Empirical Challenge: Repository Error Mapping via Mock DBTX ---

func TestUserRepository_ErrorMapping(t *testing.T) {
	ctx := context.Background()

	// 1. FindByEmail: ErrNoRows -> ErrUserNotFound
	repoNoRows := NewUserRepository(&mockDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return &mockRow{err: pgx.ErrNoRows}
		},
	})
	user, err := repoNoRows.FindByEmail(ctx, "test@example.com")
	if user != nil || !errors.Is(err, ErrUserNotFound) {
		t.Errorf("expected ErrUserNotFound, got: user=%v, err=%v", user, err)
	}

	// 2. FindByID: ErrNoRows -> ErrUserNotFound
	user, err = repoNoRows.FindByID(ctx, 42)
	if user != nil || !errors.Is(err, ErrUserNotFound) {
		t.Errorf("expected ErrUserNotFound, got: user=%v, err=%v", user, err)
	}

	// 3. FindByEmailAnyStatus: ErrNoRows -> ErrUserNotFound
	user, err = repoNoRows.FindByEmailAnyStatus(ctx, "test@example.com")
	if user != nil || !errors.Is(err, ErrUserNotFound) {
		t.Errorf("expected ErrUserNotFound, got: user=%v, err=%v", user, err)
	}

	// 4. FindByIDAnyStatus: ErrNoRows -> ErrUserNotFound
	user, err = repoNoRows.FindByIDAnyStatus(ctx, 42)
	if user != nil || !errors.Is(err, ErrUserNotFound) {
		t.Errorf("expected ErrUserNotFound, got: user=%v, err=%v", user, err)
	}

	// 5. Create: 23505 -> ErrDuplicate
	repoDup := NewUserRepository(&mockDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return &mockRow{err: &pgconn.PgError{Code: "23505"}}
		},
	})
	newUser := &entity.User{Email: "dup@example.com"}
	err = repoDup.Create(ctx, newUser)
	if !errors.Is(err, ErrDuplicate) {
		t.Errorf("expected ErrDuplicate on Create, got: %v", err)
	}

	// 6. Create: Other DB error -> passed through
	otherErr := errors.New("connection reset by peer")
	repoOther := NewUserRepository(&mockDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return &mockRow{err: otherErr}
		},
	})
	err = repoOther.Create(ctx, newUser)
	if !errors.Is(err, otherErr) {
		t.Errorf("expected %v on Create, got: %v", otherErr, err)
	}

	// 7. Update: RowsAffected == 0 -> ErrUserNotFound
	repoUpdateZero := NewUserRepository(&mockDBTX{
		execFn: func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("UPDATE 0"), nil
		},
	})
	err = repoUpdateZero.Update(ctx, &entity.User{ID: 999})
	if !errors.Is(err, ErrUserNotFound) {
		t.Errorf("expected ErrUserNotFound on Update 0 rows, got: %v", err)
	}

	// 8. Update: 23505 -> ErrDuplicate
	repoUpdateDup := NewUserRepository(&mockDBTX{
		execFn: func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
			return pgconn.CommandTag{}, &pgconn.PgError{Code: "23505"}
		},
	})
	err = repoUpdateDup.Update(ctx, &entity.User{ID: 999})
	if !errors.Is(err, ErrDuplicate) {
		t.Errorf("expected ErrDuplicate on Update unique violation, got: %v", err)
	}

	// 9. Update: Success
	repoUpdateSuccess := NewUserRepository(&mockDBTX{
		execFn: func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("UPDATE 1"), nil
		},
	})
	err = repoUpdateSuccess.Update(ctx, &entity.User{ID: 101})
	if err != nil {
		t.Errorf("unexpected error on Update success: %v", err)
	}
}

func TestAdminRepository_ErrorMapping(t *testing.T) {
	ctx := context.Background()
	adminID := uuid.New()

	// 1. FindByEmail & FindByID: ErrNoRows -> ErrAdminNotFound
	repoNoRows := NewAdminRepository(&mockDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return &mockRow{err: pgx.ErrNoRows}
		},
	})
	admin, err := repoNoRows.FindByEmail(ctx, "a@b.com")
	if admin != nil || !errors.Is(err, ErrAdminNotFound) {
		t.Errorf("expected ErrAdminNotFound, got: %v, %v", admin, err)
	}
	admin, err = repoNoRows.FindByID(ctx, adminID)
	if admin != nil || !errors.Is(err, ErrAdminNotFound) {
		t.Errorf("expected ErrAdminNotFound, got: %v, %v", admin, err)
	}

	// 2. Create: 23505 -> ErrDuplicate
	repoDup := NewAdminRepository(&mockDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return &mockRow{err: &pgconn.PgError{Code: "23505"}}
		},
	})
	err = repoDup.Create(ctx, &entity.Admin{Email: "dup@admin.com"})
	if !errors.Is(err, ErrDuplicate) {
		t.Errorf("expected ErrDuplicate on Create admin, got: %v", err)
	}

	// 3. Update: RowsAffected == 0 -> ErrAdminNotFound
	repoUpdateZero := NewAdminRepository(&mockDBTX{
		execFn: func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("UPDATE 0"), nil
		},
	})
	err = repoUpdateZero.Update(ctx, &entity.Admin{ID: adminID})
	if !errors.Is(err, ErrAdminNotFound) {
		t.Errorf("expected ErrAdminNotFound on Update 0 rows, got: %v", err)
	}
}

func TestTenantRepository_ErrorMapping(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()

	// 1. FindByCode & FindByID: ErrNoRows -> ErrTenantNotFound
	repoNoRows := NewTenantRepository(&mockDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return &mockRow{err: pgx.ErrNoRows}
		},
	})
	tn, err := repoNoRows.FindByCode(ctx, "unknown")
	if tn != nil || !errors.Is(err, ErrTenantNotFound) {
		t.Errorf("expected ErrTenantNotFound, got: %v, %v", tn, err)
	}
	tn, err = repoNoRows.FindByID(ctx, tenantID)
	if tn != nil || !errors.Is(err, ErrTenantNotFound) {
		t.Errorf("expected ErrTenantNotFound, got: %v, %v", tn, err)
	}

	// 2. Create: 23505 -> ErrDuplicate
	repoDup := NewTenantRepository(&mockDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return &mockRow{err: &pgconn.PgError{Code: "23505"}}
		},
	})
	err = repoDup.Create(ctx, &entity.Tenant{Code: "exness"})
	if !errors.Is(err, ErrDuplicate) {
		t.Errorf("expected ErrDuplicate on Create tenant, got: %v", err)
	}

	// 3. Update: RowsAffected == 0 -> ErrTenantNotFound
	repoUpdateZero := NewTenantRepository(&mockDBTX{
		execFn: func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("UPDATE 0"), nil
		},
	})
	err = repoUpdateZero.Update(ctx, &entity.Tenant{ID: tenantID})
	if !errors.Is(err, ErrTenantNotFound) {
		t.Errorf("expected ErrTenantNotFound on Update 0 rows, got: %v", err)
	}
}

func TestTenantUserRepository_ErrorMappingAndCreateMembership(t *testing.T) {
	ctx := context.Background()
	tuID := uuid.New()
	tenantID := uuid.New()

	// 1. FindByID, FindByExternalUUID, FindByUserID: ErrNoRows -> ErrTenantUserNotFound
	repoNoRows := NewTenantUserRepository(&mockDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return &mockRow{err: pgx.ErrNoRows}
		},
	})
	tu, err := repoNoRows.FindByID(ctx, tuID)
	if tu != nil || !errors.Is(err, ErrTenantUserNotFound) {
		t.Errorf("expected ErrTenantUserNotFound, got: %v, %v", tu, err)
	}
	tu, err = repoNoRows.FindByExternalUUID(ctx, tenantID, "sub1")
	if tu != nil || !errors.Is(err, ErrTenantUserNotFound) {
		t.Errorf("expected ErrTenantUserNotFound, got: %v, %v", tu, err)
	}
	tu, err = repoNoRows.FindByUserID(ctx, tenantID, 100)
	if tu != nil || !errors.Is(err, ErrTenantUserNotFound) {
		t.Errorf("expected ErrTenantUserNotFound, got: %v, %v", tu, err)
	}

	// 2. Create: 23505 -> ErrDuplicate
	repoDup := NewTenantUserRepository(&mockDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return &mockRow{err: &pgconn.PgError{Code: "23505"}}
		},
	})
	err = repoDup.Create(ctx, &entity.TenantUser{TenantID: tenantID})
	if !errors.Is(err, ErrDuplicate) {
		t.Errorf("expected ErrDuplicate on Create tenant user, got: %v", err)
	}

	// 3. Update: RowsAffected == 0 -> ErrTenantUserNotFound
	repoUpdateZero := NewTenantUserRepository(&mockDBTX{
		execFn: func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("UPDATE 0"), nil
		},
	})
	err = repoUpdateZero.Update(ctx, &entity.TenantUser{ID: tuID})
	if !errors.Is(err, ErrTenantUserNotFound) {
		t.Errorf("expected ErrTenantUserNotFound on Update 0 rows, got: %v", err)
	}

	// 4. CreateMembership with user.ID == 0 and transactor
	var executedQueries []string
	now := time.Now().UTC()

	mockPool := &mockTransactorDBTX{
		mockDBTX: mockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				executedQueries = append(executedQueries, sql)
				return &mockRow{
					scanFn: func(dest ...any) error {
						if len(dest) == 3 { // user insert RETURNING id, created_at, updated_at
							*(dest[0].(*uint64)) = 555
							*(dest[1].(*time.Time)) = now
							*(dest[2].(*time.Time)) = now
						} else if len(dest) == 2 { // membership insert RETURNING created_at, updated_at
							*(dest[0].(*time.Time)) = now
							*(dest[1].(*time.Time)) = now
						}
						return nil
					},
				}
			},
		},
	}

	repoTransactor := NewTenantUserRepository(mockPool)
	user := &entity.User{Name: "New User", Email: "new@example.com"}
	membership := &entity.TenantUser{TenantID: tenantID, ExternalUserUUID: "sub-test"}

	err = repoTransactor.CreateMembership(ctx, user, membership)
	if err != nil {
		t.Fatalf("unexpected error on CreateMembership: %v", err)
	}
	if user.ID != 555 {
		t.Errorf("expected user.ID = 555, got: %d", user.ID)
	}
	if membership.UserID != 555 {
		t.Errorf("expected membership.UserID = 555, got: %d", membership.UserID)
	}
	if len(executedQueries) != 2 {
		t.Fatalf("expected 2 queries (user + membership), got %d: %v", len(executedQueries), executedQueries)
	}

	// 5. CreateMembership with user.ID != 0 (existing user linking to new broker)
	executedQueries = nil
	existingUser := &entity.User{ID: 777, Email: "existing@example.com"}
	newMembership := &entity.TenantUser{TenantID: tenantID, ExternalUserUUID: "sub-existing"}

	err = repoTransactor.CreateMembership(ctx, existingUser, newMembership)
	if err != nil {
		t.Fatalf("unexpected error on CreateMembership with existing user: %v", err)
	}
	if newMembership.UserID != 777 {
		t.Errorf("expected newMembership.UserID = 777, got: %d", newMembership.UserID)
	}
	if len(executedQueries) != 1 {
		t.Fatalf("expected 1 query (membership only), got %d: %v", len(executedQueries), executedQueries)
	}

	// 6. CreateMembership unique constraint violation (code 23505) -> ErrDuplicate
	mockDupPool := &mockTransactorDBTX{
		mockDBTX: mockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &mockRow{err: &pgconn.PgError{Code: "23505"}}
			},
		},
	}
	repoDupPool := NewTenantUserRepository(mockDupPool)
	err = repoDupPool.CreateMembership(ctx, &entity.User{}, &entity.TenantUser{})
	if !errors.Is(err, ErrDuplicate) {
		t.Errorf("expected ErrDuplicate from CreateMembership on 23505, got: %v", err)
	}
}

// --- 4. Empirical Challenge: SQL Query Constants vs Schema Consistency Oracle ---

func TestSchemaQueryConstants_ConsistencyOracle(t *testing.T) {
	// Read the actual migration DDL file
	migrationPath := "../../../../migrations/000001_init.up.sql"
	ddlBytes, err := os.ReadFile(migrationPath)
	if err != nil {
		t.Fatalf("failed to read migration file %s: %v", migrationPath, err)
	}
	ddl := string(ddlBytes)

	// Helper to extract table columns from CREATE TABLE statement in DDL
	extractTableColumns := func(tableName string) []string {
		tableRe := regexp.MustCompile(`(?s)CREATE TABLE IF NOT EXISTS ` + tableName + `\s*\((.*?)\);`)
		match := tableRe.FindStringSubmatch(ddl)
		if len(match) < 2 {
			t.Fatalf("table %s not found in migration DDL", tableName)
		}
		body := match[1]
		var columns []string
		lines := strings.Split(body, "\n")
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "CONSTRAINT") || strings.HasPrefix(line, "--") {
				continue
			}
			parts := strings.Fields(line)
			if len(parts) > 0 {
				columns = append(columns, strings.ToLower(parts[0]))
			}
		}
		return columns
	}

	usersCols := extractTableColumns("users")
	adminsCols := extractTableColumns("admins")
	tenantsCols := extractTableColumns("tenants")
	tenantUsersCols := extractTableColumns("tenant_users")

	colSet := func(cols []string) map[string]bool {
		s := make(map[string]bool)
		for _, c := range cols {
			s[c] = true
		}
		return s
	}

	usersSet := colSet(usersCols)
	adminsSet := colSet(adminsCols)
	tenantsSet := colSet(tenantsCols)
	tenantUsersSet := colSet(tenantUsersCols)

	// Helper to extract column names from SELECT query
	extractSelectColumns := func(query string) []string {
		re := regexp.MustCompile(`(?is)SELECT\s+(.*?)\s+FROM`)
		m := re.FindStringSubmatch(query)
		if len(m) < 2 {
			t.Fatalf("failed to extract SELECT columns from query: %s", query)
		}
		rawCols := strings.Split(m[1], ",")
		var cols []string
		for _, c := range rawCols {
			cols = append(cols, strings.ToLower(strings.TrimSpace(c)))
		}
		return cols
	}

	// 1. Verify Users queries
	userQueries := []struct {
		name  string
		query string
	}{
		{"queryUserFindByEmail", queryUserFindByEmail},
		{"queryUserFindByID", queryUserFindByID},
		{"queryUserFindByEmailAnyStatus", queryUserFindByEmailAnyStatus},
		{"queryUserFindByIDAnyStatus", queryUserFindByIDAnyStatus},
	}
	expectedUserSelectCols := []string{"id", "name", "email", "email_verified", "status", "last_login_at", "created_at", "updated_at"}
	for _, uq := range userQueries {
		cols := extractSelectColumns(uq.query)
		if len(cols) != len(expectedUserSelectCols) {
			t.Errorf("%s column count mismatch: expected %d, got %d", uq.name, len(expectedUserSelectCols), len(cols))
		}
		for i, c := range cols {
			if c != expectedUserSelectCols[i] {
				t.Errorf("%s column [%d] mismatch: expected %s, got %s", uq.name, i, expectedUserSelectCols[i], c)
			}
			if !usersSet[c] {
				t.Errorf("%s references column %s which does not exist in users table", uq.name, c)
			}
		}
	}

	// 2. Verify Admins queries
	adminQueries := []struct {
		name  string
		query string
	}{
		{"queryAdminFindByEmail", queryAdminFindByEmail},
		{"queryAdminFindByID", queryAdminFindByID},
	}
	expectedAdminSelectCols := []string{"id", "email", "password_hash", "totp_secret_enc", "role", "status", "last_login_at", "created_at", "updated_at"}
	for _, aq := range adminQueries {
		cols := extractSelectColumns(aq.query)
		if len(cols) != len(expectedAdminSelectCols) {
			t.Errorf("%s column count mismatch: expected %d, got %d", aq.name, len(expectedAdminSelectCols), len(cols))
		}
		for i, c := range cols {
			if c != expectedAdminSelectCols[i] {
				t.Errorf("%s column [%d] mismatch: expected %s, got %s", aq.name, i, expectedAdminSelectCols[i], c)
			}
			if !adminsSet[c] {
				t.Errorf("%s references column %s which does not exist in admins table", aq.name, c)
			}
		}
	}

	// 3. Verify Tenants queries
	tenantQueries := []struct {
		name  string
		query string
	}{
		{"queryTenantFindByCode", queryTenantFindByCode},
		{"queryTenantFindByID", queryTenantFindByID},
	}
	expectedTenantSelectCols := []string{"id", "code", "name", "status", "sso_issuer", "sso_client_id", "sso_client_secret_enc", "created_at", "updated_at"}
	for _, tq := range tenantQueries {
		cols := extractSelectColumns(tq.query)
		if len(cols) != len(expectedTenantSelectCols) {
			t.Errorf("%s column count mismatch: expected %d, got %d", tq.name, len(expectedTenantSelectCols), len(cols))
		}
		for i, c := range cols {
			if c != expectedTenantSelectCols[i] {
				t.Errorf("%s column [%d] mismatch: expected %s, got %s", tq.name, i, expectedTenantSelectCols[i], c)
			}
			if !tenantsSet[c] {
				t.Errorf("%s references column %s which does not exist in tenants table", tq.name, c)
			}
		}
	}

	// 4. Verify TenantUsers queries
	tuQueries := []struct {
		name  string
		query string
	}{
		{"queryTenantUserFindByID", queryTenantUserFindByID},
		{"queryTenantUserFindByExternalUUID", queryTenantUserFindByExternalUUID},
		{"queryTenantUserFindByUserID", queryTenantUserFindByUserID},
	}
	expectedTuSelectCols := []string{"id", "tenant_id", "user_id", "external_user_uuid", "role", "tree_path", "status", "created_at", "updated_at"}
	for _, tuq := range tuQueries {
		cols := extractSelectColumns(tuq.query)
		if len(cols) != len(expectedTuSelectCols) {
			t.Errorf("%s column count mismatch: expected %d, got %d", tuq.name, len(expectedTuSelectCols), len(cols))
		}
		for i, c := range cols {
			if c != expectedTuSelectCols[i] {
				t.Errorf("%s column [%d] mismatch: expected %s, got %s", tuq.name, i, expectedTuSelectCols[i], c)
			}
			if !tenantUsersSet[c] {
				t.Errorf("%s references column %s which does not exist in tenant_users table", tuq.name, c)
			}
		}
	}
}
