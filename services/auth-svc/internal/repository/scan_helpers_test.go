package repository

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
)

type mockRowScanner struct {
	scanFn func(dest ...any) error
}

func (m *mockRowScanner) Scan(dest ...any) error {
	if m.scanFn != nil {
		return m.scanFn(dest...)
	}
	return nil
}

func TestScanUser_Success(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	lastLogin := now.Add(-time.Hour)

	// Case 1: non-nil LastLoginAt
	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 8 {
				t.Fatalf("expected 8 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*uint64)) = 101
			*(dest[1].(*string)) = "John Trader"
			*(dest[2].(*string)) = "john@example.com"
			*(dest[3].(*bool)) = true
			*(dest[4].(*string)) = entity.UserStatusActive
			*(dest[5].(**time.Time)) = &lastLogin
			*(dest[6].(*time.Time)) = now
			*(dest[7].(*time.Time)) = now
			return nil
		},
	}

	user, err := scanUser(scanner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if user == nil {
		t.Fatal("expected non-nil user")
	}
	if user.ID != 101 || user.Name != "John Trader" || user.Email != "john@example.com" {
		t.Errorf("user scalar mismatch: %+v", user)
	}
	if !user.EmailVerified || user.Status != entity.UserStatusActive {
		t.Errorf("status/verified mismatch: %+v", user)
	}
	if user.LastLoginAt == nil || *user.LastLoginAt != lastLogin {
		t.Errorf("LastLoginAt mismatch: %+v", user.LastLoginAt)
	}
	if !user.CreatedAt.Equal(now) || !user.UpdatedAt.Equal(now) {
		t.Errorf("timestamps mismatch: %+v", user)
	}

	// Case 2: nil LastLoginAt
	scannerNilLogin := &mockRowScanner{
		scanFn: func(dest ...any) error {
			*(dest[0].(*uint64)) = 102
			*(dest[1].(*string)) = "Jane Trader"
			*(dest[2].(*string)) = "jane@example.com"
			*(dest[3].(*bool)) = false
			*(dest[4].(*string)) = entity.UserStatusLocked
			*(dest[5].(**time.Time)) = nil
			*(dest[6].(*time.Time)) = now
			*(dest[7].(*time.Time)) = now
			return nil
		},
	}

	userNil, err := scanUser(scannerNilLogin)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if userNil.LastLoginAt != nil {
		t.Errorf("expected nil LastLoginAt, got %v", userNil.LastLoginAt)
	}
}

func TestScanUser_Error(t *testing.T) {
	expectedErr := errors.New("database scan error")
	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			return expectedErr
		},
	}

	user, err := scanUser(scanner)
	if !errors.Is(err, expectedErr) {
		t.Fatalf("expected error %v, got %v", expectedErr, err)
	}
	if user != nil {
		t.Fatalf("expected nil user on scan error, got %+v", user)
	}
}

func TestScanAdmin_Success(t *testing.T) {
	adminID := uuid.New()
	now := time.Now().UTC().Truncate(time.Second)
	lastLogin := now.Add(-30 * time.Minute)

	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 9 {
				t.Fatalf("expected 9 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = adminID
			*(dest[1].(*string)) = "admin@zentrix.io"
			*(dest[2].(*string)) = "hashed_pass"
			*(dest[3].(*string)) = "enc_totp_secret"
			*(dest[4].(*string)) = entity.AdminRoleSuperAdmin
			*(dest[5].(*string)) = entity.AdminStatusActive
			*(dest[6].(**time.Time)) = &lastLogin
			*(dest[7].(*time.Time)) = now
			*(dest[8].(*time.Time)) = now
			return nil
		},
	}

	admin, err := scanAdmin(scanner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if admin == nil {
		t.Fatal("expected non-nil admin")
	}
	if admin.ID != adminID || admin.Email != "admin@zentrix.io" || admin.PasswordHash != "hashed_pass" {
		t.Errorf("admin scalar fields mismatch: %+v", admin)
	}
	if admin.TotpSecretEnc != "enc_totp_secret" || admin.Role != entity.AdminRoleSuperAdmin || admin.Status != entity.AdminStatusActive {
		t.Errorf("admin auth fields mismatch: %+v", admin)
	}
	if admin.LastLoginAt == nil || *admin.LastLoginAt != lastLogin {
		t.Errorf("admin LastLoginAt mismatch: %v", admin.LastLoginAt)
	}
}

func TestScanAdmin_Error(t *testing.T) {
	expectedErr := errors.New("admin scan error")
	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			return expectedErr
		},
	}

	admin, err := scanAdmin(scanner)
	if !errors.Is(err, expectedErr) {
		t.Fatalf("expected %v, got %v", expectedErr, err)
	}
	if admin != nil {
		t.Fatalf("expected nil admin on error, got %+v", admin)
	}
}

