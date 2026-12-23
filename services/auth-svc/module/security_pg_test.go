//go:build pgintegration

package module

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

const otherRedirect = "http://other.localhost:3000/auth/sso/callback"

// broker is an OIDC provider whose operator decides every claim.
type broker struct {
	url    string
	mu     sync.Mutex
	nonce  string
	aud    string
	claims jwt.MapClaims
	tokens int
}

func newBroker(t *testing.T) *broker {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	b := &broker{}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": b.url, "authorization_endpoint": b.url + "/authorize",
			"token_endpoint": b.url + "/token", "jwks_uri": b.url + "/jwks", "id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kty": "RSA", "kid": "k", "alg": "RS256", "use": "sig",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.tokens++
		claims := jwt.MapClaims{"iss": b.url, "aud": b.aud, "nonce": b.nonce, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix()}
		for k, v := range b.claims {
			claims[k] = v
		}
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		tok.Header["kid"] = "k"
		signed, _ := tok.SignedString(key)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "token_type": "Bearer", "id_token": signed})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	b.url = srv.URL
	return b
}

func identity(sub, email, name string) jwt.MapClaims {
	return jwt.MapClaims{"sub": sub, "email": email, "email_verified": true, "name": name}
}

// begin starts a login at b and returns the callback body the frontend would send.
func (p *pgEnv) begin(b *broker, code, redirect string, claims jwt.MapClaims) map[string]string {
	p.t.Helper()
	r := p.want(200, p.call("POST", "/sso/authorize", "", map[string]string{"tenant_code": code, "redirect_uri": redirect}))
	u, err := url.Parse(str(r.data, "authorization_url"))
	if err != nil {
		p.t.Fatal(err)
	}
	b.mu.Lock()
	b.nonce, b.aud, b.claims = u.Query().Get("nonce"), u.Query().Get("client_id"), claims
	b.mu.Unlock()
	return map[string]string{"tenant_code": code, "code": "c", "state": u.Query().Get("state"), "login_ticket": str(r.data, "login_ticket")}
}

func (p *pgEnv) finish(callback map[string]string) reply {
	return p.call("POST", "/sso/callback", "", callback)
}

// tenant creates an ACTIVE tenant at b with a stored client secret.
func (p *pgEnv) tenant(tok string, b *broker) (id, c string) {
	p.t.Helper()
	c = code()
	id = str(p.want(201, p.call("POST", "/admin/tenants", tok, map[string]string{"code": c, "name": c, "sso_issuer": b.url, "sso_client_id": "z", "sso_client_secret": "s"})).data, "id")
	p.want(200, p.call("PATCH", "/admin/tenants/"+id, tok, map[string]string{"status": "ACTIVE"}))
	return id, c
}

// blocked runs call while another transaction holds uncommitted work, and returns its reply after the commit.
func (p *pgEnv) blocked(call func() reply, sql string, args ...any) reply {
	p.t.Helper()
	ctx := context.Background()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		p.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, sql, args...); err != nil {
		p.t.Fatal(err)
	}
	done := make(chan reply, 1)
	go func() { done <- call() }()
	select {
	case r := <-done:
		p.t.Fatalf("finished with %d before the other transaction committed: %s", r.code, r.raw)
	case <-time.After(500 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		p.t.Fatal(err)
	}
	return <-done
}

