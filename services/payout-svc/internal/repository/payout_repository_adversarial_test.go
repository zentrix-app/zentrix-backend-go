package repository

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
)

// mockAdversarialRow implements pgx.Row and RowScanner.
type mockAdversarialRow struct {
	scanFn func(dest ...any) error
}

func (m *mockAdversarialRow) Scan(dest ...any) error {
	if m.scanFn != nil {
		return m.scanFn(dest...)
	}
	return nil
}

// mockAdversarialDBTX implements database.DBTX.
type mockAdversarialDBTX struct {
	execFn     func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	queryFn    func(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	queryRowFn func(ctx context.Context, sql string, args ...any) pgx.Row
}

func (m *mockAdversarialDBTX) Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
	if m.execFn != nil {
		return m.execFn(ctx, sql, arguments...)
	}
	return pgconn.NewCommandTag("EXEC 1"), nil
}

func (m *mockAdversarialDBTX) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if m.queryFn != nil {
		return m.queryFn(ctx, sql, args...)
	}
	return nil, nil
}

func (m *mockAdversarialDBTX) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if m.queryRowFn != nil {
		return m.queryRowFn(ctx, sql, args...)
	}
	return &mockAdversarialRow{}
}

var _ database.DBTX = (*mockAdversarialDBTX)(nil)

// =========================================================================
// CHALLENGE 1: scanPayoutTransaction Edge Cases
// =========================================================================

