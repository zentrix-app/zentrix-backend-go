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
	ErrPayoutWalletInUse        = errors.New("Đang có lệnh rút về ví này, vui lòng đợi lệnh hoàn tất rồi xóa")
	ErrAddressSanctioned        = errors.New("Địa chỉ ví này không được hỗ trợ, vui lòng dùng địa chỉ khác")
	ErrAddressScreenUnavailable = errors.New("Chưa kiểm tra được địa chỉ ví, vui lòng thử lại sau ít phút")
)

var evmAddressRegex = regexp.MustCompile(`^0x[0-9a-fA-F]{40}$`)

const NotificationTopic = contracts.TopicNotificationEvents

// NotificationOutboxService keeps OTP emails out of the withdrawal outbox queue so failing sends cannot stall it.
const NotificationOutboxService = contracts.ServiceWallet + "-notifications"

type PayoutWalletService interface {
	RegisterWallet(ctx context.Context, tenantID, tenantUserID uuid.UUID, walletAddress string) (*entity.UserWallet, string, error)
	VerifyWalletOtp(ctx context.Context, tenantID, tenantUserID, userWalletID uuid.UUID, otpCode string) (*entity.UserWallet, error)
	ListWallets(ctx context.Context, tenantID, tenantUserID uuid.UUID) ([]*entity.UserWallet, error)
	// RemoveWallet disables an address, unless a withdrawal to it is still running.
	RemoveWallet(ctx context.Context, tenantID, tenantUserID, userWalletID uuid.UUID) (*entity.UserWallet, error)
}

// AddressScreenFunc reports whether an address is on a sanctions list; an error means nobody can tell right now.
type AddressScreenFunc func(ctx context.Context, address string) (sanctioned bool, err error)

// addressScreenTimeout bounds the lookup behind one registration.
const addressScreenTimeout = 10 * time.Second

// PayoutWalletOption configures optional payout wallet behaviour.
type PayoutWalletOption func(*payoutWalletService)

// WithPayoutWalletCooldown delays withdrawals to an address added after the member's first one; zero turns it off.
func WithPayoutWalletCooldown(d time.Duration) PayoutWalletOption {
	return func(s *payoutWalletService) { s.cooldown = d }
}

// WithAddressScreen refuses sanctioned addresses at registration; nil turns it off.
func WithAddressScreen(screen AddressScreenFunc) PayoutWalletOption {
	return func(s *payoutWalletService) { s.screen = screen }
}

type payoutWalletService struct {
	txManager      repository.TransactionManager
	userWalletRepo repository.UserWalletRepository
	walletOtpRepo  repository.WalletOtpRepository
	tenantUserRepo repository.TenantUserRepository
	userRepo       repository.UserRepository
	publisher      messaging.Publisher
	outboxRepo     database.OutboxRepository
	notifier       *Notifier
	cooldown       time.Duration
	screen         AddressScreenFunc
}

func NewPayoutWalletService(
	txManager repository.TransactionManager,
	userWalletRepo repository.UserWalletRepository,
	walletOtpRepo repository.WalletOtpRepository,
	tenantUserRepo repository.TenantUserRepository,
	userRepo repository.UserRepository,
	publisher messaging.Publisher,
	outboxRepo database.OutboxRepository,
	opts ...PayoutWalletOption,
) PayoutWalletService {
	s := &payoutWalletService{
		txManager:      txManager,
		userWalletRepo: userWalletRepo,
		walletOtpRepo:  walletOtpRepo,
		tenantUserRepo: tenantUserRepo,
		userRepo:       userRepo,
		publisher:      publisher,
		outboxRepo:     outboxRepo,
		notifier:       NewNotifier(outboxRepo),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func (s *payoutWalletService) screenAddress(ctx context.Context, address string) error {
	if s.screen == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, addressScreenTimeout)
	defer cancel()
	sanctioned, err := s.screen(ctx, address)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrAddressScreenUnavailable, err)
	}
	if sanctioned {
		return ErrAddressSanctioned
	}
	return nil
}

// otpRecipient is the member's broker-verified email, the only address a code goes to (schema §2).
func (s *payoutWalletService) otpRecipient(ctx context.Context, tenantID, tenantUserID uuid.UUID) (string, error) {
	if s.tenantUserRepo == nil || s.userRepo == nil {
		return "", nil
	}
	tu, err := s.tenantUserRepo.FindByID(ctx, tenantUserID)
	if err != nil {
		return "", err
	}
	if tu.TenantID != tenantID {
		return "", repository.ErrTenantUserNotFound
	}
	u, err := s.userRepo.FindByID(ctx, tu.UserID)
	if err != nil {
		return "", err
	}
	if tu.ContactEmail != "" { // only ever stored once the broker verified it
		return tu.ContactEmail, nil
	}
	if !u.EmailVerified || u.Email == "" {
		return "", ErrEmailNotVerified
	}
	return u.Email, nil
}

