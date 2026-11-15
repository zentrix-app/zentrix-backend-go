package database

import (
	"context"
	"errors"
	"net/url"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
)

func TestDSN_EscapesCredentials(t *testing.T) {
	cfg := DatabaseConfig{Host: "db", Port: "5432", User: "admin", Password: "p@ss w'rd=1", DBName: "auth-service", SSLMode: "require"}
	u, err := url.Parse(cfg.DSN())
	if err != nil {
		t.Fatal(err)
	}
	pw, _ := u.User.Password()
	if pw != cfg.Password || u.User.Username() != "admin" || u.Host != "db:5432" || u.Path != "/auth-service" || u.Query().Get("sslmode") != "require" {
		t.Fatalf("round trip mismatch: %s", cfg.DSN())
	}
}

func TestLoadMigrations_RejectsMisnamedUpFile(t *testing.T) {
	files := fstest.MapFS{
		"sql/000001_init.up.sql":   {Data: []byte("SELECT 1;")},
		"sql/000001_init.down.sql": {Data: []byte("SELECT 1;")},
		"sql/2_add_index.sql":      {Data: []byte("SELECT 1;")},
	}
	if _, err := LoadMigrations(files, "sql"); err == nil {
		t.Fatal("expected error for misnamed migration")
	}

	delete(files, "sql/2_add_index.sql")
	items, err := LoadMigrations(files, "sql")
	if err != nil || len(items) != 1 || items[0].Version != 1 {
		t.Fatalf("items=%+v err=%v", items, err)
	}
}

func TestPublishInOrder_DefersSameKeyAfterFailure(t *testing.T) {
	items := []*OutboxMessage{
		{Topic: "w", Key: "A", Payload: []byte("1")},
		{Topic: "w", Key: "B", Payload: []byte("2")},
		{Topic: "w", Key: "A", Payload: []byte("3")},
		{Topic: "w", Key: "B", Payload: []byte("4")},
	}
	var published []string
	out := publishInOrder(context.Background(), items, func(ctx context.Context, m *OutboxMessage) error {
		if string(m.Payload) == "1" {
			return errors.New("kafka down")
		}
		published = append(published, string(m.Payload))
		return nil
	})

	if len(published) != 2 || published[0] != "2" || published[1] != "4" {
		t.Fatalf("published = %v, want [2 4]", published)
	}
	if out[0].err == nil || !out[2].deferred || out[1].err != nil || out[3].deferred {
		t.Fatalf("unexpected outcomes: %+v", out)
	}
}

func TestOutboxWorker_StopIsIdempotent(t *testing.T) {
	w := NewOutboxWorker("svc", nil, nil, nil, nil, time.Millisecond)
	w.Stop() // before Start: must not block or panic
	w.Start(context.Background())
	w.Stop()
	w.Stop()
}

func TestOutboxWorker_WithBatchSize(t *testing.T) {
	w := NewOutboxWorker("svc", nil, nil, nil, nil, time.Millisecond).WithBatchSize(100)
	if w.batchSize != 100 {
		t.Fatalf("batchSize = %d, want 100", w.batchSize)
	}
	w.WithBatchSize(0) // non-positive values ignored
	if w.batchSize != 100 {
		t.Fatalf("batchSize = %d, want 100 after 0", w.batchSize)
	}
}

type mockDBTX struct {
	execFn func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

func (m *mockDBTX) Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
	if m.execFn != nil {
		return m.execFn(ctx, sql, arguments...)
	}
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}

func (m *mockDBTX) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return nil, errors.New("not implemented")
}

func (m *mockDBTX) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return nil
}

func TestOutboxRepository_SaveWithMock(t *testing.T) {
	var capturedSQL string
	var capturedArgs []any
	mock := &mockDBTX{
		execFn: func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
			capturedSQL = sql
			capturedArgs = arguments
			return pgconn.NewCommandTag("INSERT 0 1"), nil
		},
	}

	repo := NewOutboxRepository(nil)
	msg := &OutboxMessage{
		Service: contracts.ServiceWallet,
		Topic:   "wallet.events",
		Key:     "user-123",
		Payload: []byte(`{"event":"test"}`),
	}

	err := repo.Save(context.Background(), mock, msg)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if msg.ID == uuid.Nil {
		t.Fatal("expected UUID to be generated")
	}
	if msg.Status != OutboxStatusPending {
		t.Fatalf("expected status PENDING, got %s", msg.Status)
	}
	if capturedSQL == "" || len(capturedArgs) != 10 {
		t.Fatalf("expected query executed with 10 arguments, got %d", len(capturedArgs))
	}
}

