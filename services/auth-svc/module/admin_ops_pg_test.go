//go:build pgintegration

package module

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/app"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/service"
)

const testRedirect = "http://localhost:3000/auth/sso/callback"

type pgEnv struct {
	t      *testing.T
	pool   *pgxpool.Pool
	mod    *Module
	e      *echo.Echo
	cfg    *config.Config
	cipher *security.Cipher
}

// Run against a database migrated with cmd/migrate that nothing else uses:
// AUTH_PG_TEST_DSN=postgres://... go test -tags pgintegration ./module/
func newPGEnv(t *testing.T, environment string) *pgEnv {
	t.Helper()
	dsn := os.Getenv("AUTH_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("AUTH_PG_TEST_DSN not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, security.KeySize)
	_, _ = rand.Read(raw)
	cipher, _ := security.NewCipher(raw)

	cfg := &config.Config{Environment: environment}
	cfg.Auth.JwtPrivateKeyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	cfg.Auth.JwtKeyId = security.DefaultKeyID
	cfg.Auth.DataEncryptionKey = base64.StdEncoding.EncodeToString(raw)
	cfg.Auth.SSO.AllowedRedirectURIs = []string{testRedirect}
	p := &pgEnv{t: t, pool: pool, cfg: cfg, cipher: cipher}
	// Leftover active brokers would share the callback with this test's tenant.
	p.exec(`UPDATE tenants SET status = 'SUSPENDED' WHERE sso_issuer <> ''`)
	p.start()
	return p
}

// start builds the module with an empty token store, like a restart that also lost Redis.
func (p *pgEnv) start() {
	p.t.Helper()
	mod, err := newModule(p.cfg, options{db: p.pool, tokenStore: service.NewInMemoryTokenStore(), logger: logger.NewNopLogger()})
	if err != nil {
		p.t.Fatal(err)
	}
	p.mod, p.e = mod, app.NewServer(mod.ServerConfig())
	mod.Mount(p.e)
	// Mounted exactly as the other modules mount it.
	p.e.GET("/api/v1/auth/other-module", func(c echo.Context) error { return c.NoContent(200) },
		middleware.RequireAuth(mod.jwtManager), adminaccess.Middleware(p.pool))
}

func (p *pgEnv) exec(sql string, args ...any) {
	p.t.Helper()
	if _, err := p.pool.Exec(context.Background(), sql, args...); err != nil {
		p.t.Fatal(err)
	}
}

func (p *pgEnv) scan(dest any, sql string, args ...any) {
	p.t.Helper()
	if err := p.pool.QueryRow(context.Background(), sql, args...).Scan(dest); err != nil {
		p.t.Fatal(err)
	}
}

type reply struct {
	code int
	raw  string
	data map[string]any
	head http.Header
}

func (p *pgEnv) call(method, path, token string, body any) reply {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, "/api/v1/auth"+path, &buf)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "pg-test")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	p.e.ServeHTTP(rec, req)
	r := reply{code: rec.Code, raw: rec.Body.String(), head: rec.Header()}
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &env)
	_ = json.Unmarshal(env.Data, &r.data)
	return r
}

func (p *pgEnv) want(code int, r reply) reply {
	p.t.Helper()
	if r.code != code {
		p.t.Fatalf("status %d, want %d: %s", r.code, code, r.raw)
	}
	return r
}

// admin inserts an active admin without TOTP and returns its id and an access token.
func (p *pgEnv) admin(role string) (uuid.UUID, string) {
	p.t.Helper()
	id := uuid.New()
	p.exec(`INSERT INTO admins (id, email, password_hash, role) VALUES ($1, $2, 'x', $3)`, id, id.String()+"@pg.test", role)
	tok, err := p.mod.jwtManager.GenerateAdminAccessToken(id.String(), role)
	if err != nil {
		p.t.Fatal(err)
	}
	return id, tok
}

func code() string { return "t" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12] }

