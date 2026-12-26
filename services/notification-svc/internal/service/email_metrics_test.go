package service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/sender"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
)

// emailStore has one switch for every template and keeps no history unless told to.
type emailStore struct {
	service.EmailStore
	enabled, history bool
}

func (s *emailStore) Override(context.Context, string) (entity.EmailOverride, error) {
	return entity.EmailOverride{Enabled: s.enabled}, nil
}
func (s *emailStore) Settings(context.Context) (entity.EmailSettings, error) {
	return entity.EmailSettings{}, nil
}
func (s *emailStore) InsertLog(context.Context, entity.EmailLog) error {
	if s.history {
		return nil
	}
	return errors.New("db down")
}

func TestEmailCenter_CountsEmailsByStatus(t *testing.T) {
	metrics := telemetry.NewMetrics("email_test")
	mail := sender.NewMockEmailSender(nil)
	store := &emailStore{enabled: true}
	center := service.NewEmailCenter(store, mail, sender.Address{Email: "server@zentrix.test"}, nil).WithMetrics(metrics)
	send := func(test bool) {
		_ = center.Send(context.Background(), service.Email{Key: contracts.TemplatePayoutReceipt, To: "u@x.io", Test: test, Data: map[string]any{
			"receive_amount": "1", "amount": "1", "fee": "0", "wallet_address": "0x1", "tx_hash": "0x2"}})
	}
	send(false)
	send(false)
	mail.SetSimulateError(errors.New("smtp down"))
	send(false)
	send(true)
	store.enabled = false
	send(false)
	report := func(key string) {
		_ = center.RecordBroker(context.Background(), entity.EmailLog{Template: key, Recipient: "u@x.io", Status: entity.EmailFailed})
	}
	report("LOGIN_CODE") // not stored, so the broker reports it again
	store.history = true
	report("LOGIN_CODE")
	report("MADE_UP")

	families, err := metrics.Registry().Gather()
	if err != nil {
		t.Fatal(err)
	}
	got, series := map[string]float64{}, 0
	for _, f := range families {
		if f.GetName() != "zentrix_notification_emails_total" {
			continue
		}
		for _, s := range f.GetMetric() {
			series++
			for _, l := range s.GetLabel() {
				if l.GetName() == "status" {
					got[l.GetValue()] += s.GetCounter().GetValue()
				}
			}
		}
	}
	if got["sent"] != 2 || got["failed"] != 2 || got["skipped"] != 1 {
		t.Errorf("counts = %v, want 2 sent, 2 failed, 1 skipped and no test email", got)
	}
	if series%3 != 0 {
		t.Errorf("%d series: a status outside the ones set up at start was counted", series)
	}
}
