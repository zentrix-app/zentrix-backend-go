package testutil_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/testutil"
)

// ============================================================================
// 1. Function Pointer Overrides Challenge Test
// ============================================================================

func TestChallenge_AllFunctionPointerOverrides(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	testID := uuid.New()
	now := time.Now().UTC()

	t.Run("MockTransactionManager_WithinTransactionFn", func(t *testing.T) {
		tm := testutil.NewMockTransactionManager()
		called := false
		tm.WithinTransactionFn = func(ctx context.Context, fn func(context.Context) error) error {
			called = true
			return fn(ctx)
		}
		err := tm.WithinTransaction(ctx, func(context.Context) error { return nil })
		if err != nil || !called {
			t.Fatalf("WithinTransactionFn override failed: called=%v err=%v", called, err)
		}
	})

	t.Run("MockTradingAccountRepository_Hooks", func(t *testing.T) {
		repo := testutil.NewMockTradingAccountRepository()

		// 1. FindAccountFn
		repo.FindAccountFn = func(ctx context.Context, tid uuid.UUID, num string) (*entity.TradingAccount, error) {
			return &entity.TradingAccount{AccountNumber: "OVERRIDE_FIND"}, nil
		}
		acc, err := repo.FindAccount(ctx, tenantID, "any")
		if err != nil || acc.AccountNumber != "OVERRIDE_FIND" {
			t.Fatalf("FindAccountFn override failed: got %v", acc)
		}

		// 2. FindAccountForUpdateFn
		repo.FindAccountForUpdateFn = func(ctx context.Context, tid uuid.UUID, num string) (*entity.TradingAccount, error) {
			return &entity.TradingAccount{AccountNumber: "OVERRIDE_LOCK"}, nil
		}
		locked, err := repo.FindAccountForUpdate(ctx, tenantID, "any")
		if err != nil || locked.AccountNumber != "OVERRIDE_LOCK" {
			t.Fatalf("FindAccountForUpdateFn override failed: got %v", locked)
		}

		// 3. FindByIDFn
		repo.FindByIDFn = func(ctx context.Context, id uuid.UUID) (*entity.TradingAccount, error) {
			return &entity.TradingAccount{ID: id, AccountNumber: "OVERRIDE_ID"}, nil
		}
		byID, err := repo.FindByID(ctx, testID)
		if err != nil || byID.AccountNumber != "OVERRIDE_ID" {
			t.Fatalf("FindByIDFn override failed: got %v", byID)
		}

		// 4. CreateAccountIfAbsentFn
		repo.CreateAccountIfAbsentFn = func(ctx context.Context, acc *entity.TradingAccount) (*entity.TradingAccount, error) {
			return &entity.TradingAccount{AccountNumber: "OVERRIDE_CREATE"}, nil
		}
		created, err := repo.CreateAccountIfAbsent(ctx, &entity.TradingAccount{AccountNumber: "test"})
		if err != nil || created.AccountNumber != "OVERRIDE_CREATE" {
			t.Fatalf("CreateAccountIfAbsentFn override failed: got %v", created)
		}

		// 5. SaveAccountFn
		saveCalled := false
		repo.SaveAccountFn = func(ctx context.Context, acc *entity.TradingAccount) error {
			saveCalled = true
			return nil
		}
		if err := repo.SaveAccount(ctx, &entity.TradingAccount{}); err != nil || !saveCalled {
			t.Fatalf("SaveAccountFn override failed: called=%v err=%v", saveCalled, err)
		}

		// 6. SaveAccountAtomicFn
		atomicCalled := false
		repo.SaveAccountFn = nil // reset to test atomic delegation
		repo.SaveAccountAtomicFn = func(ctx context.Context, acc *entity.TradingAccount) error {
			atomicCalled = true
			return nil
		}
		if err := repo.SaveAccount(ctx, &entity.TradingAccount{}); err != nil || !atomicCalled {
			t.Fatalf("SaveAccountAtomicFn override via SaveAccount failed: called=%v err=%v", atomicCalled, err)
		}
		atomicDirectCalled := false
		repo.SaveAccountAtomicFn = func(ctx context.Context, acc *entity.TradingAccount) error {
			atomicDirectCalled = true
			return nil
		}
		if err := repo.SaveAccountAtomic(ctx, &entity.TradingAccount{}); err != nil || !atomicDirectCalled {
			t.Fatalf("SaveAccountAtomicFn direct override failed: called=%v err=%v", atomicDirectCalled, err)
		}
	})

	t.Run("MockBrokerClientRepository_Hooks", func(t *testing.T) {
		repo := testutil.NewMockBrokerClientRepository()

		// 1. UpsertClientFn
		upsertCalled := false
		repo.UpsertClientFn = func(ctx context.Context, tid uuid.UUID, c entity.ClientUpsert, rep time.Time) error {
			upsertCalled = true
			return nil
		}
		if err := repo.UpsertClient(ctx, tenantID, entity.ClientUpsert{ClientID: "c1"}, now); err != nil || !upsertCalled {
			t.Fatalf("UpsertClientFn override failed: called=%v err=%v", upsertCalled, err)
		}

		// 2. FindByClientIDFn
		repo.FindByClientIDFn = func(ctx context.Context, tid uuid.UUID, cid string) (*entity.BrokerClient, error) {
			return &entity.BrokerClient{ExternalClientID: "OVERRIDE_CID"}, nil
		}
		c, err := repo.FindByClientID(ctx, tenantID, "c1")
		if err != nil || c.ExternalClientID != "OVERRIDE_CID" {
			t.Fatalf("FindByClientIDFn override failed: got %v", c)
		}

		// 3. FindByClientIDForUpdateFn
		repo.FindByClientIDForUpdateFn = func(ctx context.Context, tid uuid.UUID, cid string) (*entity.BrokerClient, error) {
			return &entity.BrokerClient{ExternalClientID: "OVERRIDE_LOCK_CID"}, nil
		}
		lockedC, err := repo.FindByClientIDForUpdate(ctx, tenantID, "c1")
		if err != nil || lockedC.ExternalClientID != "OVERRIDE_LOCK_CID" {
			t.Fatalf("FindByClientIDForUpdateFn override failed: got %v", lockedC)
		}

		// 4. ListPartnersFn
		repo.ListPartnersFn = func(ctx context.Context, tid uuid.UUID) ([]entity.PartnerView, error) {
			return []entity.PartnerView{{ClientID: "OVERRIDE_PARTNER"}}, nil
		}
		partners, err := repo.ListPartners(ctx, tenantID)
		if err != nil || len(partners) != 1 || partners[0].ClientID != "OVERRIDE_PARTNER" {
			t.Fatalf("ListPartnersFn override failed: got %v", partners)
		}
	})

	t.Run("MockBrokerStatementRepository_Hooks", func(t *testing.T) {
		repo := testutil.NewMockBrokerStatementRepository()

		// 1. RecordStatementFn
		recordCalled := false
		repo.RecordStatementFn = func(ctx context.Context, rec *entity.StatementRecord) error {
			recordCalled = true
			return nil
		}
		if err := repo.RecordStatement(ctx, &entity.StatementRecord{}); err != nil || !recordCalled {
			t.Fatalf("RecordStatementFn override failed: called=%v err=%v", recordCalled, err)
		}

		// 2. FindByIDFn
		repo.FindByIDFn = func(ctx context.Context, id uuid.UUID) (*entity.StatementRecord, error) {
			return &entity.StatementRecord{ID: id, Source: "OVERRIDE_STMT"}, nil
		}
		stmt, err := repo.FindByID(ctx, testID)
		if err != nil || stmt.Source != "OVERRIDE_STMT" {
			t.Fatalf("FindByIDFn override failed: got %v", stmt)
		}

		// 3. ListByTenantFn
		repo.ListByTenantFn = func(ctx context.Context, tid uuid.UUID) ([]*entity.StatementRecord, error) {
			return []*entity.StatementRecord{{Source: "OVERRIDE_LIST"}}, nil
		}
		stmts, err := repo.ListByTenant(ctx, tenantID)
		if err != nil || len(stmts) != 1 || stmts[0].Source != "OVERRIDE_LIST" {
			t.Fatalf("ListByTenantFn override failed: got %v", stmts)
		}
	})

	t.Run("MockTenantUserRepository_Hooks", func(t *testing.T) {
		repo := testutil.NewMockTenantUserRepository()

		// 1. FindMembershipByClientFn
		dummyID := uuid.New()
		repo.FindMembershipByClientFn = func(ctx context.Context, tid uuid.UUID, cid string) (*uuid.UUID, error) {
			return &dummyID, nil
		}
		mem, err := repo.FindMembershipByClient(ctx, tenantID, "c1")
		if err != nil || mem == nil || *mem != dummyID {
			t.Fatalf("FindMembershipByClientFn override failed: got %v", mem)
		}

		// 2. FindByIDFn
		repo.FindByIDFn = func(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error) {
			return &entity.TenantUser{ID: id, Role: "OVERRIDE_ROLE"}, nil
		}
		tu, err := repo.FindByID(ctx, dummyID)
		if err != nil || tu.Role != "OVERRIDE_ROLE" {
			t.Fatalf("FindByIDFn override failed: got %v", tu)
		}
	})

	t.Run("MockPublisher_PublishFn", func(t *testing.T) {
		pub := testutil.NewMockPublisher()
		publishCalled := false
		pub.PublishFn = func(ctx context.Context, topic, key string, payload []byte) error {
			publishCalled = true
			return nil
		}
		err := pub.Publish(ctx, "any.topic", "any.key", []byte("any"))
		if err != nil || !publishCalled {
			t.Fatalf("PublishFn override failed: called=%v err=%v", publishCalled, err)
		}
	})
}