func TestPG_NewIssuerCannotTakeOverMembers(t *testing.T) {
	p := newPGEnv(t, "local")
	_, tok := p.admin("SUPER_ADMIN")
	real, evil := newBroker(t), newBroker(t)
	id, c := p.tenant(tok, real)
	path := "/admin/tenants/" + id
	victim := identity("victim-sub", c+"@pg.test", "Victim")

	// A login started at the old provider cannot finish once the settings changed.
	stale := p.begin(real, c, testRedirect, victim)
	p.want(200, p.call("PATCH", path, tok, map[string]string{"sso_issuer": evil.url, "sso_client_secret": "s2"}))
	p.want(401, p.finish(stale))
	stale = p.begin(evil, c, testRedirect, victim)
	p.want(200, p.call("PATCH", path, tok, map[string]string{"sso_issuer": real.url, "sso_client_secret": "s"}))
	p.want(401, p.finish(stale))

	// A first login that is still running when the issuer changes must not create a member.
	running := p.begin(real, c, testRedirect, victim)
	p.want(401, p.blocked(func() reply { return p.finish(running) }, `UPDATE tenants SET sso_issuer = $2 WHERE id = $1`, id, evil.url))
	var members int
	p.scan(&members, `SELECT count(*) FROM tenant_users WHERE tenant_id = $1`, id)
	if members != 0 {
		t.Fatalf("members = %d after a refused first login", members)
	}
	p.exec(`UPDATE tenants SET sso_issuer = $2 WHERE id = $1`, id, real.url)

	// The other order: the change waits for the first login, then sees its member.
	var userID int64
	p.scan(&userID, `INSERT INTO users (email) VALUES ($1) RETURNING id`, c+"@pg.test")
	takeOver := func() reply {
		return p.call("PATCH", path, tok, map[string]string{"sso_issuer": evil.url, "sso_client_secret": "s2"})
	}
	// wallet-svc inserts like this: only the foreign key check locks the tenant row.
	p.want(409, p.blocked(takeOver, `INSERT INTO tenant_users (tenant_id, user_id, external_user_uuid, role) VALUES ($1, $2, 'victim-sub', 'F2')`, id, userID))

	session := p.want(200, p.finish(p.begin(real, c, testRedirect, victim)))
	p.want(409, takeOver())
	p.want(409, p.call("PATCH", path, tok, map[string]string{"sso_issuer": "", "sso_client_secret": "", "status": "SUSPENDED"}))
	// Sending the unchanged issuer back is not a change.
	p.want(200, p.call("PATCH", path, tok, map[string]string{"sso_issuer": real.url, "name": "Renamed"}))
	refresh := func(rt string) reply {
		return p.call("POST", "/token/refresh", "", map[string]string{"refresh_token": rt})
	}
	session = p.want(200, refresh(str(session.data, "refresh_token")))

	// A client id change ends every member session, and logins started before it.
	stale = p.begin(real, c, testRedirect, victim)
	p.want(200, p.call("PATCH", path, tok, map[string]string{"sso_client_id": "z2"}))
	p.want(401, p.finish(stale))
	p.start() // The cut-off is in the database, not in the token store.
	p.want(401, refresh(str(session.data, "refresh_token")))
	session = p.want(200, p.finish(p.begin(real, c, testRedirect, victim)))
	session = p.want(200, refresh(str(session.data, "refresh_token")))

	// The same change racing with a refresh and with a member's login.
	const change = `UPDATE tenants SET sso_client_id = sso_client_id || 'x', sessions_revoked_at = NOW() WHERE id = $1`
	p.want(401, p.blocked(func() reply { return refresh(str(session.data, "refresh_token")) }, change, id))
	time.Sleep(1100 * time.Millisecond)
	running = p.begin(real, c, testRedirect, victim)
	p.want(401, p.blocked(func() reply { return p.finish(running) }, change, id))
}

