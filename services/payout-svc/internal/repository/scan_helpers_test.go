package repository

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type mockRowScanner struct {
	scanFn func(dest ...any) error
}

func (m *mockRowScanner) Scan(dest ...any) error {
	if m.scanFn != nil {
		return m.scanFn(dest...)
	}
	return nil
}

// Compile-time checks for interface and alias conformance.
var (
	_ RowScanner = (*mockRowScanner)(nil)
	_ rowScanner = (*mockRowScanner)(nil)
)

func TestScanPayoutTransaction_Success_AllFields(t *testing.T) {
	expectedID := uuid.New()
	expectedTenantID := uuid.New()
	expectedTenantUserID := uuid.New()
	expectedEmail := "user@zentrix.io"
	expectedToAddress := "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed"
	expectedAmount := decimal.NewFromFloat(99.8)
	expectedTxHash := "0x1f44f4d02f8064bc503326fd1252ac4b360b7ecfb27b60c2973d8e3c421a8449"
	expectedStatus := "BROADCAST"
	expectedBroadcastAt := time.Now().UTC().Truncate(time.Second)
	var expectedConfirmedBlock int64 = 1500000
	expectedFailureReason := "none"
	expectedUpdatedAt := expectedBroadcastAt.Add(time.Minute)

	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 12 {
				t.Fatalf("expected 12 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = expectedID
			*(dest[1].(*uuid.UUID)) = expectedTenantID
			*(dest[2].(*uuid.UUID)) = expectedTenantUserID
			*(dest[3].(**string)) = &expectedEmail
			*(dest[4].(*string)) = expectedToAddress
			*(dest[5].(*decimal.Decimal)) = expectedAmount
			*(dest[6].(*string)) = expectedTxHash
			*(dest[7].(*string)) = expectedStatus
			*(dest[8].(*time.Time)) = expectedBroadcastAt
			*(dest[9].(**int64)) = &expectedConfirmedBlock
			*(dest[10].(**string)) = &expectedFailureReason
			*(dest[11].(*time.Time)) = expectedUpdatedAt
			return nil
		},
	}

	item, err := scanPayoutTransaction(scanner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if item == nil {
		t.Fatal("expected non-nil item")
	}

	if item.WithdrawalID != expectedID {
		t.Errorf("expected WithdrawalID %v, got %v", expectedID, item.WithdrawalID)
	}
	if item.TenantID != expectedTenantID {
		t.Errorf("expected TenantID %v, got %v", expectedTenantID, item.TenantID)
	}
	if item.TenantUserID != expectedTenantUserID {
		t.Errorf("expected TenantUserID %v, got %v", expectedTenantUserID, item.TenantUserID)
	}
	if item.RecipientEmail != expectedEmail {
		t.Errorf("expected RecipientEmail %q, got %q", expectedEmail, item.RecipientEmail)
	}
	if item.ToAddress != expectedToAddress {
		t.Errorf("expected ToAddress %q, got %q", expectedToAddress, item.ToAddress)
	}
	if !item.ReceiveAmount.Equal(expectedAmount) {
		t.Errorf("expected ReceiveAmount %v, got %v", expectedAmount, item.ReceiveAmount)
	}
	if item.TxHash != expectedTxHash {
		t.Errorf("expected TxHash %q, got %q", expectedTxHash, item.TxHash)
	}
	if item.Status != expectedStatus {
		t.Errorf("expected Status %q, got %q", expectedStatus, item.Status)
	}
	if !item.BroadcastAt.Equal(expectedBroadcastAt) {
		t.Errorf("expected BroadcastAt %v, got %v", expectedBroadcastAt, item.BroadcastAt)
	}
	if item.ConfirmedBlock == nil || *item.ConfirmedBlock != expectedConfirmedBlock {
		t.Errorf("expected ConfirmedBlock %v, got %v", expectedConfirmedBlock, item.ConfirmedBlock)
	}
	if item.FailureReason == nil || *item.FailureReason != expectedFailureReason {
		t.Errorf("expected FailureReason %v, got %v", expectedFailureReason, item.FailureReason)
	}
	if !item.UpdatedAt.Equal(expectedUpdatedAt) {
		t.Errorf("expected UpdatedAt %v, got %v", expectedUpdatedAt, item.UpdatedAt)
	}
}

func TestScanPayoutTransaction_Success_NullFields(t *testing.T) {
	expectedID := uuid.New()
	expectedTenantID := uuid.New()
	expectedTenantUserID := uuid.New()
	expectedToAddress := "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed"
	expectedAmount := decimal.NewFromFloat(50.0)
	expectedTxHash := "0x9876543210fedcba"
	expectedStatus := "BROADCAST"
	now := time.Now().UTC().Truncate(time.Second)

	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 12 {
				t.Fatalf("expected 12 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = expectedID
			*(dest[1].(*uuid.UUID)) = expectedTenantID
			*(dest[2].(*uuid.UUID)) = expectedTenantUserID
			*(dest[3].(**string)) = nil // recipient_email is SQL NULL
			*(dest[4].(*string)) = expectedToAddress
			*(dest[5].(*decimal.Decimal)) = expectedAmount
			*(dest[6].(*string)) = expectedTxHash
			*(dest[7].(*string)) = expectedStatus
			*(dest[8].(*time.Time)) = now
			*(dest[9].(**int64)) = nil   // confirmed_block is SQL NULL
			*(dest[10].(**string)) = nil // failure_reason is SQL NULL
			*(dest[11].(*time.Time)) = now
			return nil
		},
	}

	item, err := scanPayoutTransaction(scanner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if item == nil {
		t.Fatal("expected non-nil item")
	}

	if item.RecipientEmail != "" {
		t.Errorf("expected empty string for RecipientEmail when SQL NULL, got %q", item.RecipientEmail)
	}
	if item.ConfirmedBlock != nil {
		t.Errorf("expected nil ConfirmedBlock when SQL NULL, got %v", item.ConfirmedBlock)
	}
	if item.FailureReason != nil {
		t.Errorf("expected nil FailureReason when SQL NULL, got %v", item.FailureReason)
	}
}

func TestScanPayoutTransaction_Error(t *testing.T) {
	expectedErr := errors.New("db row scan error")
	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			return expectedErr
		},
	}

	item, err := scanPayoutTransaction(scanner)
	if !errors.Is(err, expectedErr) {
		t.Fatalf("expected error %v, got %v", expectedErr, err)
	}
	if item != nil {
		t.Fatalf("expected nil item on error, got %+v", item)
	}
}

func TestSentinelErrors(t *testing.T) {
	if ErrPayoutNotFound == nil {
		t.Fatal("ErrPayoutNotFound should not be nil")
	}
	if ErrPayoutNotFound.Error() != "payout transaction not found" {
		t.Errorf("unexpected error message: %q", ErrPayoutNotFound.Error())
	}
}

func TestSQLConstants(t *testing.T) {
	queries := map[string]string{
		"sqlInsertPayout":           sqlInsertPayout,
		"sqlUpdatePayoutStatus":     sqlUpdatePayoutStatus,
		"sqlSelectPendingBroadcast": sqlSelectPendingBroadcast,
		"sqlSelectPayoutByID":       sqlSelectPayoutByID,
	}

	for name, q := range queries {
		trimmed := strings.TrimSpace(q)
		if trimmed == "" {
			t.Errorf("query constant %s should not be empty", name)
		}
		if !strings.Contains(trimmed, "payout_transactions") {
			t.Errorf("query constant %s does not target table payout_transactions: %s", name, trimmed)
		}
	}
}
