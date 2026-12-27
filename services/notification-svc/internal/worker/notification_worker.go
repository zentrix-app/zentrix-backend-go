package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
)

// DefaultJobTimeout is the maximum time allowed for dispatching a single notification.
const DefaultJobTimeout = 30 * time.Second

// NotificationWorker dispatches each event inside the handler so it is acknowledged only after the send.
type NotificationWorker struct {
	subscriber messaging.Subscriber
	notifSvc   service.NotificationService
	topic      string
	groupID    string
	jobTimeout time.Duration
	logger     logger.Logger
}

// NewNotificationWorker constructs a NotificationWorker.
func NewNotificationWorker(
	sub messaging.Subscriber,
	notifSvc service.NotificationService,
	topic string,
	groupID string,
	log logger.Logger,
) *NotificationWorker {
	return &NotificationWorker{
		subscriber: sub,
		notifSvc:   notifSvc,
		topic:      topic,
		groupID:    groupID,
		jobTimeout: DefaultJobTimeout,
		logger:     log,
	}
}

// Start subscribes the worker to its topic; consumption runs until ctx is cancelled or the subscriber is closed.
func (w *NotificationWorker) Start(ctx context.Context) error {
	if w.subscriber == nil {
		if w.logger != nil {
			w.logger.WithContext(ctx).Warn("messaging subscriber is nil, notification worker will not start consuming")
		}
		return nil
	}
	if err := w.subscriber.Subscribe(ctx, w.topic, w.groupID, w.handleMessage); err != nil {
		return fmt.Errorf("subscribe to topic %s: %w", w.topic, err)
	}
	return nil
}

// handleMessage returns nil to commit the message and an error to have the subscriber retry it (then dead-letter it).
func (w *NotificationWorker) handleMessage(ctx context.Context, key string, payload []byte) error {
	var event contracts.NotificationEvent
	if err := json.Unmarshal(payload, &event); err != nil {
		// The payload and the decoder error text may carry the OTP or recipient, so neither is logged.
		if w.logger != nil {
			w.logger.WithContext(ctx).Error("dropping malformed notification event",
				logger.String("topic", w.topic),
				logger.String("key", key),
				logger.Int("payload_bytes", len(payload)),
				logger.String("error_type", fmt.Sprintf("%T", err)),
			)
		}
		return nil
	}

	jobCtx, cancel := context.WithTimeout(ctx, w.jobTimeout)
	defer cancel()

	err := w.notifSvc.ProcessNotification(jobCtx, &event)
	switch {
	case err == nil:
		if w.logger != nil {
			w.logger.WithContext(ctx).Info("notification event processed",
				logger.String("event_id", event.ID),
				logger.String("template", string(event.Template)),
				logger.String("channel", string(event.Channel)),
			)
		}
		return nil
	case errors.Is(err, service.ErrPermanent):
		if w.logger != nil {
			w.logger.WithContext(ctx).Error("dropping notification event that cannot succeed",
				logger.String("event_id", event.ID),
				logger.String("template", string(event.Template)),
				logger.String("channel", string(event.Channel)),
				logger.Error(err),
			)
		}
		return nil
	default:
		return fmt.Errorf("process notification event %s: %w", event.ID, err)
	}
}
