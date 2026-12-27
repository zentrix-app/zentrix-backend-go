//go:build pgintegration

// Runs against a database migrated with every file in migrations/:
//
//	PARTNER_PG_TEST_DSN=postgres://... go test -tags pgintegration ./internal/http/
package http

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/partner-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/partner-svc/internal/webhook"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

type env struct {
	t     *testing.T
	pool  *pgxpool.Pool
	e     *echo.Echo
	keys  *jwttest.Pair
	repo  *repository.Repository
	hooks *webhook.Dispatcher
	super string
}

func newEnv(t *testing.T) *env {
	dsn := os.Getenv("PARTNER_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("PARTNER_PG_TEST_DSN not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	cipher, err := security.NewCipher(bytes.Repeat([]byte{7}, security.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	log := logger.NewNopLogger()
	v := &env{t: t, pool: pool, e: echo.New(), keys: jwttest.NewPair(t), repo: repository.New(pool, cipher)}
	v.hooks = webhook.NewDispatcher(v.repo, true, log)
	v.e.Use(middleware.Context())
	SetupRoutes(v.e, NewHandler(v.repo, v.hooks, true, log), v.keys.Verifier, pool)
	v.super = v.admin("SUPER_ADMIN")
	return v
}

func (v *env) exec(sql string, args ...any) {
	v.t.Helper()
	if _, err := v.pool.Exec(context.Background(), sql, args...); err != nil {
		v.t.Fatalf("%v\n%s", err, sql)
	}
}

func (v *env) scan(dst any, sql string, args ...any) {
	v.t.Helper()
	if err := v.pool.QueryRow(context.Background(), sql, args...).Scan(dst); err != nil {
		v.t.Fatalf("%v\n%s", err, sql)
	}
}

func (v *env) admin(role string) string {
	v.t.Helper()
	id := uuid.New()
	v.exec(`INSERT INTO admins (id, email, password_hash, role, all_tenants) VALUES ($1, $2, 'x', $3, $4)`, id, id.String()+"@p.local", role, role == "OPERATOR")
	tok, err := v.keys.Signer.GenerateAdminAccessToken(id.String(), "SUPER_ADMIN")
	if err != nil {
		v.t.Fatal(err)
	}
	return tok
}

// tenant creates a broker with one member, one trade, its commission and one withdrawal; every value contains the tag.
func (v *env) tenant(tag string) uuid.UUID {
	v.t.Helper()
	id, member, account, tx, wallet, payout := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	short := id.String()[:8]
	v.exec(`INSERT INTO tenants (id, code, name) VALUES ($1, $2, 'P')`, id, "p-"+id.String())
	var user int64
	v.scan(&user, `INSERT INTO users (email) VALUES ($1) RETURNING id`, member.String()+"@p.local")
	v.exec(`INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role, tree_path) VALUES ($1, $2, $3, $4, 'F0', '/')`, member, id, user, tag+"-member")
	v.exec(`INSERT INTO trading_accounts (id, tenant_id, tenant_user_id, account_number) VALUES ($1, $2, $3, $4)`, account, id, member, tag+"-acc")
	v.exec(`INSERT INTO transactions (id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, symbol, lots, close_time, rebate_amount, rebate_usd, status)
		VALUES ($1, $2, $3, $4, $5, 'XAUUSD', 1.25, '2026-10-05T10:00:00Z', 12.345678, 12.345678, 'PROCESSED')`, tx, id, member, account, tag+"-ticket")
	v.exec(`INSERT INTO commission_transactions (tenant_id, transaction_id, beneficiary_tenant_user_id, role, base_amount, commission_amount, held) VALUES ($1, $2, $3, 'F0', 12.345678, 12.345678, TRUE)`, id, tx, member)
	v.exec(`INSERT INTO wallet_accounts (id, tenant_id, tenant_user_id) VALUES ($1, $2, $3)`, wallet, id, member)
	v.exec(`INSERT INTO user_wallets (id, tenant_id, tenant_user_id, wallet_address) VALUES ($1, $2, $3, $4)`, payout, id, member, "0x"+strings.Repeat("0", 32)+short)
	v.exec(`INSERT INTO withdrawals (tenant_id, tenant_user_id, wallet_account_id, user_wallet_id, amount, receive_amount, wallet_address, idempotency_key, tx_hash)
		VALUES ($1, $2, $3, $4, 20, 19.8, '0x', $5, $6)`, id, member, wallet, payout, uuid.NewString(), tag+"-hash")
	return id
}

type reply struct {
	code   int
	raw    string
	header http.Header
}

func (v *env) do(token, method, path string, body any) reply {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, "/api/v1"+path, &buf)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	v.e.ServeHTTP(rec, req)
	return reply{rec.Code, rec.Body.String(), rec.Header()}
}

func want[T any](v *env, code int, token, method, path string, body any) T {
	v.t.Helper()
	r := v.do(token, method, path, body)
	if r.code != code {
		v.t.Fatalf("%s %s = %d, want %d: %s", method, path, r.code, code, r.raw)
	}
	var out struct {
		Data T `json:"data"`
	}
	if err := json.Unmarshal([]byte(r.raw), &out); err != nil {
		v.t.Fatal(err)
	}
	return out.Data
}

type newKey struct {
	Key    repository.APIKey `json:"key"`
	Secret string            `json:"secret"`
}

type newHook struct {
	Endpoint      repository.Endpoint `json:"endpoint"`
	SigningSecret string              `json:"signing_secret"`
}

type obj = map[string]any

func (v *env) key(tenant uuid.UUID, scopes ...string) newKey {
	v.t.Helper()
	return want[newKey](v, 201, v.super, "POST", "/admin/partner/"+tenant.String()+"/keys", obj{"name": "sync", "scopes": scopes})
}

func TestPG_KeyReadsOnlyItsOwnTenant(t *testing.T) {
	v := newEnv(t)
	a, b := v.tenant("aaa"), v.tenant("bbb")
	k := v.key(a, scopes...)
	for _, path := range []string{"trades", "members", "commissions", "withdrawals"} {
		// Naming tenant B anywhere in the request changes nothing.
		r := v.do(k.Secret, "GET", "/partner/"+path+"?tenant_id="+b.String(), nil)
		if r.code != 200 || !strings.Contains(r.raw, `"total_items":1`) || strings.Contains(r.raw, "bbb") {
			t.Errorf("%s = %d %s", path, r.code, r.raw)
		}
		if path != "commissions" && !strings.Contains(r.raw, "aaa-") {
			t.Errorf("%s misses the tenant's own row: %s", path, r.raw)
		}
	}
	if r := v.do(k.Secret, "GET", "/partner/trades", nil); !strings.Contains(r.raw, `"rebate_usd":"12.345678"`) {
		t.Errorf("money is not an exact decimal string: %s", r.raw)
	}

	for query, total := range map[string]int{"from=2026-10-05&to=2026-10-06": 1, "to=2026-10-05": 0, "from=2026-10-05T10:00:01Z": 0} {
		if r := v.do(k.Secret, "GET", "/partner/trades?"+query, nil); !strings.Contains(r.raw, fmt.Sprintf(`"total_items":%d`, total)) {
			t.Errorf("%s: want %d rows: %s", query, total, r.raw)
		}
	}
	if r := v.do(k.Secret, "GET", "/partner/trades?page_size=5000", nil); !strings.Contains(r.raw, `"page_size":200`) {
		t.Errorf("page size is not capped: %s", r.raw)
	}

	v.exec(`UPDATE tenants SET status = 'SUSPENDED' WHERE id = $1`, a)
	want[any](v, 403, k.Secret, "GET", "/partner/trades", nil)
}

func TestPG_KeyLifecycle(t *testing.T) {
	v := newEnv(t)
	tenant, other := v.tenant("own"), v.tenant("other")
	base := "/admin/partner/" + tenant.String()
	k := v.key(tenant, ScopeTrades)

	want[any](v, 200, k.Secret, "GET", "/partner/trades", nil)
	for _, path := range []string{"members", "commissions", "withdrawals"} {
		want[any](v, 403, k.Secret, "GET", "/partner/"+path, nil)
	}
	want[any](v, 401, k.Secret[:len(k.Secret)-1]+"x", "GET", "/partner/trades", nil)
	want[any](v, 401, v.super, "GET", "/partner/trades", nil)

	// The secret exists in the creation answer only.
	list := v.do(v.super, "GET", base+"/keys", nil)
	var stored string
	v.scan(&stored, `SELECT row_to_json(k)::text || (SELECT string_agg(row_to_json(l)::text, '') FROM admin_audit_logs l WHERE l.target_id = k.id::text) FROM partner_api_keys k WHERE id = $1`, k.Key.ID)
	if strings.Contains(list.raw, k.Secret) || strings.Contains(stored, k.Secret) || !strings.Contains(list.raw, `"last_used_at":"`) {
		t.Errorf("list %s\nstored %s", list.raw, stored)
	}

	want[any](v, 422, v.super, "POST", base+"/keys", obj{"name": "x", "scopes": []string{"payouts:write"}})
	want[any](v, 422, v.super, "POST", base+"/keys", obj{"name": "x", "scopes": []string{}})
	want[any](v, 403, v.admin("OPERATOR"), "POST", base+"/keys", obj{"name": "x", "scopes": scopes})
	want[any](v, 404, v.super, "DELETE", "/admin/partner/"+other.String()+"/keys/"+k.Key.ID.String(), nil)

	if got := want[repository.APIKey](v, 200, v.super, "DELETE", base+"/keys/"+k.Key.ID.String(), nil); got.Status != repository.KeyRevoked {
		t.Errorf("status = %s", got.Status)
	}
	want[any](v, 401, k.Secret, "GET", "/partner/trades", nil)
	want[any](v, 409, v.super, "DELETE", base+"/keys/"+k.Key.ID.String(), nil)
}

func TestPG_RateLimitIsPerKey(t *testing.T) {
	v := newEnv(t)
	tenant := v.tenant("rate")
	k, other := v.key(tenant, ScopeTrades), v.key(tenant, ScopeTrades)
	for i := range requestsPerMinute {
		if r := v.do(k.Secret, "GET", "/partner/trades", nil); r.code != 200 {
			t.Fatalf("call %d = %d", i, r.code)
		}
	}
	r := v.do(k.Secret, "GET", "/partner/trades", nil)
	if after := r.header.Get("Retry-After"); r.code != 429 || after == "" || after == "0" {
		t.Errorf("over the limit = %d, Retry-After %q", r.code, after)
	}
	want[any](v, 200, other.Secret, "GET", "/partner/trades", nil)
}

// receiver is a broker's server; it verifies every signature the way the documentation tells brokers to.
type receiver struct {
	*httptest.Server
	mu     sync.Mutex
	secret string
	status int
	hold   time.Duration
	active map[string]bool
	seen   map[string]int
	bad    []string
}

func newReceiver(t *testing.T) *receiver {
	r := &receiver{status: 200, active: map[string]bool{}, seen: map[string]int{}}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		id := req.Header.Get("X-Zentrix-Event-Id")
		r.mu.Lock()
		if req.Header.Get("X-Zentrix-Signature") != webhook.Sign(r.secret, req.Header.Get("X-Zentrix-Timestamp"), body) || !strings.Contains(string(body), id) {
			r.bad = append(r.bad, "signature of "+id)
		}
		if r.active[id] {
			r.bad = append(r.bad, "two deliveries at once of "+id)
		}
		r.active[id] = true
		r.seen[id]++
		status, hold := r.status, r.hold
		r.mu.Unlock()
		time.Sleep(hold)
		r.mu.Lock()
		delete(r.active, id)
		r.mu.Unlock()
		w.Header().Set("Location", "/elsewhere")
		w.WriteHeader(status)
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) set(status int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status = status
}

func (r *receiver) check(t *testing.T) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.bad) > 0 {
		t.Errorf("receiver complaints: %v", r.bad)
	}
}

