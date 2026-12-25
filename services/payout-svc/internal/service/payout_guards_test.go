package service

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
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
	if err := svc.ProcessWithdrawalRequest(context.Background(), repo.Request(req)); err != nil {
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
	if err := svc.ProcessWithdrawalRequest(context.Background(), repo.Request(req)); err != nil {
		t.Fatal(err)
	}
	if signs != 1 {
		t.Fatalf("signed %d txs, want 1", signs)
	}
}

func TestProcessWithdrawal_QueuesOverDailyLimit(t *testing.T) {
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
	if err := svc.ProcessWithdrawalRequest(context.Background(), repo.Request(over)); err != nil {
		t.Fatal(err)
	}
	queued, err := repo.FindByID(context.Background(), over.WithdrawalID)
	if err != nil || queued.Status != entity.StatusQueued || *queued.QueueReason != entity.QueueDailyLimit ||
		!queued.NextAttemptAt.Equal(now.Add(-dailyMargin).Truncate(24*time.Hour).Add(24*time.Hour+dailyMargin)) {
		t.Fatalf("payout over the daily limit = %+v %v", queued, err)
	}

	fits := makeWithdrawalRequest()
	fits.Amount = decimal.RequireFromString("50")
	fits.ReceiveAmount = decimal.RequireFromString("49.8")
	if err := svc.ProcessWithdrawalRequest(context.Background(), repo.Request(fits)); err != nil {
		t.Fatal(err)
	}
	if signs != 1 {
		t.Fatalf("signed %d txs, want 1 (only the payout that fits)", signs)
	}
}

// An amount above the whole daily limit can never be sent, so waiting for tomorrow would only delay the refund.
func TestProcessWithdrawal_RefusesAboveTheWholeDailyLimit(t *testing.T) {
	repo, signs := testutil.NewMockPayoutRepository(), 0
	svc := newLimitedPayoutService(repo, countingChain(&signs), &mockOutboxRepository{}, "1000", "99")
	req := makeWithdrawalRequest() // 100
	if err := svc.ProcessWithdrawalRequest(context.Background(), repo.Request(req)); err != nil {
		t.Fatal(err)
	}
	if r := failedReason(t, repo, req.WithdrawalID); !strings.HasPrefix(r, reasonAboveMax) || signs != 0 {
		t.Fatalf("reason = %q, signs = %d", r, signs)
	}
}

func TestProcessWithdrawal_Sanctions(t *testing.T) {
	repo, signs, outbox := testutil.NewMockPayoutRepository(), 0, &mockOutboxRepository{}
	chain := countingChain(&signs)
	svc := newTestPayoutService(repo, chain, outbox)
	req := repo.Request(makeWithdrawalRequest())

	chain.screenErr = errors.New("rpc down")
	err := svc.ProcessWithdrawalRequest(context.Background(), req)
	if retry := (*database.RetryAfterError)(nil); !errors.As(err, &retry) || !errors.Is(err, contracts.ErrChainRead) || signs != 0 || len(outbox.saved) != 0 {
		t.Fatalf("an unreadable oracle must be retried without signing or refunding: err=%v signs=%d events=%d", err, signs, len(outbox.saved))
	}

	chain.screenErr, chain.sanctioned = nil, true
	if err := svc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if r := failedReason(t, repo, req.WithdrawalID); r != reasonSanctioned || signs != 0 {
		t.Fatalf("reason = %q, signs = %d", r, signs)
	}
	var alert contracts.NotificationEvent
	if len(outbox.saved) != 2 || json.Unmarshal(outbox.saved[0].Payload, &alert) != nil || alert.Channel != contracts.ChannelAdminAlert {
		t.Fatalf("want one admin alert and one refund, got %+v", outbox.saved)
	}
}

