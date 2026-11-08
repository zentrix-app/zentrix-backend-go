package service_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/idempotency"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/sender"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
)

// TestChallenge_Concurrent_DuplicateEvents_Deduplication stress tests concurrent ProcessNotification
// calls with 150 goroutines across 5 unique event IDs (30 duplicate requests per ID).
// Verification Oracle: Exactly 5 notifications must be dispatched (1 per unique event ID).
func TestChallenge_Concurrent_DuplicateEvents_Deduplication(t *testing.T) {
	mockEmail := sender.NewMockEmailSender(nil)
	mockTg := sender.NewMockTelegramSender(nil)
	memDedup := idempotency.NewInMemoryDeduplicator(24*time.Hour, 10*time.Minute)
	defer memDedup.Close()

	svc := service.NewNotificationService(mockEmail, mockTg, memDedup, "-1001234567890", nil)

	const (
		numUniqueEvents = 5
		duplicatesPerID = 30
		totalGoroutines = numUniqueEvents * duplicatesPerID // 150 concurrent calls
	)

	var wg sync.WaitGroup
	startBarrier := make(chan struct{})

	var errCount int64

	for i := 0; i < numUniqueEvents; i++ {
		eventID := fmt.Sprintf("stress-evt-dup-%03d", i)
		recipient := fmt.Sprintf("user%d@zentrix.com", i)

		for j := 0; j < duplicatesPerID; j++ {
			wg.Add(1)
			go func(id, rcpt string) {
				defer wg.Done()
				<-startBarrier

				event := &contracts.NotificationEvent{
					ID:        id,
					Channel:   contracts.ChannelEmail,
					Template:  contracts.TemplateWalletOtp,
					Recipient: rcpt,
					Data: map[string]interface{}{
						"otp_code":        "777888",
						"expired_minutes": 10,
					},
				}

				if err := svc.ProcessNotification(context.Background(), event); err != nil {
					atomic.AddInt64(&errCount, 1)
				}
			}(eventID, recipient)
		}
	}

	// Release all 150 goroutines simultaneously
	close(startBarrier)
	wg.Wait()

	if errCount > 0 {
		t.Fatalf("expected 0 errors during concurrent deduplication, got %d", errCount)
	}

	sentMails := mockEmail.GetSentMails()
	if len(sentMails) != numUniqueEvents {
		t.Fatalf("concurrency oracle failure: expected exactly %d sent emails, got %d", numUniqueEvents, len(sentMails))
	}

	// Verify each unique recipient received exactly 1 mail
	recipientCounts := make(map[string]int)
	for _, m := range sentMails {
		recipientCounts[m.To]++
	}

	for i := 0; i < numUniqueEvents; i++ {
		expectedRcpt := fmt.Sprintf("user%d@zentrix.com", i)
		if count := recipientCounts[expectedRcpt]; count != 1 {
			t.Errorf("expected recipient %s to receive exactly 1 email, got %d", expectedRcpt, count)
		}
	}
}

