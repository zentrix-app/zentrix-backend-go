package main

import (
	"context"
	"fmt"
	"net"
	nethttp "net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/http"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/idempotency"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/sender"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/testutil"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/worker"
)

// TestDI_ConstructorSignaturesAndInterfaces verifies that all component constructors
// wired in cmd/main.go strictly fulfill their declared interface contracts.
func TestDI_ConstructorSignaturesAndInterfaces(t *testing.T) {
	log := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{Level: "info", Stdout: false}))

	// 1. Mock and SMTP Email Senders implement sender.EmailSender
	var emailSender sender.EmailSender = sender.NewMockEmailSender(log)
	if emailSender == nil {
		t.Fatal("MockEmailSender does not implement sender.EmailSender")
	}

	smtpSender := sender.NewSMTPEmailSender("smtp.example.com", "587", "user", "pass", "from@example.com", "Zentrix", log)
	var smtpEmailSender sender.EmailSender = smtpSender
	if smtpEmailSender == nil {
		t.Fatal("SMTPEmailSender does not implement sender.EmailSender")
	}

	// 2. Mock and HTTP Telegram Senders implement sender.TelegramSender
	var tgMock sender.TelegramSender = sender.NewMockTelegramSender(log)
	if tgMock == nil {
		t.Fatal("MockTelegramSender does not implement sender.TelegramSender")
	}

	httpTg := sender.NewHTTPTelegramSender("123456:ABC-DEF1234ghIkl-zyx57W2v1u123ew11", log)
	var tgHTTP sender.TelegramSender = httpTg
	if tgHTTP == nil {
		t.Fatal("HTTPTelegramSender does not implement sender.TelegramSender")
	}

	// 3. Deduplicator implements idempotency.Deduplicator
	var dedup idempotency.Deduplicator = idempotency.NewDeduplicator(nil, 24*time.Hour, log)
	if dedup == nil {
		t.Fatal("Deduplicator does not implement idempotency.Deduplicator")
	}
	defer dedup.Close()

	// 4. NotificationService implements service.NotificationService
	var notifSvc service.NotificationService = service.NewNotificationService(
		emailSender,
		tgMock,
		dedup,
		"123456789",
		log,
	)
	if notifSvc == nil {
		t.Fatal("NewNotificationService does not implement service.NotificationService")
	}

	// 5. Mock subscriber implements messaging.Subscriber
	var sub messaging.Subscriber = testutil.NewMockSubscriber()
	if sub == nil {
		t.Fatal("MockSubscriber does not implement messaging.Subscriber")
	}
	defer sub.Close()

	// 6. NotificationWorker
	notifWorker := worker.NewNotificationWorker(
		sub,
		notifSvc,
		"notifications",
		"notification-workers",
		5,
		100,
		log,
	)
	if notifWorker == nil {
		t.Fatal("NewNotificationWorker returned nil")
	}

	// 7. Echo HTTP router SetupRoutes wiring
	e := echo.New()
	pair := jwttest.NewPair(t)
	http.SetupRoutes(e, notifSvc, "mock", log, pair.Verifier)

	// Verify routes registered
	routes := e.Routes()
	expectedPaths := map[string]bool{
		"/health":                         false,
		"/api/v1/health":                  false,
		"/api/v1/notifications/health":    false,
		"/api/v1/notifications/test-send": false,
		"/api/v1/notifications/preview":   false,
	}

	for _, r := range routes {
		if _, ok := expectedPaths[r.Path]; ok {
			expectedPaths[r.Path] = true
		}
	}

	for path, found := range expectedPaths {
		if !found {
			t.Errorf("expected route %s was not registered by SetupRoutes", path)
		}
	}
}

