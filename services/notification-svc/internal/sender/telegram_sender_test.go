package sender_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/sender"
)

func TestHTTPTelegramSender_Success(t *testing.T) {
	expectedToken := "123456:TEST_BOT_TOKEN"
	expectedChatID := "-1001987654321"
	expectedText := "<b>[ALERT] High Severity: Timeout</b>"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST, got %s", r.Method)
		}
		expectedPath := "/bot" + expectedToken + "/sendMessage"
		if r.URL.Path != expectedPath {
			t.Errorf("expected path %s, got %s", expectedPath, r.URL.Path)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("expected application/json content-type, got %s", ct)
		}

		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("failed to decode request body: %v", err)
		}

		if body["chat_id"] != expectedChatID {
			t.Errorf("expected chat_id %s, got %v", expectedChatID, body["chat_id"])
		}
		if body["text"] != expectedText {
			t.Errorf("expected text %s, got %v", expectedText, body["text"])
		}
		if body["parse_mode"] != "HTML" {
			t.Errorf("expected parse_mode HTML, got %v", body["parse_mode"])
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok": true, "result": {"message_id": 42}}`))
	}))
	defer server.Close()

	ts := sender.NewHTTPTelegramSender(expectedToken, nil, sender.WithBaseURL(server.URL))
	err := ts.SendMessage(context.Background(), expectedChatID, expectedText)
	if err != nil {
		t.Fatalf("expected SendMessage to succeed, got error: %v", err)
	}
}

func TestHTTPTelegramSender_ValidationErrors(t *testing.T) {
	ts := sender.NewHTTPTelegramSender("test-token", nil)

	tests := []struct {
		name    string
		token   string
		chatID  string
		text    string
		wantErr string
	}{
		{
			name:    "empty bot token",
			token:   "",
			chatID:  "-1001",
			text:    "hello",
			wantErr: "telegram bot token is required",
		},
		{
			name:    "empty chat id",
			token:   "token",
			chatID:  "",
			text:    "hello",
			wantErr: "recipient chat ID cannot be empty",
		},
		{
			name:    "whitespace chat id",
			token:   "token",
			chatID:  "   ",
			text:    "hello",
			wantErr: "recipient chat ID cannot be empty",
		},
		{
			name:    "empty text",
			token:   "token",
			chatID:  "-1001",
			text:    "",
			wantErr: "message text cannot be empty",
		},
		{
			name:    "whitespace text",
			token:   "token",
			chatID:  "-1001",
			text:    "   \n\t ",
			wantErr: "message text cannot be empty",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := ts
			if tc.token != "test-token" {
				s = sender.NewHTTPTelegramSender(tc.token, nil)
			}
			err := s.SendMessage(context.Background(), tc.chatID, tc.text)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("expected error %q to contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestHTTPTelegramSender_TelegramAPIErrors(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		respBody   string
		wantErr    string
	}{
		{
			name:       "chat not found 400",
			statusCode: http.StatusBadRequest,
			respBody:   `{"ok": false, "error_code": 400, "description": "Bad Request: chat not found"}`,
			wantErr:    "Bad Request: chat not found",
		},
		{
			name:       "unauthorized 401",
			statusCode: http.StatusUnauthorized,
			respBody:   `{"ok": false, "error_code": 401, "description": "Unauthorized"}`,
			wantErr:    "Unauthorized",
		},
		{
			name:       "rate limit 429 with retry_after",
			statusCode: http.StatusTooManyRequests,
			respBody:   `{"ok": false, "error_code": 429, "description": "Too Many Requests: retry after 20", "parameters": {"retry_after": 20}}`,
			wantErr:    "retry after 20 seconds",
		},
		{
			name:       "upstream gateway 502 non-json",
			statusCode: http.StatusBadGateway,
			respBody:   `<html>502 Bad Gateway</html>`,
			wantErr:    "HTTP 502",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.statusCode)
				_, _ = w.Write([]byte(tc.respBody))
			}))
			defer server.Close()

			ts := sender.NewHTTPTelegramSender("test-token", nil, sender.WithBaseURL(server.URL))
			err := ts.SendMessage(context.Background(), "-100123", "test alert")
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("expected error %q to contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestHTTPTelegramSender_TokenRedaction(t *testing.T) {
	secretToken := "secret-token-that-must-never-leak-998877"

	// Point to an unreachable address to trigger a connection error
	ts := sender.NewHTTPTelegramSender(secretToken, nil, sender.WithBaseURL("http://127.0.0.1:59999"))
	err := ts.SendMessage(context.Background(), "-1001", "hello")
	if err == nil {
		t.Fatalf("expected connection error, got nil")
	}

	if strings.Contains(err.Error(), secretToken) {
		t.Fatalf("CRITICAL SECURITY FLAW: Secret bot token was found in error message: %s", err.Error())
	}
	if !strings.Contains(err.Error(), "[REDACTED]") {
		t.Errorf("expected error to contain '[REDACTED]', got: %s", err.Error())
	}
}

func TestHTTPTelegramSender_CustomOptions(t *testing.T) {
	customMode := "MarkdownV2"
	var receivedParseMode string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if pm, ok := body["parse_mode"].(string); ok {
			receivedParseMode = pm
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok": true}`))
	}))
	defer server.Close()

	customClient := &http.Client{Timeout: 5 * time.Second}
	ts := sender.NewHTTPTelegramSender("tok", nil,
		sender.WithBaseURL(server.URL),
		sender.WithHTTPClient(customClient),
		sender.WithParseMode(customMode),
	)

	err := ts.SendMessage(context.Background(), "chat-1", "text")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if receivedParseMode != customMode {
		t.Errorf("expected parse_mode %s, got %s", customMode, receivedParseMode)
	}
}

