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
	coremw "github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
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
				return &entity.TenantUser{ID: f0ID, TenantID: tenantID, Role: entity.RoleF0, UserName: "Nguyễn Văn Minh"}, nil
			case f1ID:
				return &entity.TenantUser{ID: f1ID, TenantID: tenantID, Role: entity.RoleF1, UserName: "Trần Thị Lan", TreePath: f0ID.String() + "/" + f1ID.String()}, nil
			case f2ID:
				return &entity.TenantUser{ID: f2ID, TenantID: tenantID, Role: entity.RoleF2, UserName: "Lê Văn Hùng", TreePath: f0ID.String() + "/" + f1ID.String() + "/" + f2ID.String()}, nil
			}
			return nil, errors.New("not found")
		},
	}

	walletRepo := &testutil.MockWalletRepository{
		FindByTenantUserFn: func(ctx context.Context, tID, tuID uuid.UUID, currency string) (*entity.WalletAccount, error) {
			return &entity.WalletAccount{AvailableBalance: decimal.NewFromInt(1250)}, nil
		},
	}

	tradeQuerySvc := service.NewTradeQueryService(txRepo, commRepo, tenantUserRepo, &testutil.MockAgreementRepository{}, walletRepo)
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

type spyTradeQueryService struct {
	service.TradeQueryService
	tenantID, viewerID uuid.UUID
	calls              int
	query              dto.TradeListQuery
}

func (s *spyTradeQueryService) GetTradeDetail(_ context.Context, tenantID, viewerID uuid.UUID, _ string) (*dto.TradeDetailResponse, error) {
	s.tenantID, s.viewerID, s.calls = tenantID, viewerID, s.calls+1
	return &dto.TradeDetailResponse{}, nil
}

func (s *spyTradeQueryService) GetOverviewAnalytics(_ context.Context, tenantID, viewerID uuid.UUID) (*dto.OverviewAnalyticsResponse, error) {
	s.tenantID, s.viewerID, s.calls = tenantID, viewerID, s.calls+1
	return &dto.OverviewAnalyticsResponse{}, nil
}

func (s *spyTradeQueryService) ListTrades(_ context.Context, tenantID, viewerID uuid.UUID, query dto.TradeListQuery) ([]dto.TradeListItem, response.Pagination, error) {
	s.tenantID, s.viewerID, s.calls, s.query = tenantID, viewerID, s.calls+1, query
	return []dto.TradeListItem{}, response.NewPagination(1, 20, 0), nil
}

func TestTradeQueryHandler_QueryViewerScoping(t *testing.T) {
	ownTenant, ownUser := uuid.New(), uuid.New()
	otherTenant, otherUser := uuid.New(), uuid.New()
	member := &security.CallerClaims{UserID: 1, TenantID: ownTenant, TenantUserID: ownUser}
	admin := &security.CallerClaims{IsAdmin: true, AdminID: "adm-1"}
	foreignQuery := "?tenantId=" + otherTenant.String() + "&tenantUserId=" + otherUser.String()

	cases := []struct {
		name               string
		caller             *security.CallerClaims
		query              string
		wantCode           int
		wantTenant, wantTU uuid.UUID
	}{
		{"member without params views self", member, "", http.StatusOK, ownTenant, ownUser},
		{"member query params are ignored", member, foreignQuery, http.StatusOK, ownTenant, ownUser},
		{"member token without membership", &security.CallerClaims{UserID: 1}, foreignQuery, http.StatusForbidden, uuid.Nil, uuid.Nil},
		{"no caller", nil, foreignQuery, http.StatusUnauthorized, uuid.Nil, uuid.Nil},
		{"admin picks viewer via params", admin, foreignQuery, http.StatusOK, otherTenant, otherUser},
		{"admin without params has no simulator fallback", admin, "", http.StatusBadRequest, uuid.Nil, uuid.Nil},
		{"admin with invalid params", admin, "?tenantId=bad&tenantUserId=" + otherUser.String(), http.StatusBadRequest, uuid.Nil, uuid.Nil},
	}

	routes := map[string]func(h *TradeQueryHandler, c echo.Context) error{
		"overview": func(h *TradeQueryHandler, c echo.Context) error { return h.GetOverviewAnalyticsDefault(c) },
		"list":     func(h *TradeQueryHandler, c echo.Context) error { return h.ListTradesDefault(c) },
		"ticket": func(h *TradeQueryHandler, c echo.Context) error {
			c.SetParamNames("ticket")
			c.SetParamValues("88812345")
			return h.GetTradeDetailByTicket(c)
		},
	}

	for routeName, call := range routes {
		for _, tc := range cases {
			t.Run(routeName+"/"+tc.name, func(t *testing.T) {
				svc := &spyTradeQueryService{}
				h := NewTradeQueryHandler(logger.NewNopLogger(), svc)
				req := httptest.NewRequest(http.MethodGet, "/x"+tc.query, nil)
				rec := httptest.NewRecorder()
				c := echo.New().NewContext(req, rec)
				if tc.caller == admin {
					asAdmin(c, uuid.New())
				} else if tc.caller != nil {
					c.Set(coremw.LocalsCaller, tc.caller)
				}
				if err := call(h, c); err != nil {
					t.Fatal(err)
				}
				if rec.Code != tc.wantCode {
					t.Fatalf("expected %d, got %d: %s", tc.wantCode, rec.Code, rec.Body.String())
				}
				if tc.wantCode != http.StatusOK {
					if svc.calls != 0 {
						t.Fatalf("service must not be called on rejection")
					}
					return
				}
				if svc.tenantID != tc.wantTenant || svc.viewerID != tc.wantTU {
					t.Fatalf("service viewed as %s/%s, want %s/%s", svc.tenantID, svc.viewerID, tc.wantTenant, tc.wantTU)
				}
			})
		}
	}
}