func TestOutboxRepository_SaveBatch(t *testing.T) {
	var execCount int
	mock := &mockDBTX{
		execFn: func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
			execCount++
			return pgconn.NewCommandTag("INSERT 0 1"), nil
		},
	}

	repo := NewOutboxRepository(nil)
	msgs := []*OutboxMessage{
		{Service: "svc", Topic: "t", Key: "k1", Payload: []byte("1")},
		{Service: "svc", Topic: "t", Key: "k2", Payload: []byte("2")},
	}

	err := repo.SaveBatch(context.Background(), mock, msgs)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if execCount != 2 {
		t.Fatalf("expected 2 executions, got %d", execCount)
	}
	for i, m := range msgs {
		if m.ID == uuid.Nil {
			t.Fatalf("expected ID for msg %d", i)
		}
		if m.Status != OutboxStatusPending {
			t.Fatalf("expected PENDING for msg %d", i)
		}
	}

	// Empty batch should do nothing
	if err := repo.SaveBatch(context.Background(), mock, nil); err != nil {
		t.Fatalf("expected nil for empty batch, got %v", err)
	}
}

func TestOutboxRepository_SaveNilExecutor(t *testing.T) {
	repo := NewOutboxRepository(nil)
	msg := &OutboxMessage{}
	err := repo.Save(context.Background(), nil, msg)
	if err == nil {
		t.Fatal("expected error with nil pool and nil tx")
	}
}

func TestOutboxRepository_NilPoolMethods(t *testing.T) {
	repo := NewOutboxRepository(nil)
	_, err := repo.PublishPending(context.Background(), "svc", 10, nil)
	if err == nil {
		t.Fatal("expected error from PublishPending on nil pool")
	}

	_, _, err = repo.GetOutboxStats(context.Background(), "svc")
	if err == nil {
		t.Fatal("expected error from GetOutboxStats on nil pool")
	}
}

func TestRunMigrationsFSPool_NilPool(t *testing.T) {
	err := RunMigrationsFSPool(context.Background(), nil, fstest.MapFS{}, "sql", 123)
	if err == nil {
		t.Fatal("expected error for nil pool")
	}
}

func TestCloseDatabase_NilPool(t *testing.T) {
	if err := CloseDatabase(nil); err != nil {
		t.Fatalf("unexpected error closing nil pool: %v", err)
	}
}

type mockTx struct {
	commitCalled   bool
	rollbackCalled bool
	commitErr      error
	rollbackErr    error
}

func (m *mockTx) Begin(ctx context.Context) (pgx.Tx, error) {
	return nil, errors.New("not implemented")
}

func (m *mockTx) Commit(ctx context.Context) error {
	m.commitCalled = true
	return m.commitErr
}

func (m *mockTx) Rollback(ctx context.Context) error {
	m.rollbackCalled = true
	return m.rollbackErr
}

func (m *mockTx) CopyFrom(ctx context.Context, tableName pgx.Identifier, columnNames []string, rowSrc pgx.CopyFromSource) (int64, error) {
	return 0, nil
}

func (m *mockTx) SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults {
	return nil
}

func (m *mockTx) LargeObjects() pgx.LargeObjects {
	return pgx.LargeObjects{}
}

func (m *mockTx) Prepare(ctx context.Context, name, sql string) (*pgconn.StatementDescription, error) {
	return nil, nil
}

func (m *mockTx) Exec(ctx context.Context, sql string, arguments ...any) (commandTag pgconn.CommandTag, err error) {
	return pgconn.NewCommandTag(""), nil
}

func (m *mockTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return nil, nil
}

func (m *mockTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return nil
}

func (m *mockTx) Conn() *pgx.Conn {
	return nil
}

type mockTransactor struct {
	tx       *mockTx
	beginErr error
}

func (m *mockTransactor) BeginTx(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
	if m.beginErr != nil {
		return nil, m.beginErr
	}
	return m.tx, nil
}