func (v *env) hook(tenant uuid.UUID, r *receiver, events ...string) newHook {
	v.t.Helper()
	h := want[newHook](v, 201, v.super, "POST", "/admin/partner/"+tenant.String()+"/webhooks", obj{"url": r.URL + "/hook?token=abc", "events": events})
	r.mu.Lock()
	r.secret = h.SigningSecret
	r.mu.Unlock()
	return h
}

func (v *env) publish(d *webhook.Dispatcher, tenant uuid.UUID) uuid.UUID {
	v.t.Helper()
	ev := contracts.PartnerEvent{ID: uuid.New(), Type: contracts.PartnerTradeCreated, TenantID: tenant, OccurredAt: time.Now(), Data: obj{"ticket": "T<1>&", "rebate_usd": "1.10"}}
	payload, _ := json.Marshal(ev)
	// The outbox publishes at least once.
	for range 2 {
		if err := d.HandleEvent(context.Background(), "", payload); err != nil {
			v.t.Fatal(err)
		}
	}
	return ev.ID
}

func (v *env) eventually(what string, ok func() bool) {
	v.t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	v.t.Fatalf("timed out waiting for %s", what)
}

func (v *env) start(d *webhook.Dispatcher) {
	d.Start(context.Background())
	v.t.Cleanup(func() { _ = d.Stop(context.Background()) })
}

