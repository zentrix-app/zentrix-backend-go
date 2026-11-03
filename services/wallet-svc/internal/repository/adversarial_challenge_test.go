package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

// mockDBTX implements database.DBTX for testing repository error mapping and queries.
type mockDBTX struct {
	execFn     func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	queryFn    func(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	queryRowFn func(ctx context.Context, sql string, args ...any) pgx.Row
}

func (m *mockDBTX) Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
	if m.execFn != nil {
		return m.execFn(ctx, sql, arguments...)
	}
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func (m *mockDBTX) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if m.queryFn != nil {
		return m.queryFn(ctx, sql, args...)
	}
	return nil, nil
}

func (m *mockDBTX) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if m.queryRowFn != nil {
		return m.queryRowFn(ctx, sql, args...)
	}
	return &mockPgxRow{}
}

// mockPgxRow implements pgx.Row
type mockPgxRow struct {
	scanFn func(dest ...any) error
}

func (r *mockPgxRow) Scan(dest ...any) error {
	if r.scanFn != nil {
		return r.scanFn(dest...)
	}
	return nil
}

func errorRow(err error) pgx.Row {
	return &mockPgxRow{
		scanFn: func(dest ...any) error {
			return err
		},
	}
}

// --- R1 Sentinel Error Challenge Suite ---

func TestAdversarial_WithdrawalRepo_FindByID_SentinelErrors(t *testing.T) {
	ctx := context.Background()
	testID := uuid.New()

	// 1. Direct pgx.ErrNoRows -> ErrWithdrawalNotFound
	db := &mockDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return errorRow(pgx.ErrNoRows)
		},
	}
	repo := NewWithdrawalRepository(db)
	w, err := repo.FindByID(ctx, testID)
	if !errors.Is(err, ErrWithdrawalNotFound) {
		t.Fatalf("expected ErrWithdrawalNotFound on pgx.ErrNoRows, got %v", err)
	}
	if w != nil {
		t.Fatalf("expected nil withdrawal, got %+v", w)
	}

	// 2. Wrapped pgx.ErrNoRows -> ErrWithdrawalNotFound
	wrappedErr := fmt.Errorf("query execution failed: %w", pgx.ErrNoRows)
	db.queryRowFn = func(ctx context.Context, sql string, args ...any) pgx.Row {
		return errorRow(wrappedErr)
	}
	_, err = repo.FindByID(ctx, testID)
	if !errors.Is(err, ErrWithdrawalNotFound) {
		t.Fatalf("expected ErrWithdrawalNotFound on wrapped pgx.ErrNoRows, got %v", err)
	}

	// 3. Unrelated error (e.g. context canceled) -> NOT ErrWithdrawalNotFound
	db.queryRowFn = func(ctx context.Context, sql string, args ...any) pgx.Row {
		return errorRow(context.Canceled)
	}
	_, err = repo.FindByID(ctx, testID)
	if errors.Is(err, ErrWithdrawalNotFound) {
		t.Fatalf("context.Canceled must not be mapped to ErrWithdrawalNotFound")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestAdversarial_WithdrawalRepo_FindByIdempotencyKey(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()

	// pgx.ErrNoRows must return nil, nil (not found is normal check for idempotency)
	db := &mockDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return errorRow(pgx.ErrNoRows)
		},
	}
	repo := NewWithdrawalRepository(db)
	w, err := repo.FindByIdempotencyKey(ctx, tenantID, "test-key")
	if err != nil {
		t.Fatalf("expected nil error on pgx.ErrNoRows, got %v", err)
	}
	if w != nil {
		t.Fatalf("expected nil entity on pgx.ErrNoRows, got %+v", w)
	}

	// DB connection error must be returned
	dbErr := errors.New("connection reset by peer")
	db.queryRowFn = func(ctx context.Context, sql string, args ...any) pgx.Row {
		return errorRow(dbErr)
	}
	_, err = repo.FindByIdempotencyKey(ctx, tenantID, "test-key")
	if !errors.Is(err, dbErr) {
		t.Fatalf("expected db error, got %v", err)
	}
}