// ============================================================================
// 2. Failure Injection Challenge Test
// ============================================================================

func TestChallenge_FailureInjection(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	testErr := errors.New("injected failure")

	t.Run("MockStore_FailWith_CoversAllMethods", func(t *testing.T) {
		store := testutil.NewMockStore()
		store.FailWith = testErr

		if err := store.UpsertClient(ctx, tenantID, entity.ClientUpsert{ClientID: "c1"}, time.Now()); !errors.Is(err, testErr) {
			t.Errorf("UpsertClient did not return FailWith: %v", err)
		}
		if _, err := store.FindAccount(ctx, tenantID, "123"); !errors.Is(err, testErr) {
			t.Errorf("FindAccount did not return FailWith: %v", err)
		}
		if _, err := store.FindAccountForUpdate(ctx, tenantID, "123"); !errors.Is(err, testErr) {
			t.Errorf("FindAccountForUpdate did not return FailWith: %v", err)
		}
		if _, err := store.CreateAccountIfAbsent(ctx, &entity.TradingAccount{AccountNumber: "123"}); !errors.Is(err, testErr) {
			t.Errorf("CreateAccountIfAbsent did not return FailWith: %v", err)
		}
		if err := store.SaveAccount(ctx, &entity.TradingAccount{AccountNumber: "123"}); !errors.Is(err, testErr) {
			t.Errorf("SaveAccount did not return FailWith: %v", err)
		}
		if _, err := store.FindMembershipByClient(ctx, tenantID, "c1"); !errors.Is(err, testErr) {
			t.Errorf("FindMembershipByClient did not return FailWith: %v", err)
		}
		if err := store.RecordStatement(ctx, &entity.StatementRecord{}); !errors.Is(err, testErr) {
			t.Errorf("RecordStatement did not return FailWith: %v", err)
		}
		if _, err := store.ListPartners(ctx, tenantID); !errors.Is(err, testErr) {
			t.Errorf("ListPartners did not return FailWith: %v", err)
		}
	})

	t.Run("DomainRepositories_FailWith_Direct", func(t *testing.T) {
		ta := testutil.NewMockTradingAccountRepository()
		ta.FailWith = testErr
		if _, err := ta.FindAccount(ctx, tenantID, "123"); !errors.Is(err, testErr) {
			t.Errorf("ta.FindAccount did not return FailWith: %v", err)
		}
		if _, err := ta.FindAccountForUpdate(ctx, tenantID, "123"); !errors.Is(err, testErr) {
			t.Errorf("ta.FindAccountForUpdate did not return FailWith: %v", err)
		}
		if _, err := ta.FindByID(ctx, uuid.New()); !errors.Is(err, testErr) {
			t.Errorf("ta.FindByID did not return FailWith: %v", err)
		}
		if _, err := ta.CreateAccountIfAbsent(ctx, &entity.TradingAccount{AccountNumber: "123"}); !errors.Is(err, testErr) {
			t.Errorf("ta.CreateAccountIfAbsent did not return FailWith: %v", err)
		}
		if err := ta.SaveAccount(ctx, &entity.TradingAccount{AccountNumber: "123"}); !errors.Is(err, testErr) {
			t.Errorf("ta.SaveAccount did not return FailWith: %v", err)
		}
		if err := ta.SaveAccountAtomic(ctx, &entity.TradingAccount{AccountNumber: "123"}); !errors.Is(err, testErr) {
			t.Errorf("ta.SaveAccountAtomic did not return FailWith: %v", err)
		}

		bc := testutil.NewMockBrokerClientRepository()
		bc.FailWith = testErr
		if err := bc.UpsertClient(ctx, tenantID, entity.ClientUpsert{ClientID: "c1"}, time.Now()); !errors.Is(err, testErr) {
			t.Errorf("bc.UpsertClient did not return FailWith: %v", err)
		}
		if _, err := bc.FindByClientID(ctx, tenantID, "c1"); !errors.Is(err, testErr) {
			t.Errorf("bc.FindByClientID did not return FailWith: %v", err)
		}
		if _, err := bc.FindByClientIDForUpdate(ctx, tenantID, "c1"); !errors.Is(err, testErr) {
			t.Errorf("bc.FindByClientIDForUpdate did not return FailWith: %v", err)
		}
		if _, err := bc.ListPartners(ctx, tenantID); !errors.Is(err, testErr) {
			t.Errorf("bc.ListPartners did not return FailWith: %v", err)
		}

		bs := testutil.NewMockBrokerStatementRepository()
		bs.FailWith = testErr
		if err := bs.RecordStatement(ctx, &entity.StatementRecord{}); !errors.Is(err, testErr) {
			t.Errorf("bs.RecordStatement did not return FailWith: %v", err)
		}
		if _, err := bs.FindByID(ctx, uuid.New()); !errors.Is(err, testErr) {
			t.Errorf("bs.FindByID did not return FailWith: %v", err)
		}
		if _, err := bs.ListByTenant(ctx, tenantID); !errors.Is(err, testErr) {
			t.Errorf("bs.ListByTenant did not return FailWith: %v", err)
		}

		tu := testutil.NewMockTenantUserRepository()
		tu.FailWith = testErr
		if _, err := tu.FindMembershipByClient(ctx, tenantID, "c1"); !errors.Is(err, testErr) {
			t.Errorf("tu.FindMembershipByClient did not return FailWith: %v", err)
		}
		if _, err := tu.FindByID(ctx, uuid.New()); !errors.Is(err, testErr) {
			t.Errorf("tu.FindByID did not return FailWith: %v", err)
		}
	})

	t.Run("MockStore_CascadesToDomainRepo_FailWith", func(t *testing.T) {
		// MockStore.FailWith is nil, but domain repo has FailWith set
		store := testutil.NewMockStore()
		store.TradingAccounts.FailWith = testErr

		if _, err := store.FindAccount(ctx, tenantID, "123"); !errors.Is(err, testErr) {
			t.Errorf("cascaded FindAccount error expected %v, got %v", testErr, err)
		}
	})
}

