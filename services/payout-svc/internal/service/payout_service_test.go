package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

var (
	testVault  = blockchain.Vault{ChainID: 97, Address: common.HexToAddress("0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")}
	otherVault = blockchain.Vault{ChainID: 97, Address: common.HexToAddress("0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")}
)

type mockChainClient struct {
	vaultFn      func(ctx context.Context, vault blockchain.Vault) (bool, time.Time, error)
	signFn       func(ctx context.Context, toAddress string, amount decimal.Decimal) (*blockchain.SignedTx, error)
	broadcastFn  func(ctx context.Context, tx *blockchain.SignedTx) error
	getReceiptFn func(ctx context.Context, txHash string) (blockchain.Receipt, error)
	balanceFn    func(ctx context.Context) (decimal.Decimal, decimal.Decimal, error)
	lastPayout   *blockchain.PayoutRequest
	vaultPaid    bool
	vaultAsOf    time.Time
	vaultErr     error
	sanctioned   bool
	screenErr    error
}

func (m *mockChainClient) VaultPaused(context.Context) (bool, error) { return false, nil }

func (m *mockChainClient) VaultAvailable(context.Context) (decimal.Decimal, error) {
	return decimal.NewFromInt(1_000_000), nil
}

func (m *mockChainClient) VaultDailyRemaining(context.Context) (decimal.Decimal, error) {
	return decimal.NewFromInt(1_000_000), nil
}

func (m *mockChainClient) IsSanctioned(context.Context, common.Address) (bool, error) {
	return m.sanctioned, m.screenErr
}

func (m *mockChainClient) SignTransfer(ctx context.Context, toAddress string, amount decimal.Decimal) (*blockchain.SignedTx, error) {
	if m.signFn != nil {
		return m.signFn(ctx, toAddress, amount)
	}
	return &blockchain.SignedTx{Hash: "0x1234567890abcdef"}, nil
}

func (m *mockChainClient) SignPayout(ctx context.Context, req blockchain.PayoutRequest) (*blockchain.SignedTx, error) {
	m.lastPayout = &req
	tx, err := m.SignTransfer(ctx, req.ToAddress, req.NetAmount)
	if tx != nil {
		tx.Vault = m.Vault()
	}
	return tx, err
}

func (m *mockChainClient) Vault() blockchain.Vault { return testVault }

func (m *mockChainClient) Broadcast(ctx context.Context, tx *blockchain.SignedTx) error {
	if m.broadcastFn != nil {
		return m.broadcastFn(ctx, tx)
	}
	return nil
}

func (m *mockChainClient) GetReceipt(ctx context.Context, txHash string) (blockchain.Receipt, error) {
	if m.getReceiptFn != nil {
		return m.getReceiptFn(ctx, txHash)
	}
	return blockchain.Receipt{Found: true, Success: true, BlockNumber: 100, CurrentBlock: 120}, nil
}

func (m *mockChainClient) VaultPaid(ctx context.Context, vault blockchain.Vault, _ uuid.UUID, _ int64) (bool, time.Time, error) {
	if m.vaultFn != nil {
		return m.vaultFn(ctx, vault)
	}
	return m.vaultPaid, m.vaultAsOf, m.vaultErr
}

func (m *mockChainClient) GetHotWalletBalance(ctx context.Context) (decimal.Decimal, decimal.Decimal, error) {
	if m.balanceFn != nil {
		return m.balanceFn(ctx)
	}
	return decimal.RequireFromString("2.5"), decimal.RequireFromString("10000"), nil
}

type mockOutboxRepository struct {
	database.OutboxRepository
	saved []*database.OutboxMessage
}

func (m *mockOutboxRepository) Save(_ context.Context, _ database.DBTX, msg *database.OutboxMessage) error {
	m.saved = append(m.saved, msg)
	return nil
}

func (m *mockOutboxRepository) SaveBatch(_ context.Context, _ database.DBTX, msgs []*database.OutboxMessage) error {
	m.saved = append(m.saved, msgs...)
	return nil
}

