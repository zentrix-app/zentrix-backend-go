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
	defaultTelegramBaseURL = "https://api.telegram.org"
	defaultTelegramTimeout = 10 * time.Second
	defaultParseMode       = "HTML"
	maxTelegramRespBytes   = 64 * 1024 // 64 KB limit for safety
)

// TelegramSender defines the interface for delivering messages via Telegram.
type TelegramSender interface {
	SendMessage(ctx context.Context, chatID string, text string) error
}

type telegramSendMessagePayload struct {
	ChatID    string `json:"chat_id"`
	Text      string `json:"text"`
	ParseMode string `json:"parse_mode,omitempty"`
}

type telegramAPIResponse struct {
	OK          bool            `json:"ok"`
	ErrorCode   int             `json:"error_code,omitempty"`
	Description string          `json:"description,omitempty"`
	Parameters  *telegramParams `json:"parameters,omitempty"`
}

type telegramParams struct {
	RetryAfter int `json:"retry_after,omitempty"`
}

// HTTPTelegramSender dispatches alerts to Telegram Bot API using net/http.
type HTTPTelegramSender struct {
	botToken   string
	apiBaseURL string
	client     *http.Client
	parseMode  string
	logger     logger.Logger
}

// TelegramOption configures an HTTPTelegramSender.
type TelegramOption func(*HTTPTelegramSender)

// WithBaseURL overrides the default Telegram API base URL (essential for httptest.Server).
func WithBaseURL(url string) TelegramOption {
	return func(s *HTTPTelegramSender) {
		s.apiBaseURL = strings.TrimRight(strings.TrimSpace(url), "/")
	}
}

// WithHTTPClient overrides the default net/http Client.
func WithHTTPClient(client *http.Client) TelegramOption {
	return func(s *HTTPTelegramSender) {
		if client != nil {
			s.client = client
		}
	}
}

// WithParseMode overrides the default parse mode ("HTML").
func WithParseMode(parseMode string) TelegramOption {
	return func(s *HTTPTelegramSender) {
		s.parseMode = parseMode
	}
}

// NewHTTPTelegramSender initializes an HTTPTelegramSender with sensible defaults.
func NewHTTPTelegramSender(botToken string, log logger.Logger, opts ...TelegramOption) *HTTPTelegramSender {
	s := &HTTPTelegramSender{
		botToken:   strings.TrimSpace(botToken),
		apiBaseURL: defaultTelegramBaseURL,
		client:     &http.Client{Timeout: defaultTelegramTimeout},
		parseMode:  defaultParseMode,
		logger:     log,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// SendMessage delivers a message to the specified Telegram chatID.
func (s *HTTPTelegramSender) SendMessage(ctx context.Context, chatID string, text string) error {
	if ctx == nil {
		ctx = context.Background()
	}

	cleanToken := strings.TrimSpace(s.botToken)
	if cleanToken == "" {
		return errors.New("telegram bot token is required")
	}

	cleanChatID := strings.TrimSpace(chatID)
	if cleanChatID == "" {
		return errors.New("recipient chat ID cannot be empty")
	}

	cleanText := strings.TrimSpace(text)
	if cleanText == "" {
		return errors.New("message text cannot be empty")
	}

	payload := telegramSendMessagePayload{
		ChatID:    cleanChatID,
		Text:      cleanText,
		ParseMode: s.parseMode,
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal telegram payload: %w", err)
	}

	apiURL := fmt.Sprintf("%s/bot%s/sendMessage", s.apiBaseURL, cleanToken)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return maskToken(fmt.Errorf("create telegram request: %w", err), cleanToken)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		sanitizedErr := maskToken(err, cleanToken)
		if s.logger != nil {
			s.logger.WithContext(ctx).Error("telegram request execution failed",
				logger.String("chat_id", cleanChatID),
				logger.Error(sanitizedErr),
			)
		}
		return fmt.Errorf("execute telegram request: %w", sanitizedErr)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxTelegramRespBytes))
	if err != nil {
		return fmt.Errorf("read telegram response: %w", err)
	}

	var apiResp telegramAPIResponse
	if err := json.Unmarshal(respBytes, &apiResp); err != nil {
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("telegram API error (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
		}
		return fmt.Errorf("unmarshal telegram response: %w", err)
	}

	if resp.StatusCode != http.StatusOK || !apiResp.OK {
		errMsg := apiResp.Description
		if errMsg == "" {
			errMsg = strings.TrimSpace(string(respBytes))
		}
		if apiResp.Parameters != nil && apiResp.Parameters.RetryAfter > 0 {
			errMsg = fmt.Sprintf("%s (retry after %d seconds)", errMsg, apiResp.Parameters.RetryAfter)
		}
		if s.logger != nil {
			s.logger.WithContext(ctx).Error("telegram api returned error",
				logger.String("chat_id", cleanChatID),
				logger.Int("status_code", resp.StatusCode),
				logger.Int("error_code", apiResp.ErrorCode),
				logger.String("description", apiResp.Description),
			)
		}
		return fmt.Errorf("telegram API error (HTTP %d, code %d): %s", resp.StatusCode, apiResp.ErrorCode, errMsg)
	}

	if s.logger != nil {
		s.logger.WithContext(ctx).Info("telegram message sent successfully",
			logger.String("chat_id", cleanChatID),
		)
	}
	return nil
}