func totpNow(t *testing.T, uri string, offset int64) string {
	t.Helper()
	u, err := url.Parse(uri)
	if err != nil {
		t.Fatal(err)
	}
	key, err := security.DecodeTOTPSecret(u.Query().Get("secret"))
	if err != nil {
		t.Fatal(err)
	}
	return security.TOTPCode(key, security.TOTPStep(time.Now())+offset)
}

func str(m map[string]any, key string) string { v, _ := m[key].(string); return v }

func fakeIssuer(t *testing.T) string {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": srv.URL, "authorization_endpoint": srv.URL + "/authorize", "token_endpoint": srv.URL + "/token",
			"jwks_uri": srv.URL + "/jwks", "id_token_signing_alg_values_supported": []string{"RS256"},
		})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestPG_TenantLifecycle(t *testing.T) {
	p := newPGEnv(t, "local")
	actor, tok := p.admin("SUPER_ADMIN")
	c, issuer := code(), fakeIssuer(t)
	authorize := func() reply {
		return p.call("POST", "/sso/authorize", "", map[string]string{"tenant_code": c, "redirect_uri": testRedirect})
	}

	created := p.want(201, p.call("POST", "/admin/tenants", tok, map[string]string{"code": c, "name": "Exness Test"}))
	id := str(created.data, "id")
	if str(created.data, "status") != "SUSPENDED" {
		t.Fatal(created.raw)
	}
	p.want(409, p.call("POST", "/admin/tenants", tok, map[string]string{"code": c, "name": "Again"}))
	p.want(400, p.call("POST", "/admin/tenants", tok, map[string]string{"code": "Bad_Code", "name": "x"}))
	p.want(422, p.call("PATCH", "/admin/tenants/"+id, tok, map[string]string{"status": "ACTIVE"}))
	p.want(400, p.call("PATCH", "/admin/tenants/"+id, tok, map[string]string{}))
	p.want(404, p.call("PATCH", "/admin/tenants/"+uuid.NewString(), tok, map[string]string{"name": "x"}))

	const ssoSecret = "sso-client-secret-plain"
	p.want(200, p.call("PATCH", "/admin/tenants/"+id, tok, map[string]string{"sso_issuer": issuer, "sso_client_id": "zentrix", "sso_client_secret": ssoSecret}))
	if r := authorize(); r.code == 200 {
		t.Fatal("suspended tenant can start SSO")
	}
	p.want(200, p.call("PATCH", "/admin/tenants/"+id, tok, map[string]string{"status": "ACTIVE"}))
	if r := p.want(200, authorize()); !strings.HasPrefix(str(r.data, "authorization_url"), issuer+"/authorize?") {
		t.Fatal(r.raw)
	}
	var enc string
	p.scan(&enc, `SELECT sso_client_secret_enc FROM tenants WHERE id = $1`, id)
	if plain, err := p.cipher.DecryptWithAAD(enc, []byte("tenant.sso_client_secret")); err != nil || string(plain) != ssoSecret {
		t.Fatalf("sso secret: %q %v", plain, err)
	}

	// A member's refresh follows the tenant status.
	var userID int64
	p.scan(&userID, `INSERT INTO users (email) VALUES ($1) RETURNING id`, c+"@pg.test")
	member := uuid.New()
	p.exec(`INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role) VALUES ($1, $2, $3, $4, 'F2')`, member, id, userID, c)
	refresh := func() reply {
		rt, err := p.mod.jwtManager.GenerateRefreshToken(security.UserTokenClaims{UserID: uint(userID), TenantID: uuid.MustParse(id), TenantUserID: member, Role: "F2"})
		if err != nil {
			t.Fatal(err)
		}
		return p.call("POST", "/token/refresh", "", map[string]string{"refresh_token": rt})
	}
	// Tokens signed here skip the login's wait for the end of the cut-off second.
	time.Sleep(1100 * time.Millisecond)
	p.want(200, refresh())
	p.exec(`UPDATE tenant_users SET status = 'SUSPENDED' WHERE id = $1`, member)
	p.want(403, refresh())
	p.exec(`UPDATE tenant_users SET status = 'ACTIVE' WHERE id = $1`, member)
	p.exec(`UPDATE users SET status = 'LOCKED' WHERE id = $1`, userID)
	p.want(403, refresh())
	p.exec(`UPDATE users SET status = 'ACTIVE' WHERE id = $1`, userID)
	p.want(422, p.call("PATCH", "/admin/tenants/"+id, tok, map[string]string{"sso_client_id": ""}))
	p.want(200, p.call("PATCH", "/admin/tenants/"+id, tok, map[string]string{"status": "SUSPENDED"}))
	p.want(403, refresh())
	if r := authorize(); r.code == 200 {
		t.Fatal("suspended tenant can start SSO")
	}
	if r := p.call("POST", "/sso/callback", "", map[string]string{"tenant_code": c, "code": "a", "state": "b", "login_ticket": "c"}); r.code == 200 || !strings.Contains(r.raw, "SSO not enabled") {
		t.Fatal(r.raw)
	}

	// Connection: secrets round-trip under the contract's AAD and never reach the audit log.
	conn := p.want(200, p.call("GET", "/admin/tenants/"+id+"/connection", tok, nil))
	if conn.data["updated_at"] != nil || str(conn.data["webhook"].(map[string]any), "url_path") != "/api/v1/brokers/webhooks/"+c {
		t.Fatal(conn.raw)
	}
	hook := p.want(200, p.call("POST", "/admin/tenants/"+id+"/connection/webhook-secret", tok, nil))
	secret := str(hook.data, "webhook_secret")
	if len(secret) != 64 || hook.head.Get("Cache-Control") != "no-store" {
		t.Fatal("webhook secret response is wrong")
	}
	p.want(200, p.call("PUT", "/admin/tenants/"+id+"/connection", tok, map[string]any{
		"statement_url": "https://broker.example.com/daily?key=url-api-key", "statement_token": "statement-token-plain", "enabled": false}))
	conn = p.want(200, p.call("GET", "/admin/tenants/"+id+"/connection", tok, nil))
	if conn.data["enabled"] != false || conn.data["webhook"].(map[string]any)["has_secret"] != true ||
		conn.data["statement"].(map[string]any)["has_token"] != true || strings.Contains(conn.raw, secret) || strings.Contains(conn.raw, "statement-token-plain") {
		t.Fatal(conn.raw)
	}
	for column, want := range map[string][2]string{
		"webhook_secret_enc":  {"broker.webhook_secret:" + id, secret},
		"statement_token_enc": {"broker.statement_token:" + id, "statement-token-plain"},
	} {
		p.scan(&enc, `SELECT `+column+` FROM broker_connections WHERE tenant_id = $1`, id)
		if plain, err := p.cipher.DecryptWithAAD(enc, []byte(want[0])); err != nil || string(plain) != want[1] {
			t.Fatalf("%s: %v", column, err)
		}
	}

	var log string
	var n int
	p.scan(&n, `SELECT count(*) FROM admin_audit_logs WHERE tenant_id = $1 AND admin_id = $2 AND user_agent = 'pg-test'`, id, actor)
	if n != 6 {
		t.Fatalf("audit rows = %d, want 6 (create, 3 updates, rotate, connection)", n)
	}
	p.scan(&log, `SELECT string_agg(row_to_json(l)::text, ' ') FROM admin_audit_logs l WHERE tenant_id = $1`, id)
	for _, s := range []string{ssoSecret, secret, "statement-token-plain", "url-api-key", "v1:"} {
		if strings.Contains(log, s) {
			t.Fatalf("audit log leaks %q", s)
		}
	}
}

