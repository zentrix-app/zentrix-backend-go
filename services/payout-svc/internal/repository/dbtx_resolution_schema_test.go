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
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
)

// recordingDBTX implements database.DBTX and records every call with full arguments.
type recordingDBTX struct {
	name          string
	execCalls     int
	queryCalls    int
	queryRowCalls int

	lastExecSQL     string
	lastExecArgs    []any
	lastQuerySQL    string
	lastQueryArgs   []any
	lastQueryRowSQL string
	lastQueryRowArgs []any

	execFn     func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	queryFn    func(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	queryRowFn func(ctx context.Context, sql string, args ...any) pgx.Row
}

func (r *recordingDBTX) Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
	r.execCalls++
	r.lastExecSQL = sql
	r.lastExecArgs = arguments
	if r.execFn != nil {
		return r.execFn(ctx, sql, arguments...)
	}
	return pgconn.NewCommandTag("EXEC 1"), nil
}

func (r *recordingDBTX) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	r.queryCalls++
	r.lastQuerySQL = sql
	r.lastQueryArgs = args
	if r.queryFn != nil {
		return r.queryFn(ctx, sql, args...)
	}
	return nil, nil
}

func (r *recordingDBTX) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	r.queryRowCalls++
	r.lastQueryRowSQL = sql
	r.lastQueryRowArgs = args
	if r.queryRowFn != nil {
		return r.queryRowFn(ctx, sql, args...)
	}
	return &mockRowResult{}
}

var _ database.DBTX = (*recordingDBTX)(nil)

// mockRowResult implements pgx.Row.
type mockRowResult struct {
	scanFn func(dest ...any) error
}

func (m *mockRowResult) Scan(dest ...any) error {
	if m.scanFn != nil {
		return m.scanFn(dest...)
	}
	return nil
}

// mockRowsResult implements pgx.Rows.
type mockRowsResult struct {
	rows    []func(dest ...any) error
	cursor  int
	closed  bool
	errVal  error
}

func (m *mockRowsResult) Close() {
	m.closed = true
}

func (m *mockRowsResult) Err() error {
	return m.errVal
}

func (m *mockRowsResult) CommandTag() pgconn.CommandTag {
	return pgconn.NewCommandTag("SELECT")
}

func (m *mockRowsResult) FieldDescriptions() []pgconn.FieldDescription {
	return nil
}

func (m *mockRowsResult) Next() bool {
	if m.cursor < len(m.rows) {
		m.cursor++
		return true
	}
	return false
}

func (m *mockRowsResult) Scan(dest ...any) error {
	if m.cursor > 0 && m.cursor <= len(m.rows) {
		return m.rows[m.cursor-1](dest...)
	}
	return errors.New("scan called out of range")
}

func (m *mockRowsResult) Values() ([]any, error) {
	return nil, nil
}

func (m *mockRowsResult) RawValues() [][]byte {
	return nil
}

func (m *mockRowsResult) Conn() *pgx.Conn {
	return nil
}

var _ pgx.Rows = (*mockRowsResult)(nil)

func sampleTrackedPayout() *entity.TrackedPayout {
	block := int64(123456)
	reason := "none"
	return &entity.TrackedPayout{
		WithdrawalID:   uuid.New(),
		TenantID:       uuid.New(),
		TenantUserID:   uuid.New(),
		RecipientEmail: "test@zentrix.io",
		ToAddress:      "0x1234567890abcdef1234567890abcdef12345678",
		ReceiveAmount:  decimal.RequireFromString("100.50"),
		TxHash:         "0xabcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890",
		Status:         "BROADCAST",
		BroadcastAt:    time.Now().UTC().Truncate(time.Second),
		ConfirmedBlock: &block,
		FailureReason:  &reason,
		UpdatedAt:      time.Now().UTC().Truncate(time.Second),
	}
}

// =========================================================================
// TEST SUITE 1: Fallback DBTX Executor Resolution (No Transaction in Context)
// =========================================================================

