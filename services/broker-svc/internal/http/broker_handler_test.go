package http

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/service"
)

// nopStore accepts everything; the processing rules are tested in service.
type nopStore struct{ tenants []uuid.UUID }

func (s *nopStore) UpsertClient(context.Context, uuid.UUID, entity.ClientUpsert, time.Time) error {
	return nil
}
func (s *nopStore) FindAccount(context.Context, uuid.UUID, string) (*entity.TradingAccount, error) {
	return nil, nil
}
func (s *nopStore) CreateAccountIfAbsent(_ context.Context, acc *entity.TradingAccount) (*entity.TradingAccount, error) {
	s.tenants = append(s.tenants, acc.TenantID)
	return acc, nil
}
func (s *nopStore) SaveAccount(context.Context, *entity.TradingAccount) error { return nil }
func (s *nopStore) FindMembershipByClient(context.Context, uuid.UUID, string) (*uuid.UUID, error) {
	return nil, nil
}
func (s *nopStore) RecordStatement(context.Context, *entity.StatementRecord) error { return nil }
func (s *nopStore) ListPartners(context.Context, uuid.UUID) ([]entity.PartnerView, error) {
	return []entity.PartnerView{{ClientID: "exn-minh"}}, nil
}

type nopPublisher struct{ n int }

func (p *nopPublisher) Publish(context.Context, string, string, []byte) error { p.n++; return nil }
func (p *nopPublisher) Close() error                                          { return nil }

var (
	testKeys     *jwttest.Pair
	testStore    *nopStore
	exnessTenant = uuid.MustParse("00000000-0000-0000-0000-00000000e001")
	xmTenant     = uuid.MustParse("00000000-0000-0000-0000-00000000e002")
	exnessSecret = []byte("exness-webhook-secret-0123456789abcdef")
	xmSecret     = []byte("xm-webhook-secret-0123456789abcdef-xyz")
	testWebhooks = map[string]config.WebhookSource{
		"exness": {TenantID: exnessTenant, Secret: exnessSecret},
		"xm":     {TenantID: xmTenant, Secret: xmSecret},
	}
)

func setupTestApp(t *testing.T) *echo.Echo {
	e := echo.New()
	testKeys = jwttest.NewPair(t)
	testStore = &nopStore{}
	log := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{Level: "info", Stdout: false}))
	processor := service.NewProcessor(testStore, &nopPublisher{}, log)
	puller := &service.StatementPuller{Processor: processor}
	handler := NewBrokerHandler(processor, puller, map[string]uuid.UUID{"exness": exnessTenant, "xm": xmTenant}, log)

	SetupRoutes(e, handler, log, testKeys.Verifier, testWebhooks)
	return e
}

func testRequest(e *echo.Echo, req *http.Request) *http.Response {
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec.Result()
}

// signedWebhook builds a webhook request signed like a broker would.
func signedWebhook(broker string, secret, body []byte, at time.Time) *http.Request {
	ts := strconv.FormatInt(at.Unix(), 10)
	req := httptest.NewRequest("POST", "/api/v1/brokers/webhooks/"+broker, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderWebhookTimestamp, ts)
	req.Header.Set(HeaderWebhookSignature, SignWebhook(secret, ts, body))
	return req
}

func tradeEnvelope(ticket string) []byte {
	return []byte(`{"schema_version":"1.0","events":[{"event_id":"evt-1","event_type":"TRADE_CLOSED","occurred_at":"2026-10-10T09:00:05Z",
		"data":{"ticket":"` + ticket + `","account_number":"51234567","symbol":"XAUUSD","lots":"125.00",
		"close_time":"2026-10-10T09:00:00Z","rebate_amount":"1000.000000","rebate_currency":"USD"}}]}`)
}

func decodeResult(t *testing.T, resp *http.Response) service.Result {
	t.Helper()
	var body struct {
		Data service.Result `json:"data"`
	}
	raw, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return body.Data
}

func TestHealthCheck(t *testing.T) {
	app := setupTestApp(t)
	resp := testRequest(app, httptest.NewRequest("GET", "/health", nil))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %v", resp.StatusCode)
	}
}

func TestSwaggerEndpoint(t *testing.T) {
	app := setupTestApp(t)
	resp := testRequest(app, httptest.NewRequest("GET", "/swagger/index.html", nil))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %v", resp.StatusCode)
	}
}

func TestWebhookIngest(t *testing.T) {
	app := setupTestApp(t)
	resp := testRequest(app, signedWebhook("exness", exnessSecret, tradeEnvelope("88812345"), time.Now()))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %v", resp.StatusCode)
	}
	if res := decodeResult(t, resp); res.Accepted != 1 || res.Rejected != 0 {
		t.Fatalf("result %+v", res)
	}
	if len(testStore.tenants) != 1 || testStore.tenants[0] != exnessTenant {
		t.Fatal("the tenant must come from the verified broker")
	}
}

