package repository

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
)

// mockRowScanner is a test double implementing rowScanner.
type mockRowScanner struct {
	scanFn func(dest ...any) error
}

func (m *mockRowScanner) Scan(dest ...any) error {
	if m.scanFn != nil {
		return m.scanFn(dest...)
	}
	return nil
}

// --- TradingAccount Scanner Tests ---

func TestScanTradingAccount_Success(t *testing.T) {
	expectedID := uuid.New()
	expectedTenantID := uuid.New()
	expectedTenantUserID := uuid.New()
	expectedExternalClientID := "client-99"
	expectedPlatform := "MT5"
	now := time.Now().UTC().Truncate(time.Second)

	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 11 {
				t.Fatalf("expected 11 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = expectedID
			*(dest[1].(*uuid.UUID)) = expectedTenantID
			*(dest[2].(**uuid.UUID)) = &expectedTenantUserID
			*(dest[3].(**string)) = &expectedExternalClientID
			*(dest[4].(*string)) = "10023456"
			*(dest[5].(**string)) = &expectedPlatform
			*(dest[6].(*string)) = entity.AccountTypeStandard
			*(dest[7].(*string)) = "USD"
			*(dest[8].(*string)) = entity.AccountStatusActive
			*(dest[9].(*time.Time)) = now
			*(dest[10].(*time.Time)) = now
			return nil
		},
	}

	acc, err := scanTradingAccount(scanner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if acc == nil {
		t.Fatal("expected non-nil trading account")
	}
	if acc.ID != expectedID || acc.TenantID != expectedTenantID {
		t.Errorf("IDs do not match: %+v", acc)
	}
	if acc.TenantUserID == nil || *acc.TenantUserID != expectedTenantUserID {
		t.Errorf("tenant user id mismatch: %+v", acc.TenantUserID)
	}
	if acc.ExternalClientID == nil || *acc.ExternalClientID != expectedExternalClientID {
		t.Errorf("external client id mismatch: %+v", acc.ExternalClientID)
	}
	if acc.Platform == nil || *acc.Platform != expectedPlatform {
		t.Errorf("platform mismatch: %+v", acc.Platform)
	}
	if acc.AccountNumber != "10023456" || acc.AccountType != entity.AccountTypeStandard || acc.Currency != "USD" {
		t.Errorf("account details mismatch: %+v", acc)
	}
}

func TestScanTradingAccount_NullableFields(t *testing.T) {
	expectedID := uuid.New()
	expectedTenantID := uuid.New()
	now := time.Now().UTC().Truncate(time.Second)

	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 11 {
				t.Fatalf("expected 11 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = expectedID
			*(dest[1].(*uuid.UUID)) = expectedTenantID
			*(dest[2].(**uuid.UUID)) = nil
			*(dest[3].(**string)) = nil
			*(dest[4].(*string)) = "10023457"
			*(dest[5].(**string)) = nil
			*(dest[6].(*string)) = entity.AccountTypeCent
			*(dest[7].(*string)) = "USC"
			*(dest[8].(*string)) = entity.AccountStatusActive
			*(dest[9].(*time.Time)) = now
			*(dest[10].(*time.Time)) = now
			return nil
		},
	}

	acc, err := scanTradingAccount(scanner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if acc == nil {
		t.Fatal("expected non-nil trading account")
	}
	if acc.TenantUserID != nil {
		t.Errorf("expected nil TenantUserID, got %v", acc.TenantUserID)
	}
	if acc.ExternalClientID != nil {
		t.Errorf("expected nil ExternalClientID, got %v", acc.ExternalClientID)
	}
	if acc.Platform != nil {
		t.Errorf("expected nil Platform, got %v", acc.Platform)
	}
}

func TestScanTradingAccount_ErrNoRows(t *testing.T) {
	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			return pgx.ErrNoRows
		},
	}

	acc, err := scanTradingAccount(scanner)
	if !errors.Is(err, ErrTradingAccountNotFound) {
		t.Fatalf("expected ErrTradingAccountNotFound, got %v", err)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected errors.Is(err, pgx.ErrNoRows) to be true, got false")
	}
	if acc != nil {
		t.Fatalf("expected nil account on error, got %+v", acc)
	}
}

