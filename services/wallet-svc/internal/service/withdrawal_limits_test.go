package service

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/testutil"
)

const limitsTestAddress = "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed"

type limitsFixture struct {
	svc          WalletService
	wallets      *testutil.MockWalletRepository
	withdrawals  *memWithdrawals
	walletID     uuid.UUID
	tenantID     uuid.UUID
	tenantUserID uuid.UUID
	payoutID     uuid.UUID
}

func newLimitsFixture(t *testing.T, available string, opts ...WalletOption) *limitsFixture {
	t.Helper()
	f := &limitsFixture{
		wallets:      testutil.NewMockWalletRepository(),
		withdrawals:  &memWithdrawals{},
		walletID:     uuid.New(),
		tenantID:     uuid.New(),
		tenantUserID: uuid.New(),
	}
	f.wallets.Add(&entity.WalletAccount{
		ID: f.walletID, TenantID: f.tenantID, TenantUserID: f.tenantUserID, Currency: contracts.CurrencyUSD,
		AvailableBalance: decimal.RequireFromString(available), RowVersion: 1, Status: entity.WalletStatusActive,
	})
	payouts := testutil.NewMockUserWalletRepository()
	f.payoutID = activePayout(payouts, f.tenantID, f.tenantUserID, limitsTestAddress)
	f.svc = NewWalletService(&testutil.MockTransactionManager{}, f.wallets, f.withdrawals, payouts,
		&testutil.MockTenantUserRepository{}, &memUsers{}, nil, &memOutbox{}, opts...)
	return f
}

func (f *limitsFixture) request(amount string) (*entity.Withdrawal, error) {
	return f.svc.RequestWithdrawal(context.Background(), RequestWithdrawalCommand{
		TenantID: f.tenantID, TenantUserID: f.tenantUserID, UserWalletID: f.payoutID,
		Amount: decimal.RequireFromString(amount), IdempotencyKey: uuid.NewString(), WalletAddress: limitsTestAddress,
	})
}

func TestRequestWithdrawal_RejectsMoreThanSixDecimals(t *testing.T) {
	f := newLimitsFixture(t, "100")
	if _, err := f.request("10.0000004"); !errors.Is(err, ErrWithdrawalPrecision) {
		t.Fatalf("err = %v, want ErrWithdrawalPrecision", err)
	}
	if len(f.withdrawals.rows) != 0 || !f.wallets.Wallets[f.walletID].AvailableBalance.Equal(decimal.NewFromInt(100)) {
		t.Fatal("rejected request must not hold funds")
	}
	// Trailing zeros are not extra precision.
	if _, err := f.request("10.1234560"); err != nil {
		t.Fatalf("6 dp with trailing zero: %v", err)
	}
}

func TestRequestWithdrawal_RejectsAboveVaultMax(t *testing.T) {
	f := newLimitsFixture(t, "3000")
	if _, err := f.request("1000.000001"); !errors.Is(err, ErrWithdrawalAboveMax) {
		t.Fatalf("err = %v, want ErrWithdrawalAboveMax", err)
	}
	if len(f.withdrawals.rows) != 0 {
		t.Fatal("rejected request must not create a withdrawal")
	}
	if _, err := f.request("1000"); err != nil {
		t.Fatalf("exactly the max must pass: %v", err)
	}
}

func TestRequestWithdrawal_ConfiguredMax(t *testing.T) {
	f := newLimitsFixture(t, "3000", WithMaxWithdrawal(decimal.NewFromInt(500)))
	if _, err := f.request("500.5"); !errors.Is(err, ErrWithdrawalAboveMax) {
		t.Fatalf("err = %v, want ErrWithdrawalAboveMax", err)
	}
	if _, err := f.request("500"); err != nil {
		t.Fatalf("configured max must pass: %v", err)
	}

	ignored := newLimitsFixture(t, "3000", WithMaxWithdrawal(decimal.Zero))
	if _, err := ignored.request("1000.5"); !errors.Is(err, ErrWithdrawalAboveMax) {
		t.Fatalf("a zero cap must fall back to the default, got %v", err)
	}
}

func TestAdminActionsNeedAudit(t *testing.T) {
	f := newLimitsFixture(t, "500", WithApprovalThreshold(decimal.NewFromInt(100)))
	ctx, admin := context.Background(), uuid.New()
	w, err := f.request("150")
	if err != nil {
		t.Fatal(err)
	}
	_, approveErr := f.svc.ApproveWithdrawal(ctx, w.ID, admin, true)
	_, freezeErr := f.svc.FreezeWallet(ctx, f.tenantID, f.tenantUserID, "x", admin)
	_, _, adjustErr := f.svc.AdjustWallet(ctx, AdjustWalletCommand{
		TenantID: f.tenantID, TenantUserID: f.tenantUserID, Amount: decimal.NewFromInt(1), Reason: "x", IdempotencyKey: "k", AdminID: admin,
	})
	for name, err := range map[string]error{"approve": approveErr, "freeze": freezeErr, "adjust": adjustErr} {
		if !errors.Is(err, ErrAuditUnavailable) {
			t.Errorf("%s without audit: %v", name, err)
		}
	}
}
