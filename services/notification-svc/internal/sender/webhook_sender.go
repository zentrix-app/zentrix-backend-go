package sender

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

const (
	defaultWebhookTimeout = 10 * time.Second
	maxWebhookRespBytes   = 64 * 1024
	maxDiscordContentLen  = 1990
)

// WebhookDialect identifies the target webhook JSON/text schema.
type WebhookDialect string

const (
	DialectDiscord WebhookDialect = "discord"
	DialectSlack   WebhookDialect = "slack"
	DialectLark    WebhookDialect = "lark"
	DialectNtfy    WebhookDialect = "ntfy"
)

// WebhookSender defines the interface for delivering alert messages via an HTTP webhook (e.g., Discord, Slack, Lark, ntfy).
type WebhookSender interface {
	SendMessage(ctx context.Context, text string) error
}

type webhookPayload struct {
	Content string `json:"content"`
}

// HTTPWebhookSender dispatches alert messages to a configurable webhook endpoint.
type HTTPWebhookSender struct {
	webhookURL string
	dialect    WebhookDialect
	client     *http.Client
	logger     logger.Logger
}

// WebhookOption configures an HTTPWebhookSender.
type WebhookOption func(*HTTPWebhookSender)

// WithWebhookHTTPClient overrides the default net/http Client.
func WithWebhookHTTPClient(client *http.Client) WebhookOption {
	return func(s *HTTPWebhookSender) {
		if client != nil {
			s.client = client
		}
	}
}

// WithWebhookDialect overrides the default Discord payload dialect.
func WithWebhookDialect(dialect WebhookDialect) WebhookOption {
	return func(s *HTTPWebhookSender) {
		if normalized := WebhookDialect(strings.ToLower(strings.TrimSpace(string(dialect)))); normalized != "" {
			s.dialect = normalized
		}
	}
}

// NewHTTPWebhookSender initializes an HTTPWebhookSender with sensible defaults.
func NewHTTPWebhookSender(webhookURL string, log logger.Logger, opts ...WebhookOption) *HTTPWebhookSender {
	s := &HTTPWebhookSender{
		webhookURL: strings.TrimSpace(webhookURL),
		dialect:    DialectDiscord,
		client:     &http.Client{Timeout: defaultWebhookTimeout},
		logger:     log,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// SendMessage posts a Markdown/plain-text alert to the configured webhook URL.
func (s *HTTPWebhookSender) SendMessage(ctx context.Context, text string) error {
	if ctx == nil {
		ctx = context.Background()
	}

	cleanURL := strings.TrimSpace(s.webhookURL)
	if cleanURL == "" {
		return errors.New("webhook URL is required")
	}

	cleanText := strings.TrimSpace(text)
	if cleanText == "" {
		return errors.New("message text cannot be empty")
	}
	bodyBytes, contentType, err := encodeWebhookPayload(s.dialect, cleanText)
	if err != nil {
		return fmt.Errorf("marshal webhook payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cleanURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return maskWebhookURL(fmt.Errorf("create webhook request: %w", err), cleanURL)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("User-Agent", "Zentrix-NotificationSvc/1.0")

	resp, err := s.client.Do(req)
	if err != nil {
		sanitizedErr := maskWebhookURL(err, cleanURL)
		if s.logger != nil {
			s.logger.WithContext(ctx).Error("webhook request execution failed", logger.Error(sanitizedErr))
		}
		return fmt.Errorf("execute webhook request: %w", sanitizedErr)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxWebhookRespBytes))
	if err != nil {
		return fmt.Errorf("read webhook response: %w", err)
	}

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		retryAfter := strings.TrimSpace(resp.Header.Get("Retry-After"))
		errMsg := strings.TrimSpace(string(respBytes))
		if retryAfter != "" {
			errMsg = fmt.Sprintf("%s (retry after %s)", errMsg, retryAfter)
		}
		if s.logger != nil {
			s.logger.WithContext(ctx).Error("webhook endpoint returned error",
				logger.Int("status_code", resp.StatusCode),
				logger.String("body", errMsg),
			)
		}
		return fmt.Errorf("webhook error (HTTP %d): %s", resp.StatusCode, errMsg)
	}

	if s.logger != nil {
		s.logger.WithContext(ctx).Info("webhook alert sent successfully")
	}
	return nil
}

func encodeWebhookPayload(dialect WebhookDialect, text string) ([]byte, string, error) {
	switch dialect {
	case DialectSlack:
		b, err := json.Marshal(map[string]string{"text": text})
		return b, "application/json", err
	case DialectLark:
		b, err := json.Marshal(map[string]interface{}{
			"msg_type": "text",
			"content":  map[string]string{"text": text},
		})
		return b, "application/json", err
	case DialectNtfy:
		return []byte(text), "text/plain; charset=utf-8", nil
	default: // DialectDiscord
		if len(text) > maxDiscordContentLen {
			text = text[:maxDiscordContentLen-3] + "..."
		}
		b, err := json.Marshal(webhookPayload{Content: text})
		return b, "application/json", err
	}
}

func maskWebhookURL(err error, rawURL string) error {
	if err == nil || rawURL == "" {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), rawURL, "[REDACTED_WEBHOOK_URL]"))
}

// MockWebhookSender records sent webhook messages in-memory for testing.
type MockWebhookSender struct {
	mu           sync.RWMutex
	logger       logger.Logger
	sentMessages []string
	shouldError  bool
	errToReturn  error
}

// NewMockWebhookSender initializes a MockWebhookSender.
func NewMockWebhookSender(log logger.Logger) *MockWebhookSender {
	return &MockWebhookSender{
		logger:       log,
		sentMessages: make([]string, 0),
	}
}

// SendMessage records the sent message or returns the configured injected error.
func (m *MockWebhookSender) SendMessage(ctx context.Context, text string) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.shouldError {
		if m.errToReturn != nil {
			return m.errToReturn
		}
		return errors.New("mock webhook sender error")
	}

	m.sentMessages = append(m.sentMessages, text)
	if m.logger != nil {
		m.logger.WithContext(ctx).Info("MockWebhookSender sent message")
	}
	return nil
}

// SentMessages returns a copy of recorded messages.
func (m *MockWebhookSender) SentMessages() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, len(m.sentMessages))
	copy(out, m.sentMessages)
	return out
}

// SetError configures error injection for testing.
func (m *MockWebhookSender) SetError(shouldErr bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.shouldError = shouldErr
	m.errToReturn = err
}
