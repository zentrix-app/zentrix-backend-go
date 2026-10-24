package worker

import (
	"context"
	"encoding/json"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

const (
	TradeTopic    = "trades-ingestion"
	ClawbackTopic = "trades-clawback"
	TradeGroup    = "wallet-trade-consumer"
)

// TradeIngestionWorker consumes trade and clawback events asynchronously from Kafka or message bus.
type TradeIngestionWorker struct {
	subscriber   messaging.Subscriber
	affiliateSvc service.AffiliateService
	logger       logger.Logger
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

// Start subscribes to trade and clawback topics.
func (w *TradeIngestionWorker) Start(ctx context.Context) error {
	if w.subscriber == nil {
		return nil
	}

	// 1. Subscribe to Trade Ingestion topic
	err := w.subscriber.Subscribe(ctx, TradeTopic, TradeGroup, func(msgCtx context.Context, key string, payload []byte) error {
		var cmd service.IngestTradeCommand
		if err := json.Unmarshal(payload, &cmd); err != nil {
			if w.logger != nil {
				w.logger.Error("failed to unmarshal trade command", logger.Error(err))
			}
			return nil
		}

		_, _, err := w.affiliateSvc.ProcessTrade(msgCtx, cmd)
		if err != nil {
			if w.logger != nil {
				w.logger.Error("async process trade error", logger.Error(err), logger.String("tx_id", cmd.ExternalTransactionID))
			}
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}

	// 2. Subscribe to Clawback topic
	err = w.subscriber.Subscribe(ctx, ClawbackTopic, TradeGroup, func(msgCtx context.Context, key string, payload []byte) error {
		var cmd service.IngestClawbackCommand
		if err := json.Unmarshal(payload, &cmd); err != nil {
			if w.logger != nil {
				w.logger.Error("failed to unmarshal clawback command", logger.Error(err))
			}
			return nil
		}

		_, _, err := w.affiliateSvc.ProcessClawback(msgCtx, cmd)
		if err != nil {
			if w.logger != nil {
				w.logger.Error("async process clawback error", logger.Error(err), logger.String("tx_id", cmd.ExternalTransactionID))
			}
			return err
		}
		return nil
	})

	return err
}
