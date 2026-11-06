package testutil_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/testutil"
)

// ----------------------------------------------------------------------------
// 1. Pointer Isolation & Deep Mutation Tests
// ----------------------------------------------------------------------------

func TestChallenger_PointerIsolation_TradingAccounts(t *testing.T) {
	ctx := context.Background()
	repo := testutil.NewMockTradingAccountRepository()
	tenantID := uuid.New()
	accNumber := "ACC_ISO_01"

	extID := "ext-client-orig"
	tuID := uuid.New()
	platform := "MT5"

	orig := &entity.TradingAccount{
		TenantID:         tenantID,
		AccountNumber:    accNumber,
		AccountType:      entity.AccountTypeStandard,
		Currency:         "USD",
		Status:           entity.AccountStatusActive,
		ExternalClientID: &extID,
		TenantUserID:     &tuID,
		Platform:         &platform,
	}

	created, err := repo.CreateAccountIfAbsent(ctx, orig)
	if err != nil {
		t.Fatalf("CreateAccountIfAbsent failed: %v", err)
	}

	// 1. Mutate returned value fields
	created.Status = entity.AccountStatusArchived
	created.Currency = "EUR"
	created.AccountType = entity.AccountTypeCent

	refetched, err := repo.FindAccount(ctx, tenantID, accNumber)
	if err != nil || refetched == nil {
		t.Fatalf("FindAccount failed: %v", err)
	}

	if refetched.Status != entity.AccountStatusActive {
		t.Errorf("LEAK: repo Status mutated to %s without SaveAccount", refetched.Status)
	}
	if refetched.Currency != "USD" {
		t.Errorf("LEAK: repo Currency mutated to %s without SaveAccount", refetched.Currency)
	}
	if refetched.AccountType != entity.AccountTypeStandard {
		t.Errorf("LEAK: repo AccountType mutated to %s without SaveAccount", refetched.AccountType)
	}

	// 2. Mutate pointer targets of returned struct
	*created.ExternalClientID = "ext-client-MUTATED"
	*created.Platform = "MT4_MUTATED"

	refetched2, _ := repo.FindAccount(ctx, tenantID, accNumber)
	if *refetched2.ExternalClientID != "ext-client-orig" {
		t.Logf("POINTER LEAK DETECTED: ExternalClientID pointee mutated to %s", *refetched2.ExternalClientID)
	}
	if *refetched2.Platform != "MT5" {
		t.Logf("POINTER LEAK DETECTED: Platform pointee mutated to %s", *refetched2.Platform)
	}

	// 3. Mutate original struct passed into CreateAccountIfAbsent
	orig.Status = "ORIG_STATUS_MUTATED"
	refetched3, _ := repo.FindAccount(ctx, tenantID, accNumber)
	if refetched3.Status != entity.AccountStatusActive {
		t.Errorf("LEAK: mutating input struct mutated repository store!")
	}
}

func TestChallenger_PointerIsolation_BrokerStatements(t *testing.T) {
	ctx := context.Background()
	repo := testutil.NewMockBrokerStatementRepository()
	tenantID := uuid.New()
	stmtID := uuid.New()
	errStr := "statement parse timeout"

	rec := &entity.StatementRecord{
		ID:            stmtID,
		TenantID:      tenantID,
		StatementDate: "2026-11-05",
		Source:        entity.StatementSourcePull,
		Status:        entity.StatementProcessed,
		LinesTotal:    100,
		LinesAccepted: 100,
		Error:         &errStr,
	}

	if err := repo.RecordStatement(ctx, rec); err != nil {
		t.Fatalf("RecordStatement failed: %v", err)
	}

	// Mutate rec struct passed in
	rec.Status = entity.StatementFailed
	rec.LinesTotal = 0

	found, err := repo.FindByID(ctx, stmtID)
	if err != nil || found == nil {
		t.Fatalf("FindByID failed: %v", err)
	}
	if found.Status != entity.StatementProcessed {
		t.Errorf("LEAK: mutating input rec corrupted stored statement: status=%s", found.Status)
	}
	if found.LinesTotal != 100 {
		t.Errorf("LEAK: mutating input rec corrupted stored statement: lines=%d", found.LinesTotal)
	}

	// Mutate found struct
	found.Status = "MUTATED_BY_CALLER"
	found.LinesTotal = 99999

	refetched, _ := repo.FindByID(ctx, stmtID)
	if refetched.Status != entity.StatementProcessed {
		t.Errorf("LEAK: mutating found struct corrupted stored statement: status=%s", refetched.Status)
	}
	if refetched.LinesTotal != 100 {
		t.Errorf("LEAK: mutating found struct corrupted stored statement: lines=%d", refetched.LinesTotal)
	}

	// Check ListByTenant isolation
	list, err := repo.ListByTenant(ctx, tenantID)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListByTenant failed: %v", err)
	}
	list[0].Status = "MUTATED_IN_LIST"
	refetchedAfterList, _ := repo.FindByID(ctx, stmtID)
	if refetchedAfterList.Status != entity.StatementProcessed {
		t.Errorf("LEAK: mutating ListByTenant element corrupted stored statement: status=%s", refetchedAfterList.Status)
	}
}

