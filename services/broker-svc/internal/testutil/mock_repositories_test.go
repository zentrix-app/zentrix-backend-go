package testutil_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/testutil"
)

// Compile-time check: MockStore satisfies service.Store.
var _ service.Store = (*testutil.MockStore)(nil)

// --- 1. Transaction Manager Tests ---

func TestMockTransactionManager(t *testing.T) {
	ctx := context.Background()

	// Default inline execution
	tm := testutil.NewMockTransactionManager()
	executed := false
	err := tm.WithinTransaction(ctx, func(txCtx context.Context) error {
		executed = true
		return nil
	})
	if err != nil || !executed {
		t.Fatalf("expected inline transaction execution, got err=%v executed=%v", err, executed)
	}

	// Override execution
	customErr := errors.New("tx abort error")
	tm.WithinTransactionFn = func(txCtx context.Context, fn func(context.Context) error) error {
		return customErr
	}
	if err := tm.WithinTransaction(ctx, func(context.Context) error { return nil }); !errors.Is(err, customErr) {
		t.Fatalf("expected customErr, got %v", err)
	}
}

// --- 2. Trading Account Repository Tests ---

func TestMockTradingAccountRepository_DefaultsAndOverrides(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	accNumber := "10020030"
	accID := uuid.New()

	repo := testutil.NewMockTradingAccountRepository()

	// 1. FindAccount unknown -> returns (nil, nil)
	acc, err := repo.FindAccount(ctx, tenantID, accNumber)
	if err != nil || acc != nil {
		t.Fatalf("expected (nil, nil), got (%v, %v)", acc, err)
	}

	// 2. FindAccountForUpdate unknown -> returns ErrTradingAccountNotFound
	_, err = repo.FindAccountForUpdate(ctx, tenantID, accNumber)
	if !errors.Is(err, repository.ErrTradingAccountNotFound) {
		t.Fatalf("expected ErrTradingAccountNotFound, got %v", err)
	}

	// 3. CreateAccountIfAbsent
	initial := &entity.TradingAccount{
		ID:            accID,
		TenantID:      tenantID,
		AccountNumber: accNumber,
		AccountType:   entity.AccountTypeStandard,
		Currency:      "USD",
		Status:        entity.AccountStatusActive,
	}
	created, err := repo.CreateAccountIfAbsent(ctx, initial)
	if err != nil || created == nil || created.AccountNumber != accNumber {
		t.Fatalf("CreateAccountIfAbsent failed: %v", err)
	}

	// 4. CreateAccountIfAbsent idempotency (returns existing row)
	duplicate := &entity.TradingAccount{
		AccountNumber: accNumber,
		AccountType:   entity.AccountTypeCent,
	}
	dupRes, err := repo.CreateAccountIfAbsent(ctx, duplicate)
	if err != nil || dupRes.AccountType != entity.AccountTypeStandard {
		t.Fatalf("expected existing standard account returned, got %v", dupRes)
	}

	// 5. FindAccount after creation
	found, err := repo.FindAccount(ctx, tenantID, accNumber)
	if err != nil || found == nil || found.ID != accID {
		t.Fatalf("FindAccount failed: %v", err)
	}

	// 6. FindAccountForUpdate after creation
	locked, err := repo.FindAccountForUpdate(ctx, tenantID, accNumber)
	if err != nil || locked == nil || locked.ID != accID {
		t.Fatalf("FindAccountForUpdate failed: %v", err)
	}

	// 7. FindByID
	byID, err := repo.FindByID(ctx, accID)
	if err != nil || byID == nil || byID.AccountNumber != accNumber {
		t.Fatalf("FindByID failed: %v", err)
	}

	// 8. SaveAccount update status
	found.Status = entity.AccountStatusArchived
	if err := repo.SaveAccount(ctx, found); err != nil {
		t.Fatalf("SaveAccount failed: %v", err)
	}
	refetched, _ := repo.FindAccount(ctx, tenantID, accNumber)
	if refetched.Status != entity.AccountStatusArchived {
		t.Fatalf("expected ARCHIVED status, got %s", refetched.Status)
	}

	// 9. SaveAccount owner conflict
	client1 := "client-1"
	client2 := "client-2"
	refetched.ExternalClientID = &client1
	_ = repo.SaveAccount(ctx, refetched)

	conflicting := *refetched
	conflicting.ExternalClientID = &client2
	if err := repo.SaveAccount(ctx, &conflicting); !errors.Is(err, repository.ErrAccountOwnerConflict) {
		t.Fatalf("expected ErrAccountOwnerConflict, got %v", err)
	}

	// 10. FailWith error injection
	injectedErr := errors.New("db disk failure")
	repo.FailWith = injectedErr
	if _, err := repo.FindAccount(ctx, tenantID, accNumber); !errors.Is(err, injectedErr) {
		t.Fatalf("expected injectedErr on FindAccount, got %v", err)
	}
	if err := repo.SaveAccount(ctx, found); !errors.Is(err, injectedErr) {
		t.Fatalf("expected injectedErr on SaveAccount, got %v", err)
	}
	repo.FailWith = nil

	// 11. Function pointer overrides
	repo.FindAccountFn = func(ctx context.Context, tid uuid.UUID, num string) (*entity.TradingAccount, error) {
		return &entity.TradingAccount{AccountNumber: "OVERRIDE"}, nil
	}
	overrideAcc, err := repo.FindAccount(ctx, tenantID, accNumber)
	if err != nil || overrideAcc.AccountNumber != "OVERRIDE" {
		t.Fatalf("override FindAccountFn failed, got %v", overrideAcc)
	}
}