type errTradeQueryService struct {
	service.TradeQueryService
	err error
}

func (s *errTradeQueryService) GetOverviewAnalytics(context.Context, uuid.UUID, uuid.UUID) (*dto.OverviewAnalyticsResponse, error) {
	return nil, s.err
}

func (s *errTradeQueryService) ListTrades(context.Context, uuid.UUID, uuid.UUID, dto.TradeListQuery) ([]dto.TradeListItem, response.Pagination, error) {
	return nil, response.Pagination{}, s.err
}

func TestTradeQueryHandler_MapsViewerErrors(t *testing.T) {
	member := &security.CallerClaims{UserID: 1, TenantID: uuid.New(), TenantUserID: uuid.New()}
	cases := map[error]int{
		service.ErrTradeAccessDenied: http.StatusForbidden,
		service.ErrViewerNotFound:    http.StatusNotFound,
		errors.New("db down"):        http.StatusInternalServerError,
	}
	routes := map[string]func(h *TradeQueryHandler, c echo.Context) error{
		"overview": func(h *TradeQueryHandler, c echo.Context) error { return h.GetOverviewAnalyticsDefault(c) },
		"list":     func(h *TradeQueryHandler, c echo.Context) error { return h.ListTradesDefault(c) },
	}
	for name, call := range routes {
		for svcErr, want := range cases {
			h := NewTradeQueryHandler(logger.NewNopLogger(), &errTradeQueryService{err: svcErr})
			rec := httptest.NewRecorder()
			c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/x", nil), rec)
			c.Set(coremw.LocalsCaller, member)
			if err := call(h, c); err != nil {
				t.Fatal(err)
			}
			if rec.Code != want {
				t.Fatalf("%s with %v: got %d, want %d", name, svcErr, rec.Code, want)
			}
		}
	}
}

func TestRoutes_ListTradesWithoutPathParams(t *testing.T) {
	e := echo.New()
	keys := jwttest.NewPair(t)
	svc := &spyTradeQueryService{}
	log := newTestLogger()
	SetupRoutes(e, Handlers{
		TradeHandler:      NewTradeHandler(log, &mockAffiliateService{}),
		TradeQueryHandler: NewTradeQueryHandler(log, svc),
		TreeHandler:       NewTreeHandler(log, &mockTreeService{}),
		AgreementHandler:  NewAgreementHandler(log, &mockAgreementService{}),
		WalletHandler:     NewWalletHandler(log, &mockWalletService{}, &mockPayoutWalletService{}),
		WithdrawalHandler: NewWithdrawalHandler(log, &mockWalletService{}),
	}, nil, keys.Verifier, &testutil.MockTenantUserRepository{}, superAdminGuard())

	tenantID, tuID := uuid.New(), uuid.New()
	tok, err := keys.Signer.GenerateAccessToken(security.UserTokenClaims{UserID: 9, TenantID: tenantID, TenantUserID: tuID, Role: "F2"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/wallet/trades?limit=5", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if svc.tenantID != tenantID || svc.viewerID != tuID {
		t.Fatalf("listed as %s/%s, want caller %s/%s", svc.tenantID, svc.viewerID, tenantID, tuID)
	}
}

func TestTradeQueryHandler_ListTradesFilters(t *testing.T) {
	trader, agent := uuid.New(), uuid.New()
	list := func(query string) (*spyTradeQueryService, int) {
		svc := &spyTradeQueryService{}
		req := httptest.NewRequest(http.MethodGet, "/x?"+query, nil)
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(req, rec)
		c.Set(coremw.LocalsCaller, &security.CallerClaims{UserID: 1, TenantID: uuid.New(), TenantUserID: uuid.New()})
		if err := NewTradeQueryHandler(logger.NewNopLogger(), svc).ListTradesDefault(c); err != nil {
			t.Fatal(err)
		}
		return svc, rec.Code
	}

	svc, code := list("traderId=" + trader.String() + "&agentId=" + agent.String() + "&account=%2051234567%20&search=%20lan%20")
	if code != http.StatusOK {
		t.Fatalf("got %d", code)
	}
	q := svc.query
	if q.TraderID == nil || *q.TraderID != trader || q.AgentID == nil || *q.AgentID != agent || q.Account != "51234567" || q.Search != "lan" {
		t.Fatalf("filters not passed on: %+v", q)
	}

	if svc, _ = list(""); svc.query.TraderID != nil || svc.query.AgentID != nil {
		t.Fatalf("absent ids must not filter: %+v", svc.query)
	}
	for _, bad := range []string{"traderId=x", "agentId=x"} {
		if svc, code = list(bad); code != http.StatusBadRequest || svc.calls != 0 {
			t.Fatalf("%s: got %d with %d calls", bad, code, svc.calls)
		}
	}
}