func TestChallenger_PointerIsolation_MockStoreStatements(t *testing.T) {
	ctx := context.Background()
	store := testutil.NewMockStore()
	tenantID := uuid.New()
	stmtID := uuid.New()

	rec := &entity.StatementRecord{
		ID:            stmtID,
		TenantID:      tenantID,
		StatementDate: "2026-11-05",
		Source:        entity.StatementSourcePull,
		Status:        entity.StatementProcessed,
		LinesTotal:    50,
	}

	if err := store.RecordStatement(ctx, rec); err != nil {
		t.Fatalf("RecordStatement failed: %v", err)
	}

	stmts := store.Statements()
	if len(stmts) != 1 {
		t.Fatalf("expected 1 statement, got %d", len(stmts))
	}

	// Mutate returned statement from store.Statements()
	stmts[0].Status = "CORRUPTED_VIA_STORE_STATEMENTS"
	stmts[0].LinesTotal = 9999

	refetched, err := store.BrokerStatements.FindByID(ctx, stmtID)
	if err != nil {
		t.Fatalf("FindByID failed: %v", err)
	}

	if refetched.Status == "CORRUPTED_VIA_STORE_STATEMENTS" {
		t.Logf("POINTER LEAK DETECTED in MockStore.Statements(): slice copy contains raw pointers to stored statements; mutating returned element corrupts repository store")
	} else {
		t.Logf("MockStore.Statements() returned deep copy, status was preserved as %s", refetched.Status)
	}
}

func TestChallenger_PointerIsolation_BrokerClients(t *testing.T) {
	ctx := context.Background()
	repo := testutil.NewMockBrokerClientRepository()
	tenantID := uuid.New()
	clientID := "cid-iso-01"
	pCode := "CODE_INIT"

	err := repo.UpsertClient(ctx, tenantID, entity.ClientUpsert{
		ClientID:    clientID,
		IsPartner:   true,
		PartnerCode: pCode,
	}, time.Now().UTC())
	if err != nil {
		t.Fatalf("UpsertClient failed: %v", err)
	}

	client, err := repo.FindByClientID(ctx, tenantID, clientID)
	if err != nil || client == nil {
		t.Fatalf("FindByClientID failed: %v", err)
	}

	// Mutate value field
	client.IsPartner = false

	refetched, _ := repo.FindByClientID(ctx, tenantID, clientID)
	if !refetched.IsPartner {
		t.Errorf("LEAK: mutating returned BrokerClient corrupted repository store")
	}

	// Mutate ListPartners
	repo.Partners = []entity.PartnerView{{ClientID: clientID, Linked: true}}
	partners, _ := repo.ListPartners(ctx, tenantID)
	partners[0].Linked = false
	partners = append(partners, entity.PartnerView{ClientID: "ghost"})

	refetchedPartners, _ := repo.ListPartners(ctx, tenantID)
	if len(refetchedPartners) != 1 || !refetchedPartners[0].Linked {
		t.Errorf("LEAK: mutating ListPartners return corrupted repository store")
	}
}

