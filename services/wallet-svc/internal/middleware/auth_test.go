package middleware

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

type fakeTenantUsers struct {
	repository.TenantUserRepository // only FindByID is used
	byID                            map[uuid.UUID]*entity.TenantUser
}

func (f *fakeTenantUsers) FindByID(_ context.Context, id uuid.UUID) (*entity.TenantUser, error) {
	if tu, ok := f.byID[id]; ok {
		return tu, nil
	}
	return nil, repository.ErrTenantUserNotFound
}

var (
	exness = uuid.MustParse("00000000-0000-0000-0000-000000000001")
	xm     = uuid.MustParse("00000000-0000-0000-0000-000000000002")

	minh = &entity.TenantUser{ID: uuid.New(), TenantID: exness, UserID: 1001, ExternalUserUUID: "exn-minh", Role: entity.RoleF0}
	lan  = &entity.TenantUser{ID: uuid.New(), TenantID: exness, UserID: 1002, ExternalUserUUID: "exn-lan", Role: entity.RoleF1, ParentTenantUserID: &minh.ID}
	hung = &entity.TenantUser{ID: uuid.New(), TenantID: exness, UserID: 1003, ExternalUserUUID: "exn-hung", Role: entity.RoleF2, ParentTenantUserID: &lan.ID}
	mai  = &entity.TenantUser{ID: uuid.New(), TenantID: exness, UserID: 1004, ExternalUserUUID: "exn-mai", Role: entity.RoleF1, ParentTenantUserID: &minh.ID}
	// Hùng's membership on another broker: same user, different tenant.
	hungXM = &entity.TenantUser{ID: uuid.New(), TenantID: xm, UserID: 1003, ExternalUserUUID: "xm-hung"}
)

type harness struct {
	app      *echo.Echo
	signer   *security.JWTManager
	verifier *security.JWTManager
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	privPEM := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	pubDER, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	pubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))

	signer, err := security.NewJWTManager(security.JWTConfig{PrivateKeyPEM: privPEM, KeyID: "zentrix-key"})
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := security.NewJWTManager(security.JWTConfig{PublicKeyPEM: pubPEM, KeyID: "zentrix-key"})
	if err != nil {
		t.Fatal(err)
	}

	repo := &fakeTenantUsers{byID: map[uuid.UUID]*entity.TenantUser{
		minh.ID: minh, lan.ID: lan, hung.ID: hung, mai.ID: mai, hungXM.ID: hungXM,
	}}
	ok := func(c echo.Context) error { return c.NoContent(http.StatusOK) }

	app := echo.New()
	api := app.Group("/api", AuthMiddleware(verifier), func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if caller := authenticatedCaller(c); caller != nil && caller.IsAdmin {
				adminaccess.Set(c, &adminaccess.Access{Role: "OPERATOR", TenantIDs: []uuid.UUID{exness}})
			}
			return next(c)
		}
	})
	api.POST("/admin-only", ok, RequireAdmin())
	api.GET("/balances/:tenantId/:tenantUserId", ok, ValidateTenantUserParam(repo, "tenantUserId"))
	api.POST("/withdrawals", ok, ValidateTenantUserBody(repo, "tenant_user_id"))
	api.POST("/register-trader", ok, ValidateRegisterTrader(repo))
	api.GET("/agreements/r1/:tenantId/:f0Id/:f1Id", ok, ValidateAgreementViewer(repo))
	api.GET("/agreements/r2/:tenantId/:f1Id", ok, ValidateAgreementViewer(repo))
	return &harness{app: app, signer: signer, verifier: verifier}
}