func TestScanTradingAccount_WrappedErrNoRows(t *testing.T) {
	wrappedErr := fmt.Errorf("query execution failed: %w", pgx.ErrNoRows)
	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			return wrappedErr
		},
	}

	acc, err := scanTradingAccount(scanner)
	if !errors.Is(err, ErrTradingAccountNotFound) {
		t.Fatalf("expected ErrTradingAccountNotFound on wrapped error, got %v", err)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected errors.Is(err, pgx.ErrNoRows) to be true, got false")
	}
	if acc != nil {
		t.Fatalf("expected nil account on error, got %+v", acc)
	}
}

func TestScanTradingAccount_OtherError(t *testing.T) {
	customErr := errors.New("connection reset by peer")
	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			return customErr
		},
	}

	acc, err := scanTradingAccount(scanner)
	if errors.Is(err, ErrTradingAccountNotFound) {
		t.Fatalf("custom error must not be mapped to ErrTradingAccountNotFound")
	}
	if !errors.Is(err, customErr) {
		t.Fatalf("expected original error %v, got %v", customErr, err)
	}
	if acc != nil {
		t.Fatalf("expected nil account on error, got %+v", acc)
	}
}

func TestScanTradingAccount_NilScanner(t *testing.T) {
	acc, err := scanTradingAccount(nil)
	if err == nil {
		t.Fatal("expected error on nil scanner, got nil")
	}
	if acc != nil {
		t.Fatalf("expected nil account, got %+v", acc)
	}
}

// --- BrokerClient Scanner Tests ---

func TestScanBrokerClient_Success(t *testing.T) {
	expectedTenantID := uuid.New()
	code := "IB-7788"
	now := time.Now().UTC().Truncate(time.Second)

	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 7 {
				t.Fatalf("expected 7 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = expectedTenantID
			*(dest[1].(*string)) = "client-007"
			*(dest[2].(*bool)) = true
			*(dest[3].(**string)) = &code
			*(dest[4].(*time.Time)) = now
			*(dest[5].(*time.Time)) = now
			*(dest[6].(*time.Time)) = now
			return nil
		},
	}

	client, err := scanBrokerClient(scanner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if client == nil {
		t.Fatal("expected non-nil client")
	}
	if client.TenantID != expectedTenantID || client.ExternalClientID != "client-007" || !client.IsPartner {
		t.Errorf("fields mismatch: %+v", client)
	}
	if client.PartnerCode == nil || *client.PartnerCode != code {
		t.Errorf("partner code mismatch: %+v", client.PartnerCode)
	}
}

func TestScanBrokerClient_NullableFields(t *testing.T) {
	expectedTenantID := uuid.New()
	now := time.Now().UTC().Truncate(time.Second)

	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 7 {
				t.Fatalf("expected 7 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = expectedTenantID
			*(dest[1].(*string)) = "client-008"
			*(dest[2].(*bool)) = false
			*(dest[3].(**string)) = nil
			*(dest[4].(*time.Time)) = now
			*(dest[5].(*time.Time)) = now
			*(dest[6].(*time.Time)) = now
			return nil
		},
	}

	client, err := scanBrokerClient(scanner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if client == nil {
		t.Fatal("expected non-nil client")
	}
	if client.PartnerCode != nil {
		t.Errorf("expected nil partner code, got %v", client.PartnerCode)
	}
}

func TestScanBrokerClient_ErrNoRows(t *testing.T) {
	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			return pgx.ErrNoRows
		},
	}

	client, err := scanBrokerClient(scanner)
	if !errors.Is(err, ErrBrokerClientNotFound) {
		t.Fatalf("expected ErrBrokerClientNotFound, got %v", err)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected errors.Is(err, pgx.ErrNoRows) to be true, got false")
	}
	if client != nil {
		t.Fatalf("expected nil client on error, got %+v", client)
	}
}