func TestScanTenant_Success(t *testing.T) {
	tenantID := uuid.New()
	now := time.Now().UTC().Truncate(time.Second)

	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 9 {
				t.Fatalf("expected 9 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = tenantID
			*(dest[1].(*string)) = "exness"
			*(dest[2].(*string)) = "Exness Global"
			*(dest[3].(*string)) = entity.TenantStatusActive
			*(dest[4].(*string)) = "https://sso.exness.com"
			*(dest[5].(*string)) = "client-id-123"
			*(dest[6].(*string)) = "enc-client-secret"
			*(dest[7].(*time.Time)) = now
			*(dest[8].(*time.Time)) = now
			return nil
		},
	}

	tenant, err := scanTenant(scanner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tenant == nil {
		t.Fatal("expected non-nil tenant")
	}
	if tenant.ID != tenantID || tenant.Code != "exness" || tenant.Name != "Exness Global" {
		t.Errorf("tenant metadata mismatch: %+v", tenant)
	}
	if tenant.Status != entity.TenantStatusActive || tenant.SsoIssuer != "https://sso.exness.com" {
		t.Errorf("tenant status/issuer mismatch: %+v", tenant)
	}
	if tenant.SsoClientID != "client-id-123" || tenant.SsoClientSecretEnc != "enc-client-secret" {
		t.Errorf("tenant sso credentials mismatch: %+v", tenant)
	}
}

func TestScanTenant_Error(t *testing.T) {
	expectedErr := errors.New("tenant scan error")
	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			return expectedErr
		},
	}

	tenant, err := scanTenant(scanner)
	if !errors.Is(err, expectedErr) {
		t.Fatalf("expected %v, got %v", expectedErr, err)
	}
	if tenant != nil {
		t.Fatalf("expected nil tenant on error, got %+v", tenant)
	}
}

func TestScanTenantUser_Success(t *testing.T) {
	tuID := uuid.New()
	tenantID := uuid.New()
	now := time.Now().UTC().Truncate(time.Second)

	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 9 {
				t.Fatalf("expected 9 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = tuID
			*(dest[1].(*uuid.UUID)) = tenantID
			*(dest[2].(*uint64)) = 205
			*(dest[3].(*string)) = "ext-sub-999"
			*(dest[4].(*string)) = entity.RoleF1
			*(dest[5].(*string)) = "path.to.node"
			*(dest[6].(*string)) = entity.TenantUserStatusActive
			*(dest[7].(*time.Time)) = now
			*(dest[8].(*time.Time)) = now
			return nil
		},
	}

	tu, err := scanTenantUser(scanner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tu == nil {
		t.Fatal("expected non-nil tenant user")
	}
	if tu.ID != tuID || tu.TenantID != tenantID || tu.UserID != 205 {
		t.Errorf("tenant user IDs mismatch: %+v", tu)
	}
	if tu.ExternalUserUUID != "ext-sub-999" || tu.Role != entity.RoleF1 || tu.TreePath != "path.to.node" {
		t.Errorf("tenant user identity mismatch: %+v", tu)
	}
	if tu.Status != entity.TenantUserStatusActive {
		t.Errorf("tenant user status mismatch: %s", tu.Status)
	}
}

func TestScanTenantUser_Error(t *testing.T) {
	expectedErr := errors.New("tenant user scan error")
	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			return expectedErr
		},
	}

	tu, err := scanTenantUser(scanner)
	if !errors.Is(err, expectedErr) {
		t.Fatalf("expected %v, got %v", expectedErr, err)
	}
	if tu != nil {
		t.Fatalf("expected nil tenant user on error, got %+v", tu)
	}
}

func TestSentinelErrors(t *testing.T) {
	if ErrUserNotFound == nil || ErrUserNotFound.Error() != "user not found" {
		t.Errorf("unexpected ErrUserNotFound: %v", ErrUserNotFound)
	}
	if ErrAdminNotFound == nil || ErrAdminNotFound.Error() != "admin not found" {
		t.Errorf("unexpected ErrAdminNotFound: %v", ErrAdminNotFound)
	}
	if ErrTenantNotFound == nil || ErrTenantNotFound.Error() != "tenant not found" {
		t.Errorf("unexpected ErrTenantNotFound: %v", ErrTenantNotFound)
	}
	if ErrTenantUserNotFound == nil || ErrTenantUserNotFound.Error() != "tenant user not found" {
		t.Errorf("unexpected ErrTenantUserNotFound: %v", ErrTenantUserNotFound)
	}
	if ErrDuplicate == nil || ErrDuplicate.Error() != "duplicate record" {
		t.Errorf("unexpected ErrDuplicate: %v", ErrDuplicate)
	}
}

func TestIsUniqueViolation(t *testing.T) {
	pgErr23505 := &pgconn.PgError{Code: "23505"}
	if !isUniqueViolation(pgErr23505) {
		t.Errorf("expected isUniqueViolation to be true for code 23505")
	}
	if !IsUniqueViolation(pgErr23505) {
		t.Errorf("expected IsUniqueViolation to be true for code 23505")
	}

	wrapped := fmt.Errorf("outer: %w", pgErr23505)
	if !isUniqueViolation(wrapped) {
		t.Errorf("expected isUniqueViolation to be true for wrapped code 23505")
	}

	pgErrOther := &pgconn.PgError{Code: "23503"}
	if isUniqueViolation(pgErrOther) {
		t.Errorf("expected isUniqueViolation to be false for code 23503")
	}

	genericErr := errors.New("some other error")
	if isUniqueViolation(genericErr) {
		t.Errorf("expected isUniqueViolation to be false for generic error")
	}

	if isUniqueViolation(nil) {
		t.Errorf("expected isUniqueViolation to be false for nil error")
	}
}