func TestScanPayoutTransaction_EdgeCases_AllValid12Columns(t *testing.T) {
	expectedID := uuid.MustParse("a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11")
	expectedTenantID := uuid.MustParse("b1ffcd00-1c1c-4fe9-aa7e-7cc0ce491b22")
	expectedUserID := uuid.MustParse("c200de11-2d2d-40fa-bb8f-8dd1df502c33")
	expectedEmail := "adversarial-tester@zentrix.io"
	expectedAddress := "0x71C8451C3B4331a1B269550b44D06b47D631F58f"
	expectedAmount := decimal.RequireFromString("15000000.123456789012345678")
	expectedTxHash := "0xe670ec64341771606e55d6b4ca35a1a6b75ee3d5145a99d05921026d1527331"
	expectedStatus := "CONFIRMED"
	expectedBroadcastAt := time.Date(2026, 11, 6, 2, 0, 0, 0, time.UTC)
	var expectedBlock int64 = 42567890
	expectedReason := "confirmed after 15 blocks"
	expectedUpdatedAt := expectedBroadcastAt.Add(15 * time.Minute)

	row := &mockAdversarialRow{
		scanFn: func(dest ...any) error {
			if len(dest) != 12 {
				return fmt.Errorf("expected 12 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = expectedID
			*(dest[1].(*uuid.UUID)) = expectedTenantID
			*(dest[2].(*uuid.UUID)) = expectedUserID
			*(dest[3].(**string)) = &expectedEmail
			*(dest[4].(*string)) = expectedAddress
			*(dest[5].(*decimal.Decimal)) = expectedAmount
			*(dest[6].(*string)) = expectedTxHash
			*(dest[7].(*string)) = expectedStatus
			*(dest[8].(*time.Time)) = expectedBroadcastAt
			*(dest[9].(**int64)) = &expectedBlock
			*(dest[10].(**string)) = &expectedReason
			*(dest[11].(*time.Time)) = expectedUpdatedAt
			return nil
		},
	}

	item, err := scanPayoutTransaction(row)
	if err != nil {
		t.Fatalf("scanPayoutTransaction failed on all valid columns: %v", err)
	}
	if item == nil {
		t.Fatal("expected non-nil item")
	}

	if item.WithdrawalID != expectedID {
		t.Errorf("WithdrawalID mismatch: got %v, want %v", item.WithdrawalID, expectedID)
	}
	if item.TenantID != expectedTenantID {
		t.Errorf("TenantID mismatch: got %v, want %v", item.TenantID, expectedTenantID)
	}
	if item.TenantUserID != expectedUserID {
		t.Errorf("TenantUserID mismatch: got %v, want %v", item.TenantUserID, expectedUserID)
	}
	if item.RecipientEmail != expectedEmail {
		t.Errorf("RecipientEmail mismatch: got %q, want %q", item.RecipientEmail, expectedEmail)
	}
	if item.ToAddress != expectedAddress {
		t.Errorf("ToAddress mismatch: got %q, want %q", item.ToAddress, expectedAddress)
	}
	if !item.ReceiveAmount.Equal(expectedAmount) {
		t.Errorf("ReceiveAmount mismatch: got %v, want %v", item.ReceiveAmount, expectedAmount)
	}
	if item.TxHash != expectedTxHash {
		t.Errorf("TxHash mismatch: got %q, want %q", item.TxHash, expectedTxHash)
	}
	if item.Status != expectedStatus {
		t.Errorf("Status mismatch: got %q, want %q", item.Status, expectedStatus)
	}
	if !item.BroadcastAt.Equal(expectedBroadcastAt) {
		t.Errorf("BroadcastAt mismatch: got %v, want %v", item.BroadcastAt, expectedBroadcastAt)
	}
	if item.ConfirmedBlock == nil || *item.ConfirmedBlock != expectedBlock {
		t.Errorf("ConfirmedBlock mismatch: got %v, want %v", item.ConfirmedBlock, expectedBlock)
	}
	if item.FailureReason == nil || *item.FailureReason != expectedReason {
		t.Errorf("FailureReason mismatch: got %v, want %v", item.FailureReason, expectedReason)
	}
	if !item.UpdatedAt.Equal(expectedUpdatedAt) {
		t.Errorf("UpdatedAt mismatch: got %v, want %v", item.UpdatedAt, expectedUpdatedAt)
	}
}

func TestScanPayoutTransaction_EdgeCases_AllNullableColumnsNil(t *testing.T) {
	row := &mockAdversarialRow{
		scanFn: func(dest ...any) error {
			if len(dest) != 12 {
				return fmt.Errorf("expected 12 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = uuid.New()
			*(dest[1].(*uuid.UUID)) = uuid.New()
			*(dest[2].(*uuid.UUID)) = uuid.New()
			*(dest[3].(**string)) = nil // recipient_email NULL
			*(dest[4].(*string)) = "0xToAddress"
			*(dest[5].(*decimal.Decimal)) = decimal.NewFromInt(100)
			*(dest[6].(*string)) = "0xTxHash"
			*(dest[7].(*string)) = "PENDING"
			*(dest[8].(*time.Time)) = time.Now()
			*(dest[9].(**int64)) = nil   // confirmed_block NULL
			*(dest[10].(**string)) = nil // failure_reason NULL
			*(dest[11].(*time.Time)) = time.Now()
			return nil
		},
	}

	item, err := scanPayoutTransaction(row)
	if err != nil {
		t.Fatalf("scanPayoutTransaction failed on all nullable columns nil: %v", err)
	}
	if item == nil {
		t.Fatal("expected non-nil item")
	}

	// Verify safe conversion and absence of panic
	if item.RecipientEmail != "" {
		t.Errorf("expected empty string for RecipientEmail, got %q", item.RecipientEmail)
	}
	if item.ConfirmedBlock != nil {
		t.Errorf("expected nil for ConfirmedBlock, got %v", item.ConfirmedBlock)
	}
	if item.FailureReason != nil {
		t.Errorf("expected nil for FailureReason, got %v", item.FailureReason)
	}
}

func TestScanPayoutTransaction_EdgeCases_MixedNullableColumns(t *testing.T) {
	email := "mixed@zentrix.io"
	var block int64 = 100
	reason := "some error occurred"

	testCases := []struct {
		name          string
		emailPtr      *string
		blockPtr      *int64
		reasonPtr     *string
		expectedEmail string
	}{
		{
			name:          "email non-nil, block nil, reason non-nil",
			emailPtr:      &email,
			blockPtr:      nil,
			reasonPtr:     &reason,
			expectedEmail: email,
		},
		{
			name:          "email nil, block non-nil, reason nil",
			emailPtr:      nil,
			blockPtr:      &block,
			reasonPtr:     nil,
			expectedEmail: "",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			row := &mockAdversarialRow{
				scanFn: func(dest ...any) error {
					*(dest[0].(*uuid.UUID)) = uuid.New()
					*(dest[1].(*uuid.UUID)) = uuid.New()
					*(dest[2].(*uuid.UUID)) = uuid.New()
					*(dest[3].(**string)) = tc.emailPtr
					*(dest[4].(*string)) = "0xToAddress"
					*(dest[5].(*decimal.Decimal)) = decimal.NewFromInt(1)
					*(dest[6].(*string)) = "0xTx"
					*(dest[7].(*string)) = "BROADCAST"
					*(dest[8].(*time.Time)) = time.Now()
					*(dest[9].(**int64)) = tc.blockPtr
					*(dest[10].(**string)) = tc.reasonPtr
					*(dest[11].(*time.Time)) = time.Now()
					return nil
				},
			}

			item, err := scanPayoutTransaction(row)
			if err != nil {
				t.Fatalf("unexpected scan error: %v", err)
			}
			if item.RecipientEmail != tc.expectedEmail {
				t.Errorf("RecipientEmail mismatch: got %q, want %q", item.RecipientEmail, tc.expectedEmail)
			}
			if (item.ConfirmedBlock == nil) != (tc.blockPtr == nil) {
				t.Errorf("ConfirmedBlock nil mismatch: got %v, want %v", item.ConfirmedBlock, tc.blockPtr)
			}
			if (item.FailureReason == nil) != (tc.reasonPtr == nil) {
				t.Errorf("FailureReason nil mismatch: got %v, want %v", item.FailureReason, tc.reasonPtr)
			}
		})
	}
}

func TestScanPayoutTransaction_EdgeCases_UnexpectedScanErrors(t *testing.T) {
	errCases := []struct {
		name        string
		scanErr     error
		expectedErr error
	}{
		{
			name:        "pgconn error / connection reset",
			scanErr:     errors.New("connection reset by peer"),
			expectedErr: errors.New("connection reset by peer"),
		},
		{
			name:        "pgx.ErrNoRows",
			scanErr:     pgx.ErrNoRows,
			expectedErr: pgx.ErrNoRows,
		},
		{
			name:        "type conversion failure",
			scanErr:     errors.New("can't scan into destination: invalid syntax"),
			expectedErr: errors.New("can't scan into destination: invalid syntax"),
		},
	}

	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			row := &mockAdversarialRow{
				scanFn: func(dest ...any) error {
					return tc.scanErr
				},
			}

			item, err := scanPayoutTransaction(row)
			if err == nil {
				t.Fatal("expected scan error, got nil")
			}
			if item != nil {
				t.Fatalf("expected item to be nil on error, got %+v", item)
			}
			if !strings.Contains(err.Error(), tc.expectedErr.Error()) {
				t.Errorf("expected error containing %q, got %q", tc.expectedErr.Error(), err.Error())
			}
		})
	}
}

