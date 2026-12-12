package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
)

type fakeModule struct {
	name       string
	startErr   error
	stopErr    error
	log        *callLog
	echo       chan *echo.Echo
	workerUp   chan struct{}
	workerDone chan struct{}
}

type callLog struct {
	mu    sync.Mutex
	calls []string
}

func (l *callLog) add(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, s)
}

func (l *callLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.calls, ",")
}

// lifecycle drops worker exits, which race with Stop by design.
func (l *callLog) lifecycle() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, c := range l.calls {
		if !strings.HasPrefix(c, "worker-done:") {
			out = append(out, c)
		}
	}
	return strings.Join(out, ",")
}

func newFake(name string, log *callLog) *fakeModule {
	return &fakeModule{name: name, log: log, echo: make(chan *echo.Echo, 1), workerUp: make(chan struct{}), workerDone: make(chan struct{})}
}

func (m *fakeModule) Name() string { return m.name }

func (m *fakeModule) Mount(e *echo.Echo) {
	m.log.add("mount:" + m.name)
	e.GET("/"+m.name, func(c echo.Context) error { return c.String(http.StatusOK, m.name) })
	m.echo <- e
}

func (m *fakeModule) Start(ctx context.Context) error {
	m.log.add("start:" + m.name)
	if m.startErr != nil {
		return m.startErr
	}
	go func() {
		close(m.workerUp)
		<-ctx.Done()
		m.log.add("worker-done:" + m.name)
		close(m.workerDone)
	}()
	return nil
}

func (m *fakeModule) Stop(context.Context) error {
	m.log.add("stop:" + m.name)
	return m.stopErr
}

func listenAddr(t *testing.T, e *echo.Echo) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if a := e.ListenerAddr(); a != nil {
			return a.String()
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("server never listened")
	return ""
}

func get(t *testing.T, url string) string {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 64)
	n, _ := resp.Body.Read(buf)
	return string(buf[:n])
}

func TestRunServesModulesAndStopsInReverse(t *testing.T) {
	log := &callLog{}
	a, b := newFake("a", log), newFake("b", log)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, Config{Addr: "127.0.0.1:0"}, a, b) }()

	addr := listenAddr(t, <-a.echo)
	<-b.echo
	<-a.workerUp
	<-b.workerUp
	for _, name := range []string{"a", "b"} {
		if got := get(t, "http://"+addr+"/"+name); got != name {
			t.Fatalf("GET /%s = %q", name, got)
		}
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := log.lifecycle(); got != "mount:a,mount:b,start:a,start:b,stop:b,stop:a" {
		t.Fatalf("call order = %s", got)
	}
	for _, m := range []*fakeModule{a, b} {
		select {
		case <-m.workerDone:
		case <-time.After(5 * time.Second):
			t.Fatalf("worker %s never saw cancellation", m.name)
		}
	}
}

func TestRunStopsStartedModulesWhenStartFails(t *testing.T) {
	log := &callLog{}
	a, b := newFake("a", log), newFake("b", log)
	b.startErr = errors.New("boom")
	err := Run(context.Background(), Config{Addr: "127.0.0.1:0"}, a, b)
	if err == nil || !strings.Contains(err.Error(), "start b: boom") {
		t.Fatalf("err = %v", err)
	}
	// The failed module cleans up after itself; only started ones are stopped.
	if got := log.lifecycle(); got != "mount:a,mount:b,start:a,start:b,stop:a" {
		t.Fatalf("call order = %s", got)
	}
}

func TestRunReturnsServerErrorAndStopsModules(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()

	log := &callLog{}
	a := newFake("a", log)
	a.stopErr = errors.New("flush failed")
	err = Run(context.Background(), Config{Addr: busy.Addr().String()}, a)
	if err == nil || !strings.Contains(err.Error(), "http server") || !strings.Contains(err.Error(), "stop a: flush failed") {
		t.Fatalf("err = %v", err)
	}
	if got := log.lifecycle(); got != "mount:a,start:a,stop:a" {
		t.Fatalf("call order = %s", got)
	}
}

func TestNewServerCountsRecoveredPanics(t *testing.T) {
	m := telemetry.NewMetrics("test_svc")
	e := NewServer(Config{ReadBufferSize: 4096, RequestMetrics: m.Middleware()})
	if e.Server.MaxHeaderBytes != 4096 {
		t.Fatalf("MaxHeaderBytes = %d", e.Server.MaxHeaderBytes)
	}
	e.GET("/panic", func(echo.Context) error { panic("boom") })
	e.GET("/metrics", m.Handler)

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/panic", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("panic answered %d, want 500", rec.Code)
	}
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	want := `test_svc_http_request_duration_seconds_count{method="GET",route="/panic",status="500"} 1`
	if !strings.Contains(rec.Body.String(), want) {
		t.Fatalf("panic not counted; metrics:\n%s", rec.Body.String())
	}
}

func TestNewServerSetsSafeHTTPTimeoutsAndIPExtractor(t *testing.T) {
	e := NewServer(Config{})
	if e.Server.ReadHeaderTimeout != defaultReadHeaderTimeout {
		t.Fatalf("ReadHeaderTimeout = %v, want %v", e.Server.ReadHeaderTimeout, defaultReadHeaderTimeout)
	}
	if e.Server.ReadTimeout != defaultReadTimeout {
		t.Fatalf("ReadTimeout = %v, want %v", e.Server.ReadTimeout, defaultReadTimeout)
	}
	if e.Server.WriteTimeout != defaultWriteTimeout {
		t.Fatalf("WriteTimeout = %v, want %v", e.Server.WriteTimeout, defaultWriteTimeout)
	}
	if e.Server.IdleTimeout != defaultIdleTimeout {
		t.Fatalf("IdleTimeout = %v, want %v", e.Server.IdleTimeout, defaultIdleTimeout)
	}
	if e.IPExtractor == nil {
		t.Fatal("expected IPExtractor to be configured")
	}
}
