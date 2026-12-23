package service

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"golang.org/x/crypto/bcrypt"
)

var (
	ErrInvalidWalletAddress     = errors.New("invalid EVM wallet address: must be 42 characters starting with 0x")
	ErrOtpExpired               = errors.New("Mã đã hết hạn, bấm để nhận mã mới")
	ErrOtpTooManyFailedAttempts = errors.New("OTP bị hủy do nhập sai quá 5 lần, phải xin mã mới")
	ErrInvalidOtp               = errors.New("Mã OTP không chính xác")
	ErrWalletNotFoundOrNotOwned = errors.New("wallet not found or not owned by user")
	ErrOtpCooldown              = errors.New("Vừa gửi mã, vui lòng đợi 1 phút rồi thử lại")
	ErrOtpDailyLimit            = errors.New("Đã vượt giới hạn mã OTP trong 24 giờ, vui lòng thử lại sau")
	ErrNoActiveOtp              = errors.New("no active OTP found, please request a new OTP")
	ErrEmailNotVerified         = errors.New("email is not verified, cannot send OTP")
)

var evmAddressRegex = regexp.MustCompile(`^0x[0-9a-fA-F]{40}$`)

const NotificationTopic = contracts.TopicNotificationEvents

// NotificationOutboxService keeps OTP emails out of the withdrawal outbox queue so failing sends cannot stall it.
const NotificationOutboxService = contracts.ServiceWallet + "-notifications"

type PayoutWalletService interface {
	RegisterWallet(ctx context.Context, tenantID, tenantUserID uuid.UUID, walletAddress string) (*entity.UserWallet, string, error)
	VerifyWalletOtp(ctx context.Context, tenantID, tenantUserID, userWalletID uuid.UUID, otpCode string) (*entity.UserWallet, error)
	ListWallets(ctx context.Context, tenantID, tenantUserID uuid.UUID) ([]*entity.UserWallet, error)
}

type payoutWalletService struct {
	txManager      repository.TransactionManager
	userWalletRepo repository.UserWalletRepository
	walletOtpRepo  repository.WalletOtpRepository
	tenantUserRepo repository.TenantUserRepository
	userRepo       repository.UserRepository
	publisher      messaging.Publisher
	outboxRepo     database.OutboxRepository
}

func NewPayoutWalletService(
	txManager repository.TransactionManager,
	userWalletRepo repository.UserWalletRepository,
	walletOtpRepo repository.WalletOtpRepository,
	tenantUserRepo repository.TenantUserRepository,
	userRepo repository.UserRepository,
	publisher messaging.Publisher,
	outboxRepo database.OutboxRepository,
) PayoutWalletService {
	return &payoutWalletService{
		txManager:      txManager,
		userWalletRepo: userWalletRepo,
		walletOtpRepo:  walletOtpRepo,
		tenantUserRepo: tenantUserRepo,
		userRepo:       userRepo,
		publisher:      publisher,
		outboxRepo:     outboxRepo,
	}
}

