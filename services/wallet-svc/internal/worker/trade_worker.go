package worker

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

const TradeGroup = "wallet-trade-consumer"

// FailureRecorder keeps refused events for an admin (service.IngestFailureService).
type FailureRecorder interface {
	Record(ctx context.Context, ev *contracts.RebateEvent, payload []byte, cause error) error
	ApplyRecalls(ctx context.Context, tenantID uuid.UUID, ticket string) error
}

// TradeIngestionWorker consumes broker trades and clawbacks (contracts.TopicRebateEvents)
// and splits / reverses the commissions.
type TradeIngestionWorker struct {
	subscriber   messaging.Subscriber
	affiliateSvc service.AffiliateService
	failures     FailureRecorder
	logger       logger.Logger
	cancel       context.CancelFunc
	mu           sync.Mutex
}

// NewTradeIngestionWorker creates a TradeIngestionWorker.
func NewTradeIngestionWorker(
	sub messaging.Subscriber,
	affiliateSvc service.AffiliateService,
	failures FailureRecorder,
	log logger.Logger,
) *TradeIngestionWorker {
	return &TradeIngestionWorker{
		subscriber:   sub,
		affiliateSvc: affiliateSvc,
		failures:     failures,
		logger:       log,
	}
}

// Start subscribes to the rebate events topic.
func (w *TradeIngestionWorker) Start(ctx context.Context) error {
	if w.subscriber == nil {
		return nil
	}
	w.mu.Lock()
	ctx, w.cancel = context.WithCancel(ctx)
	w.mu.Unlock()
	return w.subscriber.Subscribe(ctx, contracts.TopicRebateEvents, TradeGroup, w.Handle)
}

// Handle processes one message. Returning an error makes the outbox retry it and holds back later events of the same
// account, so only transient failures are returned. An event that can never succeed is recorded for an admin and
// consumed; it is retried when the record cannot be written. Only a message that names no tenant or no known type is
// dropped, since there is nobody to show it to.
func (w *TradeIngestionWorker) Handle(ctx context.Context, key string, payload []byte) error {
	var ev contracts.RebateEvent
	if err := json.Unmarshal(payload, &ev); err != nil {
		w.logError(ctx, "drop malformed rebate event", err, key)
		return nil
	}
	if err := ev.Validate(); err != nil {
		if ev.TenantID == uuid.Nil || (ev.Type != contracts.RebateEventTrade && ev.Type != contracts.RebateEventClawback) {
			w.logError(ctx, "drop invalid rebate event", err, key)
			return nil
		}
		return w.reject(ctx, key, &ev, payload, err)
	}

	err := service.ApplyRebateEvent(ctx, w.affiliateSvc, &ev)
	switch {
	case err == nil && ev.Type == contracts.RebateEventTrade:
		return w.applyRecalls(ctx, key, ev.TenantID, ev.Trade.Ticket)
	case err == nil:
		return nil
	case !service.IsPermanent(err):
		w.logError(ctx, "rebate event failed, will retry", err, key)
		return err
	}
	if rejectErr := w.reject(ctx, key, &ev, payload, err); rejectErr != nil {
		return rejectErr
	}
	if errors.Is(err, service.ErrOriginalTradeNotFound) || errors.Is(err, service.ErrOriginalTradePending) {
		// The trade may have come in or been split just before the recall was recorded.
		return w.applyRecalls(ctx, key, ev.TenantID, ev.Clawback.OriginalTicket)
	}
	return nil
}

// applyRecalls returns an error to have the event delivered again; both events are safe to process twice.
func (w *TradeIngestionWorker) applyRecalls(ctx context.Context, key string, tenantID uuid.UUID, ticket string) error {
	err := w.failures.ApplyRecalls(ctx, tenantID, ticket)
	if err != nil {
		w.logError(ctx, "recorded recalls not applied, will retry", err, key)
	}
	return err
}

func (w *TradeIngestionWorker) reject(ctx context.Context, key string, ev *contracts.RebateEvent, payload []byte, cause error) error {
	w.logError(ctx, "rebate event rejected permanently", cause, key)
	if err := w.failures.Record(ctx, ev, payload, cause); err != nil {
		w.logError(ctx, "rejected rebate event not recorded, will retry", err, key)
		return err
	}
	return nil
}

func (w *TradeIngestionWorker) logError(ctx context.Context, msg string, err error, key string) {
	if w.logger != nil {
		w.logger.WithContext(ctx).Error(msg, logger.Error(err), logger.String("key", key))
	}
}

// Stop terminates the worker.
func (w *TradeIngestionWorker) Stop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cancel != nil {
		w.cancel()
	}
}
