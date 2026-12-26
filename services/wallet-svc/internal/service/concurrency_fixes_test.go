package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/testutil"
	"golang.org/x/crypto/bcrypt"
)

type settleFixture struct {
	svc         WalletService
	wallets     *testutil.MockWalletRepository
	withdrawals *memWithdrawals
	wallet      *entity.WalletAccount
	pending     *entity.Withdrawal
}

// newSettleFixture holds one PENDING withdrawal of 100 against a wallet with
// available 50 / pending 100.
func newSettleFixture() *settleFixture {
	tenantID, tenantUserID := uuid.New(), uuid.New()
	wallet := &entity.WalletAccount{
		ID: uuid.New(), TenantID: tenantID, TenantUserID: tenantUserID, Currency: contracts.CurrencyUSD,
		AvailableBalance: decimal.NewFromInt(50), PendingBalance: decimal.NewFromInt(100),
		RowVersion: 1, Status: entity.WalletStatusActive,
	}
	pending := &entity.Withdrawal{
		ID: uuid.New(), TenantID: tenantID, TenantUserID: tenantUserID, WalletAccountID: wallet.ID,
		Amount: decimal.NewFromInt(100), Status: entity.WithdrawalStatusPending, RequestedAt: time.Now().UTC(),
	}
	wallets := testutil.NewMockWalletRepository(wallet)
	withdrawals := &memWithdrawals{rows: []*entity.Withdrawal{pending}}
	svc := NewWalletService(&testutil.MockTransactionManager{}, wallets, withdrawals, testutil.NewMockUserWalletRepository(), &testutil.MockTenantUserRepository{}, &memUsers{}, nil, nil,
		WithAudit(func(context.Context, adminaccess.Entry) error { return nil }),
		WithRefundCheck(func(context.Context, uuid.UUID) (contracts.ChainCheck, error) { return contracts.ChainCheck{}, nil }),
		WithPaymentCheck(func(context.Context, uuid.UUID, string) (contracts.ChainCheck, error) {
			return contracts.ChainCheck{Block: 99}, nil
		}))
	return &settleFixture{svc, wallets, withdrawals, wallet, pending}
}

// staleReads makes FindByIDForUpdate return a PENDING snapshot no matter what
// is stored, i.e. what a second request saw before the row lock existed.
func (f *settleFixture) staleReads() *memWithdrawalsStale {
	return &memWithdrawalsStale{memWithdrawals: f.withdrawals}
}

type memWithdrawalsStale struct {
	*memWithdrawals
}

func (m *memWithdrawalsStale) FindByIDForUpdate(_ context.Context, id uuid.UUID) (*entity.Withdrawal, error) {
	for _, w := range m.rows {
		if w.ID == id {
			cp := *w
			cp.Status = entity.WithdrawalStatusPending
			return &cp, nil
		}
	}
	return nil, repository.ErrWithdrawalNotFound
}

func TestSettleWithdrawal_SecondSettleIsRejectedWithoutMovingMoney(t *testing.T) {
	cases := []struct {
		name   string
		second func(WalletService, uuid.UUID) error
	}{
		{"confirm then fail", func(s WalletService, id uuid.UUID) error {
			_, err := s.FailWithdrawal(context.Background(), id, "late fail")
			return err
		}},
		{"confirm then confirm", func(s WalletService, id uuid.UUID) error {
			_, err := s.ConfirmWithdrawal(context.Background(), id, 2, "0xother")
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newSettleFixture()
			if _, err := f.svc.ConfirmWithdrawal(context.Background(), f.pending.ID, 1, "0xhash"); err != nil {
				t.Fatalf("first confirm: %v", err)
			}

			// Second request raced past the status check on a stale PENDING read.
			racing := NewWalletService(&testutil.MockTransactionManager{}, f.wallets, f.staleReads(), testutil.NewMockUserWalletRepository(), &testutil.MockTenantUserRepository{}, &memUsers{}, nil, nil)
			err := tc.second(racing, f.pending.ID)
			if !errors.Is(err, repository.ErrWithdrawalStateConflict) {
				t.Fatalf("expected ErrWithdrawalStateConflict, got %v", err)
			}

			got := f.wallets.Wallets[f.wallet.ID]
			if !got.AvailableBalance.Equal(decimal.NewFromInt(50)) || !got.PendingBalance.IsZero() || !got.TotalWithdrawn.Equal(decimal.NewFromInt(100)) {
				t.Fatalf("balances moved by the rejected settle: avail=%s pending=%s withdrawn=%s",
					got.AvailableBalance, got.PendingBalance, got.TotalWithdrawn)
			}
			if len(f.wallets.Ledgers) != 1 {
				t.Fatalf("expected exactly 1 ledger entry, got %d", len(f.wallets.Ledgers))
			}
		})
	}
}