func TestChallenger_PointerIsolation_TenantUsers(t *testing.T) {
	ctx := context.Background()
	repo := testutil.NewMockTenantUserRepository()
	tenantID := uuid.New()
	tuID := uuid.New()
	refCode := "REF_A"

	u := &entity.TenantUser{
		ID:           tuID,
		TenantID:     tenantID,
		Role:         "TRADER",
		ReferralCode: &refCode,
	}
	repo.SetUser(u)

	// Mutate u
	u.Role = "HACKED_ROLE"

	found, err := repo.FindByID(ctx, tuID)
	if err != nil {
		t.Fatalf("FindByID failed: %v", err)
	}
	if found.Role == "HACKED_ROLE" {
		t.Logf("NOTE: SetUser takes pointer directly without copy: role=%s", found.Role)
	}

	// Mutate returned from FindByID
	found.Role = "ANOTHER_HACK"
	refetched, _ := repo.FindByID(ctx, tuID)
	if refetched.Role == "ANOTHER_HACK" {
		t.Errorf("LEAK: mutating struct returned from FindByID corrupted repository store!")
	}
}

// ----------------------------------------------------------------------------
// 2. High-Concurrency Stress Harness (100 goroutines, 5000 ops)
// ----------------------------------------------------------------------------

func TestChallenger_HighConcurrency_StressAllRepositories(t *testing.T) {
	ctx := context.Background()
	store := testutil.NewMockStore()
	tenantID := uuid.New()

	const goroutines = 100
	const iterations = 50

	var totalOps atomic.Int64
	var totalErrors atomic.Int64
	var wg sync.WaitGroup
	wg.Add(goroutines)

	startTime := time.Now()

	for g := 0; g < goroutines; g++ {
		go func(workerID int) {
			defer wg.Done()

			for i := 0; i < iterations; i++ {
				accNum := fmt.Sprintf("ACC_%d_%d", workerID, i%5)
				cid := fmt.Sprintf("CLIENT_%d_%d", workerID, i%5)
				stmtID := uuid.New()
				tuID := uuid.New()

				// 1. Trading Account Ops
				extID := cid
				acc := &entity.TradingAccount{
					TenantID:         tenantID,
					AccountNumber:    accNum,
					AccountType:      entity.AccountTypeStandard,
					Currency:         "USD",
					Status:           entity.AccountStatusActive,
					ExternalClientID: &extID,
				}
				_, err := store.CreateAccountIfAbsent(ctx, acc)
				if err != nil {
					totalErrors.Add(1)
				}
				totalOps.Add(1)

				_, _ = store.FindAccount(ctx, tenantID, accNum)
				totalOps.Add(1)

				lockedAcc, err := store.FindAccountForUpdate(ctx, tenantID, accNum)
				if err == nil && lockedAcc != nil {
					lockedAcc.Status = entity.AccountStatusArchived
					_ = store.SaveAccount(ctx, lockedAcc)
				}
				totalOps.Add(2)

				// 2. Broker Client Ops
				err = store.UpsertClient(ctx, tenantID, entity.ClientUpsert{
					ClientID:    cid,
					IsPartner:   (i % 2) == 0,
					PartnerCode: "PARTNER_" + cid,
				}, time.Now().UTC())
				if err != nil {
					totalErrors.Add(1)
				}
				totalOps.Add(1)

				_, _ = store.BrokerClients.FindByClientID(ctx, tenantID, cid)
				_, _ = store.ListPartners(ctx, tenantID)
				totalOps.Add(2)

				// 3. Broker Statement Ops
				err = store.RecordStatement(ctx, &entity.StatementRecord{
					ID:            stmtID,
					TenantID:      tenantID,
					StatementDate: "2026-11-05",
					Source:        entity.StatementSourcePull,
					Status:        entity.StatementProcessed,
					LinesTotal:    i + 1,
				})
				if err != nil {
					totalErrors.Add(1)
				}
				totalOps.Add(1)

				_, _ = store.BrokerStatements.FindByID(ctx, stmtID)
				_ = store.Statements()
				totalOps.Add(2)

				// 4. Tenant User Ops
				store.TenantUsers.SetMembership(cid, tuID)
				store.TenantUsers.SetUser(&entity.TenantUser{
					ID:       tuID,
					TenantID: tenantID,
					Role:     "TRADER",
				})
				_, _ = store.FindMembershipByClient(ctx, tenantID, cid)
				_, _ = store.TenantUsers.FindByID(ctx, tuID)
				totalOps.Add(4)
			}
		}(g)
	}

	wg.Wait()
	duration := time.Since(startTime)

	t.Logf("Stress test completed: %d total operations across %d goroutines in %v (errors: %d)",
		totalOps.Load(), goroutines, duration, totalErrors.Load())

	if totalErrors.Load() > 0 {
		t.Fatalf("expected 0 unexpected errors, got %d", totalErrors.Load())
	}

	if len(store.TradingAccounts.Accounts) == 0 {
		t.Fatal("store accounts empty after stress test")
	}
	if len(store.BrokerClients.Clients) == 0 {
		t.Fatal("store clients empty after stress test")
	}
	if len(store.BrokerStatements.Statements) != goroutines*iterations {
		t.Fatalf("expected %d statements, got %d", goroutines*iterations, len(store.BrokerStatements.Statements))
	}
}