// checkMaySendOtp applies the member's limits over every address; call it under LockByTenantUser.
func (s *payoutWalletService) checkMaySendOtp(ctx context.Context, tenantID, tenantUserID uuid.UUID, now time.Time) error {
	usage, err := s.walletOtpRepo.UsageSince(ctx, tenantID, tenantUserID, now.Add(-entity.OtpLimitWindow))
	if err != nil {
		return err
	}
	if usage.Codes >= entity.OtpMaxCodesPerWindow || usage.FailedAttempts >= entity.OtpMaxFailsPerWindow {
		return ErrOtpDailyLimit
	}
	if usage.LastSentAt != nil && now.Sub(*usage.LastSentAt) < entity.OtpResendCooldown {
		return ErrOtpCooldown
	}
	return nil
}

// pendingWallet saves the address as waiting for its code. A verified address stays usable; the code only makes it the
// default again.
func (s *payoutWalletService) pendingWallet(ctx context.Context, tenantID, tenantUserID uuid.UUID, address string, now time.Time) (*entity.UserWallet, error) {
	wallet, err := s.userWalletRepo.FindByAddress(ctx, tenantID, tenantUserID, address)
	if err != nil {
		return nil, err
	}
	if wallet != nil {
		if wallet.Status != entity.UserWalletStatusActive {
			wallet.Status = entity.UserWalletStatusPendingOtp
		}
		wallet.UpdatedAt = now
		return wallet, s.userWalletRepo.Update(ctx, wallet)
	}
	wallet = &entity.UserWallet{
		ID:            uuid.New(),
		TenantID:      tenantID,
		TenantUserID:  tenantUserID,
		Network:       contracts.NetworkBEP20,
		WalletAddress: address,
		Status:        entity.UserWalletStatusPendingOtp,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	return wallet, s.userWalletRepo.Create(ctx, wallet)
}

// createOtp stores the hash of a new code and returns the code.
func (s *payoutWalletService) createOtp(ctx context.Context, userWalletID uuid.UUID, now time.Time) (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(900000))
	if err != nil {
		return "", err
	}
	code := fmt.Sprintf("%06d", n.Int64()+100000)
	hash, err := bcrypt.GenerateFromPassword([]byte(code), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return code, s.walletOtpRepo.Create(ctx, &entity.WalletOtp{
		ID:           uuid.New(),
		UserWalletID: userWalletID,
		OtpHash:      string(hash),
		ExpiresAt:    now.Add(entity.OtpValidityDuration),
		CreatedAt:    now,
	})
}

func otpEmail(recipient, code string, now time.Time) contracts.NotificationEvent {
	return contracts.NotificationEvent{
		ID:        uuid.NewString(),
		Channel:   contracts.ChannelEmail,
		Template:  contracts.TemplateWalletOtp,
		Recipient: recipient,
		Data: map[string]any{
			"otp_code":        code,
			"expired_minutes": int(entity.OtpValidityDuration / time.Minute),
		},
		CreatedAt: now.Format(time.RFC3339),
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
	if err := s.screenAddress(ctx, normalizedAddr); err != nil {
		return nil, "", err
	}

	var userWallet *entity.UserWallet
	var plaintextOtp string
	var email contracts.NotificationEvent

	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := s.userWalletRepo.LockByTenantUser(txCtx, tenantID, tenantUserID); err != nil {
			return err
		}

		recipient, err := s.otpRecipient(txCtx, tenantID, tenantUserID)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if err := s.checkMaySendOtp(txCtx, tenantID, tenantUserID, now); err != nil {
			return err
		}
		if userWallet, err = s.pendingWallet(txCtx, tenantID, tenantUserID, normalizedAddr, now); err != nil {
			return err
		}
		if plaintextOtp, err = s.createOtp(txCtx, userWallet.ID, now); err != nil {
			return err
		}
		if recipient == "" {
			return nil
		}
		email = otpEmail(recipient, plaintextOtp, now)
		return saveOutbox(txCtx, s.outboxRepo, NotificationOutboxService, NotificationTopic, userWallet.ID.String(), email)
	})

	// Dispatch notification event directly only as fallback when outbox is not configured
	if err == nil && s.outboxRepo == nil && s.publisher != nil && email.Recipient != "" {
		payload, _ := json.Marshal(email)
		_ = s.publisher.Publish(ctx, NotificationTopic, userWallet.ID.String(), payload)
	}

	return userWallet, plaintextOtp, err
}