func makeWithdrawalRequest() *entity.WithdrawalRequestEvent {
	return &entity.WithdrawalRequestEvent{
		WithdrawalID:   uuid.New(),
		TenantID:       uuid.MustParse("00000000-0000-0000-0000-000000000001"),
		TenantUserID:   uuid.MustParse("00000000-0000-0000-0000-000000000002"),
		RecipientEmail: "trader@example.com",
		ToAddress:      "0x1111111111111111111111111111111111111111",
		Amount:         decimal.RequireFromString("100.000000"),
		Fee:            decimal.RequireFromString("0.200000"),
		ReceiveAmount:  decimal.RequireFromString("99.800000"),
		Network:        "BEP20",
		IdempotencyKey: "idem-key-1",
	}
}

func newTestPayoutService(repo *testutil.MockPayoutRepository, chain blockchain.ChainClient, outbox database.OutboxRepository) PayoutService {
	topics := Topics{
		Status:       contracts.TopicWithdrawalsStatusUpdated,
		Notification: contracts.TopicNotificationEvents,
	}
	return NewPayoutService(repo, outbox, chain, topics, 15, 2*time.Hour, logger.NewNopLogger())
}

func TestPayoutService_ProcessWithdrawalRequest_Success(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	chain := &mockChainClient{}
	outbox := &mockOutboxRepository{}
	svc := newTestPayoutService(repo, chain, outbox)

	req := makeWithdrawalRequest()
	err := svc.ProcessWithdrawalRequest(context.Background(), repo.Request(req))
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}

	p, err := repo.FindByID(context.Background(), req.WithdrawalID)
	if err != nil {
		t.Fatalf("find payout: %v", err)
	}
	if p.Status != contracts.WithdrawalStatusBroadcast {
		t.Errorf("expected status BROADCAST, got %s", p.Status)
	}
	if p.TxHash != "0x1234567890abcdef" {
		t.Errorf("expected tx hash 0x1234567890abcdef, got %s", p.TxHash)
	}

	if len(outbox.saved) != 1 {
		t.Fatalf("expected 1 outbox message, got %d", len(outbox.saved))
	}
	if outbox.saved[0].Topic != contracts.TopicWithdrawalsStatusUpdated {
		t.Errorf("expected topic %s, got %s", contracts.TopicWithdrawalsStatusUpdated, outbox.saved[0].Topic)
	}
}

func TestPayoutService_ProcessWithdrawalRequest_DeadlineBeforeReview(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	chain := &mockChainClient{}
	svc := newTestPayoutService(repo, chain, &mockOutboxRepository{})

	before := time.Now()
	if err := svc.ProcessWithdrawalRequest(context.Background(), repo.Request(makeWithdrawalRequest())); err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if chain.lastPayout == nil || chain.lastPayout.Expiry == nil {
		t.Fatal("payout signed without a deadline")
	}
	deadline := time.Unix(chain.lastPayout.Expiry.Int64(), 0)
	// The tx must expire before the 2h confirmation timeout sends it to review.
	if !deadline.After(before) || !deadline.Before(before.Add(2*time.Hour)) {
		t.Errorf("deadline %s not within (now, now+timeout)", deadline)
	}
}

func TestPayoutService_ProcessWithdrawalRequest_DuplicateReplay(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	chain := &mockChainClient{}
	outbox := &mockOutboxRepository{}
	svc := newTestPayoutService(repo, chain, outbox)

	req := makeWithdrawalRequest()
	// Seed payout as already BROADCAST
	repo.SetPayout(&entity.TrackedPayout{
		WithdrawalID: req.WithdrawalID,
		Status:       contracts.WithdrawalStatusBroadcast,
		TxHash:       "0xalreadybroadcast",
		UpdatedAt:    time.Now().UTC(),
	})

	signCalled := false
	chain.signFn = func(ctx context.Context, toAddress string, amount decimal.Decimal) (*blockchain.SignedTx, error) {
		signCalled = true
		return nil, errors.New("should not sign again")
	}

	err := svc.ProcessWithdrawalRequest(context.Background(), repo.Request(req))
	if err != nil {
		t.Fatalf("expected nil error on duplicate delivery, got %v", err)
	}
	if signCalled {
		t.Fatal("sign should not be called for duplicate request")
	}
}