func TestScanBrokerClient_WrappedErrNoRows(t *testing.T) {
	wrappedErr := fmt.Errorf("scan failed: %w", pgx.ErrNoRows)
	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			return wrappedErr
		},
	}

	client, err := scanBrokerClient(scanner)
	if !errors.Is(err, ErrBrokerClientNotFound) {
		t.Fatalf("expected ErrBrokerClientNotFound on wrapped error, got %v", err)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected errors.Is(err, pgx.ErrNoRows) to be true, got false")
	}
	if client != nil {
		t.Fatalf("expected nil client on error, got %+v", client)
	}
}

func TestScanBrokerClient_NilScanner(t *testing.T) {
	client, err := scanBrokerClient(nil)
	if err == nil {
		t.Fatal("expected error on nil scanner, got nil")
	}
	if client != nil {
		t.Fatalf("expected nil client, got %+v", client)
	}
}

// --- BrokerStatement Scanner Tests ---

func TestScanBrokerStatement_Success(t *testing.T) {
	expectedID := uuid.New()
	expectedTenantID := uuid.New()
	errMsg := "partial line syntax error"
	now := time.Now().UTC().Truncate(time.Second)

	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 10 {
				t.Fatalf("expected 10 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = expectedID
			*(dest[1].(*uuid.UUID)) = expectedTenantID
			*(dest[2].(*string)) = "2026-10-15"
			*(dest[3].(*string)) = entity.StatementSourcePull
			*(dest[4].(*string)) = entity.StatementPartial
			*(dest[5].(*int)) = 100
			*(dest[6].(*int)) = 98
			*(dest[7].(*int)) = 2
			*(dest[8].(**string)) = &errMsg
			*(dest[9].(*time.Time)) = now
			return nil
		},
	}

	rec, err := scanBrokerStatement(scanner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rec == nil {
		t.Fatal("expected non-nil statement record")
	}
	if rec.ID != expectedID || rec.TenantID != expectedTenantID {
		t.Errorf("IDs mismatch: %+v", rec)
	}
	if rec.StatementDate != "2026-10-15" || rec.Status != entity.StatementPartial {
		t.Errorf("statement metadata mismatch: %+v", rec)
	}
	if rec.LinesTotal != 100 || rec.LinesAccepted != 98 || rec.LinesRejected != 2 {
		t.Errorf("lines count mismatch: %+v", rec)
	}
	if rec.Error == nil || *rec.Error != errMsg {
		t.Errorf("error text mismatch: %+v", rec.Error)
	}
}

func TestScanBrokerStatement_NullableFields(t *testing.T) {
	expectedID := uuid.New()
	expectedTenantID := uuid.New()
	now := time.Now().UTC().Truncate(time.Second)

	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 10 {
				t.Fatalf("expected 10 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = expectedID
			*(dest[1].(*uuid.UUID)) = expectedTenantID
			*(dest[2].(*string)) = "2026-10-15"
			*(dest[3].(*string)) = entity.StatementSourceUpload
			*(dest[4].(*string)) = entity.StatementProcessed
			*(dest[5].(*int)) = 50
			*(dest[6].(*int)) = 50
			*(dest[7].(*int)) = 0
			*(dest[8].(**string)) = nil
			*(dest[9].(*time.Time)) = now
			return nil
		},
	}

	rec, err := scanBrokerStatement(scanner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rec == nil {
		t.Fatal("expected non-nil statement record")
	}
	if rec.Error != nil {
		t.Errorf("expected nil error field, got %v", rec.Error)
	}
}

func TestScanBrokerStatement_ErrNoRows(t *testing.T) {
	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			return pgx.ErrNoRows
		},
	}

	rec, err := scanBrokerStatement(scanner)
	if !errors.Is(err, ErrBrokerStatementNotFound) {
		t.Fatalf("expected ErrBrokerStatementNotFound, got %v", err)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected errors.Is(err, pgx.ErrNoRows) to be true, got false")
	}
	if rec != nil {
		t.Fatalf("expected nil statement on error, got %+v", rec)
	}
}