func TestScanPayoutTransaction_EdgeCases_BoundaryUUIDsAndDecimals(t *testing.T) {
	uuidNil := uuid.Nil
	uuidMax := uuid.MustParse("ffffffff-ffff-ffff-ffff-ffffffffffff")

	decimalCases := []struct {
		name string
		val  decimal.Decimal
	}{
		{name: "zero decimal", val: decimal.Zero},
		{name: "negative decimal", val: decimal.RequireFromString("-100.500000")},
		{name: "1 wei fractional", val: decimal.RequireFromString("0.000000000000000001")},
		{name: "18-decimals large crypto balance", val: decimal.RequireFromString("987654321098765432.123456789012345678")},
		{name: "very large number", val: decimal.RequireFromString("999999999999999999999999999999")},
	}

	for _, dc := range decimalCases {
		t.Run(dc.name+"_UUID_Nil", func(t *testing.T) {
			row := &mockAdversarialRow{
				scanFn: func(dest ...any) error {
					*(dest[0].(*uuid.UUID)) = uuidNil
					*(dest[1].(*uuid.UUID)) = uuidNil
					*(dest[2].(*uuid.UUID)) = uuidNil
					*(dest[3].(**string)) = nil
					*(dest[4].(*string)) = ""
					*(dest[5].(*decimal.Decimal)) = dc.val
					*(dest[6].(*string)) = ""
					*(dest[7].(*string)) = "PENDING"
					*(dest[8].(*time.Time)) = time.Time{}
					*(dest[9].(**int64)) = nil
					*(dest[10].(**string)) = nil
					*(dest[11].(*time.Time)) = time.Time{}
					return nil
				},
			}

			item, err := scanPayoutTransaction(row)
			if err != nil {
				t.Fatalf("scanPayoutTransaction failed with boundary values: %v", err)
			}
			if item.WithdrawalID != uuidNil || item.TenantID != uuidNil || item.TenantUserID != uuidNil {
				t.Errorf("UUID Nil mismatch")
			}
			if !item.ReceiveAmount.Equal(dc.val) {
				t.Errorf("ReceiveAmount mismatch: got %v, want %v", item.ReceiveAmount, dc.val)
			}
		})

		t.Run(dc.name+"_UUID_Max", func(t *testing.T) {
			var maxBlock int64 = math.MaxInt64
			longReason := strings.Repeat("A", 10000)

			row := &mockAdversarialRow{
				scanFn: func(dest ...any) error {
					*(dest[0].(*uuid.UUID)) = uuidMax
					*(dest[1].(*uuid.UUID)) = uuidMax
					*(dest[2].(*uuid.UUID)) = uuidMax
					*(dest[3].(**string)) = nil
					*(dest[4].(*string)) = "0x" + strings.Repeat("f", 40)
					*(dest[5].(*decimal.Decimal)) = dc.val
					*(dest[6].(*string)) = "0x" + strings.Repeat("a", 64)
					*(dest[7].(*string)) = "FAILED"
					*(dest[8].(*time.Time)) = time.Unix(253402300799, 999999999).UTC()
					*(dest[9].(**int64)) = &maxBlock
					*(dest[10].(**string)) = &longReason
					*(dest[11].(*time.Time)) = time.Unix(253402300799, 999999999).UTC()
					return nil
				},
			}

			item, err := scanPayoutTransaction(row)
			if err != nil {
				t.Fatalf("scanPayoutTransaction failed with boundary max values: %v", err)
			}
			if item.WithdrawalID != uuidMax {
				t.Errorf("WithdrawalID mismatch on max UUID")
			}
			if !item.ReceiveAmount.Equal(dc.val) {
				t.Errorf("ReceiveAmount mismatch: got %v, want %v", item.ReceiveAmount, dc.val)
			}
			if item.ConfirmedBlock == nil || *item.ConfirmedBlock != maxBlock {
				t.Errorf("ConfirmedBlock mismatch: got %v, want %v", item.ConfirmedBlock, maxBlock)
			}
			if item.FailureReason == nil || len(*item.FailureReason) != 10000 {
				t.Errorf("FailureReason length mismatch on long string")
			}
		})
	}
}