func TestPayoutService_ProcessWithdrawalRequest_ResumeAfterSign(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	chain := &mockChainClient{}
	outbox := &mockOutboxRepository{}
	svc := newTestPayoutService(repo, chain, outbox)

	req := makeWithdrawalRequest()
	// Seed payout as SIGNING with tx hash already committed
	repo.SetPayout(&entity.TrackedPayout{
		WithdrawalID: req.WithdrawalID,
		Status:       entity.StatusSigning,
		TxHash:       "0xcommittedhash",
		UpdatedAt:    time.Now().UTC(),
	})

	signCalled := false
	chain.signFn = func(ctx context.Context, toAddress string, amount decimal.Decimal) (*blockchain.SignedTx, error) {
		signCalled = true
		return nil, errors.New("should not sign again")
	}

	err := svc.ProcessWithdrawalRequest(context.Background(), repo.Request(req))
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if signCalled {
		t.Fatal("sign should not be called when hash already exists")
	}

	p, _ := repo.FindByID(context.Background(), req.WithdrawalID)
	if p.Status != contracts.WithdrawalStatusBroadcast {
		t.Errorf("expected status BROADCAST, got %s", p.Status)
	}
}

func TestPayoutService_ProcessWithdrawalRequest_SignError(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	chain := &mockChainClient{
		signFn: func(ctx context.Context, toAddress string, amount decimal.Decimal) (*blockchain.SignedTx, error) {
			return nil, fmt.Errorf("%w: bad split", blockchain.ErrUnpayable)
		},
	}
	outbox := &mockOutboxRepository{}
	svc := newTestPayoutService(repo, chain, outbox)

	req := makeWithdrawalRequest()
	err := svc.ProcessWithdrawalRequest(context.Background(), repo.Request(req))
	if err != nil {
		t.Fatalf("expected nil error (sign failure handled cleanly), got %v", err)
	}

	p, _ := repo.FindByID(context.Background(), req.WithdrawalID)
	if p.Status != contracts.WithdrawalStatusFailed {
		t.Errorf("expected status FAILED, got %s", p.Status)
	}
	if p.FailureReason == nil || *p.FailureReason != reasonSignFailed {
		t.Errorf("expected failure reason %s", reasonSignFailed)
	}
}

func TestPayoutService_ProcessWithdrawalRequest_NetworkRejected(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	chain := &mockChainClient{
		broadcastFn: func(ctx context.Context, tx *blockchain.SignedTx) error {
			return errors.New("insufficient funds for gas * price + value")
		},
	}
	outbox := &mockOutboxRepository{}
	svc := newTestPayoutService(repo, chain, outbox)

	req := makeWithdrawalRequest()
	err := svc.ProcessWithdrawalRequest(context.Background(), repo.Request(req))
	if err != nil {
		t.Fatalf("expected nil error (failure handled internally), got %v", err)
	}

	p, _ := repo.FindByID(context.Background(), req.WithdrawalID)
	if p.Status != contracts.WithdrawalStatusBroadcast || p.ExpiresAt == nil || p.ExpiresAt.Unix() != chain.lastPayout.Expiry.Int64() {
		t.Errorf("a signed payout must be tracked until its signed deadline, got %+v", p)
	}
}

func TestPayoutService_ProcessWithdrawalRequest_BroadcastUnknownError(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	chain := &mockChainClient{
		broadcastFn: func(ctx context.Context, tx *blockchain.SignedTx) error {
			return errors.New("rpc network timeout")
		},
	}
	outbox := &mockOutboxRepository{}
	svc := newTestPayoutService(repo, chain, outbox)

	req := makeWithdrawalRequest()
	err := svc.ProcessWithdrawalRequest(context.Background(), repo.Request(req))
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}

	// Must NOT fail or refund prematurely on unknown broadcast error!
	p, _ := repo.FindByID(context.Background(), req.WithdrawalID)
	if p.Status != contracts.WithdrawalStatusBroadcast {
		t.Errorf("expected status BROADCAST, got %s", p.Status)
	}
}

type nodeAnswer string

func (e nodeAnswer) Error() string { return string(e) }
func (nodeAnswer) ErrorCode() int  { return -32000 }

