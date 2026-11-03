package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

type memUserWallets struct {
	repository.UserWalletRepository
	wallets []*entity.UserWallet
}

func (m *memUserWallets) Create(_ context.Context, w *entity.UserWallet) error {
	m.wallets = append(m.wallets, w)
	return nil
}

func (m *memUserWallets) FindByID(_ context.Context, id uuid.UUID) (*entity.UserWallet, error) {
	for _, w := range m.wallets {
		if w.ID == id {
			return w, nil
		}
	}
	return nil, repository.ErrWalletNotFound
}

func (m *memUserWallets) FindByAddress(_ context.Context, tenantID, tenantUserID uuid.UUID, addr string) (*entity.UserWallet, error) {
	for _, w := range m.wallets {
		if w.TenantID == tenantID && w.TenantUserID == tenantUserID && w.WalletAddress == addr {
			return w, nil
		}
	}
	return nil, nil
}

func (m *memUserWallets) Update(_ context.Context, w *entity.UserWallet) error {
	for i, existing := range m.wallets {
		if existing.ID == w.ID {
			m.wallets[i] = w
			return nil
		}
	}
	return repository.ErrWalletNotFound
}

func (m *memUserWallets) FindByTenantUser(_ context.Context, tenantID, tenantUserID uuid.UUID) ([]*entity.UserWallet, error) {
	var out []*entity.UserWallet
	for _, w := range m.wallets {
		if w.TenantID == tenantID && w.TenantUserID == tenantUserID {
			out = append(out, w)
		}
	}
	return out, nil
}

func (m *memUserWallets) ClearDefaults(_ context.Context, tenantID, tenantUserID, exceptWalletID uuid.UUID) error {
	for _, w := range m.wallets {
		if w.TenantID == tenantID && w.TenantUserID == tenantUserID && w.ID != exceptWalletID {
			w.IsDefault = false
			w.Status = entity.UserWalletStatusDisabled
		}
	}
	return nil
}

type memWalletOtps struct {
	repository.WalletOtpRepository
	otps []*entity.WalletOtp
}

func (m *memWalletOtps) Create(_ context.Context, otp *entity.WalletOtp) error {
	m.otps = append(m.otps, otp)
	return nil
}

func (m *memWalletOtps) FindLatestActive(_ context.Context, userWalletID uuid.UUID) (*entity.WalletOtp, error) {
	for i := len(m.otps) - 1; i >= 0; i-- {
		o := m.otps[i]
		if o.UserWalletID == userWalletID && o.UsedAt == nil && o.ExpiresAt.After(time.Now().UTC()) {
			return o, nil
		}
	}
	return nil, nil
}

func (m *memWalletOtps) Update(_ context.Context, otp *entity.WalletOtp) error {
	for i, existing := range m.otps {
		if existing.ID == otp.ID {
			m.otps[i] = otp
			return nil
		}
	}
	return nil
}

func TestPayoutWalletService_RegisterWallet_WithOutbox(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	tenantUserID := uuid.New()

	uwRepo := &memUserWallets{}
	otpRepo := &memWalletOtps{}
	users := &memUsers{
		users: map[uint64]*entity.User{
			1001: {ID: 1001, Email: "user@example.com"},
		},
	}
	tenantUsers := &memTenantUsers{
		rows: []*entity.TenantUser{
			{ID: tenantUserID, TenantID: tenantID, UserID: 1001},
		},
	}
	outbox := &memOutbox{}
	pub := &memPublisher{}

	svc := NewPayoutWalletService(inlineTx{}, uwRepo, otpRepo, tenantUsers, users, pub, outbox)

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

	// Verify Transactional Outbox was populated
	if len(outbox.saved) != 1 {
		t.Fatalf("expected 1 outbox message saved, got %d", len(outbox.saved))
	}
	msg := outbox.saved[0]
	if msg.Service != "wallet_svc" {
		t.Errorf("expected service wallet_svc, got %s", msg.Service)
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

	// Verify direct publisher was not called
	if len(pub.published) != 0 {
		t.Errorf("expected 0 direct publish calls, got %d", len(pub.published))
	}

	// Test VerifyWalletOtp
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
	if wallet.Status != entity.UserWalletStatusDisabled {
		t.Errorf("expected first wallet status to be DISABLED, got %s", wallet.Status)
	}
}