// ============================================================================
// 3. Sentinel Error Fidelity & errors.Is Challenge Test
// ============================================================================

func TestChallenge_SentinelErrorsFidelity(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	missingID := uuid.New()

	t.Run("ErrTradingAccountNotFound", func(t *testing.T) {
		repo := testutil.NewMockTradingAccountRepository()

		_, errLock := repo.FindAccountForUpdate(ctx, tenantID, "nonexistent")
		if errLock == nil {
			t.Fatal("expected ErrTradingAccountNotFound from FindAccountForUpdate")
		}
		if !errors.Is(errLock, repository.ErrTradingAccountNotFound) {
			t.Errorf("FindAccountForUpdate error must match ErrTradingAccountNotFound via errors.Is, got %v", errLock)
		}
		if !errors.Is(errLock, pgx.ErrNoRows) {
			t.Errorf("FindAccountForUpdate error must unwrap to pgx.ErrNoRows via errors.Is, got %v", errLock)
		}

		_, errID := repo.FindByID(ctx, missingID)
		if errID == nil {
			t.Fatal("expected ErrTradingAccountNotFound from FindByID")
		}
		if !errors.Is(errID, repository.ErrTradingAccountNotFound) {
			t.Errorf("FindByID error must match ErrTradingAccountNotFound via errors.Is, got %v", errID)
		}
		if !errors.Is(errID, pgx.ErrNoRows) {
			t.Errorf("FindByID error must unwrap to pgx.ErrNoRows via errors.Is, got %v", errID)
		}

		// Ensure it does NOT cross-match other domain sentinels
		if errors.Is(errLock, repository.ErrBrokerClientNotFound) {
			t.Error("ErrTradingAccountNotFound must not match ErrBrokerClientNotFound")
		}
	})

	t.Run("ErrBrokerClientNotFound", func(t *testing.T) {
		repo := testutil.NewMockBrokerClientRepository()

		_, errFind := repo.FindByClientID(ctx, tenantID, "nonexistent")
		if errFind == nil {
			t.Fatal("expected ErrBrokerClientNotFound from FindByClientID")
		}
		if !errors.Is(errFind, repository.ErrBrokerClientNotFound) {
			t.Errorf("FindByClientID error must match ErrBrokerClientNotFound via errors.Is, got %v", errFind)
		}
		if !errors.Is(errFind, pgx.ErrNoRows) {
			t.Errorf("FindByClientID error must unwrap to pgx.ErrNoRows via errors.Is, got %v", errFind)
		}

		_, errLock := repo.FindByClientIDForUpdate(ctx, tenantID, "nonexistent")
		if errLock == nil {
			t.Fatal("expected ErrBrokerClientNotFound from FindByClientIDForUpdate")
		}
		if !errors.Is(errLock, repository.ErrBrokerClientNotFound) {
			t.Errorf("FindByClientIDForUpdate error must match ErrBrokerClientNotFound via errors.Is, got %v", errLock)
		}
		if !errors.Is(errLock, pgx.ErrNoRows) {
			t.Errorf("FindByClientIDForUpdate error must unwrap to pgx.ErrNoRows via errors.Is, got %v", errLock)
		}

		if errors.Is(errFind, repository.ErrTenantUserNotFound) {
			t.Error("ErrBrokerClientNotFound must not match ErrTenantUserNotFound")
		}
	})

	t.Run("ErrBrokerStatementNotFound", func(t *testing.T) {
		repo := testutil.NewMockBrokerStatementRepository()

		_, err := repo.FindByID(ctx, missingID)
		if err == nil {
			t.Fatal("expected ErrBrokerStatementNotFound from FindByID")
		}
		if !errors.Is(err, repository.ErrBrokerStatementNotFound) {
			t.Errorf("FindByID error must match ErrBrokerStatementNotFound via errors.Is, got %v", err)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("FindByID error must unwrap to pgx.ErrNoRows via errors.Is, got %v", err)
		}
		if errors.Is(err, repository.ErrTradingAccountNotFound) {
			t.Error("ErrBrokerStatementNotFound must not match ErrTradingAccountNotFound")
		}
	})

	t.Run("ErrTenantUserNotFound", func(t *testing.T) {
		repo := testutil.NewMockTenantUserRepository()

		_, err := repo.FindByID(ctx, missingID)
		if err == nil {
			t.Fatal("expected ErrTenantUserNotFound from FindByID")
		}
		if !errors.Is(err, repository.ErrTenantUserNotFound) {
			t.Errorf("FindByID error must match ErrTenantUserNotFound via errors.Is, got %v", err)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("FindByID error must unwrap to pgx.ErrNoRows via errors.Is, got %v", err)
		}
		if errors.Is(err, repository.ErrBrokerStatementNotFound) {
			t.Error("ErrTenantUserNotFound must not match ErrBrokerStatementNotFound")
		}
	})

	t.Run("WrappedSentinelErrorFidelity", func(t *testing.T) {
		// Verify fmt.Errorf("%w") preserves errors.Is for both domain sentinel and pgx.ErrNoRows
		err := repository.ErrTradingAccountNotFound
		wrapped := fmt.Errorf("service layer wrap: %w", err)

		if !errors.Is(wrapped, repository.ErrTradingAccountNotFound) {
			t.Error("wrapped error must match ErrTradingAccountNotFound")
		}
		if !errors.Is(wrapped, pgx.ErrNoRows) {
			t.Error("wrapped error must match pgx.ErrNoRows")
		}
	})
}

