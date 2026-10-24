package service

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/domain"
	"gorm.io/gorm"
)

type IngestionSummary struct {
	TotalProcessed int      `json:"total_processed"`
	TotalPublished int      `json:"total_published"`
	TotalSkipped   int      `json:"total_skipped"`
	Errors         []string `json:"errors,omitempty"`
}

type IngestionService interface {
	IngestTrades(ctx context.Context, tenantID uuid.UUID, trades []domain.RawBrokerTrade) (*IngestionSummary, error)
}

type ingestionService struct {
	db            *gorm.DB
	publisher     messaging.Publisher
	tradeTopic    string
	clawbackTopic string
	logger        logger.Logger
}

func NewIngestionService(
	db *gorm.DB,
	pub messaging.Publisher,
	tradeTopic string,
	clawbackTopic string,
	log logger.Logger,
) IngestionService {
	return &ingestionService{
		db:            db,
		publisher:     pub,
		tradeTopic:    tradeTopic,
		clawbackTopic: clawbackTopic,
		logger:        log,
	}
}

func (s *ingestionService) IngestTrades(ctx context.Context, tenantID uuid.UUID, trades []domain.RawBrokerTrade) (*IngestionSummary, error) {
	summary := &IngestionSummary{
		TotalProcessed: len(trades),
		Errors:         make([]string, 0),
	}

	// Batch resolve active trading accounts to prevent N+1 queries
	accountMap := make(map[string]domain.TradingAccount)
	if s.db != nil && len(trades) > 0 {
		accountNumberSet := make(map[string]struct{})
		for _, t := range trades {
			if t.AccountNumber != "" {
				accountNumberSet[t.AccountNumber] = struct{}{}
			}
		}

		accountNumbers := make([]string, 0, len(accountNumberSet))
		for acc := range accountNumberSet {
			accountNumbers = append(accountNumbers, acc)
		}

		// Fetch in batches of 1000 to respect SQL parameter limits
		const batchSize = 1000
		for i := 0; i < len(accountNumbers); i += batchSize {
			end := i + batchSize
			if end > len(accountNumbers) {
				end = len(accountNumbers)
			}
			chunk := accountNumbers[i:end]

			var accounts []domain.TradingAccount
			if err := s.db.WithContext(ctx).
				Where("tenant_id = ? AND account_number IN (?) AND status = 'ACTIVE'", tenantID, chunk).
				Find(&accounts).Error; err != nil {
				return nil, fmt.Errorf("failed to batch query trading accounts: %w", err)
			}
			for _, acc := range accounts {
				accountMap[acc.AccountNumber] = acc
			}
		}
	}

	for _, trade := range trades {
		var account domain.TradingAccount
		if s.db != nil {
			var ok bool
			account, ok = accountMap[trade.AccountNumber]
			if !ok {
				summary.TotalSkipped++
				if s.logger != nil {
					s.logger.Warn("trading account not registered in zentrix",
						logger.String("account_number", trade.AccountNumber),
						logger.String("tenant_id", tenantID.String()),
					)
				}
				continue
			}
		} else {
			// Mock mapping for unit testing when DB is nil
			account = domain.TradingAccount{
				ID:           uuid.New(),
				TenantID:     tenantID,
				TenantUserID: uuid.New(),
			}
		}

		cmd := domain.IngestTradeCommand{
			TenantID:              tenantID,
			TenantUserID:          account.TenantUserID,
			TradingAccountID:      account.ID,
			ExternalTransactionID: trade.TicketID,
			Symbol:                trade.Symbol,
			Lots:                  trade.Lots,
			CloseTime:             trade.CloseTime,
			RebateAmount:          trade.RebateAmount,
			RebateCurrency:        trade.RebateCurrency,
		}

		payload, err := json.Marshal(cmd)
		if err != nil {
			summary.Errors = append(summary.Errors, fmt.Sprintf("failed to marshal trade %s: %v", trade.TicketID, err))
			continue
		}

		targetTopic := s.tradeTopic
		if trade.RebateAmount.IsNegative() {
			targetTopic = s.clawbackTopic
		}

		if s.publisher != nil {
			if err := s.publisher.Publish(ctx, targetTopic, account.TenantUserID.String(), payload); err != nil {
				summary.Errors = append(summary.Errors, fmt.Sprintf("failed to publish trade %s to kafka: %v", trade.TicketID, err))
				continue
			}
		}

		summary.TotalPublished++
	}

	return summary, nil
}