func TestResolveExecutor_Fallback_Create(t *testing.T) {
	fallbackDB := &recordingDBTX{name: "fallback"}
	repo := NewPayoutRepository(fallbackDB)
	item := sampleTrackedPayout()

	ctx := context.Background() // No transaction in context
	err := repo.Create(ctx, item)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if fallbackDB.execCalls != 1 {
		t.Fatalf("expected fallback.Exec to be called exactly once, got %d", fallbackDB.execCalls)
	}
	if fallbackDB.lastExecSQL != sqlInsertPayout {
		t.Errorf("expected SQL %q, got %q", sqlInsertPayout, fallbackDB.lastExecSQL)
	}
	if len(fallbackDB.lastExecArgs) != 12 {
		t.Fatalf("expected 12 arguments passed to Exec, got %d", len(fallbackDB.lastExecArgs))
	}
	if fallbackDB.lastExecArgs[0] != item.WithdrawalID {
		t.Errorf("arg[0] WithdrawalID mismatch: got %v, want %v", fallbackDB.lastExecArgs[0], item.WithdrawalID)
	}
	if fallbackDB.lastExecArgs[1] != item.TenantID {
		t.Errorf("arg[1] TenantID mismatch: got %v, want %v", fallbackDB.lastExecArgs[1], item.TenantID)
	}
	if fallbackDB.lastExecArgs[2] != item.TenantUserID {
		t.Errorf("arg[2] TenantUserID mismatch: got %v, want %v", fallbackDB.lastExecArgs[2], item.TenantUserID)
	}
	if fallbackDB.lastExecArgs[3] != item.RecipientEmail {
		t.Errorf("arg[3] RecipientEmail mismatch: got %v, want %v", fallbackDB.lastExecArgs[3], item.RecipientEmail)
	}
	if fallbackDB.lastExecArgs[4] != item.ToAddress {
		t.Errorf("arg[4] ToAddress mismatch: got %v, want %v", fallbackDB.lastExecArgs[4], item.ToAddress)
	}
	if !fallbackDB.lastExecArgs[5].(decimal.Decimal).Equal(item.ReceiveAmount) {
		t.Errorf("arg[5] ReceiveAmount mismatch: got %v, want %v", fallbackDB.lastExecArgs[5], item.ReceiveAmount)
	}
	if fallbackDB.lastExecArgs[6] != item.TxHash {
		t.Errorf("arg[6] TxHash mismatch: got %v, want %v", fallbackDB.lastExecArgs[6], item.TxHash)
	}
	if fallbackDB.lastExecArgs[7] != item.Status {
		t.Errorf("arg[7] Status mismatch: got %v, want %v", fallbackDB.lastExecArgs[7], item.Status)
	}
	if fallbackDB.lastExecArgs[8] != item.BroadcastAt {
		t.Errorf("arg[8] BroadcastAt mismatch: got %v, want %v", fallbackDB.lastExecArgs[8], item.BroadcastAt)
	}
	if fallbackDB.lastExecArgs[9] != item.ConfirmedBlock {
		t.Errorf("arg[9] ConfirmedBlock mismatch: got %v, want %v", fallbackDB.lastExecArgs[9], item.ConfirmedBlock)
	}
	if fallbackDB.lastExecArgs[10] != item.FailureReason {
		t.Errorf("arg[10] FailureReason mismatch: got %v, want %v", fallbackDB.lastExecArgs[10], item.FailureReason)
	}
	if fallbackDB.lastExecArgs[11] != item.UpdatedAt {
		t.Errorf("arg[11] UpdatedAt mismatch: got %v, want %v", fallbackDB.lastExecArgs[11], item.UpdatedAt)
	}
}