func (v *env) deliveries(tenant uuid.UUID) []repository.Delivery {
	v.t.Helper()
	return want[[]repository.Delivery](v, 200, v.super, "GET", "/admin/partner/"+tenant.String()+"/deliveries", nil)
}

func TestPG_DeliveryIsSignedAndRetriedWithBackoff(t *testing.T) {
	v := newEnv(t)
	tenant, other := v.tenant("hook"), v.tenant("else")
	r := newReceiver(t)
	r.set(500)
	h := v.hook(tenant, r, "trade.created")
	base := "/admin/partner/" + tenant.String()

	// Nothing publishes statement.processed, so subscribing to it would wait forever
	want[any](v, 422, v.super, "POST", base+"/webhooks", obj{"url": r.URL, "events": []string{"trade.created", "statement.processed"}})

	event := v.publish(v.hooks, tenant)
	v.publish(v.hooks, other)
	if got := v.deliveries(tenant); len(got) != 1 {
		t.Fatalf("one event published twice made %d deliveries", len(got))
	}
	v.start(v.hooks)
	wait := func(attempts int) repository.Delivery {
		var d repository.Delivery
		v.eventually(fmt.Sprintf("attempt %d", attempts), func() bool {
			d = v.deliveries(tenant)[0]
			return d.Attempts == attempts && d.Error != ""
		})
		return d
	}
	for i, delay := range []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 12 * time.Hour} {
		d := wait(i + 1)
		var secs float64
		v.scan(&secs, `SELECT EXTRACT(EPOCH FROM next_attempt_at - NOW())::float8 FROM partner_webhook_deliveries WHERE id = $1`, d.ID)
		if d.Status != "PENDING" || *d.HTTPStatus != 500 || secs > delay.Seconds() || secs < delay.Seconds()-20 {
			t.Fatalf("after attempt %d: %+v, next in %.0fs, want %s", i+1, d, secs, delay)
		}
		if i == 0 {
			r.mu.Lock()
			if r.seen[event.String()] != 1 {
				t.Errorf("sent %d times before its delay passed", r.seen[event.String()])
			}
			r.mu.Unlock()
		}
		v.exec(`UPDATE partner_webhook_deliveries SET next_attempt_at = NOW() WHERE id = $1`, d.ID)
	}
	d := wait(6)
	if d.Status != "FAILED" {
		t.Fatalf("after the last attempt: %+v", d)
	}
	if e := want[[]repository.Endpoint](v, 200, v.super, "GET", base+"/webhooks", nil)[0]; e.Status != repository.EndpointFailing || *e.SuccessRate24h != 0 {
		t.Errorf("endpoint = %+v", e)
	}

	// Redirects are not followed and count as failures; then a rotated secret signs a retry by hand.
	r.set(302)
	test := want[repository.Delivery](v, 200, v.super, "POST", base+"/webhooks/"+h.Endpoint.ID.String()+"/test", nil)
	if test.Status != "FAILED" || *test.HTTPStatus != 302 || test.Event != "webhook.test" {
		t.Errorf("redirected test = %+v", test)
	}
	r.set(204)
	rotated := want[newHook](v, 200, v.super, "POST", base+"/webhooks/"+h.Endpoint.ID.String()+"/rotate-secret", nil)
	if rotated.SigningSecret == h.SigningSecret {
		t.Fatal("secret did not change")
	}
	r.mu.Lock()
	r.secret = rotated.SigningSecret
	r.mu.Unlock()
	want[any](v, 404, v.super, "POST", "/admin/partner/"+other.String()+"/deliveries/"+d.ID.String()+"/retry", nil)
	want[any](v, 200, v.super, "POST", base+"/deliveries/"+d.ID.String()+"/retry", nil)
	v.eventually("the retry", func() bool {
		var status string
		v.scan(&status, `SELECT status FROM partner_webhook_deliveries WHERE id = $1`, d.ID)
		return status == "DELIVERED"
	})
	want[any](v, 409, v.super, "POST", base+"/deliveries/"+d.ID.String()+"/retry", nil)
	r.check(t)

	var stored string
	v.scan(&stored, `SELECT secret_enc || (SELECT string_agg(row_to_json(l)::text, '') FROM admin_audit_logs l WHERE l.tenant_id = $2) FROM partner_webhook_endpoints WHERE id = $1`, h.Endpoint.ID, tenant)
	if strings.Contains(stored, "whsec_") || strings.Contains(stored, "token=abc") {
		t.Errorf("a secret is stored in the clear: %s", stored)
	}
}

