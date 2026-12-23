package worker

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

const TradeGroup = "wallet-trade-consumer"

// TradeIngestionWorker consumes broker trades and clawbacks (contracts.TopicRebateEvents)
// and splits / reverses the commissions.
type TradeIngestionWorker struct {
	subscriber   messaging.Subscriber
	affiliateSvc service.AffiliateService
	logger       logger.Logger
	cancel       context.CancelFunc
	mu           sync.Mutex
}

// NewTradeIngestionWorker creates a TradeIngestionWorker.
func NewTradeIngestionWorker(
	sub messaging.Subscriber,
	affiliateSvc service.AffiliateService,
	log logger.Logger,
) *TradeIngestionWorker {
	return &TradeIngestionWorker{
		subscriber:   sub,
		affiliateSvc: affiliateSvc,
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

// Handle processes one message. Returning an error makes the subscriber retry
// (then dead-letter), so only transient failures are returned: a malformed
// message or a permanent business rejection is logged and committed.
func (w *TradeIngestionWorker) Handle(ctx context.Context, key string, payload []byte) error {
	var ev contracts.RebateEvent
	if err := json.Unmarshal(payload, &ev); err != nil {
		w.logError("drop malformed rebate event", err, key)
		return nil
	}
	if err := ev.Validate(); err != nil {
		w.logError("drop invalid rebate event", err, key)
		return nil
	}

	var err error
	switch ev.Type {
	case contracts.RebateEventTrade:
		t := ev.Trade
		_, _, err = w.affiliateSvc.ProcessTrade(ctx, service.IngestTradeCommand{
			TenantID:              ev.TenantID,
			TenantUserID:          t.TenantUserID,
			AllowLateClaim:        true,
			TradingAccountID:      t.TradingAccountID,
			ExternalTransactionID: t.Ticket,
			Symbol:                t.Symbol,
			Lots:                  t.Lots,
			OpenTime:              t.OpenTime,
			CloseTime:             t.CloseTime,
			RebateAmount:          t.RebateAmount,
			RebateCurrency:        t.RebateCurrency,
		})
	case contracts.RebateEventClawback:
		c := ev.Clawback
		_, _, err = w.affiliateSvc.ProcessClawback(ctx, service.IngestClawbackCommand{
			TenantID:                      ev.TenantID,
			ExternalTransactionID:         c.ClawbackID,
			OriginalExternalTransactionID: c.OriginalTicket,
			RecallAmount:                  c.Amount,
			Currency:                      c.Currency,
		})
	}

	if err == nil {
		return nil
	}
	if service.IsPermanent(err) {
		w.logError("rebate event rejected permanently", err, key)
		return nil
	}
	w.logError("rebate event failed, will retry", err, key)
	return err
}

func (w *TradeIngestionWorker) logError(msg string, err error, key string) {
	if w.logger != nil {
		w.logger.Error(msg, logger.Error(err), logger.String("key", key))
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