func TestSettleWithdrawal_PersistsConfirmedBlockAndCompletedAt(t *testing.T) {
	f := newSettleFixture()
	if _, err := f.svc.ConfirmWithdrawal(context.Background(), f.pending.ID, 777, "0xhash"); err != nil {
		t.Fatal(err)
	}
	stored := f.withdrawals.rows[0]
	if stored.ConfirmedBlock == nil || *stored.ConfirmedBlock != 777 || stored.CompletedAt == nil || stored.TxHash == nil {
		t.Fatalf("settle columns not persisted: block=%v completed=%v tx=%v", stored.ConfirmedBlock, stored.CompletedAt, stored.TxHash)
	}
}

func TestSettleWithdrawal_SameTargetIsIdempotent(t *testing.T) {
	f := newSettleFixture()
	if _, err := f.svc.FailWithdrawal(context.Background(), f.pending.ID, "reverted"); err != nil {
		t.Fatalf("first fail: %v", err)
	}
	w, err := f.svc.FailWithdrawal(context.Background(), f.pending.ID, "reverted again")
	if err != nil || w.Status != entity.WithdrawalStatusFailed {
		t.Fatalf("repeat fail should return the settled withdrawal, got %v, %v", w, err)
	}
	got := f.wallets.Wallets[f.wallet.ID]
	if !got.AvailableBalance.Equal(decimal.NewFromInt(150)) || !got.PendingBalance.IsZero() {
		t.Fatalf("refund applied more than once: avail=%s pending=%s", got.AvailableBalance, got.PendingBalance)
	}
}

func TestSettleWithdrawal_LedgerBeforeValuesSurviveInterleavedCredit(t *testing.T) {
	f := newSettleFixture()
	// A release of 30 commits right before our UPDATE runs.
	f.wallets.AdjustBalancesFn = func(ctx context.Context, id uuid.UUID, a, p, w decimal.Decimal) (*entity.WalletAccount, error) {
		f.wallets.AdjustBalancesFn = nil
		if _, err := f.wallets.ApplyDeltas(ctx, f.wallet.TenantID, f.wallet.TenantUserID, contracts.CurrencyUSD, decimal.NewFromInt(30), decimal.Zero); err != nil {
			return nil, err
		}
		return f.wallets.AdjustBalances(ctx, id, a, p, w)
	}

	if _, err := f.svc.FailWithdrawal(context.Background(), f.pending.ID, "reverted"); err != nil {
		t.Fatalf("fail: %v", err)
	}
	if len(f.wallets.Ledgers) != 1 {
		t.Fatalf("expected 1 ledger entry, got %d", len(f.wallets.Ledgers))
	}
	l := f.wallets.Ledgers[0]
	// 50 + 30 (commission) = 80 before the refund, 180 after.
	if !l.AvailableBefore.Equal(decimal.NewFromInt(80)) || !l.AvailableAfter.Equal(decimal.NewFromInt(180)) {
		t.Fatalf("ledger available %s -> %s, want 80 -> 180", l.AvailableBefore, l.AvailableAfter)
	}
	if !l.AvailableAfter.Sub(l.AvailableBefore).Equal(l.Amount) {
		t.Fatalf("ledger does not reconcile: after-before=%s amount=%s", l.AvailableAfter.Sub(l.AvailableBefore), l.Amount)
	}
	if !l.PendingBefore.Equal(decimal.NewFromInt(100)) || !l.PendingAfter.IsZero() {
		t.Fatalf("ledger pending %s -> %s, want 100 -> 0", l.PendingBefore, l.PendingAfter)
	}
}

