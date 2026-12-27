package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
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
	timeout    time.Duration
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
		timeout:    30 * time.Second,
	}
}

func validateWithdrawalRequest(req *entity.WithdrawalRequestEvent) error {
	if req == nil {
		return errors.New("withdrawal request payload is nil")
	}
	if req.WithdrawalID == uuid.Nil {
		return errors.New("missing or nil withdrawal_id")
	}
	if req.TenantID == uuid.Nil {
		return errors.New("missing or nil tenant_id")
	}
	if req.ToAddress == "" {
		return errors.New("missing to_address")
	}
	if req.ReceiveAmount.LessThanOrEqual(decimal.Zero) {
		return fmt.Errorf("receive_amount must be greater than zero, got: %s", req.ReceiveAmount.String())
	}
	return nil
}

func (w *PayoutWorker) Start(ctx context.Context) error {
	if w.subscriber == nil {
		if w.logger != nil {
			w.logger.WithContext(ctx).Warn("subscriber is nil, payout worker will not start")
		}
		return nil
	}

	return w.subscriber.Subscribe(ctx, w.topic, w.groupID, func(msgCtx context.Context, key string, payload []byte) error {
		var req entity.WithdrawalRequestEvent
		if err := json.Unmarshal(payload, &req); err != nil {
			if w.logger != nil {
				w.logger.WithContext(msgCtx).Error("poison pill: failed to unmarshal withdrawal request event, dropping message",
					logger.Error(err),
					logger.String("key", key),
				)
			}
			return nil
		}

		if err := validateWithdrawalRequest(&req); err != nil {
			if w.logger != nil {
				w.logger.WithContext(msgCtx).Error("poison pill: invalid withdrawal request fields, dropping message",
					logger.Error(err),
					logger.String("withdrawal_id", req.WithdrawalID.String()),
					logger.String("key", key),
				)
			}
			return nil
		}

		processCtx, cancel := context.WithTimeout(msgCtx, w.timeout)
		defer cancel()

		if err := w.payoutSvc.ProcessWithdrawalRequest(processCtx, &req); err != nil {
			if w.logger != nil {
				w.logger.WithContext(msgCtx).Error("failed to process withdrawal payout request, triggering retry",
					logger.Error(err),
					logger.String("withdrawal_id", req.WithdrawalID.String()),
				)
			}
			return err
		}

		return nil
	})
}
