package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/tests/e2e/harness"
)

func TestChoreography_WithdrawalHappyPath_BroadcastsAndSettles(t *testing.T) {
	h := harness.NewE2EHarness()
	ctx := context.Background()

	tenantID := uuid.New()
	userID := uuid.New()
	recipientEmail := "trader@zentrix.local"
	toAddress := "0x71C80B0259bDb6b1d4B528143d4c38944AE598c9"

	// Initial user balance: 200.00 USDT available
	h.Ledger.CreditAvailable(userID, decimal.NewFromFloat(200.00))

	// 1. User requests withdrawal of 100.00 USDT
	withdrawAmount := decimal.NewFromFloat(100.00)
	w, err := h.Ledger.RequestWithdrawal(ctx, h.Bus, tenantID, userID, withdrawAmount, toAddress, recipientEmail)
	if err != nil {
		t.Fatalf("request withdrawal failed: %v", err)
	}

	// Immediate ledger check: Available = 100.00, Frozen = 100.00
	avail, frozen := h.Ledger.GetBalance(userID)
	if !avail.Equal(decimal.NewFromFloat(100.00)) {
		t.Errorf("expected available 100.00 after lock, got %s", avail)
	}
	if !frozen.Equal(decimal.NewFromFloat(100.00)) {
		t.Errorf("expected frozen 100.00 after lock, got %s", frozen)
	}

	// 2. Wait for Payout-SVC to process and broadcast
	reqMsgs, err := h.WaitForMessages(contracts.TopicWithdrawalsRequested, 1, 1*time.Second)
	if err != nil {
		t.Fatalf("expected withdrawal request on topic %s: %v", contracts.TopicWithdrawalsRequested, err)
	}
	if len(reqMsgs) < 1 {
		t.Fatal("no withdrawal request recorded")
	}

	// 3. Wait for Payout-SVC to emit BROADCAST and CONFIRMED status updates
	statusMsgs, err := h.WaitForMessages(contracts.TopicWithdrawalsStatusUpdated, 2, 2*time.Second)
	if err != nil {
		t.Fatalf("expected status updates on topic %s: %v", contracts.TopicWithdrawalsStatusUpdated, err)
	}
	if len(statusMsgs) < 2 {
		t.Fatalf("expected at least 2 status messages (BROADCAST + CONFIRMED), got %d", len(statusMsgs))
	}

	// Wait briefly for asynchronous wallet settlement
	time.Sleep(50 * time.Millisecond)

	// 4. Verify Final Ledger Settlement:
	// Balance frozen must be cleared (0.00), available remains 100.00 (permanently deducted)
	finalAvail, finalFrozen := h.Ledger.GetBalance(userID)
	if !finalAvail.Equal(decimal.NewFromFloat(100.00)) {
		t.Errorf("expected final available 100.00, got %s", finalAvail)
	}
	if !finalFrozen.IsZero() {
		t.Errorf("expected final frozen 0.00, got %s", finalFrozen)
	}

	// 5. Verify Notification-SVC received payout receipt
	notifMsgs, err := h.WaitForMessages(contracts.TopicNotificationEvents, 1, 1*time.Second)
	if err != nil {
		t.Fatalf("expected notification receipt: %v", err)
	}
	if len(notifMsgs) < 1 {
		t.Fatal("expected at least 1 notification message")
	}

	var notifEvent contracts.NotificationEvent
	_ = json.Unmarshal(notifMsgs[0].Payload, &notifEvent)
	if notifEvent.Template != contracts.TemplatePayoutReceipt {
		t.Errorf("expected template %s, got %s", contracts.TemplatePayoutReceipt, notifEvent.Template)
	}
	if notifEvent.Recipient != recipientEmail {
		t.Errorf("expected recipient %s, got %s", recipientEmail, notifEvent.Recipient)
	}

	_ = w
}

func TestChoreography_WithdrawalRevert_UnfreezesWalletBalance(t *testing.T) {
	h := harness.NewE2EHarness()
	ctx := context.Background()

	tenantID := uuid.New()
	userID := uuid.New()
	recipientEmail := "failed_trader@zentrix.local"
	toAddress := "0x71C80B0259bDb6b1d4B528143d4c38944AE598c9"

	// Initial user balance: 150.00 USDT
	h.Ledger.CreditAvailable(userID, decimal.NewFromFloat(150.00))

	// Configure hot wallet to simulate EVM revert (out of gas)
	h.HotWallet.FailNextSigning = true

	// User requests 50.00 USDT withdrawal
	_, err := h.Ledger.RequestWithdrawal(ctx, h.Bus, tenantID, userID, decimal.NewFromFloat(50.00), toAddress, recipientEmail)
	if err != nil {
		t.Fatal(err)
	}

	// Wait for FAILED status update
	statusMsgs, err := h.WaitForMessages(contracts.TopicWithdrawalsStatusUpdated, 1, 1*time.Second)
	if err != nil {
		t.Fatalf("expected failed status update: %v", err)
	}
	if len(statusMsgs) < 1 {
		t.Fatal("expected status update")
	}

	time.Sleep(50 * time.Millisecond)

	// Ledger must refund the 50.00 USDT: Available returns to 150.00, Frozen becomes 0.00
	avail, frozen := h.Ledger.GetBalance(userID)
	if !avail.Equal(decimal.NewFromFloat(150.00)) {
		t.Errorf("expected refunded available balance 150.00, got %s", avail)
	}
	if !frozen.IsZero() {
		t.Errorf("expected frozen balance to be 0.00 after refund, got %s", frozen)
	}
}

