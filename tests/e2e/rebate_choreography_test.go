package e2e_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/tests/e2e/harness"
)

func TestChoreography_RebateStandardTrade_CalculatesAndDistributesCommissions(t *testing.T) {
	h := harness.NewE2EHarness()
	ctx := context.Background()

	tenantID := uuid.New()
	f0ID := uuid.New()
	f1ID := uuid.New()

	h.Ledger.SetF0(f0ID)
	// F1 has 60% agreement rate
	h.Ledger.SetRate(f1ID, decimal.NewFromFloat(0.60))

	// Ingest a standard MT5 closed trade: 2.5 lots EURUSD, Rebate = 25.333333 USD
	rebateAmount := 25.333333
	tradeEvent := harness.NewTradeRebateEvent(tenantID, &f1ID, 987654, "MT5-1001", 2.5, rebateAmount)
	payload, err := json.Marshal(tradeEvent)
	if err != nil {
		t.Fatalf("marshal trade event failed: %v", err)
	}

	// Publish to Kafka TopicRebateEvents
	key := tenantID.String() + ":MT5-1001"
	if err := h.Bus.Publish(ctx, contracts.TopicRebateEvents, key, payload); err != nil {
		t.Fatalf("publish rebate event failed: %v", err)
	}

	// Wait for event delivery
	if _, err := h.WaitForMessages(contracts.TopicRebateEvents, 1, 1*time.Second); err != nil {
		t.Fatal(err)
	}

	// Wait briefly for asynchronous choreography dispatch to complete
	time.Sleep(50 * time.Millisecond)

	// Verify F1 balance calculation:
	// 25.333333 * 0.60 = 15.1999998 -> floor 6 decimals = 15.199999
	// F0 remainder: 25.333333 - 15.199999 = 10.133334
	f1Available, _ := h.Ledger.GetBalance(f1ID)
	f0Available, _ := h.Ledger.GetBalance(f0ID)

	expectedF1 := harness.RoundFloor6(decimal.NewFromFloat(rebateAmount).Mul(decimal.NewFromFloat(0.60)))
	expectedF0 := decimal.NewFromFloat(rebateAmount).Sub(expectedF1)

	if !f1Available.Equal(expectedF1) {
		t.Errorf("expected F1 available balance %s, got %s", expectedF1, f1Available)
	}
	if !f0Available.Equal(expectedF0) {
		t.Errorf("expected F0 remainder balance %s, got %s", expectedF0, f0Available)
	}

	// Verify Admin Notification event was dispatched
	notifMsgs, err := h.WaitForMessages(contracts.TopicNotificationEvents, 1, 1*time.Second)
	if err != nil {
		t.Fatalf("expected notification event on topic %s: %v", contracts.TopicNotificationEvents, err)
	}
	if len(notifMsgs) < 1 {
		t.Fatalf("expected at least 1 notification message, got %d", len(notifMsgs))
	}
}

func TestChoreography_RebateUnassignedAccount_Routes100PercentToF0(t *testing.T) {
	h := harness.NewE2EHarness()
	ctx := context.Background()

	tenantID := uuid.New()
	f0ID := uuid.New()
	h.Ledger.SetF0(f0ID)

	// Ingest trade from an unassigned trader (TenantUserID == nil)
	rebateAmount := 50.00
	tradeEvent := harness.NewTradeRebateEvent(tenantID, nil, 112233, "MT5-UNASSIGNED", 5.0, rebateAmount)
	payload, err := json.Marshal(tradeEvent)
	if err != nil {
		t.Fatal(err)
	}

	key := tenantID.String() + ":MT5-UNASSIGNED"
	if err := h.Bus.Publish(ctx, contracts.TopicRebateEvents, key, payload); err != nil {
		t.Fatal(err)
	}

	if _, err := h.WaitForMessages(contracts.TopicRebateEvents, 1, 1*time.Second); err != nil {
		t.Fatal(err)
	}

	time.Sleep(50 * time.Millisecond)

	// F0 must receive 100% of rebate
	f0Available, _ := h.Ledger.GetBalance(f0ID)
	expectedF0 := decimal.NewFromFloat(rebateAmount)
	if !f0Available.Equal(expectedF0) {
		t.Errorf("expected unassigned trade to allocate 100%% (%s) to F0, got %s", expectedF0, f0Available)
	}
}

