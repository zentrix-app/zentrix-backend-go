package http

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

type mockWalletService struct {
	getWalletFn         func(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.WalletAccount, error)
	requestWithdrawalFn func(ctx context.Context, cmd service.RequestWithdrawalCommand) (*entity.Withdrawal, error)
	confirmWithdrawalFn func(ctx context.Context, withdrawalID uuid.UUID, blockNumber int64, txHash string) (*entity.Withdrawal, error)
	failWithdrawalFn    func(ctx context.Context, withdrawalID uuid.UUID, reason string) (*entity.Withdrawal, error)
}

func (m *mockWalletService) GetWallet(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.WalletAccount, error) {
	if m.getWalletFn != nil {
		return m.getWalletFn(ctx, tenantID, tenantUserID)
	}
	return &entity.WalletAccount{
		ID:               uuid.New(),
		TenantID:         tenantID,
		TenantUserID:     tenantUserID,
		AvailableBalance: decimal.NewFromInt(500),
		PendingBalance:   decimal.Zero,
		TotalWithdrawn:   decimal.Zero,
	}, nil
}

func (m *mockWalletService) RequestWithdrawal(ctx context.Context, cmd service.RequestWithdrawalCommand) (*entity.Withdrawal, error) {
	if m.requestWithdrawalFn != nil {
		return m.requestWithdrawalFn(ctx, cmd)
	}
	return &entity.Withdrawal{
		ID:             uuid.New(),
		TenantID:       cmd.TenantID,
		TenantUserID:   cmd.TenantUserID,
		Amount:         cmd.Amount,
		Fee:            decimal.NewFromFloat(0.2),
		ReceiveAmount:  cmd.Amount.Sub(decimal.NewFromFloat(0.2)),
		Status:         entity.WithdrawalStatusPending,
		IdempotencyKey: cmd.IdempotencyKey,
	}, nil
}

func (m *mockWalletService) ConfirmWithdrawal(ctx context.Context, withdrawalID uuid.UUID, blockNumber int64, txHash string) (*entity.Withdrawal, error) {
	if m.confirmWithdrawalFn != nil {
		return m.confirmWithdrawalFn(ctx, withdrawalID, blockNumber, txHash)
	}
	return &entity.Withdrawal{
		ID:     withdrawalID,
		Status: entity.WithdrawalStatusConfirmed,
	}, nil
}

func (m *mockWalletService) FailWithdrawal(ctx context.Context, withdrawalID uuid.UUID, reason string) (*entity.Withdrawal, error) {
	if m.failWithdrawalFn != nil {
		return m.failWithdrawalFn(ctx, withdrawalID, reason)
	}
	return &entity.Withdrawal{
		ID:     withdrawalID,
		Status: entity.WithdrawalStatusFailed,
	}, nil
}

func (m *mockWalletService) GetWithdrawal(ctx context.Context, withdrawalID uuid.UUID) (*entity.Withdrawal, error) {
	return &entity.Withdrawal{ID: withdrawalID, Status: entity.WithdrawalStatusPending}, nil
}
func (m *mockWalletService) ListWithdrawals(ctx context.Context, tenantID, tenantUserID uuid.UUID, status string, limit, offset int) ([]entity.Withdrawal, int64, error) {
	return []entity.Withdrawal{}, 0, nil
}

func (m *mockWalletService) ListNeedsReviewWithdrawals(ctx context.Context, tenantID *uuid.UUID, limit, offset int) ([]entity.Withdrawal, int64, error) {
	return []entity.Withdrawal{}, 0, nil
}

func (m *mockWalletService) AdminReviewWithdrawal(ctx context.Context, withdrawalID uuid.UUID, adminID uuid.UUID, approve bool, reason string) (*entity.Withdrawal, error) {
	status := entity.WithdrawalStatusConfirmed
	if !approve {
		status = entity.WithdrawalStatusFailed
	}
	return &entity.Withdrawal{ID: withdrawalID, Status: status}, nil
}
func (m *mockWalletService) ListLedgers(ctx context.Context, tenantID, tenantUserID uuid.UUID, ledgerType string, limit, offset int) ([]entity.WalletLedger, int64, error) {
	return []entity.WalletLedger{}, 0, nil
}

type mockPayoutWalletService struct {
	registerWalletFn  func(ctx context.Context, tenantID, tenantUserID uuid.UUID, walletAddress string) (*entity.UserWallet, string, error)
	verifyWalletOtpFn func(ctx context.Context, tenantID, tenantUserID, userWalletID uuid.UUID, otpCode string) (*entity.UserWallet, error)
	listWalletsFn     func(ctx context.Context, tenantID, tenantUserID uuid.UUID) ([]*entity.UserWallet, error)
}