func TestPG_StrictURLsOutsideLocal(t *testing.T) {
	p := newPGEnv(t, "staging")
	_, tok := p.admin("SUPER_ADMIN")
	id := str(p.want(201, p.call("POST", "/admin/tenants", tok, map[string]string{"code": code(), "name": "Strict"})).data, "id")
	for _, u := range []string{"http://sso.example.com", "https://localhost", "https://127.0.0.1", "https://169.254.169.254", "https://10.0.0.8", "https://redis-staging", "https://[::1]"} {
		p.want(422, p.call("PATCH", "/admin/tenants/"+id, tok, map[string]string{"sso_issuer": u}))
		p.want(422, p.call("PUT", "/admin/tenants/"+id+"/connection", tok, map[string]string{"statement_url": u}))
	}

	// Even a private issuer already in the database is never dialled.
	c := code()
	p.exec(`INSERT INTO tenants (code, name, sso_issuer, sso_client_id) VALUES ($1, $1, $2, 'z')`, c, fakeIssuer(t))
	p.want(502, p.call("POST", "/sso/authorize", "", map[string]string{"tenant_code": c, "redirect_uri": testRedirect}))

	// Admins without TOTP still cannot log in outside local.
	hash, _ := security.HashPasswordWithCost("a-long-password", security.MinPasswordCost)
	email := c + "@pg.test"
	p.exec(`INSERT INTO admins (email, password_hash, role) VALUES ($1, $2, 'OPERATOR')`, email, hash)
	p.want(401, p.call("POST", "/admin/login", "", map[string]string{"email": email, "password": "a-long-password"}))
}

