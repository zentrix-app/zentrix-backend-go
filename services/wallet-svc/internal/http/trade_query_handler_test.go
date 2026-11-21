package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/testutil"
)

func TestTradeQueryHandler_GetTradeDetail(t *testing.T) {
	tenantID := uuid.MustParse("00000000-0000-0000-0000-000000005101")
	f0ID := uuid.MustParse("10000000-0000-0000-0000-000000000001")
	f1ID := uuid.MustParse("10000000-0000-0000-0000-000000000002")
	f2ID := uuid.MustParse("10000000-0000-0000-0000-000000000003")
	tradeID := uuid.MustParse("70000000-0000-0000-0000-000000000001")

	trade := &entity.Transaction{
		ID:                    tradeID,
		TenantID:              tenantID,
		TenantUserID:          &f2ID,
		TradingAccountID:      uuid.New(),
		ExternalTransactionID: "88812345",
		Type:                  entity.TransactionTypeTrade,
		Symbol:                "XAUUSD",
		Lots:                  decimal.NewFromInt(125),
		CloseTime:             time.Now().UTC(),
		RebateAmount:          decimal.NewFromInt(1000),
		RebateCurrency:        "USD",
		RebateUsd:             decimal.NewFromInt(1000),
		Status:                entity.TransactionStatusProcessed,
	}

	r1 := decimal.NewFromInt(70)
	r2 := decimal.NewFromInt(40)
	commissions := []*entity.CommissionTransaction{
		{ID: uuid.New(), TenantID: tenantID, TransactionID: tradeID, BeneficiaryTenantUserID: f0ID, Role: entity.RoleF0, CommissionAmount: decimal.NewFromInt(300), R1Used: &r1, R2Used: &r2},
		{ID: uuid.New(), TenantID: tenantID, TransactionID: tradeID, BeneficiaryTenantUserID: f1ID, Role: entity.RoleF1, CommissionAmount: decimal.NewFromInt(420), R1Used: &r1, R2Used: &r2},
		{ID: uuid.New(), TenantID: tenantID, TransactionID: tradeID, BeneficiaryTenantUserID: f2ID, Role: entity.RoleF2, CommissionAmount: decimal.NewFromInt(280), R1Used: &r1, R2Used: &r2},
	}

	txRepo := &testutil.MockTransactionRepository{
		FindByExternalIDFn: func(ctx context.Context, tID uuid.UUID, extID string) (*entity.Transaction, error) {
			if extID == "88812345" {
				return trade, nil
			}
			return nil, errors.New("not found")
		},
		GetTradingAccountNumberFn: func(ctx context.Context, taID uuid.UUID) (string, error) {
			return "MT5-882190", nil
		},
	}

	commRepo := &testutil.MockCommissionRepository{
		FindByTransactionIDFn: func(ctx context.Context, txID uuid.UUID) ([]*entity.CommissionTransaction, error) {
			return commissions, nil
		},
	}

	tenantUserRepo := &testutil.MockTenantUserRepository{
		FindByIDFn: func(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error) {
			switch id {
			case f0ID:
				return &entity.TenantUser{ID: f0ID, Role: entity.RoleF0, UserName: "Nguyễn Văn Minh"}, nil
			case f1ID:
				return &entity.TenantUser{ID: f1ID, Role: entity.RoleF1, UserName: "Trần Thị Lan", TreePath: f0ID.String() + "/" + f1ID.String()}, nil
			case f2ID:
				return &entity.TenantUser{ID: f2ID, Role: entity.RoleF2, UserName: "Lê Văn Hùng", TreePath: f0ID.String() + "/" + f1ID.String() + "/" + f2ID.String()}, nil
			}
			return nil, errors.New("not found")
		},
	}

	walletRepo := &testutil.MockWalletRepository{
		FindByTenantUserFn: func(ctx context.Context, tID, tuID uuid.UUID, currency string) (*entity.WalletAccount, error) {
			return &entity.WalletAccount{AvailableBalance: decimal.NewFromInt(1250)}, nil
		},
	}

	tradeQuerySvc := service.NewTradeQueryService(txRepo, commRepo, tenantUserRepo, walletRepo)
	handler := NewTradeQueryHandler(logger.NewNopLogger(), tradeQuerySvc)

	e := echo.New()

	// Test 1: F0 view
	req := httptest.NewRequest(http.MethodGet, "/api/v1/wallet/trades/"+tenantID.String()+"/"+f0ID.String()+"/88812345", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetParamNames("tenantId", "tenantUserId", "ticket")
	c.SetParamValues(tenantID.String(), f0ID.String(), "88812345")

	if err := handler.GetTradeDetail(c); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var resp struct {
		Data dto.TradeDetailResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if resp.Data.Scope != "exchange" {
		t.Errorf("expected scope exchange, got %s", resp.Data.Scope)
	}
	if len(resp.Data.Recipients) != 3 {
		t.Errorf("expected 3 recipients for F0, got %d", len(resp.Data.Recipients))
	}

	// Test 2: F1 view
	req = httptest.NewRequest(http.MethodGet, "/api/v1/wallet/trades/"+tenantID.String()+"/"+f1ID.String()+"/88812345", nil)
	rec = httptest.NewRecorder()
	c = e.NewContext(req, rec)
	c.SetParamNames("tenantId", "tenantUserId", "ticket")
	c.SetParamValues(tenantID.String(), f1ID.String(), "88812345")

	if err := handler.GetTradeDetail(c); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if resp.Data.Scope != "branch" {
		t.Errorf("expected scope branch, got %s", resp.Data.Scope)
	}
	if len(resp.Data.Recipients) != 2 {
		t.Errorf("expected 2 recipients for F1, got %d", len(resp.Data.Recipients))
	}

	// Test 3: F2 view
	req = httptest.NewRequest(http.MethodGet, "/api/v1/wallet/trades/"+tenantID.String()+"/"+f2ID.String()+"/88812345", nil)
	rec = httptest.NewRecorder()
	c = e.NewContext(req, rec)
	c.SetParamNames("tenantId", "tenantUserId", "ticket")
	c.SetParamValues(tenantID.String(), f2ID.String(), "88812345")

	if err := handler.GetTradeDetail(c); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if resp.Data.Scope != "own" {
		t.Errorf("expected scope own, got %s", resp.Data.Scope)
	}
	if resp.Data.Rebate == nil || resp.Data.Rebate.String() != "280" {
		t.Errorf("expected rebate 280 for F2, got %v", resp.Data.Rebate)
	}
}