// ============================================================================
// 4. MockPublisher Topic, JSON Payload, and Close Challenge Test
// ============================================================================

func TestChallenge_MockPublisher_FullSemantics(t *testing.T) {
	ctx := context.Background()

	t.Run("TopicChecking_Strict", func(t *testing.T) {
		pub := testutil.NewMockPublisher()
		ev := contracts.RebateEvent{
			SchemaVersion: contracts.CurrentSchemaVersion,
			Type:          contracts.RebateEventTrade,
		}
		payload, _ := json.Marshal(ev)

		// Correct topic
		err := pub.Publish(ctx, contracts.TopicRebateEvents, "key-1", payload)
		if err != nil {
			t.Fatalf("expected successful publish on TopicRebateEvents, got %v", err)
		}
		if len(pub.Events) != 1 || pub.Keys[0] != "key-1" {
			t.Fatalf("unexpected pub state: events=%d keys=%v", len(pub.Events), pub.Keys)
		}

		// Wrong topics
		invalidTopics := []string{
			"rebate.events.wrong",
			"trading.events",
			"",
			"contracts.TopicRebateEvents",
		}
		for _, topic := range invalidTopics {
			err := pub.Publish(ctx, topic, "key-bad", payload)
			if err == nil {
				t.Fatalf("expected error for invalid topic '%s', got nil", topic)
			}
		}
		// Event count should remain 1
		if len(pub.Events) != 1 {
			t.Fatalf("expected exactly 1 event after invalid topic publishes, got %d", len(pub.Events))
		}
	})

	t.Run("JSONPayloadParsing_Strict", func(t *testing.T) {
		pub := testutil.NewMockPublisher()

		// Invalid JSON
		badPayloads := [][]byte{
			[]byte("not json at all"),
			[]byte(`{"schema_version":`),
			[]byte(""),
			nil,
		}
		for _, bad := range badPayloads {
			err := pub.Publish(ctx, contracts.TopicRebateEvents, "key-bad", bad)
			if err == nil {
				t.Fatalf("expected JSON unmarshal error for payload %q, got nil", string(bad))
			}
		}
		if len(pub.Events) != 0 {
			t.Fatalf("events must not be stored on JSON unmarshal failure, got %d", len(pub.Events))
		}

		// Valid JSON with fields
		tenantID := uuid.New()
		ev := contracts.RebateEvent{
			SchemaVersion: contracts.CurrentSchemaVersion,
			Type:          contracts.RebateEventTrade,
			TenantID:      tenantID,
		}
		validPayload, _ := json.Marshal(ev)
		if err := pub.Publish(ctx, contracts.TopicRebateEvents, "key-valid", validPayload); err != nil {
			t.Fatalf("unexpected publish failure: %v", err)
		}
		if len(pub.Events) != 1 || pub.Events[0].TenantID != tenantID {
			t.Fatalf("event payload unmarshaling corrupted: %+v", pub.Events[0])
		}
	})

	t.Run("PublisherClose_Behavior", func(t *testing.T) {
		pub := testutil.NewMockPublisher()
		ev := contracts.RebateEvent{Type: contracts.RebateEventTrade}
		payload, _ := json.Marshal(ev)

		// Before close: works
		if err := pub.Publish(ctx, contracts.TopicRebateEvents, "key-1", payload); err != nil {
			t.Fatalf("publish before close failed: %v", err)
		}

		// Close
		if err := pub.Close(); err != nil {
			t.Fatalf("pub.Close() failed: %v", err)
		}
		if !pub.Closed {
			t.Fatal("pub.Closed must be true after Close()")
		}

		// After close: must return messaging.ErrPublisherClosed
		err := pub.Publish(ctx, contracts.TopicRebateEvents, "key-2", payload)
		if err == nil {
			t.Fatal("expected ErrPublisherClosed on publish after close, got nil")
		}
		if !errors.Is(err, messaging.ErrPublisherClosed) {
			t.Fatalf("expected errors.Is(err, messaging.ErrPublisherClosed), got %v", err)
		}

		// State not mutated
		if len(pub.Events) != 1 {
			t.Fatalf("events must not increase after close, got %d", len(pub.Events))
		}
	})

	t.Run("PublisherClose_PrecedenceOverErrorAndTopic", func(t *testing.T) {
		pub := testutil.NewMockPublisher()
		_ = pub.Close()
		pub.Err = errors.New("some kafka error")

		// Even with wrong topic and Err set, Closed must take precedence
		err := pub.Publish(ctx, "wrong.topic", "key", []byte("bad json"))
		if !errors.Is(err, messaging.ErrPublisherClosed) {
			t.Fatalf("Closed state must take precedence over topic or payload error, got %v", err)
		}
	})
}