// TestChallenge_Concurrent_HighVolume_MixedChannels stresses 200 concurrent requests
// across Email and Telegram channels with duplicate event IDs.
func TestChallenge_Concurrent_HighVolume_MixedChannels(t *testing.T) {
	mockEmail := sender.NewMockEmailSender(nil)
	mockTg := sender.NewMockTelegramSender(nil)
	memDedup := idempotency.NewInMemoryDeduplicator(24*time.Hour, 10*time.Minute)
	defer memDedup.Close()

	svc := service.NewNotificationService(mockEmail, mockTg, memDedup, "-100999888777", nil)

	const (
		numEmailEvents = 10
		numTgEvents    = 10
		duplicates     = 10
		// Total goroutines = 200
	)

	var wg sync.WaitGroup
	startBarrier := make(chan struct{})
	var errCount int64

	// Launch Email goroutines
	for i := 0; i < numEmailEvents; i++ {
		id := fmt.Sprintf("mixed-email-evt-%02d", i)
		rcpt := fmt.Sprintf("investor%d@zentrix.io", i)

		for j := 0; j < duplicates; j++ {
			wg.Add(1)
			go func(eventID, to string) {
				defer wg.Done()
				<-startBarrier

				evt := &contracts.NotificationEvent{
					ID:        eventID,
					Channel:   contracts.ChannelEmail,
					Template:  contracts.TemplatePayoutReceipt,
					Recipient: to,
					Data: map[string]interface{}{
						"amount":         "1000.00",
						"fee":            "1.00",
						"receive_amount": "999.00",
						"wallet_address": "0x1234567890abcdef",
						"tx_hash":        "0xabcdef1234567890",
					},
				}
				if err := svc.ProcessNotification(context.Background(), evt); err != nil {
					atomic.AddInt64(&errCount, 1)
				}
			}(id, rcpt)
		}
	}

	// Launch Telegram goroutines
	for i := 0; i < numTgEvents; i++ {
		id := fmt.Sprintf("mixed-tg-evt-%02d", i)
		chat := fmt.Sprintf("-100888000%02d", i)

		for j := 0; j < duplicates; j++ {
			wg.Add(1)
			go func(eventID, chatID string) {
				defer wg.Done()
				<-startBarrier

				evt := &contracts.NotificationEvent{
					ID:        eventID,
					Channel:   contracts.ChannelTelegram,
					Template:  contracts.TemplateAdminAlert,
					Recipient: chatID,
					Data: map[string]interface{}{
						"severity": "CRITICAL",
						"reason":   fmt.Sprintf("Stress event %s", eventID),
					},
				}
				if err := svc.ProcessNotification(context.Background(), evt); err != nil {
					atomic.AddInt64(&errCount, 1)
				}
			}(id, chat)
		}
	}

	close(startBarrier)
	wg.Wait()

	if errCount > 0 {
		t.Fatalf("expected 0 errors, got %d", errCount)
	}

	sentEmails := mockEmail.GetSentMails()
	sentTgMsgs := mockTg.GetSentMessages()

	if len(sentEmails) != numEmailEvents {
		t.Errorf("expected %d sent emails, got %d", numEmailEvents, len(sentEmails))
	}
	if len(sentTgMsgs) != numTgEvents {
		t.Errorf("expected %d sent telegram messages, got %d", numTgEvents, len(sentTgMsgs))
	}
}

// TestChallenge_EmptyEventID_DispatchesWithoutDeduplication verifies that when event.ID is empty,
// deduplication is bypassed and every notification is processed.
func TestChallenge_EmptyEventID_DispatchesWithoutDeduplication(t *testing.T) {
	mockEmail := sender.NewMockEmailSender(nil)
	memDedup := idempotency.NewInMemoryDeduplicator(24*time.Hour, 10*time.Minute)
	defer memDedup.Close()

	svc := service.NewNotificationService(mockEmail, nil, memDedup, "", nil)

	const count = 10
	for i := 0; i < count; i++ {
		event := &contracts.NotificationEvent{
			ID:        "", // empty ID
			Channel:   contracts.ChannelEmail,
			Template:  contracts.TemplateWalletOtp,
			Recipient: "trader@zentrix.com",
			Data: map[string]interface{}{
				"otp_code": "112233",
			},
		}

		if err := svc.ProcessNotification(context.Background(), event); err != nil {
			t.Fatalf("unexpected error on empty ID dispatch: %v", err)
		}
	}

	if len(mockEmail.GetSentMails()) != count {
		t.Fatalf("expected %d dispatches for empty event ID, got %d", count, len(mockEmail.GetSentMails()))
	}
}

