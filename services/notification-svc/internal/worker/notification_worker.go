package worker

import (
	"context"
	"encoding/json"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
)

type NotificationWorker struct {
	subscriber messaging.Subscriber
	notifSvc   service.NotificationService
	topic      string
	groupID    string
	logger     logger.Logger
}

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
		logger:     log,
	}
}

func (w *NotificationWorker) Start(ctx context.Context) error {
	if w.subscriber == nil {
		if w.logger != nil {
			w.logger.Warn("messaging subscriber is nil, notification worker will not start")
		}
		return nil
	}

	return w.subscriber.Subscribe(ctx, w.topic, w.groupID, func(msgCtx context.Context, key string, payload []byte) error {
		var event entity.NotificationEvent
		if err := json.Unmarshal(payload, &event); err != nil {
			if w.logger != nil {
				w.logger.Error("failed to unmarshal notification event", logger.Error(err))
			}
			return nil // Drop malformed event to avoid blocking partition
		}

		if w.logger != nil {
			w.logger.Info("processing notification event",
				logger.String("event_id", event.ID),
				logger.String("template", string(event.Template)),
				logger.String("recipient", event.Recipient),
			)
		}

		if err := w.notifSvc.ProcessNotification(msgCtx, &event); err != nil {
			if w.logger != nil {
				w.logger.Error("notification processing failed",
					logger.Error(err),
					logger.String("event_id", event.ID),
				)
			}
			return err
		}
		return nil
	})
}
