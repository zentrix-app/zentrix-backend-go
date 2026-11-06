package service

import (
	"context"
	"encoding/json"
	"errors"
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

	signingMu sync.Mutex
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
	return &payoutService{
		repo:                  repo,
		chainClient:           client,
		publisher:             pub,
		statusTopic:           statusTopic,
		notifTopic:            notifTopic,
		requiredConfirmations: requiredConfs,
		timeoutDuration:       timeout,
		logger:                log,
	}
}

func (s *payoutService) ProcessWithdrawalRequest(ctx context.Context, req *entity.WithdrawalRequestEvent) error {
	if req == nil {
		return fmt.Errorf("nil withdrawal request")
	}

	s.signingMu.Lock()
	locked := true
	defer func() {
		if locked {
			s.signingMu.Unlock()
		}
	}()

	if s.repo != nil {
		existing, err := s.repo.FindByID(ctx, req.WithdrawalID)
		if err == nil && existing != nil {
			if existing.Status == contracts.WithdrawalStatusBroadcast || existing.Status == contracts.WithdrawalStatusConfirmed {
				if s.logger != nil {
					s.logger.Info("withdrawal request already processed, skipping duplicate broadcast",
						logger.String("withdrawal_id", req.WithdrawalID.String()),
						logger.String("status", existing.Status),
						logger.String("tx_hash", existing.TxHash),
					)
				}
				return nil
			}

			if existing.Status == contracts.WithdrawalStatusNeedsReview {
				if s.logger != nil {
					s.logger.Warn("withdrawal request is in NEEDS_REVIEW status, skipping automatic broadcast",
						logger.String("withdrawal_id", req.WithdrawalID.String()),
					)
				}
				return nil
			}
		} else if err != nil && !errors.Is(err, repository.ErrPayoutNotFound) {
			if s.logger != nil {
				s.logger.Error("failed to check existing payout transaction in repository",
					logger.String("withdrawal_id", req.WithdrawalID.String()),
					logger.Error(err),
				)
			}
			return fmt.Errorf("failed to check existing payout transaction: %w", err)
		}
	}

	if s.logger != nil {
		s.logger.Info("processing withdrawal payout request",
			logger.String("withdrawal_id", req.WithdrawalID.String()),
			logger.String("to_address", req.ToAddress),
			logger.String("amount", req.ReceiveAmount.String()),
		)
	}

	txHash, err := s.chainClient.SendToken(ctx, req.ToAddress, req.ReceiveAmount)
	now := time.Now().UTC()
	if err != nil {
		s.signingMu.Unlock()
		locked = false
		reason := fmt.Sprintf("failed to broadcast transaction: %v", err)
		s.publishStatusUpdate(ctx, req.WithdrawalID, contracts.WithdrawalStatusFailed, nil, nil, &reason)
		return err
	}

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
		if err := s.repo.Create(ctx, tracked); err != nil {
			if s.logger != nil {
				s.logger.Error("failed to persist broadcast payout",
					logger.String("withdrawal_id", req.WithdrawalID.String()),
					logger.String("tx_hash", txHash),
					logger.Error(err),
				)
			}
			s.signingMu.Unlock()
			locked = false
			s.publishStatusUpdate(ctx, req.WithdrawalID, contracts.WithdrawalStatusBroadcast, &txHash, nil, nil)
			return fmt.Errorf("failed to persist broadcast payout: %w", err)
		}
	}

	s.signingMu.Unlock()
	locked = false

	s.publishStatusUpdate(ctx, req.WithdrawalID, contracts.WithdrawalStatusBroadcast, &txHash, nil, nil)
	return nil
}

func (s *payoutService) CheckPendingConfirmations(ctx context.Context) {
	if s.repo == nil || s.chainClient == nil {
		return
	}

	items, err := s.repo.GetPendingBroadcast(ctx)
	if err != nil {
		if s.logger != nil {
			s.logger.Error("failed to query pending broadcast payouts from repository", logger.Error(err))
		}
		return
	}

	for _, item := range items {
		now := time.Now().UTC()

		// 1. Timeout Check (> 2 hours per user-spec.md Section 6)
		if now.Sub(item.BroadcastAt) > s.timeoutDuration {
			reason := "unconfirmed transaction exceeded 2-hour timeout"
			s.publishStatusUpdate(ctx, item.WithdrawalID, contracts.WithdrawalStatusNeedsReview, &item.TxHash, nil, &reason)
			s.publishAdminAlert(ctx, item.WithdrawalID, item.TxHash, reason)

			if err := s.repo.UpdateStatus(ctx, item.WithdrawalID, contracts.WithdrawalStatusNeedsReview, nil, &reason, now); err != nil {
				if s.logger != nil {
					s.logger.Error("failed to update payout status to NEEDS_REVIEW",
						logger.Error(err),
						logger.String("withdrawal_id", item.WithdrawalID.String()),
					)
				}
			}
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

				if err := s.repo.UpdateStatus(ctx, item.WithdrawalID, contracts.WithdrawalStatusConfirmed, &blockNum, nil, now); err != nil {
					if s.logger != nil {
						s.logger.Error("failed to update payout status to CONFIRMED",
							logger.Error(err),
							logger.String("withdrawal_id", item.WithdrawalID.String()),
						)
					}
				}
			} else {
				// FAILED (reverted on-chain)
				reason := "transaction failed or reverted on BNB Smart Chain"
				s.publishStatusUpdate(ctx, item.WithdrawalID, contracts.WithdrawalStatusFailed, &item.TxHash, &blockNum, &reason)

				if err := s.repo.UpdateStatus(ctx, item.WithdrawalID, contracts.WithdrawalStatusFailed, &blockNum, &reason, now); err != nil {
					if s.logger != nil {
						s.logger.Error("failed to update payout status to FAILED",
							logger.Error(err),
							logger.String("withdrawal_id", item.WithdrawalID.String()),
						)
					}
				}
			}
		}
	}
}

func (s *payoutService) GetTrackedCount() int {
	if s.repo == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	pending, err := s.repo.GetPendingBroadcast(ctx)
	if err != nil {
		return 0
	}
	return len(pending)
}

func (s *payoutService) GetPayoutStatus(ctx context.Context, withdrawalID uuid.UUID) (*entity.TrackedPayout, error) {
	if s.repo == nil {
		return nil, repository.ErrPayoutNotFound
	}
	item, err := s.repo.FindByID(ctx, withdrawalID)
	if err != nil {
		return nil, err
	}
	return item, nil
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

	switch payout.Status {
	case contracts.WithdrawalStatusConfirmed:
		return fmt.Errorf("payout is already confirmed")
	case contracts.WithdrawalStatusBroadcast:
		return fmt.Errorf("payout is currently broadcasting; wait for confirmation or timeout")
	case contracts.WithdrawalStatusFailed, contracts.WithdrawalStatusNeedsReview:
		// Eligible for retry
	default:
		return fmt.Errorf("payout status %s cannot be retried", payout.Status)
	}

	if payout.Status == contracts.WithdrawalStatusNeedsReview && s.repo != nil {
		reason := "admin retry initiated from NEEDS_REVIEW"
		_ = s.repo.UpdateStatus(ctx, withdrawalID, contracts.WithdrawalStatusFailed, nil, &reason, time.Now().UTC())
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
