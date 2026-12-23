package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	coremw "github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

func TestWithdrawalHandler_RequestWithdrawal(t *testing.T) {
	log := newTestLogger()
	validTenantID := uuid.New().String()
	validUserID := uuid.New().String()
	validWalletID := uuid.New().String()
	validAddr := "0x71C84183204990235b575445637270B767E91102"

	t.Run("invalid json body", func(t *testing.T) {
		h := NewWithdrawalHandler(log, &mockWalletService{})
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString("{bad-json"))
		asMember(c, validTenantID, validUserID)

		if err := h.RequestWithdrawal(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid tenant_id", func(t *testing.T) {
		h := NewWithdrawalHandler(log, &mockWalletService{})
		body := `{"tenant_id":"bad","tenant_user_id":"` + validUserID + `","user_wallet_id":"` + validWalletID + `","amount":"50.00"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validUserID)

		if err := h.RequestWithdrawal(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid tenant_user_id", func(t *testing.T) {
		h := NewWithdrawalHandler(log, &mockWalletService{})
		body := `{"tenant_id":"` + validTenantID + `","tenant_user_id":"bad","user_wallet_id":"` + validWalletID + `","amount":"50.00"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validUserID)

		if err := h.RequestWithdrawal(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid user_wallet_id", func(t *testing.T) {
		h := NewWithdrawalHandler(log, &mockWalletService{})
		body := `{"tenant_id":"` + validTenantID + `","tenant_user_id":"` + validUserID + `","user_wallet_id":"bad","amount":"50.00"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validUserID)

		if err := h.RequestWithdrawal(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid amount format", func(t *testing.T) {
		h := NewWithdrawalHandler(log, &mockWalletService{})
		body := `{"tenant_id":"` + validTenantID + `","tenant_user_id":"` + validUserID + `","user_wallet_id":"` + validWalletID + `","amount":"not-a-decimal"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validUserID)

		if err := h.RequestWithdrawal(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("service error returns 400", func(t *testing.T) {
		walletSvc := &mockWalletService{
			requestWithdrawalFn: func(ctx context.Context, cmd service.RequestWithdrawalCommand) (*entity.Withdrawal, error) {
				return nil, repository.ErrInsufficientBalance
			},
		}
		h := NewWithdrawalHandler(log, walletSvc)
		body := `{"tenant_id":"` + validTenantID + `","tenant_user_id":"` + validUserID + `","user_wallet_id":"` + validWalletID + `","amount":"1000.00","wallet_address":"` + validAddr + `"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validUserID)

		if err := h.RequestWithdrawal(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("success returns 201", func(t *testing.T) {
		walletSvc := &mockWalletService{
			requestWithdrawalFn: func(ctx context.Context, cmd service.RequestWithdrawalCommand) (*entity.Withdrawal, error) {
				return &entity.Withdrawal{
					ID:            uuid.New(),
					TenantID:      cmd.TenantID,
					TenantUserID:  cmd.TenantUserID,
					Amount:        cmd.Amount,
					Fee:           decimal.NewFromFloat(0.2),
					ReceiveAmount: cmd.Amount.Sub(decimal.NewFromFloat(0.2)),
					Status:        "REQUESTED",
				}, nil
			},
		}
		h := NewWithdrawalHandler(log, walletSvc)
		body := `{"tenant_id":"` + validTenantID + `","tenant_user_id":"` + validUserID + `","user_wallet_id":"` + validWalletID + `","amount":"100.00","wallet_address":"` + validAddr + `"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validUserID)

		if err := h.RequestWithdrawal(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusCreated {
			t.Errorf("expected status 201, got %d", rec.Code)
		}
	})
}

const validConfirmBody = `{"block_number":123,"tx_hash":"0x60e5a0990b60e5a0990b60e5a0990b60e5a0990b60e5a0990b60e5a0990babcd"}`

func TestWithdrawalHandler_ConfirmRequiresOnChainDetails(t *testing.T) {
	hash := "0x60e5a0990b60e5a0990b60e5a0990b60e5a0990b60e5a0990b60e5a0990babcd"
	for name, body := range map[string]string{
		"empty body":    `{}`,
		"missing hash":  `{"block_number":123}`,
		"short hash":    `{"block_number":123,"tx_hash":"0xabc"}`,
		"missing block": `{"tx_hash":"` + hash + `"}`,
		"zero block":    `{"block_number":0,"tx_hash":"` + hash + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			called := false
			h := NewWithdrawalHandler(newTestLogger(), &mockWalletService{
				confirmWithdrawalFn: func(context.Context, uuid.UUID, int64, string) (*entity.Withdrawal, error) {
					called = true
					return &entity.Withdrawal{}, nil
				},
			})
			c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
			c.SetParamNames("id")
			c.SetParamValues(uuid.NewString())
			asAdmin(c, uuid.New())
			if err := h.ConfirmWithdrawal(c); err != nil {
				t.Fatal(err)
			}
			if rec.Code != http.StatusBadRequest || called {
				t.Errorf("expected 400 without settling, got %d (settled %v)", rec.Code, called)
			}
		})
	}
}

func TestWithdrawalHandler_ConfirmWithdrawal(t *testing.T) {
	log := newTestLogger()
	validID := uuid.New()
	adminID := uuid.New()

	t.Run("invalid withdrawal id param", func(t *testing.T) {
		h := NewWithdrawalHandler(log, &mockWalletService{})
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(validConfirmBody))
		c.SetParamNames("id")
		c.SetParamValues("bad-uuid")

		if err := h.ConfirmWithdrawal(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid request body", func(t *testing.T) {
		h := NewWithdrawalHandler(log, &mockWalletService{})
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString("{bad-json"))
		c.SetParamNames("id")
		c.SetParamValues(validID.String())

		if err := h.ConfirmWithdrawal(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("service error returns 400", func(t *testing.T) {
		walletSvc := &mockWalletService{
			confirmWithdrawalFn: func(ctx context.Context, withdrawalID uuid.UUID, blockNumber int64, txHash string) (*entity.Withdrawal, error) {
				return nil, fmt.Errorf("%w: cannot settle CONFIRMED withdrawal", service.ErrWithdrawalNotSettleable)
			},
		}
		h := NewWithdrawalHandler(log, walletSvc)
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(validConfirmBody))
		c.SetParamNames("id")
		c.SetParamValues(validID.String())
		asAdmin(c, adminID)

		if err := h.ConfirmWithdrawal(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusConflict {
			t.Errorf("expected status 409, got %d", rec.Code)
		}
	})

	t.Run("success returns 200", func(t *testing.T) {
		h := NewWithdrawalHandler(log, &mockWalletService{})
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(validConfirmBody))
		c.SetParamNames("id")
		c.SetParamValues(validID.String())
		asAdmin(c, adminID)

		if err := h.ConfirmWithdrawal(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("expected status 200, got %d", rec.Code)
		}
	})
}

func TestWithdrawalHandler_FailWithdrawal(t *testing.T) {
	log := newTestLogger()
	validID := uuid.New()
	adminID := uuid.New()

	t.Run("invalid withdrawal id param", func(t *testing.T) {
		h := NewWithdrawalHandler(log, &mockWalletService{})
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(`{"reason":"network gas failed"}`))
		c.SetParamNames("id")
		c.SetParamValues("bad-uuid")

		if err := h.FailWithdrawal(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid request body", func(t *testing.T) {
		h := NewWithdrawalHandler(log, &mockWalletService{})
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString("{bad-json"))
		c.SetParamNames("id")
		c.SetParamValues(validID.String())

		if err := h.FailWithdrawal(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("service error returns 400", func(t *testing.T) {
		walletSvc := &mockWalletService{
			failWithdrawalFn: func(ctx context.Context, withdrawalID uuid.UUID, reason string) (*entity.Withdrawal, error) {
				return nil, fmt.Errorf("%w: cannot settle CONFIRMED withdrawal", service.ErrWithdrawalNotSettleable)
			},
		}
		h := NewWithdrawalHandler(log, walletSvc)
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(`{"reason":"network error"}`))
		c.SetParamNames("id")
		c.SetParamValues(validID.String())
		asAdmin(c, adminID)

		if err := h.FailWithdrawal(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusConflict {
			t.Errorf("expected status 409, got %d", rec.Code)
		}
	})

	t.Run("success returns 200", func(t *testing.T) {
		h := NewWithdrawalHandler(log, &mockWalletService{})
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(`{"reason":"network error"}`))
		c.SetParamNames("id")
		c.SetParamValues(validID.String())
		asAdmin(c, adminID)

		if err := h.FailWithdrawal(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("expected status 200, got %d", rec.Code)
		}
	})
}

func TestWithdrawalHandler_SettleRecordsReviewer(t *testing.T) {
	log := newTestLogger()
	validID, adminID := uuid.New(), uuid.New()

	for _, tc := range []struct {
		name string
		body string
		call func(*WithdrawalHandler, echo.Context) error
	}{
		{"confirm", validConfirmBody, (*WithdrawalHandler).ConfirmWithdrawal},
		{"fail", `{"reason":"tx never mined"}`, (*WithdrawalHandler).FailWithdrawal},
	} {
		t.Run(tc.name+" without admin identity is forbidden", func(t *testing.T) {
			h := NewWithdrawalHandler(log, &mockWalletService{})
			c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(tc.body))
			c.SetParamNames("id")
			c.SetParamValues(validID.String())
			if err := tc.call(h, c); err != nil {
				t.Fatal(err)
			}
			if rec.Code != http.StatusForbidden {
				t.Errorf("expected 403, got %d", rec.Code)
			}
		})

		t.Run(tc.name+" passes the admin as reviewer", func(t *testing.T) {
			svc := &mockWalletService{}
			h := NewWithdrawalHandler(log, svc)
			c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(tc.body))
			c.SetParamNames("id")
			c.SetParamValues(validID.String())
			asAdmin(c, adminID)
			if err := tc.call(h, c); err != nil {
				t.Fatal(err)
			}
			if rec.Code != http.StatusOK || svc.lastAdminID != adminID {
				t.Errorf("expected 200 with reviewer %s, got %d / %s", adminID, rec.Code, svc.lastAdminID)
			}
		})
	}
}

func TestWithdrawalHandler_ListWithdrawals(t *testing.T) {
	log := newTestLogger()
	tenantID := uuid.New()
	tenantUserID := uuid.New()

	t.Run("unauthenticated rejected", func(t *testing.T) {
		h := NewWithdrawalHandler(log, &mockWalletService{})
		c, rec := newTestContext(http.MethodGet, "/withdrawals", nil)
		if err := h.ListWithdrawals(c); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("expected 401, got %d", rec.Code)
		}
	})

	t.Run("user lists own withdrawals successfully with pagination", func(t *testing.T) {
		svc := &mockWalletService{
			listWithdrawalsFn: func(ctx context.Context, tID, tuID uuid.UUID, limit, offset int) ([]entity.Withdrawal, int64, error) {
				if tID != tenantID || tuID != tenantUserID {
					return nil, 0, errors.New("mismatched IDs")
				}
				if limit != 10 || offset != 10 {
					return nil, 0, errors.New("unexpected limit/offset")
				}
				return []entity.Withdrawal{
					{ID: uuid.New(), TenantID: tID, TenantUserID: tuID, Status: "CONFIRMED"},
				}, 25, nil
			},
		}
		h := NewWithdrawalHandler(log, svc)
		c, rec := newTestContext(http.MethodGet, "/withdrawals?page=2&page_size=10", nil)
		c.Set(coremw.LocalsCaller, &security.CallerClaims{
			TenantID:     tenantID,
			TenantUserID: tenantUserID,
			IsAdmin:      false,
		})

		if err := h.ListWithdrawals(c); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var body struct {
			Pagination struct {
				Page       int   `json:"page"`
				PageSize   int   `json:"page_size"`
				TotalItems int64 `json:"total_items"`
				TotalPages int   `json:"total_pages"`
			} `json:"pagination"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		if body.Pagination.Page != 2 || body.Pagination.PageSize != 10 || body.Pagination.TotalItems != 25 || body.Pagination.TotalPages != 3 {
			t.Errorf("unexpected pagination metadata: %+v", body.Pagination)
		}
	})

	t.Run("IDOR check forbids mismatched tenant or user for non-admin", func(t *testing.T) {
		h := NewWithdrawalHandler(log, &mockWalletService{})
		c, rec := newTestContext(http.MethodGet, "/withdrawals", nil)
		c.SetParamNames("tenantId", "tenantUserId")
		c.SetParamValues(tenantID.String(), uuid.New().String()) // other user
		c.Set(coremw.LocalsCaller, &security.CallerClaims{
			TenantID:     tenantID,
			TenantUserID: tenantUserID,
			IsAdmin:      false,
		})

		if err := h.ListWithdrawals(c); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusForbidden {
			t.Errorf("expected 403, got %d", rec.Code)
		}
	})
}
