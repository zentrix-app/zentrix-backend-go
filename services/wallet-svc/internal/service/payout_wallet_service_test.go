package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

type memWalletOtps struct {
	repository.WalletOtpRepository
	rows []*entity.WalletOtp
}

func newMemWalletOtps() *memWalletOtps {
	return &memWalletOtps{rows: make([]*entity.WalletOtp, 0)}
}

func (m *memWalletOtps) FindLatestActive(_ context.Context, userWalletID uuid.UUID) (*entity.WalletOtp, error) {
	for i := len(m.rows) - 1; i >= 0; i-- {
		otp := m.rows[i]
		if otp.UserWalletID == userWalletID && otp.UsedAt == nil {
			cp := *otp
			return &cp, nil
		}
	}
	return nil, errors.New("no active OTP found")
}

func (m *memWalletOtps) Create(_ context.Context, otp *entity.WalletOtp) error {
	cp := *otp
	m.rows = append(m.rows, &cp)
	return nil
}

func (m *memWalletOtps) Update(_ context.Context, otp *entity.WalletOtp) error {
	for i, r := range m.rows {
		if r.ID == otp.ID {
			cp := *otp
			m.rows[i] = &cp
			return nil
		}
	}
	return errors.New("otp not found")
}

func setupPayoutWalletFixture() (PayoutWalletService, *memUserWallets, *memWalletOtps, uuid.UUID, uuid.UUID) {
	tenantID := uuid.New()
	tenantUserID := uuid.New()

	userWalletRepo := newMemUserWallets()
	otpRepo := newMemWalletOtps()
	bus := messaging.NewMemoryBus()

	svc := NewPayoutWalletService(
		inlineTx{},
		userWalletRepo,
		otpRepo,
		nil,
		nil,
		bus,
	)

	return svc, userWalletRepo, otpRepo, tenantID, tenantUserID
}

func TestPayoutWalletService_RegisterWallet_Success(t *testing.T) {
	svc, _, otpRepo, tenantID, tuID := setupPayoutWalletFixture()
	ctx := context.Background()

	addr := "0x71C8451C3C4f816eC192E6b390A74f63d03C590E"
	wallet, plaintextOtp, err := svc.RegisterWallet(ctx, tenantID, tuID, addr)
	if err != nil {
		t.Fatalf("unexpected error registering wallet: %v", err)
	}

	if wallet.Status != entity.UserWalletStatusPendingOtp {
		t.Errorf("expected status PENDING_OTP, got %s", wallet.Status)
	}
	if len(plaintextOtp) != 6 {
		t.Errorf("expected 6-digit OTP, got %s", plaintextOtp)
	}

	// Verify OTP stored in repo
	latestOtp, err := otpRepo.FindLatestActive(ctx, wallet.ID)
	if err != nil {
		t.Fatalf("failed to retrieve stored OTP: %v", err)
	}
	if latestOtp.FailedAttempts != 0 {
		t.Errorf("expected 0 failed attempts, got %d", latestOtp.FailedAttempts)
	}
	if latestOtp.ExpiresAt.Before(time.Now().UTC()) {
		t.Errorf("expected expiry in future, got %v", latestOtp.ExpiresAt)
	}
}

func TestPayoutWalletService_RegisterWallet_InvalidAddress(t *testing.T) {
	svc, _, _, tenantID, tuID := setupPayoutWalletFixture()
	ctx := context.Background()

	invalidAddrs := []string{
		"invalid-address",
		"0x123", // too short
		"123456789012345678901234567890123456789012", // missing 0x
		"0xGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGG", // non-hex
	}

	for _, addr := range invalidAddrs {
		_, _, err := svc.RegisterWallet(ctx, tenantID, tuID, addr)
		if !errors.Is(err, ErrInvalidWalletAddress) {
			t.Errorf("expected ErrInvalidWalletAddress for %s, got %v", addr, err)
		}
	}
}

func TestPayoutWalletService_VerifyWalletOtp_Success(t *testing.T) {
	svc, userWalletRepo, _, tenantID, tuID := setupPayoutWalletFixture()
	ctx := context.Background()

	addr := "0x71c8451c3c4f816ec192e6b390a74f63d03c590e"
	wallet, otpCode, err := svc.RegisterWallet(ctx, tenantID, tuID, addr)
	if err != nil {
		t.Fatalf("register failed: %v", err)
	}

	// Verify with correct OTP code
	verified, err := svc.VerifyWalletOtp(ctx, tenantID, tuID, wallet.ID, otpCode)
	if err != nil {
		t.Fatalf("verification failed: %v", err)
	}

	if verified.Status != entity.UserWalletStatusActive {
		t.Errorf("expected ACTIVE status, got %s", verified.Status)
	}
	if !verified.IsDefault {
		t.Errorf("expected verified wallet to become default")
	}
	if verified.VerifiedAt == nil {
		t.Errorf("expected VerifiedAt to be set")
	}

	// Verify stored state in repository
	stored, _ := userWalletRepo.FindByID(ctx, wallet.ID)
	if stored.Status != entity.UserWalletStatusActive {
		t.Errorf("stored status not active")
	}
}