const payoutAddr = "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed"

type reqFixture struct {
	wallets     *testutil.MockWalletRepository
	withdrawals *memWithdrawals
	payouts     *testutil.MockUserWalletRepository
	wallet      *entity.WalletAccount
	payoutID    uuid.UUID
	pub         *memPublisher
}

func newRequestFixture() *reqFixture {
	tenantID, tenantUserID := uuid.New(), uuid.New()
	wallet := &entity.WalletAccount{
		ID: uuid.New(), TenantID: tenantID, TenantUserID: tenantUserID, Currency: contracts.CurrencyUSD,
		AvailableBalance: decimal.NewFromInt(100), RowVersion: 1, Status: entity.WalletStatusActive,
	}
	f := &reqFixture{
		wallets:     testutil.NewMockWalletRepository(wallet),
		withdrawals: &memWithdrawals{},
		payouts:     testutil.NewMockUserWalletRepository(),
		wallet:      wallet,
		pub:         &memPublisher{},
	}
	f.payoutID = activePayout(f.payouts, tenantID, tenantUserID, payoutAddr)
	return f
}

func (f *reqFixture) svc(withdrawals repository.WithdrawalRepository) WalletService {
	if withdrawals == nil {
		withdrawals = f.withdrawals
	}
	return NewWalletService(&testutil.MockTransactionManager{}, f.wallets, withdrawals, f.payouts, &testutil.MockTenantUserRepository{}, &memUsers{}, f.pub, nil)
}

func (f *reqFixture) cmd(key string, amount int64) RequestWithdrawalCommand {
	return RequestWithdrawalCommand{TenantID: f.wallet.TenantID, TenantUserID: f.wallet.TenantUserID, UserWalletID: f.payoutID, Amount: decimal.NewFromInt(amount), IdempotencyKey: key}
}

func TestRequestWithdrawal_ReplayDoesNotDebitOrPublishAgain(t *testing.T) {
	f := newRequestFixture()
	svc := f.svc(nil)
	first, err := svc.RequestWithdrawal(context.Background(), f.cmd("k-1", 40))
	if err != nil {
		t.Fatalf("first request: %v", err)
	}
	second, err := svc.RequestWithdrawal(context.Background(), f.cmd("k-1", 40))
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if second.ID != first.ID || len(f.withdrawals.rows) != 1 {
		t.Fatalf("replay should return the original withdrawal")
	}
	if got := f.wallets.Wallets[f.wallet.ID].AvailableBalance; !got.Equal(decimal.NewFromInt(60)) {
		t.Fatalf("available = %s, want 60 (debited once)", got)
	}
	if len(f.pub.published) != 1 {
		t.Fatalf("expected 1 publish, got %d", len(f.pub.published))
	}
}