// TestDI_GracefulShutdownSequenceUnderLoad simulates the full 5-phase graceful shutdown
// sequence implemented in cmd/main.go while concurrent messages are in-flight.
func TestDI_GracefulShutdownSequenceUnderLoad(t *testing.T) {
	log := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{Level: "info", Stdout: false}))

	mockEmail := sender.NewMockEmailSender(log)
	mockTelegram := sender.NewMockTelegramSender(log)
	dedup := idempotency.NewInMemoryDeduplicator(10*time.Minute, 1*time.Minute)
	notifSvc := service.NewNotificationService(mockEmail, mockTelegram, dedup, "123456789", log)
	mockSub := testutil.NewMockSubscriber()

	const workerCount = 4
	const queueSize = 50
	notifWorker := worker.NewNotificationWorker(
		mockSub,
		notifSvc,
		"test-notifications",
		"test-group",
		workerCount,
		queueSize,
		log,
	)

	// Start worker with cancelable context
	workerCtx, cancelWorker := context.WithCancel(context.Background())
	if err := notifWorker.Start(workerCtx); err != nil {
		t.Fatalf("failed to start worker: %v", err)
	}

	// Setup Echo HTTP Server on random port
	e := echo.New()
	e.HideBanner = true
	pair := jwttest.NewPair(t)
	http.SetupRoutes(e, notifSvc, "mock", log, pair.Verifier)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen on random port: %v", err)
	}
	serverAddr := ln.Addr().String()
	_ = ln.Close()

	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		if err := e.Start(serverAddr); err != nil && err != nethttp.ErrServerClosed {
			t.Logf("Echo server stopped: %v", err)
		}
	}()

	// Wait briefly for Echo to bind
	time.Sleep(50 * time.Millisecond)

	// Pump 40 messages into the mock subscriber concurrently
	const totalMessages = 40
	var deliveredCount int64
	var wg sync.WaitGroup

	for i := 0; i < totalMessages; i++ {
		wg.Add(1)
		idx := i
		go func() {
			defer wg.Done()
			event := &contracts.NotificationEvent{
				ID:        uuid.New().String(),
				Channel:   contracts.ChannelEmail,
				Template:  contracts.TemplateWalletOtp,
				Recipient: fmt.Sprintf("user_%d@example.com", idx),
				Data: map[string]interface{}{
					"otp_code":        fmt.Sprintf("%06d", idx),
					"expired_minutes": 15,
				},
				CreatedAt: time.Now().UTC().Format(time.RFC3339),
			}
			if err := mockSub.DeliverEvent(context.Background(), event); err == nil {
				atomic.AddInt64(&deliveredCount, 1)
			}
		}()
	}
	wg.Wait()

	// Trigger the 5-phase shutdown sequence as executed in cmd/main.go
	// Phase 1: Ingress HTTP server shutdown
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer shutdownCancel()
	if err := e.Shutdown(shutdownCtx); err != nil {
		t.Errorf("Phase 1: Echo shutdown failed: %v", err)
	}
	<-serverDone

	// Phase 2: Cancel worker context
	cancelWorker()

	// Phase 3: Worker pool graceful drain (Wait until all buffered jobs finish)
	stopDone := make(chan struct{})
	go func() {
		notifWorker.Stop()
		close(stopDone)
	}()

	select {
	case <-stopDone:
		// Drain successful
	case <-time.After(5 * time.Second):
		t.Fatal("Phase 3: Worker drain deadlocked or timed out!")
	}

	// Phase 4: Close subscriber
	if err := mockSub.Close(); err != nil {
		t.Errorf("Phase 4: Subscriber close failed: %v", err)
	}

	// Phase 5: Close deduplicator
	if err := dedup.Close(); err != nil {
		t.Errorf("Phase 5: Deduplicator close failed: %v", err)
	}

	// Assertions:
	// Verify that all delivered messages were processed by the worker without message loss
	sentEmails := mockEmail.GetSentMails()
	if int64(len(sentEmails)) != atomic.LoadInt64(&deliveredCount) {
		t.Errorf("message loss detected: delivered %d, but worker sent %d emails",
			atomic.LoadInt64(&deliveredCount), len(sentEmails))
	}
}
