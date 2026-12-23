package http

import (
	"bytes"
	"context"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

func TestTreeHandler_CreateF0(t *testing.T) {
	log := newTestLogger()
	validTenantID := uuid.New().String()

	t.Run("invalid json body", func(t *testing.T) {
		h := NewTreeHandler(log, &mockTreeService{})
		c, rec := newAdminContext(http.MethodPost, "/", bytes.NewBufferString("{bad-json"))

		if err := h.CreateF0(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid tenant_id", func(t *testing.T) {
		h := NewTreeHandler(log, &mockTreeService{})
		body := `{"tenant_id":"bad","user_id":123,"referral_code":"REF123"}`
		c, rec := newAdminContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.CreateF0(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("missing user_id", func(t *testing.T) {
		h := NewTreeHandler(log, &mockTreeService{})
		body := `{"tenant_id":"` + validTenantID + `","user_id":0,"referral_code":"REF123"}`
		c, rec := newAdminContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.CreateF0(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("missing referral_code", func(t *testing.T) {
		h := NewTreeHandler(log, &mockTreeService{})
		body := `{"tenant_id":"` + validTenantID + `","user_id":123,"referral_code":""}`
		c, rec := newAdminContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.CreateF0(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("service error returns 400", func(t *testing.T) {
		treeSvc := &mockTreeService{
			createF0Fn: func(ctx context.Context, tenantID uuid.UUID, userID uint64, externalUUID, referralCode string) (*entity.TenantUser, error) {
				return nil, service.ErrTenantHasF0
			},
		}
		h := NewTreeHandler(log, treeSvc)
		body := `{"tenant_id":"` + validTenantID + `","user_id":123,"referral_code":"REF123"}`
		c, rec := newAdminContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.CreateF0(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("success returns 201", func(t *testing.T) {
		h := NewTreeHandler(log, &mockTreeService{})
		body := `{"tenant_id":"` + validTenantID + `","user_id":123,"referral_code":"REF123"}`
		c, rec := newAdminContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.CreateF0(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusCreated {
			t.Errorf("expected status 201, got %d", rec.Code)
		}
	})
}

func TestTreeHandler_RegisterTrader(t *testing.T) {
	log := newTestLogger()
	validTenantID := uuid.New().String()

	t.Run("invalid json body", func(t *testing.T) {
		h := NewTreeHandler(log, &mockTreeService{})
		c, rec := newAdminContext(http.MethodPost, "/", bytes.NewBufferString("{bad-json"))

		if err := h.RegisterTrader(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid tenant_id", func(t *testing.T) {
		h := NewTreeHandler(log, &mockTreeService{})
		body := `{"tenant_id":"bad","user_id":1001,"external_uuid":"trader-1001"}`
		c, rec := newAdminContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.RegisterTrader(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("service error returns 400", func(t *testing.T) {
		treeSvc := &mockTreeService{
			registerTraderFn: func(ctx context.Context, tenantID uuid.UUID, userID uint64, externalUUID string) (*entity.TenantUser, error) {
				return nil, service.ErrIdentityMismatch
			},
		}
		h := NewTreeHandler(log, treeSvc)
		body := `{"tenant_id":"` + validTenantID + `","user_id":1001,"external_uuid":"trader-1001"}`
		c, rec := newAdminContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.RegisterTrader(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("success returns 200", func(t *testing.T) {
		h := NewTreeHandler(log, &mockTreeService{})
		body := `{"tenant_id":"` + validTenantID + `","user_id":1001,"external_uuid":"trader-1001"}`
		c, rec := newAdminContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.RegisterTrader(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("expected status 200, got %d", rec.Code)
		}
	})
}

func TestTreeHandler_LinkReferral(t *testing.T) {
	log := newTestLogger()
	validTenantID := uuid.New().String()
	validUserID := uuid.New().String()

	t.Run("invalid json body", func(t *testing.T) {
		h := NewTreeHandler(log, &mockTreeService{})
		c, rec := newAdminContext(http.MethodPost, "/", bytes.NewBufferString("{bad-json"))
		asMember(c, validTenantID, validUserID)

		if err := h.LinkReferral(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid tenant_id", func(t *testing.T) {
		h := NewTreeHandler(log, &mockTreeService{})
		body := `{"tenant_id":"bad","tenant_user_id":"` + validUserID + `","referral_code":"REF123"}`
		c, rec := newAdminContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validUserID)

		if err := h.LinkReferral(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid tenant_user_id", func(t *testing.T) {
		h := NewTreeHandler(log, &mockTreeService{})
		body := `{"tenant_id":"` + validTenantID + `","tenant_user_id":"bad","referral_code":"REF123"}`
		c, rec := newAdminContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validUserID)

		if err := h.LinkReferral(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("service error returns 400", func(t *testing.T) {
		treeSvc := &mockTreeService{
			linkReferralFn: func(ctx context.Context, tenantID, tenantUserID uuid.UUID, referralCode string) (*entity.TenantUser, error) {
				return nil, service.ErrCannotChangeUpline
			},
		}
		h := NewTreeHandler(log, treeSvc)
		body := `{"tenant_id":"` + validTenantID + `","tenant_user_id":"` + validUserID + `","referral_code":"REF123"}`
		c, rec := newAdminContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validUserID)

		if err := h.LinkReferral(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("success returns 200", func(t *testing.T) {
		h := NewTreeHandler(log, &mockTreeService{})
		body := `{"tenant_id":"` + validTenantID + `","tenant_user_id":"` + validUserID + `","referral_code":"REF123"}`
		c, rec := newAdminContext(http.MethodPost, "/", bytes.NewBufferString(body))
		asMember(c, validTenantID, validUserID)

		if err := h.LinkReferral(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("expected status 200, got %d", rec.Code)
		}
	})
}

func TestTreeHandler_GetDownline(t *testing.T) {
	log := newTestLogger()
	validTenantID := uuid.New()
	validUserID := uuid.New()

	t.Run("invalid tenantId", func(t *testing.T) {
		h := NewTreeHandler(log, &mockTreeService{})
		c, rec := newAdminContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "tenantUserId")
		c.SetParamValues("bad", validUserID.String())

		if err := h.GetDownline(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid tenantUserId", func(t *testing.T) {
		h := NewTreeHandler(log, &mockTreeService{})
		c, rec := newAdminContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "tenantUserId")
		c.SetParamValues(validTenantID.String(), "bad")

		if err := h.GetDownline(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("service error returns 403", func(t *testing.T) {
		treeSvc := &mockTreeService{
			getDownlineFn: func(ctx context.Context, tenantID, viewerTenantUserID uuid.UUID) (*entity.TenantUser, []*entity.TenantUser, error) {
				return nil, nil, service.ErrF2CannotViewTree
			},
		}
		h := NewTreeHandler(log, treeSvc)
		c, rec := newAdminContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "tenantUserId")
		c.SetParamValues(validTenantID.String(), validUserID.String())

		if err := h.GetDownline(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusForbidden {
			t.Errorf("expected status 403, got %d", rec.Code)
		}
	})

	t.Run("success returns 200", func(t *testing.T) {
		treeSvc := &mockTreeService{
			getDownlineFn: func(ctx context.Context, tenantID, viewerTenantUserID uuid.UUID) (*entity.TenantUser, []*entity.TenantUser, error) {
				return &entity.TenantUser{ID: viewerTenantUserID, TenantID: tenantID}, []*entity.TenantUser{
					{ID: uuid.New(), TenantID: tenantID, ParentTenantUserID: &viewerTenantUserID},
				}, nil
			},
		}
		h := NewTreeHandler(log, treeSvc)
		c, rec := newAdminContext(http.MethodGet, "/", nil)
		c.SetParamNames("tenantId", "tenantUserId")
		c.SetParamValues(validTenantID.String(), validUserID.String())

		if err := h.GetDownline(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("expected status 200, got %d", rec.Code)
		}
	})
}