func TestRequestWithdrawal_ReplayWithDifferentPayloadConflicts(t *testing.T) {
	f := newRequestFixture()
	svc := f.svc(nil)
	if _, err := svc.RequestWithdrawal(context.Background(), f.cmd("k", 20)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RequestWithdrawal(context.Background(), f.cmd("k", 50)); !errors.Is(err, ErrIdempotencyKeyConflict) {
		t.Fatalf("different amount: expected ErrIdempotencyKeyConflict, got %v", err)
	}
	other := f.cmd("k", 20)
	other.UserWalletID = activePayout(f.payouts, f.wallet.TenantID, f.wallet.TenantUserID, "0x"+strings.Repeat("1", 40))
	if _, err := svc.RequestWithdrawal(context.Background(), other); !errors.Is(err, ErrIdempotencyKeyConflict) {
		t.Fatalf("different payout wallet: expected ErrIdempotencyKeyConflict, got %v", err)
	}
}

func TestRequestWithdrawal_LocksBeforeIdempotencyCheck(t *testing.T) {
	f := newRequestFixture()
	var order []string
	f.payouts.LockByTenantUserFn = func(context.Context, uuid.UUID, uuid.UUID) error {
		order = append(order, "user-lock")
		return nil
	}
	f.wallets.GetOrCreateForUpdateFn = func(ctx context.Context, tid, tuid uuid.UUID, c string) (*entity.WalletAccount, error) {
		order = append(order, "wallet-lock")
		return f.wallets.GetOrCreate(ctx, tid, tuid, c)
	}
	idem := &memWithdrawalsIdem{memWithdrawals: f.withdrawals, onLookup: func() { order = append(order, "idempotency") }}
	if _, err := f.svc(idem).RequestWithdrawal(context.Background(), f.cmd("k-2", 20)); err != nil {
		t.Fatal(err)
	}
	if strings.Join(order, ",") != "user-lock,wallet-lock,idempotency" {
		t.Fatalf("unexpected order %v", order)
	}
}

func TestRequestWithdrawal_PayoutWalletMustBeVerifiedAndOwned(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		mutate func(f *reqFixture, cmd *RequestWithdrawalCommand)
	}{
		{"unknown wallet", func(f *reqFixture, cmd *RequestWithdrawalCommand) { cmd.UserWalletID = uuid.New() }},
		{"other user's wallet", func(f *reqFixture, cmd *RequestWithdrawalCommand) {
			cmd.UserWalletID = activePayout(f.payouts, f.wallet.TenantID, uuid.New(), payoutAddr)
		}},
		{"pending OTP", func(f *reqFixture, cmd *RequestWithdrawalCommand) {
			f.payouts.Wallets[0].Status = entity.UserWalletStatusPendingOtp
		}},
		{"disabled", func(f *reqFixture, cmd *RequestWithdrawalCommand) {
			f.payouts.Wallets[0].Status = entity.UserWalletStatusDisabled
		}},
		{"address mismatch", func(f *reqFixture, cmd *RequestWithdrawalCommand) { cmd.WalletAddress = "0x" + strings.Repeat("a", 40) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newRequestFixture()
			cmd := f.cmd("k", 20)
			tc.mutate(f, &cmd)
			if _, err := f.svc(nil).RequestWithdrawal(ctx, cmd); !errors.Is(err, ErrPayoutWalletNotActive) {
				t.Fatalf("expected ErrPayoutWalletNotActive, got %v", err)
			}
			if len(f.withdrawals.rows) != 0 || !f.wallets.Wallets[f.wallet.ID].AvailableBalance.Equal(decimal.NewFromInt(100)) {
				t.Fatalf("nothing should be held")
			}
		})
	}
}

func TestRequestWithdrawal_UsesVerifiedAddress(t *testing.T) {
	f := newRequestFixture()
	cmd := f.cmd("k", 20)
	cmd.WalletAddress = "0x" + strings.ToUpper(payoutAddr[2:]) // same address, different case
	w, err := f.svc(nil).RequestWithdrawal(context.Background(), cmd)
	if err != nil {
		t.Fatal(err)
	}
	if w.WalletAddress != payoutAddr || w.UserWalletID != f.payoutID {
		t.Fatalf("withdrawal must use the stored payout wallet, got %s / %s", w.WalletAddress, w.UserWalletID)
	}
}

func TestRequestWithdrawal_IdempotencyErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("lookup error is returned, not ignored", func(t *testing.T) {
		f := newRequestFixture()
		dbErr := errors.New("connection reset")
		_, err := f.svc(&memWithdrawalsIdem{memWithdrawals: f.withdrawals, err: dbErr}).RequestWithdrawal(ctx, f.cmd("k", 20))
		if !errors.Is(err, dbErr) || len(f.withdrawals.rows) != 0 {
			t.Fatalf("expected lookup error and no withdrawal, got %v", err)
		}
	})

	t.Run("key owned by another user is a conflict, not a leak", func(t *testing.T) {
		f := newRequestFixture()
		f.withdrawals.rows = append(f.withdrawals.rows, &entity.Withdrawal{ID: uuid.New(), TenantID: f.wallet.TenantID, TenantUserID: uuid.New(), IdempotencyKey: "shared"})
		w, err := f.svc(nil).RequestWithdrawal(ctx, f.cmd("shared", 20))
		if !errors.Is(err, ErrIdempotencyKeyConflict) || w != nil {
			t.Fatalf("expected ErrIdempotencyKeyConflict and no withdrawal, got %v, %v", w, err)
		}
	})

	t.Run("unique violation on insert maps to conflict", func(t *testing.T) {
		f := newRequestFixture()
		_, err := f.svc(&memWithdrawalsIdem{memWithdrawals: f.withdrawals, createErr: &pgconn.PgError{Code: "23505"}}).RequestWithdrawal(ctx, f.cmd("k", 20))
		if !errors.Is(err, ErrIdempotencyKeyConflict) {
			t.Fatalf("expected ErrIdempotencyKeyConflict, got %v", err)
		}
	})
}