func TestChoreography_RebateClawback_ReversesCommissionsAndHandlesNegativeBalance(t *testing.T) {
	h := harness.NewE2EHarness()
	ctx := context.Background()

	tenantID := uuid.New()
	f0ID := uuid.New()
	f1ID := uuid.New()

	h.Ledger.SetF0(f0ID)
	h.Ledger.SetRate(f1ID, decimal.NewFromFloat(0.50)) // 50% split

	// 1. Initial Trade: 100.00 USD (50.00 to F1, 50.00 to F0)
	tradeEvent := harness.NewTradeRebateEvent(tenantID, &f1ID, 555666, "MT5-CLAW-1", 10.0, 100.00)
	tradePayload, _ := json.Marshal(tradeEvent)
	key := tenantID.String() + ":MT5-CLAW-1"
	_ = h.Bus.Publish(ctx, contracts.TopicRebateEvents, key, tradePayload)

	time.Sleep(50 * time.Millisecond)

	f1Bal, _ := h.Ledger.GetBalance(f1ID)
	if !f1Bal.Equal(decimal.NewFromFloat(50.00)) {
		t.Fatalf("expected F1 balance 50.00, got %s", f1Bal)
	}

	// 2. Simulate User withdrew 40.00 USD, leaving 10.00 available
	// (Simulate withdrawal by deducting available)
	h.Ledger.CreditAvailable(f1ID, decimal.NewFromFloat(-40.00))

	// 3. Broker issues CLAWBACK for the entire 100.00 USD
	clawbackEvent := harness.NewClawbackRebateEvent(tenantID, 555666, "MT5-CLAW-1", 100.00, "broker canceled trade")
	clawbackPayload, _ := json.Marshal(clawbackEvent)
	_ = h.Bus.Publish(ctx, contracts.TopicRebateEvents, key, clawbackPayload)

	time.Sleep(50 * time.Millisecond)

	// F1 owed 50.00, had 10.00 remaining -> New balance must be -40.00 (negative balance supported)
	f1AfterClawback, _ := h.Ledger.GetBalance(f1ID)
	expectedF1 := decimal.NewFromFloat(-40.00)
	if !f1AfterClawback.Equal(expectedF1) {
		t.Errorf("expected F1 balance after clawback to be negative (%s), got %s", expectedF1, f1AfterClawback)
	}

	// F0 owed 50.00, had 50.00 -> New balance must be 0.00
	f0AfterClawback, _ := h.Ledger.GetBalance(f0ID)
	if !f0AfterClawback.IsZero() {
		t.Errorf("expected F0 balance after clawback to be 0.00, got %s", f0AfterClawback)
	}
}

// Edge Case 2: FIFO Partition Ordering Test (Trade before Clawback)
func TestChoreography_RebateFIFOOrdering_PreservesTradeBeforeClawback(t *testing.T) {
	h := harness.NewE2EHarness()
	ctx := context.Background()

	tenantID := uuid.New()
	f0ID := uuid.New()
	f1ID := uuid.New()

	h.Ledger.SetF0(f0ID)
	h.Ledger.SetRate(f1ID, decimal.NewFromFloat(0.50))

	key := tenantID.String() + ":FIFO-ACC-01"
	tradeEvent := harness.NewTradeRebateEvent(tenantID, &f1ID, 777888, "FIFO-ACC-01", 1.0, 10.00)
	clawbackEvent := harness.NewClawbackRebateEvent(tenantID, 777888, "FIFO-ACC-01", 10.00, "immediate reversal")

	tPl, _ := json.Marshal(tradeEvent)
	cPl, _ := json.Marshal(clawbackEvent)

	// Publish Trade followed immediately by Clawback on identical key
	_ = h.Bus.Publish(ctx, contracts.TopicRebateEvents, key, tPl)
	_ = h.Bus.Publish(ctx, contracts.TopicRebateEvents, key, cPl)

	if _, err := h.WaitForMessages(contracts.TopicRebateEvents, 2, 1*time.Second); err != nil {
		t.Fatal(err)
	}

	time.Sleep(60 * time.Millisecond)

	// Net balance must be zero for both F1 and F0
	f1, _ := h.Ledger.GetBalance(f1ID)
	f0, _ := h.Ledger.GetBalance(f0ID)

	if !f1.IsZero() {
		t.Errorf("expected F1 net balance to be 0, got %s", f1)
	}
	if !f0.IsZero() {
		t.Errorf("expected F0 net balance to be 0, got %s", f0)
	}
}

func TestChoreography_RebateConcurrency_HighThroughputParallelTrades(t *testing.T) {
	h := harness.NewE2EHarness()
	ctx := context.Background()

	tenantID := uuid.New()
	f0ID := uuid.New()
	h.Ledger.SetF0(f0ID)

	// Spawn 30 concurrent goroutines sending unassigned trades
	tradeCount := 30
	eachRebate := 10.00
	var wg sync.WaitGroup
	wg.Add(tradeCount)

	for i := 0; i < tradeCount; i++ {
		ticket := int64(100000 + i)
		go func(tk int64) {
			defer wg.Done()
			ev := harness.NewTradeRebateEvent(tenantID, nil, tk, "MT5-LOAD", 1.0, eachRebate)
			pl, _ := json.Marshal(ev)
			_ = h.Bus.Publish(ctx, contracts.TopicRebateEvents, tenantID.String(), pl)
		}(ticket)
	}
	wg.Wait()

	if _, err := h.WaitForMessages(contracts.TopicRebateEvents, tradeCount, 2*time.Second); err != nil {
		t.Fatal(err)
	}

	time.Sleep(100 * time.Millisecond)

	expectedTotal := decimal.NewFromFloat(float64(tradeCount) * eachRebate)
	f0Available, _ := h.Ledger.GetBalance(f0ID)
	if !f0Available.Equal(expectedTotal) {
		t.Errorf("expected concurrent total %s, got %s", expectedTotal, f0Available)
	}
}
