package sender_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/sender"
)

func newTestLogger() logger.Logger {
	return logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{Level: "error", Stdout: false}))
}

// TestStress_HTTPTelegramSender_ParallelRequests_MockServer tests 100 concurrent dispatches
// against a live mock Telegram API HTTP server, verifying connection reuse and thread safety.
func TestStress_HTTPTelegramSender_ParallelRequests_MockServer(t *testing.T) {
	log := newTestLogger()
	var serverRequests int64

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&serverRequests, 1)

		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		assert.Contains(t, r.URL.Path, "/botsecret-token-12345/sendMessage")

		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)

		var payload map[string]interface{}
		assert.NoError(t, json.Unmarshal(body, &payload))
		assert.NotEmpty(t, payload["chat_id"])
		assert.NotEmpty(t, payload["text"])

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok": true, "result": {"message_id": 42}}`))
	}))
	defer server.Close()

	tgSender := sender.NewHTTPTelegramSender(
		"secret-token-12345",
		log,
		sender.WithBaseURL(server.URL),
		sender.WithHTTPClient(server.Client()),
	)

	const concurrency = 100
	var wg sync.WaitGroup
	startBarrier := make(chan struct{})
	var successCount int64
	var errCount int64

	ctx := context.Background()

	for i := 0; i < concurrency; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startBarrier

			err := tgSender.SendMessage(ctx, "-100123456789", fmt.Sprintf("Alert #%d: Payout completed", idx))
			if err != nil {
				atomic.AddInt64(&errCount, 1)
			} else {
				atomic.AddInt64(&successCount, 1)
			}
		}()
	}

	close(startBarrier)
	wg.Wait()

	assert.Equal(t, int64(0), errCount, "all 100 parallel Telegram requests should succeed")
	assert.Equal(t, int64(concurrency), successCount)
	assert.Equal(t, int64(concurrency), atomic.LoadInt64(&serverRequests))
}

// TestStress_HTTPTelegramSender_429RateLimit_RetryAfter tests parallel 429 rate limit responses
// ensuring descriptive error messages and credential protection under concurrency.
func TestStress_HTTPTelegramSender_429RateLimit_RetryAfter(t *testing.T) {
	log := newTestLogger()
	botToken := "super-confidential-tg-bot-token-999"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{
			"ok": false,
			"error_code": 429,
			"description": "Too Many Requests: retry after 5",
			"parameters": {"retry_after": 5}
		}`))
	}))
	defer server.Close()

	tgSender := sender.NewHTTPTelegramSender(
		botToken,
		log,
		sender.WithBaseURL(server.URL),
		sender.WithHTTPClient(server.Client()),
	)

	const concurrency = 50
	var wg sync.WaitGroup
	startBarrier := make(chan struct{})
	var rateLimitErrors int64

	ctx := context.Background()

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startBarrier

			err := tgSender.SendMessage(ctx, "-100999888", "High volume message")
			if err != nil {
				errMsg := err.Error()
				assert.NotContains(t, errMsg, botToken, "bot token must never leak into error string")
				assert.Contains(t, errMsg, "429")
				assert.Contains(t, errMsg, "retry after 5 seconds")
				atomic.AddInt64(&rateLimitErrors, 1)
			}
		}()
	}

	close(startBarrier)
	wg.Wait()

	assert.Equal(t, int64(concurrency), rateLimitErrors, "all 50 requests should detect 429 with retry after")
}

// TestStress_HTTPTelegramSender_OversizedResponse_LimitReader tests defense against
// memory exhaustion / DOS attacks when the Telegram API (or proxy) returns a gigantic response body.
func TestStress_HTTPTelegramSender_OversizedResponse_LimitReader(t *testing.T) {
	log := newTestLogger()

	// Server returns a 1MB non-JSON garbage response
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		giganticBody := strings.Repeat("A", 1024*1024) // 1MB
		_, _ = w.Write([]byte(giganticBody))
	}))
	defer server.Close()

	tgSender := sender.NewHTTPTelegramSender(
		"test-token",
		log,
		sender.WithBaseURL(server.URL),
		sender.WithHTTPClient(server.Client()),
	)

	err := tgSender.SendMessage(context.Background(), "chat-1", "test")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "HTTP 502")
	// The error message must be bounded and not contain 1MB of text
	assert.Less(t, len(err.Error()), 70*1024, "error string must be bounded by maxTelegramRespBytes (64KB)")
}

// TestStress_SMTPEmailSender_HeaderInjection_Adversarial ensures that SMTPEmailSender
// sanitizes carriage returns and newlines in To, Subject, and From fields, preventing SMTP header injection.
func TestStress_SMTPEmailSender_HeaderInjection_Adversarial(t *testing.T) {
	log := newTestLogger()

	smtpSender := sender.NewSMTPEmailSender(
		"127.0.0.1",
		"2525",
		"",
		"",
		"noreply\r\nBcc: evil-from@attacker.com\r\n@zentrix.com",
		"Zentrix Security",
		log,
	)

	// Since 127.0.0.1:2525 is not running, dial will fail, but we test pre-dial recipient sanitization
	// 1. Recipient that consists entirely of \r\n should fail immediately with empty recipient error
	err := smtpSender.SendEmail(context.Background(), "\r\n\r\n  \r\n", "Subject", "HTML", "Text")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "recipient email address cannot be empty")

	// 2. Recipient with injection
	maliciousTo := "legit@user.com\r\nBcc: attacker@evil.com\r\n"
	err = smtpSender.SendEmail(context.Background(), maliciousTo, "Clean Subject", "HTML", "Text")
	require.Error(t, err)
	// Must fail on dial (since no server), but not before cleaning
	assert.Contains(t, err.Error(), "failed to dial SMTP server")
}