func (m *mockPayoutWalletService) RegisterWallet(ctx context.Context, tenantID, tenantUserID uuid.UUID, walletAddress string) (*entity.UserWallet, string, error) {
	if m.registerWalletFn != nil {
		return m.registerWalletFn(ctx, tenantID, tenantUserID, walletAddress)
	}
	return &entity.UserWallet{
		ID:            uuid.New(),
		TenantID:      tenantID,
		TenantUserID:  tenantUserID,
		WalletAddress: walletAddress,
		Status:        entity.UserWalletStatusPendingOtp,
	}, "123456", nil
}

func (m *mockPayoutWalletService) VerifyWalletOtp(ctx context.Context, tenantID, tenantUserID, userWalletID uuid.UUID, otpCode string) (*entity.UserWallet, error) {
	if m.verifyWalletOtpFn != nil {
		return m.verifyWalletOtpFn(ctx, tenantID, tenantUserID, userWalletID, otpCode)
	}
	now := time.Now().UTC()
	return &entity.UserWallet{
		ID:            userWalletID,
		TenantID:      tenantID,
		TenantUserID:  tenantUserID,
		Status:        entity.UserWalletStatusActive,
		VerifiedAt:    &now,
		IsDefault:     true,
	}, nil
}

func (m *mockPayoutWalletService) ListWallets(ctx context.Context, tenantID, tenantUserID uuid.UUID) ([]*entity.UserWallet, error) {
	if m.listWalletsFn != nil {
		return m.listWalletsFn(ctx, tenantID, tenantUserID)
	}
	return []*entity.UserWallet{}, nil
}

func (m *mockPayoutWalletService) SetDefaultWallet(ctx context.Context, tenantID, tenantUserID, userWalletID uuid.UUID) error {
	return nil
}

func (m *mockPayoutWalletService) DisableWallet(ctx context.Context, tenantID, tenantUserID, userWalletID uuid.UUID) error {
	return nil
}

func setupTestApp(walletSvc service.WalletService, payoutWalletSvc service.PayoutWalletService) *fiber.App {
	app := fiber.New()
	log := logger.NewZapLogger(nil)

	wHandler := NewWalletHandler(log, walletSvc, payoutWalletSvc)
	wdHandler := NewWithdrawalHandler(log, walletSvc)

	api := app.Group("/api/v1/wallet")
	api.Get("/balances/:tenantId/:tenantUserId", wHandler.GetBalance)
	api.Get("/ledgers/:tenantId/:tenantUserId", wHandler.ListLedgers)
	api.Post("/payout-wallets", wHandler.RegisterPayoutWallet)
	api.Post("/payout-wallets/verify-otp", wHandler.VerifyPayoutWalletOtp)
	api.Get("/payout-wallets/:tenantId/:tenantUserId", wHandler.ListPayoutWallets)
	api.Put("/payout-wallets/:id/default", wHandler.SetDefaultPayoutWallet)
	api.Delete("/payout-wallets/:id", wHandler.DisablePayoutWallet)
	api.Post("/withdrawals/request", wdHandler.RequestWithdrawal)
	api.Get("/withdrawals/admin/needs-review", wdHandler.ListNeedsReview)
	api.Get("/withdrawals/:id", wdHandler.GetWithdrawal)
	api.Get("/withdrawals/:tenantId/:tenantUserId", wdHandler.ListWithdrawals)
	api.Post("/withdrawals/:id/review", wdHandler.ReviewWithdrawal)
	api.Post("/withdrawals/:id/confirm", wdHandler.ConfirmWithdrawal)
	api.Post("/withdrawals/:id/fail", wdHandler.FailWithdrawal)

	return app
}

func TestHTTP_GetBalance(t *testing.T) {
	app := setupTestApp(&mockWalletService{}, &mockPayoutWalletService{})
	tID := uuid.New()
	tuID := uuid.New()

	req := httptest.NewRequest("GET", "/api/v1/wallet/balances/"+tID.String()+"/"+tuID.String(), nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}
}