func TestResolveExecutor_Fallback_UpdateStatus(t *testing.T) {
	fallbackDB := &recordingDBTX{name: "fallback"}
	repo := NewPayoutRepository(fallbackDB)

	withdrawalID := uuid.New()
	status := "CONFIRMED"
	var block int64 = 777888
	reason := "success"
	now := time.Now().UTC()

	ctx := context.Background() // No transaction in context
	err := repo.UpdateStatus(ctx, withdrawalID, status, &block, &reason, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if fallbackDB.execCalls != 1 {
		t.Fatalf("expected fallback.Exec to be called exactly once, got %d", fallbackDB.execCalls)
	}
	if fallbackDB.lastExecSQL != sqlUpdatePayoutStatus {
		t.Errorf("expected SQL %q, got %q", sqlUpdatePayoutStatus, fallbackDB.lastExecSQL)
	}
	if len(fallbackDB.lastExecArgs) != 5 {
		t.Fatalf("expected 5 arguments passed to Exec, got %d", len(fallbackDB.lastExecArgs))
	}
	if fallbackDB.lastExecArgs[0] != withdrawalID {
		t.Errorf("arg[0] withdrawalID mismatch: got %v, want %v", fallbackDB.lastExecArgs[0], withdrawalID)
	}
	if fallbackDB.lastExecArgs[1] != status {
		t.Errorf("arg[1] status mismatch: got %v, want %v", fallbackDB.lastExecArgs[1], status)
	}
	if fallbackDB.lastExecArgs[2] != &block {
		t.Errorf("arg[2] confirmedBlock mismatch: got %v, want %v", fallbackDB.lastExecArgs[2], &block)
	}
	if fallbackDB.lastExecArgs[3] != &reason {
		t.Errorf("arg[3] failureReason mismatch: got %v, want %v", fallbackDB.lastExecArgs[3], &reason)
	}
	if fallbackDB.lastExecArgs[4] != now {
		t.Errorf("arg[4] updatedAt mismatch: got %v, want %v", fallbackDB.lastExecArgs[4], now)
	}
}

func TestResolveExecutor_Fallback_GetPendingBroadcast(t *testing.T) {
	item1 := sampleTrackedPayout()
	item2 := sampleTrackedPayout()

	populateScan := func(item *entity.TrackedPayout) func(dest ...any) error {
		return func(dest ...any) error {
			*(dest[0].(*uuid.UUID)) = item.WithdrawalID
			*(dest[1].(*uuid.UUID)) = item.TenantID
			*(dest[2].(*uuid.UUID)) = item.TenantUserID
			email := item.RecipientEmail
			*(dest[3].(**string)) = &email
			*(dest[4].(*string)) = item.ToAddress
			*(dest[5].(*decimal.Decimal)) = item.ReceiveAmount
			*(dest[6].(*string)) = item.TxHash
			*(dest[7].(*string)) = item.Status
			*(dest[8].(*time.Time)) = item.BroadcastAt
			*(dest[9].(**int64)) = item.ConfirmedBlock
			*(dest[10].(**string)) = item.FailureReason
			*(dest[11].(*time.Time)) = item.UpdatedAt
			return nil
		}
	}

	fallbackDB := &recordingDBTX{
		name: "fallback",
		queryFn: func(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
			return &mockRowsResult{
				rows: []func(dest ...any) error{
					populateScan(item1),
					populateScan(item2),
				},
			}, nil
		},
	}

	repo := NewPayoutRepository(fallbackDB)
	ctx := context.Background() // No transaction in context
	results, err := repo.GetPendingBroadcast(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if fallbackDB.queryCalls != 1 {
		t.Fatalf("expected fallback.Query to be called exactly once, got %d", fallbackDB.queryCalls)
	}
	if fallbackDB.lastQuerySQL != sqlSelectPendingBroadcast {
		t.Errorf("expected SQL %q, got %q", sqlSelectPendingBroadcast, fallbackDB.lastQuerySQL)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].WithdrawalID != item1.WithdrawalID {
		t.Errorf("first item mismatch: got %v, want %v", results[0].WithdrawalID, item1.WithdrawalID)
	}
	if results[1].WithdrawalID != item2.WithdrawalID {
		t.Errorf("second item mismatch: got %v, want %v", results[1].WithdrawalID, item2.WithdrawalID)
	}
}

func TestResolveExecutor_Fallback_FindByID(t *testing.T) {
	expectedItem := sampleTrackedPayout()
	fallbackDB := &recordingDBTX{
		name: "fallback",
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return &mockRowResult{
				scanFn: func(dest ...any) error {
					*(dest[0].(*uuid.UUID)) = expectedItem.WithdrawalID
					*(dest[1].(*uuid.UUID)) = expectedItem.TenantID
					*(dest[2].(*uuid.UUID)) = expectedItem.TenantUserID
					email := expectedItem.RecipientEmail
					*(dest[3].(**string)) = &email
					*(dest[4].(*string)) = expectedItem.ToAddress
					*(dest[5].(*decimal.Decimal)) = expectedItem.ReceiveAmount
					*(dest[6].(*string)) = expectedItem.TxHash
					*(dest[7].(*string)) = expectedItem.Status
					*(dest[8].(*time.Time)) = expectedItem.BroadcastAt
					*(dest[9].(**int64)) = expectedItem.ConfirmedBlock
					*(dest[10].(**string)) = expectedItem.FailureReason
					*(dest[11].(*time.Time)) = expectedItem.UpdatedAt
					return nil
				},
			}
		},
	}

	repo := NewPayoutRepository(fallbackDB)
	ctx := context.Background() // No transaction in context
	res, err := repo.FindByID(ctx, expectedItem.WithdrawalID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if fallbackDB.queryRowCalls != 1 {
		t.Fatalf("expected fallback.QueryRow called exactly once, got %d", fallbackDB.queryRowCalls)
	}
	if fallbackDB.lastQueryRowSQL != sqlSelectPayoutByID {
		t.Errorf("expected SQL %q, got %q", sqlSelectPayoutByID, fallbackDB.lastQueryRowSQL)
	}
	if len(fallbackDB.lastQueryRowArgs) != 1 || fallbackDB.lastQueryRowArgs[0] != expectedItem.WithdrawalID {
		t.Errorf("expected argument %v, got %v", expectedItem.WithdrawalID, fallbackDB.lastQueryRowArgs)
	}
	if res.WithdrawalID != expectedItem.WithdrawalID {
		t.Errorf("result ID mismatch: got %v, want %v", res.WithdrawalID, expectedItem.WithdrawalID)
	}
}

// =========================================================================
// TEST SUITE 2: Contextual DBTX Executor Resolution (database.ContextWithTx)
// =========================================================================

func TestResolveExecutor_ContextTx_Create(t *testing.T) {
	fallbackDB := &recordingDBTX{name: "fallback"}
	contextTx := &recordingDBTX{name: "contextTx"}
	repo := NewPayoutRepository(fallbackDB)
	item := sampleTrackedPayout()

	// Embed transaction in context
	ctx := database.ContextWithTx(context.Background(), contextTx)

	err := repo.Create(ctx, item)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Contextual tx MUST be invoked
	if contextTx.execCalls != 1 {
		t.Fatalf("expected contextTx.Exec to be called exactly once, got %d", contextTx.execCalls)
	}
	if contextTx.lastExecSQL != sqlInsertPayout {
		t.Errorf("expected contextTx SQL %q, got %q", sqlInsertPayout, contextTx.lastExecSQL)
	}
	if len(contextTx.lastExecArgs) != 12 {
		t.Fatalf("expected 12 args on contextTx, got %d", len(contextTx.lastExecArgs))
	}

	// Fallback DB MUST NOT be touched
	if fallbackDB.execCalls != 0 || fallbackDB.queryCalls != 0 || fallbackDB.queryRowCalls != 0 {
		t.Fatalf("CRITICAL BUG: fallback DBTX was invoked despite active transaction in context! calls=(exec:%d, query:%d, queryRow:%d)",
			fallbackDB.execCalls, fallbackDB.queryCalls, fallbackDB.queryRowCalls)
	}
}

func TestResolveExecutor_ContextTx_UpdateStatus(t *testing.T) {
	fallbackDB := &recordingDBTX{name: "fallback"}
	contextTx := &recordingDBTX{name: "contextTx"}
	repo := NewPayoutRepository(fallbackDB)

	withdrawalID := uuid.New()
	status := "FAILED"
	var block int64 = 888999
	reason := "out of gas"
	now := time.Now().UTC()

	ctx := database.ContextWithTx(context.Background(), contextTx)

	err := repo.UpdateStatus(ctx, withdrawalID, status, &block, &reason, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Contextual tx MUST be invoked
	if contextTx.execCalls != 1 {
		t.Fatalf("expected contextTx.Exec to be called exactly once, got %d", contextTx.execCalls)
	}
	if contextTx.lastExecSQL != sqlUpdatePayoutStatus {
		t.Errorf("expected contextTx SQL %q, got %q", sqlUpdatePayoutStatus, contextTx.lastExecSQL)
	}
	if len(contextTx.lastExecArgs) != 5 {
		t.Fatalf("expected 5 args on contextTx, got %d", len(contextTx.lastExecArgs))
	}

	// Fallback DB MUST NOT be touched
	if fallbackDB.execCalls != 0 {
		t.Fatalf("CRITICAL BUG: fallback DBTX was invoked during UpdateStatus despite active transaction! calls=%d", fallbackDB.execCalls)
	}
}

func TestResolveExecutor_ContextTx_GetPendingBroadcast(t *testing.T) {
	fallbackDB := &recordingDBTX{name: "fallback"}
	item := sampleTrackedPayout()

	contextTx := &recordingDBTX{
		name: "contextTx",
		queryFn: func(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
			return &mockRowsResult{
				rows: []func(dest ...any) error{
					func(dest ...any) error {
						*(dest[0].(*uuid.UUID)) = item.WithdrawalID
						*(dest[1].(*uuid.UUID)) = item.TenantID
						*(dest[2].(*uuid.UUID)) = item.TenantUserID
						email := item.RecipientEmail
						*(dest[3].(**string)) = &email
						*(dest[4].(*string)) = item.ToAddress
						*(dest[5].(*decimal.Decimal)) = item.ReceiveAmount
						*(dest[6].(*string)) = item.TxHash
						*(dest[7].(*string)) = item.Status
						*(dest[8].(*time.Time)) = item.BroadcastAt
						*(dest[9].(**int64)) = item.ConfirmedBlock
						*(dest[10].(**string)) = item.FailureReason
						*(dest[11].(*time.Time)) = item.UpdatedAt
						return nil
					},
				},
			}, nil
		},
	}

	repo := NewPayoutRepository(fallbackDB)
	ctx := database.ContextWithTx(context.Background(), contextTx)

	results, err := repo.GetPendingBroadcast(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Contextual tx MUST be invoked
	if contextTx.queryCalls != 1 {
		t.Fatalf("expected contextTx.Query to be called exactly once, got %d", contextTx.queryCalls)
	}
	if contextTx.lastQuerySQL != sqlSelectPendingBroadcast {
		t.Errorf("expected SQL %q, got %q", sqlSelectPendingBroadcast, contextTx.lastQuerySQL)
	}
	if len(results) != 1 || results[0].WithdrawalID != item.WithdrawalID {
		t.Fatalf("expected result %v, got %v", item.WithdrawalID, results)
	}

	// Fallback DB MUST NOT be touched
	if fallbackDB.queryCalls != 0 {
		t.Fatalf("CRITICAL BUG: fallback DBTX was invoked during GetPendingBroadcast despite active transaction! calls=%d", fallbackDB.queryCalls)
	}
}

func TestResolveExecutor_ContextTx_FindByID(t *testing.T) {
	fallbackDB := &recordingDBTX{name: "fallback"}
	expectedItem := sampleTrackedPayout()

	contextTx := &recordingDBTX{
		name: "contextTx",
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return &mockRowResult{
				scanFn: func(dest ...any) error {
					*(dest[0].(*uuid.UUID)) = expectedItem.WithdrawalID
					*(dest[1].(*uuid.UUID)) = expectedItem.TenantID
					*(dest[2].(*uuid.UUID)) = expectedItem.TenantUserID
					email := expectedItem.RecipientEmail
					*(dest[3].(**string)) = &email
					*(dest[4].(*string)) = expectedItem.ToAddress
					*(dest[5].(*decimal.Decimal)) = expectedItem.ReceiveAmount
					*(dest[6].(*string)) = expectedItem.TxHash
					*(dest[7].(*string)) = expectedItem.Status
					*(dest[8].(*time.Time)) = expectedItem.BroadcastAt
					*(dest[9].(**int64)) = expectedItem.ConfirmedBlock
					*(dest[10].(**string)) = expectedItem.FailureReason
					*(dest[11].(*time.Time)) = expectedItem.UpdatedAt
					return nil
				},
			}
		},
	}

	repo := NewPayoutRepository(fallbackDB)
	ctx := database.ContextWithTx(context.Background(), contextTx)

	res, err := repo.FindByID(ctx, expectedItem.WithdrawalID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if contextTx.queryRowCalls != 1 {
		t.Fatalf("expected contextTx.QueryRow called exactly once, got %d", contextTx.queryRowCalls)
	}
	if contextTx.lastQueryRowSQL != sqlSelectPayoutByID {
		t.Errorf("expected SQL %q, got %q", sqlSelectPayoutByID, contextTx.lastQueryRowSQL)
	}
	if res.WithdrawalID != expectedItem.WithdrawalID {
		t.Errorf("result ID mismatch: got %v, want %v", res.WithdrawalID, expectedItem.WithdrawalID)
	}

	// Fallback DB MUST NOT be touched
	if fallbackDB.queryRowCalls != 0 {
		t.Fatalf("CRITICAL BUG: fallback DBTX was invoked during FindByID despite active transaction! calls=%d", fallbackDB.queryRowCalls)
	}
}

func TestResolveExecutor_ContextTx_NilFallbackSafety(t *testing.T) {
	// If repository was instantiated with nil fallback (or transactor only),
	// but context carries a valid transaction, all repository methods must execute safely on tx without panic.
	contextTx := &recordingDBTX{
		name: "contextTx",
		queryFn: func(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
			return &mockRowsResult{}, nil
		},
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return &mockRowResult{
				scanFn: func(dest ...any) error {
					return pgx.ErrNoRows
				},
			}
		},
	}

	repo := NewPayoutRepository(nil) // Nil fallback!
	ctx := database.ContextWithTx(context.Background(), contextTx)

	item := sampleTrackedPayout()
	if err := repo.Create(ctx, item); err != nil {
		t.Errorf("Create failed with nil fallback: %v", err)
	}
	if err := repo.UpdateStatus(ctx, item.WithdrawalID, "CONFIRMED", nil, nil, time.Now()); err != nil {
		t.Errorf("UpdateStatus failed with nil fallback: %v", err)
	}
	if _, err := repo.GetPendingBroadcast(ctx); err != nil {
		t.Errorf("GetPendingBroadcast failed with nil fallback: %v", err)
	}
	if _, err := repo.FindByID(ctx, item.WithdrawalID); !errors.Is(err, ErrPayoutNotFound) {
		t.Errorf("FindByID failed with nil fallback: expected ErrPayoutNotFound, got %v", err)
	}

	if contextTx.execCalls != 2 || contextTx.queryCalls != 1 || contextTx.queryRowCalls != 1 {
		t.Errorf("expected calls on contextTx: (exec: 2, query: 1, queryRow: 1), got (exec: %d, query: %d, queryRow: %d)",
			contextTx.execCalls, contextTx.queryCalls, contextTx.queryRowCalls)
	}
}

func TestResolveExecutor_ErrorPropagation(t *testing.T) {
	expectedErr := errors.New("database connection broken")

	errDB := &recordingDBTX{
		execFn: func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag(""), expectedErr
		},
		queryFn: func(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
			return nil, expectedErr
		},
	}

	repo := NewPayoutRepository(errDB)
	ctx := context.Background()

	// 1. Create error propagation
	if err := repo.Create(ctx, sampleTrackedPayout()); !errors.Is(err, expectedErr) {
		t.Errorf("Create error propagation mismatch: got %v, want %v", err, expectedErr)
	}

	// 2. UpdateStatus error propagation
	if err := repo.UpdateStatus(ctx, uuid.New(), "FAILED", nil, nil, time.Now()); !errors.Is(err, expectedErr) {
		t.Errorf("UpdateStatus error propagation mismatch: got %v, want %v", err, expectedErr)
	}

	// 3. GetPendingBroadcast error propagation
	if _, err := repo.GetPendingBroadcast(ctx); !errors.Is(err, expectedErr) {
		t.Errorf("GetPendingBroadcast error propagation mismatch: got %v, want %v", err, expectedErr)
	}
}

// =========================================================================
// TEST SUITE 3: SQL Constants Syntax & PostgreSQL Schema Verification
// =========================================================================

func TestSQLConstants_SyntaxAndSchemaAlignment(t *testing.T) {
	// 1. Locate and parse migrations/000001_init.up.sql
	// Find repo root from current package directory
	candidates := []string{
		"../../../../migrations/000001_init.up.sql",
		"../../../migrations/000001_init.up.sql",
		"../../migrations/000001_init.up.sql",
		"/home/dev/orca/workspaces/zentrix-backend-go/dev/migrations/000001_init.up.sql",
	}

	var schemaContent []byte
	var foundPath string
	for _, path := range candidates {
		data, err := os.ReadFile(path)
		if err == nil {
			schemaContent = data
			foundPath = path
			break
		}
	}

	if len(schemaContent) == 0 {
		t.Fatalf("could not locate migrations/000001_init.up.sql in candidates: %v", candidates)
	}
	t.Logf("Found migration schema at: %s", foundPath)

	schemaStr := string(schemaContent)

	// Verify table payout_transactions definition exists in migration
	if !strings.Contains(schemaStr, "CREATE TABLE IF NOT EXISTS payout_transactions") {
		t.Fatal("schema does not contain table payout_transactions definition")
	}

	// Expected columns and types according to migrations/000001_init.up.sql
	expectedColumns := []string{
		"withdrawal_id",
		"tenant_id",
		"tenant_user_id",
		"recipient_email",
		"to_address",
		"receive_amount",
		"tx_hash",
		"status",
		"broadcast_at",
		"confirmed_block",
		"failure_reason",
		"updated_at",
	}

	for _, col := range expectedColumns {
		if !strings.Contains(schemaStr, col) {
			t.Errorf("schema definition missing column: %s", col)
		}
	}

	// ---------------------------------------------------------
	// Verification of sqlInsertPayout
	// ---------------------------------------------------------
	t.Run("sqlInsertPayout", func(t *testing.T) {
		q := strings.TrimSpace(sqlInsertPayout)

		// 1. Must target payout_transactions
		if !strings.HasPrefix(q, "INSERT INTO payout_transactions") {
			t.Errorf("expected INSERT INTO payout_transactions, got %s", q[:35])
		}

		// 2. Must contain all 12 columns in exact column list
		colRegex := regexp.MustCompile(`INSERT INTO payout_transactions\s*\(([^)]+)\)`)
		matches := colRegex.FindStringSubmatch(q)
		if len(matches) < 2 {
			t.Fatalf("failed to parse column list from sqlInsertPayout: %s", q)
		}

		colsRaw := strings.Split(matches[1], ",")
		var cols []string
		for _, c := range colsRaw {
			trimmed := strings.TrimSpace(c)
			if trimmed != "" {
				cols = append(cols, trimmed)
			}
		}

		if len(cols) != 12 {
			t.Fatalf("sqlInsertPayout column count mismatch: got %d, want 12 (%v)", len(cols), cols)
		}
		for i, expected := range expectedColumns {
			if cols[i] != expected {
				t.Errorf("column %d mismatch: got %s, want %s", i, cols[i], expected)
			}
		}

		// 3. Must have exactly 12 values placeholders: $1..$12
		valsRegex := regexp.MustCompile(`VALUES\s*\(([^)]+)\)`)
		valMatches := valsRegex.FindStringSubmatch(q)
		if len(valMatches) < 2 {
			t.Fatalf("failed to parse VALUES clause from sqlInsertPayout: %s", q)
		}
		valPlaceholders := strings.Split(valMatches[1], ",")
		if len(valPlaceholders) != 12 {
			t.Fatalf("sqlInsertPayout placeholder count mismatch: got %d, want 12", len(valPlaceholders))
		}
		for i := 1; i <= 12; i++ {
			expectedPh := fmt.Sprintf("$%d", i)
			actualPh := strings.TrimSpace(valPlaceholders[i-1])
			if actualPh != expectedPh {
				t.Errorf("placeholder %d mismatch: got %s, want %s", i, actualPh, expectedPh)
			}
		}

		// 4. Must specify ON CONFLICT (withdrawal_id) DO UPDATE SET
		if !strings.Contains(q, "ON CONFLICT (withdrawal_id) DO UPDATE SET") {
			t.Errorf("sqlInsertPayout missing ON CONFLICT (withdrawal_id) DO UPDATE SET")
		}

		// 5. DO UPDATE SET must update valid columns with EXCLUDED prefix
		requiredUpdates := []string{
			"tx_hash = EXCLUDED.tx_hash",
			"status = EXCLUDED.status",
			"broadcast_at = EXCLUDED.broadcast_at",
			"updated_at = EXCLUDED.updated_at",
		}
		for _, ru := range requiredUpdates {
			if !strings.Contains(q, ru) {
				t.Errorf("sqlInsertPayout missing DO UPDATE clause: %s", ru)
			}
		}
	})

	// ---------------------------------------------------------
	// Verification of sqlUpdatePayoutStatus
	// ---------------------------------------------------------
	t.Run("sqlUpdatePayoutStatus", func(t *testing.T) {
		q := strings.TrimSpace(sqlUpdatePayoutStatus)

		// 1. Target table
		if !strings.HasPrefix(q, "UPDATE payout_transactions SET") {
			t.Errorf("expected UPDATE payout_transactions SET, got %s", q[:30])
		}

		// 2. WHERE clause with $1 (withdrawal_id)
		if !strings.Contains(q, "WHERE withdrawal_id = $1") {
			t.Errorf("sqlUpdatePayoutStatus missing WHERE withdrawal_id = $1")
		}

		// 3. SET clause placeholders $2, $3, $4, $5
		expectedClauses := []string{
			"status = $2",
			"confirmed_block = COALESCE($3, confirmed_block)",
			"failure_reason = COALESCE($4, failure_reason)",
			"updated_at = $5",
		}
		for _, ec := range expectedClauses {
			if !strings.Contains(q, ec) {
				t.Errorf("sqlUpdatePayoutStatus missing expected assignment: %s", ec)
			}
		}
	})

	// ---------------------------------------------------------
	// Verification of sqlSelectPendingBroadcast
	// ---------------------------------------------------------
	t.Run("sqlSelectPendingBroadcast", func(t *testing.T) {
		q := strings.TrimSpace(sqlSelectPendingBroadcast)

		if !strings.HasPrefix(q, "SELECT") {
			t.Errorf("expected SELECT query, got %s", q[:10])
		}
		if !strings.Contains(q, "FROM payout_transactions") {
			t.Errorf("missing FROM payout_transactions")
		}
		if !strings.Contains(q, "WHERE status = 'BROADCAST'") {
			t.Errorf("missing WHERE status = 'BROADCAST'")
		}
		if !strings.Contains(q, "ORDER BY broadcast_at ASC") {
			t.Errorf("missing ORDER BY broadcast_at ASC")
		}

		// Check selected columns match expected 12 columns
		for _, col := range expectedColumns {
			if !strings.Contains(q, col) {
				t.Errorf("sqlSelectPendingBroadcast missing selected column %s", col)
			}
		}
	})

	// ---------------------------------------------------------
	// Verification of sqlSelectPayoutByID
	// ---------------------------------------------------------
	t.Run("sqlSelectPayoutByID", func(t *testing.T) {
		q := strings.TrimSpace(sqlSelectPayoutByID)

		if !strings.HasPrefix(q, "SELECT") {
			t.Errorf("expected SELECT query, got %s", q[:10])
		}
		if !strings.Contains(q, "FROM payout_transactions") {
			t.Errorf("missing FROM payout_transactions")
		}
		if !strings.Contains(q, "WHERE withdrawal_id = $1") {
			t.Errorf("missing WHERE withdrawal_id = $1")
		}
		if !strings.Contains(q, "LIMIT 1") {
			t.Errorf("missing LIMIT 1")
		}

		// Check selected columns match expected 12 columns
		for _, col := range expectedColumns {
			if !strings.Contains(q, col) {
				t.Errorf("sqlSelectPayoutByID missing selected column %s", col)
			}
		}
	})
}