func (h *harness) userToken(t *testing.T, tu *entity.TenantUser) string {
	t.Helper()
	tok, err := h.signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: uint(tu.UserID), TenantID: tu.TenantID, TenantUserID: tu.ID, Role: entity.RoleF2,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (h *harness) adminToken(t *testing.T) string {
	t.Helper()
	tok, err := h.signer.GenerateAdminAccessToken("adm-1", "OPERATOR")
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (h *harness) do(t *testing.T, method, path, token, body string) int {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.app.ServeHTTP(rec, req)
	return rec.Code
}

func TestOwnershipChecks(t *testing.T) {
	h := newHarness(t)
	hungTok := h.userToken(t, hung)
	hungXMTok := h.userToken(t, hungXM)
	adminTok := h.adminToken(t)

	cases := []struct {
		name         string
		method, path string
		token, body  string
		want         int
	}{
		// Admin-only route
		{"no token to admin route", "POST", "/api/admin-only", "", "", 401},
		{"regular user to admin route", "POST", "/api/admin-only", hungTok, "", 403},
		{"admin to admin route", "POST", "/api/admin-only", adminTok, "", 200},

		// Read balances: own membership vs cross-tenant vs stranger vs admin
		{"read own balance", "GET", "/api/balances/" + exness.String() + "/" + hung.ID.String(), hungTok, "", 200},
		{"read balance with wrong tenant in URL", "GET", "/api/balances/" + xm.String() + "/" + hung.ID.String(), hungTok, "", 403},
		{"read another trader balance in same tenant", "GET", "/api/balances/" + exness.String() + "/" + lan.ID.String(), hungTok, "", 403},
		{"read own balance on another broker using that broker's token", "GET", "/api/balances/" + xm.String() + "/" + hungXM.ID.String(), hungXMTok, "", 200},
		{"operator outside its tenants", "GET", "/api/balances/" + xm.String() + "/" + hungXM.ID.String(), adminTok, "", 403},
		{"operator pairs its tenant with a foreign user", "GET", "/api/balances/" + exness.String() + "/" + hungXM.ID.String(), adminTok, "", 404},
		{"admin can read any balance in scope", "GET", "/api/balances/" + exness.String() + "/" + hung.ID.String(), adminTok, "", 200},

		// Write withdrawal: own membership in body vs impersonating another user
		{"request withdrawal for own account", "POST", "/api/withdrawals", hungTok, `{"tenant_user_id":"` + hung.ID.String() + `"}`, 200},
		{"request withdrawal naming another user", "POST", "/api/withdrawals", hungTok, `{"tenant_user_id":"` + lan.ID.String() + `"}`, 403},
		{"request withdrawal with mismatched tenant_id", "POST", "/api/withdrawals", hungTok, `{"tenant_id":"` + xm.String() + `","tenant_user_id":"` + hung.ID.String() + `"}`, 403},
		{"admin can trigger withdrawal for any user", "POST", "/api/withdrawals", adminTok, `{"tenant_id":"` + exness.String() + `","tenant_user_id":"` + hung.ID.String() + `"}`, 200},
		{"admin must name the tenant", "POST", "/api/withdrawals", adminTok, `{"tenant_user_id":"` + hung.ID.String() + `"}`, 400},
		{"operator body outside its tenants", "POST", "/api/withdrawals", adminTok, `{"tenant_id":"` + xm.String() + `","tenant_user_id":"` + hungXM.ID.String() + `"}`, 403},
		{"operator body pairs its tenant with a foreign user", "POST", "/api/withdrawals", adminTok, `{"tenant_id":"` + exness.String() + `","tenant_user_id":"` + hungXM.ID.String() + `"}`, 404},

		// Case-variant keys: encoding/json binds them case-insensitively, last one wins
		{"case-variant duplicate tenant_user_id rejected", "POST", "/api/withdrawals", hungTok,
			`{"tenant_user_id":"` + hung.ID.String() + `","TENANT_USER_ID":"` + lan.ID.String() + `"}`, 400},
		{"case-variant duplicate tenant_id rejected", "POST", "/api/withdrawals", hungTok,
			`{"tenant_id":"` + exness.String() + `","Tenant_Id":"` + xm.String() + `","tenant_user_id":"` + hung.ID.String() + `"}`, 400},
		{"unicode-fold duplicate key rejected", "POST", "/api/withdrawals", hungTok,
			`{"tenant_user_id":"` + hung.ID.String() + `","tenant_uſer_id":"` + lan.ID.String() + `"}`, 400},
		{"uppercase-only foreign tenant_id checked", "POST", "/api/withdrawals", hungTok,
			`{"TENANT_ID":"` + xm.String() + `","tenant_user_id":"` + hung.ID.String() + `"}`, 403},
		{"uppercase-only foreign tenant_user_id checked", "POST", "/api/withdrawals", hungTok,
			`{"TENANT_USER_ID":"` + lan.ID.String() + `"}`, 403},
		{"uppercase-only own tenant_user_id accepted", "POST", "/api/withdrawals", hungTok,
			`{"TENANT_USER_ID":"` + hung.ID.String() + `"}`, 200},
		{"admin duplicate keys rejected", "POST", "/api/withdrawals", adminTok,
			`{"tenant_user_id":"` + hung.ID.String() + `","TENANT_USER_ID":"` + lan.ID.String() + `"}`, 400},

		// Register trader: must be own user_id + own external_uuid
		{"register own broker identity", "POST", "/api/register-trader", hungTok,
			`{"tenant_id":"` + exness.String() + `","user_id":1003,"external_uuid":"exn-hung"}`, 200},
		{"cannot register for someone else's user_id", "POST", "/api/register-trader", hungTok,
			`{"tenant_id":"` + exness.String() + `","user_id":1002,"external_uuid":"exn-hung"}`, 403},
		{"cannot steal someone else's external_uuid", "POST", "/api/register-trader", hungTok,
			`{"tenant_id":"` + exness.String() + `","user_id":1003,"external_uuid":"exn-lan"}`, 403},
		{"admin can register on behalf of anyone", "POST", "/api/register-trader", adminTok,
			`{"tenant_id":"` + exness.String() + `","user_id":9999,"external_uuid":"exn-brand-new"}`, 200},

		// Agreement visibility: "giấu tuyến trên" (F2 cannot see R1; stranger F1 cannot see another F1's R1)
		{"F0 sees R1 with direct F1", "GET", "/api/agreements/r1/" + exness.String() + "/" + minh.ID.String() + "/" + lan.ID.String(), h.userToken(t, minh), "", 200},
		{"F1 sees own R1 agreement", "GET", "/api/agreements/r1/" + exness.String() + "/" + minh.ID.String() + "/" + lan.ID.String(), h.userToken(t, lan), "", 200},
		{"F2 (downline) denied viewing R1 agreement above them", "GET", "/api/agreements/r1/" + exness.String() + "/" + minh.ID.String() + "/" + lan.ID.String(), hungTok, "", 403},
		{"stranger F1 denied viewing another F1's R1 agreement", "GET", "/api/agreements/r1/" + exness.String() + "/" + minh.ID.String() + "/" + lan.ID.String(), h.userToken(t, mai), "", 403},
		{"admin can view any R1", "GET", "/api/agreements/r1/" + exness.String() + "/" + minh.ID.String() + "/" + lan.ID.String(), adminTok, "", 200},

		// R2 visibility: F1 sees own R2; upline F0 sees it; F2 denied
		{"F1 sees own R2", "GET", "/api/agreements/r2/" + exness.String() + "/" + lan.ID.String(), h.userToken(t, lan), "", 200},
		{"upline F0 sees F1's R2", "GET", "/api/agreements/r2/" + exness.String() + "/" + lan.ID.String(), h.userToken(t, minh), "", 200},
		{"F2 denied viewing R2 above them", "GET", "/api/agreements/r2/" + exness.String() + "/" + lan.ID.String(), hungTok, "", 403},
		{"operator denied R1 outside its tenants", "GET", "/api/agreements/r1/" + xm.String() + "/" + minh.ID.String() + "/" + lan.ID.String(), adminTok, "", 403},
		{"admin can view any R2", "GET", "/api/agreements/r2/" + exness.String() + "/" + lan.ID.String(), adminTok, "", 200},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := h.do(t, tc.method, tc.path, tc.token, tc.body)
			if got != tc.want {
				t.Fatalf("%s %s (%s): got status %d, want %d", tc.method, tc.path, tc.name, got, tc.want)
			}
		})
	}
}

