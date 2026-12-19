package http

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

type mockAutoWithdrawService struct {
	getFn    func(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.AutoWithdrawConfig, error)
	updateFn func(ctx context.Context, cmd service.UpdateAutoWithdrawCommand) (*entity.AutoWithdrawConfig, error)
}

func (m *mockAutoWithdrawService) GetConfig(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.AutoWithdrawConfig, error) {
	return m.getFn(ctx, tenantID, tenantUserID)
}

func (m *mockAutoWithdrawService) UpdateConfig(ctx context.Context, cmd service.UpdateAutoWithdrawCommand) (*entity.AutoWithdrawConfig, error) {
	return m.updateFn(ctx, cmd)
}

func TestAutoWithdrawHandler_GetAndUpdate(t *testing.T) {
	e := echo.New()
	tID := uuid.New()
	tuID := uuid.New()
	wID := uuid.New()

	h := NewAutoWithdrawHandler(newTestLogger(), &mockAutoWithdrawService{
		getFn: func(_ context.Context, gotT, gotTU uuid.UUID) (*entity.AutoWithdrawConfig, error) {
			return &entity.AutoWithdrawConfig{
				TenantID:     gotT,
				TenantUserID: gotTU,
				Enabled:      false,
				Threshold:    entity.DefaultAutoWithdrawThreshold,
			}, nil
		},
		updateFn: func(_ context.Context, cmd service.UpdateAutoWithdrawCommand) (*entity.AutoWithdrawConfig, error) {
			if !cmd.Threshold.Equal(decimal.RequireFromString("150.5")) {
				t.Fatalf("threshold = %s, want 150.5", cmd.Threshold)
			}
			if !cmd.Enabled || cmd.UserWalletID == nil || *cmd.UserWalletID != wID {
				t.Fatalf("unexpected cmd: %+v", cmd)
			}
			return &entity.AutoWithdrawConfig{
				TenantID:     cmd.TenantID,
				TenantUserID: cmd.TenantUserID,
				Enabled:      cmd.Enabled,
				Threshold:    cmd.Threshold,
				UserWalletID: cmd.UserWalletID,
			}, nil
		},
	})

	// GET
	req := httptest.NewRequest(http.MethodGet, "/api/v1/wallet/auto-withdraw/"+tID.String()+"/"+tuID.String(), nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetParamNames("tenantId", "tenantUserId")
	c.SetParamValues(tID.String(), tuID.String())
	if err := h.GetConfig(c); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", rec.Code)
	}

	// PUT with numeric threshold (matching zentrix-frontend UpdateAutoWithdrawPayload)
	body, _ := json.Marshal(map[string]any{
		"tenant_id":      tID.String(),
		"tenant_user_id": tuID.String(),
		"enabled":        true,
		"threshold":      150.5,
		"user_wallet_id": wID.String(),
	})
	req = httptest.NewRequest(http.MethodPut, "/api/v1/wallet/auto-withdraw", bytes.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec = httptest.NewRecorder()
	c = e.NewContext(req, rec)
	asMember(c, tID.String(), tuID.String())
	if err := h.UpdateConfig(c); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}
