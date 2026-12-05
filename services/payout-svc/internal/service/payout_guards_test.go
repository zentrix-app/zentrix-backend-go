package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/blockchain"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/testutil"
)

func newLimitedPayoutService(repo *testutil.MockPayoutRepository, chain blockchain.ChainClient, outbox *mockOutboxRepository, max, daily string) PayoutService {
	topics := Topics{Status: contracts.TopicWithdrawalsStatusUpdated, Notification: contracts.TopicNotificationEvents}
	return NewPayoutService(repo, outbox, chain, topics, 15, 2*time.Hour, logger.NewNopLogger(),
		WithLimits(Limits{MaxPerPayout: decimal.RequireFromString(max), Daily: decimal.RequireFromString(daily)}))
}

// countingChain counts signatures so tests can assert nothing was signed.
func countingChain(signs *int) *mockChainClient {
	return &mockChainClient{signFn: func(context.Context, string, decimal.Decimal) (*blockchain.SignedTx, error) {
		*signs++
		return &blockchain.SignedTx{Hash: "0xsigned"}, nil
	}}
}

func failedReason(t *testing.T, repo *testutil.MockPayoutRepository, id uuid.UUID) string {
	t.Helper()
	p, err := repo.FindByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != contracts.WithdrawalStatusFailed {
		t.Fatalf("status = %s, want FAILED", p.Status)
	}
	if p.FailureReason == nil {
		t.Fatal("missing failure reason")
	}
	return *p.FailureReason
}

func TestProcessWithdrawal_RejectsAboveMaxWithoutSigning(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	signs := 0
	outbox := &mockOutboxRepository{}
	svc := newLimitedPayoutService(repo, countingChain(&signs), outbox, "1000", "5000")

	req := makeWithdrawalRequest()
	req.Amount = decimal.RequireFromString("1000.2")
	req.ReceiveAmount = decimal.RequireFromString("1000")
	if err := svc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if signs != 0 {
		t.Fatalf("signed %d txs, want 0", signs)
	}
	if r := failedReason(t, repo, req.WithdrawalID); !strings.HasPrefix(r, reasonAboveMax) {
		t.Fatalf("reason = %q", r)
	}
	var ev contracts.WithdrawalStatusUpdateEvent
	_ = json.Unmarshal(outbox.saved[0].Payload, &ev)
	if ev.Status != contracts.WithdrawalStatusFailed || ev.TxHash != nil {
		t.Fatalf("event = %+v, want FAILED without tx hash", ev)
	}
}

func TestProcessWithdrawal_AllowsExactlyMax(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	signs := 0
	svc := newLimitedPayoutService(repo, countingChain(&signs), &mockOutboxRepository{}, "1000", "5000")

	req := makeWithdrawalRequest()
	req.Amount = decimal.RequireFromString("1000")
	req.ReceiveAmount = decimal.RequireFromString("999.8")
	if err := svc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if signs != 1 {
		t.Fatalf("signed %d txs, want 1", signs)
	}
}

func TestProcessWithdrawal_RejectsOverDailyLimit(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	now := time.Now().UTC()
	seed := func(amount, status string, at time.Time) {
		repo.SetPayout(&entity.TrackedPayout{
			WithdrawalID: uuid.New(), Amount: decimal.RequireFromString(amount), TxHash: "0x" + uuid.NewString(),
			Status: status, BroadcastAt: at, UpdatedAt: at,
		})
	}
	seed("1000", contracts.WithdrawalStatusConfirmed, now)
	seed("1000", contracts.WithdrawalStatusConfirmed, now)
	seed("1000", contracts.WithdrawalStatusBroadcast, now)
	seed("1000", contracts.WithdrawalStatusNeedsReview, now)
	seed("950", contracts.WithdrawalStatusConfirmed, now)
	// Neither a FAILED payout nor yesterday's counts toward today's limit.
	seed("1000", contracts.WithdrawalStatusFailed, now)
	seed("1000", contracts.WithdrawalStatusConfirmed, now.Truncate(24*time.Hour).Add(-time.Minute))

	signs := 0
	svc := newLimitedPayoutService(repo, countingChain(&signs), &mockOutboxRepository{}, "1000", "5000")

	over := makeWithdrawalRequest() // 100 on top of 4950
	if err := svc.ProcessWithdrawalRequest(context.Background(), over); err != nil {
		t.Fatal(err)
	}
	if r := failedReason(t, repo, over.WithdrawalID); r != reasonDailyLimit {
		t.Fatalf("reason = %q", r)
	}

	fits := makeWithdrawalRequest()
	fits.Amount = decimal.RequireFromString("50")
	fits.ReceiveAmount = decimal.RequireFromString("49.8")
	if err := svc.ProcessWithdrawalRequest(context.Background(), fits); err != nil {
		t.Fatal(err)
	}
	if signs != 1 {
		t.Fatalf("signed %d txs, want 1 (only the payout that fits)", signs)
	}
}

