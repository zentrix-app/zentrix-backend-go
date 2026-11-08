package service

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/blockchain"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/repository"
)

type PayoutService interface {
	ProcessWithdrawalRequest(ctx context.Context, req *entity.WithdrawalRequestEvent) error
	CheckPendingConfirmations(ctx context.Context)
	GetTrackedCount() int
	GetPayoutStatus(ctx context.Context, withdrawalID uuid.UUID) (*entity.TrackedPayout, error)
	GetHotWalletBalance(ctx context.Context) (map[string]interface{}, error)
	RetryPayout(ctx context.Context, withdrawalID uuid.UUID) error
}

type payoutService struct {
	repo                  repository.PayoutRepository
	chainClient           blockchain.ChainClient
	publisher             messaging.Publisher
	statusTopic           string
	notifTopic            string
	requiredConfirmations int64
	timeoutDuration       time.Duration
	logger                logger.Logger

	mu      sync.RWMutex
	tracked map[uuid.UUID]*entity.TrackedPayout
}

func NewPayoutService(
	repo repository.PayoutRepository,
	client blockchain.ChainClient,
	pub messaging.Publisher,
	statusTopic string,
	notifTopic string,
	requiredConfs int64,
	timeout time.Duration,
	log logger.Logger,
) PayoutService {
	s := &payoutService{
		repo:                  repo,
		chainClient:           client,
		publisher:             pub,
		statusTopic:           statusTopic,
		notifTopic:            notifTopic,
		requiredConfirmations: requiredConfs,
		timeoutDuration:       timeout,
		logger:                log,
		tracked:               make(map[uuid.UUID]*entity.TrackedPayout),
	}

	// Recover pending BROADCAST transactions from database on startup
	if repo != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if pending, err := repo.GetPendingBroadcast(ctx); err == nil {
			for _, p := range pending {
				s.tracked[p.WithdrawalID] = p
			}
			if log != nil && len(pending) > 0 {
				log.Info("recovered pending payout transactions from database", logger.Int("count", len(pending)))
			}
		} else if log != nil {
			log.Warn("failed to recover pending payouts from database", logger.Error(err))
		}
	}

	return s
}

func (s *payoutService) ProcessWithdrawalRequest(ctx context.Context, req *entity.WithdrawalRequestEvent) error {
	if req == nil {
		return fmt.Errorf("nil withdrawal request")
	}

	// Idempotency check: if already tracked in memory or exists in database, skip re-broadcasting
	s.mu.RLock()
	if _, exists := s.tracked[req.WithdrawalID]; exists {
		s.mu.RUnlock()
		if s.logger != nil {
			s.logger.Info("withdrawal request already tracked, skipping duplicate broadcast",
				logger.String("withdrawal_id", req.WithdrawalID.String()),
			)
		}
		return nil
	}
	s.mu.RUnlock()

	if s.repo != nil {
		existing, err := s.repo.FindByID(ctx, req.WithdrawalID)
		if err == nil && existing != nil {
			if s.logger != nil {
				s.logger.Info("withdrawal request already exists in repository, skipping duplicate broadcast",
					logger.String("withdrawal_id", req.WithdrawalID.String()),
					logger.String("status", existing.Status),
				)
			}
			return nil
		}
	}

	if s.logger != nil {
		s.logger.Info("processing withdrawal payout request",
			logger.String("withdrawal_id", req.WithdrawalID.String()),
			logger.String("to_address", req.ToAddress),
			logger.String("amount", req.ReceiveAmount.String()),
		)
	}

	// 1. Send BEP-20 transaction via ChainClient
	txHash, err := s.chainClient.SendToken(ctx, req.ToAddress, req.ReceiveAmount)
	now := time.Now().UTC()
	if err != nil {
		reason := fmt.Sprintf("failed to broadcast transaction: %v", err)
		s.publishStatusUpdate(ctx, req.WithdrawalID, contracts.WithdrawalStatusFailed, nil, nil, &reason)
		return err
	}

	// 2. Publish BROADCAST status update to Kafka
	s.publishStatusUpdate(ctx, req.WithdrawalID, contracts.WithdrawalStatusBroadcast, &txHash, nil, nil)

	// 3. Register into database and in-memory tracking queue for block confirmation
	tracked := &entity.TrackedPayout{
		WithdrawalID:   req.WithdrawalID,
		TenantID:       req.TenantID,
		TenantUserID:   req.TenantUserID,
		RecipientEmail: req.RecipientEmail,
		ToAddress:      req.ToAddress,
		ReceiveAmount:  req.ReceiveAmount,
		TxHash:         txHash,
		Status:         contracts.WithdrawalStatusBroadcast,
		BroadcastAt:    now,
		UpdatedAt:      now,
	}

	if s.repo != nil {
		if err := s.repo.Create(ctx, tracked); err != nil && s.logger != nil {
			s.logger.Error("failed to persist broadcast payout", logger.Error(err))
		}
	}

	s.mu.Lock()
	s.tracked[req.WithdrawalID] = tracked
	s.mu.Unlock()

	return nil
}

