package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

type memWithdrawals struct {
	repository.WithdrawalRepository
	rows  map[uuid.UUID]*entity.Withdrawal
	byKey map[string]*entity.Withdrawal
}

func newMemWithdrawals() *memWithdrawals {
	return &memWithdrawals{
		rows:  make(map[uuid.UUID]*entity.Withdrawal),
		byKey: make(map[string]*entity.Withdrawal),
	}
}

func (m *memWithdrawals) FindByID(_ context.Context, id uuid.UUID) (*entity.Withdrawal, error) {
	if w, ok := m.rows[id]; ok {
		cp := *w
		return &cp, nil
	}
	return nil, errors.New("withdrawal not found")
}

func (m *memWithdrawals) FindByIdempotencyKey(_ context.Context, tenantID uuid.UUID, key string) (*entity.Withdrawal, error) {
	composite := tenantID.String() + ":" + key
	if w, ok := m.byKey[composite]; ok {
		cp := *w
		return &cp, nil
	}
	return nil, errors.New("withdrawal not found")
}

func (m *memWithdrawals) Create(_ context.Context, w *entity.Withdrawal) error {
	cp := *w
	m.rows[w.ID] = &cp
	composite := w.TenantID.String() + ":" + w.IdempotencyKey
	m.byKey[composite] = &cp
	return nil
}

func (m *memWithdrawals) UpdateStatus(_ context.Context, id uuid.UUID, status string, txHash *string, failureReason *string) error {
	w, ok := m.rows[id]
	if !ok {
		return errors.New("withdrawal not found")
	}
	w.Status = status
	if txHash != nil {
		w.TxHash = txHash
	}
	if failureReason != nil {
		w.FailureReason = failureReason
	}
	return nil
}

func (m *memWithdrawals) ListByTenantUser(_ context.Context, tenantID, tuID uuid.UUID, status string, limit, offset int) ([]entity.Withdrawal, int64, error) {
	var out []entity.Withdrawal
	for _, w := range m.rows {
		if w.TenantID == tenantID && w.TenantUserID == tuID {
			if status == "" || w.Status == status {
				out = append(out, *w)
			}
		}
	}
	return out, int64(len(out)), nil
}

func (m *memWithdrawals) ListNeedsReview(_ context.Context, tenantID *uuid.UUID, limit, offset int) ([]entity.Withdrawal, int64, error) {
	var out []entity.Withdrawal
	for _, w := range m.rows {
		if w.Status == entity.WithdrawalStatusNeedsReview {
			if tenantID == nil || w.TenantID == *tenantID {
				out = append(out, *w)
			}
		}
	}
	return out, int64(len(out)), nil
}

func (m *memWithdrawals) ReviewWithdrawal(_ context.Context, id uuid.UUID, newStatus string, adminID uuid.UUID, reason string) error {
	w, ok := m.rows[id]
	if !ok {
		return errors.New("withdrawal not found")
	}
	w.Status = newStatus
	w.ReviewedBy = &adminID
	now := time.Now().UTC()
	w.CompletedAt = &now
	if reason != "" {
		w.FailureReason = &reason
	}
	return nil
}

type memUserWallets struct {
	repository.UserWalletRepository
	rows map[uuid.UUID]*entity.UserWallet
}

func newMemUserWallets() *memUserWallets {
	return &memUserWallets{rows: make(map[uuid.UUID]*entity.UserWallet)}
}

func (m *memUserWallets) FindByID(_ context.Context, id uuid.UUID) (*entity.UserWallet, error) {
	if w, ok := m.rows[id]; ok {
		cp := *w
		return &cp, nil
	}
	return nil, errors.New("user wallet not found")
}

