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
	coremw "github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

func decodeTreeMe(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body struct {
		StatusCode int            `json:"status_code"`
		Data       map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if body.StatusCode != http.StatusOK {
		t.Fatalf("envelope status_code %d, want 200", body.StatusCode)
	}
	return body.Data
}

func TestTreeHandler_GetMyNode(t *testing.T) {
	tenantID, tuID, parentID := uuid.New(), uuid.New(), uuid.New()
	linkedAt := time.Date(2026, 10, 24, 9, 30, 0, 123, time.FixedZone("ICT", 7*3600))
	code := "REF-ABCDEF12"

	run := func(caller *security.CallerClaims, svc *mockTreeService) *httptest.ResponseRecorder {
		h := NewTreeHandler(newTestLogger(), svc)
		c, rec := newTestContext(http.MethodGet, "/api/v1/wallet/tree/me", nil)
		if caller != nil {
			c.Set(coremw.LocalsCaller, caller)
		}
		if err := h.GetMyNode(c); err != nil {
			t.Fatal(err)
		}
		return rec
	}
	member := &security.CallerClaims{UserID: 1, TenantID: tenantID, TenantUserID: tuID}

	t.Run("no caller is 401", func(t *testing.T) {
		if rec := run(nil, &mockTreeService{}); rec.Code != http.StatusUnauthorized {
			t.Fatalf("got %d", rec.Code)
		}
	})

	t.Run("token without tenant claims is 400", func(t *testing.T) {
		for _, caller := range []*security.CallerClaims{
			{IsAdmin: true, AdminID: "adm-1"},
			{UserID: 1},
			{UserID: 1, TenantID: tenantID},
		} {
			svc := &mockTreeService{getMembershipFn: func(context.Context, uuid.UUID, uuid.UUID) (*entity.TenantUser, error) {
				t.Fatal("service must not be called")
				return nil, nil
			}}
			if rec := run(caller, svc); rec.Code != http.StatusBadRequest {
				t.Fatalf("caller %+v: got %d", caller, rec.Code)
			}
		}
	})

	t.Run("missing membership is 404", func(t *testing.T) {
		svc := &mockTreeService{getMembershipFn: func(context.Context, uuid.UUID, uuid.UUID) (*entity.TenantUser, error) {
			return nil, service.ErrMembershipNotFound
		}}
		if rec := run(member, svc); rec.Code != http.StatusNotFound {
			t.Fatalf("got %d", rec.Code)
		}
	})

	t.Run("repository failure is 500", func(t *testing.T) {
		svc := &mockTreeService{getMembershipFn: func(context.Context, uuid.UUID, uuid.UUID) (*entity.TenantUser, error) {
			return nil, errors.New("db down")
		}}
		if rec := run(member, svc); rec.Code != http.StatusInternalServerError {
			t.Fatalf("got %d", rec.Code)
		}
	})

	t.Run("linked F1 uses token identity and full contract", func(t *testing.T) {
		var gotTenant, gotTU uuid.UUID
		svc := &mockTreeService{getMembershipFn: func(_ context.Context, tID, tuIDArg uuid.UUID) (*entity.TenantUser, error) {
			gotTenant, gotTU = tID, tuIDArg
			return &entity.TenantUser{ID: tuID, TenantID: tenantID, Role: entity.RoleF1, ReferralCode: &code, ParentTenantUserID: &parentID, LinkedAt: &linkedAt}, nil
		}}
		rec := run(member, svc)
		if rec.Code != http.StatusOK {
			t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
		}
		if gotTenant != tenantID || gotTU != tuID {
			t.Fatalf("service called with %s/%s", gotTenant, gotTU)
		}
		data := decodeTreeMe(t, rec)
		want := map[string]any{
			"tenant_id": tenantID.String(), "tenant_user_id": tuID.String(), "role": "F1",
			"referral_code": code, "parent_tenant_user_id": parentID.String(), "linked_at": "2026-10-24T02:30:00Z",
		}
		if len(data) != len(want) {
			t.Fatalf("data keys %v, want %v", data, want)
		}
		for k, v := range want {
			if data[k] != v {
				t.Fatalf("%s = %v, want %v", k, data[k], v)
			}
		}
	})

	t.Run("F2 never exposes a referral code and unlinked fields are null", func(t *testing.T) {
		svc := &mockTreeService{getMembershipFn: func(context.Context, uuid.UUID, uuid.UUID) (*entity.TenantUser, error) {
			return &entity.TenantUser{ID: tuID, TenantID: tenantID, Role: entity.RoleF2, ReferralCode: &code}, nil
		}}
		data := decodeTreeMe(t, run(member, svc))
		for _, k := range []string{"referral_code", "parent_tenant_user_id", "linked_at"} {
			v, ok := data[k]
			if !ok || v != nil {
				t.Fatalf("%s must be present and null, got %v (present=%v)", k, v, ok)
			}
		}
		if data["role"] != "F2" {
			t.Fatalf("role %v", data["role"])
		}
	})
}

func TestRoutes_TreeMe(t *testing.T) {
	e, keys, _ := setupTestRouter(t)
	tenantID, tuID := uuid.New(), uuid.New()

	serve := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/wallet/tree/me", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}

	t.Run("requires auth", func(t *testing.T) {
		if rec := serve(""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("got %d", rec.Code)
		}
	})

	t.Run("member token resolves to own node", func(t *testing.T) {
		tok, err := keys.Signer.GenerateAccessToken(security.UserTokenClaims{UserID: 7, TenantID: tenantID, TenantUserID: tuID, Role: "F2"})
		if err != nil {
			t.Fatal(err)
		}
		rec := serve(tok)
		if rec.Code != http.StatusOK {
			t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
		}
		data := decodeTreeMe(t, rec)
		if data["tenant_id"] != tenantID.String() || data["tenant_user_id"] != tuID.String() {
			t.Fatalf("unexpected node %v", data)
		}
	})

	t.Run("admin token without tenant claims is 400", func(t *testing.T) {
		if rec := serve(keys.AdminToken(t)); rec.Code != http.StatusBadRequest {
			t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
		}
	})
}