func TestPG_StoredSecretsNeverFollowANewHost(t *testing.T) {
	p := newPGEnv(t, "local")
	_, tok := p.admin("SUPER_ADMIN")
	a, b := newBroker(t), newBroker(t)
	id, _ := p.tenant(tok, a)
	path := "/admin/tenants/" + id
	has := func(column, table, key string) bool {
		var ok bool
		p.scan(&ok, `SELECT COALESCE(`+column+`, '') <> '' FROM `+table+` WHERE `+key+` = $1`, id)
		return ok
	}
	ssoSecret := func() bool { return has("sso_client_secret_enc", "tenants", "id") }
	token := func() bool { return has("statement_token_enc", "broker_connections", "tenant_id") }

	p.want(422, p.call("PATCH", path, tok, map[string]string{"sso_issuer": b.url}))
	p.want(422, p.call("PATCH", path, tok, map[string]string{"sso_issuer": b.url, "sso_client_secret": "   "}))
	p.want(422, p.call("PATCH", path, tok, map[string]string{"sso_client_secret": " \t "}))
	p.want(422, p.call("POST", "/admin/tenants", tok, map[string]string{"code": code(), "name": "x", "sso_client_secret": "  "}))
	if !ssoSecret() {
		t.Fatal("a refused request changed the secret")
	}
	p.want(200, p.call("PATCH", path, tok, map[string]string{"sso_issuer": b.url, "sso_client_secret": ""}))
	if ssoSecret() {
		t.Fatal("an explicit empty secret must clear the stored one")
	}
	p.want(200, p.call("PATCH", path, tok, map[string]string{"sso_issuer": a.url}))

	path += "/connection"
	put := func(want int, body map[string]any) {
		t.Helper()
		p.want(want, p.call("PUT", path, tok, body))
	}
	put(200, map[string]any{"statement_url": "https://one.example.com/daily"})
	put(200, map[string]any{"statement_url": "https://two.example.com/daily", "statement_token": "tok"})
	put(200, map[string]any{"statement_url": "https://TWO.example.com:443/other?day=1"})
	for _, u := range []string{"https://evil.example.com/daily", "https://two.example.com:8443/daily", "http://two.example.com/daily"} {
		put(422, map[string]any{"statement_url": u})
		put(422, map[string]any{"statement_url": u, "statement_token": "  "})
	}
	// Lower-casing U+0130 gives "i", but the HTTP client dials xn--finbroker-6jf.com.
	put(200, map[string]any{"statement_url": "https://finbroker.com/daily", "statement_token": "tok"})
	put(422, map[string]any{"statement_url": "https://fİnbroker.com/daily"})
	if r := p.want(422, p.call("PUT", path, tok, map[string]any{"statement_url": "https://fİnbroker.com/daily", "statement_token": "x"})); !strings.Contains(r.raw, "punycode") {
		t.Fatal(r.raw)
	}
	put(422, map[string]any{"statement_url": "https://xn--finbroker-6jf.com/daily"})
	if r := p.want(422, p.call("PATCH", strings.TrimSuffix(path, "/connection"), tok, map[string]string{"sso_issuer": "https://fİnbroker.com", "sso_client_secret": "s"})); !strings.Contains(r.raw, "punycode") {
		t.Fatal(r.raw)
	}
	put(422, map[string]any{"statement_token": " "})
	put(422, map[string]any{"statement_url": "", "statement_token": "tok"})
	if !token() {
		t.Fatal("a refused request changed the token")
	}
	put(200, map[string]any{"statement_url": "https://three.example.com/daily", "statement_token": "tok3"})
	put(200, map[string]any{"statement_url": "https://four.example.com/daily", "statement_token": ""})
	if token() {
		t.Fatal("an explicit empty token must clear the stored one")
	}
	put(200, map[string]any{"statement_token": "tok4"})
	put(200, map[string]any{"statement_url": ""})
	if token() {
		t.Fatal("clearing the URL must clear the token")
	}
}

func TestPG_ProviderCannotTouchAnotherTenantsProfile(t *testing.T) {
	p := newPGEnv(t, "local")
	_, tok := p.admin("SUPER_ADMIN")
	good, evil := newBroker(t), newBroker(t)
	_, codeA := p.tenant(tok, good)
	idB := str(p.want(201, p.call("POST", "/admin/tenants", tok, map[string]string{"code": code(), "name": "B", "sso_issuer": evil.url, "sso_client_id": "z"})).data, "id")
	var codeB string
	p.scan(&codeB, `SELECT code FROM tenants WHERE id = $1`, idB)
	p.cfg.Auth.SSO.AllowedRedirectURIs = []string{testRedirect, codeB + "=" + otherRedirect}
	p.start()
	p.want(200, p.call("PATCH", "/admin/tenants/"+idB, tok, map[string]string{"status": "ACTIVE"}))

	email := codeA + "@pg.test"
	name := func(session reply) string {
		return str(p.want(200, p.call("GET", "/me", str(session.data, "access_token"), nil)).data, "name")
	}
	victim := p.want(200, p.finish(p.begin(good, codeA, testRedirect, identity("a-sub", email, "Real Name"))))
	if got := name(victim); got != "Real Name" {
		t.Fatalf("name = %q", got)
	}
	for _, claimed := range []string{"", "Overwritten", "Overwritten Again"} {
		attacker := p.want(200, p.finish(p.begin(evil, codeB, otherRedirect, identity("b-sub", email, claimed))))
		if got := name(attacker); got != claimed {
			t.Fatalf("tenant B sees %q, its provider supplied %q", got, claimed)
		}
	}
	if got := name(victim); got != "Real Name" {
		t.Fatalf("tenant A's member is now called %q", got)
	}
	var shared string
	p.scan(&shared, `SELECT name || '|' || email FROM users WHERE LOWER(email) = $1`, email)
	if shared != "Real Name|"+email {
		t.Fatalf("shared profile = %s", shared)
	}
}