func (m *memUserWallets) FindByTenantUser(_ context.Context, tenantID, tuID uuid.UUID) ([]*entity.UserWallet, error) {
	var out []*entity.UserWallet
	for _, w := range m.rows {
		if w.TenantID == tenantID && w.TenantUserID == tuID {
			cp := *w
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (m *memUserWallets) FindByAddress(_ context.Context, tenantID, tuID uuid.UUID, address string) (*entity.UserWallet, error) {
	for _, w := range m.rows {
		if w.TenantID == tenantID && w.TenantUserID == tuID && w.WalletAddress == address {
			cp := *w
			return &cp, nil
		}
	}
	return nil, errors.New("user wallet not found")
}

func (m *memUserWallets) Create(_ context.Context, w *entity.UserWallet) error {
	cp := *w
	m.rows[w.ID] = &cp
	return nil
}

func (m *memUserWallets) Update(_ context.Context, w *entity.UserWallet) error {
	cp := *w
	m.rows[w.ID] = &cp
	return nil
}

func (m *memUserWallets) SetDefault(_ context.Context, tenantID, tuID, walletID uuid.UUID) error {
	for _, w := range m.rows {
		if w.TenantID == tenantID && w.TenantUserID == tuID {
			w.IsDefault = (w.ID == walletID)
		}
	}
	return nil
}

func (m *memUserWallets) Disable(_ context.Context, tenantID, tuID, walletID uuid.UUID) error {
	for _, w := range m.rows {
		if w.ID == walletID && w.TenantID == tenantID && w.TenantUserID == tuID {
			w.Status = entity.UserWalletStatusDisabled
			w.IsDefault = false
		}
	}
	return nil
}


func setupWalletTestFixture() (WalletService, *memWallets, *memWithdrawals, *memUserWallets, uuid.UUID, uuid.UUID, uuid.UUID) {
	tenantID := uuid.New()
	tenantUserID := uuid.New()
	userWalletID := uuid.New()

	walletRepo := &memWallets{byUser: make(map[uuid.UUID]*entity.WalletAccount)}
	withdrawalRepo := newMemWithdrawals()
	userWalletRepo := newMemUserWallets()
	bus := messaging.NewMemoryBus()

	// Initial active wallet for user
	userWallet := &entity.UserWallet{
		ID:            userWalletID,
		TenantID:      tenantID,
		TenantUserID:  tenantUserID,
		Network:       "BEP20",
		WalletAddress: "0x1234567890123456789012345678901234567890",
		Status:        entity.UserWalletStatusActive,
		IsDefault:     true,
	}
	_ = userWalletRepo.Create(context.Background(), userWallet)

	// Initial balance: 1,000 USD Available, 0 Pending, 500 Withdrawn
	walletRepo.byUser[tenantUserID] = &entity.WalletAccount{
		ID:               uuid.New(),
		TenantID:         tenantID,
		TenantUserID:     tenantUserID,
		Currency:         "USD",
		AvailableBalance: decimal.NewFromInt(1000),
		PendingBalance:   decimal.Zero,
		TotalWithdrawn:   decimal.NewFromInt(500),
		RowVersion:       1,
		Status:           entity.WalletStatusActive,
	}

	svc := NewWalletService(
		inlineTx{},
		walletRepo,
		withdrawalRepo,
		userWalletRepo,
		nil,
		nil,
		bus,
	)

	return svc, walletRepo, withdrawalRepo, userWalletRepo, tenantID, tenantUserID, userWalletID
}

func TestWalletService_RequestWithdrawal_Success(t *testing.T) {
	svc, walletRepo, withdrawalRepo, _, tenantID, tuID, uwID := setupWalletTestFixture()
	ctx := context.Background()

	// Request 400 USDT
	cmd := RequestWithdrawalCommand{
		TenantID:       tenantID,
		TenantUserID:   tuID,
		UserWalletID:   uwID,
		Amount:         decimal.NewFromInt(400),
		IdempotencyKey: "req-key-01",
	}

	w, err := svc.RequestWithdrawal(ctx, cmd)
	if err != nil {
		t.Fatalf("unexpected error requesting withdrawal: %v", err)
	}

	if w.Amount.String() != "400" {
		t.Errorf("expected amount 400, got %s", w.Amount)
	}
	if w.Fee.String() != "0.2" {
		t.Errorf("expected fee 0.2, got %s", w.Fee)
	}
	if w.ReceiveAmount.String() != "399.8" {
		t.Errorf("expected receive amount 399.8, got %s", w.ReceiveAmount)
	}
	if w.Status != entity.WithdrawalStatusPending {
		t.Errorf("expected status PENDING, got %s", w.Status)
	}

	// Verify balance changes in WalletAccount:
	// Available: 1000 - 400 = 600
	// Pending: 0 + 400 = 400
	// TotalWithdrawn: 500
	acc := walletRepo.byUser[tuID]
	if acc.AvailableBalance.String() != "600" {
		t.Errorf("expected available balance 600, got %s", acc.AvailableBalance)
	}
	if acc.PendingBalance.String() != "400" {
		t.Errorf("expected pending balance 400, got %s", acc.PendingBalance)
	}
	if acc.TotalWithdrawn.String() != "500" {
		t.Errorf("expected total withdrawn 500, got %s", acc.TotalWithdrawn)
	}

	// Verify withdrawal record stored
	stored, err := withdrawalRepo.FindByID(ctx, w.ID)
	if err != nil || stored == nil {
		t.Fatalf("withdrawal not saved in repository")
	}

	// Verify Idempotency returns existing
	w2, err := svc.RequestWithdrawal(ctx, cmd)
	if err != nil {
		t.Fatalf("idempotent call failed: %v", err)
	}
	if w2.ID != w.ID {
		t.Errorf("expected idempotent call to return same withdrawal ID")
	}
	// Balances should not be deducted again
	if acc.AvailableBalance.String() != "600" {
		t.Errorf("idempotent call modified available balance: %s", acc.AvailableBalance)
	}
}

func TestWalletService_RequestWithdrawal_MinAmount(t *testing.T) {
	svc, _, _, _, tenantID, tuID, uwID := setupWalletTestFixture()
	ctx := context.Background()

	// Min amount is 10 USDT
	cmd := RequestWithdrawalCommand{
		TenantID:       tenantID,
		TenantUserID:   tuID,
		UserWalletID:   uwID,
		Amount:         decimal.NewFromFloat(9.99),
		IdempotencyKey: "min-amt-key",
	}

	_, err := svc.RequestWithdrawal(ctx, cmd)
	if !errors.Is(err, ErrInvalidWithdrawalAmount) {
		t.Fatalf("expected ErrInvalidWithdrawalAmount, got %v", err)
	}
}

func TestWalletService_RequestWithdrawal_InsufficientBalance(t *testing.T) {
	svc, _, _, _, tenantID, tuID, uwID := setupWalletTestFixture()
	ctx := context.Background()

	// Available is 1000, request 1001
	cmd := RequestWithdrawalCommand{
		TenantID:       tenantID,
		TenantUserID:   tuID,
		UserWalletID:   uwID,
		Amount:         decimal.NewFromInt(1001),
		IdempotencyKey: "insufficient-key",
	}

	_, err := svc.RequestWithdrawal(ctx, cmd)
	if !errors.Is(err, repository.ErrInsufficientBalance) {
		t.Fatalf("expected ErrInsufficientBalance, got %v", err)
	}
}

func TestWalletService_RequestWithdrawal_NegativeBalanceBlock(t *testing.T) {
	svc, walletRepo, _, _, tenantID, tuID, uwID := setupWalletTestFixture()
	ctx := context.Background()

	// Simulate negative available balance caused by clawback
	walletRepo.byUser[tuID].AvailableBalance = decimal.NewFromInt(-150)

	cmd := RequestWithdrawalCommand{
		TenantID:       tenantID,
		TenantUserID:   tuID,
		UserWalletID:   uwID,
		Amount:         decimal.NewFromInt(20),
		IdempotencyKey: "neg-balance-key",
	}

	_, err := svc.RequestWithdrawal(ctx, cmd)
	if !errors.Is(err, repository.ErrNegativeBalanceBlock) {
		t.Fatalf("expected ErrNegativeBalanceBlock, got %v", err)
	}
}

func TestWalletService_RequestWithdrawal_InactiveWallet(t *testing.T) {
	svc, _, _, userWalletRepo, tenantID, tuID, uwID := setupWalletTestFixture()
	ctx := context.Background()

	// Set wallet status to PENDING_OTP (not ACTIVE)
	uw, _ := userWalletRepo.FindByID(ctx, uwID)
	uw.Status = entity.UserWalletStatusPendingOtp
	_ = userWalletRepo.Update(ctx, uw)

	cmd := RequestWithdrawalCommand{
		TenantID:       tenantID,
		TenantUserID:   tuID,
		UserWalletID:   uwID,
		Amount:         decimal.NewFromInt(50),
		IdempotencyKey: "inactive-wallet-key",
	}

	_, err := svc.RequestWithdrawal(ctx, cmd)
	if !errors.Is(err, ErrInactiveWallet) {
		t.Fatalf("expected ErrInactiveWallet, got %v", err)
	}
}

func TestWalletService_ConfirmWithdrawal_15Blocks(t *testing.T) {
	svc, walletRepo, _, _, tenantID, tuID, uwID := setupWalletTestFixture()
	ctx := context.Background()

	// 1. Create withdrawal: 400 USDT
	w, err := svc.RequestWithdrawal(ctx, RequestWithdrawalCommand{
		TenantID:       tenantID,
		TenantUserID:   tuID,
		UserWalletID:   uwID,
		Amount:         decimal.NewFromInt(400),
		IdempotencyKey: "confirm-test-key",
	})
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	// 2. Confirm withdrawal after 15 blocks
	confirmed, err := svc.ConfirmWithdrawal(ctx, w.ID, 38129000, "0xabcdef1234567890")
	if err != nil {
		t.Fatalf("confirm failed: %v", err)
	}

	if confirmed.Status != entity.WithdrawalStatusConfirmed {
		t.Errorf("expected CONFIRMED status, got %s", confirmed.Status)
	}
	if confirmed.TxHash == nil || *confirmed.TxHash != "0xabcdef1234567890" {
		t.Errorf("unexpected tx hash")
	}
	if confirmed.ConfirmedBlock == nil || *confirmed.ConfirmedBlock != 38129000 {
		t.Errorf("unexpected confirmed block")
	}

	// Verify final balances:
	// Available: 600
	// Pending: 400 - 400 = 0
	// TotalWithdrawn: 500 + 400 = 900
	acc := walletRepo.byUser[tuID]
	if acc.AvailableBalance.String() != "600" {
		t.Errorf("expected available 600, got %s", acc.AvailableBalance)
	}
	if acc.PendingBalance.String() != "0" {
		t.Errorf("expected pending 0, got %s", acc.PendingBalance)
	}
	if acc.TotalWithdrawn.String() != "900" {
		t.Errorf("expected total withdrawn 900, got %s", acc.TotalWithdrawn)
	}
}

func TestWalletService_FailWithdrawal_Refund(t *testing.T) {
	svc, walletRepo, _, _, tenantID, tuID, uwID := setupWalletTestFixture()
	ctx := context.Background()

	// 1. Create withdrawal: 400 USDT
	w, err := svc.RequestWithdrawal(ctx, RequestWithdrawalCommand{
		TenantID:       tenantID,
		TenantUserID:   tuID,
		UserWalletID:   uwID,
		Amount:         decimal.NewFromInt(400),
		IdempotencyKey: "fail-test-key",
	})
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	// 2. Fail withdrawal (e.g. reverted before on-chain confirmation)
	failed, err := svc.FailWithdrawal(ctx, w.ID, "execution reverted: gas limit exceeded")
	if err != nil {
		t.Fatalf("fail failed: %v", err)
	}

	if failed.Status != entity.WithdrawalStatusFailed {
		t.Errorf("expected FAILED status, got %s", failed.Status)
	}

	// Verify refund:
	// Available: 600 + 400 = 1000 (refunded!)
	// Pending: 400 - 400 = 0
	// TotalWithdrawn: 500
	acc := walletRepo.byUser[tuID]
	if acc.AvailableBalance.String() != "1000" {
		t.Errorf("expected available 1000, got %s", acc.AvailableBalance)
	}
	if acc.PendingBalance.String() != "0" {
		t.Errorf("expected pending 0, got %s", acc.PendingBalance)
	}
	if acc.TotalWithdrawn.String() != "500" {
		t.Errorf("expected total withdrawn 500, got %s", acc.TotalWithdrawn)
	}
}

func TestWalletService_AdminReviewWithdrawal_Approve(t *testing.T) {
	svc, walletRepo, withdrawalRepo, _, tenantID, tuID, uwID := setupWalletTestFixture()
	ctx := context.Background()

	w, err := svc.RequestWithdrawal(ctx, RequestWithdrawalCommand{
		TenantID:       tenantID,
		TenantUserID:   tuID,
		UserWalletID:   uwID,
		Amount:         decimal.NewFromInt(300),
		IdempotencyKey: "review-approve-key",
	})
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	w.Status = entity.WithdrawalStatusNeedsReview
	_ = withdrawalRepo.Create(ctx, w)

	adminID := uuid.New()
	reviewed, err := svc.AdminReviewWithdrawal(ctx, w.ID, adminID, true, "approved after manual inspection")
	if err != nil {
		t.Fatalf("review failed: %v", err)
	}

	if reviewed.Status != entity.WithdrawalStatusConfirmed {
		t.Errorf("expected CONFIRMED status, got %s", reviewed.Status)
	}
	if reviewed.ReviewedBy == nil || *reviewed.ReviewedBy != adminID {
		t.Errorf("expected ReviewedBy to match adminID")
	}

	acc := walletRepo.byUser[tuID]
	if acc.AvailableBalance.String() != "700" {
		t.Errorf("expected available 700, got %s", acc.AvailableBalance)
	}
	if acc.PendingBalance.String() != "0" {
		t.Errorf("expected pending 0, got %s", acc.PendingBalance)
	}
	if acc.TotalWithdrawn.String() != "800" {
		t.Errorf("expected total withdrawn 800, got %s", acc.TotalWithdrawn)
	}
}

func TestWalletService_AdminReviewWithdrawal_RejectRefund(t *testing.T) {
	svc, walletRepo, withdrawalRepo, _, tenantID, tuID, uwID := setupWalletTestFixture()
	ctx := context.Background()

	w, err := svc.RequestWithdrawal(ctx, RequestWithdrawalCommand{
		TenantID:       tenantID,
		TenantUserID:   tuID,
		UserWalletID:   uwID,
		Amount:         decimal.NewFromInt(200),
		IdempotencyKey: "review-reject-key",
	})
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	w.Status = entity.WithdrawalStatusNeedsReview
	_ = withdrawalRepo.Create(ctx, w)

	adminID := uuid.New()
	reason := "suspicious account activity - rejected by compliance"
	reviewed, err := svc.AdminReviewWithdrawal(ctx, w.ID, adminID, false, reason)
	if err != nil {
		t.Fatalf("review failed: %v", err)
	}

	if reviewed.Status != entity.WithdrawalStatusFailed {
		t.Errorf("expected FAILED status, got %s", reviewed.Status)
	}
	if reviewed.ReviewedBy == nil || *reviewed.ReviewedBy != adminID {
		t.Errorf("expected ReviewedBy to match adminID")
	}

	acc := walletRepo.byUser[tuID]
	if acc.AvailableBalance.String() != "1000" {
		t.Errorf("expected available 1000, got %s", acc.AvailableBalance)
	}
	if acc.PendingBalance.String() != "0" {
		t.Errorf("expected pending 0, got %s", acc.PendingBalance)
	}
	if acc.TotalWithdrawn.String() != "500" {
		t.Errorf("expected total withdrawn 500, got %s", acc.TotalWithdrawn)
	}
}