func TestRunInTx_Success(t *testing.T) {
	tx := &mockTx{}
	db := &mockTransactor{tx: tx}

	err := RunInTx(context.Background(), db, func(tx pgx.Tx) error {
		return nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !tx.commitCalled {
		t.Fatal("expected commit to be called")
	}
	if tx.rollbackCalled {
		t.Fatal("expected rollback not to be called on success")
	}
}

func TestRunInTx_ErrorRollback(t *testing.T) {
	tx := &mockTx{}
	db := &mockTransactor{tx: tx}
	expectedErr := errors.New("business failed")

	err := RunInTx(context.Background(), db, func(tx pgx.Tx) error {
		return expectedErr
	})
	if !errors.Is(err, expectedErr) {
		t.Fatalf("expected error %v, got %v", expectedErr, err)
	}
	if tx.commitCalled {
		t.Fatal("commit must not be called on error")
	}
	if !tx.rollbackCalled {
		t.Fatal("expected rollback to be called on error")
	}
}

func TestRunInTx_PanicRollback(t *testing.T) {
	tx := &mockTx{}
	db := &mockTransactor{tx: tx}

	defer func() {
		p := recover()
		if p == nil {
			t.Fatal("expected panic to be rethrown")
		}
		if !tx.rollbackCalled {
			t.Fatal("expected rollback to be called on panic")
		}
		if tx.commitCalled {
			t.Fatal("commit must not be called on panic")
		}
	}()

	_ = RunInTx(context.Background(), db, func(tx pgx.Tx) error {
		panic("database crash")
	})
}

func TestRunInTx_NilTransactor(t *testing.T) {
	err := RunInTx(context.Background(), nil, func(tx pgx.Tx) error {
		return nil
	})
	if err == nil {
		t.Fatal("expected error with nil transactor")
	}
}

func TestResolveExecutor_Priorities(t *testing.T) {
	fallback := &mockDBTX{}
	ctxTx := &mockDBTX{}
	explicitTx := &mockDBTX{}

	// 1. Explicit has highest priority
	ctx := ContextWithTx(context.Background(), ctxTx)
	exec := ResolveExecutor(ctx, fallback, explicitTx)
	if exec != explicitTx {
		t.Fatal("expected explicitTx to have highest priority")
	}

	// 2. Context has second priority
	exec = ResolveExecutor(ctx, fallback, nil)
	if exec != ctxTx {
		t.Fatal("expected ctxTx from context")
	}

	// 3. Fallback when context has no tx
	exec = ResolveExecutor(context.Background(), fallback, nil)
	if exec != fallback {
		t.Fatal("expected fallback executor")
	}

	// 4. TxFromContext nil checks
	if TxFromContext(nil) != nil {
		t.Fatal("expected nil from nil context")
	}
	if TxFromContext(context.Background()) != nil {
		t.Fatal("expected nil from empty context")
	}
}

func TestOutboxRepository_SaveWithContextTx(t *testing.T) {
	executed := false
	mock := &mockDBTX{
		execFn: func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
			executed = true
			return pgconn.NewCommandTag("INSERT 0 1"), nil
		},
	}

	ctx := ContextWithTx(context.Background(), mock)
	repo := NewOutboxRepository(nil)
	msg := &OutboxMessage{
		Service: contracts.ServiceWallet,
		Topic:   "wallet.events",
		Key:     "tx-1",
		Payload: []byte(`{"event":"deposit"}`),
	}

	err := repo.Save(ctx, nil, msg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !executed {
		t.Fatal("expected query to be executed through context tx")
	}
}

func TestPgErrors_Helpers(t *testing.T) {
	if !IsNotFound(pgx.ErrNoRows) {
		t.Fatal("expected IsNotFound to be true for pgx.ErrNoRows")
	}
	if IsNotFound(errors.New("other")) {
		t.Fatal("expected IsNotFound to be false for other errors")
	}

	uniqueErr := &pgconn.PgError{Code: CodeUniqueViolation}
	if !IsUniqueViolation(uniqueErr) {
		t.Fatal("expected IsUniqueViolation to be true")
	}

	fkErr := &pgconn.PgError{Code: CodeForeignKeyViolation}
	if !IsForeignKeyViolation(fkErr) {
		t.Fatal("expected IsForeignKeyViolation to be true")
	}

	notNullErr := &pgconn.PgError{Code: CodeNotNullViolation}
	if !IsNotNullViolation(notNullErr) {
		t.Fatal("expected IsNotNullViolation to be true")
	}

	checkErr := &pgconn.PgError{Code: CodeCheckViolation}
	if !IsCheckViolation(checkErr) {
		t.Fatal("expected IsCheckViolation to be true")
	}

	deadlockErr := &pgconn.PgError{Code: CodeDeadlockDetected}
	if !IsDeadlock(deadlockErr) {
		t.Fatal("expected IsDeadlock to be true")
	}
	if !IsRetryable(deadlockErr) {
		t.Fatal("expected deadlock to be retryable")
	}

	serialErr := &pgconn.PgError{Code: CodeSerializationFailure}
	if !IsSerializationFailure(serialErr) {
		t.Fatal("expected IsSerializationFailure to be true")
	}
	if !IsRetryable(serialErr) {
		t.Fatal("expected serialization failure to be retryable")
	}

	if PgErrorCode(uniqueErr) != CodeUniqueViolation {
		t.Fatalf("expected code %s, got %s", CodeUniqueViolation, PgErrorCode(uniqueErr))
	}
	if PgErrorCode(errors.New("not pg")) != "" {
		t.Fatal("expected empty string for non-pg error")
	}
}

func TestSlowQueryTracer(t *testing.T) {
	tracer := NewSlowQueryTracer(nil, 50*time.Millisecond)
	ctx := tracer.TraceQueryStart(context.Background(), nil, pgx.TraceQueryStartData{
		SQL: "SELECT 1",
	})
	if ctx == nil {
		t.Fatal("expected non-nil context")
	}

	// Fast query: should not panic
	tracer.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{
		CommandTag: pgconn.NewCommandTag("SELECT 1"),
	})

	// Query with error: should not panic
	tracer.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{
		Err: errors.New("connection reset"),
	})
}