func TestScanBrokerStatement_NilScanner(t *testing.T) {
	rec, err := scanBrokerStatement(nil)
	if err == nil {
		t.Fatal("expected error on nil scanner, got nil")
	}
	if rec != nil {
		t.Fatalf("expected nil statement, got %+v", rec)
	}
}

// --- PartnerView Scanner Tests ---

func TestScanPartnerView_Success(t *testing.T) {
	code := "PARTNER-1"
	tenantUserID := uuid.New()
	var userID uint64 = 42
	role := "F0"
	now := time.Now().UTC().Truncate(time.Second)

	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 7 {
				t.Fatalf("expected 7 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*string)) = "client-alpha"
			*(dest[1].(**string)) = &code
			*(dest[2].(*time.Time)) = now
			*(dest[3].(**uuid.UUID)) = &tenantUserID
			*(dest[4].(**uint64)) = &userID
			*(dest[5].(**string)) = &role
			*(dest[6].(*bool)) = true
			return nil
		},
	}

	p, err := scanPartnerView(scanner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p == nil {
		t.Fatal("expected non-nil partner view")
	}
	if p.ClientID != "client-alpha" || !p.Linked {
		t.Errorf("partner basic mismatch: %+v", p)
	}
	if p.TenantUserID == nil || *p.TenantUserID != tenantUserID {
		t.Errorf("tenant user id mismatch: %+v", p.TenantUserID)
	}
	if p.UserID == nil || *p.UserID != userID {
		t.Errorf("user id mismatch: %+v", p.UserID)
	}
	if p.Role == nil || *p.Role != role {
		t.Errorf("role mismatch: %+v", p.Role)
	}
}

func TestScanPartnerView_UnlinkedPartner(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)

	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 7 {
				t.Fatalf("expected 7 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*string)) = "client-beta"
			*(dest[1].(**string)) = nil
			*(dest[2].(*time.Time)) = now
			*(dest[3].(**uuid.UUID)) = nil
			*(dest[4].(**uint64)) = nil
			*(dest[5].(**string)) = nil
			*(dest[6].(*bool)) = false
			return nil
		},
	}

	p, err := scanPartnerView(scanner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p == nil {
		t.Fatal("expected non-nil partner view")
	}
	if p.ClientID != "client-beta" || p.Linked != false {
		t.Errorf("expected unlinked partner: %+v", p)
	}
	if p.TenantUserID != nil || p.UserID != nil || p.Role != nil || p.PartnerCode != nil {
		t.Errorf("expected all optional fields nil: %+v", p)
	}
}

func TestScanPartnerView_NilScanner(t *testing.T) {
	p, err := scanPartnerView(nil)
	if err == nil {
		t.Fatal("expected error on nil scanner, got nil")
	}
	if p != nil {
		t.Fatalf("expected nil partner view, got %+v", p)
	}
}

// --- TenantUser Scanner Tests ---

func TestScanTenantUser_Success(t *testing.T) {
	expectedID := uuid.New()
	expectedTenantID := uuid.New()
	parentID := uuid.New()
	refCode := "REF-1234"
	now := time.Now().UTC().Truncate(time.Second)

	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 12 {
				t.Fatalf("expected 12 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = expectedID
			*(dest[1].(*uuid.UUID)) = expectedTenantID
			*(dest[2].(*uint64)) = 1001
			*(dest[3].(*string)) = "ext-uuid-1"
			*(dest[4].(*string)) = "F1"
			*(dest[5].(**string)) = &refCode
			*(dest[6].(**uuid.UUID)) = &parentID
			*(dest[7].(*string)) = "/root"
			*(dest[8].(**time.Time)) = &now
			*(dest[9].(*string)) = "ACTIVE"
			*(dest[10].(*time.Time)) = now
			*(dest[11].(*time.Time)) = now
			return nil
		},
	}

	u, err := scanTenantUser(scanner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if u == nil {
		t.Fatal("expected non-nil tenant user")
	}
	if u.ID != expectedID || u.TenantID != expectedTenantID || u.UserID != 1001 || u.ExternalUserUUID != "ext-uuid-1" {
		t.Errorf("fields mismatch: %+v", u)
	}
	if u.ReferralCode == nil || *u.ReferralCode != refCode {
		t.Errorf("referral code mismatch: %+v", u.ReferralCode)
	}
	if u.ParentTenantUserID == nil || *u.ParentTenantUserID != parentID {
		t.Errorf("parent tenant user id mismatch: %+v", u.ParentTenantUserID)
	}
}

func TestScanTenantUser_NullableFields(t *testing.T) {
	expectedID := uuid.New()
	expectedTenantID := uuid.New()
	now := time.Now().UTC().Truncate(time.Second)

	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 12 {
				t.Fatalf("expected 12 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = expectedID
			*(dest[1].(*uuid.UUID)) = expectedTenantID
			*(dest[2].(*uint64)) = 1002
			*(dest[3].(*string)) = "ext-uuid-2"
			*(dest[4].(*string)) = "F0"
			*(dest[5].(**string)) = nil
			*(dest[6].(**uuid.UUID)) = nil
			*(dest[7].(*string)) = ""
			*(dest[8].(**time.Time)) = nil
			*(dest[9].(*string)) = "ACTIVE"
			*(dest[10].(*time.Time)) = now
			*(dest[11].(*time.Time)) = now
			return nil
		},
	}

	u, err := scanTenantUser(scanner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if u == nil {
		t.Fatal("expected non-nil tenant user")
	}
	if u.ReferralCode != nil || u.ParentTenantUserID != nil || u.LinkedAt != nil {
		t.Errorf("expected nullable fields nil: %+v", u)
	}
}

func TestScanTenantUser_ErrNoRows(t *testing.T) {
	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			return pgx.ErrNoRows
		},
	}

	u, err := scanTenantUser(scanner)
	if !errors.Is(err, ErrTenantUserNotFound) {
		t.Fatalf("expected ErrTenantUserNotFound, got %v", err)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected errors.Is(err, pgx.ErrNoRows) to be true, got false")
	}
	if u != nil {
		t.Fatalf("expected nil user on error, got %+v", u)
	}
}

func TestScanTenantUser_NilScanner(t *testing.T) {
	u, err := scanTenantUser(nil)
	if err == nil {
		t.Fatal("expected error on nil scanner, got nil")
	}
	if u != nil {
		t.Fatalf("expected nil user, got %+v", u)
	}
}

// --- Sentinel Errors Verification ---

func TestSentinelErrors(t *testing.T) {
	tests := []struct {
		err          error
		expectedText string
		wrapsNoRows  bool
	}{
		{ErrTradingAccountNotFound, "trading account not found", true},
		{ErrBrokerClientNotFound, "broker client not found", true},
		{ErrBrokerStatementNotFound, "broker statement not found", true},
		{ErrTenantUserNotFound, "tenant user not found", true},
		{ErrAccountOwnerConflict, "account already belongs to another client", false},
		{ErrAccountTypeChange, "account type/currency differs from what was reported before", false},
		{ErrOptimisticLockFailed, "trading account concurrent update conflict", false},
	}

	for _, tc := range tests {
		if tc.err == nil {
			t.Errorf("expected non-nil error for %q", tc.expectedText)
			continue
		}
		if tc.err.Error() != tc.expectedText {
			t.Errorf("error message mismatch: expected %q, got %q", tc.expectedText, tc.err.Error())
		}
		if tc.wrapsNoRows {
			if !errors.Is(tc.err, pgx.ErrNoRows) {
				t.Errorf("expected %q to wrap pgx.ErrNoRows", tc.expectedText)
			}
			unwrapped := errors.Unwrap(tc.err)
			if !errors.Is(unwrapped, pgx.ErrNoRows) {
				t.Errorf("expected errors.Unwrap(%q) to be pgx.ErrNoRows, got %v", tc.expectedText, unwrapped)
			}
		} else {
			if errors.Is(tc.err, pgx.ErrNoRows) {
				t.Errorf("expected %q NOT to wrap pgx.ErrNoRows", tc.expectedText)
			}
		}
	}
}