func TestPayoutService_RecordsWhyTheNodeRefusedTheTransfer(t *testing.T) {
	for want, err := range map[string]error{
		"":                  nil,
		entity.SendNoGas:    fmt.Errorf("send: %w", nodeAnswer("insufficient funds for gas * price + value: balance 600000000000000, tx cost 900000000000000")),
		entity.SendRejected: nodeAnswer("nonce too low"),
		entity.SendUnknown:  errors.New(`Post "https://rpc.example/secret-key": context deadline exceeded`),
	} {
		repo := testutil.NewMockPayoutRepository()
		chain := &mockChainClient{broadcastFn: func(context.Context, *blockchain.SignedTx) error { return err }}
		svc := newTestPayoutService(repo, chain, &mockOutboxRepository{})
		req := makeWithdrawalRequest()
		if err := svc.ProcessWithdrawalRequest(context.Background(), repo.Request(req)); err != nil {
			t.Fatal(err)
		}
		p, _ := repo.FindByID(context.Background(), req.WithdrawalID)
		got := ""
		if p.SendError != nil {
			got = *p.SendError
		}
		// Refused or not, the hash stays tracked and nothing is refunded yet.
		if got != want || p.Status != contracts.WithdrawalStatusBroadcast || p.TxHash == "" {
			t.Errorf("%v: send error %q, want %q; status %s", err, got, want, p.Status)
		}
	}
}

func TestPayoutService_CheckPendingConfirmations_Confirmed(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	chain := &mockChainClient{
		getReceiptFn: func(ctx context.Context, txHash string) (blockchain.Receipt, error) {
			return blockchain.Receipt{
				Found:        true,
				Success:      true,
				BlockNumber:  1000,
				CurrentBlock: 1020, // 20 confirmations >= 15
			}, nil
		},
	}
	outbox := &mockOutboxRepository{}
	svc := newTestPayoutService(repo, chain, outbox)

	wID := uuid.New()
	now := time.Now().UTC()
	repo.SetPayout(&entity.TrackedPayout{
		WithdrawalID: wID,
		Status:       contracts.WithdrawalStatusBroadcast,
		TxHash:       "0xverifiedhash",
		BroadcastAt:  now,
		UpdatedAt:    now.Add(-time.Minute),
	})

	svc.CheckPendingConfirmations(context.Background())

	p, _ := repo.FindByID(context.Background(), wID)
	if p.Status != contracts.WithdrawalStatusConfirmed {
		t.Errorf("expected status CONFIRMED, got %s", p.Status)
	}
	if p.ConfirmedBlock == nil || *p.ConfirmedBlock != 1000 {
		t.Errorf("expected confirmed block 1000")
	}

	if len(outbox.saved) != 1 {
		t.Fatalf("expected 1 outbox message, got %d", len(outbox.saved))
	}
	var ev contracts.WithdrawalStatusUpdateEvent
	_ = json.Unmarshal(outbox.saved[0].Payload, &ev)
	if ev.Status != contracts.WithdrawalStatusConfirmed {
		t.Errorf("expected status CONFIRMED in event, got %s", ev.Status)
	}
}

func TestPayoutService_CheckPendingConfirmations_WaitingConfirmations(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	chain := &mockChainClient{
		getReceiptFn: func(ctx context.Context, txHash string) (blockchain.Receipt, error) {
			return blockchain.Receipt{
				Found:        true,
				Success:      true,
				BlockNumber:  1000,
				CurrentBlock: 1005, // 5 confirmations < 15 required
			}, nil
		},
	}
	outbox := &mockOutboxRepository{}
	svc := newTestPayoutService(repo, chain, outbox)

	wID := uuid.New()
	now := time.Now().UTC()
	repo.SetPayout(&entity.TrackedPayout{
		WithdrawalID: wID,
		Status:       contracts.WithdrawalStatusBroadcast,
		TxHash:       "0xverifiedhash",
		BroadcastAt:  now,
		UpdatedAt:    now.Add(-time.Minute),
	})

	svc.CheckPendingConfirmations(context.Background())

	p, _ := repo.FindByID(context.Background(), wID)
	if p.Status != contracts.WithdrawalStatusBroadcast {
		t.Errorf("expected status BROADCAST while waiting for blocks, got %s", p.Status)
	}
}

