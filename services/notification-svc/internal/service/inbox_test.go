package service_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/sender"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
)

type recordingRepo struct {
	mu        sync.Mutex
	created   []*entity.UserNotification
	createErr error
}

func (r *recordingRepo) Create(_ context.Context, n *entity.UserNotification) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.createErr != nil {
		return r.createErr
	}
	r.created = append(r.created, n)
	return nil
}

func (r *recordingRepo) ListByUser(context.Context, uuid.UUID, uuid.UUID, int, int) ([]*entity.UserNotification, error) {
	return nil, nil
}
func (r *recordingRepo) MarkAsRead(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) error {
	return nil
}
func (r *recordingRepo) MarkAllAsRead(context.Context, uuid.UUID, uuid.UUID) error { return nil }

func newInboxService(repo *recordingRepo) (service.NotificationService, *sender.MockEmailSender) {
	mockEmail := sender.NewMockEmailSender(nil)
	svc := service.NewNotificationService(mockEmail, sender.NewMockTelegramSender(nil), nil, "-100", nil)
	svc.SetRepository(repo)
	return svc, mockEmail
}

func TestInbox_WalletOtpIsNeverStored(t *testing.T) {
	repo := &recordingRepo{}
	svc, mockEmail := newInboxService(repo)
	err := svc.ProcessNotification(context.Background(), &contracts.NotificationEvent{
		ID: "otp-1", Channel: contracts.ChannelEmail, Template: contracts.TemplateWalletOtp, Recipient: "a@example.com",
		Data: map[string]any{
			"otp_code": "123456", "expired_minutes": 5,
			"tenant_id": uuid.NewString(), "tenant_user_id": uuid.NewString(),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(mockEmail.GetSentMails()) != 1 {
		t.Fatal("OTP email must still be sent")
	}
	if len(repo.created) != 0 {
		t.Fatalf("OTP must not be stored in the inbox, got %+v", repo.created[0])
	}
}

func TestInbox_AdminAlertIsNeverStored(t *testing.T) {
	repo := &recordingRepo{}
	svc, _ := newInboxService(repo)
	err := svc.ProcessNotification(context.Background(), &contracts.NotificationEvent{
		ID: "alert-1", Channel: contracts.ChannelTelegram, Template: contracts.TemplateAdminAlert,
		Data: map[string]any{"reason": "x", "tenant_id": uuid.NewString(), "tenant_user_id": uuid.NewString()},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(repo.created) != 0 {
		t.Fatal("admin alerts must not be stored in a user inbox")
	}
}

func TestInbox_MissingRecipientIsSkippedNotDefaulted(t *testing.T) {
	repo := &recordingRepo{}
	svc, _ := newInboxService(repo)
	for i, data := range []map[string]any{
		{"wallet_address": "0xabc", "tx_hash": "0x1", "amount": "1", "fee": "0", "receive_amount": "1"},
		{"tenant_id": uuid.NewString(), "wallet_address": "0xabc", "tx_hash": "0x1", "amount": "1", "fee": "0", "receive_amount": "1"},
		{"tenant_id": "bad", "tenant_user_id": uuid.NewString(), "wallet_address": "0xabc", "tx_hash": "0x1", "amount": "1", "fee": "0", "receive_amount": "1"},
	} {
		err := svc.ProcessNotification(context.Background(), &contracts.NotificationEvent{
			ID: uuid.NewString(), Channel: contracts.ChannelEmail, Template: contracts.TemplatePayoutReceipt,
			Recipient: "a@example.com", Data: data,
		})
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
	}
	if len(repo.created) != 0 {
		t.Fatalf("events without a full recipient must not be stored, got %d rows", len(repo.created))
	}
}

func TestInbox_StoredUnderEventRecipientWithoutSecrets(t *testing.T) {
	repo := &recordingRepo{}
	svc, _ := newInboxService(repo)
	tenantID, tenantUserID := uuid.New(), uuid.New()
	err := svc.ProcessNotification(context.Background(), &contracts.NotificationEvent{
		ID: "msg-1", Channel: contracts.ChannelEmail, Template: "CUSTOM", Recipient: "a@example.com",
		Data: map[string]any{
			"message": "hello", "otp_code": "999999", "Token": "t",
			"tenant_id": tenantID.String(), "tenant_user_id": tenantUserID.String(),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(repo.created) != 1 {
		t.Fatalf("expected 1 inbox row, got %d", len(repo.created))
	}
	row := repo.created[0]
	if row.TenantID != tenantID || row.TenantUserID != tenantUserID {
		t.Fatalf("stored under wrong inbox: %s/%s", row.TenantID, row.TenantUserID)
	}
	if _, ok := row.Metadata["otp_code"]; ok {
		t.Fatal("otp_code must be stripped from metadata")
	}
	if _, ok := row.Metadata["Token"]; ok {
		t.Fatal("token must be stripped from metadata")
	}
	if row.Metadata["message"] != "hello" || row.Message != "hello" {
		t.Fatalf("unexpected row %+v", row)
	}
}

func TestInbox_CreateErrorDoesNotFailDelivery(t *testing.T) {
	repo := &recordingRepo{createErr: errors.New("fk violation")}
	svc, mockEmail := newInboxService(repo)
	err := svc.ProcessNotification(context.Background(), &contracts.NotificationEvent{
		ID: "msg-2", Channel: contracts.ChannelEmail, Template: "CUSTOM", Recipient: "a@example.com",
		Data: map[string]any{"message": "hi", "tenant_id": uuid.NewString(), "tenant_user_id": uuid.NewString()},
	})
	if err != nil {
		t.Fatalf("a delivered email must not be redelivered because the inbox write failed: %v", err)
	}
	if len(mockEmail.GetSentMails()) != 1 {
		t.Fatal("email must be sent once")
	}
}