// maskToken removes raw bot token strings from error messages to prevent credential leaks.
func maskToken(err error, token string) error {
	if err == nil || token == "" {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), token, "[REDACTED]"))
}

// TelegramRecord captures sent message parameters for test verification.
type TelegramRecord struct {
	ChatID string
	Text   string
}

// MockTelegramSender records sent messages in-memory and allows error injection.
type MockTelegramSender struct {
	mu           sync.RWMutex
	logger       logger.Logger
	sentMessages []TelegramRecord
	shouldError  bool
	errToReturn  error
}

// NewMockTelegramSender initializes a MockTelegramSender.
func NewMockTelegramSender(log logger.Logger) *MockTelegramSender {
	return &MockTelegramSender{
		logger:       log,
		sentMessages: make([]TelegramRecord, 0),
	}
}

// SendMessage records the sent message or returns the configured injected error.
func (m *MockTelegramSender) SendMessage(ctx context.Context, chatID string, text string) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.shouldError {
		if m.errToReturn != nil {
			return m.errToReturn
		}
		return errors.New("mock telegram sender error")
	}

	m.sentMessages = append(m.sentMessages, TelegramRecord{
		ChatID: chatID,
		Text:   text,
	})

	if m.logger != nil {
		m.logger.WithContext(ctx).Info("MockTelegramSender sent message",
			logger.String("chat_id", chatID),
		)
	}
	return nil
}

// GetSentMessages returns a thread-safe copy of all recorded messages.
func (m *MockTelegramSender) GetSentMessages() []TelegramRecord {
	m.mu.RLock()
	defer m.mu.RUnlock()

	res := make([]TelegramRecord, len(m.sentMessages))
	copy(res, m.sentMessages)
	return res
}

// LastMessage returns the most recent message, or false if no messages have been sent.
func (m *MockTelegramSender) LastMessage() (TelegramRecord, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if len(m.sentMessages) == 0 {
		return TelegramRecord{}, false
	}
	return m.sentMessages[len(m.sentMessages)-1], true
}

// Count returns the number of recorded messages.
func (m *MockTelegramSender) Count() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.sentMessages)
}

// SetError enables error injection on SendMessage.
func (m *MockTelegramSender) SetError(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.shouldError = true
	m.errToReturn = err
}

// ClearError disables error injection.
func (m *MockTelegramSender) ClearError() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.shouldError = false
	m.errToReturn = nil
}

// Reset clears all recorded messages and error states.
func (m *MockTelegramSender) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sentMessages = make([]TelegramRecord, 0)
	m.shouldError = false
	m.errToReturn = nil
}

var _ TelegramSender = (*HTTPTelegramSender)(nil)
var _ TelegramSender = (*MockTelegramSender)(nil)