func TestAdversarial_UserWalletRepo_FindByID_SentinelErrors(t *testing.T) {
	ctx := context.Background()
	testID := uuid.New()

	// 1. Direct pgx.ErrNoRows -> ErrWalletNotFound
	db := &mockDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return errorRow(pgx.ErrNoRows)
		},
	}
	repo := NewUserWalletRepository(db)
	w, err := repo.FindByID(ctx, testID)
	if !errors.Is(err, ErrWalletNotFound) {
		t.Fatalf("expected ErrWalletNotFound, got %v", err)
	}
	if w != nil {
		t.Fatalf("expected nil wallet, got %+v", w)
	}

	// 2. Wrapped pgx.ErrNoRows -> ErrWalletNotFound
	db.queryRowFn = func(ctx context.Context, sql string, args ...any) pgx.Row {
		return errorRow(fmt.Errorf("db failure: %w", pgx.ErrNoRows))
	}
	_, err = repo.FindByID(ctx, testID)
	if !errors.Is(err, ErrWalletNotFound) {
		t.Fatalf("expected ErrWalletNotFound on wrapped pgx.ErrNoRows, got %v", err)
	}

	// 3. Other error -> returned directly
	dbErr := errors.New("timeout")
	db.queryRowFn = func(ctx context.Context, sql string, args ...any) pgx.Row {
		return errorRow(dbErr)
	}
	_, err = repo.FindByID(ctx, testID)
	if errors.Is(err, ErrWalletNotFound) {
		t.Fatalf("timeout error must not be mapped to ErrWalletNotFound")
	}
	if !errors.Is(err, dbErr) {
		t.Fatalf("expected timeout error, got %v", err)
	}
}

func TestAdversarial_UserWalletRepo_FindActiveDefault(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	tenantUserID := uuid.New()

	// 1. Both active default and active fallback return pgx.ErrNoRows -> ErrWalletNotFound
	queryCount := 0
	db := &mockDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			queryCount++
			return errorRow(pgx.ErrNoRows)
		},
	}
	repo := NewUserWalletRepository(db)
	w, err := repo.FindActiveDefault(ctx, tenantID, tenantUserID)
	if !errors.Is(err, ErrWalletNotFound) {
		t.Fatalf("expected ErrWalletNotFound when both queries return ErrNoRows, got %v", err)
	}
	if w != nil {
		t.Fatalf("expected nil wallet, got %+v", w)
	}
	if queryCount != 2 {
		t.Fatalf("expected 2 queries (primary + fallback), got %d", queryCount)
	}

	// 2. Primary query fails with network error -> fallback must NOT be called
	queryCount = 0
	netErr := errors.New("network unreachable")
	db.queryRowFn = func(ctx context.Context, sql string, args ...any) pgx.Row {
		queryCount++
		return errorRow(netErr)
	}
	_, err = repo.FindActiveDefault(ctx, tenantID, tenantUserID)
	if !errors.Is(err, netErr) {
		t.Fatalf("expected network error, got %v", err)
	}
	if queryCount != 1 {
		t.Fatalf("expected exactly 1 query when primary returns non-ErrNoRows, got %d", queryCount)
	}

	// 3. Primary returns pgx.ErrNoRows, fallback succeeds
	queryCount = 0
	fallbackID := uuid.New()
	db.queryRowFn = func(ctx context.Context, sql string, args ...any) pgx.Row {
		queryCount++
		if queryCount == 1 {
			return errorRow(pgx.ErrNoRows)
		}
		return &mockPgxRow{
			scanFn: func(dest ...any) error {
				*(dest[0].(*uuid.UUID)) = fallbackID
				*(dest[1].(*uuid.UUID)) = tenantID
				*(dest[2].(*uuid.UUID)) = tenantUserID
				*(dest[3].(*string)) = "BEP20"
				*(dest[4].(*string)) = "0x1111111111111111111111111111111111111111"
				*(dest[5].(*string)) = entity.UserWalletStatusActive
				*(dest[6].(**time.Time)) = nil
				*(dest[7].(*bool)) = false
				*(dest[8].(*time.Time)) = time.Now().UTC()
				*(dest[9].(*time.Time)) = time.Now().UTC()
				return nil
			},
		}
	}
	w, err = repo.FindActiveDefault(ctx, tenantID, tenantUserID)
	if err != nil {
		t.Fatalf("unexpected error when fallback succeeds: %v", err)
	}
	if w == nil || w.ID != fallbackID {
		t.Fatalf("expected fallback wallet %s, got %+v", fallbackID, w)
	}
}