func TestPG_ActiveTenantsNeverShareACallback(t *testing.T) {
	p := newPGEnv(t, "local")
	_, tok := p.admin("SUPER_ADMIN")
	honest, evil := newBroker(t), newBroker(t)
	_, first := p.tenant(tok, honest)
	ids := make([]string, 2)
	codes := []string{code(), code()}
	for i, c := range codes {
		ids[i] = str(p.want(201, p.call("POST", "/admin/tenants", tok, map[string]string{"code": c, "name": c, "sso_issuer": evil.url, "sso_client_id": "z"})).data, "id")
	}
	activate := func(id string) reply {
		return p.call("PATCH", "/admin/tenants/"+id, tok, map[string]string{"status": "ACTIVE"})
	}
	if r := p.want(422, activate(ids[0])); !strings.Contains(r.raw, "AUTH_SSO_REDIRECT_URIS") {
		t.Fatal(r.raw)
	}

	// Activated behind the API's back: neither tenant can log in, not even with a login already started.
	started := p.begin(honest, first, testRedirect, identity("s", first+"@pg.test", ""))
	p.exec(`UPDATE tenants SET status = 'ACTIVE' WHERE id = $1`, ids[0])
	for _, c := range []string{first, codes[0]} {
		p.want(409, p.call("POST", "/sso/authorize", "", map[string]string{"tenant_code": c, "redirect_uri": testRedirect}))
	}
	p.want(409, p.finish(started))
	if honest.tokens != 0 {
		t.Fatal("the code was still sent to a token endpoint")
	}

	// A reserved callback separates them, in both directions.
	p.cfg.Auth.SSO.AllowedRedirectURIs = []string{testRedirect, codes[0] + "=" + otherRedirect}
	p.start()
	p.want(400, p.call("POST", "/sso/authorize", "", map[string]string{"tenant_code": codes[0], "redirect_uri": testRedirect}))
	p.want(400, p.call("POST", "/sso/authorize", "", map[string]string{"tenant_code": first, "redirect_uri": otherRedirect}))
	p.want(200, p.finish(p.begin(evil, codes[0], otherRedirect, identity("s", codes[0]+"@pg.test", ""))))
	callback := p.begin(honest, first, testRedirect, identity("s", first+"@pg.test", ""))
	callback["iss"] = evil.url
	p.want(401, p.finish(callback))
	callback["iss"] = honest.url
	p.want(200, p.finish(callback))

	// Two parallel activations: only one may win the shared callback.
	for range 10 {
		p.exec(`UPDATE tenants SET status = 'SUSPENDED' WHERE sso_issuer <> ''`)
		p.cfg.Auth.SSO.AllowedRedirectURIs = []string{testRedirect}
		p.start()
		var wg sync.WaitGroup
		got := make([]int, 2)
		for i := range ids {
			wg.Go(func() { got[i] = activate(ids[i]).code })
		}
		wg.Wait()
		if got[0]+got[1] != 200+422 {
			t.Fatalf("parallel activations: %v", got)
		}
	}
}

