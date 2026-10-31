package worker

import (
	"context"
	"encoding/json"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/service"
)

type PayoutWorker struct {
	subscriber messaging.Subscriber
	payoutSvc  service.PayoutService
	topic      string
	groupID    string
	logger     logger.Logger
}

func NewPayoutWorker(
	sub messaging.Subscriber,
	payoutSvc service.PayoutService,
	topic string,
	groupID string,
	log logger.Logger,
) *PayoutWorker {
	return &PayoutWorker{
		subscriber: sub,
		payoutSvc:  payoutSvc,
		topic:      topic,
		groupID:    groupID,
		logger:     log,
	}
}

func (w *PayoutWorker) Start(ctx context.Context) error {
	if w.subscriber == nil {
		if w.logger != nil {
			w.logger.Warn("subscriber is nil, payout worker will not start")
		}
		return nil
	}

	return w.subscriber.Subscribe(ctx, w.topic, w.groupID, func(msgCtx context.Context, key string, payload []byte) error {
		var req entity.WithdrawalRequestEvent
		if err := json.Unmarshal(payload, &req); err != nil {
			if w.logger != nil {
				w.logger.Error("failed to unmarshal withdrawal request event", logger.Error(err))
			}
			return nil
		}

		if err := w.payoutSvc.ProcessWithdrawalRequest(msgCtx, &req); err != nil {
			if w.logger != nil {
				w.logger.Error("failed to process withdrawal payout request",
					logger.Error(err),
					logger.String("withdrawal_id", req.WithdrawalID.String()),
				)
			}
			return err
		}
		return nil
	})
}