// =========================================================================
// CHALLENGE 2: FindByID Error Mapping and Context Semantics
// =========================================================================

func TestFindByID_ErrorMapping_DirectPgxErrNoRows(t *testing.T) {
	mockDB := &mockAdversarialDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return &mockAdversarialRow{
				scanFn: func(dest ...any) error {
					return pgx.ErrNoRows
				},
			}
		},
	}

	repo := NewPayoutRepository(mockDB)
	item, err := repo.FindByID(context.Background(), uuid.New())

	if item != nil {
		t.Fatalf("expected nil item on pgx.ErrNoRows, got %+v", item)
	}
	if err == nil {
		t.Fatal("expected error on pgx.ErrNoRows, got nil")
	}

	// 1. MUST map to sentinel ErrPayoutNotFound
	if !errors.Is(err, ErrPayoutNotFound) {
		t.Errorf("errors.Is(err, ErrPayoutNotFound) must be true, got %v", err)
	}
	if err != ErrPayoutNotFound {
		t.Errorf("exact error must be ErrPayoutNotFound, got %v", err)
	}
}

func TestFindByID_ErrorMapping_WrappedPgxErrNoRows(t *testing.T) {
	wrappedErr := fmt.Errorf("wrap: %w", pgx.ErrNoRows)

	mockDB := &mockAdversarialDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return &mockAdversarialRow{
				scanFn: func(dest ...any) error {
					return wrappedErr
				},
			}
		},
	}

	repo := NewPayoutRepository(mockDB)
	item, err := repo.FindByID(context.Background(), uuid.New())

	if item != nil {
		t.Fatalf("expected nil item on wrapped pgx.ErrNoRows, got %+v", item)
	}
	if err == nil {
		t.Fatal("expected error on wrapped pgx.ErrNoRows, got nil")
	}

	// 1. Wrapped pgx.ErrNoRows MUST unwrap and map to ErrPayoutNotFound
	if !errors.Is(err, ErrPayoutNotFound) {
		t.Errorf("errors.Is(err, ErrPayoutNotFound) must be true for wrapped pgx.ErrNoRows, got %v", err)
	}
	if err != ErrPayoutNotFound {
		t.Errorf("exact error must be ErrPayoutNotFound, got %v", err)
	}
}

