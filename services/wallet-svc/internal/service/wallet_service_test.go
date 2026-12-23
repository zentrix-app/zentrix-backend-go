package service

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/testutil"
)

type memOutbox struct {
	database.OutboxRepository
	saved []*database.OutboxMessage
}

func (m *memOutbox) Save(_ context.Context, _ database.DBTX, msg *database.OutboxMessage) error {
	m.saved = append(m.saved, msg)
	return nil
}

type memPublisher struct {
	published []struct {
		topic   string
		key     string
		payload []byte
	}
}

func (p *memPublisher) Publish(_ context.Context, topic, key string, payload []byte) error {
	p.published = append(p.published, struct {
		topic   string
		key     string
		payload []byte
	}{topic: topic, key: key, payload: payload})
	return nil
}

func (p *memPublisher) Close() error {
	return nil
}

type memWithdrawals struct {
	repository.WithdrawalRepository
	rows []*entity.Withdrawal
}

func (m *memWithdrawals) SumUnapprovedSince(_ context.Context, _, tenantUserID uuid.UUID, since time.Time) (decimal.Decimal, error) {
	total := decimal.Zero
	for _, w := range m.rows {
		if w.TenantUserID == tenantUserID && !w.RequestedAt.Before(since) && w.Status != entity.WithdrawalStatusFailed && w.ApprovedBy == nil {
			total = total.Add(w.Amount)
		}
	}
	return total, nil
}

func (m *memWithdrawals) Create(_ context.Context, w *entity.Withdrawal) error {
	m.rows = append(m.rows, w)
	return nil
}

func (m *memWithdrawals) FindByID(_ context.Context, id uuid.UUID) (*entity.Withdrawal, error) {
	for _, w := range m.rows {
		if w.ID == id {
			return w, nil
		}
	}
	return nil, repository.ErrTransactionNotFound
}

func (m *memWithdrawals) FindByIdempotencyKey(_ context.Context, tenantID uuid.UUID, key string) (*entity.Withdrawal, error) {
	for _, w := range m.rows {
		if w.TenantID == tenantID && w.IdempotencyKey == key {
			return w, nil
		}
	}
	return nil, nil
}

func (m *memWithdrawals) FindByIDForUpdate(ctx context.Context, id uuid.UUID) (*entity.Withdrawal, error) {
	return m.FindByID(ctx, id)
}

func (m *memWithdrawals) TransitionStatus(_ context.Context, id uuid.UUID, from []string, t repository.WithdrawalTransition) error {
	for _, w := range m.rows {
		if w.ID == id {
			if !slices.Contains(from, w.Status) {
				return repository.ErrWithdrawalStateConflict
			}
			w.Status = t.Status
			if t.TxHash != nil {
				w.TxHash = t.TxHash
			}
			if t.FailureReason != nil {
				w.FailureReason = t.FailureReason
			}
			if t.ClearFailureReason {
				w.FailureReason = nil
			}
			if t.ConfirmedBlock != nil {
				w.ConfirmedBlock = t.ConfirmedBlock
			}
			if t.CompletedAt != nil {
				w.CompletedAt = t.CompletedAt
			}
			if t.ReviewedBy != nil {
				w.ReviewedBy = t.ReviewedBy
			}
			if t.ApprovedBy != nil {
				w.ApprovedBy, w.ApprovedAt = t.ApprovedBy, t.ApprovedAt
			}
			return nil
		}
	}
	return repository.ErrTransactionNotFound
}

// activePayout adds an OTP-verified payout wallet for the user and returns its ID.
func activePayout(repo *testutil.MockUserWalletRepository, tenantID, tuID uuid.UUID, addr string) uuid.UUID {
	w := &entity.UserWallet{ID: uuid.New(), TenantID: tenantID, TenantUserID: tuID, WalletAddress: addr, Status: entity.UserWalletStatusActive, IsDefault: true}
	repo.Wallets = append(repo.Wallets, w)
	return w.ID
}

type memUsers struct {
	repository.UserRepository
	users map[uint64]*entity.User
}