// TestChallenge_Telegram_ChatID_Fallback_Matrix evaluates Telegram recipient fallback scenarios.
func TestChallenge_Telegram_ChatID_Fallback_Matrix(t *testing.T) {
	const defaultAdminChat = "-10099998888"

	tests := []struct {
		name            string
		adminChatConfig string
		recipient       string
		expectedChatID  string
		expectError     bool
		errContains     string
	}{
		{
			name:            "admin-alert-group resolves to default adminChatID",
			adminChatConfig: defaultAdminChat,
			recipient:       "admin-alert-group",
			expectedChatID:  defaultAdminChat,
		},
		{
			name:            "admin-alert-group with whitespace resolves to default adminChatID",
			adminChatConfig: defaultAdminChat,
			recipient:       "  admin-alert-group  ",
			expectedChatID:  defaultAdminChat,
		},
		{
			name:            "empty recipient resolves to default adminChatID",
			adminChatConfig: defaultAdminChat,
			recipient:       "",
			expectedChatID:  defaultAdminChat,
		},
		{
			name:            "whitespace-only recipient resolves to default adminChatID",
			adminChatConfig: defaultAdminChat,
			recipient:       "   \t\n  ",
			expectedChatID:  defaultAdminChat,
		},
		{
			name:            "explicit negative supergroup ID preserved",
			adminChatConfig: defaultAdminChat,
			recipient:       "-1001555666777",
			expectedChatID:  "-1001555666777",
		},
		{
			name:            "explicit private user numeric ID preserved",
			adminChatConfig: defaultAdminChat,
			recipient:       "123456789",
			expectedChatID:  "123456789",
		},
		{
			name:            "explicit channel username handle preserved",
			adminChatConfig: defaultAdminChat,
			recipient:       "@zentrix_alerts",
			expectedChatID:  "@zentrix_alerts",
		},
		{
			name:            "empty recipient and empty adminChatConfig returns error",
			adminChatConfig: "",
			recipient:       "",
			expectError:     true,
			errContains:     "telegram chat ID is required",
		},
		{
			name:            "admin-alert-group and empty adminChatConfig returns error",
			adminChatConfig: "",
			recipient:       "admin-alert-group",
			expectError:     true,
			errContains:     "telegram chat ID is required",
		},
		{
			name:            "explicit chatID works even if adminChatConfig is empty",
			adminChatConfig: "",
			recipient:       "-100555",
			expectedChatID:  "-100555",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mockTg := sender.NewMockTelegramSender(nil)
			svc := service.NewNotificationService(nil, mockTg, nil, tc.adminChatConfig, nil)

			event := &contracts.NotificationEvent{
				ID:        fmt.Sprintf("evt-tg-%s", strings.ReplaceAll(tc.name, " ", "-")),
				Channel:   contracts.ChannelTelegram,
				Template:  contracts.TemplateAdminAlert,
				Recipient: tc.recipient,
				Data: map[string]interface{}{
					"severity": "MEDIUM",
					"reason":   "Health check alert",
				},
			}

			err := svc.ProcessNotification(context.Background(), event)
			if tc.expectError {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tc.errContains)
				}
				if !strings.Contains(err.Error(), tc.errContains) {
					t.Fatalf("expected error containing %q, got: %v", tc.errContains, err)
				}
				return
			}

			if err != nil {
				t.Fatalf("expected no error, got: %v", err)
			}

			msgs := mockTg.GetSentMessages()
			if len(msgs) != 1 {
				t.Fatalf("expected 1 sent telegram message, got: %d", len(msgs))
			}
			if msgs[0].ChatID != tc.expectedChatID {
				t.Errorf("expected ChatID %q, got %q", tc.expectedChatID, msgs[0].ChatID)
			}
		})
	}
}

// TestChallenge_Channel_Routing_Safety verifies channel matching and unsupported channel errors.
func TestChallenge_Channel_Routing_Safety(t *testing.T) {
	mockEmail := sender.NewMockEmailSender(nil)
	mockTg := sender.NewMockTelegramSender(nil)
	svc := service.NewNotificationService(mockEmail, mockTg, nil, "-100111", nil)

	unsupported := []contracts.Channel{
		"SMS",
		"WHATSAPP",
		"DISCORD",
		"PUSH",
		"WEBHOOK",
		"",
		"email",    // lowercase should be rejected
		"telegram", // lowercase should be rejected
	}

	for _, ch := range unsupported {
		t.Run(string(ch), func(t *testing.T) {
			event := &contracts.NotificationEvent{
				ID:        fmt.Sprintf("evt-unsup-%s", ch),
				Channel:   ch,
				Recipient: "target",
				Data:      map[string]interface{}{"msg": "test"},
			}

			err := svc.ProcessNotification(context.Background(), event)
			if err == nil {
				t.Fatalf("expected error for channel %q, got nil", ch)
			}
			if !strings.Contains(err.Error(), "unsupported notification channel") {
				t.Errorf("expected 'unsupported notification channel' error, got: %v", err)
			}
		})
	}
}