func TestFindByID_ErrorMapping_DeeplyWrappedPgxErrNoRows(t *testing.T) {
	deeplyWrapped := fmt.Errorf("layer 1: %w", fmt.Errorf("layer 2: %w", pgx.ErrNoRows))

	mockDB := &mockAdversarialDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return &mockAdversarialRow{
				scanFn: func(dest ...any) error {
					return deeplyWrapped
				},
			}
		},
	}

	repo := NewPayoutRepository(mockDB)
	item, err := repo.FindByID(context.Background(), uuid.New())

	if item != nil {
		t.Fatalf("expected nil item on deeply wrapped pgx.ErrNoRows, got %+v", item)
	}
	if !errors.Is(err, ErrPayoutNotFound) {
		t.Errorf("deeply wrapped pgx.ErrNoRows must unwrap to ErrPayoutNotFound, got %v", err)
	}
}

func TestFindByID_ErrorMapping_NonNoRowsErrorsNotMapped(t *testing.T) {
	nonNoRowsErrors := []struct {
		name        string
		incomingErr error
	}{
		{
			name:        "context.Canceled",
			incomingErr: context.Canceled,
		},
		{
			name:        "context.DeadlineExceeded",
			incomingErr: context.DeadlineExceeded,
		},
		{
			name:        "connection refused network error",
			incomingErr: errors.New("dial tcp 127.0.0.1:5432: connect: connection refused"),
		},
		{
			name:        "generic database failure",
			incomingErr: errors.New("internal server error"),
		},
	}

	for _, tc := range nonNoRowsErrors {
		t.Run(tc.name, func(t *testing.T) {
			mockDB := &mockAdversarialDBTX{
				queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
					return &mockAdversarialRow{
						scanFn: func(dest ...any) error {
							return tc.incomingErr
						},
					}
				},
			}

			repo := NewPayoutRepository(mockDB)
			item, err := repo.FindByID(context.Background(), uuid.New())

			if item != nil {
				t.Fatalf("expected nil item, got %+v", item)
			}
			if err == nil {
				t.Fatal("expected error, got nil")
			}

			// MUST NOT be mapped to ErrPayoutNotFound
			if errors.Is(err, ErrPayoutNotFound) {
				t.Fatalf("CRITICAL BUG: %v was incorrectly mapped to ErrPayoutNotFound!", tc.name)
			}

			// MUST preserve the underlying error
			if !errors.Is(err, tc.incomingErr) {
				t.Errorf("expected underlying error %v, got %v", tc.incomingErr, err)
			}
		})
	}
}

