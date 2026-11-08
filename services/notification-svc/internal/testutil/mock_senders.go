package testutil

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/sender"
)

// Re-export sender types for test convenience.
type SentMailRecord = sender.SentRecord
type SentTelegramRecord = sender.TelegramRecord

// MockSenders bundles both Email and Telegram mocks with synchronization utilities.
type MockSenders struct {
	mu          sync.RWMutex
	Email       *sender.MockEmailSender
	Telegram    *sender.MockTelegramSender
	emailNotify chan SentMailRecord
	tgNotify    chan SentTelegramRecord
}

// NewMockSenders initializes a new bundled mock sender.
func NewMockSenders() *MockSenders {
	return &MockSenders{
		Email:       sender.NewMockEmailSender(nil),
		Telegram:    sender.NewMockTelegramSender(nil),
		emailNotify: make(chan SentMailRecord, 100),
		tgNotify:    make(chan SentTelegramRecord, 100),
	}
}

// SendEmail dispatches to the underlying MockEmailSender and notifies listeners.
func (m *MockSenders) SendEmail(ctx context.Context, to, subject, htmlBody, textBody string) error {
	err := m.Email.SendEmail(ctx, to, subject, htmlBody, textBody)
	if err == nil {
		select {
		case m.emailNotify <- SentMailRecord{To: to, Subject: subject, HTMLBody: htmlBody, TextBody: textBody}:
		default:
		}
	}
	return err
}

// SendMessage dispatches to the underlying MockTelegramSender and notifies listeners.
func (m *MockSenders) SendMessage(ctx context.Context, chatID string, text string) error {
	err := m.Telegram.SendMessage(ctx, chatID, text)
	if err == nil {
		select {
		case m.tgNotify <- SentTelegramRecord{ChatID: chatID, Text: text}:
		default:
		}
	}
	return err
}

// WaitForEmail waits until at least one email is received or timeout expires.
func (m *MockSenders) WaitForEmail(timeout time.Duration) (*SentMailRecord, error) {
	select {
	case record := <-m.emailNotify:
		return &record, nil
	case <-time.After(timeout):
		return nil, fmt.Errorf("timeout waiting for email after %v", timeout)
	}
}

// WaitForTelegram waits until at least one Telegram message is received or timeout expires.
func (m *MockSenders) WaitForTelegram(timeout time.Duration) (*SentTelegramRecord, error) {
	select {
	case record := <-m.tgNotify:
		return &record, nil
	case <-time.After(timeout):
		return nil, fmt.Errorf("timeout waiting for telegram message after %v", timeout)
	}
}

// Reset clears all recorded messages and drains notification channels.
func (m *MockSenders) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Email.Reset()
	m.Telegram.Reset()

	for len(m.emailNotify) > 0 {
		<-m.emailNotify
	}
	for len(m.tgNotify) > 0 {
		<-m.tgNotify
	}
}

// Verify interface compliance at compile time.
var _ sender.EmailSender = (*MockSenders)(nil)
var _ sender.TelegramSender = (*MockSenders)(nil)