type memWithdrawalsIdem struct {
	*memWithdrawals
	onLookup  func()
	err       error
	createErr error
}

func (m *memWithdrawalsIdem) FindByIdempotencyKey(ctx context.Context, tenantID uuid.UUID, key string) (*entity.Withdrawal, error) {
	if m.onLookup != nil {
		m.onLookup()
	}
	if m.err != nil {
		return nil, m.err
	}
	return m.memWithdrawals.FindByIdempotencyKey(ctx, tenantID, key)
}

func (m *memWithdrawalsIdem) Create(ctx context.Context, w *entity.Withdrawal) error {
	if m.createErr != nil {
		return m.createErr
	}
	return m.memWithdrawals.Create(ctx, w)
}

// rollbackTxManager restores OTP state when the closure returns an error, the
// way a real database transaction would.
func rollbackTxManager(otps *testutil.MockWalletOtpRepository) *testutil.MockTransactionManager {
	return &testutil.MockTransactionManager{
		WithinTransactionFn: func(ctx context.Context, fn func(context.Context) error) error {
			snapshot := make([]entity.WalletOtp, len(otps.Otps))
			for i, o := range otps.Otps {
				snapshot[i] = *o
			}
			if err := fn(ctx); err != nil {
				for i := range snapshot {
					*otps.Otps[i] = snapshot[i]
				}
				return err
			}
			return nil
		},
	}
}