func TestFindByID_Success_RowReturned(t *testing.T) {
	targetID := uuid.New()
	tenantID := uuid.New()
	userID := uuid.New()
	email := "test@zentrix.io"
	address := "0xRecipient"
	amount := decimal.RequireFromString("499.95")
	txHash := "0xHash123"
	status := "BROADCAST"
	now := time.Now().UTC().Truncate(time.Second)

	mockDB := &mockAdversarialDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			if len(args) != 1 || args[0] != targetID {
				t.Errorf("expected query argument to be targetID %v, got %v", targetID, args)
			}
			return &mockAdversarialRow{
				scanFn: func(dest ...any) error {
					*(dest[0].(*uuid.UUID)) = targetID
					*(dest[1].(*uuid.UUID)) = tenantID
					*(dest[2].(*uuid.UUID)) = userID
					*(dest[3].(**string)) = &email
					*(dest[4].(*string)) = address
					*(dest[5].(*decimal.Decimal)) = amount
					*(dest[6].(*string)) = txHash
					*(dest[7].(*string)) = status
					*(dest[8].(*time.Time)) = now
					*(dest[9].(**int64)) = nil
					*(dest[10].(**string)) = nil
					*(dest[11].(*time.Time)) = now
					return nil
				},
			}
		},
	}

	repo := NewPayoutRepository(mockDB)
	item, err := repo.FindByID(context.Background(), targetID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if item == nil {
		t.Fatal("expected item to be non-nil")
	}
	if item.WithdrawalID != targetID {
		t.Errorf("WithdrawalID mismatch: got %v, want %v", item.WithdrawalID, targetID)
	}
	if item.RecipientEmail != email {
		t.Errorf("RecipientEmail mismatch: got %q, want %q", item.RecipientEmail, email)
	}
}

func TestFindByID_ContextWithTransactionResolution(t *testing.T) {
	targetID := uuid.New()
	txInvoked := false
	fallbackInvoked := false

	txMock := &mockAdversarialDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			txInvoked = true
			return &mockAdversarialRow{
				scanFn: func(dest ...any) error {
					return pgx.ErrNoRows
				},
			}
		},
	}

	fallbackMock := &mockAdversarialDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			fallbackInvoked = true
			return &mockAdversarialRow{
				scanFn: func(dest ...any) error {
					return pgx.ErrNoRows
				},
			}
		},
	}

	repo := NewPayoutRepository(fallbackMock)

	// Inject transaction into context using database.ContextWithTx
	ctx := database.ContextWithTx(context.Background(), txMock)
	item, err := repo.FindByID(ctx, targetID)

	if item != nil {
		t.Fatalf("expected nil item, got %+v", item)
	}
	if !errors.Is(err, ErrPayoutNotFound) {
		t.Fatalf("expected ErrPayoutNotFound, got %v", err)
	}
	if !txInvoked {
		t.Errorf("expected transactional executor to be invoked when present in context")
	}
	if fallbackInvoked {
		t.Errorf("fallback DBTX should NOT have been invoked when context has active tx")
	}
}

// =========================================================================
// CHALLENGE 3: Create, UpdateStatus, and GetPendingBroadcast Edge Cases
// =========================================================================

type mockAdversarialRows struct {
	pgx.Rows
	nextCalls int
	maxRows   int
	scanErr   error
	rowsErr   error
}

func (m *mockAdversarialRows) Close() {}
func (m *mockAdversarialRows) Err() error { return m.rowsErr }
func (m *mockAdversarialRows) Next() bool {
	if m.nextCalls < m.maxRows {
		m.nextCalls++
		return true
	}
	return false
}
func (m *mockAdversarialRows) Scan(dest ...any) error {
	if m.scanErr != nil {
		return m.scanErr
	}
	*(dest[0].(*uuid.UUID)) = uuid.New()
	*(dest[1].(*uuid.UUID)) = uuid.New()
	*(dest[2].(*uuid.UUID)) = uuid.New()
	*(dest[3].(**string)) = nil
	*(dest[4].(*string)) = "0xAddr"
	*(dest[5].(*decimal.Decimal)) = decimal.NewFromInt(10)
	*(dest[6].(*string)) = "0xHash"
	*(dest[7].(*string)) = "BROADCAST"
	*(dest[8].(*time.Time)) = time.Now()
	*(dest[9].(**int64)) = nil
	*(dest[10].(**string)) = nil
	*(dest[11].(*time.Time)) = time.Now()
	return nil
}

func TestGetPendingBroadcast_MultipleRows(t *testing.T) {
	mockDB := &mockAdversarialDBTX{
		queryFn: func(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
			if !strings.Contains(sql, "WHERE status = 'BROADCAST'") {
				t.Errorf("expected query for BROADCAST status, got %s", sql)
			}
			return &mockAdversarialRows{maxRows: 3}, nil
		},
	}

	repo := NewPayoutRepository(mockDB)
	items, err := repo.GetPendingBroadcast(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(items))
	}
}