// RegisterWallet registers a user's payout wallet and generates an OTP for verification.
func (s *payoutWalletService) RegisterWallet(
	ctx context.Context,
	tenantID, tenantUserID uuid.UUID,
	walletAddress string,
) (*entity.UserWallet, string, error) {
	trimmedAddr := strings.TrimSpace(walletAddress)
	if !evmAddressRegex.MatchString(trimmedAddr) {
		return nil, "", ErrInvalidWalletAddress
	}
	normalizedAddr := strings.ToLower(trimmedAddr)

	var userWallet *entity.UserWallet
	var plaintextOtp string
	var recipientEmail string

	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := s.userWalletRepo.LockByTenantUser(txCtx, tenantID, tenantUserID); err != nil {
			return err
		}

		// OTP is only sent to a broker-verified email (schema §2)
		if s.tenantUserRepo != nil && s.userRepo != nil {
			tu, err := s.tenantUserRepo.FindByID(txCtx, tenantUserID)
			if err != nil {
				return err
			}
			if tu.TenantID != tenantID {
				return repository.ErrTenantUserNotFound
			}
			u, err := s.userRepo.FindByID(txCtx, tu.UserID)
			if err != nil {
				return err
			}
			if !u.EmailVerified || u.Email == "" {
				return ErrEmailNotVerified
			}
			recipientEmail = u.Email
		}

		now := time.Now().UTC()
		usage, err := s.walletOtpRepo.UsageSince(txCtx, tenantID, tenantUserID, now.Add(-entity.OtpLimitWindow))
		if err != nil {
			return err
		}
		if usage.Codes >= entity.OtpMaxCodesPerWindow || usage.FailedAttempts >= entity.OtpMaxFailsPerWindow {
			return ErrOtpDailyLimit
		}
		if usage.LastSentAt != nil && now.Sub(*usage.LastSentAt) < entity.OtpResendCooldown {
			return ErrOtpCooldown
		}

		existing, err := s.userWalletRepo.FindByAddress(txCtx, tenantID, tenantUserID, normalizedAddr)
		if err != nil {
			return err
		}

		if existing != nil {
			userWallet = existing
			// A verified address stays usable; the code only makes it the default again.
			if userWallet.Status != entity.UserWalletStatusActive {
				userWallet.Status = entity.UserWalletStatusPendingOtp
			}
			userWallet.UpdatedAt = now
			if err := s.userWalletRepo.Update(txCtx, userWallet); err != nil {
				return err
			}
		} else {
			userWallet = &entity.UserWallet{
				ID:            uuid.New(),
				TenantID:      tenantID,
				TenantUserID:  tenantUserID,
				Network:       contracts.NetworkBEP20,
				WalletAddress: normalizedAddr,
				Status:        entity.UserWalletStatusPendingOtp,
				IsDefault:     false,
				CreatedAt:     now,
				UpdatedAt:     now,
			}
			if err := s.userWalletRepo.Create(txCtx, userWallet); err != nil {
				return err
			}
		}

		n, err := rand.Int(rand.Reader, big.NewInt(900000))
		if err != nil {
			return err
		}
		plaintextOtp = fmt.Sprintf("%06d", n.Int64()+100000)

		hash, err := bcrypt.GenerateFromPassword([]byte(plaintextOtp), bcrypt.DefaultCost)
		if err != nil {
			return err
		}

		otp := &entity.WalletOtp{
			ID:             uuid.New(),
			UserWalletID:   userWallet.ID,
			OtpHash:        string(hash),
			ExpiresAt:      now.Add(entity.OtpValidityDuration),
			FailedAttempts: 0,
			CreatedAt:      now,
		}

		if err := s.walletOtpRepo.Create(txCtx, otp); err != nil {
			return err
		}

		// Enqueue Transactional Outbox message atomically with OTP creation
		if s.outboxRepo != nil && recipientEmail != "" {
			eventPayload, _ := json.Marshal(contracts.NotificationEvent{
				ID:        uuid.New().String(),
				Channel:   contracts.ChannelEmail,
				Template:  contracts.TemplateWalletOtp,
				Recipient: recipientEmail,
				Data: map[string]interface{}{
					"otp_code":        plaintextOtp,
					"expired_minutes": int(entity.OtpValidityDuration / time.Minute),
				},
				CreatedAt: time.Now().UTC().Format(time.RFC3339),
			})

			outboxMsg := &database.OutboxMessage{
				ID:        uuid.New(),
				Service:   NotificationOutboxService,
				Topic:     NotificationTopic,
				Key:       userWallet.ID.String(),
				Payload:   eventPayload,
				Status:    database.OutboxStatusPending,
				CreatedAt: time.Now().UTC(),
			}
			if err := s.outboxRepo.Save(txCtx, nil, outboxMsg); err != nil {
				return fmt.Errorf("failed to save wallet otp outbox message: %w", err)
			}
		}

		return nil
	})

	// Dispatch notification event directly only as fallback when outbox is not configured
	if err == nil && s.outboxRepo == nil && s.publisher != nil && recipientEmail != "" {
		eventPayload, _ := json.Marshal(contracts.NotificationEvent{
			ID:        uuid.New().String(),
			Channel:   contracts.ChannelEmail,
			Template:  contracts.TemplateWalletOtp,
			Recipient: recipientEmail,
			Data: map[string]interface{}{
				"otp_code":        plaintextOtp,
				"expired_minutes": 15,
			},
			CreatedAt: time.Now().UTC().Format(time.RFC3339),
		})
		_ = s.publisher.Publish(ctx, NotificationTopic, userWallet.ID.String(), eventPayload)
	}

	return userWallet, plaintextOtp, err
}

