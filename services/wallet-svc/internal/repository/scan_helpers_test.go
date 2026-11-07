package repository

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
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

func TestScanWalletAccount_Success(t *testing.T) {
	expectedID := uuid.New()
	expectedTenantID := uuid.New()
	expectedTenantUserID := uuid.New()
	expectedCreatedAt := time.Now().UTC().Truncate(time.Second)
	expectedUpdatedAt := expectedCreatedAt.Add(time.Minute)

	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 11 {
				t.Fatalf("expected 11 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = expectedID
			*(dest[1].(*uuid.UUID)) = expectedTenantID
			*(dest[2].(*uuid.UUID)) = expectedTenantUserID
			*(dest[3].(*string)) = contracts.CurrencyUSD
			*(dest[4].(*decimal.Decimal)) = decimal.NewFromInt(150)
			*(dest[5].(*decimal.Decimal)) = decimal.NewFromInt(50)
			*(dest[6].(*decimal.Decimal)) = decimal.NewFromInt(20)
			*(dest[7].(*int64)) = 3
			*(dest[8].(*string)) = entity.WalletStatusActive
			*(dest[9].(*time.Time)) = expectedCreatedAt
			*(dest[10].(*time.Time)) = expectedUpdatedAt
			return nil
		},
	}

	wallet, err := scanWalletAccount(scanner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if wallet == nil {
		t.Fatal("expected non-nil wallet")
	}
	if wallet.ID != expectedID || wallet.TenantID != expectedTenantID || wallet.TenantUserID != expectedTenantUserID {
		t.Errorf("IDs do not match: %+v", wallet)
	}
	if wallet.Currency != contracts.CurrencyUSD || wallet.Status != entity.WalletStatusActive {
		t.Errorf("currency or status mismatch: %+v", wallet)
	}
	if !wallet.AvailableBalance.Equal(decimal.NewFromInt(150)) || !wallet.PendingBalance.Equal(decimal.NewFromInt(50)) {
		t.Errorf("balances mismatch: %+v", wallet)
	}
	if wallet.RowVersion != 3 {
		t.Errorf("expected row version 3, got %d", wallet.RowVersion)
	}
}

func TestScanWalletAccount_Error(t *testing.T) {
	expectedErr := errors.New("scan failure")
	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			return expectedErr
		},
	}

	wallet, err := scanWalletAccount(scanner)
	if !errors.Is(err, expectedErr) {
		t.Fatalf("expected %v, got %v", expectedErr, err)
	}
	if wallet != nil {
		t.Fatalf("expected nil wallet on error, got %+v", wallet)
	}
}

func TestScanUserWallet_Success(t *testing.T) {
	expectedID := uuid.New()
	expectedTenantID := uuid.New()
	expectedTenantUserID := uuid.New()
	now := time.Now().UTC().Truncate(time.Second)

	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 10 {
				t.Fatalf("expected 10 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = expectedID
			*(dest[1].(*uuid.UUID)) = expectedTenantID
			*(dest[2].(*uuid.UUID)) = expectedTenantUserID
			*(dest[3].(*string)) = "BEP20"
			*(dest[4].(*string)) = "0x1234567890abcdef1234567890abcdef12345678"
			*(dest[5].(*string)) = entity.UserWalletStatusActive
			*(dest[6].(**time.Time)) = &now
			*(dest[7].(*bool)) = true
			*(dest[8].(*time.Time)) = now
			*(dest[9].(*time.Time)) = now
			return nil
		},
	}

	w, err := scanUserWallet(scanner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if w == nil {
		t.Fatal("expected non-nil user wallet")
	}
	if w.ID != expectedID || w.Network != "BEP20" || w.Status != entity.UserWalletStatusActive || !w.IsDefault {
		t.Errorf("field mismatch: %+v", w)
	}
}

func TestScanUserWallet_Error(t *testing.T) {
	expectedErr := errors.New("db error")
	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			return expectedErr
		},
	}

	w, err := scanUserWallet(scanner)
	if !errors.Is(err, expectedErr) {
		t.Fatalf("expected %v, got %v", expectedErr, err)
	}
	if w != nil {
		t.Fatalf("expected nil user wallet on error, got %+v", w)
	}
}

func TestScanWithdrawal_Success(t *testing.T) {
	expectedID := uuid.New()
	expectedTenantID := uuid.New()
	expectedTenantUserID := uuid.New()
	expectedWalletAccountID := uuid.New()
	now := time.Now().UTC().Truncate(time.Second)
	txHash := "0xabc"

	expectedUserWalletID := uuid.New()
	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			if len(dest) != 21 {
				t.Fatalf("expected 21 scan destinations, got %d", len(dest))
			}
			*(dest[0].(*uuid.UUID)) = expectedID
			*(dest[1].(*uuid.UUID)) = expectedTenantID
			*(dest[2].(*uuid.UUID)) = expectedTenantUserID
			*(dest[3].(*uuid.UUID)) = expectedWalletAccountID
			*(dest[4].(*uuid.UUID)) = expectedUserWalletID
			*(dest[5].(*decimal.Decimal)) = decimal.NewFromInt(50)
			*(dest[6].(*decimal.Decimal)) = decimal.NewFromFloat(0.2)
			*(dest[7].(*decimal.Decimal)) = decimal.NewFromFloat(49.8)
			*(dest[8].(*string)) = "BEP20"
			*(dest[9].(*string)) = "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed"
			*(dest[10].(*string)) = entity.WithdrawalStatusConfirmed
			*(dest[11].(**string)) = &txHash
			*(dest[12].(*string)) = "idemp-001"
			*(dest[13].(*time.Time)) = now
			*(dest[14].(**time.Time)) = &now
			*(dest[15].(**int64)) = nil
			*(dest[16].(**time.Time)) = &now
			*(dest[17].(**string)) = nil
			*(dest[18].(**uuid.UUID)) = nil
			*(dest[19].(*time.Time)) = now
			*(dest[20].(*time.Time)) = now
			return nil
		},
	}

	w, err := scanWithdrawal(scanner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if w == nil {
		t.Fatal("expected non-nil withdrawal")
	}
	if w.ID != expectedID || w.Status != entity.WithdrawalStatusConfirmed || *w.TxHash != txHash {
		t.Errorf("field mismatch: %+v", w)
	}
}

func TestScanWithdrawal_Error(t *testing.T) {
	expectedErr := errors.New("row scan failure")
	scanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			return expectedErr
		},
	}

	w, err := scanWithdrawal(scanner)
	if !errors.Is(err, expectedErr) {
		t.Fatalf("expected %v, got %v", expectedErr, err)
	}
	if w != nil {
		t.Fatalf("expected nil withdrawal on error, got %+v", w)
	}
}

func TestSentinelErrors(t *testing.T) {
	if ErrWithdrawalNotFound == nil || ErrWithdrawalNotFound.Error() != "withdrawal not found" {
		t.Errorf("unexpected ErrWithdrawalNotFound: %v", ErrWithdrawalNotFound)
	}
	if ErrWalletNotFound == nil || ErrWalletNotFound.Error() != "wallet account not found" {
		t.Errorf("unexpected ErrWalletNotFound: %v", ErrWalletNotFound)
	}
	if ErrOtpExpired == nil || ErrOtpExpired.Error() != "otp expired or invalid" {
		t.Errorf("unexpected ErrOtpExpired: %v", ErrOtpExpired)
	}
}