func TestPG_OperatorScope(t *testing.T) {
	p := newPGEnv(t, "local")
	_, super := p.admin("SUPER_ADMIN")
	op, tok := p.admin("OPERATOR")
	mine := str(p.want(201, p.call("POST", "/admin/tenants", super, map[string]string{"code": code(), "name": "Mine"})).data, "id")
	other := str(p.want(201, p.call("POST", "/admin/tenants", super, map[string]string{"code": code(), "name": "Other"})).data, "id")

	p.want(422, p.call("PATCH", "/admin/admins/"+op.String(), super, map[string]any{"tenant_ids": []string{uuid.NewString()}}))
	p.want(200, p.call("PATCH", "/admin/admins/"+op.String(), super, map[string]any{"tenant_ids": []string{mine}}))
	p.want(200, p.call("GET", "/admin/tenants/"+mine+"/connection", tok, nil))
	p.want(403, p.call("GET", "/admin/tenants/"+other+"/connection", tok, nil))
	me := p.want(200, p.call("GET", "/admin/me", tok, nil))
	if ids := me.data["tenant_ids"].([]any); me.data["all_tenants"] != false || len(ids) != 1 || ids[0] != mine {
		t.Fatal(me.raw)
	}

	for _, r := range [][2]string{
		{"POST", "/admin/tenants"}, {"PATCH", "/admin/tenants/" + mine}, {"PUT", "/admin/tenants/" + mine + "/connection"},
		{"POST", "/admin/tenants/" + mine + "/connection/webhook-secret"}, {"POST", "/admin/tenants/" + mine + "/sso/check"},
		{"GET", "/admin/admins"}, {"POST", "/admin/admins"},
		{"PATCH", "/admin/admins/" + op.String()}, {"POST", "/admin/admins/" + op.String() + "/reset-credentials"},
	} {
		p.want(403, p.call(r[0], r[1], tok, map[string]string{}))
		p.want(401, p.call(r[0], r[1], "", nil))
	}
	user, _ := p.mod.jwtManager.GenerateAccessToken(security.UserTokenClaims{UserID: 1, TenantID: uuid.New(), TenantUserID: uuid.New()})
	p.want(403, p.call("GET", "/admin/me", user, nil))
}

