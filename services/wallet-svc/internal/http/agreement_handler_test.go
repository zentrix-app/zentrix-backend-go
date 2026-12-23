package http

import (
	"bytes"
	"context"
	"errors"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

func TestAgreementHandler_SetR1(t *testing.T) {
	log := newTestLogger()
	validTenantID := uuid.New().String()
	validF0ID := uuid.New().String()
	validF1ID := uuid.New().String()

	t.Run("invalid json body", func(t *testing.T) {
		h := NewAgreementHandler(log, &mockAgreementService{})
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString("{bad-json"))
		asMember(c, validTenantID, validF0ID)

		if err := h.SetR1(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid tenant_id", func(t *testing.T) {
		h := NewAgreementHandler(log, &mockAgreementService{})
		body := `{"tenant_id":"bad","f0_tenant_user_id":"` + validF0ID + `","f1_tenant_user_id":"` + validF1ID + `","rate":"0.5"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validF0ID)

		if err := h.SetR1(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid f0_tenant_user_id", func(t *testing.T) {
		h := NewAgreementHandler(log, &mockAgreementService{})
		body := `{"tenant_id":"` + validTenantID + `","f0_tenant_user_id":"bad","f1_tenant_user_id":"` + validF1ID + `","rate":"0.5"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validF0ID)

		if err := h.SetR1(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid f1_tenant_user_id", func(t *testing.T) {
		h := NewAgreementHandler(log, &mockAgreementService{})
		body := `{"tenant_id":"` + validTenantID + `","f0_tenant_user_id":"` + validF0ID + `","f1_tenant_user_id":"bad","rate":"0.5"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validF0ID)

		if err := h.SetR1(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid rate decimal", func(t *testing.T) {
		h := NewAgreementHandler(log, &mockAgreementService{})
		body := `{"tenant_id":"` + validTenantID + `","f0_tenant_user_id":"` + validF0ID + `","f1_tenant_user_id":"` + validF1ID + `","rate":"not-a-number"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validF0ID)

		if err := h.SetR1(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("service error returns 400", func(t *testing.T) {
		agreementSvc := &mockAgreementService{
			setR1Fn: func(ctx context.Context, tenantID, f0TenantUserID, f1TenantUserID uuid.UUID, rate decimal.Decimal) (*entity.CommissionAgreement, error) {
				return nil, service.ErrInvalidAgreementRate
			},
		}
		h := NewAgreementHandler(log, agreementSvc)
		body := `{"tenant_id":"` + validTenantID + `","f0_tenant_user_id":"` + validF0ID + `","f1_tenant_user_id":"` + validF1ID + `","rate":"1.5"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validF0ID)

		if err := h.SetR1(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("success returns 200", func(t *testing.T) {
		h := NewAgreementHandler(log, &mockAgreementService{})
		body := `{"tenant_id":"` + validTenantID + `","f0_tenant_user_id":"` + validF0ID + `","f1_tenant_user_id":"` + validF1ID + `","rate":"0.5"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validF0ID)

		if err := h.SetR1(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("expected status 200, got %d", rec.Code)
		}
	})
}

func TestAgreementHandler_SetR2(t *testing.T) {
	log := newTestLogger()
	validTenantID := uuid.New().String()
	validF1ID := uuid.New().String()

	t.Run("invalid json body", func(t *testing.T) {
		h := NewAgreementHandler(log, &mockAgreementService{})
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString("{bad-json"))
		asMember(c, validTenantID, validF1ID)

		if err := h.SetR2(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid tenant_id", func(t *testing.T) {
		h := NewAgreementHandler(log, &mockAgreementService{})
		body := `{"tenant_id":"bad","f1_tenant_user_id":"` + validF1ID + `","rate":"0.2"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validF1ID)

		if err := h.SetR2(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid f1_tenant_user_id", func(t *testing.T) {
		h := NewAgreementHandler(log, &mockAgreementService{})
		body := `{"tenant_id":"` + validTenantID + `","f1_tenant_user_id":"bad","rate":"0.2"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validF1ID)

		if err := h.SetR2(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid rate", func(t *testing.T) {
		h := NewAgreementHandler(log, &mockAgreementService{})
		body := `{"tenant_id":"` + validTenantID + `","f1_tenant_user_id":"` + validF1ID + `","rate":"not-a-number"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validF1ID)

		if err := h.SetR2(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("service error returns 400", func(t *testing.T) {
		agreementSvc := &mockAgreementService{
			setR2Fn: func(ctx context.Context, tenantID, f1TenantUserID uuid.UUID, rate decimal.Decimal) (*entity.CommissionAgreement, error) {
				return nil, service.ErrNotF1IB
			},
		}
		h := NewAgreementHandler(log, agreementSvc)
		body := `{"tenant_id":"` + validTenantID + `","f1_tenant_user_id":"` + validF1ID + `","rate":"0.3"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validF1ID)

		if err := h.SetR2(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("success returns 200", func(t *testing.T) {
		h := NewAgreementHandler(log, &mockAgreementService{})
		body := `{"tenant_id":"` + validTenantID + `","f1_tenant_user_id":"` + validF1ID + `","rate":"0.2"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validF1ID)

		if err := h.SetR2(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("expected status 200, got %d", rec.Code)
		}
	})
}

func TestAgreementHandler_GetCurrentR1(t *testing.T) {
	log := newTestLogger()
	validTenantID := uuid.New()
	validF0ID := uuid.New()
	validF1ID := uuid.New()

	t.Run("invalid tenantId", func(t *testing.T) {
		h := NewAgreementHandler(log, &mockAgreementService{})
		c, rec := newTestContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "f0Id", "f1Id")
		c.SetParamValues("bad", validF0ID.String(), validF1ID.String())

		if err := h.GetCurrentR1(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid f0Id", func(t *testing.T) {
		h := NewAgreementHandler(log, &mockAgreementService{})
		c, rec := newTestContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "f0Id", "f1Id")
		c.SetParamValues(validTenantID.String(), "bad", validF1ID.String())

		if err := h.GetCurrentR1(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid f1Id", func(t *testing.T) {
		h := NewAgreementHandler(log, &mockAgreementService{})
		c, rec := newTestContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "f0Id", "f1Id")
		c.SetParamValues(validTenantID.String(), validF0ID.String(), "bad")

		if err := h.GetCurrentR1(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("not found returns 404", func(t *testing.T) {
		agreementSvc := &mockAgreementService{
			getCurrentR1Fn: func(ctx context.Context, tenantID, f0TenantUserID, f1TenantUserID uuid.UUID) (*entity.CommissionAgreement, error) {
				return nil, repository.ErrAgreementNotFound
			},
		}
		h := NewAgreementHandler(log, agreementSvc)
		c, rec := newTestContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "f0Id", "f1Id")
		c.SetParamValues(validTenantID.String(), validF0ID.String(), validF1ID.String())

		if err := h.GetCurrentR1(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusNotFound {
			t.Errorf("expected status 404, got %d", rec.Code)
		}
	})

	t.Run("success returns 200", func(t *testing.T) {
		h := NewAgreementHandler(log, &mockAgreementService{})
		c, rec := newTestContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "f0Id", "f1Id")
		c.SetParamValues(validTenantID.String(), validF0ID.String(), validF1ID.String())

		if err := h.GetCurrentR1(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("expected status 200, got %d", rec.Code)
		}
	})
}

func TestAgreementHandler_GetCurrentR2(t *testing.T) {
	log := newTestLogger()
	validTenantID := uuid.New()
	validF1ID := uuid.New()

	t.Run("invalid tenantId", func(t *testing.T) {
		h := NewAgreementHandler(log, &mockAgreementService{})
		c, rec := newTestContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "f1Id")
		c.SetParamValues("bad", validF1ID.String())

		if err := h.GetCurrentR2(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid f1Id", func(t *testing.T) {
		h := NewAgreementHandler(log, &mockAgreementService{})
		c, rec := newTestContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "f1Id")
		c.SetParamValues(validTenantID.String(), "bad")

		if err := h.GetCurrentR2(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("not found returns 404", func(t *testing.T) {
		agreementSvc := &mockAgreementService{
			getCurrentR2Fn: func(ctx context.Context, tenantID, f1TenantUserID uuid.UUID) (*entity.CommissionAgreement, error) {
				return nil, repository.ErrAgreementNotFound
			},
		}
		h := NewAgreementHandler(log, agreementSvc)
		c, rec := newTestContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "f1Id")
		c.SetParamValues(validTenantID.String(), validF1ID.String())

		if err := h.GetCurrentR2(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusNotFound {
			t.Errorf("expected status 404, got %d", rec.Code)
		}
	})

	t.Run("success returns 200", func(t *testing.T) {
		h := NewAgreementHandler(log, &mockAgreementService{})
		c, rec := newTestContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "f1Id")
		c.SetParamValues(validTenantID.String(), validF1ID.String())

		if err := h.GetCurrentR2(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("expected status 200, got %d", rec.Code)
		}
	})
}

func TestAgreementHandler_ListHistory(t *testing.T) {
	log := newTestLogger()
	validTenantID := uuid.New()
	validParentID := uuid.New()

	t.Run("invalid tenantId", func(t *testing.T) {
		h := NewAgreementHandler(log, &mockAgreementService{})
		c, rec := newTestContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "parentTenantUserId")
		c.SetParamValues("bad", validParentID.String())

		if err := h.ListHistory(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid parentTenantUserId", func(t *testing.T) {
		h := NewAgreementHandler(log, &mockAgreementService{})
		c, rec := newTestContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "parentTenantUserId")
		c.SetParamValues(validTenantID.String(), "bad")

		if err := h.ListHistory(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("service error returns 500", func(t *testing.T) {
		agreementSvc := &mockAgreementService{
			listAgreementHistoryFn: func(ctx context.Context, tenantID, parentTenantUserID uuid.UUID, limit, offset int) ([]*entity.CommissionAgreement, error) {
				return nil, errors.New("db error")
			},
		}
		h := NewAgreementHandler(log, agreementSvc)
		c, rec := newTestContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "parentTenantUserId")
		c.SetParamValues(validTenantID.String(), validParentID.String())

		if err := h.ListHistory(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("expected status 500, got %d", rec.Code)
		}
	})

	t.Run("success returns 200", func(t *testing.T) {
		agreementSvc := &mockAgreementService{
			listAgreementHistoryFn: func(ctx context.Context, tenantID, parentTenantUserID uuid.UUID, limit, offset int) ([]*entity.CommissionAgreement, error) {
				return []*entity.CommissionAgreement{
					{ID: uuid.New(), Rate: decimal.NewFromFloat(0.5)},
				}, nil
			},
		}
		h := NewAgreementHandler(log, agreementSvc)
		c, rec := newTestContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "parentTenantUserId")
		c.SetParamValues(validTenantID.String(), validParentID.String())

		if err := h.ListHistory(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("expected status 200, got %d", rec.Code)
		}
	})
}