func TestPayoutService_CheckPendingConfirmations_RevertedOnChain(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	chain := &mockChainClient{
		getReceiptFn: func(ctx context.Context, txHash string) (blockchain.Receipt, error) {
			return blockchain.Receipt{
				Found:        true,
				Success:      false, // Reverted on BSC
				BlockNumber:  1000,
				CurrentBlock: 1020,
			}, nil
		},
	}
	outbox := &mockOutboxRepository{}
	svc := newTestPayoutService(repo, chain, outbox)

	wID := uuid.New()
	repo.SetPayout(&entity.TrackedPayout{
		WithdrawalID: wID,
		Status:       contracts.WithdrawalStatusBroadcast,
		TxHash:       "0xrevertedhash",
		VaultAddress: testVault.Address.Hex(),
		ChainID:      testVault.ChainID,
		UpdatedAt:    time.Now().UTC().Add(-time.Minute),
	})

	svc.CheckPendingConfirmations(context.Background())

	p, _ := repo.FindByID(context.Background(), wID)
	if p.Status != contracts.WithdrawalStatusFailed {
		t.Errorf("expected status FAILED for reverted tx, got %s", p.Status)
	}
	if p.FailureReason == nil || *p.FailureReason != reasonTxReverted {
		t.Errorf("expected reason %s", reasonTxReverted)
	}
}

func TestPayoutService_CheckPendingConfirmations_ReceiptNotFound_UnderTimeout(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	chain := &mockChainClient{
		getReceiptFn: func(ctx context.Context, txHash string) (blockchain.Receipt, error) {
			return blockchain.Receipt{Found: false}, nil
		},
	}
	outbox := &mockOutboxRepository{}
	svc := newTestPayoutService(repo, chain, outbox)

	wID := uuid.New()
	now := time.Now().UTC()
	repo.SetPayout(&entity.TrackedPayout{
		WithdrawalID: wID,
		Status:       contracts.WithdrawalStatusBroadcast,
		TxHash:       "0xpendinghash",
		BroadcastAt:  now,
		UpdatedAt:    now.Add(-10 * time.Minute),
	})

	svc.CheckPendingConfirmations(context.Background())

	// Under 2 hour timeout: must stay BROADCAST
	p, _ := repo.FindByID(context.Background(), wID)
	if p.Status != contracts.WithdrawalStatusBroadcast {
		t.Errorf("expected status BROADCAST, got %s", p.Status)
	}
}

func TestPayoutService_CheckPendingConfirmations_ReceiptNotFound_TimeoutExceeded(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	chain := &mockChainClient{
		getReceiptFn: func(ctx context.Context, txHash string) (blockchain.Receipt, error) {
			return blockchain.Receipt{Found: false}, nil
		},
	}
	outbox := &mockOutboxRepository{}
	svc := newTestPayoutService(repo, chain, outbox)

	wID := uuid.New()
	broadcastTime := time.Now().UTC().Add(-3 * time.Hour) // Exceeded 2h timeout
	repo.SetPayout(&entity.TrackedPayout{
		WithdrawalID: wID,
		Status:       contracts.WithdrawalStatusBroadcast,
		TxHash:       "0xlosthash",
		BroadcastAt:  broadcastTime,
		UpdatedAt:    broadcastTime,
	})

	svc.CheckPendingConfirmations(context.Background())

	p, _ := repo.FindByID(context.Background(), wID)
	if p.Status != contracts.WithdrawalStatusNeedsReview {
		t.Errorf("expected status NEEDS_REVIEW after timeout exceeded, got %s", p.Status)
	}
	if p.FailureReason == nil || *p.FailureReason != reasonTimeoutExceeded {
		t.Errorf("expected reason %s", reasonTimeoutExceeded)
	}
}

func TestPayoutService_Getters(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	chain := &mockChainClient{}
	outbox := &mockOutboxRepository{}
	svc := newTestPayoutService(repo, chain, outbox)

	wID := uuid.New()
	repo.SetPayout(&entity.TrackedPayout{
		WithdrawalID: wID,
		Status:       contracts.WithdrawalStatusBroadcast,
		UpdatedAt:    time.Now().UTC(),
	})

	p, err := svc.GetPayoutStatus(context.Background(), wID)
	if err != nil || p == nil {
		t.Fatalf("expected payout status, got err %v", err)
	}

	count, err := svc.CountActive(context.Background())
	if err != nil || count != 1 {
		t.Errorf("expected active count 1, got %d (err %v)", count, err)
	}

	bal, err := svc.GetHotWalletBalance(context.Background())
	if err != nil || bal == nil {
		t.Fatalf("expected hot wallet balance, got err %v", err)
	}
	if bal["native_gas_bnb"] != "2.5" || bal["token_usdt"] != "10000" {
		t.Errorf("unexpected balance map: %+v", bal)
	}
}