func (s *payoutService) CheckPendingConfirmations(ctx context.Context) {
	s.mu.RLock()
	items := make([]*entity.TrackedPayout, 0, len(s.tracked))
	for _, item := range s.tracked {
		items = append(items, item)
	}
	s.mu.RUnlock()

	for _, item := range items {
		now := time.Now().UTC()

		// 1. Timeout Check (> 2 hours per user-spec.md Section 6)
		if now.Sub(item.BroadcastAt) > s.timeoutDuration {
			reason := "unconfirmed transaction exceeded 2-hour timeout"
			s.publishStatusUpdate(ctx, item.WithdrawalID, contracts.WithdrawalStatusNeedsReview, &item.TxHash, nil, &reason)
			s.publishAdminAlert(ctx, item.WithdrawalID, item.TxHash, reason)

			if s.repo != nil {
				_ = s.repo.UpdateStatus(ctx, item.WithdrawalID, contracts.WithdrawalStatusNeedsReview, nil, &reason, now)
			}

			s.mu.Lock()
			delete(s.tracked, item.WithdrawalID)
			s.mu.Unlock()
			continue
		}

		// 2. Query receipt from chain
		confirmed, success, blockNum, _, err := s.chainClient.GetTransactionReceipt(ctx, item.TxHash)
		if err != nil {
			continue // Wait next poll cycle
		}

		if confirmed {
			if success {
				// CONFIRMED (15 blocks reached)
				s.publishStatusUpdate(ctx, item.WithdrawalID, contracts.WithdrawalStatusConfirmed, &item.TxHash, &blockNum, nil)
				s.publishPayoutReceipt(ctx, item)

				if s.repo != nil {
					_ = s.repo.UpdateStatus(ctx, item.WithdrawalID, contracts.WithdrawalStatusConfirmed, &blockNum, nil, now)
				}
			} else {
				// FAILED (reverted on-chain)
				reason := "transaction failed or reverted on BNB Smart Chain"
				s.publishStatusUpdate(ctx, item.WithdrawalID, contracts.WithdrawalStatusFailed, &item.TxHash, &blockNum, &reason)

				if s.repo != nil {
					_ = s.repo.UpdateStatus(ctx, item.WithdrawalID, contracts.WithdrawalStatusFailed, &blockNum, &reason, now)
				}
			}

			s.mu.Lock()
			delete(s.tracked, item.WithdrawalID)
			s.mu.Unlock()
		}
	}
}

func (s *payoutService) GetTrackedCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.tracked)
}