// openOtp returns the wallet's latest code while it can still be tried.
func (s *payoutWalletService) openOtp(ctx context.Context, wallet *entity.UserWallet, now time.Time) (*entity.WalletOtp, error) {
	// Removing an address cancels the code that was sent for it.
	if wallet.Status == entity.UserWalletStatusDisabled {
		return nil, ErrNoActiveOtp
	}
	otp, err := s.walletOtpRepo.FindLatestActive(ctx, wallet.ID)
	if err != nil {
		return nil, ErrNoActiveOtp
	}
	usage, err := s.walletOtpRepo.UsageSince(ctx, wallet.TenantID, wallet.TenantUserID, now.Add(-entity.OtpLimitWindow))
	if err != nil {
		return nil, err
	}
	switch {
	case usage.FailedAttempts >= entity.OtpMaxFailsPerWindow:
		return nil, ErrOtpDailyLimit
	case now.After(otp.ExpiresAt):
		return nil, ErrOtpExpired
	case otp.FailedAttempts >= entity.OtpMaxFailedAttempts:
		return nil, ErrOtpTooManyFailedAttempts
	}
	return otp, nil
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
		now := time.Now().UTC()
		otp, err := s.openOtp(txCtx, wallet, now)
		if err != nil {
			return err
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

		added := wallet.Status != entity.UserWalletStatusActive
		if added {
			if err := s.startCooldown(txCtx, wallet, now); err != nil {
				return err
			}
		}
		wallet.Status = entity.UserWalletStatusActive
		wallet.VerifiedAt = &now
		wallet.IsDefault = true
		wallet.UpdatedAt = now
		if err := s.userWalletRepo.Update(txCtx, wallet); err != nil {
			return err
		}

		verifiedWallet = wallet
		if !added {
			return nil
		}
		return s.notifier.Member(txCtx, walletAddedNotice(wallet))
	})
	if err != nil {
		return nil, err
	}
	if otpErr != nil {
		return nil, otpErr
	}
	return verifiedWallet, nil
}

// startCooldown sets when a newly activated address becomes usable. Someone who takes over an account has to wait before
// money can leave to a new address, and the member is warned meanwhile; the first address has nothing to protect.
func (s *payoutWalletService) startCooldown(ctx context.Context, wallet *entity.UserWallet, now time.Time) error {
	if s.cooldown <= 0 {
		wallet.UsableAt = nil
		return nil
	}
	other, err := s.userWalletRepo.HasOtherVerified(ctx, wallet.TenantID, wallet.TenantUserID, wallet.ID)
	if err != nil || !other {
		return err
	}
	usableAt := now.Add(s.cooldown)
	wallet.UsableAt = &usableAt
	return nil
}

func walletAddedNotice(w *entity.UserWallet) contracts.MemberNotice {
	message := fmt.Sprintf("Ví %s đã được thêm vào tài khoản của bạn.", maskAddress(w.WalletAddress))
	if w.UsableAt != nil {
		message += fmt.Sprintf(" Bạn rút về ví này được từ %s (giờ Việt Nam).", w.UsableAt.In(vietnamTime).Format("15:04 02/01/2006"))
	}
	return contracts.MemberNotice{
		TenantID: w.TenantID, TenantUserID: w.TenantUserID, Kind: contracts.NoticePayoutWallet,
		Title:   "Đã thêm ví nhận tiền",
		Message: message + " Nếu không phải bạn, hãy liên hệ hỗ trợ ngay.",
		Ref:     w.ID.String(),
	}
}

func maskAddress(address string) string {
	if len(address) < 12 {
		return address
	}
	return address[:6] + "…" + address[len(address)-4:]
}

func (s *payoutWalletService) RemoveWallet(ctx context.Context, tenantID, tenantUserID, userWalletID uuid.UUID) (*entity.UserWallet, error) {
	var removed *entity.UserWallet
	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		// The same lock as a withdrawal request, so none can start to this address meanwhile.
		if err := s.userWalletRepo.LockByTenantUser(txCtx, tenantID, tenantUserID); err != nil {
			return err
		}
		wallet, err := s.userWalletRepo.FindByID(txCtx, userWalletID)
		if err != nil && !errors.Is(err, repository.ErrWalletNotFound) {
			return err
		}
		if err != nil || wallet.TenantID != tenantID || wallet.TenantUserID != tenantUserID || wallet.Status == entity.UserWalletStatusDisabled {
			return ErrWalletNotFoundOrNotOwned
		}
		busy, err := s.userWalletRepo.HasInFlight(txCtx, wallet.ID)
		if err != nil {
			return err
		}
		if busy {
			return ErrPayoutWalletInUse
		}
		wasActive := wallet.Status == entity.UserWalletStatusActive
		if err := s.userWalletRepo.Remove(txCtx, wallet); err != nil {
			return err
		}
		removed = wallet
		if !wasActive {
			return nil
		}
		return s.notifier.Member(txCtx, contracts.MemberNotice{
			TenantID: tenantID, TenantUserID: tenantUserID, Kind: contracts.NoticePayoutWallet,
			Title:   "Đã xóa ví nhận tiền",
			Message: fmt.Sprintf("Ví %s đã được xóa khỏi tài khoản của bạn. Nếu không phải bạn, hãy liên hệ hỗ trợ ngay.", maskAddress(wallet.WalletAddress)),
			Ref:     wallet.ID.String(),
		})
	})
	if err != nil {
		return nil, err
	}
	return removed, nil
}

func (s *payoutWalletService) ListWallets(ctx context.Context, tenantID, tenantUserID uuid.UUID) ([]*entity.UserWallet, error) {
	return s.userWalletRepo.FindByTenantUser(ctx, tenantID, tenantUserID)
}