func TestAdversarial_UserWalletRepo_FindByAddress(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	tenantUserID := uuid.New()

	// pgx.ErrNoRows -> nil, nil
	db := &mockDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return errorRow(pgx.ErrNoRows)
		},
	}
	repo := NewUserWalletRepository(db)
	w, err := repo.FindByAddress(ctx, tenantID, tenantUserID, "0x123")
	if err != nil {
		t.Fatalf("expected nil error on ErrNoRows, got %v", err)
	}
	if w != nil {
		t.Fatalf("expected nil entity on ErrNoRows, got %+v", w)
	}

	// DB error -> returned
	otherErr := errors.New("query error")
	db.queryRowFn = func(ctx context.Context, sql string, args ...any) pgx.Row {
		return errorRow(otherErr)
	}
	_, err = repo.FindByAddress(ctx, tenantID, tenantUserID, "0x123")
	if !errors.Is(err, otherErr) {
		t.Fatalf("expected otherErr, got %v", err)
	}
}

func TestAdversarial_UserWalletRepo_Update_SentinelErrors(t *testing.T) {
	ctx := context.Background()
	w := &entity.UserWallet{ID: uuid.New()}

	// pgx.ErrNoRows -> ErrWalletNotFound
	db := &mockDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return errorRow(pgx.ErrNoRows)
		},
	}
	repo := NewUserWalletRepository(db)
	err := repo.Update(ctx, w)
	if !errors.Is(err, ErrWalletNotFound) {
		t.Fatalf("expected ErrWalletNotFound, got %v", err)
	}

	// DB error -> returned
	otherErr := errors.New("disk full")
	db.queryRowFn = func(ctx context.Context, sql string, args ...any) pgx.Row {
		return errorRow(otherErr)
	}
	err = repo.Update(ctx, w)
	if !errors.Is(err, otherErr) {
		t.Fatalf("expected disk full error, got %v", err)
	}
}

func TestAdversarial_WalletOtpRepo_FindLatestActive(t *testing.T) {
	ctx := context.Background()
	userWalletID := uuid.New()

	// 1. pgx.ErrNoRows -> ErrOtpExpired
	db := &mockDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return errorRow(pgx.ErrNoRows)
		},
	}
	otpRepo := NewWalletOtpRepository(db)
	otp, err := otpRepo.FindLatestActive(ctx, userWalletID)
	if !errors.Is(err, ErrOtpExpired) {
		t.Fatalf("expected ErrOtpExpired on pgx.ErrNoRows, got %v", err)
	}
	if otp != nil {
		t.Fatalf("expected nil otp, got %+v", otp)
	}

	// 2. Wrapped pgx.ErrNoRows -> ErrOtpExpired
	db.queryRowFn = func(ctx context.Context, sql string, args ...any) pgx.Row {
		return errorRow(fmt.Errorf("wrapped: %w", pgx.ErrNoRows))
	}
	_, err = otpRepo.FindLatestActive(ctx, userWalletID)
	if !errors.Is(err, ErrOtpExpired) {
		t.Fatalf("expected ErrOtpExpired on wrapped pgx.ErrNoRows, got %v", err)
	}

	// 3. Other error -> returned as-is
	otherErr := errors.New("deadlock detected")
	db.queryRowFn = func(ctx context.Context, sql string, args ...any) pgx.Row {
		return errorRow(otherErr)
	}
	_, err = otpRepo.FindLatestActive(ctx, userWalletID)
	if errors.Is(err, ErrOtpExpired) {
		t.Fatalf("deadlock must not be mapped to ErrOtpExpired")
	}
	if !errors.Is(err, otherErr) {
		t.Fatalf("expected otherErr, got %v", err)
	}
}

