package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/testutil"
)

func TestPayoutWalletService_RegisterWallet_WithOutbox(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	tenantUserID := uuid.New()

	uwRepo := testutil.NewMockUserWalletRepository()
	otpRepo := testutil.NewMockWalletOtpRepository()
	users := &memUsers{
		users: map[uint64]*entity.User{
			1001: {ID: 1001, Email: "user@example.com", EmailVerified: true},
		},
	}
	tenantUsers := testutil.NewMockTenantUserRepository(&entity.TenantUser{
		ID:       tenantUserID,
		TenantID: tenantID,
		UserID:   1001,
	})
	outbox := &memOutbox{}
	pub := &memPublisher{}

	svc := NewPayoutWalletService(&testutil.MockTransactionManager{}, uwRepo, otpRepo, tenantUsers, users, pub, outbox)

	wallet, otp, err := svc.RegisterWallet(ctx, tenantID, tenantUserID, "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if wallet.Status != entity.UserWalletStatusPendingOtp {
		t.Errorf("expected PENDING_OTP status, got %s", wallet.Status)
	}
	if len(otp) != 6 {
		t.Errorf("expected 6-digit OTP, got %s", otp)
	}

	if len(outbox.saved) != 1 {
		t.Fatalf("expected 1 outbox message saved, got %d", len(outbox.saved))
	}
	msg := outbox.saved[0]
	if msg.Service != NotificationOutboxService {
		t.Errorf("expected service %s, got %s", NotificationOutboxService, msg.Service)
	}
	if msg.Topic != NotificationTopic {
		t.Errorf("expected topic %s, got %s", NotificationTopic, msg.Topic)
	}

	var payload map[string]interface{}
	if err := json.Unmarshal(msg.Payload, &payload); err != nil {
		t.Fatalf("failed to unmarshal outbox payload: %v", err)
	}
	if payload["template"] != "WALLET_OTP" {
		t.Errorf("expected template WALLET_OTP, got %v", payload["template"])
	}
	if payload["recipient"] != "user@example.com" {
		t.Errorf("expected recipient user@example.com, got %v", payload["recipient"])
	}

	if len(pub.published) != 0 {
		t.Errorf("expected 0 direct publish calls, got %d", len(pub.published))
	}

	verified, err := svc.VerifyWalletOtp(ctx, tenantID, tenantUserID, wallet.ID, otp)
	if err != nil {
		t.Fatalf("unexpected verify error: %v", err)
	}
	if verified.Status != entity.UserWalletStatusActive {
		t.Errorf("expected ACTIVE status after OTP verification, got %s", verified.Status)
	}
	if !verified.IsDefault {
		t.Errorf("expected verified wallet to be default")
	}

	// A second code right away is refused, whatever the address; a minute later it is sent.
	if _, _, err := svc.RegisterWallet(ctx, tenantID, tenantUserID, "0x71c6bfb773ab57324c0ed4fe3a2e33938862b535"); !errors.Is(err, ErrOtpCooldown) {
		t.Fatalf("expected ErrOtpCooldown, got %v", err)
	}
	otpRepo.Otps[0].CreatedAt = otpRepo.Otps[0].CreatedAt.Add(-entity.OtpResendCooldown)

	// Register and verify a second wallet, ensuring single active default rule
	wallet2, otp2, err := svc.RegisterWallet(ctx, tenantID, tenantUserID, "0x71c6bfb773ab57324c0ed4fe3a2e33938862b535")
	if err != nil {
		t.Fatalf("unexpected error registering second wallet: %v", err)
	}
	verified2, err := svc.VerifyWalletOtp(ctx, tenantID, tenantUserID, wallet2.ID, otp2)
	if err != nil {
		t.Fatalf("unexpected verify error for second wallet: %v", err)
	}
	if !verified2.IsDefault {
		t.Errorf("expected second verified wallet to be default")
	}
	if wallet.IsDefault {
		t.Errorf("expected first wallet to no longer be default")
	}
	if wallet.Status != entity.UserWalletStatusActive {
		t.Errorf("expected first wallet to stay ACTIVE (only the default moves), got %s", wallet.Status)
	}
}