func TestHTTPTelegramSender_ContextCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(50 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ts := sender.NewHTTPTelegramSender("token", nil, sender.WithBaseURL(server.URL))
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately

	err := ts.SendMessage(ctx, "chat-1", "text")
	if err == nil {
		t.Fatalf("expected context cancellation error, got nil")
	}
	if !errors.Is(err, context.Canceled) && !strings.Contains(err.Error(), "context canceled") {
		t.Errorf("expected context.Canceled error, got: %v", err)
	}
}

func TestMockTelegramSender_RecordAndQuery(t *testing.T) {
	mock := sender.NewMockTelegramSender(nil)

	if mock.Count() != 0 {
		t.Errorf("expected 0 messages, got %d", mock.Count())
	}
	if _, ok := mock.LastMessage(); ok {
		t.Errorf("expected false for LastMessage on empty mock")
	}

	_ = mock.SendMessage(context.Background(), "chat-1", "msg 1")
	_ = mock.SendMessage(context.Background(), "chat-2", "msg 2")

	if mock.Count() != 2 {
		t.Fatalf("expected 2 messages, got %d", mock.Count())
	}

	msgs := mock.GetSentMessages()
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages in slice, got %d", len(msgs))
	}
	if msgs[0].ChatID != "chat-1" || msgs[0].Text != "msg 1" {
		t.Errorf("unexpected first message: %+v", msgs[0])
	}
	if msgs[1].ChatID != "chat-2" || msgs[1].Text != "msg 2" {
		t.Errorf("unexpected second message: %+v", msgs[1])
	}

	last, ok := mock.LastMessage()
	if !ok || last.ChatID != "chat-2" {
		t.Errorf("unexpected last message: %+v", last)
	}
}

func TestMockTelegramSender_ConcurrencyRaceFree(t *testing.T) {
	mock := sender.NewMockTelegramSender(nil)
	goroutines := 20
	iterations := 25
	var wg sync.WaitGroup

	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func(gid int) {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				_ = mock.SendMessage(context.Background(), "-100", "alert")
				_ = mock.Count()
				_ = mock.GetSentMessages()
			}
		}(i)
	}
	wg.Wait()

	expectedTotal := goroutines * iterations
	if mock.Count() != expectedTotal {
		t.Errorf("expected %d messages recorded, got %d", expectedTotal, mock.Count())
	}
}

func TestMockTelegramSender_ErrorInjectionAndReset(t *testing.T) {
	mock := sender.NewMockTelegramSender(nil)
	customErr := errors.New("simulated telegram API 500")

	mock.SetError(customErr)
	err := mock.SendMessage(context.Background(), "chat-1", "msg")
	if !errors.Is(err, customErr) {
		t.Errorf("expected injected error %v, got %v", customErr, err)
	}
	if mock.Count() != 0 {
		t.Errorf("expected 0 recorded messages during error injection, got %d", mock.Count())
	}

	mock.ClearError()
	err = mock.SendMessage(context.Background(), "chat-1", "msg")
	if err != nil {
		t.Fatalf("expected send to succeed after ClearError, got %v", err)
	}
	if mock.Count() != 1 {
		t.Errorf("expected 1 recorded message, got %d", mock.Count())
	}

	mock.Reset()
	if mock.Count() != 0 {
		t.Errorf("expected 0 messages after Reset, got %d", mock.Count())
	}
}

func TestMockTelegramSender_ContextCancellation(t *testing.T) {
	mock := sender.NewMockTelegramSender(nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := mock.SendMessage(ctx, "chat-1", "msg")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("expected context.Canceled, got %v", err)
	}
}
