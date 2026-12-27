package middleware

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func newObservedApp() (*echo.Echo, *observer.ObservedLogs) {
	core, logs := observer.New(zap.InfoLevel)
	log := logger.NewZapLogger(zap.New(core))
	e := echo.New()
	e.Use(RequestID(), Logger(log), ErrorLogger(log), Recover(log), Context())
	return e, logs
}

func statusLogged(logs *observer.ObservedLogs, msg string) []int64 {
	var out []int64
	for _, e := range logs.FilterMessage(msg).All() {
		out = append(out, e.ContextMap()["status_code"].(int64))
	}
	return out
}

func TestRecover_PanicBecomes500AndIsLogged(t *testing.T) {
	e, logs := newObservedApp()
	e.GET("/panic", func(c echo.Context) error { panic("nil deref") })

	req := httptest.NewRequest(http.MethodGet, "/panic", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	resp := rec.Result()

	if resp.StatusCode != http.StatusInternalServerError {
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
	e, logs := newObservedApp()
	e.GET("/missing", func(c echo.Context) error { return echo.ErrNotFound })
	e.GET("/boom", func(c echo.Context) error { return errors.New("db exploded") })

	for path, want := range map[string]int64{"/missing": 404, "/boom": 500} {
		logs.TakeAll()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if got := statusLogged(logs, "HTTP Request"); len(got) != 1 || got[0] != want {
			t.Errorf("%s: logged status %v, want %d", path, got, want)
		}
	}
}

func TestInternalError_HiddenFromClientButLogged(t *testing.T) {
	e, logs := newObservedApp()
	e.GET("/db", func(c echo.Context) error {
		return response.InternalError(c, "get wallet failed", errors.New(`pq: relation "wallets" does not exist`))
	})

	req := httptest.NewRequest(http.MethodGet, "/db", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	resp := rec.Result()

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
	e, _ := newObservedApp()
	e.GET("/", func(c echo.Context) error {
		return c.String(http.StatusOK, logger.RequestIDFromContext(c.Request().Context()))
	})

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set(HeaderXRequestID, "abc\nINFO forged log line")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	resp := rec.Result()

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

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set(HeaderXRequestID, "trace-123")
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	resp = rec.Result()

	body, _ = io.ReadAll(resp.Body)
	if string(body) != "trace-123" {
		t.Fatalf("valid request id not kept: %q", body)
	}
}

func TestGetRequestID(t *testing.T) {
	e := echo.New()

	var capturedID string
	e.Use(RequestID())
	e.GET("/check", func(c echo.Context) error {
		capturedID = GetRequestID(c)
		return c.String(http.StatusOK, capturedID)
	})

	req := httptest.NewRequest(http.MethodGet, "/check", nil)
	req.Header.Set(HeaderXRequestID, "test-corr-id-42")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	resp := rec.Result()

	if resp.StatusCode != http.StatusOK {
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

func TestLogger_ProbesAreLoggedOnlyWhenTheyFail(t *testing.T) {
	e, logs := newObservedApp()
	status := http.StatusOK
	e.GET("/health", func(c echo.Context) error { return c.NoContent(status) })
	e.GET("/health/:id", func(c echo.Context) error { return c.NoContent(http.StatusOK) })
	get := func(path string) {
		e.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))
	}

	get("/health")
	if logs.Len() != 0 {
		t.Fatalf("a passing probe was logged: %v", logs.All())
	}
	get("/health/1")
	status = http.StatusServiceUnavailable
	get("/health")
	if got := statusLogged(logs, "HTTP Request"); len(got) != 2 || got[0] != 200 || got[1] != 503 {
		t.Fatalf("logged statuses = %v, want the similar route and the failing probe", got)
	}
}

func TestErrorLogger_OnlyServerErrorsAreErrors(t *testing.T) {
	e, logs := newObservedApp()
	e.GET("/bad", func(c echo.Context) error { return echo.NewHTTPError(http.StatusBadRequest, "bad cursor") })
	e.GET("/boom", func(c echo.Context) error { return errors.New("db exploded") })
	for path, want := range map[string]zapcore.Level{"/bad": zap.InfoLevel, "/unknown": zap.InfoLevel, "/boom": zap.ErrorLevel} {
		logs.TakeAll()
		e.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))
		if got := logs.FilterMessage("HTTP Error").All(); len(got) != 1 || got[0].Level != want {
			t.Errorf("%s: %v, want one line at %s", path, got, want)
		}
	}
}