func TestWebhookRejections(t *testing.T) {
	app := setupTestApp(t)
	body := tradeEnvelope("88812345")
	now := time.Now()

	// Signature of the original body, sent with a different body.
	tampered := signedWebhook("exness", exnessSecret, tradeEnvelope("99999999"), now)
	tampered.Header.Set(HeaderWebhookSignature, SignWebhook(exnessSecret, tampered.Header.Get(HeaderWebhookTimestamp), body))

	noSig := signedWebhook("exness", exnessSecret, body, now)
	noSig.Header.Del(HeaderWebhookSignature)

	cases := map[string]struct {
		req  *http.Request
		want int
	}{
		"valid":                          {signedWebhook("exness", exnessSecret, body, now), http.StatusOK},
		"unknown broker":                 {signedWebhook("fxpro", exnessSecret, body, now), http.StatusUnauthorized},
		"signed with another broker key": {signedWebhook("exness", xmSecret, body, now), http.StatusUnauthorized},
		"body changed after signing":     {tampered, http.StatusUnauthorized},
		"missing signature":              {noSig, http.StatusUnauthorized},
		"replayed after 10 minutes":      {signedWebhook("exness", exnessSecret, body, now.Add(-10*time.Minute)), http.StatusUnauthorized},
		"timestamp in the future":        {signedWebhook("exness", exnessSecret, body, now.Add(10*time.Minute)), http.StatusUnauthorized},
		// The tenant is never taken from the body: an extra field is refused.
		"tenant_id in body": {signedWebhook("xm", xmSecret, []byte(`{"schema_version":"1.0","tenant_id":"`+exnessTenant.String()+`","events":[]}`), now), http.StatusBadRequest},
		"wrong schema":      {signedWebhook("exness", exnessSecret, []byte(`{"schema_version":"0.9","events":[]}`), now), http.StatusBadRequest},
	}
	for name, tc := range cases {
		resp := testRequest(app, tc.req)
		if resp.StatusCode != tc.want {
			t.Errorf("%s: status %d, want %d", name, resp.StatusCode, tc.want)
		}
	}
}

func adminRequest(t *testing.T, method, path string, body []byte, token string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req
}

func TestStatementUpload(t *testing.T) {
	app := setupTestApp(t)
	st := []byte(`{"schema_version":"1.0","statement_date":"2026-10-22","clients":[],"accounts":[],
		"trades":[{"ticket":"T-1","account_number":"1","symbol":"EURUSD","lots":"1","close_time":"2026-10-22T10:00:00Z","rebate_amount":"8","rebate_currency":"USD"}],
		"clawbacks":[],"totals":{"trade_count":1,"clawback_count":0,"rebate_total_usd":"8","clawback_total_usd":"0"}}`)

	resp := testRequest(app, adminRequest(t, "POST", "/api/v1/brokers/exness/statements", st, testKeys.AdminToken(t)))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin upload: %d", resp.StatusCode)
	}
	if res := decodeResult(t, resp); res.Accepted != 1 {
		t.Fatalf("result %+v", res)
	}

	bad := bytes.Replace(st, []byte(`"rebate_total_usd":"8"`), []byte(`"rebate_total_usd":"9"`), 1)
	if resp := testRequest(app, adminRequest(t, "POST", "/api/v1/brokers/exness/statements", bad, testKeys.AdminToken(t))); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("totals mismatch: %d", resp.StatusCode)
	}
	if resp := testRequest(app, adminRequest(t, "POST", "/api/v1/brokers/fxpro/statements", st, testKeys.AdminToken(t))); resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown broker: %d", resp.StatusCode)
	}
}

func TestPullWithoutSource(t *testing.T) {
	app := setupTestApp(t)
	resp := testRequest(app, adminRequest(t, "POST", "/api/v1/brokers/exness/statements/pull?date=2026-10-22", nil, testKeys.AdminToken(t)))
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestAdminRoutesRequireAdmin(t *testing.T) {
	app := setupTestApp(t)
	routes := []struct{ method, path string }{
		{"POST", "/api/v1/brokers/reports/csv"},
		{"POST", "/api/v1/brokers/exness/statements"},
		{"POST", "/api/v1/brokers/exness/statements/pull?date=2026-10-22"},
		{"GET", "/api/v1/brokers/exness/partners"},
	}
	for _, r := range routes {
		for name, token := range map[string]string{"no token": "", "user token": testKeys.UserToken(t)} {
			resp := testRequest(app, adminRequest(t, r.method, r.path, nil, token))
			if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
				t.Errorf("%s %s with %s: status %d", r.method, r.path, name, resp.StatusCode)
			}
		}
	}

	resp := testRequest(app, adminRequest(t, "GET", "/api/v1/brokers/exness/partners", nil, testKeys.AdminToken(t)))
	if resp.StatusCode != http.StatusOK {
		t.Errorf("admin partners: %d", resp.StatusCode)
	}
	// An admin passes auth and reaches CSV validation (no form data -> 400).
	if resp := testRequest(app, adminRequest(t, "POST", "/api/v1/brokers/reports/csv", nil, testKeys.AdminToken(t))); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("admin csv: status %d, want 400", resp.StatusCode)
	}
}