func TestPingAndPoolStats(t *testing.T) {
	if err := Ping(context.Background(), nil); err == nil {
		t.Fatal("expected error from Ping on nil pool")
	}

	stats := PoolStats(nil)
	if stats.TotalConns != 0 || stats.MaxConns != 0 {
		t.Fatalf("expected empty stats for nil pool, got %+v", stats)
	}
}

func TestWithinTransaction_Success(t *testing.T) {
	tx := &mockTx{}
	db := &mockTransactor{tx: tx}

	err := WithinTransaction(context.Background(), db, func(txCtx context.Context) error {
		// Inside callback, tx should be present in txCtx
		ctxTx := TxFromContext(txCtx)
		if ctxTx == nil {
			t.Fatal("expected tx in context")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !tx.commitCalled {
		t.Fatal("expected commit to be called")
	}
	if tx.rollbackCalled {
		t.Fatal("expected rollback not to be called")
	}
}

func TestWithinTransaction_Nested(t *testing.T) {
	tx := &mockTx{}
	beginCount := 0
	db := &mockTransactor{
		tx: tx,
	}

	// Wrap db to count BeginTx calls
	customTransactor := &countingTransactor{
		Transactor: db,
		onBegin: func() {
			beginCount++
		},
	}

	err := WithinTransaction(context.Background(), customTransactor, func(txCtx context.Context) error {
		// Nested invocation
		return WithinTransaction(txCtx, customTransactor, func(nestedCtx context.Context) error {
			ctxTx := TxFromContext(nestedCtx)
			if ctxTx == nil {
				t.Fatal("expected tx in nested context")
			}
			return nil
		})
	})

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if beginCount != 1 {
		t.Fatalf("expected exactly 1 BeginTx call for nested transactions, got %d", beginCount)
	}
	if !tx.commitCalled {
		t.Fatal("expected commit to be called")
	}
}

type countingTransactor struct {
	Transactor
	onBegin func()
}

func (c *countingTransactor) BeginTx(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
	if c.onBegin != nil {
		c.onBegin()
	}
	return c.Transactor.BeginTx(ctx, txOptions)
}

func TestWithinTransaction_ErrorRollback(t *testing.T) {
	tx := &mockTx{}
	db := &mockTransactor{tx: tx}
	expectedErr := errors.New("wallet failure")

	err := WithinTransaction(context.Background(), db, func(txCtx context.Context) error {
		return expectedErr
	})
	if !errors.Is(err, expectedErr) {
		t.Fatalf("expected error %v, got %v", expectedErr, err)
	}
	if !tx.rollbackCalled {
		t.Fatal("expected rollback to be called on error")
	}
	if tx.commitCalled {
		t.Fatal("commit must not be called on error")
	}
}