func TestPayoutWalletService_VerifyWalletOtp_Expired(t *testing.T) {
	svc, _, otpRepo, tenantID, tuID := setupPayoutWalletFixture()
	ctx := context.Background()

	addr := "0x71c8451c3c4f816ec192e6b390a74f63d03c590e"
	wallet, otpCode, err := svc.RegisterWallet(ctx, tenantID, tuID, addr)
	if err != nil {
		t.Fatalf("register failed: %v", err)
	}

	// Manually expire the OTP
	latestOtp, _ := otpRepo.FindLatestActive(ctx, wallet.ID)
	latestOtp.ExpiresAt = time.Now().UTC().Add(-1 * time.Minute)
	_ = otpRepo.Update(ctx, latestOtp)

	_, err = svc.VerifyWalletOtp(ctx, tenantID, tuID, wallet.ID, otpCode)
	if !errors.Is(err, ErrOtpExpired) {
		t.Fatalf("expected ErrOtpExpired, got %v", err)
	}
}

func TestPayoutWalletService_VerifyWalletOtp_Max5Attempts(t *testing.T) {
	svc, _, _, tenantID, tuID := setupPayoutWalletFixture()
	ctx := context.Background()

	addr := "0x71c8451c3c4f816ec192e6b390a74f63d03c590e"
	wallet, correctOtp, err := svc.RegisterWallet(ctx, tenantID, tuID, addr)
	if err != nil {
		t.Fatalf("register failed: %v", err)
	}

	// Fail 4 times with wrong code
	for i := 1; i <= 4; i++ {
		_, err := svc.VerifyWalletOtp(ctx, tenantID, tuID, wallet.ID, "000000")
		if !errors.Is(err, ErrInvalidOtp) {
			t.Fatalf("attempt %d: expected ErrInvalidOtp, got %v", i, err)
		}
	}

	// 5th attempt fails -> triggers ErrOtpTooManyFailedAttempts
	_, err = svc.VerifyWalletOtp(ctx, tenantID, tuID, wallet.ID, "000000")
	if !errors.Is(err, ErrOtpTooManyFailedAttempts) {
		t.Fatalf("5th attempt: expected ErrOtpTooManyFailedAttempts, got %v", err)
	}

	// Subsequent attempt even with CORRECT code must be rejected
	_, err = svc.VerifyWalletOtp(ctx, tenantID, tuID, wallet.ID, correctOtp)
	if !errors.Is(err, ErrOtpTooManyFailedAttempts) {
		t.Fatalf("subsequent attempt: expected ErrOtpTooManyFailedAttempts, got %v", err)
	}
}

func TestPayoutWalletService_SetDefaultAndDisable(t *testing.T) {
	svc, userWalletRepo, _, tenantID, tuID := setupPayoutWalletFixture()
	ctx := context.Background()

	w1, _, _ := svc.RegisterWallet(ctx, tenantID, tuID, "0x1111111111111111111111111111111111111111")
	w1.Status = entity.UserWalletStatusActive
	w1.IsDefault = true
	_ = userWalletRepo.Update(ctx, w1)

	w2, _, _ := svc.RegisterWallet(ctx, tenantID, tuID, "0x2222222222222222222222222222222222222222")
	w2.Status = entity.UserWalletStatusActive
	w2.IsDefault = false
	_ = userWalletRepo.Update(ctx, w2)

	if err := svc.SetDefaultWallet(ctx, tenantID, tuID, w2.ID); err != nil {
		t.Fatalf("set default failed: %v", err)
	}

	w1Updated, _ := userWalletRepo.FindByID(ctx, w1.ID)
	w2Updated, _ := userWalletRepo.FindByID(ctx, w2.ID)
	if w1Updated.IsDefault {
		t.Errorf("expected w1 to no longer be default")
	}
	if !w2Updated.IsDefault {
		t.Errorf("expected w2 to be default")
	}

	if err := svc.DisableWallet(ctx, tenantID, tuID, w1.ID); err != nil {
		t.Fatalf("disable failed: %v", err)
	}
	w1Disabled, _ := userWalletRepo.FindByID(ctx, w1.ID)
	if w1Disabled.Status != entity.UserWalletStatusDisabled {
		t.Errorf("expected DISABLED status, got %s", w1Disabled.Status)
	}
}