func TestProcessWithdrawal_RejectsMoreThanSixDecimals(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	signs := 0
	svc := newTestPayoutService(repo, countingChain(&signs), &mockOutboxRepository{})

	req := makeWithdrawalRequest()
	req.Amount = decimal.RequireFromString("10.0000004")
	req.ReceiveAmount = decimal.RequireFromString("9.8000004")
	if err := svc.ProcessWithdrawalRequest(context.Background(), repo.Request(req)); err != nil {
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
	if err := svc.ProcessWithdrawalRequest(context.Background(), repo.Request(makeWithdrawalRequest())); err != nil {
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

func TestProcessWithdrawal_UnreadableWithdrawalIsRetriedNotPaid(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	signs := 0
	svc := newTestPayoutService(repo, countingChain(&signs), &mockOutboxRepository{})
	repo.FailWithdrawal = errors.New("db down")
	if err := svc.ProcessWithdrawalRequest(context.Background(), makeWithdrawalRequest()); err == nil || signs != 0 {
		t.Fatalf("err = %v, signs = %d; want a retry without signing", err, signs)
	}
}

func TestCheckRefund(t *testing.T) {
	now := time.Now().UTC()
	expired, open := now.Add(-time.Hour), now.Add(time.Hour)
	rpcDown := errors.New("rpc down")
	ok := blockchain.Receipt{Found: true, Success: true, BlockNumber: 119, CurrentBlock: 120}
	reverted := blockchain.Receipt{Found: true, BlockNumber: 100, CurrentBlock: 120}
	for name, tc := range map[string]struct {
		status    string
		noHash    bool
		noExpiry  bool
		expires   time.Time
		receipt   blockchain.Receipt
		rerr      error
		paid      bool
		asOf      time.Time
		vaultErr  error
		code      string
		mayInsist bool
		fail      bool
		vault     *blockchain.Vault // nil means testVault
	}{
		"unknown payout":                           {code: contracts.ChainNoPayoutRecord, mayInsist: true},
		"confirmed":                                {status: "CONFIRMED", code: contracts.ChainTransferPaid},
		"in progress":                              {status: "BROADCAST", expires: expired, asOf: now, code: contracts.ChainTransferCanLand},
		"never signed":                             {status: "NEEDS_REVIEW", noHash: true, asOf: now},
		"never signed, but paid":                   {status: "NEEDS_REVIEW", noHash: true, asOf: now, paid: true, code: contracts.ChainTransferPaid},
		"succeeded on chain":                       {status: "NEEDS_REVIEW", expires: open, receipt: ok, code: contracts.ChainTransferPaid},
		"reverted":                                 {status: "NEEDS_REVIEW", expires: open, receipt: reverted, asOf: now},
		"reverted, paid by another":                {status: "NEEDS_REVIEW", expires: open, receipt: reverted, asOf: now, paid: true, code: contracts.ChainTransferPaid},
		"before the deadline":                      {status: "NEEDS_REVIEW", expires: open, asOf: now, code: contracts.ChainTransferCanLand},
		"before the deadline, rpc down":            {status: "NEEDS_REVIEW", expires: open, rerr: rpcDown, vaultErr: rpcDown, code: contracts.ChainTransferCanLand},
		"expired, final block too old":             {status: "NEEDS_REVIEW", expires: expired, asOf: expired, code: contracts.ChainTransferCanLand},
		"expired and unpaid":                       {status: "NEEDS_REVIEW", expires: expired, asOf: now},
		"expired, receipt pruned, paid":            {status: "NEEDS_REVIEW", expires: expired, asOf: now, paid: true, code: contracts.ChainTransferPaid},
		"expired, receipt unreadable":              {status: "NEEDS_REVIEW", expires: expired, rerr: rpcDown, asOf: now},
		"expired, vault unreadable":                {status: "NEEDS_REVIEW", expires: expired, vaultErr: rpcDown, fail: true},
		"no recorded deadline":                     {status: "NEEDS_REVIEW", noExpiry: true, asOf: now, code: contracts.ChainTransferCanLand},
		"vault unknown, open":                      {status: "NEEDS_REVIEW", expires: open, vault: &blockchain.Vault{}, asOf: now, code: contracts.ChainTransferCanLand},
		"vault unknown, expired":                   {status: "NEEDS_REVIEW", expires: expired, vault: &blockchain.Vault{}, asOf: now, code: contracts.ChainVaultUnverifiable, mayInsist: true},
		"vault unknown, configured one paid":       {status: "NEEDS_REVIEW", expires: expired, vault: &blockchain.Vault{}, asOf: now, paid: true, code: contracts.ChainTransferPaid},
		"vault unknown, configured one unreadable": {status: "NEEDS_REVIEW", expires: expired, vault: &blockchain.Vault{}, vaultErr: rpcDown, code: contracts.ChainVaultUnverifiable, mayInsist: true},
		"other chain, same address paid":           {status: "NEEDS_REVIEW", expires: expired, vault: &blockchain.Vault{ChainID: 56, Address: testVault.Address}, asOf: now, paid: true, code: contracts.ChainVaultUnverifiable, mayInsist: true},
		"vault unknown, succeeded":                 {status: "NEEDS_REVIEW", expires: expired, vault: &blockchain.Vault{}, receipt: ok, code: contracts.ChainTransferPaid},
		"other chain, expired":                     {status: "NEEDS_REVIEW", expires: expired, vault: &blockchain.Vault{ChainID: 56, Address: testVault.Address}, asOf: now, code: contracts.ChainVaultUnverifiable, mayInsist: true},
		"refunded on rejection, open":              {status: "FAILED", expires: open, asOf: now, code: contracts.ChainTransferCanLand},
		"refunded on rejection, expired":           {status: "FAILED", expires: expired, asOf: now},
	} {
		t.Run(name, func(t *testing.T) {
			repo, id := testutil.NewMockPayoutRepository(), uuid.New()
			if tc.status != "" {
				p := &entity.TrackedPayout{WithdrawalID: id, Status: tc.status, TxHash: "0xabc", BroadcastAt: now.Add(-3 * time.Hour), ExpiresAt: &tc.expires}
				vault := testVault
				if tc.vault != nil {
					vault = *tc.vault
				}
				if vault.ChainID != 0 {
					p.VaultAddress, p.ChainID = vault.Address.Hex(), vault.ChainID
				}
				if tc.noHash {
					p.TxHash = ""
				}
				if tc.noExpiry || tc.noHash {
					p.ExpiresAt = nil
				}
				repo.SetPayout(p)
			}
			chain := &mockChainClient{vaultPaid: tc.paid, vaultAsOf: tc.asOf, vaultErr: tc.vaultErr, getReceiptFn: func(context.Context, string) (blockchain.Receipt, error) {
				return tc.receipt, tc.rerr
			}}
			check, err := newTestPayoutService(repo, chain, &mockOutboxRepository{}).CheckRefund(context.Background(), id)
			if (err != nil) != tc.fail || errors.Is(err, contracts.ErrChainRead) != tc.fail || check.Code != tc.code || check.Overridable != tc.mayInsist || (check.Reason == "") != (tc.code == "") {
				t.Fatalf("got %+v err=%v", check, err)
			}
		})
	}
}

func TestCheckPayment(t *testing.T) {
	const to = "0x1111111111111111111111111111111111111111"
	id := uuid.New()
	dec := decimal.RequireFromString
	good := blockchain.PaidOut{Vault: testVault, PayoutID: blockchain.PayoutID(id), Recipient: common.HexToAddress(to), GrossAmount: dec("60"), NetAmount: dec("59.8")}
	receipt := func(change func(*blockchain.PaidOut)) blockchain.Receipt {
		p := good
		if change != nil {
			change(&p)
		}
		return blockchain.Receipt{Found: true, Success: true, BlockNumber: 100, CurrentBlock: 120, Payouts: []blockchain.PaidOut{p}}
	}
	fresh, reverted, bare := receipt(nil), receipt(nil), receipt(nil)
	fresh.CurrentBlock, reverted.Success, bare.Payouts = 101, false, nil
	for name, tc := range map[string]struct {
		receipt blockchain.Receipt
		err     error
		status  string
		code    string
		insist  bool
	}{
		"paid":                          {receipt: receipt(nil)},
		"paid, still tracked":           {receipt: receipt(nil), status: "BROADCAST"},
		"not on chain":                  {code: contracts.ChainTransactionNotFound, insist: true},
		"not on chain, still tracked":   {status: "BROADCAST", code: contracts.ChainTransferCanLand},
		"chain down before deadline":    {status: "NEEDS_REVIEW", err: errors.New("rpc down"), code: contracts.ChainTransferCanLand},
		"reverted":                      {receipt: reverted, code: contracts.ChainTransactionFailed},
		"not final":                     {receipt: fresh, code: contracts.ChainTransactionNotFinal},
		"no vault event":                {receipt: bare, code: contracts.ChainPaymentMismatch, insist: true},
		"no vault event, before expiry": {receipt: bare, status: "NEEDS_REVIEW", code: contracts.ChainTransferCanLand},
		"forged vault event":            {receipt: receipt(func(p *blockchain.PaidOut) { p.Vault = otherVault }), code: contracts.ChainPaymentMismatch, insist: true},
		"same vault, other chain":       {receipt: receipt(func(p *blockchain.PaidOut) { p.Vault.ChainID = 56 }), code: contracts.ChainPaymentMismatch, insist: true},
		"other withdrawal":              {receipt: receipt(func(p *blockchain.PaidOut) { p.PayoutID = blockchain.PayoutID(uuid.New()) }), code: contracts.ChainPaymentMismatch, insist: true},
		"other address":                 {receipt: receipt(func(p *blockchain.PaidOut) { p.Recipient[0]++ }), code: contracts.ChainPaymentMismatch, insist: true},
		"other net amount":              {receipt: receipt(func(p *blockchain.PaidOut) { p.NetAmount = dec("59") }), code: contracts.ChainPaymentMismatch, insist: true},
		"other gross amount":            {receipt: receipt(func(p *blockchain.PaidOut) { p.GrossAmount = dec("61") }), code: contracts.ChainPaymentMismatch, insist: true},
		"chain unreadable":              {err: errors.New("rpc down")},
	} {
		t.Run(name, func(t *testing.T) {
			repo := testutil.NewMockPayoutRepository()
			repo.Request(&entity.WithdrawalRequestEvent{WithdrawalID: id, ToAddress: to, Amount: dec("60"), Fee: dec("0.2"), ReceiveAmount: dec("59.8")})
			if tc.status != "" {
				expires := time.Now().Add(time.Hour)
				repo.SetPayout(&entity.TrackedPayout{WithdrawalID: id, Status: tc.status, TxHash: "0xown", ExpiresAt: &expires})
			}
			chain := &mockChainClient{getReceiptFn: func(context.Context, string) (blockchain.Receipt, error) { return tc.receipt, tc.err }}
			check, err := newTestPayoutService(repo, chain, &mockOutboxRepository{}).CheckPayment(context.Background(), id, "0xabc")
			if check.Code != tc.code || check.Overridable != tc.insist || (err != nil) != (tc.err != nil && tc.code == "") {
				t.Fatalf("got %+v err=%v", check, err)
			}
			if (check.Block == 100) != (tc.code == "" && err == nil) {
				t.Fatalf("block = %d", check.Block)
			}
		})
	}
}

func TestCheckPayment_AfterAVaultChange(t *testing.T) {
	const to = "0x1111111111111111111111111111111111111111"
	id, dec, gone := uuid.New(), decimal.RequireFromString, time.Now().Add(-time.Hour)
	event := blockchain.PaidOut{Vault: otherVault, PayoutID: blockchain.PayoutID(id), Recipient: common.HexToAddress(to), GrossAmount: dec("60"), NetAmount: dec("59.8")}
	mined := blockchain.Receipt{Found: true, Success: true, BlockNumber: 100, CurrentBlock: 120, Payouts: []blockchain.PaidOut{event}}
	for name, tc := range map[string]struct {
		signedFor blockchain.Vault
		hash      string
		receipt   blockchain.Receipt
		rerr      error
		code      string
		vaultSays string
	}{
		"paid by the vault it was signed for": {signedFor: otherVault, hash: "0xother", receipt: mined},
		"our own hash, vault not recorded":    {hash: "0xOWN", receipt: mined},
		"foreign hash, vault not recorded":    {hash: "0xother", receipt: mined, code: contracts.ChainPaymentMismatch, vaultSays: "nothing"},
		"never paid by the current vault":     {signedFor: testVault, hash: "0xother", receipt: mined, code: contracts.ChainPaymentMismatch, vaultSays: "false"},
		"receipt pruned, vault paid":          {signedFor: otherVault, hash: "0xown", code: contracts.ChainTransactionNotFound, vaultSays: "true"},
		"receipt unreadable, vault paid":      {signedFor: otherVault, hash: "0xown", rerr: errors.New("rpc down"), vaultSays: "true"},
		"signed on another chain":             {signedFor: blockchain.Vault{ChainID: 56, Address: testVault.Address}, hash: "0xown", code: contracts.ChainVaultUnverifiable, vaultSays: "nothing"},
	} {
		t.Run(name, func(t *testing.T) {
			repo := testutil.NewMockPayoutRepository()
			repo.Request(&entity.WithdrawalRequestEvent{WithdrawalID: id, ToAddress: to, Amount: dec("60"), Fee: dec("0.2"), ReceiveAmount: dec("59.8")})
			p := &entity.TrackedPayout{WithdrawalID: id, Status: "NEEDS_REVIEW", TxHash: "0xown", ExpiresAt: &gone, ChainID: tc.signedFor.ChainID}
			if p.ChainID != 0 {
				p.VaultAddress = tc.signedFor.Address.Hex()
			}
			repo.SetPayout(p)
			chain := &mockChainClient{
				getReceiptFn: func(context.Context, string) (blockchain.Receipt, error) { return tc.receipt, tc.rerr },
				vaultFn: func(_ context.Context, v blockchain.Vault) (bool, time.Time, error) {
					return v == otherVault, time.Now(), nil
				},
			}
			check, err := newTestPayoutService(repo, chain, &mockOutboxRepository{}).CheckPayment(context.Background(), id, tc.hash)
			if check.Code != tc.code || check.Overridable != (tc.code != "") || errors.Is(err, contracts.ErrChainRead) != (tc.rerr != nil) {
				t.Fatalf("got %+v err=%v", check, err)
			}
			says := ""
			if check.VaultPaid != nil {
				says = strconv.FormatBool(*check.VaultPaid)
			} else if tc.vaultSays == "nothing" {
				says = "nothing"
			}
			if says != tc.vaultSays {
				t.Fatalf("vault says %q, want %q", says, tc.vaultSays)
			}
		})
	}
}

// A node that never answers must not hide that our own transfer can still land, nor use up the caller's budget.
func TestChainChecks_HangingNode(t *testing.T) {
	hang := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	chain := &mockChainClient{
		getReceiptFn: func(ctx context.Context, _ string) (blockchain.Receipt, error) {
			return blockchain.Receipt{}, hang(ctx)
		},
		vaultFn: func(ctx context.Context, _ blockchain.Vault) (bool, time.Time, error) {
			return false, time.Time{}, hang(ctx)
		},
	}
	for _, open := range []bool{true, false} {
		repo, id := testutil.NewMockPayoutRepository(), uuid.New()
		repo.Request(&entity.WithdrawalRequestEvent{WithdrawalID: id})
		expires := time.Now().Add(-time.Hour)
		if open {
			expires = time.Now().Add(time.Hour)
		}
		repo.SetPayout(&entity.TrackedPayout{WithdrawalID: id, Status: "NEEDS_REVIEW", TxHash: "0xown", ExpiresAt: &expires, VaultAddress: testVault.Address.Hex(), ChainID: testVault.ChainID})
		svc := newTestPayoutService(repo, chain, &mockOutboxRepository{}).(*payoutService)
		svc.receiptTimeout = 20 * time.Millisecond
		for name, run := range map[string]func(context.Context) (contracts.ChainCheck, error){
			"payment": func(ctx context.Context) (contracts.ChainCheck, error) { return svc.CheckPayment(ctx, id, "0xabc") },
			"refund":  func(ctx context.Context) (contracts.ChainCheck, error) { return svc.CheckRefund(ctx, id) },
		} {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			check, err := run(ctx)
			if ctx.Err() != nil {
				t.Fatalf("%s used the whole budget", name)
			}
			cancel()
			if open && (err != nil || check.Code != contracts.ChainTransferCanLand || check.Overridable) {
				t.Fatalf("%s: got %+v err=%v", name, check, err)
			}
			if !open && !errors.Is(err, contracts.ErrChainRead) {
				t.Fatalf("%s: err = %v, want an unreadable chain", name, err)
			}
		}
	}
}

func TestChainChecks_UnreadablePayoutIsNotAnUnreadableChain(t *testing.T) {
	repo, id := testutil.NewMockPayoutRepository(), uuid.New()
	repo.Request(&entity.WithdrawalRequestEvent{WithdrawalID: id})
	repo.FailFindByID = errors.New("db down")
	chain := &mockChainClient{getReceiptFn: func(context.Context, string) (blockchain.Receipt, error) {
		t.Error("the chain was asked before the payout was known")
		return blockchain.Receipt{}, nil
	}}
	svc := newTestPayoutService(repo, chain, &mockOutboxRepository{})
	_, perr := svc.CheckPayment(context.Background(), id, "0xabc")
	_, rerr := svc.CheckRefund(context.Background(), id)
	for _, err := range []error{perr, rerr} {
		if err == nil || errors.Is(err, contracts.ErrChainRead) {
			t.Fatalf("err = %v, want one that nobody can override", err)
		}
	}
}

func TestVaultUnknown_UnpaidAnswerIsShownButNeverRefunds(t *testing.T) {
	old, repo := time.Now().UTC().Add(-8*24*time.Hour), testutil.NewMockPayoutRepository()
	p := &entity.TrackedPayout{WithdrawalID: uuid.New(), Status: contracts.WithdrawalStatusBroadcast, TxHash: "0xold", BroadcastAt: old, UpdatedAt: old}
	repo.SetPayout(p)
	receipt, asked := blockchain.Receipt{}, 0
	chain := &mockChainClient{
		getReceiptFn: func(context.Context, string) (blockchain.Receipt, error) { return receipt, nil },
		vaultFn: func(_ context.Context, v blockchain.Vault) (bool, time.Time, error) {
			asked++
			if v != testVault {
				t.Errorf("asked %v", v)
			}
			return false, time.Now(), nil
		},
	}
	svc, ctx := newTestPayoutService(repo, chain, &mockOutboxRepository{}), context.Background()
	for _, r := range []blockchain.Receipt{{}, {Found: true, BlockNumber: 100, CurrentBlock: 120}} {
		receipt, asked = r, 0
		p.Status, p.UpdatedAt = contracts.WithdrawalStatusBroadcast, old
		repo.SetPayout(p)
		svc.CheckPendingConfirmations(ctx)
		got, err := repo.FindByID(ctx, p.WithdrawalID)
		if err != nil || got.Status != contracts.WithdrawalStatusNeedsReview || asked != 0 {
			t.Fatalf("status %+v, vault asked %d times, err %v", got, asked, err)
		}
		check, err := svc.CheckRefund(ctx, p.WithdrawalID)
		if err != nil || check.Code != contracts.ChainVaultUnverifiable || check.VaultPaid == nil || *check.VaultPaid || !strings.Contains(check.Reason, "proves nothing") {
			t.Fatalf("%+v %v", check, err)
		}
	}
}
