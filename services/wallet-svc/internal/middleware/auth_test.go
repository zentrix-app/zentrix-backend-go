package middleware

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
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
	exness = uuid.MustParse("00000000-0000-0000-0000-00000000e001")
	xm     = uuid.MustParse("00000000-0000-0000-0000-00000000e002")
	// Tree on Exness: minh (F0) -> lan (F1) -> hung (F2), and mai (F1) also under minh.
	minh = &entity.TenantUser{ID: uuid.New(), TenantID: exness, UserID: 1001, ExternalUserUUID: "exn-minh", Role: entity.RoleF0}
	lan  = &entity.TenantUser{ID: uuid.New(), TenantID: exness, UserID: 1002, ExternalUserUUID: "exn-lan", Role: entity.RoleF1, ParentTenantUserID: &minh.ID}
	hung = &entity.TenantUser{ID: uuid.New(), TenantID: exness, UserID: 1003, ExternalUserUUID: "exn-hung", Role: entity.RoleF2, ParentTenantUserID: &lan.ID}
	mai  = &entity.TenantUser{ID: uuid.New(), TenantID: exness, UserID: 1004, ExternalUserUUID: "exn-mai", Role: entity.RoleF1, ParentTenantUserID: &minh.ID}
	// Hùng's membership on another broker: same user, different tenant.
	hungXM = &entity.TenantUser{ID: uuid.New(), TenantID: xm, UserID: 1003, ExternalUserUUID: "xm-hung"}
)

type harness struct {
	app    *fiber.App
	signer *security.JWTManager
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
	ok := func(c *fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) }

	app := fiber.New()
	api := app.Group("/api", AuthMiddleware(verifier))
	api.Post("/admin-only", RequireAdmin(), ok)
	api.Get("/balances/:tenantId/:tenantUserId", ValidateTenantUserParam(repo, "tenantUserId"), ok)
	api.Post("/withdrawals", ValidateTenantUserBody(repo, "tenant_user_id"), ok)
	api.Post("/register-trader", ValidateRegisterTrader(repo), ok)
	api.Get("/agreements/r1/:tenantId/:f0Id/:f1Id", ValidateAgreementViewer(repo), ok)
	api.Get("/agreements/r2/:tenantId/:f1Id", ValidateAgreementViewer(repo), ok)
	return &harness{app: app, signer: signer}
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
	resp, err := h.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode
}

func TestOwnershipChecks(t *testing.T) {
	h := newHarness(t)
	hungTok := h.userToken(t, hung)
	hungXMTok := h.userToken(t, hungXM)
	adminTok := h.adminToken(t)

	balance := func(tenant uuid.UUID, tu *entity.TenantUser) string {
		return "/api/balances/" + tenant.String() + "/" + tu.ID.String()
	}
	withdraw := func(tenant uuid.UUID, tu *entity.TenantUser) string {
		return `{"tenant_id":"` + tenant.String() + `","tenant_user_id":"` + tu.ID.String() + `"}`
	}
	register := func(tenant uuid.UUID, userID, ext string) string {
		return `{"tenant_id":"` + tenant.String() + `","user_id":` + userID + `,"external_uuid":"` + ext + `"}`
	}

	cases := []struct {
		name         string
		method, path string
		token, body  string
		want         int
	}{
		{"no token", "POST", "/api/admin-only", "", "", 401},
		{"garbage token", "POST", "/api/admin-only", "garbage", "", 401},
		{"user on admin route", "POST", "/api/admin-only", hungTok, "", 403},
		{"admin on admin route", "POST", "/api/admin-only", adminTok, "", 200},

		{"own balance", "GET", balance(exness, hung), hungTok, "", 200},
		{"another user's balance", "GET", balance(exness, lan), hungTok, "", 403},
		{"own membership on other broker with this broker's token", "GET", balance(xm, hungXM), hungTok, "", 403},
		{"own membership under a wrong tenant param", "GET", balance(xm, hung), hungTok, "", 403},
		{"admin any balance", "GET", balance(exness, lan), adminTok, "", 200},

		{"own withdrawal", "POST", "/api/withdrawals", hungTok, withdraw(exness, hung), 200},
		{"withdraw from another user", "POST", "/api/withdrawals", hungTok, withdraw(exness, lan), 403},
		{"withdraw with another tenant_id", "POST", "/api/withdrawals", hungTok, withdraw(xm, hung), 403},
		{"xm token cannot touch exness membership", "POST", "/api/withdrawals", hungXMTok, withdraw(exness, hung), 403},

		{"register self", "POST", "/api/register-trader", hungTok, register(exness, "1003", "exn-hung"), 200},
		{"register someone else's broker identity", "POST", "/api/register-trader", hungTok, register(exness, "1003", "exn-lan"), 403},
		{"register for another user", "POST", "/api/register-trader", hungTok, register(exness, "1002", "exn-lan"), 403},
		{"register in another tenant", "POST", "/api/register-trader", hungTok, register(xm, "1003", "xm-hung"), 403},
		{"register without user_id", "POST", "/api/register-trader", hungTok, `{"tenant_id":"` + exness.String() + `","external_uuid":"exn-hung"}`, 403},
		{"admin registers anyone", "POST", "/api/register-trader", adminTok, register(exness, "1002", "exn-lan"), 200},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := h.do(t, tc.method, tc.path, tc.token, tc.body); got != tc.want {
				t.Fatalf("status = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestAgreementViewers(t *testing.T) {
	h := newHarness(t)
	tok := func(tu *entity.TenantUser) string { return h.userToken(t, tu) }
	r1 := func(f0, f1 *entity.TenantUser) string {
		return "/api/agreements/r1/" + exness.String() + "/" + f0.ID.String() + "/" + f1.ID.String()
	}
	r2 := func(tenant uuid.UUID, f1 *entity.TenantUser) string {
		return "/api/agreements/r2/" + tenant.String() + "/" + f1.ID.String()
	}

	cases := []struct {
		name, path, token string
		want              int
	}{
		{"F0 reads R1 of own F1", r1(minh, lan), tok(minh), 200},
		{"F1 reads own R1", r1(minh, lan), tok(lan), 200},
		{"other F1 reads R1 of a sibling", r1(minh, lan), tok(mai), 403},
		{"F2 reads R1 of its upline", r1(minh, lan), tok(hung), 403},
		{"R1 for a pair that is not linked", r1(mai, lan), tok(lan), 403},

		{"F1 reads own R2", r2(exness, lan), tok(lan), 200},
		{"F0 reads R2 of own F1", r2(exness, lan), tok(minh), 200},
		{"sibling F1 reads R2", r2(exness, lan), tok(mai), 403},
		{"F2 reads R2 of its F1", r2(exness, lan), tok(hung), 403},
		{"R2 with another tenant in URL", r2(xm, lan), tok(lan), 403},
		{"R2 path pointing at an F2", r2(exness, hung), tok(lan), 403},
		{"admin reads anything", r2(exness, lan), h.adminToken(t), 200},
		{"no token", r2(exness, lan), "", 401},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := h.do(t, "GET", tc.path, tc.token, ""); got != tc.want {
				t.Fatalf("status = %d, want %d", got, tc.want)
			}
		})
	}
}
