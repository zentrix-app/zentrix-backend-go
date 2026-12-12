package http

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

func TestTradeHandler_IngestTrade(t *testing.T) {
	log := newTestLogger()
	validTenantID := uuid.New().String()
	validUserID := uuid.New().String()
	validAccID := uuid.New().String()
	validCloseTime := time.Now().UTC().Format(time.RFC3339)

	t.Run("invalid json body", func(t *testing.T) {
		h := NewTradeHandler(log, &mockAffiliateService{})
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString("{bad-json"))

		if err := h.IngestTrade(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid tenant_id", func(t *testing.T) {
		h := NewTradeHandler(log, &mockAffiliateService{})
		body := `{"tenant_id":"bad","trading_account_id":"` + validAccID + `","close_time":"` + validCloseTime + `","rebate_amount":"10.0"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.IngestTrade(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid tenant_user_id format", func(t *testing.T) {
		h := NewTradeHandler(log, &mockAffiliateService{})
		body := `{"tenant_id":"` + validTenantID + `","tenant_user_id":"bad","trading_account_id":"` + validAccID + `","close_time":"` + validCloseTime + `","rebate_amount":"10.0"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.IngestTrade(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid trading_account_id", func(t *testing.T) {
		h := NewTradeHandler(log, &mockAffiliateService{})
		body := `{"tenant_id":"` + validTenantID + `","trading_account_id":"bad","close_time":"` + validCloseTime + `","rebate_amount":"10.0"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.IngestTrade(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid close_time non-rfc3339", func(t *testing.T) {
		h := NewTradeHandler(log, &mockAffiliateService{})
		body := `{"tenant_id":"` + validTenantID + `","trading_account_id":"` + validAccID + `","close_time":"2026-11-03 12:00:00","rebate_amount":"10.0"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.IngestTrade(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid rebate_amount decimal", func(t *testing.T) {
		h := NewTradeHandler(log, &mockAffiliateService{})
		body := `{"tenant_id":"` + validTenantID + `","trading_account_id":"` + validAccID + `","close_time":"` + validCloseTime + `","rebate_amount":"bad-decimal"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.IngestTrade(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("service error returns 400", func(t *testing.T) {
		affiliateSvc := &mockAffiliateService{
			processTradeFn: func(ctx context.Context, cmd service.IngestTradeCommand) (*entity.Transaction, []*entity.CommissionTransaction, error) {
				return nil, nil, errors.New("f0 not found for tenant")
			},
		}
		h := NewTradeHandler(log, affiliateSvc)
		body := `{"tenant_id":"` + validTenantID + `","trading_account_id":"` + validAccID + `","close_time":"` + validCloseTime + `","rebate_amount":"10.0"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.IngestTrade(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("success without tenant_user_id returns 200", func(t *testing.T) {
		h := NewTradeHandler(log, &mockAffiliateService{})
		body := `{"tenant_id":"` + validTenantID + `","trading_account_id":"` + validAccID + `","external_transaction_id":"tx-123","symbol":"EURUSD","lots":1.5,"close_time":"` + validCloseTime + `","rebate_amount":"15.00","rebate_currency":"USD"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.IngestTrade(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("expected status 200, got %d", rec.Code)
		}
	})

	t.Run("success with tenant_user_id returns 200", func(t *testing.T) {
		h := NewTradeHandler(log, &mockAffiliateService{})
		body := `{"tenant_id":"` + validTenantID + `","tenant_user_id":"` + validUserID + `","trading_account_id":"` + validAccID + `","external_transaction_id":"tx-124","symbol":"XAUUSD","lots":2.0,"close_time":"` + validCloseTime + `","rebate_amount":"20.00","rebate_currency":"USD"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.IngestTrade(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("expected status 200, got %d", rec.Code)
		}
	})

	t.Run("success with lots as string returns 200", func(t *testing.T) {
		h := NewTradeHandler(log, &mockAffiliateService{})
		body := `{"tenant_id":"` + validTenantID + `","tenant_user_id":"` + validUserID + `","trading_account_id":"` + validAccID + `","external_transaction_id":"tx-125","symbol":"XAUUSD","lots":"2.50","close_time":"` + validCloseTime + `","rebate_amount":"25.00","rebate_currency":"USD"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.IngestTrade(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("expected status 200, got %d", rec.Code)
		}
	})
}

func TestTradeHandler_IngestClawback(t *testing.T) {
	log := newTestLogger()
	validTenantID := uuid.New().String()
	validCloseTime := time.Now().UTC().Format(time.RFC3339)

	t.Run("invalid json body", func(t *testing.T) {
		h := NewTradeHandler(log, &mockAffiliateService{})
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString("{bad-json"))

		if err := h.IngestClawback(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid tenant_id", func(t *testing.T) {
		h := NewTradeHandler(log, &mockAffiliateService{})
		body := `{"tenant_id":"bad","recall_amount":"10.0"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.IngestClawback(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid recall_amount", func(t *testing.T) {
		h := NewTradeHandler(log, &mockAffiliateService{})
		body := `{"tenant_id":"` + validTenantID + `","recall_amount":"bad-decimal"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.IngestClawback(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("service error returns 400", func(t *testing.T) {
		affiliateSvc := &mockAffiliateService{
			processClawbackFn: func(ctx context.Context, cmd service.IngestClawbackCommand) (*entity.Transaction, []*entity.CommissionTransaction, error) {
				return nil, nil, errors.New("original trade transaction not found")
			},
		}
		h := NewTradeHandler(log, affiliateSvc)
		body := `{"tenant_id":"` + validTenantID + `","external_transaction_id":"cb-1","original_external_transaction_id":"orig-1","close_time":"` + validCloseTime + `","recall_amount":"10.0","currency":"USD"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.IngestClawback(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("invalid close_time returns 400", func(t *testing.T) {
		h := NewTradeHandler(log, &mockAffiliateService{})
		body := `{"tenant_id":"` + validTenantID + `","external_transaction_id":"cb-1","original_external_transaction_id":"orig-1","close_time":"not-a-timestamp","recall_amount":"10.0","currency":"USD"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.IngestClawback(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected status 400, got %d", rec.Code)
		}
	})

	t.Run("success returns 200", func(t *testing.T) {
		h := NewTradeHandler(log, &mockAffiliateService{})
		body := `{"tenant_id":"` + validTenantID + `","external_transaction_id":"cb-1","original_external_transaction_id":"orig-1","close_time":"` + validCloseTime + `","recall_amount":"10.0","currency":"USD"}`
		c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))

		if err := h.IngestClawback(c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("expected status 200, got %d", rec.Code)
		}
	})
}
