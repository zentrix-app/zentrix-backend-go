package middleware

import (
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func newObservedApp() (*fiber.App, *observer.ObservedLogs) {
	core, logs := observer.New(zap.InfoLevel)
	log := logger.NewZapLogger(zap.New(core))
	app := fiber.New()
	app.Use(RequestID(), Logger(log), ErrorLogger(log), Recover(log), Context())
	return app, logs
}

func statusLogged(logs *observer.ObservedLogs, msg string) []int64 {
	var out []int64
	for _, e := range logs.FilterMessage(msg).All() {
		out = append(out, e.ContextMap()["status_code"].(int64))
	}
	return out
}

func TestRecover_PanicBecomes500AndIsLogged(t *testing.T) {
	app, logs := newObservedApp()
	app.Get("/panic", func(c *fiber.Ctx) error { panic("nil deref") })

	resp, err := app.Test(httptest.NewRequest("GET", "/panic", nil))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 500 {
		t.Fatalf("status = %d, want 500", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(body), "nil deref") {
		t.Fatalf("panic detail leaked to client: %s", body)
	}
	if logs.FilterMessage("panic recovered").Len() != 1 {
		t.Fatal("panic not logged")
	}
	if got := statusLogged(logs, "HTTP Error"); len(got) != 1 || got[0] != 500 {
		t.Fatalf("HTTP Error status = %v", got)
	}
}

func TestLogger_UsesStatusOfReturnedError(t *testing.T) {
	app, logs := newObservedApp()
	app.Get("/missing", func(c *fiber.Ctx) error { return fiber.ErrNotFound })
	app.Get("/boom", func(c *fiber.Ctx) error { return errors.New("db exploded") })

	for path, want := range map[string]int64{"/missing": 404, "/boom": 500} {
		logs.TakeAll()
		if _, err := app.Test(httptest.NewRequest("GET", path, nil)); err != nil {
			t.Fatal(err)
		}
		if got := statusLogged(logs, "HTTP Request"); len(got) != 1 || got[0] != want {
			t.Errorf("%s: logged status %v, want %d", path, got, want)
		}
	}
}

func TestInternalError_HiddenFromClientButLogged(t *testing.T) {
	app, logs := newObservedApp()
	app.Get("/db", func(c *fiber.Ctx) error {
		return response.InternalError(c, "get wallet failed", errors.New(`pq: relation "wallets" does not exist`))
	})

	resp, _ := app.Test(httptest.NewRequest("GET", "/db", nil))
	var body response.ResponseModel
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if body.Error == nil || strings.Contains(*body.Error, "relation") {
		t.Fatalf("internal error leaked: %+v", body.Error)
	}
	entries := logs.FilterMessage("HTTP Error").All()
	if len(entries) != 1 || !strings.Contains(entries[0].ContextMap()["error"].(string), "relation") {
		t.Fatalf("internal error not logged: %+v", entries)
	}
}

func TestRequestID_RejectsUnsafeClientValue(t *testing.T) {
	app, _ := newObservedApp()
	app.Get("/", func(c *fiber.Ctx) error {
		return c.SendString(logger.RequestIDFromContext(c.UserContext()))
	})

	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set(HeaderXRequestID, "abc\nINFO forged log line")
	resp, _ := app.Test(req)
	body, _ := io.ReadAll(resp.Body)
	if strings.ContainsAny(string(body), "\n ") || resp.Header.Get(HeaderXRequestID) != string(body) {
		t.Fatalf("request id not sanitized: %q", body)
	}
	parsed, err := uuid.Parse(string(body))
	if err != nil {
		t.Fatalf("generated request id is not valid uuid: %v", err)
	}
	if parsed.Version() != 7 {
		t.Fatalf("generated request id version = %d, want 7", parsed.Version())
	}

	req = httptest.NewRequest("GET", "/", nil)
	req.Header.Set(HeaderXRequestID, "trace-123")
	resp, _ = app.Test(req)
	body, _ = io.ReadAll(resp.Body)
	if string(body) != "trace-123" {
		t.Fatalf("valid request id not kept: %q", body)
	}
}

func TestGetRequestID(t *testing.T) {
	app := fiber.New()

	var capturedID string
	app.Use(RequestID())
	app.Get("/check", func(c *fiber.Ctx) error {
		capturedID = GetRequestID(c)
		return c.SendString(capturedID)
	})

	req := httptest.NewRequest("GET", "/check", nil)
	req.Header.Set(HeaderXRequestID, "test-corr-id-42")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if capturedID != "test-corr-id-42" {
		t.Fatalf("GetRequestID = %q, want test-corr-id-42", capturedID)
	}
}

func TestGenerateRequestID_ProducesValidUUIDv7(t *testing.T) {
	id := GenerateRequestID()
	parsed, err := uuid.Parse(id)
	if err != nil {
		t.Fatalf("GenerateRequestID() returned invalid UUID: %v", err)
	}
	if parsed.Version() != 7 {
		t.Fatalf("GenerateRequestID() version = %d, want 7", parsed.Version())
	}
}