func TestPG_SSOSetup(t *testing.T) {
	p := newPGEnv(t, "local")
	reserved := code()
	p.cfg.Auth.SSO.AllowedRedirectURIs = []string{testRedirect, reserved + "=https://own.example.com/auth/sso/callback"}
	p.start()
	_, super := p.admin("SUPER_ADMIN")
	create := func(c string) string {
		return str(p.want(201, p.call("POST", "/admin/tenants", super, map[string]string{
			"code": c, "name": c, "sso_issuer": fakeIssuer(t), "sso_client_id": "zentrix"})).data, "id")
	}
	first, second := code(), code()
	firstID, secondID, reservedID := create(first), create(second), create(reserved)
	ssoOf := func(id, token string) (uris, shared []any) {
		sso := p.want(200, p.call("GET", "/admin/tenants/"+id+"/connection", token, nil)).data["sso"].(map[string]any)
		return sso["redirect_uris"].([]any), sso["redirect_shared_with"].([]any)
	}

	if uris, shared := ssoOf(secondID, super); len(uris) != 1 || uris[0] != testRedirect || len(shared) != 0 {
		t.Fatal(uris, shared)
	}
	p.want(200, p.call("PATCH", "/admin/tenants/"+firstID, super, map[string]string{"status": "ACTIVE"}))
	// What the connection announces is what activation then refuses.
	if _, shared := ssoOf(secondID, super); len(shared) != 1 || shared[0] != first {
		t.Fatal(shared)
	}
	p.want(422, p.call("PATCH", "/admin/tenants/"+secondID, super, map[string]string{"status": "ACTIVE"}))
	if uris, shared := ssoOf(reservedID, super); uris[0] != "https://own.example.com/auth/sso/callback" || len(shared) != 0 {
		t.Fatal(uris, shared)
	}
	p.want(200, p.call("PATCH", "/admin/tenants/"+reservedID, super, map[string]string{"status": "ACTIVE"}))

	// An operator must not learn the name of a tenant outside its scope.
	op, tok := p.admin("OPERATOR")
	p.want(200, p.call("PATCH", "/admin/admins/"+op.String(), super, map[string]any{"tenant_ids": []string{secondID}}))
	if _, shared := ssoOf(secondID, tok); len(shared) != 0 {
		t.Fatal(shared)
	}

	// fakeIssuer answers the token endpoint with its discovery document, which says nothing about the client.
	if r := p.want(200, p.call("POST", "/admin/tenants/"+firstID+"/sso/check", super, nil)); str(r.data, "result") != "CLIENT_UNVERIFIED" {
		t.Fatal(r.raw)
	}
	bare := str(p.want(201, p.call("POST", "/admin/tenants", super, map[string]string{"code": code(), "name": "Bare"})).data, "id")
	p.want(422, p.call("POST", "/admin/tenants/"+bare+"/sso/check", super, nil))
	p.want(404, p.call("POST", "/admin/tenants/"+uuid.NewString()+"/sso/check", super, nil))
}

// With a template a second broker goes live without touching the server.
func TestPG_TenantRedirectTemplate(t *testing.T) {
	p := newPGEnv(t, "local")
	_, super := p.admin("SUPER_ADMIN")
	first, second := newBroker(t), newBroker(t)
	_, old := p.tenant(super, first)
	p.cfg.Auth.SSO.DefaultTenant = old
	p.cfg.Auth.SSO.TenantRedirectURI = "http://{code}.localhost:3000/auth/sso/callback"
	p.start()

	c := code()
	id := str(p.want(201, p.call("POST", "/admin/tenants", super, map[string]string{"code": c, "name": c, "sso_issuer": second.url, "sso_client_id": "z"})).data, "id")
	own := "http://" + c + ".localhost:3000/auth/sso/callback"
	sso := p.want(200, p.call("GET", "/admin/tenants/"+id+"/connection", super, nil)).data["sso"].(map[string]any)
	if uris, shared := sso["redirect_uris"].([]any), sso["redirect_shared_with"].([]any); len(uris) != 1 || uris[0] != own || len(shared) != 0 {
		t.Fatal(uris, shared)
	}
	p.want(200, p.call("PATCH", "/admin/tenants/"+id, super, map[string]string{"status": "ACTIVE"}))

	// Both brokers sign members in, each only through its own address.
	p.want(200, p.finish(p.begin(second, c, own, identity("s", c+"@pg.test", ""))))
	p.want(200, p.finish(p.begin(first, old, testRedirect, identity("s", old+"@pg.test", ""))))
	p.want(400, p.call("POST", "/sso/authorize", "", map[string]string{"tenant_code": c, "redirect_uri": testRedirect}))
	p.want(400, p.call("POST", "/sso/authorize", "", map[string]string{"tenant_code": old, "redirect_uri": own}))
}