func TestPG_TwoWorkersNeverSendTheSameDeliveryAtOnce(t *testing.T) {
	v := newEnv(t)
	tenant := v.tenant("race")
	r := newReceiver(t)
	r.hold = 30 * time.Millisecond
	v.hook(tenant, r, "trade.created")
	const n = 25
	for range n {
		v.publish(v.hooks, tenant)
	}
	for range 3 {
		v.start(webhook.NewDispatcher(v.repo, true, logger.NewNopLogger()))
	}
	// An impatient admin retries while the workers send.
	base := "/admin/partner/" + tenant.String()
	v.eventually("all deliveries", func() bool {
		left := 0
		for _, d := range v.deliveries(tenant) {
			if d.Status != "DELIVERED" {
				left++
				if got := v.do(v.super, "POST", base+"/deliveries/"+d.ID.String()+"/retry", nil); got.code != 409 {
					t.Errorf("retry of a queued delivery = %d", got.code)
				}
			}
		}
		return left == 0
	})
	r.check(t)
	for id, times := range r.seen {
		if times != 1 {
			t.Errorf("event %s was sent %d times", id, times)
		}
	}
	if len(r.seen) != n {
		t.Errorf("%d events arrived, want %d", len(r.seen), n)
	}
}

func TestPG_OldDeliveriesAreDeleted(t *testing.T) {
	v := newEnv(t)
	tenant := v.tenant("prune")
	live, deleted := uuid.New(), uuid.New()
	for id, deletedAt := range map[uuid.UUID]*time.Time{live: nil, deleted: ptr(time.Now())} {
		v.exec(`INSERT INTO partner_webhook_endpoints (id, tenant_id, url, events, secret_enc, created_by, deleted_at)
			SELECT $1, $2, 'https://x.test', '{trade.created}', 'x', id, $3 FROM admins LIMIT 1`, id, tenant, deletedAt)
	}
	old, recent := time.Now().Add(-31*24*time.Hour), time.Now().Add(-time.Hour)
	add := func(endpoint uuid.UUID, name, status string, created, lastTry time.Time) {
		t.Helper()
		v.exec(`INSERT INTO partner_webhook_deliveries (endpoint_id, event_id, event_type, payload, status, created_at, next_attempt_at)
			VALUES ($1, $2, $3, '{}', $4, $5, $6)`, endpoint, uuid.New(), name, status, created, lastTry)
	}
	for range 3 {
		add(live, "delivered", "DELIVERED", old, old)
	}
	add(live, "failed", "FAILED", old, old)
	add(deleted, "orphan", "PENDING", old, old)
	add(live, "waiting", "PENDING", old, old)
	add(live, "retried lately", "DELIVERED", old, recent)
	add(live, "recent", "DELIVERED", recent, recent)

	var total int64
	for {
		n, err := v.repo.DeleteOldDeliveries(context.Background(), time.Now().Add(-30*24*time.Hour), 2)
		if err != nil {
			t.Fatal(err)
		}
		if n > 2 {
			t.Fatalf("deleted %d in one batch of 2", n)
		}
		if n == 0 {
			break
		}
		total += n
	}
	if total < 5 { // other tests share the table
		t.Fatalf("deleted %d, want at least 5", total)
	}
	var left string
	v.scan(&left, `SELECT string_agg(event_type, ',' ORDER BY event_type) FROM partner_webhook_deliveries WHERE endpoint_id = ANY($1)`, []uuid.UUID{live, deleted})
	if left != "recent,retried lately,waiting" {
		t.Fatalf("left %s", left)
	}
}