func (s *payoutService) GetPayoutStatus(ctx context.Context, withdrawalID uuid.UUID) (*entity.TrackedPayout, error) {
	s.mu.RLock()
	if item, ok := s.tracked[withdrawalID]; ok {
		s.mu.RUnlock()
		return item, nil
	}
	s.mu.RUnlock()

	if s.repo != nil {
		if item, err := s.repo.FindByID(ctx, withdrawalID); err == nil && item != nil {
			return item, nil
		}
	}

	return nil, fmt.Errorf("payout transaction not found")
}

func (s *payoutService) GetHotWalletBalance(ctx context.Context) (map[string]interface{}, error) {
	nativeGas, usdt, err := s.chainClient.GetHotWalletBalance(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{
		"network":        "BNB Smart Chain (BEP-20)",
		"native_gas_bnb": nativeGas.String(),
		"token_usdt":     usdt.String(),
		"tracked_count":  s.GetTrackedCount(),
	}, nil
}

func (s *payoutService) RetryPayout(ctx context.Context, withdrawalID uuid.UUID) error {
	payout, err := s.GetPayoutStatus(ctx, withdrawalID)
	if err != nil {
		return err
	}
	if payout.Status == contracts.WithdrawalStatusConfirmed {
		return fmt.Errorf("payout is already confirmed")
	}

	req := &entity.WithdrawalRequestEvent{
		WithdrawalID:   payout.WithdrawalID,
		TenantID:       payout.TenantID,
		TenantUserID:   payout.TenantUserID,
		RecipientEmail: payout.RecipientEmail,
		ToAddress:      payout.ToAddress,
		ReceiveAmount:  payout.ReceiveAmount,
		Network:        contracts.NetworkBEP20,
	}
	return s.ProcessWithdrawalRequest(ctx, req)
}

func (s *payoutService) publishStatusUpdate(
	ctx context.Context,
	withdrawalID uuid.UUID,
	status string,
	txHash *string,
	blockNum *int64,
	failureReason *string,
) {
	if s.publisher == nil {
		return
	}

	event := entity.WithdrawalStatusUpdateEvent{
		WithdrawalID:  withdrawalID,
		Status:        status,
		TxHash:        txHash,
		BlockNumber:   blockNum,
		FailureReason: failureReason,
		UpdatedAt:     time.Now().UTC(),
	}

	payload, err := json.Marshal(event)
	if err == nil {
		_ = s.publisher.Publish(ctx, s.statusTopic, withdrawalID.String(), payload)
	}
}

func (s *payoutService) publishPayoutReceipt(ctx context.Context, item *entity.TrackedPayout) {
	if s.publisher == nil {
		return
	}

	recipient := item.RecipientEmail
	if recipient == "" {
		recipient = "trader@gmail.com"
	}

	notifPayload, err := json.Marshal(contracts.NotificationEvent{
		ID:        uuid.New().String(),
		Channel:   contracts.ChannelEmail,
		Template:  contracts.TemplatePayoutReceipt,
		Recipient: recipient,
		Data: map[string]interface{}{
			"amount":         item.ReceiveAmount.String(),
			"fee":            "0.200000",
			"receive_amount": item.ReceiveAmount.String(),
			"wallet_address": item.ToAddress,
			"tx_hash":        item.TxHash,
		},
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err == nil {
		_ = s.publisher.Publish(ctx, s.notifTopic, item.WithdrawalID.String(), notifPayload)
	}
}

func (s *payoutService) publishAdminAlert(ctx context.Context, withdrawalID uuid.UUID, txHash, reason string) {
	if s.publisher == nil {
		return
	}

	alertPayload, err := json.Marshal(contracts.NotificationEvent{
		ID:        uuid.New().String(),
		Channel:   contracts.ChannelTelegram,
		Template:  contracts.TemplateAdminAlert,
		Recipient: "admin-alert-group",
		Data: map[string]interface{}{
			"withdrawal_id": withdrawalID.String(),
			"tx_hash":       txHash,
			"reason":        reason,
			"severity":      "HIGH",
		},
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err == nil {
		_ = s.publisher.Publish(ctx, s.notifTopic, withdrawalID.String(), alertPayload)
	}
}
