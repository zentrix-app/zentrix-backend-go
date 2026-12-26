package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/entity"
)

type inboxCall struct {
	op                   string
	tenantID, tenantUser uuid.UUID
	id                   uuid.UUID
}

type spyInboxRepo struct {
	mu    sync.Mutex
	calls []inboxCall
}

func (r *spyInboxRepo) record(c inboxCall) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, c)
}

func (r *spyInboxRepo) Create(context.Context, *entity.UserNotification) error { return nil }

func (r *spyInboxRepo) ListByUser(_ context.Context, tenantID, tenantUserID uuid.UUID, _, _ int) ([]*entity.UserNotification, error) {
	r.record(inboxCall{op: "list", tenantID: tenantID, tenantUser: tenantUserID})
	return []*entity.UserNotification{}, nil
}

func (r *spyInboxRepo) MarkAsRead(_ context.Context, tenantID, tenantUserID, id uuid.UUID) error {
	r.record(inboxCall{op: "read", tenantID: tenantID, tenantUser: tenantUserID, id: id})
	return nil
}

func (r *spyInboxRepo) MemberContact(_ context.Context, tenantID, tenantUserID uuid.UUID) (entity.MemberContact, error) {
	r.record(inboxCall{op: "contact", tenantID: tenantID, tenantUser: tenantUserID})
	return entity.MemberContact{}, nil
}

func (r *spyInboxRepo) SetEmailEnabled(_ context.Context, tenantUserID uuid.UUID, _ bool) error {
	r.record(inboxCall{op: "set-email", tenantUser: tenantUserID})
	return nil
}

func (r *spyInboxRepo) ReceivedAmount(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (string, error) {
	return "", nil
}

func (r *spyInboxRepo) MarkAllAsRead(_ context.Context, tenantID, tenantUserID uuid.UUID) error {
	r.record(inboxCall{op: "read-all", tenantID: tenantID, tenantUser: tenantUserID})
	return nil
}

func setupInboxApp(t *testing.T) (*echo.Echo, *spyInboxRepo) {
	e, svc, _, _ := setupTestApp(t)
	repo := &spyInboxRepo{}
	svc.SetRepository(repo)
	return e, repo
}

func userToken(t *testing.T, tenantID, tenantUserID uuid.UUID) string {
	t.Helper()
	tok, err := testKeys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: 7, TenantID: tenantID, TenantUserID: tenantUserID, Role: "F2",
	})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func doInbox(e *echo.Echo, method, path, token string) int {
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return testRequest(e, req).StatusCode
}

func TestListNotifications_UserCannotReadAnotherInbox(t *testing.T) {
	e, repo := setupInboxApp(t)
	tenantA, userA := uuid.New(), uuid.New()
	tenantB, userB := uuid.New(), uuid.New()

	path := "/api/v1/notifications?tenantId=" + tenantB.String() + "&tenantUserId=" + userB.String()
	if code := doInbox(e, http.MethodGet, path, userToken(t, tenantA, userA)); code != http.StatusOK {
		t.Fatalf("expected 200, got %d", code)
	}
	if len(repo.calls) != 1 || repo.calls[0].tenantID != tenantA || repo.calls[0].tenantUser != userA {
		t.Fatalf("query params must not override the caller identity: %+v", repo.calls)
	}
}

func TestListNotifications_RequiresAuth(t *testing.T) {
	e, repo := setupInboxApp(t)
	if code := doInbox(e, http.MethodGet, "/api/v1/notifications", ""); code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", code)
	}
	if len(repo.calls) != 0 {
		t.Fatal("repository must not be reached without a token")
	}
}

func TestListNotifications_AdminMustNameInbox(t *testing.T) {
	e, repo := setupInboxApp(t)
	admin := testKeys.AdminToken(t)

	if code := doInbox(e, http.MethodGet, "/api/v1/notifications", admin); code != http.StatusBadRequest {
		t.Fatalf("admin without params: expected 400, got %d", code)
	}
	if len(repo.calls) != 0 {
		t.Fatal("admin must not fall back to any default inbox")
	}

	tenantID, userID := uuid.New(), uuid.New()
	path := "/api/v1/notifications?tenantId=" + tenantID.String() + "&tenantUserId=" + userID.String()
	if code := doInbox(e, http.MethodGet, path, admin); code != http.StatusOK {
		t.Fatalf("admin with params: expected 200, got %d", code)
	}
	if len(repo.calls) != 1 || repo.calls[0].tenantID != tenantID || repo.calls[0].tenantUser != userID {
		t.Fatalf("admin read wrong inbox: %+v", repo.calls)
	}
}

func TestMarkAsRead_ScopedToCaller(t *testing.T) {
	e, repo := setupInboxApp(t)
	tenantA, userA := uuid.New(), uuid.New()
	id := uuid.New()

	if code := doInbox(e, http.MethodPatch, "/api/v1/notifications/"+id.String()+"/read", userToken(t, tenantA, userA)); code != http.StatusOK {
		t.Fatalf("expected 200, got %d", code)
	}
	if len(repo.calls) != 1 || repo.calls[0].tenantID != tenantA || repo.calls[0].tenantUser != userA || repo.calls[0].id != id {
		t.Fatalf("mark-read must be scoped to the caller: %+v", repo.calls)
	}
}

func TestMarkAllAsRead_ScopedToCaller(t *testing.T) {
	e, repo := setupInboxApp(t)
	tenantA, userA := uuid.New(), uuid.New()

	if code := doInbox(e, http.MethodPost, "/api/v1/notifications/read-all", userToken(t, tenantA, userA)); code != http.StatusOK {
		t.Fatalf("expected 200, got %d", code)
	}
	if len(repo.calls) != 1 || repo.calls[0].tenantID != tenantA || repo.calls[0].tenantUser != userA {
		t.Fatalf("read-all must be scoped to the caller: %+v", repo.calls)
	}
}

func TestInboxWrites_ForbiddenForAdmin(t *testing.T) {
	e, repo := setupInboxApp(t)
	admin := testKeys.AdminToken(t)
	id := uuid.New().String()

	for _, tc := range []struct {
		method, path, token string
	}{
		{http.MethodPatch, "/api/v1/notifications/" + id + "/read", admin},
		{http.MethodPost, "/api/v1/notifications/read-all", admin},
		{http.MethodGet, "/api/v1/notifications/preferences", admin},
		{http.MethodPut, "/api/v1/notifications/preferences", admin},
	} {
		if code := doInbox(e, tc.method, tc.path, tc.token); code != http.StatusForbidden {
			t.Errorf("%s %s: expected 403, got %d", tc.method, tc.path, code)
		}
	}
	if len(repo.calls) != 0 {
		t.Fatalf("admin tokens own no inbox (no demo-user fallback): %+v", repo.calls)
	}
}

func TestCallerInbox_RejectsMissingMembership(t *testing.T) {
	for _, c := range []*security.CallerClaims{
		nil,
		{IsAdmin: true, TenantID: uuid.New(), TenantUserID: uuid.New()},
		{UserID: 1, TenantID: uuid.New()},
		{UserID: 1, TenantUserID: uuid.New()},
	} {
		if _, _, ok := callerInbox(c); ok {
			t.Errorf("callerInbox(%+v) must be rejected", c)
		}
	}
}