func TestPayoutService_NewPayoutService_NilLogger(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	chain := &mockChainClient{}
	outbox := &mockOutboxRepository{}
	svc := NewPayoutService(repo, outbox, chain, Topics{}, 15, 2*time.Hour, nil)
	if svc == nil {
		t.Fatal("expected non-nil service with nil logger")
	}
}

func TestPayoutService_CheckPendingConfirmations_Confirmed_NoEmail(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	chain := &mockChainClient{
		getReceiptFn: func(ctx context.Context, txHash string) (blockchain.Receipt, error) {
			return blockchain.Receipt{
				Found:        true,
				Success:      true,
				BlockNumber:  1000,
				CurrentBlock: 1020,
			}, nil
		},
	}
	outbox := &mockOutboxRepository{}
	svc := newTestPayoutService(repo, chain, outbox)

	wID := uuid.New()
	repo.SetPayout(&entity.TrackedPayout{
		WithdrawalID:   wID,
		RecipientEmail: "", // No email provided
		Status:         contracts.WithdrawalStatusBroadcast,
		TxHash:         "0xverifiedhash",
		UpdatedAt:      time.Now().UTC().Add(-time.Minute),
	})

	svc.CheckPendingConfirmations(context.Background())

	p, _ := repo.FindByID(context.Background(), wID)
	if p.Status != contracts.WithdrawalStatusConfirmed {
		t.Errorf("expected status CONFIRMED, got %s", p.Status)
	}
	// Status event emitted, but receipt notification skipped
	if len(outbox.saved) != 1 {
		t.Fatalf("expected only 1 outbox message (status event), got %d", len(outbox.saved))
	}
}

func TestPayoutService_GetHotWalletBalance_Errors(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	chainErr := &mockChainClient{
		balanceFn: func(ctx context.Context) (decimal.Decimal, decimal.Decimal, error) {
			return decimal.Zero, decimal.Zero, errors.New("rpc failed")
		},
	}
	outbox := &mockOutboxRepository{}
	svc := newTestPayoutService(repo, chainErr, outbox)

	_, err := svc.GetHotWalletBalance(context.Background())
	if err == nil {
		t.Error("expected error from failed chain balance")
	}

	chainOk := &mockChainClient{}
	repo.FailCountActive = errors.New("db error")
	svc2 := newTestPayoutService(repo, chainOk, outbox)
	_, err = svc2.GetHotWalletBalance(context.Background())
	if err == nil {
		t.Error("expected error from failed CountActive")
	}
}

func TestPayoutService_CheckPendingConfirmations_StaleSigning(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	chain := &mockChainClient{}
	outbox := &mockOutboxRepository{}
	svc := newTestPayoutService(repo, chain, outbox)

	wID := uuid.New()
	staleTime := time.Now().UTC().Add(-10 * time.Minute)
	repo.SetPayout(&entity.TrackedPayout{
		WithdrawalID: wID,
		Status:       entity.StatusSigning,
		TxHash:       "0xrecoveredhash",
		UpdatedAt:    staleTime,
	})

	svc.CheckPendingConfirmations(context.Background())

	p, _ := repo.FindByID(context.Background(), wID)
	if p.Status != contracts.WithdrawalStatusBroadcast {
		t.Errorf("expected recovered status BROADCAST, got %s", p.Status)
	}
}

func TestPayoutService_CheckPendingConfirmations_RepoError(t *testing.T) {
	repo := testutil.NewMockPayoutRepository()
	repo.FailNextBroadcast = errors.New("database locked")
	chain := &mockChainClient{}
	outbox := &mockOutboxRepository{}
	svc := newTestPayoutService(repo, chain, outbox)

	// Should not panic, logs error and returns
	svc.CheckPendingConfirmations(context.Background())
}