func TestMockTradingAccountRepository_ConcurrentSafety(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	repo := testutil.NewMockTradingAccountRepository()

	const concurrency = 50
	var wg sync.WaitGroup
	wg.Add(concurrency)

	for i := 0; i < concurrency; i++ {
		go func(idx int) {
			defer wg.Done()
			accNumber := "ACC_" + uuid.NewString()[:8]
			acc := &entity.TradingAccount{
				TenantID:      tenantID,
				AccountNumber: accNumber,
				AccountType:   entity.AccountTypeStandard,
				Currency:      "USD",
				Status:        entity.AccountStatusActive,
			}
			_, _ = repo.CreateAccountIfAbsent(ctx, acc)
			_, _ = repo.FindAccount(ctx, tenantID, accNumber)
			acc.Status = entity.AccountStatusArchived
			_ = repo.SaveAccount(ctx, acc)
			_, _ = repo.FindAccountForUpdate(ctx, tenantID, accNumber)
		}(i)
	}

	wg.Wait()
	if len(repo.Accounts) != concurrency {
		t.Fatalf("expected %d accounts, got %d", concurrency, len(repo.Accounts))
	}
}

// --- 3. Broker Client Repository Tests ---

func TestMockBrokerClientRepository_DefaultsAndOverrides(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	clientID := "exn-client-01"
	repo := testutil.NewMockBrokerClientRepository()

	// 1. Find unknown -> ErrBrokerClientNotFound
	_, err := repo.FindByClientID(ctx, tenantID, clientID)
	if !errors.Is(err, repository.ErrBrokerClientNotFound) {
		t.Fatalf("expected ErrBrokerClientNotFound, got %v", err)
	}

	// 2. UpsertClient initial
	t0 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	err = repo.UpsertClient(ctx, tenantID, entity.ClientUpsert{
		ClientID:    clientID,
		IsPartner:   true,
		PartnerCode: "PARTNER10",
	}, t0)
	if err != nil {
		t.Fatalf("UpsertClient failed: %v", err)
	}

	c, err := repo.FindByClientID(ctx, tenantID, clientID)
	if err != nil || c.ExternalClientID != clientID || !c.IsPartner {
		t.Fatalf("unexpected client: %+v (err: %v)", c, err)
	}

	// 3. Monotonic update (older timestamp does not overwrite is_partner)
	tOlder := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	_ = repo.UpsertClient(ctx, tenantID, entity.ClientUpsert{
		ClientID:  clientID,
		IsPartner: false,
	}, tOlder)
	cRefetched, _ := repo.FindByClientID(ctx, tenantID, clientID)
	if !cRefetched.IsPartner {
		t.Fatal("older reported_at must not overwrite is_partner")
	}

	// 4. ListPartners
	repo.Partners = []entity.PartnerView{{ClientID: clientID, Linked: true}}
	partners, err := repo.ListPartners(ctx, tenantID)
	if err != nil || len(partners) != 1 || partners[0].ClientID != clientID {
		t.Fatalf("ListPartners failed: %v", partners)
	}

	// 5. FailWith
	repo.FailWith = errors.New("conn reset")
	if _, err := repo.FindByClientID(ctx, tenantID, clientID); err == nil {
		t.Fatal("expected error with FailWith set")
	}
	repo.FailWith = nil

	// 6. Overrides
	repo.FindByClientIDFn = func(ctx context.Context, tid uuid.UUID, cid string) (*entity.BrokerClient, error) {
		return &entity.BrokerClient{ExternalClientID: "OVERRIDE_CLIENT"}, nil
	}
	overrideClient, _ := repo.FindByClientID(ctx, tenantID, clientID)
	if overrideClient.ExternalClientID != "OVERRIDE_CLIENT" {
		t.Fatalf("override FindByClientIDFn failed: %+v", overrideClient)
	}
}