func ptr[T any](v T) *T { return &v }

func TestPG_ExpiredClaimCannotOverwriteTheNewOne(t *testing.T) {
	v := newEnv(t)
	tenant := v.tenant("lease")
	r := newReceiver(t)
	v.hook(tenant, r, "trade.created")
	v.publish(v.hooks, tenant)
	ctx := context.Background()
	claim := func() *repository.Job {
		t.Helper()
		// Other tests leave due rows behind in a shared database.
		v.exec(`UPDATE partner_webhook_deliveries SET status = 'FAILED' WHERE status = 'PENDING' AND endpoint_id NOT IN (SELECT id FROM partner_webhook_endpoints WHERE tenant_id = $1)`, tenant)
		j, err := v.repo.Claim(ctx, time.Minute, nil)
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	first := claim()
	if first == nil || claim() != nil {
		t.Fatal("a claimed delivery must be hidden from other workers")
	}
	v.exec(`UPDATE partner_webhook_deliveries SET next_attempt_at = NOW() WHERE id = $1`, first.ID)
	second := claim()
	if err := v.repo.Finish(ctx, second, repository.Result{Status: "DELIVERED"}); err != nil {
		t.Fatal(err)
	}
	if err := v.repo.Finish(ctx, first, repository.Result{Status: "FAILED", Error: "late"}); err != nil {
		t.Fatal(err)
	}
	if d := v.deliveries(tenant)[0]; d.Status != "DELIVERED" || d.Attempts != 2 {
		t.Errorf("delivery = %+v", d)
	}
}

func TestPG_WebhookAttemptsAreCounted(t *testing.T) {
	v := newEnv(t)
	tenant := v.tenant("count")
	r := newReceiver(t)
	r.set(500)
	h := v.hook(tenant, r, "trade.created")
	v.exec(`UPDATE partner_webhook_deliveries SET status = 'FAILED' WHERE status = 'PENDING'`)
	metrics := telemetry.NewMetrics("webhook_test")
	hooks := webhook.NewDispatcher(v.repo, true, logger.NewNopLogger()).WithMetrics(metrics)
	v.start(hooks)
	counts := func() string {
		families, err := metrics.Registry().Gather()
		if err != nil {
			t.Fatal(err)
		}
		got, timed := map[string]float64{}, uint64(0)
		for _, f := range families {
			for _, s := range f.GetMetric() {
				switch f.GetName() {
				case "zentrix_partner_webhook_attempts_total":
					got[s.GetLabel()[0].GetValue()] = s.GetCounter().GetValue()
				case "zentrix_partner_webhook_duration_seconds":
					timed += s.GetHistogram().GetSampleCount()
				}
			}
		}
		return fmt.Sprintf("delivered=%v retry=%v given_up=%v timed=%d", got["delivered"], got["retry"], got["given_up"], timed)
	}
	wait := func(want string) {
		t.Helper()
		v.eventually(want, func() bool { return counts() == want })
	}
	wait("delivered=0 retry=0 given_up=0 timed=0")
	v.publish(hooks, tenant)
	wait("delivered=0 retry=1 given_up=0 timed=1")
	// All five retries are used up, so the next attempt is the last.
	v.exec(`UPDATE partner_webhook_deliveries SET attempts = 5, next_attempt_at = NOW() WHERE endpoint_id = $1 AND status = 'PENDING'`, h.Endpoint.ID)
	wait("delivered=0 retry=1 given_up=1 timed=2")
	var admin uuid.UUID
	v.scan(&admin, `SELECT id FROM admins ORDER BY created_at DESC LIMIT 1`)
	if _, err := hooks.SendTest(context.Background(), admin, tenant, h.Endpoint.ID); err != nil {
		t.Fatal(err)
	}
	r.set(204)
	v.publish(hooks, tenant)
	wait("delivered=1 retry=1 given_up=1 timed=3")
}

func TestPG_WebhookKeepsTheRequestIDAcrossRetries(t *testing.T) {
	v := newEnv(t)
	tenant := v.tenant("trace")
	r := newReceiver(t)
	r.set(500)
	h := v.hook(tenant, r, "trade.created")
	v.exec(`UPDATE partner_webhook_deliveries SET status = 'FAILED' WHERE status = 'PENDING'`)
	core, logs := observer.New(zap.WarnLevel)
	hooks := webhook.NewDispatcher(v.repo, true, logger.NewZapLogger(zap.New(core)))
	ev := contracts.PartnerEvent{ID: uuid.New(), Type: contracts.PartnerTradeCreated, TenantID: tenant, OccurredAt: time.Now()}
	payload, _ := json.Marshal(ev)
	if err := hooks.HandleEvent(logger.ContextWithRequestID(context.Background(), "req-1"), "", payload); err != nil {
		t.Fatal(err)
	}
	v.start(hooks)
	failures := func(n int) []observer.LoggedEntry {
		t.Helper()
		v.eventually(fmt.Sprintf("%d failed attempts", n), func() bool { return logs.FilterMessage("webhook attempt failed").Len() == n })
		return logs.FilterMessage("webhook attempt failed").All()
	}
	failures(1)
	// The first result is recorded after its log line, so wait for it before making the last attempt due.
	v.eventually("the first result", func() bool { return v.deliveries(tenant)[0].HTTPStatus != nil })
	v.exec(`UPDATE partner_webhook_deliveries SET attempts = 5, next_attempt_at = NOW() WHERE endpoint_id = $1`, h.Endpoint.ID)
	for i, l := range failures(2) {
		f := l.ContextMap()
		if f["request_id"] != "req-1" || f["event_id"] != ev.ID.String() || f["will_retry"] != (i == 0) {
			t.Errorf("attempt %d logged %v", i+1, f)
		}
		if strings.Contains(fmt.Sprint(f), "token=abc") {
			t.Errorf("the log holds the receiver's token: %v", f)
		}
	}
}