func TestAdversarial_WalletRepo_FindByTenantUser_SentinelErrors(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	tenantUserID := uuid.New()

	db := &mockDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return errorRow(pgx.ErrNoRows)
		},
	}
	repo := NewWalletRepository(db)
	w, err := repo.FindByTenantUser(ctx, tenantID, tenantUserID, contracts.CurrencyUSD)
	if !errors.Is(err, ErrWalletNotFound) {
		t.Fatalf("expected ErrWalletNotFound, got %v", err)
	}
	if w != nil {
		t.Fatalf("expected nil wallet, got %+v", w)
	}
}

func TestAdversarial_WalletRepo_GetOrCreateForUpdate_SentinelErrors(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	tenantUserID := uuid.New()

	db := &mockDBTX{
		execFn: func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("INSERT 0 1"), nil
		},
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return errorRow(pgx.ErrNoRows)
		},
	}
	repo := NewWalletRepository(db)
	w, err := repo.GetOrCreateForUpdate(ctx, tenantID, tenantUserID, contracts.CurrencyUSD)
	if !errors.Is(err, ErrWalletNotFound) {
		t.Fatalf("expected ErrWalletNotFound, got %v", err)
	}
	if w != nil {
		t.Fatalf("expected nil wallet, got %+v", w)
	}
}

func TestAdversarial_WalletRepo_UpdateBalances_SentinelErrors(t *testing.T) {
	ctx := context.Background()
	walletID := uuid.New()

	// Atomic mode (expectedVersion <= 0) returns ErrWalletNotFound on pgx.ErrNoRows
	db := &mockDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return errorRow(pgx.ErrNoRows)
		},
	}
	repo := NewWalletRepository(db)
	_, err := repo.UpdateBalances(ctx, walletID, 0, decimal.Zero, decimal.Zero, decimal.Zero)
	if !errors.Is(err, ErrWalletNotFound) {
		t.Fatalf("expected ErrWalletNotFound in atomic mode on ErrNoRows, got %v", err)
	}

	// Optimistic mode (expectedVersion > 0) returns ErrWalletNotFound on pgx.ErrNoRows during initial fetch
	_, err = repo.UpdateBalances(ctx, walletID, 1, decimal.Zero, decimal.Zero, decimal.Zero)
	if !errors.Is(err, ErrWalletNotFound) {
		t.Fatalf("expected ErrWalletNotFound in optimistic mode on ErrNoRows, got %v", err)
	}
}

// --- R2 ScanRow Helper Edge Cases (Nullables & Mismatches) ---