func TestMockBrokerClientRepository_ConcurrentSafety(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	repo := testutil.NewMockBrokerClientRepository()

	const concurrency = 50
	var wg sync.WaitGroup
	wg.Add(concurrency)

	for i := 0; i < concurrency; i++ {
		go func(idx int) {
			defer wg.Done()
			cid := "client_" + uuid.NewString()[:8]
			_ = repo.UpsertClient(ctx, tenantID, entity.ClientUpsert{ClientID: cid, IsPartner: true}, time.Now().UTC())
			_, _ = repo.FindByClientID(ctx, tenantID, cid)
			_, _ = repo.ListPartners(ctx, tenantID)
		}(i)
	}

	wg.Wait()
	if len(repo.Clients) != concurrency {
		t.Fatalf("expected %d clients, got %d", concurrency, len(repo.Clients))
	}
}

// --- 4. Broker Statement Repository Tests ---

func TestMockBrokerStatementRepository_DefaultsAndOverrides(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	stmtID := uuid.New()
	repo := testutil.NewMockBrokerStatementRepository()

	// 1. RecordStatement
	rec := &entity.StatementRecord{
		ID:            stmtID,
		TenantID:      tenantID,
		StatementDate: "2026-11-05",
		Source:        "PULL",
		Status:        entity.StatementProcessed,
		LinesTotal:    10,
		LinesAccepted: 10,
	}
	if err := repo.RecordStatement(ctx, rec); err != nil {
		t.Fatalf("RecordStatement failed: %v", err)
	}

	// 2. FindByID
	found, err := repo.FindByID(ctx, stmtID)
	if err != nil || found.LinesTotal != 10 {
		t.Fatalf("FindByID failed: %v", err)
	}

	// 3. FindByID unknown
	_, err = repo.FindByID(ctx, uuid.New())
	if !errors.Is(err, repository.ErrBrokerStatementNotFound) {
		t.Fatalf("expected ErrBrokerStatementNotFound, got %v", err)
	}

	// 4. ListByTenant
	list, err := repo.ListByTenant(ctx, tenantID)
	if err != nil || len(list) != 1 || list[0].ID != stmtID {
		t.Fatalf("ListByTenant failed: %v", err)
	}

	// 5. Overrides
	repo.FindByIDFn = func(ctx context.Context, id uuid.UUID) (*entity.StatementRecord, error) {
		return &entity.StatementRecord{Source: "OVERRIDE_SOURCE"}, nil
	}
	overrideStmt, _ := repo.FindByID(ctx, stmtID)
	if overrideStmt.Source != "OVERRIDE_SOURCE" {
		t.Fatalf("override FindByIDFn failed: %+v", overrideStmt)
	}
}

func TestMockBrokerStatementRepository_ConcurrentSafety(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	repo := testutil.NewMockBrokerStatementRepository()

	const concurrency = 50
	var wg sync.WaitGroup
	wg.Add(concurrency)

	for i := 0; i < concurrency; i++ {
		go func(idx int) {
			defer wg.Done()
			id := uuid.New()
			_ = repo.RecordStatement(ctx, &entity.StatementRecord{
				ID:            id,
				TenantID:      tenantID,
				StatementDate: "2026-11-05",
			})
			_, _ = repo.FindByID(ctx, id)
			_, _ = repo.ListByTenant(ctx, tenantID)
		}(i)
	}

	wg.Wait()
	if len(repo.Statements) != concurrency {
		t.Fatalf("expected %d statements, got %d", concurrency, len(repo.Statements))
	}
}

// --- 5. Tenant User Repository Tests ---

func TestMockTenantUserRepository_DefaultsAndOverrides(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	clientID := "exn-tu-client"
	tuID := uuid.New()
	repo := testutil.NewMockTenantUserRepository()

	// 1. Unknown membership returns (nil, nil)
	mem, err := repo.FindMembershipByClient(ctx, tenantID, clientID)
	if err != nil || mem != nil {
		t.Fatalf("expected (nil, nil), got (%v, %v)", mem, err)
	}

	// 2. Set membership
	repo.Memberships[clientID] = tuID
	foundMem, err := repo.FindMembershipByClient(ctx, tenantID, clientID)
	if err != nil || foundMem == nil || *foundMem != tuID {
		t.Fatalf("FindMembershipByClient failed: %v", err)
	}

	// 3. FindByID
	repo.Users[tuID] = &entity.TenantUser{ID: tuID, ExternalUserUUID: clientID}
	user, err := repo.FindByID(ctx, tuID)
	if err != nil || user.ID != tuID {
		t.Fatalf("FindByID failed: %v", err)
	}

	// 4. FindByID unknown -> ErrTenantUserNotFound
	_, err = repo.FindByID(ctx, uuid.New())
	if !errors.Is(err, repository.ErrTenantUserNotFound) {
		t.Fatalf("expected ErrTenantUserNotFound, got %v", err)
	}

	// 5. Overrides
	overrideID := uuid.New()
	repo.FindMembershipByClientFn = func(ctx context.Context, tid uuid.UUID, cid string) (*uuid.UUID, error) {
		return &overrideID, nil
	}
	overriddenMem, _ := repo.FindMembershipByClient(ctx, tenantID, clientID)
	if *overriddenMem != overrideID {
		t.Fatalf("expected override ID, got %v", overriddenMem)
	}
}