func TestPG_ThrottledAttemptsLookTheSameForEveryone(t *testing.T) {
	p := newPGEnv(t, "local")
	hash, _ := security.HashPasswordWithCost("right-password", security.MinPasswordCost)
	id, email := uuid.New(), code()+"@pg.test"
	p.exec(`INSERT INTO admins (id, email, password_hash, role) VALUES ($1, $2, $3, 'OPERATOR')`, id, email, hash)
	login := func(email, password string) reply {
		return p.call("POST", "/admin/login", "", map[string]string{"email": email, "password": password})
	}
	tok := str(p.want(200, login(email, "right-password")).data, "access_token")

	bodies := map[string]string{}
	for _, who := range []string{email, code() + "@pg.test"} {
		for range 5 {
			p.want(401, login(who, "wrong"))
		}
		r := p.want(429, login(who, "right-password"))
		if h := r.head.Get("Retry-After"); h != "900" && h != "899" {
			t.Fatalf("Retry-After = %q", h)
		}
		bodies[r.raw] = who
	}
	if len(bodies) != 1 {
		t.Fatalf("the reply reveals which email exists: %v", bodies)
	}

	change := func(current string) reply {
		return p.call("POST", "/admin/me/password", tok, map[string]string{"current_password": current, "new_password": "a-new-password-1"})
	}
	var wg sync.WaitGroup
	got := make([]int, 40)
	for i := range got {
		wg.Go(func() { got[i] = change("wrong").code })
	}
	wg.Wait()
	counts := map[int]int{}
	for _, c := range got {
		counts[c]++
	}
	if counts[401] != 5 || counts[429] != 35 {
		t.Fatalf("parallel password guesses: %v", counts)
	}
	if r := p.want(429, change("right-password")); r.head.Get("Retry-After") == "" {
		t.Fatal("no Retry-After")
	}

	// A credential reset by a SUPER_ADMIN lifts the login lock.
	_, super := p.admin("SUPER_ADMIN")
	p.want(200, p.call("POST", "/admin/admins/"+id.String()+"/reset-credentials", super, nil))
	p.want(401, login(email, "right-password"))
}

func TestPG_OperatorSeesNoStatementCredentials(t *testing.T) {
	p := newPGEnv(t, "local")
	_, super := p.admin("SUPER_ADMIN")
	op, tok := p.admin("OPERATOR")
	p.want(400, p.call("POST", "/admin/tenants", super, map[string]string{"code": "new", "name": "x"}))
	id := str(p.want(201, p.call("POST", "/admin/tenants", super, map[string]string{"code": code(), "name": "x"})).data, "id")
	p.exec(`UPDATE admins SET all_tenants = TRUE WHERE id = $1`, op)
	path := "/admin/tenants/" + id + "/connection"
	p.want(200, p.call("PUT", path, super, map[string]string{"statement_url": "https://broker.example.com/daily?key=url-api-key"}))
	// Userinfo is refused on input, but an older row may hold it.
	p.exec(`UPDATE broker_connections SET statement_url = 'https://user:url-pass@broker.example.com/daily?key=url-api-key#frag' WHERE tenant_id = $1`, id)
	statement := func(tok string) string {
		return str(p.want(200, p.call("GET", path, tok, nil)).data["statement"].(map[string]any), "url")
	}
	if got := statement(tok); got != "https://broker.example.com/daily" {
		t.Fatalf("operator sees %s", got)
	}
	if got := statement(super); !strings.Contains(got, "key=url-api-key") {
		t.Fatalf("super admin sees %s", got)
	}
}

func TestPG_AccessTokenDiesWithItsSession(t *testing.T) {
	p := newPGEnv(t, "local")
	_, tok := p.admin("SUPER_ADMIN")
	b := newBroker(t)
	id, c := p.tenant(tok, b)
	login := func() string {
		return str(p.want(200, p.finish(p.begin(b, c, testRedirect, identity("m-sub", c+"@pg.test", "M")))).data, "access_token")
	}
	me := func(want int, access string) {
		t.Helper()
		p.want(want, p.call("GET", "/me", access, nil))
	}

	// A first login has no referral link yet and must still work.
	access := login()
	var linked bool
	p.scan(&linked, `SELECT linked_at IS NOT NULL OR parent_tenant_user_id IS NOT NULL FROM tenant_users WHERE tenant_id = $1`, id)
	if linked {
		t.Fatal("the member of this test must be unlinked")
	}
	me(200, access)

	for _, off := range []string{
		`UPDATE tenants SET status = 'SUSPENDED' WHERE id = $1`,
		`UPDATE tenant_users SET status = 'SUSPENDED' WHERE tenant_id = $1`,
		`UPDATE users SET status = 'LOCKED' WHERE id = (SELECT user_id FROM tenant_users WHERE tenant_id = $1)`,
	} {
		p.exec(off, id)
		me(403, access)
		p.exec(strings.NewReplacer("SUSPENDED", "ACTIVE", "LOCKED", "ACTIVE").Replace(off), id)
		me(200, access)
	}

	p.want(200, p.call("PATCH", "/admin/tenants/"+id, tok, map[string]string{"sso_client_id": "z2"}))
	me(401, access)
	access = login()
	me(200, access)

	p.exec(`DELETE FROM tenant_users WHERE tenant_id = $1`, id)
	me(401, access)
}