// ============================================================================
// 5. Shallow Copy / Data Mutation Isolation Challenge Test
// ============================================================================

func TestChallenge_DataMutationIsolation(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	store := testutil.NewMockStore()

	acc := &entity.TradingAccount{
		TenantID:      tenantID,
		AccountNumber: "ACC-ISOLATION",
		Status:        entity.AccountStatusActive,
	}
	_, err := store.CreateAccountIfAbsent(ctx, acc)
	if err != nil {
		t.Fatalf("CreateAccountIfAbsent failed: %v", err)
	}

	// 1. FindAccount shallow copy test: modifying returned struct must not affect internal store
	found, err := store.FindAccount(ctx, tenantID, "ACC-ISOLATION")
	if err != nil || found == nil {
		t.Fatalf("FindAccount failed: %v", err)
	}
	found.Status = entity.AccountStatusArchived // External mutation without SaveAccount

	refetched, _ := store.FindAccount(ctx, tenantID, "ACC-ISOLATION")
	if refetched.Status != entity.AccountStatusActive {
		t.Fatalf("internal store mutated by external pointer! expected ACTIVE, got %s", refetched.Status)
	}

	// 2. ListByTenant element cloning test: modifying returned struct must not affect internal store
	rec := &entity.StatementRecord{
		TenantID:      tenantID,
		StatementDate: "2026-11-05",
		Source:        "TEST",
	}
	_ = store.RecordStatement(ctx, rec)
	byTenantStmts, err := store.BrokerStatements.ListByTenant(ctx, tenantID)
	if err != nil || len(byTenantStmts) != 1 {
		t.Fatalf("ListByTenant failed: %v", err)
	}
	byTenantStmts[0].Source = "MUTATED" // mutate returned struct

	refetchedTenantStmts, _ := store.BrokerStatements.ListByTenant(ctx, tenantID)
	if refetchedTenantStmts[0].Source != "TEST" {
		t.Fatalf("ListByTenant did not clone elements! expected TEST, got %s", refetchedTenantStmts[0].Source)
	}

	// 3. Statements() slice isolation: appending to returned slice must not affect internal slice
	stmts := store.Statements()
	if len(stmts) != 1 {
		t.Fatalf("expected 1 statement, got %d", len(stmts))
	}
	_ = append(stmts, &entity.StatementRecord{Source: "APPENDED"})
	if len(store.Statements()) != 1 {
		t.Fatalf("internal statements slice length mutated! expected 1, got %d", len(store.Statements()))
	}
}