func (m *memUsers) FindByID(_ context.Context, id uint64) (*entity.User, error) {
	if u, ok := m.users[id]; ok {
		return u, nil
	}
	return nil, repository.ErrTenantUserNotFound
}

func TestWalletService_RequestWithdrawal_WithOutbox(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	tenantUserID := uuid.New()
	walletID := uuid.New()

	wallets := testutil.NewMockWalletRepository()
	wallets.Add(&entity.WalletAccount{
		ID:               walletID,
		TenantID:         tenantID,
		TenantUserID:     tenantUserID,
		Currency:         contracts.CurrencyUSD,
		AvailableBalance: decimal.NewFromInt(100),
		PendingBalance:   decimal.Zero,
		TotalWithdrawn:   decimal.Zero,
		RowVersion:       1,
		Status:           entity.WalletStatusActive,
	})
	withdrawals := &memWithdrawals{}
	users := &memUsers{
		users: map[uint64]*entity.User{
			1001: {ID: 1001, Email: "trader@example.com"},
		},
	}
	tenantUsers := testutil.NewMockTenantUserRepository(&entity.TenantUser{
		ID:       tenantUserID,
		TenantID: tenantID,
		UserID:   1001,
	})
	outbox := &memOutbox{}
	pub := &memPublisher{}

	payouts := testutil.NewMockUserWalletRepository()
	payoutID := activePayout(payouts, tenantID, tenantUserID, "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed")
	svc := NewWalletService(&testutil.MockTransactionManager{}, wallets, withdrawals, payouts, tenantUsers, users, pub, outbox)

	w, err := svc.RequestWithdrawal(ctx, RequestWithdrawalCommand{
		TenantID:       tenantID,
		TenantUserID:   tenantUserID,
		Amount:         decimal.NewFromInt(50),
		UserWalletID:   payoutID,
		IdempotencyKey: "req-001",
		WalletAddress:  "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if w.Amount.Cmp(decimal.NewFromInt(50)) != 0 {
		t.Errorf("expected amount 50, got %s", w.Amount)
	}
	// Fee is 0.2, receive amount 49.8
	expectedReceive := decimal.NewFromFloat(49.8)
	if w.ReceiveAmount.Cmp(expectedReceive) != 0 {
		t.Errorf("expected receive amount 49.8, got %s", w.ReceiveAmount)
	}

	acc := wallets.Wallets[walletID]
	if acc.AvailableBalance.Cmp(decimal.NewFromInt(50)) != 0 {
		t.Errorf("expected available balance 50, got %s", acc.AvailableBalance)
	}
	if acc.PendingBalance.Cmp(decimal.NewFromInt(50)) != 0 {
		t.Errorf("expected pending balance 50, got %s", acc.PendingBalance)
	}

	if len(outbox.saved) != 1 {
		t.Fatalf("expected 1 outbox message saved, got %d", len(outbox.saved))
	}
	msg := outbox.saved[0]
	if msg.Service != contracts.ServiceWallet {
		t.Errorf("expected service %s, got %s", contracts.ServiceWallet, msg.Service)
	}
	if msg.Topic != "withdrawals-requested" {
		t.Errorf("expected topic withdrawals-requested, got %s", msg.Topic)
	}
	if msg.Key != tenantUserID.String() {
		t.Errorf("expected key %s, got %s", tenantUserID, msg.Key)
	}

	var payload map[string]interface{}
	if err := json.Unmarshal(msg.Payload, &payload); err != nil {
		t.Fatalf("failed to unmarshal outbox payload: %v", err)
	}
	if payload["recipient_email"] != "trader@example.com" {
		t.Errorf("expected recipient_email trader@example.com, got %v", payload["recipient_email"])
	}
	if payload["to_address"] != "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed" {
		t.Errorf("expected to_address 0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed, got %v", payload["to_address"])
	}

	if len(pub.published) != 0 {
		t.Errorf("expected 0 direct publisher calls when outbox is active, got %d", len(pub.published))
	}
}

func TestWalletService_RequestWithdrawal_FallbackPublisherWhenNoOutbox(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	tenantUserID := uuid.New()
	walletID := uuid.New()

	wallets := testutil.NewMockWalletRepository()
	wallets.Add(&entity.WalletAccount{
		ID:               walletID,
		TenantID:         tenantID,
		TenantUserID:     tenantUserID,
		Currency:         contracts.CurrencyUSD,
		AvailableBalance: decimal.NewFromInt(100),
		PendingBalance:   decimal.Zero,
		RowVersion:       1,
		Status:           entity.WalletStatusActive,
	})
	withdrawals := &memWithdrawals{}
	users := &memUsers{
		users: map[uint64]*entity.User{
			1001: {ID: 1001, Email: "trader@example.com"},
		},
	}
	tenantUsers := testutil.NewMockTenantUserRepository(&entity.TenantUser{
		ID:       tenantUserID,
		TenantID: tenantID,
		UserID:   1001,
	})
	pub := &memPublisher{}

	// outbox is nil -> fallback to direct pub
	payouts := testutil.NewMockUserWalletRepository()
	payoutID := activePayout(payouts, tenantID, tenantUserID, "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed")
	svc := NewWalletService(&testutil.MockTransactionManager{}, wallets, withdrawals, payouts, tenantUsers, users, pub, nil)

	_, err := svc.RequestWithdrawal(ctx, RequestWithdrawalCommand{
		TenantID:       tenantID,
		TenantUserID:   tenantUserID,
		Amount:         decimal.NewFromInt(20),
		UserWalletID:   payoutID,
		IdempotencyKey: "req-002",
		WalletAddress:  "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(pub.published) != 1 {
		t.Fatalf("expected 1 published message, got %d", len(pub.published))
	}
	if pub.published[0].topic != "withdrawals-requested" {
		t.Errorf("expected topic withdrawals-requested, got %s", pub.published[0].topic)
	}
}

func TestWalletService_RequestWithdrawal_ValidationErrors(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	tenantUserID := uuid.New()

	wallets := testutil.NewMockWalletRepository()
	wallets.Add(&entity.WalletAccount{
		ID:               uuid.New(),
		TenantID:         tenantID,
		TenantUserID:     tenantUserID,
		Currency:         contracts.CurrencyUSD,
		AvailableBalance: decimal.NewFromInt(50),
		RowVersion:       1,
	})
	payouts := testutil.NewMockUserWalletRepository()
	payoutID := activePayout(payouts, tenantID, tenantUserID, "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed")
	svc := NewWalletService(&testutil.MockTransactionManager{}, wallets, &memWithdrawals{}, payouts, &testutil.MockTenantUserRepository{}, &memUsers{}, nil, nil)

	// Under 10 USDT
	_, err := svc.RequestWithdrawal(ctx, RequestWithdrawalCommand{
		TenantID:       tenantID,
		TenantUserID:   tenantUserID,
		Amount:         decimal.NewFromInt(5),
		IdempotencyKey: "bad-amount",
	})
	if err != ErrInvalidWithdrawalAmount {
		t.Errorf("expected ErrInvalidWithdrawalAmount, got %v", err)
	}

	// Insufficient balance (request 60 from 50)
	_, err = svc.RequestWithdrawal(ctx, RequestWithdrawalCommand{
		TenantID:       tenantID,
		TenantUserID:   tenantUserID,
		Amount:         decimal.NewFromInt(60),
		UserWalletID:   payoutID,
		IdempotencyKey: "over-limit",
	})
	if err != repository.ErrInsufficientBalance {
		t.Errorf("expected ErrInsufficientBalance, got %v", err)
	}

	// Frozen wallet account
	frozenUserID := uuid.New()
	wallets.Add(&entity.WalletAccount{
		ID:               uuid.New(),
		TenantID:         tenantID,
		TenantUserID:     frozenUserID,
		Currency:         contracts.CurrencyUSD,
		AvailableBalance: decimal.NewFromInt(100),
		Status:           entity.WalletStatusFrozen,
		RowVersion:       1,
	})
	_, err = svc.RequestWithdrawal(ctx, RequestWithdrawalCommand{
		TenantID:       tenantID,
		TenantUserID:   frozenUserID,
		Amount:         decimal.NewFromInt(20),
		UserWalletID:   activePayout(payouts, tenantID, frozenUserID, "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed"),
		IdempotencyKey: "frozen-wallet",
	})
	if err != repository.ErrWalletFrozen {
		t.Errorf("expected ErrWalletFrozen, got %v", err)
	}
}

func TestWalletService_ConfirmAndFailWithdrawal(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	tenantUserID := uuid.New()
	walletID := uuid.New()
	withdrawalID := uuid.New()

	wallets := testutil.NewMockWalletRepository()
	wallets.Add(&entity.WalletAccount{
		ID:               walletID,
		TenantID:         tenantID,
		TenantUserID:     tenantUserID,
		Currency:         contracts.CurrencyUSD,
		AvailableBalance: decimal.NewFromInt(50),
		PendingBalance:   decimal.NewFromInt(50),
		TotalWithdrawn:   decimal.Zero,
		RowVersion:       1,
		Status:           entity.WalletStatusActive,
	})
	withdrawals := &memWithdrawals{
		rows: []*entity.Withdrawal{
			{
				ID:              withdrawalID,
				TenantID:        tenantID,
				TenantUserID:    tenantUserID,
				WalletAccountID: walletID,
				Amount:          decimal.NewFromInt(50),
				Status:          entity.WithdrawalStatusPending,
				RequestedAt:     time.Now().UTC(),
			},
		},
	}

	svc := NewWalletService(&testutil.MockTransactionManager{}, wallets, withdrawals, testutil.NewMockUserWalletRepository(), &testutil.MockTenantUserRepository{}, &memUsers{}, nil, nil)

	// Confirm withdrawal
	confirmed, err := svc.ConfirmWithdrawal(ctx, withdrawalID, 123456, "0xtxhash")
	if err != nil {
		t.Fatalf("unexpected confirm error: %v", err)
	}
	if confirmed.Status != entity.WithdrawalStatusConfirmed {
		t.Errorf("expected CONFIRMED status, got %s", confirmed.Status)
	}

	acc := wallets.Wallets[walletID]
	if acc.PendingBalance.Cmp(decimal.Zero) != 0 {
		t.Errorf("expected pending balance 0 after confirmation, got %s", acc.PendingBalance)
	}
	if acc.TotalWithdrawn.Cmp(decimal.NewFromInt(50)) != 0 {
		t.Errorf("expected total withdrawn 50, got %s", acc.TotalWithdrawn)
	}

	// Test FailWithdrawal on a new pending withdrawal
	failWithdrawalID := uuid.New()
	withdrawals.rows = append(withdrawals.rows, &entity.Withdrawal{
		ID:              failWithdrawalID,
		TenantID:        tenantID,
		TenantUserID:    tenantUserID,
		WalletAccountID: walletID,
		Amount:          decimal.NewFromInt(20),
		Status:          entity.WithdrawalStatusPending,
		RequestedAt:     time.Now().UTC(),
	})
	acc.AvailableBalance = decimal.NewFromInt(30)
	acc.PendingBalance = decimal.NewFromInt(20)

	failed, err := svc.FailWithdrawal(ctx, failWithdrawalID, "reverted on chain")
	if err != nil {
		t.Fatalf("unexpected fail error: %v", err)
	}
	if failed.Status != entity.WithdrawalStatusFailed {
		t.Errorf("expected FAILED status, got %s", failed.Status)
	}
	// Balance refunded: available goes back up to 50, pending down to 0
	if acc.AvailableBalance.Cmp(decimal.NewFromInt(50)) != 0 {
		t.Errorf("expected available balance 50 refunded, got %s", acc.AvailableBalance)
	}
	if acc.PendingBalance.Cmp(decimal.Zero) != 0 {
		t.Errorf("expected pending balance 0, got %s", acc.PendingBalance)
	}
}