func TestPG_AdminCredentialsLifecycle(t *testing.T) {
	// staging: TOTP is mandatory, so a successful login proves the returned secret works.
	p := newPGEnv(t, "staging")
	actor, super := p.admin("SUPER_ADMIN")
	email := code() + "@pg.test"
	body := map[string]any{"email": strings.ToUpper(email), "name": "Ops", "role": "OPERATOR", "all_tenants": true, "tenant_ids": []string{}}
	created := p.want(201, p.call("POST", "/admin/admins", super, body))
	p.want(409, p.call("POST", "/admin/admins", super, body))
	id := str(created.data["admin"].(map[string]any), "id")
	pass, uri := str(created.data, "temporary_password"), str(created.data, "totp_uri")
	login := func(pass, code string) reply {
		return p.call("POST", "/admin/login", "", map[string]string{"email": email, "password": pass, "totp_code": code})
	}
	refresh := func(tok string) reply {
		return p.call("POST", "/token/refresh", "", map[string]string{"refresh_token": tok})
	}

	p.want(401, login(pass, ""))
	used := totpNow(t, uri, 0)
	s1 := p.want(200, login(pass, used))
	list := p.want(200, p.call("GET", "/admin/admins", super, nil))
	if !strings.Contains(list.raw, email) || strings.Contains(list.raw, "hash") || strings.Contains(list.raw, "v1:") {
		t.Fatal("admin list is wrong")
	}

	// Own password change ends the session.
	change := func(cur, code string) reply {
		return p.call("POST", "/admin/me/password", str(s1.data, "access_token"), map[string]string{"current_password": cur, "new_password": "brand-new-password", "totp_code": code})
	}
	p.want(401, change("wrong", totpNow(t, uri, 1)))
	// The same code, not a new one: the clock may have entered the next TOTP step since the login.
	p.want(401, change(pass, used))
	p.want(200, change(pass, totpNow(t, uri, 1)))
	dead := func(s reply) {
		t.Helper()
		p.want(401, p.call("GET", "/admin/me", str(s.data, "access_token"), nil))
		p.want(401, p.call("GET", "/other-module", str(s.data, "access_token"), nil))
		p.want(401, refresh(str(s.data, "refresh_token")))
	}
	dead(s1)
	p.start()
	dead(s1)

	// Reset ends sessions and replaces both factors; the new ones work at once.
	reset := p.want(200, p.call("POST", "/admin/admins/"+id+"/reset-credentials", super, nil))
	p.want(422, p.call("POST", "/admin/admins/"+actor.String()+"/reset-credentials", super, nil))
	pass2, uri2 := str(reset.data, "temporary_password"), str(reset.data, "totp_uri")
	p.want(401, login("brand-new-password", totpNow(t, uri, -1)))
	// A step can be used once per admin, even across secrets: this login takes the current one, the next login the one after.
	s2 := p.want(200, login(pass2, totpNow(t, uri2, 0)))
	p.want(200, p.call("GET", "/other-module", str(s2.data, "access_token"), nil))
	reset = p.want(200, p.call("POST", "/admin/admins/"+id+"/reset-credentials", super, nil))
	dead(s2)
	s2 = p.want(200, login(str(reset.data, "temporary_password"), totpNow(t, str(reset.data, "totp_uri"), 1)))
	s2 = p.want(200, refresh(str(s2.data, "refresh_token")))
	p.want(200, p.call("GET", "/admin/me", str(s2.data, "access_token"), nil))
	p.want(200, p.call("GET", "/other-module", str(s2.data, "access_token"), nil))

	// Disable stops the next request and refresh; enabling again does not revive old tokens.
	p.want(200, p.call("PATCH", "/admin/admins/"+id, super, map[string]string{"status": "DISABLED"}))
	dead(s2)
	p.want(200, p.call("PATCH", "/admin/admins/"+id, super, map[string]string{"status": "ACTIVE"}))
	p.start()
	dead(s2)

	var log string
	p.scan(&log, `SELECT string_agg(action || row_to_json(l)::text, ' ') FROM admin_audit_logs l WHERE target_id = $1`, id)
	for _, a := range []string{"admin.create", "admin.update", "admin.credentials.reset", "admin.password.change"} {
		if !strings.Contains(log, a) {
			t.Fatalf("no audit row for %s", a)
		}
	}
	u, _ := url.Parse(uri)
	u2, _ := url.Parse(uri2)
	for _, s := range []string{pass, pass2, "brand-new-password", u.Query().Get("secret"), u2.Query().Get("secret"), "$2a$", "v1:"} {
		if strings.Contains(log, s) {
			t.Fatal("audit log leaks a credential")
		}
	}
}