func TestAdversarial_ScanWithdrawal_AllNullableFieldsNull(t *testing.T) {
	// Adversarial test: every single nullable column is SQL NULL (nil pointer passed by scanner)
	now := time.Now().UTC()
	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 21 {
				t.Fatalf("expected 21 destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = uuid.New()
			*(dest[1].(*uuid.UUID)) = uuid.New()
			*(dest[2].(*uuid.UUID)) = uuid.New()
			*(dest[3].(*uuid.UUID)) = uuid.New()
			*(dest[4].(*uuid.UUID)) = uuid.New()
			*(dest[5].(*decimal.Decimal)) = decimal.NewFromInt(100)
			*(dest[6].(*decimal.Decimal)) = decimal.NewFromFloat(0.2)
			*(dest[7].(*decimal.Decimal)) = decimal.NewFromFloat(99.8)
			*(dest[8].(*string)) = contracts.NetworkBEP20
			*(dest[9].(*string)) = "0x1234567890123456789012345678901234567890"
			*(dest[10].(*string)) = entity.WithdrawalStatusPending
			*(dest[11].(**string)) = nil    // tx_hash = NULL
			*(dest[12].(*string)) = "idemp-null-test"
			*(dest[13].(*time.Time)) = now
			*(dest[14].(**time.Time)) = nil // broadcast_at = NULL
			*(dest[15].(**int64)) = nil     // confirmed_block = NULL
			*(dest[16].(**time.Time)) = nil // completed_at = NULL
			*(dest[17].(**string)) = nil    // failure_reason = NULL
			*(dest[18].(**uuid.UUID)) = nil // reviewed_by = NULL
			*(dest[19].(*time.Time)) = now
			*(dest[20].(*time.Time)) = now
			return nil
		},
	}

	w, err := scanWithdrawal(scanner)
	if err != nil {
		t.Fatalf("scanWithdrawal failed on all-NULL nullable fields: %v", err)
	}
	if w == nil {
		t.Fatal("expected non-nil withdrawal")
	}
	if w.TxHash != nil {
		t.Errorf("expected TxHash to be nil, got %v", w.TxHash)
	}
	if w.BroadcastAt != nil {
		t.Errorf("expected BroadcastAt to be nil, got %v", w.BroadcastAt)
	}
	if w.ConfirmedBlock != nil {
		t.Errorf("expected ConfirmedBlock to be nil, got %v", w.ConfirmedBlock)
	}
	if w.CompletedAt != nil {
		t.Errorf("expected CompletedAt to be nil, got %v", w.CompletedAt)
	}
	if w.FailureReason != nil {
		t.Errorf("expected FailureReason to be nil, got %v", w.FailureReason)
	}
	if w.ReviewedBy != nil {
		t.Errorf("expected ReviewedBy to be nil, got %v", w.ReviewedBy)
	}
}

func TestAdversarial_ScanWithdrawal_AllNullableFieldsPopulated(t *testing.T) {
	now := time.Now().UTC()
	txHash := "0xabcdef123456"
	var block int64 = 554321
	reason := "none"
	reviewer := uuid.New()

	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			*(dest[0].(*uuid.UUID)) = uuid.New()
			*(dest[1].(*uuid.UUID)) = uuid.New()
			*(dest[2].(*uuid.UUID)) = uuid.New()
			*(dest[3].(*uuid.UUID)) = uuid.New()
			*(dest[4].(*uuid.UUID)) = uuid.New()
			*(dest[5].(*decimal.Decimal)) = decimal.NewFromInt(100)
			*(dest[6].(*decimal.Decimal)) = decimal.NewFromFloat(0.2)
			*(dest[7].(*decimal.Decimal)) = decimal.NewFromFloat(99.8)
			*(dest[8].(*string)) = contracts.NetworkBEP20
			*(dest[9].(*string)) = "0x1234567890123456789012345678901234567890"
			*(dest[10].(*string)) = entity.WithdrawalStatusConfirmed
			*(dest[11].(**string)) = &txHash
			*(dest[12].(*string)) = "idemp-full"
			*(dest[13].(*time.Time)) = now
			*(dest[14].(**time.Time)) = &now
			*(dest[15].(**int64)) = &block
			*(dest[16].(**time.Time)) = &now
			*(dest[17].(**string)) = &reason
			*(dest[18].(**uuid.UUID)) = &reviewer
			*(dest[19].(*time.Time)) = now
			*(dest[20].(*time.Time)) = now
			return nil
		},
	}

	w, err := scanWithdrawal(scanner)
	if err != nil {
		t.Fatalf("scanWithdrawal failed on populated nullable fields: %v", err)
	}
	if w.TxHash == nil || *w.TxHash != txHash {
		t.Errorf("TxHash mismatch: %v", w.TxHash)
	}
	if w.ConfirmedBlock == nil || *w.ConfirmedBlock != block {
		t.Errorf("ConfirmedBlock mismatch: %v", w.ConfirmedBlock)
	}
	if w.ReviewedBy == nil || *w.ReviewedBy != reviewer {
		t.Errorf("ReviewedBy mismatch: %v", w.ReviewedBy)
	}
}

