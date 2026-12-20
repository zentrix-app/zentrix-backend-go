package sender

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTPWebhookSender_SendMessage(t *testing.T) {
	var received webhookPayload
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", r.Method)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Fatalf("expected application/json, got %s", ct)
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	s := NewHTTPWebhookSender(srv.URL, nil)
	if err := s.SendMessage(context.Background(), "hello ops"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if received.Content != "hello ops" {
		t.Fatalf("expected 'hello ops', got %q", received.Content)
	}
}

func TestHTTPWebhookSender_TruncatesLongMessages(t *testing.T) {
	var received webhookPayload
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&received)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	s := NewHTTPWebhookSender(srv.URL, nil)
	longMsg := strings.Repeat("a", 2500)
	if err := s.SendMessage(context.Background(), longMsg); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(received.Content) != maxDiscordContentLen || !strings.HasSuffix(received.Content, "...") {
		t.Fatalf("expected truncated message of len %d, got len %d", maxDiscordContentLen, len(received.Content))
	}
}

func TestHTTPWebhookSender_RateLimitAndMasking(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"message":"You are being rate limited."}`))
	}))
	defer srv.Close()

	s := NewHTTPWebhookSender(srv.URL+"/secret-token", nil)
	err := s.SendMessage(context.Background(), "alert")
	if err == nil {
		t.Fatal("expected error on 429")
	}
	if !strings.Contains(err.Error(), "429") || !strings.Contains(err.Error(), "retry after 5") {
		t.Fatalf("unexpected error message: %v", err)
	}

	// Verify URL is masked on transport error
	badSender := NewHTTPWebhookSender("http://127.0.0.1:1/webhooks/super-secret-token", nil)
	if err := badSender.SendMessage(context.Background(), "alert"); err == nil {
		t.Fatal("expected connection error")
	} else if strings.Contains(err.Error(), "super-secret-token") {
		t.Fatalf("webhook secret leaked in error: %v", err)
	}
}

func TestHTTPWebhookSender_Dialects(t *testing.T) {
	tests := []struct {
		name            string
		dialect         WebhookDialect
		wantContentType string
		wantContains    string
	}{
		{name: "slack", dialect: DialectSlack, wantContentType: "application/json", wantContains: `"text":"hello"`},
		{name: "lark", dialect: DialectLark, wantContentType: "application/json", wantContains: `"msg_type":"text"`},
		{name: "ntfy", dialect: DialectNtfy, wantContentType: "text/plain; charset=utf-8", wantContains: "hello"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var gotCT, gotBody string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotCT = r.Header.Get("Content-Type")
				buf := make([]byte, 1024)
				n, _ := r.Body.Read(buf)
				gotBody = string(buf[:n])
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			s := NewHTTPWebhookSender(srv.URL, nil, WithWebhookDialect(tc.dialect))
			if err := s.SendMessage(context.Background(), "hello"); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if gotCT != tc.wantContentType {
				t.Fatalf("expected Content-Type %q, got %q", tc.wantContentType, gotCT)
			}
			if !strings.Contains(gotBody, tc.wantContains) {
				t.Fatalf("expected body %q to contain %q", gotBody, tc.wantContains)
			}
		})
	}
}