func TestMockTenantUserRepository_ConcurrentSafety(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	repo := testutil.NewMockTenantUserRepository()

	const concurrency = 50
	var wg sync.WaitGroup
	wg.Add(concurrency)

	for i := 0; i < concurrency; i++ {
		go func(idx int) {
			defer wg.Done()
			cid := "tu_" + uuid.NewString()[:8]
			uid := uuid.New()
			repo.SetMembership(cid, uid)
			repo.SetUser(&entity.TenantUser{ID: uid})

			_, _ = repo.FindMembershipByClient(ctx, tenantID, cid)
			_, _ = repo.FindByID(ctx, uid)
		}(i)
	}

	wg.Wait()
}

// --- 6. MockStore Composite Facade Tests ---

func TestMockStore_CompositeFacade(t *testing.T) {
	ctx := context.Background()
	store := testutil.NewMockStore()
	tenantID := uuid.New()

	// Direct alias synchronization
	store.Memberships["client-a"] = uuid.New()
	gotMem, err := store.FindMembershipByClient(ctx, tenantID, "client-a")
	if err != nil || gotMem == nil {
		t.Fatalf("Store FindMembershipByClient failed: %v", err)
	}

	// Trading Account creation and tenant tracking
	acc := &entity.TradingAccount{
		TenantID:      tenantID,
		AccountNumber: "998877",
		AccountType:   entity.AccountTypeStandard,
	}
	_, err = store.CreateAccountIfAbsent(ctx, acc)
	if err != nil || len(store.Tenants) != 1 || store.Tenants[0] != tenantID {
		t.Fatalf("CreateAccountIfAbsent tenant tracking failed: %v", store.Tenants)
	}

	// FailWith error cascade
	storeErr := errors.New("mock store broken")
	store.FailWith = storeErr
	if err := store.SaveAccount(ctx, acc); !errors.Is(err, storeErr) {
		t.Fatalf("expected FailWith error on SaveAccount, got %v", err)
	}
	if _, err := store.FindAccount(ctx, tenantID, "998877"); !errors.Is(err, storeErr) {
		t.Fatalf("expected FailWith error on FindAccount, got %v", err)
	}
	store.FailWith = nil
}

// --- 7. MockPublisher Tests ---

func TestMockPublisher(t *testing.T) {
	ctx := context.Background()
	pub := testutil.NewMockPublisher()

	ev := contracts.RebateEvent{
		SchemaVersion: contracts.CurrentSchemaVersion,
		Type:          contracts.RebateEventTrade,
	}
	payload, _ := json.Marshal(ev)

	// Successful publish
	err := pub.Publish(ctx, contracts.TopicRebateEvents, "key-01", payload)
	if err != nil || len(pub.Events) != 1 || pub.Keys[0] != "key-01" {
		t.Fatalf("Publish failed: %v", err)
	}

	// Wrong topic rejection
	err = pub.Publish(ctx, "invalid.topic", "key-02", payload)
	if err == nil {
		t.Fatal("expected error on invalid topic")
	}

	// Error simulation
	injectedErr := errors.New("kafka unreachable")
	pub.Err = injectedErr
	if err := pub.Publish(ctx, contracts.TopicRebateEvents, "key-03", payload); !errors.Is(err, injectedErr) {
		t.Fatalf("expected injectedErr, got %v", err)
	}
	pub.Err = nil

	// Close publisher
	if err := pub.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if err := pub.Publish(ctx, contracts.TopicRebateEvents, "key-04", payload); !errors.Is(err, messaging.ErrPublisherClosed) {
		t.Fatalf("expected ErrPublisherClosed, got %v", err)
	}
}

func TestMockPublisher_ConcurrentSafety(t *testing.T) {
	ctx := context.Background()
	pub := testutil.NewMockPublisher()

	const concurrency = 50
	var wg sync.WaitGroup
	wg.Add(concurrency)

	ev := contracts.RebateEvent{Type: contracts.RebateEventTrade}
	payload, _ := json.Marshal(ev)

	for i := 0; i < concurrency; i++ {
		go func(idx int) {
			defer wg.Done()
			_ = pub.Publish(ctx, contracts.TopicRebateEvents, "key", payload)
		}(i)
	}

	wg.Wait()
	if len(pub.Events) != concurrency {
		t.Fatalf("expected %d published events, got %d", concurrency, len(pub.Events))
	}
}
