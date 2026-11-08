package worker_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/idempotency"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/sender"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/worker"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

const (
	testOTP       = "859124"
	testRecipient = "victim@example.com"
)

// captureSubscriber records the handler so tests can deliver messages the way the Kafka consumer does.
type captureSubscriber struct {
	topic, groupID string
	handler        messaging.Handler
}

func (s *captureSubscriber) Subscribe(_ context.Context, topic, groupID string, h messaging.Handler) error {
	s.topic, s.groupID, s.handler = topic, groupID, h
	return nil
}

func (s *captureSubscriber) Close() error { return nil }

// ctxAwareDedup behaves like the Redis deduplicator: Release fails once ctx is done.
type ctxAwareDedup struct {
	*idempotency.InMemoryDeduplicator
}

func (d ctxAwareDedup) Release(ctx context.Context, eventID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return d.InMemoryDeduplicator.Release(ctx, eventID)
}

// funcEmailSender lets a test decide the outcome of each send.
type funcEmailSender func(ctx context.Context, to string) error

func (f funcEmailSender) SendEmail(ctx context.Context, to, _, _, _ string) error { return f(ctx, to) }

func startWorker(t *testing.T, email sender.EmailSender, dedup idempotency.Deduplicator, log logger.Logger) messaging.Handler {
	t.Helper()
	if dedup == nil {
		mem := idempotency.NewInMemoryDeduplicator(time.Hour, time.Minute)
		t.Cleanup(func() { _ = mem.Close() })
		dedup = mem
	}
	if log == nil {
		log = logger.NewNopLogger()
	}
	svc := service.NewNotificationService(email, sender.NewMockTelegramSender(nil), dedup, "-100123", log)
	sub := &captureSubscriber{}
	w := worker.NewNotificationWorker(sub, svc, contracts.TopicNotificationEvents, "notif-group", log)
	require.NoError(t, w.Start(context.Background()))
	require.NotNil(t, sub.handler)
	assert.Equal(t, contracts.TopicNotificationEvents, sub.topic)
	assert.Equal(t, "notif-group", sub.groupID)
	return sub.handler
}

func otpPayload(t *testing.T, id string) []byte {
	t.Helper()
	b, err := json.Marshal(contracts.NotificationEvent{
		ID:        id,
		Channel:   contracts.ChannelEmail,
		Template:  contracts.TemplateWalletOtp,
		Recipient: testRecipient,
		Data:      map[string]interface{}{"otp_code": testOTP, "expired_minutes": 15},
	})
	require.NoError(t, err)
	return b
}

func TestHandleMessage_SendsAndCommits(t *testing.T) {
	mail := sender.NewMockEmailSender(nil)
	handle := startWorker(t, mail, nil, nil)

	require.NoError(t, handle(context.Background(), "wallet-1", otpPayload(t, "evt-ok")))

	sent := mail.GetSentMails()
	require.Len(t, sent, 1)
	assert.Equal(t, testRecipient, sent[0].To)
	assert.Contains(t, sent[0].TextBody, testOTP)
}

func TestHandleMessage_TransientFailureReturnsErrorForRetry(t *testing.T) {
	mail := sender.NewMockEmailSender(nil)
	mail.SetSimulateError(errors.New("smtp 421: service not available"))
	handle := startWorker(t, mail, nil, nil)

	err := handle(context.Background(), "wallet-1", otpPayload(t, "evt-transient"))
	require.Error(t, err, "a failed send must not be committed")
	assert.NotErrorIs(t, err, service.ErrPermanent)

	// The key was released, so the consumer's retry actually sends.
	mail.SetSimulateError(nil)
	require.NoError(t, handle(context.Background(), "wallet-1", otpPayload(t, "evt-transient")))
	assert.Len(t, mail.GetSentMails(), 1)
}

func TestHandleMessage_PermanentFailureIsCommitted(t *testing.T) {
	cases := map[string]contracts.NotificationEvent{
		"missing otp_code": {ID: "p1", Channel: contracts.ChannelEmail, Template: contracts.TemplateWalletOtp, Recipient: testRecipient, Data: map[string]interface{}{}},
		"empty recipient":  {ID: "p2", Channel: contracts.ChannelEmail, Template: contracts.TemplateWalletOtp, Recipient: " ", Data: map[string]interface{}{"otp_code": testOTP}},
		"unknown channel":  {ID: "p3", Channel: "SMS", Template: contracts.TemplateWalletOtp, Recipient: testRecipient},
		"render failure":   {ID: "p4", Channel: contracts.ChannelEmail, Template: contracts.TemplatePayoutReceipt, Recipient: testRecipient},
	}
	for name, event := range cases {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			handle := startWorker(t, funcEmailSender(func(context.Context, string) error {
				calls.Add(1)
				return nil
			}), nil, nil)

			payload, err := json.Marshal(event)
			require.NoError(t, err)
			assert.NoError(t, handle(context.Background(), "k", payload), "retrying cannot fix this event")
			assert.Zero(t, calls.Load())
		})
	}
}

func TestHandleMessage_TimedOutSendReleasesKeyAndRedeliverySends(t *testing.T) {
	mem := idempotency.NewInMemoryDeduplicator(time.Hour, time.Minute)
	t.Cleanup(func() { _ = mem.Close() })

	var attempts, delivered atomic.Int32
	email := funcEmailSender(func(ctx context.Context, _ string) error {
		if attempts.Add(1) == 1 {
			<-ctx.Done() // SMTP hangs until the job deadline passes
			return ctx.Err()
		}
		delivered.Add(1)
		return nil
	})
	handle := startWorker(t, email, ctxAwareDedup{mem}, nil)

	shortCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	require.Error(t, handle(shortCtx, "wallet-1", otpPayload(t, "evt-timeout")))

	require.NoError(t, handle(context.Background(), "wallet-1", otpPayload(t, "evt-timeout")))
	assert.Equal(t, int32(1), delivered.Load(), "redelivery must send instead of being skipped as duplicate")
}

func TestHandleMessage_LogsNeverContainOTPOrRecipient(t *testing.T) {
	core, logs := observer.New(zap.DebugLevel)
	log := logger.NewZapLogger(zap.New(core))
	handle := startWorker(t, sender.NewMockEmailSender(nil), nil, log)

	full := string(otpPayload(t, "evt-log"))
	payloads := map[string]string{
		"truncated json": full[:len(full)-5],
		"type mismatch":  fmt.Sprintf(`{"id":%s,"recipient":%q}`, testOTP, testRecipient),
		"valid event":    full,
	}
	for name, p := range payloads {
		require.NoError(t, handle(context.Background(), "wallet-1", []byte(p)), name)
	}

	require.NotZero(t, logs.Len())
	for _, entry := range logs.All() {
		line := fmt.Sprintf("%s %v", entry.Message, entry.ContextMap())
		assert.False(t, strings.Contains(line, testOTP), "log leaks OTP: %s", line)
		assert.False(t, strings.Contains(line, testRecipient), "log leaks recipient: %s", line)
	}
}