// The middleware must see the same tenant user the handler binds, whatever the key casing.
func TestValidateTenantUserBodyMatchesHandlerBind(t *testing.T) {
	h := newHarness(t)
	var bound struct {
		TenantUserID string `json:"tenant_user_id"`
	}
	repo := &fakeTenantUsers{byID: map[uuid.UUID]*entity.TenantUser{hung.ID: hung, lan.ID: lan}}
	h.app.POST("/bind", func(c echo.Context) error {
		if err := c.Bind(&bound); err != nil {
			return err
		}
		return c.NoContent(http.StatusOK)
	}, AuthMiddleware(h.verifier), ValidateTenantUserBody(repo, "tenant_user_id"))

	tok := h.userToken(t, hung)
	for _, body := range []string{
		`{"tenant_user_id":"` + hung.ID.String() + `","TENANT_USER_ID":"` + lan.ID.String() + `"}`,
		`{"TENANT_USER_ID":"` + hung.ID.String() + `","tenant_user_id":"` + lan.ID.String() + `"}`,
		`{"Tenant_User_Id":"` + lan.ID.String() + `"}`,
	} {
		bound.TenantUserID = ""
		code := h.do(t, "POST", "/bind", tok, body)
		if code == http.StatusOK && bound.TenantUserID != hung.ID.String() {
			t.Fatalf("handler bound %s while middleware allowed body %s", bound.TenantUserID, body)
		}
		if bound.TenantUserID == lan.ID.String() {
			t.Fatalf("victim id reached the handler for body %s", body)
		}
	}
}