func TestAdversarial_ScanUserWallet_NullVerifiedAt(t *testing.T) {
	now := time.Now().UTC()
	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			*(dest[0].(*uuid.UUID)) = uuid.New()
			*(dest[1].(*uuid.UUID)) = uuid.New()
			*(dest[2].(*uuid.UUID)) = uuid.New()
			*(dest[3].(*string)) = "BEP20"
			*(dest[4].(*string)) = "0x12345"
			*(dest[5].(*string)) = entity.UserWalletStatusPendingOtp
			*(dest[6].(**time.Time)) = nil // VerifiedAt is NULL
			*(dest[7].(*bool)) = false
			*(dest[8].(*time.Time)) = now
			*(dest[9].(*time.Time)) = now
			return nil
		},
	}

	w, err := scanUserWallet(scanner)
	if err != nil {
		t.Fatalf("scanUserWallet failed with null verified_at: %v", err)
	}
	if w.VerifiedAt != nil {
		t.Errorf("expected VerifiedAt to be nil, got %v", w.VerifiedAt)
	}
}

// --- R3 & R5 SQL Query Constants and Predicate Verification ---

func TestAdversarial_SQLConstantsAndPartialIndexMatch(t *testing.T) {
	// 1. Check user_wallets partial unique index alignment
	// Migration index: WHERE is_default = TRUE AND status = 'ACTIVE'
	if !strings.Contains(queryUserWalletFindActiveDefault, "status = 'ACTIVE'") {
		t.Errorf("queryUserWalletFindActiveDefault must contain literal status = 'ACTIVE' to match partial unique index, got:\n%s", queryUserWalletFindActiveDefault)
	}
	if !strings.Contains(queryUserWalletFindActiveDefault, "is_default = true") && !strings.Contains(queryUserWalletFindActiveDefault, "is_default = TRUE") {
		t.Errorf("queryUserWalletFindActiveDefault must contain is_default = true to match partial unique index, got:\n%s", queryUserWalletFindActiveDefault)
	}

	// 2. Clear defaults query must contain DISABLED and ACTIVE constants
	if !strings.Contains(queryUserWalletClearDefaults, "status = 'DISABLED'") {
		t.Errorf("queryUserWalletClearDefaults must contain status = 'DISABLED', got:\n%s", queryUserWalletClearDefaults)
	}
	if !strings.Contains(queryUserWalletClearDefaults, "status = 'ACTIVE'") {
		t.Errorf("queryUserWalletClearDefaults must contain status = 'ACTIVE', got:\n%s", queryUserWalletClearDefaults)
	}

	// 3. Wallet insert query must contain ACTIVE constant
	if !strings.Contains(queryWalletInsert, "'ACTIVE'") {
		t.Errorf("queryWalletInsert must contain 'ACTIVE', got:\n%s", queryWalletInsert)
	}

	// 4. Commission query must contain POSTED constant
	if !strings.Contains(queryCommissionFindOriginalTransactions, "'POSTED'") {
		t.Errorf("queryCommissionFindOriginalTransactions must contain 'POSTED', got:\n%s", queryCommissionFindOriginalTransactions)
	}

	// 5. Tenant user query must contain F0 constant
	if !strings.Contains(queryTenantUserFindF0ByTenant, "'F0'") {
		t.Errorf("queryTenantUserFindF0ByTenant must contain 'F0', got:\n%s", queryTenantUserFindF0ByTenant)
	}
}