// TestChallenge_RenderPreview_Comprehensive verifies all template preview permutations.
func TestChallenge_RenderPreview_Comprehensive(t *testing.T) {
	svc := service.NewNotificationService(nil, nil, nil, "", nil)

	// 1. TemplateWalletOtp with dual keys
	t.Run("WalletOtp_With_otp_code", func(t *testing.T) {
		preview, err := svc.RenderPreview(contracts.TemplateWalletOtp, map[string]interface{}{
			"otp_code":        "918273",
			"expired_minutes": 15,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(preview.HTMLBody, "918273") || !strings.Contains(preview.TextBody, "918273") {
			t.Errorf("preview does not contain otp_code")
		}
		if !strings.Contains(preview.Subject, "Mã xác thực OTP") {
			t.Errorf("subject mismatch: %s", preview.Subject)
		}
	})

	t.Run("WalletOtp_With_otp_fallback_key", func(t *testing.T) {
		preview, err := svc.RenderPreview(contracts.TemplateWalletOtp, map[string]interface{}{
			"otp": "456789",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(preview.HTMLBody, "456789") {
			t.Errorf("preview does not contain otp key")
		}
	})

	t.Run("WalletOtp_Missing_OTP_Error", func(t *testing.T) {
		_, err := svc.RenderPreview(contracts.TemplateWalletOtp, map[string]interface{}{
			"expired_minutes": 15,
		})
		if err == nil {
			t.Fatalf("expected error for missing OTP, got nil")
		}
		if !strings.Contains(err.Error(), "missing otp code") {
			t.Errorf("unexpected error message: %v", err)
		}
	})

	t.Run("WalletOtp_Nil_Data_Error", func(t *testing.T) {
		_, err := svc.RenderPreview(contracts.TemplateWalletOtp, nil)
		if err == nil {
			t.Fatalf("expected error for nil data, got nil")
		}
	})

	// 2. TemplatePayoutReceipt
	t.Run("PayoutReceipt_Valid", func(t *testing.T) {
		preview, err := svc.RenderPreview(contracts.TemplatePayoutReceipt, map[string]interface{}{
			"amount":         "500.00",
			"fee":            "0.50",
			"receive_amount": "499.50",
			"wallet_address": "0xabc123",
			"tx_hash":        "0xhash789",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(preview.HTMLBody, "499.50") || !strings.Contains(preview.HTMLBody, "0xhash789") {
			t.Errorf("payout receipt missing crucial fields")
		}
		if !strings.Contains(preview.Subject, "Biên lai") {
			t.Errorf("unexpected subject: %s", preview.Subject)
		}
	})

	t.Run("PayoutReceipt_Nil_Data_Error", func(t *testing.T) {
		_, err := svc.RenderPreview(contracts.TemplatePayoutReceipt, nil)
		if err == nil {
			t.Fatalf("expected error for nil payout data, got nil")
		}
	})

	// 3. TemplateAdminAlert
	t.Run("AdminAlert_FullData", func(t *testing.T) {
		preview, err := svc.RenderPreview(contracts.TemplateAdminAlert, map[string]interface{}{
			"severity":      "EMERGENCY",
			"reason":        "System circuit breaker tripped",
			"withdrawal_id": "wd-circuit-001",
			"tx_hash":       "0x9999",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(preview.Subject, "EMERGENCY") {
			t.Errorf("expected EMERGENCY in subject, got: %s", preview.Subject)
		}
		if !strings.Contains(preview.HTMLBody, "System circuit breaker tripped") {
			t.Errorf("expected reason in HTML body")
		}
		if !strings.Contains(preview.HTMLBody, "wd-circuit-001") {
			t.Errorf("expected withdrawal_id in HTML body")
		}
	})

	t.Run("AdminAlert_NilData_DefaultsSafely", func(t *testing.T) {
		preview, err := svc.RenderPreview(contracts.TemplateAdminAlert, nil)
		if err != nil {
			t.Fatalf("expected admin alert with nil data to default safely, got: %v", err)
		}
		if preview == nil || !strings.Contains(preview.Subject, "HIGH") {
			t.Errorf("expected default severity HIGH, got: %v", preview)
		}
	})

	// 4. Default template fallback
	t.Run("Default_CustomTemplate_WithMessage", func(t *testing.T) {
		preview, err := svc.RenderPreview("CUSTOM_SYSTEM_EVENT", map[string]interface{}{
			"message": "Custom event text preview",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(preview.HTMLBody, "Custom event text preview") {
			t.Errorf("expected custom message in preview HTML body")
		}
	})

	t.Run("Default_CustomTemplate_NilData", func(t *testing.T) {
		preview, err := svc.RenderPreview("UNKNOWN_TEMPLATE", nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(preview.Subject, "Thông báo mẫu Zentrix") {
			t.Errorf("expected default fallback subject")
		}
	})
}

// TestChallenge_Deduplicator_ErrorPropagation verifies that deduplicator errors abort dispatch.
func TestChallenge_Deduplicator_ErrorPropagation(t *testing.T) {
	mockEmail := sender.NewMockEmailSender(nil)
	svc := service.NewNotificationService(mockEmail, nil, &failingDeduplicatorMock{err: errors.New("redis connection refused")}, "", nil)

	event := &contracts.NotificationEvent{
		ID:        "evt-dedup-abort",
		Channel:   contracts.ChannelEmail,
		Template:  contracts.TemplateWalletOtp,
		Recipient: "user@zentrix.com",
		Data:      map[string]interface{}{"otp_code": "123456"},
	}

	err := svc.ProcessNotification(context.Background(), event)
	if err == nil {
		t.Fatalf("expected error from deduplicator failure, got nil")
	}
	if !strings.Contains(err.Error(), "idempotency check failed") {
		t.Errorf("unexpected error: %v", err)
	}

	if len(mockEmail.GetSentMails()) != 0 {
		t.Errorf("expected 0 emails sent when deduplicator fails, got %d", len(mockEmail.GetSentMails()))
	}
}

type failingDeduplicatorMock struct {
	err error
}

func (f *failingDeduplicatorMock) ShouldProcess(ctx context.Context, eventID string) (bool, error) {
	return false, f.err
}

func (f *failingDeduplicatorMock) Release(ctx context.Context, eventID string) error {
	return f.err
}

func (f *failingDeduplicatorMock) Close() error {
	return nil
}

// TestChallenge_MissingSender_Configuration verifies proper errors when senders are unconfigured.
func TestChallenge_MissingSender_Configuration(t *testing.T) {
	svc := service.NewNotificationService(nil, nil, nil, "", nil)

	// Email without EmailSender
	err := svc.ProcessNotification(context.Background(), &contracts.NotificationEvent{
		Channel:   contracts.ChannelEmail,
		Recipient: "test@zentrix.com",
		Template:  contracts.TemplateWalletOtp,
		Data:      map[string]interface{}{"otp_code": "123"},
	})
	if err == nil || !strings.Contains(err.Error(), "email sender is not configured") {
		t.Errorf("expected 'email sender is not configured' error, got: %v", err)
	}

	// Telegram without TelegramSender
	err = svc.ProcessNotification(context.Background(), &contracts.NotificationEvent{
		Channel:   contracts.ChannelTelegram,
		Recipient: "12345",
		Template:  contracts.TemplateAdminAlert,
		Data:      map[string]interface{}{"reason": "alert"},
	})
	if err == nil || !strings.Contains(err.Error(), "telegram sender is not configured") {
		t.Errorf("expected 'telegram sender is not configured' error, got: %v", err)
	}
}


// TestChallenge_Concurrent_Scale500_Repeat verifies that 500 concurrent goroutines
// across multiple iterations execute with zero race conditions and exact single-dispatch guarantees.
func TestChallenge_Concurrent_Scale500_Repeat(t *testing.T) {
	for iter := 0; iter < 3; iter++ {
		mockEmail := sender.NewMockEmailSender(nil)
		memDedup := idempotency.NewInMemoryDeduplicator(24*time.Hour, 10*time.Minute)

		svc := service.NewNotificationService(mockEmail, nil, memDedup, "", nil)

		const (
			uniqueIDs     = 10
			workersPerID  = 50
			totalCalls    = uniqueIDs * workersPerID // 500 concurrent calls per iteration
		)

		var wg sync.WaitGroup
		startBarrier := make(chan struct{})

		for i := 0; i < uniqueIDs; i++ {
			eventID := fmt.Sprintf("iter-%d-evt-%d", iter, i)
			rcpt := fmt.Sprintf("trader%d@zentrix.com", i)

			for w := 0; w < workersPerID; w++ {
				wg.Add(1)
				go func(id, to string) {
					defer wg.Done()
					<-startBarrier

					evt := &contracts.NotificationEvent{
						ID:        id,
						Channel:   contracts.ChannelEmail,
						Template:  contracts.TemplateWalletOtp,
						Recipient: to,
						Data: map[string]interface{}{
							"otp_code": "654321",
						},
					}
					_ = svc.ProcessNotification(context.Background(), evt)
				}(eventID, rcpt)
			}
		}

		close(startBarrier)
		wg.Wait()
		_ = memDedup.Close()

		sent := mockEmail.GetSentMails()
		if len(sent) != uniqueIDs {
			t.Fatalf("iteration %d: expected %d sent mails, got %d", iter, uniqueIDs, len(sent))
		}
	}
}

// TestChallenge_ContextCancellation verifies that a cancelled context is passed through
// and returns context error when deduplicator or sender checks ctx.Err().
func TestChallenge_ContextCancellation(t *testing.T) {
	mockEmail := sender.NewMockEmailSender(nil)
	memDedup := idempotency.NewInMemoryDeduplicator(24*time.Hour, 10*time.Minute)
	defer memDedup.Close()

	svc := service.NewNotificationService(mockEmail, nil, memDedup, "", nil)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately

	event := &contracts.NotificationEvent{
		ID:        "evt-canceled",
		Channel:   contracts.ChannelEmail,
		Template:  contracts.TemplateWalletOtp,
		Recipient: "user@zentrix.com",
		Data:      map[string]interface{}{"otp_code": "123456"},
	}

	err := svc.ProcessNotification(ctx, event)
	if err == nil {
		t.Fatalf("expected error on cancelled context, got nil")
	}
	if !errors.Is(err, context.Canceled) && !strings.Contains(err.Error(), "context canceled") {
		t.Errorf("expected context.Canceled in error, got: %v", err)
	}

	// Verify no email was dispatched
	if len(mockEmail.GetSentMails()) != 0 {
		t.Errorf("expected 0 emails sent on canceled context, got %d", len(mockEmail.GetSentMails()))
	}
}

// TestChallenge_Adversarial_HTML_Escaping verifies that HTML injection payloads
// in template data are safely escaped by html/template and do not execute raw HTML/script tags.
func TestChallenge_Adversarial_HTML_Escaping(t *testing.T) {
	mockEmail := sender.NewMockEmailSender(nil)
	svc := service.NewNotificationService(mockEmail, nil, nil, "", nil)

	event := &contracts.NotificationEvent{
		ID:        "evt-xss-test",
		Channel:   contracts.ChannelEmail,
		Template:  contracts.TemplateWalletOtp,
		Recipient: "victim@zentrix.com",
		Data: map[string]interface{}{
			"otp_code":        `<script>alert('XSS')</script>`,
			"expired_minutes": 15,
		},
	}

	err := svc.ProcessNotification(context.Background(), event)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	sentMails := mockEmail.GetSentMails()
	if len(sentMails) != 1 {
		t.Fatalf("expected 1 sent mail, got %d", len(sentMails))
	}

	body := sentMails[0].HTMLBody
	if strings.Contains(body, "<script>") {
		t.Errorf("CRITICAL SECURITY VULNERABILITY: Raw <script> tag was not escaped in HTML template! Body: %s", body)
	}
	if !strings.Contains(body, "&lt;script&gt;") {
		t.Errorf("expected escaped HTML &lt;script&gt;, got: %s", body)
	}
}

// TestChallenge_FailedDispatch_ReleaseAndRetry verifies that when downstream dispatch fails,
// the idempotency claim is automatically released so subsequent retries can successfully deliver the notification.
func TestChallenge_FailedDispatch_ReleaseAndRetry(t *testing.T) {
	mockTg := sender.NewMockTelegramSender(nil)
	mockTg.SetError(errors.New("telegram bot api down (HTTP 502)"))

	memDedup := idempotency.NewInMemoryDeduplicator(24*time.Hour, 10*time.Minute)
	defer memDedup.Close()

	svc := service.NewNotificationService(nil, mockTg, memDedup, "-100111", nil)

	event := &contracts.NotificationEvent{
		ID:        "evt-release-retry-01",
		Channel:   contracts.ChannelTelegram,
		Template:  contracts.TemplateAdminAlert,
		Recipient: "-100111",
		Data: map[string]interface{}{
			"severity": "CRITICAL",
			"reason":   "Server room on fire",
		},
	}

	// First attempt fails at sender layer
	err := svc.ProcessNotification(context.Background(), event)
	if err == nil {
		t.Fatalf("expected error from failed telegram sender, got nil")
	}

	// Sender recovers
	mockTg.ClearError()

	// Second attempt with same event ID succeeds because key was released on dispatch failure
	err = svc.ProcessNotification(context.Background(), event)
	if err != nil {
		t.Fatalf("expected nil error on retry attempt, got %v", err)
	}

	if mockTg.Count() != 1 {
		t.Errorf("expected 1 message sent after successful retry, got %d", mockTg.Count())
	}

	// Third attempt (duplicate) is suppressed because the second attempt succeeded
	err = svc.ProcessNotification(context.Background(), event)
	if err != nil {
		t.Fatalf("expected nil error on duplicate, got %v", err)
	}
	if mockTg.Count() != 1 {
		t.Errorf("expected still 1 message (duplicate suppressed), got %d", mockTg.Count())
	}
}
