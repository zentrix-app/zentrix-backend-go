package http

import (
	"bytes"
	"context"
	"errors"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
	"net/http"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

func TestWalletHandler_GetBalance(t *testing.T) {
	log := newTestLogger()
	validTenantID := uuid.New()
	validUserID := uuid.New()

	t.Run("invalid tenantId", func(t *testing.T) {
		h := NewWalletHandler(log, &mockWalletService{}, &mockPayoutWalletService{})
		c, rec := newTestContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "tenantUserId")
		c.SetParamValues("invalid-uuid", validUserID.String())

		if err := h.GetBalance(c); err != nil {
			t.Fatalf("unexpected handler error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid tenantUserId", func(t *testing.T) {
		h := NewWalletHandler(log, &mockWalletService{}, &mockPayoutWalletService{})
		c, rec := newTestContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "tenantUserId")
		c.SetParamValues(validTenantID.String(), "invalid-uuid")

		if err := h.GetBalance(c); err != nil {
			t.Fatalf("unexpected handler error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("service error returns 500", func(t *testing.T) {
		walletSvc := &mockWalletService{
			getWalletFn: func(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.WalletAccount, error) {
				return nil, errors.New("db error")
			},
		}
		h := NewWalletHandler(log, walletSvc, &mockPayoutWalletService{})
		c, rec := newTestContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "tenantUserId")
		c.SetParamValues(validTenantID.String(), validUserID.String())

		if err := h.GetBalance(c); err != nil {
			t.Fatalf("unexpected handler error: %v", err)
		}
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("expected status 500, got %d", rec.Code)
		}
	})

	t.Run("success returns 200", func(t *testing.T) {
		walletSvc := &mockWalletService{
			getWalletFn: func(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.WalletAccount, error) {
				return &entity.WalletAccount{
					ID:               uuid.New(),
					TenantID:         tenantID,
					TenantUserID:     tenantUserID,
					AvailableBalance: decimal.NewFromFloat(500.25),
					PendingBalance:   decimal.NewFromFloat(50.00),
					TotalWithdrawn:   decimal.NewFromFloat(100.00),
				}, nil
			},
		}
		h := NewWalletHandler(log, walletSvc, &mockPayoutWalletService{})
		c, rec := newTestContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "tenantUserId")
		c.SetParamValues(validTenantID.String(), validUserID.String())

		if err := h.GetBalance(c); err != nil {
			t.Fatalf("unexpected handler error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("expected status 200, got %d", rec.Code)
		}
	})
}

func TestWalletHandler_RegisterPayoutWallet(t *testing.T) {
	log := newTestLogger()
	validTenantID := uuid.New().String()
	validUserID := uuid.New().String()
	validAddr := "0x71C84183204990235b575445637270B767E91102"

	t.Run("invalid json body", func(t *testing.T) {
		h := NewWalletHandler(log, &mockWalletService{}, &mockPayoutWalletService{})
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString("{invalid-json"))
		asMember(c, validTenantID, validUserID)

		if err := h.RegisterPayoutWallet(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid tenant_id", func(t *testing.T) {
		h := NewWalletHandler(log, &mockWalletService{}, &mockPayoutWalletService{})
		body := `{"tenant_id":"bad","tenant_user_id":"` + validUserID + `","wallet_address":"` + validAddr + `"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validUserID)

		if err := h.RegisterPayoutWallet(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid tenant_user_id", func(t *testing.T) {
		h := NewWalletHandler(log, &mockWalletService{}, &mockPayoutWalletService{})
		body := `{"tenant_id":"` + validTenantID + `","tenant_user_id":"bad","wallet_address":"` + validAddr + `"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validUserID)

		if err := h.RegisterPayoutWallet(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("service error returns 400", func(t *testing.T) {
		payoutSvc := &mockPayoutWalletService{
			registerWalletFn: func(ctx context.Context, tenantID, tenantUserID uuid.UUID, walletAddress string) (*entity.UserWallet, string, error) {
				return nil, "", service.ErrInvalidWalletAddress
			},
		}
		h := NewWalletHandler(log, &mockWalletService{}, payoutSvc)
		body := `{"tenant_id":"` + validTenantID + `","tenant_user_id":"` + validUserID + `","wallet_address":"` + validAddr + `"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validUserID)

		if err := h.RegisterPayoutWallet(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("success in local env includes otp_code", func(t *testing.T) {
		_ = os.Setenv("APP_ENV", "local")
		defer os.Unsetenv("APP_ENV")

		h := NewWalletHandler(log, &mockWalletService{}, &mockPayoutWalletService{})
		body := `{"tenant_id":"` + validTenantID + `","tenant_user_id":"` + validUserID + `","wallet_address":"` + validAddr + `"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validUserID)

		if err := h.RegisterPayoutWallet(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusCreated {
			t.Errorf("expected status 201, got %d", rec.Code)
		}
		if !bytes.Contains(rec.Body.Bytes(), []byte("otp_code")) {
			t.Errorf("expected response to contain otp_code in local environment")
		}
	})

	t.Run("success in production excludes otp_code", func(t *testing.T) {
		_ = os.Setenv("APP_ENV", "production")
		defer os.Unsetenv("APP_ENV")

		h := NewWalletHandler(log, &mockWalletService{}, &mockPayoutWalletService{})
		body := `{"tenant_id":"` + validTenantID + `","tenant_user_id":"` + validUserID + `","wallet_address":"` + validAddr + `"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validUserID)

		if err := h.RegisterPayoutWallet(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusCreated {
			t.Errorf("expected status 201, got %d", rec.Code)
		}
		if bytes.Contains(rec.Body.Bytes(), []byte("otp_code")) {
			t.Errorf("expected response to NOT contain otp_code in production environment")
		}
	})
}

func TestWalletHandler_VerifyPayoutWalletOtp(t *testing.T) {
	log := newTestLogger()
	validTenantID := uuid.New().String()
	validUserID := uuid.New().String()
	validWalletID := uuid.New().String()

	t.Run("invalid json body", func(t *testing.T) {
		h := NewWalletHandler(log, &mockWalletService{}, &mockPayoutWalletService{})
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString("{bad-json"))
		asMember(c, validTenantID, validUserID)

		if err := h.VerifyPayoutWalletOtp(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid tenant_id", func(t *testing.T) {
		h := NewWalletHandler(log, &mockWalletService{}, &mockPayoutWalletService{})
		body := `{"tenant_id":"bad","tenant_user_id":"` + validUserID + `","user_wallet_id":"` + validWalletID + `","otp_code":"123456"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validUserID)

		if err := h.VerifyPayoutWalletOtp(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid tenant_user_id", func(t *testing.T) {
		h := NewWalletHandler(log, &mockWalletService{}, &mockPayoutWalletService{})
		body := `{"tenant_id":"` + validTenantID + `","tenant_user_id":"bad","user_wallet_id":"` + validWalletID + `","otp_code":"123456"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validUserID)

		if err := h.VerifyPayoutWalletOtp(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid user_wallet_id", func(t *testing.T) {
		h := NewWalletHandler(log, &mockWalletService{}, &mockPayoutWalletService{})
		body := `{"tenant_id":"` + validTenantID + `","tenant_user_id":"` + validUserID + `","user_wallet_id":"bad","otp_code":"123456"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validUserID)

		if err := h.VerifyPayoutWalletOtp(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("service error returns 400", func(t *testing.T) {
		payoutSvc := &mockPayoutWalletService{
			verifyWalletOtpFn: func(ctx context.Context, tenantID, tenantUserID, userWalletID uuid.UUID, otpCode string) (*entity.UserWallet, error) {
				return nil, service.ErrInvalidOtp
			},
		}
		h := NewWalletHandler(log, &mockWalletService{}, payoutSvc)
		body := `{"tenant_id":"` + validTenantID + `","tenant_user_id":"` + validUserID + `","user_wallet_id":"` + validWalletID + `","otp_code":"000000"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validUserID)

		if err := h.VerifyPayoutWalletOtp(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("success returns 200", func(t *testing.T) {
		h := NewWalletHandler(log, &mockWalletService{}, &mockPayoutWalletService{})
		body := `{"tenant_id":"` + validTenantID + `","tenant_user_id":"` + validUserID + `","user_wallet_id":"` + validWalletID + `","otp_code":"123456"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validUserID)

		if err := h.VerifyPayoutWalletOtp(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("expected status 200, got %d", rec.Code)
		}
	})
}

func TestWalletHandler_ListPayoutWallets(t *testing.T) {
	log := newTestLogger()
	validTenantID := uuid.New()
	validUserID := uuid.New()

	t.Run("invalid tenantId", func(t *testing.T) {
		h := NewWalletHandler(log, &mockWalletService{}, &mockPayoutWalletService{})
		c, rec := newTestContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "tenantUserId")
		c.SetParamValues("bad", validUserID.String())

		if err := h.ListPayoutWallets(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid tenantUserId", func(t *testing.T) {
		h := NewWalletHandler(log, &mockWalletService{}, &mockPayoutWalletService{})
		c, rec := newTestContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "tenantUserId")
		c.SetParamValues(validTenantID.String(), "bad")

		if err := h.ListPayoutWallets(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("service error returns 500", func(t *testing.T) {
		payoutSvc := &mockPayoutWalletService{
			listWalletsFn: func(ctx context.Context, tenantID, tenantUserID uuid.UUID) ([]*entity.UserWallet, error) {
				return nil, errors.New("db error")
			},
		}
		h := NewWalletHandler(log, &mockWalletService{}, payoutSvc)
		c, rec := newTestContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "tenantUserId")
		c.SetParamValues(validTenantID.String(), validUserID.String())

		if err := h.ListPayoutWallets(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("expected status 500, got %d", rec.Code)
		}
	})

	t.Run("success returns 200", func(t *testing.T) {
		payoutSvc := &mockPayoutWalletService{
			listWalletsFn: func(ctx context.Context, tenantID, tenantUserID uuid.UUID) ([]*entity.UserWallet, error) {
				return []*entity.UserWallet{
					{ID: uuid.New(), TenantID: tenantID, TenantUserID: tenantUserID, Status: "ACTIVE", IsDefault: true},
				}, nil
			},
		}
		h := NewWalletHandler(log, &mockWalletService{}, payoutSvc)
		c, rec := newTestContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "tenantUserId")
		c.SetParamValues(validTenantID.String(), validUserID.String())

		if err := h.ListPayoutWallets(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("expected status 200, got %d", rec.Code)
		}
	})
}