// VerifyWalletOtp verifies the OTP and activates the user's payout wallet.
func (s *payoutWalletService) VerifyWalletOtp(
	ctx context.Context,
	tenantID, tenantUserID, userWalletID uuid.UUID,
	otpCode string,
) (*entity.UserWallet, error) {
	var verifiedWallet *entity.UserWallet
	var otpErr error

	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := s.userWalletRepo.LockByTenantUser(txCtx, tenantID, tenantUserID); err != nil {
			return err
		}

		wallet, err := s.userWalletRepo.FindByID(txCtx, userWalletID)
		if err != nil || wallet.TenantID != tenantID || wallet.TenantUserID != tenantUserID {
			return ErrWalletNotFoundOrNotOwned
		}

		otp, err := s.walletOtpRepo.FindLatestActive(txCtx, wallet.ID)
		if err != nil {
			return ErrNoActiveOtp
		}

		now := time.Now().UTC()

		usage, err := s.walletOtpRepo.UsageSince(txCtx, tenantID, tenantUserID, now.Add(-entity.OtpLimitWindow))
		if err != nil {
			return err
		}
		if usage.FailedAttempts >= entity.OtpMaxFailsPerWindow {
			return ErrOtpDailyLimit
		}

		if now.After(otp.ExpiresAt) {
			return ErrOtpExpired
		}

		if otp.FailedAttempts >= entity.OtpMaxFailedAttempts {
			return ErrOtpTooManyFailedAttempts
		}

		if err := bcrypt.CompareHashAndPassword([]byte(otp.OtpHash), []byte(strings.TrimSpace(otpCode))); err != nil {
			otp.FailedAttempts++
			if err := s.walletOtpRepo.Update(txCtx, otp); err != nil {
				return err
			}
			if otp.FailedAttempts >= entity.OtpMaxFailedAttempts {
				otpErr = ErrOtpTooManyFailedAttempts
			} else {
				otpErr = ErrInvalidOtp
			}
			return nil
		}

		// Success: mark OTP used and wallet ACTIVE
		otp.UsedAt = &now
		if err := s.walletOtpRepo.Update(txCtx, otp); err != nil {
			return err
		}

		// Only one default per user; other verified wallets stay ACTIVE
		if err := s.userWalletRepo.ClearDefaults(txCtx, tenantID, tenantUserID, wallet.ID); err != nil {
			return err
		}

		wallet.Status = entity.UserWalletStatusActive
		wallet.VerifiedAt = &now
		wallet.IsDefault = true
		wallet.UpdatedAt = now
		if err := s.userWalletRepo.Update(txCtx, wallet); err != nil {
			return err
		}

		verifiedWallet = wallet
		return nil
	})
	if err != nil {
		return nil, err
	}
	if otpErr != nil {
		return nil, otpErr
	}
	return verifiedWallet, nil
}

func (s *payoutWalletService) ListWallets(ctx context.Context, tenantID, tenantUserID uuid.UUID) ([]*entity.UserWallet, error) {
	return s.userWalletRepo.FindByTenantUser(ctx, tenantID, tenantUserID)
}