func TestProcessWithdrawal_RejectsMoreThanSixDecimals(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	signs := 0
	svc := newTestPayoutService(repo, countingChain(&signs), &mockOutboxRepository{})

	req := makeWithdrawalRequest()
	req.Amount = decimal.RequireFromString("10.0000004")
	req.ReceiveAmount = decimal.RequireFromString("9.8000004")
	if err := svc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if signs != 0 {
		t.Fatalf("signed %d txs, want 0", signs)
	}
	if r := failedReason(t, repo, req.WithdrawalID); r != reasonInvalidScale {
		t.Fatalf("reason = %q", r)
	}
}

func TestProcessWithdrawal_SignsUnderSignerLock(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	svc := newTestPayoutService(repo, &mockChainClient{}, &mockOutboxRepository{})
	if err := svc.ProcessWithdrawalRequest(context.Background(), makeWithdrawalRequest()); err != nil {
		t.Fatal(err)
	}
	if repo.SignerLockCalls != 1 {
		t.Fatalf("signer lock taken %d times, want 1", repo.SignerLockCalls)
	}
}

func TestCheckPending_MinedReceiptPastTimeoutKeepsWaiting(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	confs := int64(5)
	chain := &mockChainClient{getReceiptFn: func(context.Context, string) (blockchain.Receipt, error) {
		return blockchain.Receipt{Found: true, Success: true, BlockNumber: 1000, CurrentBlock: 1000 + confs}, nil
	}}
	outbox := &mockOutboxRepository{}
	svc := newTestPayoutService(repo, chain, outbox)

	wID := uuid.New()
	old := time.Now().UTC().Add(-3 * time.Hour)
	repo.SetPayout(&entity.TrackedPayout{
		WithdrawalID: wID, Status: contracts.WithdrawalStatusBroadcast, TxHash: "0xmined",
		BroadcastAt: old, UpdatedAt: old,
	})

	svc.CheckPendingConfirmations(context.Background())
	p, _ := repo.FindByID(context.Background(), wID)
	if p.Status != contracts.WithdrawalStatusBroadcast {
		t.Fatalf("status = %s, want BROADCAST while confirming", p.Status)
	}
	if len(outbox.saved) != 0 {
		t.Fatalf("emitted %d events, want none", len(outbox.saved))
	}

	confs = 15
	p.UpdatedAt = old
	repo.SetPayout(p)
	svc.CheckPendingConfirmations(context.Background())
	p, _ = repo.FindByID(context.Background(), wID)
	if p.Status != contracts.WithdrawalStatusConfirmed {
		t.Fatalf("status = %s, want CONFIRMED at full depth", p.Status)
	}
}

func TestNotifications_UseOwnOutboxAndCarryTenant(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	receipt := blockchain.Receipt{Found: true, Success: true, BlockNumber: 1000, CurrentBlock: 1020}
	chain := &mockChainClient{getReceiptFn: func(context.Context, string) (blockchain.Receipt, error) { return receipt, nil }}
	outbox := &mockOutboxRepository{}
	svc := newTestPayoutService(repo, chain, outbox)

	tenantID, userID := uuid.New(), uuid.New()
	now := time.Now().UTC()
	confirmed := &entity.TrackedPayout{
		WithdrawalID: uuid.New(), TenantID: tenantID, TenantUserID: userID, RecipientEmail: "a@example.com",
		Status: contracts.WithdrawalStatusBroadcast, TxHash: "0xok", BroadcastAt: now, UpdatedAt: now.Add(-time.Minute),
	}
	repo.SetPayout(confirmed)
	svc.CheckPendingConfirmations(context.Background())

	receipt = blockchain.Receipt{Found: false}
	lost := &entity.TrackedPayout{
		WithdrawalID: uuid.New(), TenantID: tenantID, TenantUserID: userID,
		Status: contracts.WithdrawalStatusBroadcast, TxHash: "0xlost", BroadcastAt: now.Add(-3 * time.Hour), UpdatedAt: now.Add(-time.Minute),
	}
	repo.SetPayout(lost)
	svc.CheckPendingConfirmations(context.Background())

	templates := map[contracts.TemplateID]bool{}
	for _, msg := range outbox.saved {
		switch msg.Topic {
		case contracts.TopicWithdrawalsStatusUpdated:
			if msg.Service != contracts.ServicePayout {
				t.Errorf("status event in outbox %q, want %q", msg.Service, contracts.ServicePayout)
			}
		case contracts.TopicNotificationEvents:
			if msg.Service != NotificationOutboxService {
				t.Errorf("notification in outbox %q, want %q", msg.Service, NotificationOutboxService)
			}
			var ev contracts.NotificationEvent
			if err := json.Unmarshal(msg.Payload, &ev); err != nil {
				t.Fatal(err)
			}
			templates[ev.Template] = true
			if ev.Data["tenant_id"] != tenantID.String() || ev.Data["tenant_user_id"] != userID.String() {
				t.Errorf("%s data missing tenant routing: %v", ev.Template, ev.Data)
			}
		}
	}
	if !templates[contracts.TemplatePayoutReceipt] || !templates[contracts.TemplateAdminAlert] {
		t.Fatalf("templates = %v, want receipt and admin alert", templates)
	}
}