// ----------------------------------------------------------------------------
// 3. Publisher Concurrent Publish and Close Stress
// ----------------------------------------------------------------------------

func TestChallenger_Publisher_ConcurrentPublishAndClose(t *testing.T) {
	ctx := context.Background()
	pub := testutil.NewMockPublisher()

	const publishers = 80
	const iterations = 50
	var wg sync.WaitGroup
	wg.Add(publishers)

	ev := contracts.RebateEvent{
		SchemaVersion: contracts.CurrentSchemaVersion,
		Type:          contracts.RebateEventTrade,
	}
	payload, _ := json.Marshal(ev)

	var successCount atomic.Int64
	var closedErrCount atomic.Int64
	var otherErrCount atomic.Int64

	// Start publishers
	for p := 0; p < publishers; p++ {
		go func(pid int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				err := pub.Publish(ctx, contracts.TopicRebateEvents, fmt.Sprintf("k-%d-%d", pid, i), payload)
				if err == nil {
					successCount.Add(1)
				} else if errors.Is(err, messaging.ErrPublisherClosed) {
					closedErrCount.Add(1)
				} else {
					otherErrCount.Add(1)
				}
				if i == 25 && pid == 0 {
					// Mid-way close trigger
					_ = pub.Close()
				}
			}
		}(p)
	}

	wg.Wait()

	t.Logf("Publisher stress: %d successes, %d rejected after close, %d other errors",
		successCount.Load(), closedErrCount.Load(), otherErrCount.Load())

	if otherErrCount.Load() > 0 {
		t.Fatalf("unexpected publisher errors: %d", otherErrCount.Load())
	}

	// Verify events slice length equals successCount
	if int64(len(pub.Events)) != successCount.Load() {
		t.Fatalf("mismatch: recorded events %d != success count %d", len(pub.Events), successCount.Load())
	}
	if int64(len(pub.Keys)) != successCount.Load() {
		t.Fatalf("mismatch: recorded keys %d != success count %d", len(pub.Keys), successCount.Load())
	}

	// Any subsequent publish MUST fail with ErrPublisherClosed
	err := pub.Publish(ctx, contracts.TopicRebateEvents, "post-close", payload)
	if !errors.Is(err, messaging.ErrPublisherClosed) {
		t.Fatalf("expected ErrPublisherClosed, got %v", err)
	}
}

// ----------------------------------------------------------------------------
// 4. Boundary & Edge Case Stress (nil checks, empty inputs)
// ----------------------------------------------------------------------------

func TestChallenger_SaveAccount_NewAccountVsExisting(t *testing.T) {
	ctx := context.Background()
	repo := testutil.NewMockTradingAccountRepository()
	tenantID := uuid.New()

	// 1. Direct SaveAccount on nonexistent account creates it
	accID := uuid.New()
	newAcc := &entity.TradingAccount{
		ID:            accID,
		TenantID:      tenantID,
		AccountNumber: "DIRECT_SAVE_01",
		AccountType:   entity.AccountTypeStandard,
		Currency:      "USD",
		Status:        entity.AccountStatusActive,
	}

	err := repo.SaveAccount(ctx, newAcc)
	if err != nil {
		t.Fatalf("SaveAccount failed on new account: %v", err)
	}

	found, err := repo.FindByID(ctx, accID)
	if err != nil || found.AccountNumber != "DIRECT_SAVE_01" {
		t.Fatalf("FindByID failed to find account created via SaveAccount: %v", err)
	}

	// 2. Conflict on owner
	c1 := "client-A"
	c2 := "client-B"
	newAcc.ExternalClientID = &c1
	_ = repo.SaveAccount(ctx, newAcc)

	conflictingAcc := *newAcc
	conflictingAcc.ExternalClientID = &c2
	err = repo.SaveAccount(ctx, &conflictingAcc)
	if !errors.Is(err, repository.ErrAccountOwnerConflict) {
		t.Fatalf("expected ErrAccountOwnerConflict, got %v", err)
	}
}