func TestGetPendingBroadcast_ScanErrorMidIteration(t *testing.T) {
	scanErr := errors.New("scan failure at row 2")
	mockDB := &mockAdversarialDBTX{
		queryFn: func(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
			return &mockAdversarialRows{
				maxRows: 2,
				scanErr: scanErr,
			}, nil
		},
	}

	repo := NewPayoutRepository(mockDB)
	items, err := repo.GetPendingBroadcast(context.Background())
	if items != nil {
		t.Fatalf("expected nil items on scan error, got %v", items)
	}
	if !errors.Is(err, scanErr) {
		t.Fatalf("expected error %v, got %v", scanErr, err)
	}
}

func TestGetPendingBroadcast_RowsError(t *testing.T) {
	rowsErr := errors.New("cursor communication failure")
	mockDB := &mockAdversarialDBTX{
		queryFn: func(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
			return &mockAdversarialRows{
				maxRows: 0,
				rowsErr: rowsErr,
			}, nil
		},
	}

	repo := NewPayoutRepository(mockDB)
	_, err := repo.GetPendingBroadcast(context.Background())
	if !errors.Is(err, rowsErr) {
		t.Fatalf("expected rows.Err() to propagate, got %v", err)
	}
}

func TestCreate_ArgumentsVerification(t *testing.T) {
	now := time.Now()
	id := uuid.New()
	tenantID := uuid.New()
	userID := uuid.New()
	email := "test@zentrix.io"
	address := "0xAddress"
	amount := decimal.RequireFromString("123.45")
	txHash := "0xHash"
	status := "BROADCAST"
	var block int64 = 500
	reason := "none"

	var recordedArgs []any
	mockDB := &mockAdversarialDBTX{
		execFn: func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
			if !strings.Contains(sql, "INSERT INTO payout_transactions") {
				t.Errorf("unexpected SQL: %s", sql)
			}
			recordedArgs = arguments
			return pgconn.NewCommandTag("INSERT 0 1"), nil
		},
	}

	repo := NewPayoutRepository(mockDB)
	payout := &entity.TrackedPayout{
		WithdrawalID:   id,
		TenantID:       tenantID,
		TenantUserID:   userID,
		RecipientEmail: email,
		ToAddress:      address,
		ReceiveAmount:  amount,
		TxHash:         txHash,
		Status:         status,
		BroadcastAt:    now,
		ConfirmedBlock: &block,
		FailureReason:  &reason,
		UpdatedAt:      now,
	}

	err := repo.Create(context.Background(), payout)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(recordedArgs) != 12 {
		t.Fatalf("expected 12 arguments in Exec, got %d", len(recordedArgs))
	}
	if recordedArgs[0] != id || recordedArgs[1] != tenantID || recordedArgs[2] != userID {
		t.Errorf("UUID arguments mismatch")
	}
	if recordedArgs[3] != email || recordedArgs[4] != address {
		t.Errorf("String arguments mismatch")
	}
}

func TestUpdateStatus_ArgumentsVerification(t *testing.T) {
	now := time.Now()
	id := uuid.New()
	status := "CONFIRMED"
	var block int64 = 777
	var reason *string = nil

	var recordedArgs []any
	mockDB := &mockAdversarialDBTX{
		execFn: func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
			if !strings.Contains(sql, "UPDATE payout_transactions SET") {
				t.Errorf("unexpected SQL: %s", sql)
			}
			recordedArgs = arguments
			return pgconn.NewCommandTag("UPDATE 1"), nil
		},
	}

	repo := NewPayoutRepository(mockDB)
	err := repo.UpdateStatus(context.Background(), id, status, &block, reason, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(recordedArgs) != 5 {
		t.Fatalf("expected 5 arguments in UpdateStatus Exec, got %d", len(recordedArgs))
	}
	if recordedArgs[0] != id || recordedArgs[1] != status || recordedArgs[2] != &block || recordedArgs[3] != reason || recordedArgs[4] != now {
		t.Errorf("UpdateStatus arguments mismatch: got %v", recordedArgs)
	}
}