func newOtpFixture(t *testing.T, code string) (PayoutWalletService, *testutil.MockUserWalletRepository, *testutil.MockWalletOtpRepository, *entity.UserWallet) {
	t.Helper()
	tenantID, tenantUserID := uuid.New(), uuid.New()
	wallet := &entity.UserWallet{ID: uuid.New(), TenantID: tenantID, TenantUserID: tenantUserID, Status: entity.UserWalletStatusPendingOtp}
	hash, err := bcrypt.GenerateFromPassword([]byte(code), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	otps := testutil.NewMockWalletOtpRepository(&entity.WalletOtp{
		ID: uuid.New(), UserWalletID: wallet.ID, OtpHash: string(hash), ExpiresAt: time.Now().Add(time.Minute),
	})
	uw := testutil.NewMockUserWalletRepository(wallet)
	svc := NewPayoutWalletService(rollbackTxManager(otps), uw, otps, nil, nil, nil, nil)
	return svc, uw, otps, wallet
}

func TestVerifyWalletOtp_FailedAttemptsSurviveRollback(t *testing.T) {
	svc, _, otps, wallet := newOtpFixture(t, "123456")
	ctx := context.Background()

	for i := 1; i < entity.OtpMaxFailedAttempts; i++ {
		_, err := svc.VerifyWalletOtp(ctx, wallet.TenantID, wallet.TenantUserID, wallet.ID, "000000")
		if !errors.Is(err, ErrInvalidOtp) {
			t.Fatalf("attempt %d: expected ErrInvalidOtp, got %v", i, err)
		}
		if got := otps.Otps[0].FailedAttempts; got != i {
			t.Fatalf("attempt %d: failed_attempts = %d, want %d (counter was rolled back)", i, got, i)
		}
	}
	_, err := svc.VerifyWalletOtp(ctx, wallet.TenantID, wallet.TenantUserID, wallet.ID, "000000")
	if !errors.Is(err, ErrOtpTooManyFailedAttempts) {
		t.Fatalf("attempt %d: expected ErrOtpTooManyFailedAttempts, got %v", entity.OtpMaxFailedAttempts, err)
	}

	// The correct code no longer works once the limit is reached.
	if _, err := svc.VerifyWalletOtp(ctx, wallet.TenantID, wallet.TenantUserID, wallet.ID, "123456"); !errors.Is(err, ErrOtpTooManyFailedAttempts) {
		t.Fatalf("expected the OTP to stay locked, got %v", err)
	}
	if wallet.Status == entity.UserWalletStatusActive {
		t.Fatalf("wallet must not be activated after the attempt limit")
	}
}

func TestVerifyWalletOtp_LocksUserWalletsBeforeReading(t *testing.T) {
	svc, uw, _, wallet := newOtpFixture(t, "123456")
	var order []string
	uw.LockByTenantUserFn = func(_ context.Context, tid, tuid uuid.UUID) error {
		if tid != wallet.TenantID || tuid != wallet.TenantUserID {
			t.Errorf("locked the wrong user: %s/%s", tid, tuid)
		}
		order = append(order, "lock")
		return nil
	}
	uw.FindByIDFn = func(_ context.Context, id uuid.UUID) (*entity.UserWallet, error) {
		order = append(order, "read")
		return wallet, nil
	}

	if _, err := svc.VerifyWalletOtp(context.Background(), wallet.TenantID, wallet.TenantUserID, wallet.ID, "123456"); err != nil {
		t.Fatal(err)
	}
	if len(order) < 2 || order[0] != "lock" || order[1] != "read" {
		t.Fatalf("expected lock before read, got %v", order)
	}
}

func TestRegisterWallet_LocksUserWalletsBeforeReading(t *testing.T) {
	svc, uw, _, wallet := newOtpFixture(t, "123456")
	var order []string
	uw.LockByTenantUserFn = func(context.Context, uuid.UUID, uuid.UUID) error {
		order = append(order, "lock")
		return nil
	}
	uw.FindByAddressFn = func(context.Context, uuid.UUID, uuid.UUID, string) (*entity.UserWallet, error) {
		order = append(order, "read")
		return nil, nil
	}
	if _, _, err := svc.RegisterWallet(context.Background(), wallet.TenantID, wallet.TenantUserID, payoutAddr); err != nil {
		t.Fatal(err)
	}
	if strings.Join(order, ",") != "lock,read" {
		t.Fatalf("expected lock before read, got %v", order)
	}
}

func TestVerifyWalletOtp_LockErrorAborts(t *testing.T) {
	svc, uw, _, wallet := newOtpFixture(t, "123456")
	lockErr := errors.New("lock timeout")
	uw.LockByTenantUserFn = func(context.Context, uuid.UUID, uuid.UUID) error { return lockErr }
	if _, err := svc.VerifyWalletOtp(context.Background(), wallet.TenantID, wallet.TenantUserID, wallet.ID, "123456"); !errors.Is(err, lockErr) {
		t.Fatalf("expected lock error, got %v", err)
	}
}

func TestMarkWithdrawalNeedsReview_NeverOverwritesFinalState(t *testing.T) {
	f := newSettleFixture()
	ctx := context.Background()
	if _, err := f.svc.ConfirmWithdrawal(ctx, f.pending.ID, 1, "0xhash"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.MarkWithdrawalNeedsReview(ctx, f.pending.ID, "late timeout"); err != nil {
		t.Fatalf("late review event should be ignored, got %v", err)
	}
	if got := f.withdrawals.rows[0].Status; got != entity.WithdrawalStatusConfirmed {
		t.Fatalf("status = %s, want CONFIRMED", got)
	}
}

func TestNeedsReview_AdminCanSettle(t *testing.T) {
	for _, refund := range []bool{false, true} {
		f := newSettleFixture()
		ctx := context.Background()
		if err := f.svc.MarkWithdrawalNeedsReview(ctx, f.pending.ID, "no receipt after 2h"); err != nil {
			t.Fatal(err)
		}
		if got := f.withdrawals.rows[0].Status; got != entity.WithdrawalStatusNeedsReview {
			t.Fatalf("status = %s, want NEEDS_REVIEW", got)
		}

		adminID := uuid.New()
		var err error
		if refund {
			_, err = f.svc.AdminFailWithdrawal(ctx, f.pending.ID, "admin: tx never mined", adminID, false)
		} else {
			_, err = f.svc.AdminConfirmWithdrawal(ctx, f.pending.ID, 99, "0xhash", adminID, false)
		}
		if err != nil {
			t.Fatalf("refund=%v: admin settle from NEEDS_REVIEW failed: %v", refund, err)
		}
		stored := f.withdrawals.rows[0]
		if stored.ReviewedBy == nil || *stored.ReviewedBy != adminID {
			t.Fatalf("refund=%v: reviewed_by = %v, want %s", refund, stored.ReviewedBy, adminID)
		}
		if refund && (stored.FailureReason == nil || *stored.FailureReason != "admin: tx never mined") {
			t.Fatalf("fail must keep the admin's reason, got %v", stored.FailureReason)
		}
		if !refund && stored.FailureReason != nil {
			t.Fatalf("confirm must clear the review reason, got %q", *stored.FailureReason)
		}
		w := f.wallets.Wallets[f.wallet.ID]
		if !w.PendingBalance.IsZero() {
			t.Fatalf("refund=%v: pending = %s, want 0", refund, w.PendingBalance)
		}
	}
}

func TestRegisterWallet_RequiresVerifiedEmail(t *testing.T) {
	tenantID, tuID := uuid.New(), uuid.New()
	tenantUsers := testutil.NewMockTenantUserRepository(&entity.TenantUser{ID: tuID, TenantID: tenantID, UserID: 7})
	users := &memUsers{users: map[uint64]*entity.User{7: {ID: 7, Email: "x@example.com", EmailVerified: false}}}
	uw := testutil.NewMockUserWalletRepository()
	otps := testutil.NewMockWalletOtpRepository()
	outbox := &memOutbox{}
	svc := NewPayoutWalletService(&testutil.MockTransactionManager{}, uw, otps, tenantUsers, users, nil, outbox)

	_, code, err := svc.RegisterWallet(context.Background(), tenantID, tuID, payoutAddr)
	if !errors.Is(err, ErrEmailNotVerified) || code != "" {
		t.Fatalf("expected ErrEmailNotVerified and no OTP, got %q, %v", code, err)
	}
	if len(uw.Wallets) != 0 || len(otps.Otps) != 0 || len(outbox.saved) != 0 {
		t.Fatalf("nothing should be created for an unverified email")
	}
}

// Before NEEDS_REVIEW payout-svc may still send the transfer, so an admin refund would pay twice.
func TestAdminCannotSettleBeforeNeedsReview(t *testing.T) {
	for _, status := range []string{entity.WithdrawalStatusPending, entity.WithdrawalStatusBroadcast} {
		for _, refund := range []bool{false, true} {
			f := newSettleFixture()
			ctx := context.Background()
			f.withdrawals.rows[0].Status = status
			before := *f.wallets.Wallets[f.wallet.ID]

			var err error
			if refund {
				_, err = f.svc.AdminFailWithdrawal(ctx, f.pending.ID, "admin", uuid.New(), false)
			} else {
				_, err = f.svc.AdminConfirmWithdrawal(ctx, f.pending.ID, 1, "0xhash", uuid.New(), false)
			}
			if !errors.Is(err, ErrWithdrawalNotSettleable) {
				t.Fatalf("%s refund=%v: err = %v, want ErrWithdrawalNotSettleable", status, refund, err)
			}
			w := f.wallets.Wallets[f.wallet.ID]
			if f.withdrawals.rows[0].Status != status || !w.AvailableBalance.Equal(before.AvailableBalance) || !w.PendingBalance.Equal(before.PendingBalance) {
				t.Fatalf("%s refund=%v: state changed: %s avail=%s pending=%s", status, refund, f.withdrawals.rows[0].Status, w.AvailableBalance, w.PendingBalance)
			}
		}
	}
}