func TestHTTP_RequestWithdrawal(t *testing.T) {
	app := setupTestApp(&mockWalletService{}, &mockPayoutWalletService{})
	tID := uuid.New()
	tuID := uuid.New()
	uwID := uuid.New()

	payload, _ := json.Marshal(dto.RequestWithdrawalRequest{
		TenantID:       tID.String(),
		TenantUserID:   tuID.String(),
		UserWalletID:   uwID.String(),
		Amount:         "100.00",
		IdempotencyKey: "test-idemp-123",
	})

	req := httptest.NewRequest("POST", "/api/v1/wallet/withdrawals/request", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	if resp.StatusCode != fiber.StatusCreated {
		t.Fatalf("expected status 201, got %d", resp.StatusCode)
	}
}

func TestHTTP_RegisterAndVerifyPayoutWallet(t *testing.T) {
	app := setupTestApp(&mockWalletService{}, &mockPayoutWalletService{})
	tID := uuid.New()
	tuID := uuid.New()
	uwID := uuid.New()

	// 1. Register wallet
	regPayload, _ := json.Marshal(dto.RegisterPayoutWalletRequest{
		TenantID:      tID.String(),
		TenantUserID:  tuID.String(),
		WalletAddress: "0x71c8451c3c4f816ec192e6b390a74f63d03c590e",
	})
	regReq := httptest.NewRequest("POST", "/api/v1/wallet/payout-wallets", bytes.NewReader(regPayload))
	regReq.Header.Set("Content-Type", "application/json")

	regResp, err := app.Test(regReq)
	if err != nil {
		t.Fatalf("register request failed: %v", err)
	}
	if regResp.StatusCode != fiber.StatusCreated {
		t.Fatalf("expected status 201, got %d", regResp.StatusCode)
	}

	// 2. Verify OTP
	verifyPayload, _ := json.Marshal(dto.VerifyPayoutWalletOtpRequest{
		TenantID:     tID.String(),
		TenantUserID: tuID.String(),
		UserWalletID: uwID.String(),
		OtpCode:      "123456",
	})
	verifyReq := httptest.NewRequest("POST", "/api/v1/wallet/payout-wallets/verify-otp", bytes.NewReader(verifyPayload))
	verifyReq.Header.Set("Content-Type", "application/json")

	verifyResp, err := app.Test(verifyReq)
	if err != nil {
		t.Fatalf("verify request failed: %v", err)
	}
	if verifyResp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected status 200, got %d", verifyResp.StatusCode)
	}
}

func TestHTTP_ListLedgers(t *testing.T) {
	app := setupTestApp(&mockWalletService{}, &mockPayoutWalletService{})
	tID := uuid.New()
	tuID := uuid.New()

	req := httptest.NewRequest("GET", "/api/v1/wallet/ledgers/"+tID.String()+"/"+tuID.String()+"?limit=10&offset=0", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}
}

func TestHTTP_ListAndGetWithdrawals(t *testing.T) {
	app := setupTestApp(&mockWalletService{}, &mockPayoutWalletService{})
	tID := uuid.New()
	tuID := uuid.New()
	wID := uuid.New()

	// 1. List user withdrawals
	listReq := httptest.NewRequest("GET", "/api/v1/wallet/withdrawals/"+tID.String()+"/"+tuID.String(), nil)
	listResp, err := app.Test(listReq)
	if err != nil {
		t.Fatalf("list request failed: %v", err)
	}
	if listResp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected status 200, got %d", listResp.StatusCode)
	}

	// 2. Get single withdrawal
	getReq := httptest.NewRequest("GET", "/api/v1/wallet/withdrawals/"+wID.String(), nil)
	getResp, err := app.Test(getReq)
	if err != nil {
		t.Fatalf("get request failed: %v", err)
	}
	if getResp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected status 200, got %d", getResp.StatusCode)
	}

	// 3. List needs review (admin)
	nrReq := httptest.NewRequest("GET", "/api/v1/wallet/withdrawals/admin/needs-review", nil)
	nrResp, err := app.Test(nrReq)
	if err != nil {
		t.Fatalf("needs-review request failed: %v", err)
	}
	if nrResp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected status 200, got %d", nrResp.StatusCode)
	}
}

func TestHTTP_AdminReviewWithdrawal(t *testing.T) {
	app := setupTestApp(&mockWalletService{}, &mockPayoutWalletService{})
	wID := uuid.New()

	payload, _ := json.Marshal(dto.AdminReviewWithdrawalRequest{
		Approve: true,
		Reason:  "Approved by finance officer",
	})

	req := httptest.NewRequest("POST", "/api/v1/wallet/withdrawals/"+wID.String()+"/review", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("review request failed: %v", err)
	}
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}
}

func TestHTTP_SetDefaultAndDisableWallet(t *testing.T) {
	app := setupTestApp(&mockWalletService{}, &mockPayoutWalletService{})
	tID := uuid.New()
	tuID := uuid.New()
	uwID := uuid.New()

	payload, _ := json.Marshal(map[string]string{
		"tenant_id":      tID.String(),
		"tenant_user_id": tuID.String(),
	})

	// 1. Set default
	defReq := httptest.NewRequest("PUT", "/api/v1/wallet/payout-wallets/"+uwID.String()+"/default", bytes.NewReader(payload))
	defReq.Header.Set("Content-Type", "application/json")
	defResp, err := app.Test(defReq)
	if err != nil {
		t.Fatalf("default request failed: %v", err)
	}
	if defResp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected status 200, got %d", defResp.StatusCode)
	}

	// 2. Disable
	disReq := httptest.NewRequest("DELETE", "/api/v1/wallet/payout-wallets/"+uwID.String(), bytes.NewReader(payload))
	disReq.Header.Set("Content-Type", "application/json")
	disResp, err := app.Test(disReq)
	if err != nil {
		t.Fatalf("disable request failed: %v", err)
	}
	if disResp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected status 200, got %d", disResp.StatusCode)
	}
}