// Edge Case 1: EVM RPC Timeout Simulation
func TestChoreography_WithdrawalTimeout_HeldInBroadcastForConfirmationPolling(t *testing.T) {
	h := harness.NewE2EHarness()
	ctx := context.Background()

	tenantID := uuid.New()
	userID := uuid.New()
	toAddress := "0x71C80B0259bDb6b1d4B528143d4c38944AE598c9"

	h.Ledger.CreditAvailable(userID, decimal.NewFromFloat(200.00))

	// Simulate RPC timeout on broadcast
	h.HotWallet.TimeoutOnNext = true

	_, err := h.Ledger.RequestWithdrawal(ctx, h.Bus, tenantID, userID, decimal.NewFromFloat(50.00), toAddress, "timeout@zentrix.local")
	if err != nil {
		t.Fatal(err)
	}

	// Should emit BROADCAST but NOT CONFIRMED or FAILED yet
	statusMsgs, err := h.WaitForMessages(contracts.TopicWithdrawalsStatusUpdated, 1, 1*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	time.Sleep(50 * time.Millisecond)

	var lastStatus contracts.WithdrawalStatusUpdateEvent
	_ = json.Unmarshal(statusMsgs[0].Payload, &lastStatus)
	if lastStatus.Status != contracts.WithdrawalStatusBroadcast {
		t.Errorf("expected status %s during timeout/in-flight, got %s", contracts.WithdrawalStatusBroadcast, lastStatus.Status)
	}

	// Balance remains frozen pending confirmation worker polling
	avail, frozen := h.Ledger.GetBalance(userID)
	if !avail.Equal(decimal.NewFromFloat(150.00)) {
		t.Errorf("expected available 150.00, got %s", avail)
	}
	if !frozen.Equal(decimal.NewFromFloat(50.00)) {
		t.Errorf("expected frozen 50.00 held pending confirmation, got %s", frozen)
	}
}

func TestChoreography_WithdrawalConcurrency_ZeroDoubleSpendingUnderRace(t *testing.T) {
	h := harness.NewE2EHarness()
	ctx := context.Background()

	tenantID := uuid.New()
	userID := uuid.New()
	toAddress := "0x71C80B0259bDb6b1d4B528143d4c38944AE598c9"

	wID := uuid.New()
	sharedIdempotencyKey := fmt.Sprintf("race_%s", wID.String())

	// Spawn 25 concurrent goroutines publishing the identical withdrawal request event
	goroutineCount := 25
	var wg sync.WaitGroup
	wg.Add(goroutineCount)

	for i := 0; i < goroutineCount; i++ {
		go func() {
			defer wg.Done()
			ev := &contracts.WithdrawalRequestEvent{
				WithdrawalID:   wID,
				TenantID:       tenantID,
				TenantUserID:   userID,
				RecipientEmail: "race@zentrix.local",
				ToAddress:      toAddress,
				Amount:         decimal.NewFromFloat(50.00),
				Fee:            decimal.NewFromFloat(0.20),
				ReceiveAmount:  decimal.NewFromFloat(49.80),
				Network:        contracts.NetworkBEP20,
				IdempotencyKey: sharedIdempotencyKey,
			}
			pl, _ := json.Marshal(ev)
			_ = h.Bus.Publish(ctx, contracts.TopicWithdrawalsRequested, wID.String(), pl)
		}()
	}
	wg.Wait()

	// Wait for processing
	time.Sleep(100 * time.Millisecond)

	// In the status topic, exactly ONE transaction lifecycle (1 BROADCAST + 1 CONFIRMED) must have been created
	statusUpdates, err := h.GetWithdrawalStatusUpdates()
	if err != nil {
		t.Fatal(err)
	}

	confirmedCount := 0
	for _, st := range statusUpdates {
		if st.WithdrawalID == wID && st.Status == contracts.WithdrawalStatusConfirmed {
			confirmedCount++
		}
	}

	if confirmedCount != 1 {
		t.Errorf("expected exactly 1 confirmed payout transaction under race condition, got %d", confirmedCount)
	}
}