func TestPG_LoginWaitsForConcurrentReset(t *testing.T) {
	p := newPGEnv(t, "local")
	hash, _ := security.HashPasswordWithCost("old-password-1", security.MinPasswordCost)
	id, email := uuid.New(), code()+"@pg.test"
	p.exec(`INSERT INTO admins (id, email, password_hash, role) VALUES ($1, $2, $3, 'OPERATOR')`, id, email, hash)
	rt, _ := p.mod.jwtManager.GenerateAdminRefreshToken(id.String(), "OPERATOR")

	ctx := context.Background()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE admins SET password_hash = 'reset' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	codes := make(chan int, 2)
	go func() {
		codes <- p.call("POST", "/admin/login", "", map[string]string{"email": email, "password": "old-password-1"}).code
	}()
	go func() { codes <- p.call("POST", "/token/refresh", "", map[string]string{"refresh_token": rt}).code }()
	select {
	case c := <-codes:
		t.Fatalf("finished with %d before the reset committed", c)
	case <-time.After(500 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if c := <-codes; c != 401 {
			t.Fatalf("status %d after a concurrent reset, want 401", c)
		}
	}
}

func TestPG_LastSuperAdminSurvivesConcurrentDemotion(t *testing.T) {
	p := newPGEnv(t, "local")
	for round := range 25 {
		p.exec(`UPDATE admins SET status = 'DISABLED' WHERE role = 'SUPER_ADMIN'`)
		a, tokA := p.admin("SUPER_ADMIN")
		b, tokB := p.admin("SUPER_ADMIN")
		p.want(422, p.call("PATCH", "/admin/admins/"+a.String(), tokA, map[string]string{"role": "OPERATOR"}))
		p.want(422, p.call("PATCH", "/admin/admins/"+a.String(), tokA, map[string]string{"status": "DISABLED"}))

		start := make(chan struct{})
		codes := make([]int, 2)
		var wg sync.WaitGroup
		for i, x := range []struct {
			tok    string
			target uuid.UUID
			body   map[string]string
		}{{tokA, b, map[string]string{"role": "OPERATOR"}}, {tokB, a, map[string]string{"status": "DISABLED"}}} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				codes[i] = p.call("PATCH", "/admin/admins/"+x.target.String(), x.tok, x.body).code
			}()
		}
		close(start)
		wg.Wait()

		var left int
		p.scan(&left, `SELECT count(*) FROM admins WHERE role = 'SUPER_ADMIN' AND status = 'ACTIVE'`)
		if left != 1 {
			t.Fatalf("round %d: %d active super admins, responses %v", round, left, codes)
		}
	}
}

func TestPG_RefreshCannotSurviveDisableAndEnable(t *testing.T) {
	p := newPGEnv(t, "local")
	id, _ := p.admin("OPERATOR")
	rt, _ := p.mod.jwtManager.GenerateAdminRefreshToken(id.String(), "OPERATOR")
	ctx := context.Background()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Net effect of disable then enable: only the cut-off differs from what the refresh already read.
	if _, err := tx.Exec(ctx, `UPDATE admins SET sessions_revoked_at = NOW() WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() { done <- p.call("POST", "/token/refresh", "", map[string]string{"refresh_token": rt}).code }()
	select {
	case c := <-done:
		t.Fatalf("finished with %d before the disable committed", c)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if c := <-done; c != 401 {
		t.Fatalf("status %d, want 401", c)
	}
}
