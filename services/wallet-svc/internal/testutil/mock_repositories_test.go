package testutil_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/testutil"
)

func TestMockTransactionManager(t *testing.T) {
	ctx := context.Background()

	// 1. Default inline execution
	tmDefault := &testutil.MockTransactionManager{}
	executed := false
	err := tmDefault.WithinTransaction(ctx, func(txCtx context.Context) error {
		executed = true
		return nil
	})
	if err != nil || !executed {
		t.Fatalf("expected inline execution without error, err=%v, executed=%v", err, executed)
	}

	// 2. Custom function pointer override
	expectedErr := errors.New("custom tx error")
	tmCustom := &testutil.MockTransactionManager{
		WithinTransactionFn: func(txCtx context.Context, fn func(context.Context) error) error {
			return expectedErr
		},
	}
	if err := tmCustom.WithinTransaction(ctx, func(txCtx context.Context) error { return nil }); !errors.Is(err, expectedErr) {
		t.Fatalf("expected %v, got %v", expectedErr, err)
	}
}

func TestMockTenantUserRepository_OverridePrecedence(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	userID := uint64(1001)
	tuID := uuid.New()
	code := "REF123"

	baseUser := &entity.TenantUser{
		ID:               tuID,
		TenantID:         tenantID,
		UserID:           userID,
		ExternalUserUUID: "ext-1",
		ReferralCode:     &code,
		Role:             entity.RoleF0,
	}

	overrideUser := &entity.TenantUser{ID: uuid.New(), ExternalUserUUID: "override"}
	customErr := errors.New("override error")

	repo := testutil.NewMockTenantUserRepository(baseUser)

	// FindByID override
	repo.FindByIDFn = func(_ context.Context, id uuid.UUID) (*entity.TenantUser, error) {
		return overrideUser, nil
	}
	got, err := repo.FindByID(ctx, tuID)
	if err != nil || got.ID != overrideUser.ID {
		t.Fatalf("expected override user, got %v (err: %v)", got, err)
	}

	// FindByExternalUUID override
	repo.FindByExternalUUIDFn = func(_ context.Context, tid uuid.UUID, ext string) (*entity.TenantUser, error) {
		return nil, customErr
	}
	if _, err := repo.FindByExternalUUID(ctx, tenantID, "ext-1"); !errors.Is(err, customErr) {
		t.Fatalf("expected custom error on FindByExternalUUID override, got %v", err)
	}

	// FindByReferralCode override
	repo.FindByReferralCodeFn = func(_ context.Context, tid uuid.UUID, ref string) (*entity.TenantUser, error) {
		return overrideUser, nil
	}
	got, err = repo.FindByReferralCode(ctx, tenantID, code)
	if err != nil || got.ID != overrideUser.ID {
		t.Fatalf("expected override user on FindByReferralCode, got %v (err: %v)", got, err)
	}

	// Create override
	repo.CreateFn = func(_ context.Context, user *entity.TenantUser) error {
		return customErr
	}
	if err := repo.Create(ctx, &entity.TenantUser{ID: uuid.New()}); !errors.Is(err, customErr) {
		t.Fatalf("expected custom error on Create override, got %v", err)
	}

	// Update override
	repo.UpdateFn = func(_ context.Context, user *entity.TenantUser) error {
		return customErr
	}
	if err := repo.Update(ctx, baseUser); !errors.Is(err, customErr) {
		t.Fatalf("expected custom error on Update override, got %v", err)
	}

	// FindByUserID override
	repo.FindByUserIDFn = func(_ context.Context, tid uuid.UUID, uid uint64) (*entity.TenantUser, error) {
		return overrideUser, nil
	}
	got, err = repo.FindByUserID(ctx, tenantID, userID)
	if err != nil || got.ID != overrideUser.ID {
		t.Fatalf("expected override user on FindByUserID, got %v", got)
	}

	// FindF0ByTenant override
	repo.FindF0ByTenantFn = func(_ context.Context, tid uuid.UUID) (*entity.TenantUser, error) {
		return overrideUser, nil
	}
	got, err = repo.FindF0ByTenant(ctx, tenantID)
	if err != nil || got.ID != overrideUser.ID {
		t.Fatalf("expected override user on FindF0ByTenant, got %v", got)
	}

	// FindChildren override
	repo.FindChildrenFn = func(_ context.Context, pid uuid.UUID) ([]*entity.TenantUser, error) {
		return []*entity.TenantUser{overrideUser}, nil
	}
	children, err := repo.FindChildren(ctx, tuID)
	if err != nil || len(children) != 1 || children[0].ID != overrideUser.ID {
		t.Fatalf("expected override children, got %v", children)
	}
}

func TestMockTenantUserRepository_SliceBackedMutations(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	u1ID := uuid.New()
	code1 := "CODE1"
	u1 := &entity.TenantUser{
		ID:               u1ID,
		TenantID:         tenantID,
		UserID:           101,
		ExternalUserUUID: "ext-101",
		ReferralCode:     &code1,
		Role:             entity.RoleF0,
	}

	repo := testutil.NewMockTenantUserRepository(u1)

	// Verify initial state
	found, err := repo.FindByID(ctx, u1ID)
	if err != nil || found.ID != u1ID {
		t.Fatalf("FindByID failed: %v", err)
	}

	// ReferralCode case insensitivity and whitespace trimming
	foundRef, err := repo.FindByReferralCode(ctx, tenantID, "  code1  ")
	if err != nil || foundRef.ID != u1ID {
		t.Fatalf("FindByReferralCode failed case/whitespace match: %v", err)
	}

	// NotFound check
	_, err = repo.FindByID(ctx, uuid.New())
	if !errors.Is(err, repository.ErrTenantUserNotFound) {
		t.Fatalf("expected ErrTenantUserNotFound, got %v", err)
	}

	// Create mutation
	u2ID := uuid.New()
	u2 := &entity.TenantUser{
		ID:                 u2ID,
		TenantID:           tenantID,
		UserID:             102,
		ExternalUserUUID:   "ext-102",
		Role:               entity.RoleF1,
		ParentTenantUserID: &u1ID,
	}
	if err := repo.Create(ctx, u2); err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if repo.CreateCount != 1 {
		t.Fatalf("expected CreateCount 1, got %d", repo.CreateCount)
	}

	// Verify newly created user is searchable by ID, ExternalUUID, UserID
	if u2Found, err := repo.FindByID(ctx, u2ID); err != nil || u2Found.UserID != 102 {
		t.Fatalf("newly created user not found by ID: %v", err)
	}
	if u2Found, err := repo.FindByExternalUUID(ctx, tenantID, "ext-102"); err != nil || u2Found.ID != u2ID {
		t.Fatalf("newly created user not found by ExternalUUID: %v", err)
	}
	if u2Found, err := repo.FindByUserID(ctx, tenantID, 102); err != nil || u2Found.ID != u2ID {
		t.Fatalf("newly created user not found by UserID: %v", err)
	}

	// FindChildren test
	children, err := repo.FindChildren(ctx, u1ID)
	if err != nil || len(children) != 1 || children[0].ID != u2ID {
		t.Fatalf("expected 1 child u2, got %v (err: %v)", children, err)
	}

	// Update mutation
	updatedCode := "UPDATED102"
	u2.ReferralCode = &updatedCode
	if err := repo.Update(ctx, u2); err != nil {
		t.Fatalf("Update failed: %v", err)
	}
	if u2Ref, err := repo.FindByReferralCode(ctx, tenantID, "updated102"); err != nil || u2Ref.ID != u2ID {
		t.Fatalf("updated referral code not reflected in repo: %v", err)
	}
}

func TestMockUserWalletRepository_OverridePrecedence(t *testing.T) {
	ctx := context.Background()
	wID := uuid.New()
	tenantID := uuid.New()
	tuID := uuid.New()

	baseWallet := &entity.UserWallet{
		ID:            wID,
		TenantID:      tenantID,
		TenantUserID:  tuID,
		WalletAddress: "0x1111",
		Status:        entity.UserWalletStatusActive,
		IsDefault:     true,
	}

	overrideWallet := &entity.UserWallet{ID: uuid.New(), WalletAddress: "0xoverride"}
	customErr := errors.New("wallet override error")

	repo := testutil.NewMockUserWalletRepository(baseWallet)

	// FindByID override
	repo.FindByIDFn = func(_ context.Context, id uuid.UUID) (*entity.UserWallet, error) {
		return overrideWallet, nil
	}
	got, err := repo.FindByID(ctx, wID)
	if err != nil || got.ID != overrideWallet.ID {
		t.Fatalf("expected override wallet, got %v", got)
	}

	// FindByTenantUser override
	repo.FindByTenantUserFn = func(_ context.Context, tid, tuid uuid.UUID) ([]*entity.UserWallet, error) {
		return []*entity.UserWallet{overrideWallet}, nil
	}
	wallets, err := repo.FindByTenantUser(ctx, tenantID, tuID)
	if err != nil || len(wallets) != 1 || wallets[0].ID != overrideWallet.ID {
		t.Fatalf("expected override wallet on FindByTenantUser, got %v", wallets)
	}

	// FindActiveDefault override
	repo.FindActiveDefaultFn = func(_ context.Context, tid, tuid uuid.UUID) (*entity.UserWallet, error) {
		return overrideWallet, nil
	}
	got, err = repo.FindActiveDefault(ctx, tenantID, tuID)
	if err != nil || got.ID != overrideWallet.ID {
		t.Fatalf("expected override wallet on FindActiveDefault, got %v", got)
	}

	// FindByAddress override
	repo.FindByAddressFn = func(_ context.Context, tid, tuid uuid.UUID, addr string) (*entity.UserWallet, error) {
		return overrideWallet, nil
	}
	got, err = repo.FindByAddress(ctx, tenantID, tuID, "0x1111")
	if err != nil || got.ID != overrideWallet.ID {
		t.Fatalf("expected override wallet on FindByAddress, got %v", got)
	}

	// Create override
	repo.CreateFn = func(_ context.Context, w *entity.UserWallet) error {
		return customErr
	}
	if err := repo.Create(ctx, &entity.UserWallet{ID: uuid.New()}); !errors.Is(err, customErr) {
		t.Fatalf("expected custom error on Create override, got %v", err)
	}

	// Update override
	repo.UpdateFn = func(_ context.Context, w *entity.UserWallet) error {
		return customErr
	}
	if err := repo.Update(ctx, baseWallet); !errors.Is(err, customErr) {
		t.Fatalf("expected custom error on Update override, got %v", err)
	}

	// ClearDefaults override
	repo.ClearDefaultsFn = func(_ context.Context, tid, tuid, exceptID uuid.UUID) error {
		return customErr
	}
	if err := repo.ClearDefaults(ctx, tenantID, tuID, wID); !errors.Is(err, customErr) {
		t.Fatalf("expected custom error on ClearDefaults override, got %v", err)
	}
}

func TestMockUserWalletRepository_SliceBackedMutationsAndClearDefaults(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	tuID := uuid.New()
	otherTuID := uuid.New()

	w1 := &entity.UserWallet{
		ID:            uuid.New(),
		TenantID:      tenantID,
		TenantUserID:  tuID,
		WalletAddress: "0xAAAA1111",
		Status:        entity.UserWalletStatusActive,
		IsDefault:     true,
	}
	w2 := &entity.UserWallet{
		ID:            uuid.New(),
		TenantID:      tenantID,
		TenantUserID:  tuID,
		WalletAddress: "0xBBBB2222",
		Status:        entity.UserWalletStatusActive,
		IsDefault:     false,
	}
	wOther := &entity.UserWallet{
		ID:            uuid.New(),
		TenantID:      tenantID,
		TenantUserID:  otherTuID,
		WalletAddress: "0xCCCC3333",
		Status:        entity.UserWalletStatusActive,
		IsDefault:     true,
	}

	repo := testutil.NewMockUserWalletRepository(w1, w2, wOther)

	// 1. FindActiveDefault returns default active wallet
	def, err := repo.FindActiveDefault(ctx, tenantID, tuID)
	if err != nil || def.ID != w1.ID {
		t.Fatalf("expected default wallet w1, got %v (err: %v)", def, err)
	}

	// 2. FindByAddress case insensitivity
	byAddr, err := repo.FindByAddress(ctx, tenantID, tuID, strings.ToLower(w1.WalletAddress))
	if err != nil || byAddr.ID != w1.ID {
		t.Fatalf("FindByAddress case-insensitive lookup failed: %v", err)
	}

	// 3. ClearDefaults excluding a new wallet (wNew)
	wNewID := uuid.New()
	if err := repo.ClearDefaults(ctx, tenantID, tuID, wNewID); err != nil {
		t.Fatalf("ClearDefaults failed: %v", err)
	}

	// w1 and w2 lose the default flag but stay ACTIVE
	if w1.IsDefault || w1.Status != entity.UserWalletStatusActive {
		t.Errorf("expected w1 active and not default, got IsDefault=%v, Status=%s", w1.IsDefault, w1.Status)
	}
	if w2.IsDefault || w2.Status != entity.UserWalletStatusActive {
		t.Errorf("expected w2 active and not default, got IsDefault=%v, Status=%s", w2.IsDefault, w2.Status)
	}
	// wOther must NOT be affected
	if !wOther.IsDefault || wOther.Status != entity.UserWalletStatusActive {
		t.Errorf("wOther for other user should remain untouched, got IsDefault=%v, Status=%s", wOther.IsDefault, wOther.Status)
	}

	// No default left: FindActiveDefault falls back to an ACTIVE wallet
	fallback, err := repo.FindActiveDefault(ctx, tenantID, tuID)
	if err != nil || (fallback.ID != w1.ID && fallback.ID != w2.ID) {
		t.Fatalf("expected fallback to an active wallet, got %v (err: %v)", fallback, err)
	}

	// 4. Create and Add wNew as active default
	wNew := &entity.UserWallet{
		ID:            wNewID,
		TenantID:      tenantID,
		TenantUserID:  tuID,
		WalletAddress: "0xDDDD4444",
		Status:        entity.UserWalletStatusActive,
		IsDefault:     true,
	}
	if err := repo.Create(ctx, wNew); err != nil {
		t.Fatalf("Create wNew failed: %v", err)
	}
	defNew, err := repo.FindActiveDefault(ctx, tenantID, tuID)
	if err != nil || defNew.ID != wNewID {
		t.Fatalf("expected newly created default wallet wNew, got %v (err: %v)", defNew, err)
	}

	// 5. Update mutation
	wNew.WalletAddress = "0xEEEE5555"
	if err := repo.Update(ctx, wNew); err != nil {
		t.Fatalf("Update wNew failed: %v", err)
	}
	updated, err := repo.FindByID(ctx, wNewID)
	if err != nil || updated.WalletAddress != "0xEEEE5555" {
		t.Fatalf("expected updated address 0xEEEE5555, got %v", updated)
	}
}

func TestMockWalletOtpRepository_OverrideAndExpiration(t *testing.T) {
	ctx := context.Background()
	walletID := uuid.New()
	now := time.Now().UTC()

	// 1. Override precedence
	overrideOtp := &entity.WalletOtp{ID: uuid.New()}
	customErr := errors.New("otp override error")
	repo := testutil.NewMockWalletOtpRepository()

	repo.FindLatestActiveFn = func(_ context.Context, wid uuid.UUID) (*entity.WalletOtp, error) {
		return overrideOtp, nil
	}
	got, err := repo.FindLatestActive(ctx, walletID)
	if err != nil || got.ID != overrideOtp.ID {
		t.Fatalf("expected override OTP, got %v (err: %v)", got, err)
	}

	repo.CreateFn = func(_ context.Context, otp *entity.WalletOtp) error {
		return customErr
	}
	if err := repo.Create(ctx, &entity.WalletOtp{ID: uuid.New()}); !errors.Is(err, customErr) {
		t.Fatalf("expected custom error on Create override, got %v", err)
	}

	repo.UpdateFn = func(_ context.Context, otp *entity.WalletOtp) error {
		return customErr
	}
	if err := repo.Update(ctx, overrideOtp); !errors.Is(err, customErr) {
		t.Fatalf("expected custom error on Update override, got %v", err)
	}

	// 2. Slice-backed behavior: Empty returns ErrOtpExpired
	freshRepo := testutil.NewMockWalletOtpRepository()
	_, err = freshRepo.FindLatestActive(ctx, walletID)
	if !errors.Is(err, repository.ErrOtpExpired) {
		t.Fatalf("expected ErrOtpExpired on empty repo, got %v", err)
	}

	// 3. Expired OTP returns ErrOtpExpired
	expiredOtp := &entity.WalletOtp{
		ID:           uuid.New(),
		UserWalletID: walletID,
		OtpHash:      "hash-expired",
		ExpiresAt:    now.Add(-10 * time.Minute), // expired in past
		CreatedAt:    now.Add(-25 * time.Minute),
	}
	freshRepo.Otps = append(freshRepo.Otps, expiredOtp)
	_, err = freshRepo.FindLatestActive(ctx, walletID)
	if !errors.Is(err, repository.ErrOtpExpired) {
		t.Fatalf("expected ErrOtpExpired for expired OTP, got %v", err)
	}

	// 4. Used OTP returns ErrOtpExpired
	usedTime := now.Add(-5 * time.Minute)
	usedOtp := &entity.WalletOtp{
		ID:           uuid.New(),
		UserWalletID: walletID,
		OtpHash:      "hash-used",
		ExpiresAt:    now.Add(10 * time.Minute),
		UsedAt:       &usedTime,
		CreatedAt:    now.Add(-5 * time.Minute),
	}
	freshRepo.Otps = append(freshRepo.Otps, usedOtp)
	_, err = freshRepo.FindLatestActive(ctx, walletID)
	if !errors.Is(err, repository.ErrOtpExpired) {
		t.Fatalf("expected ErrOtpExpired for used OTP, got %v", err)
	}

	// 5. Valid Active OTP returns successfully
	validOtp := &entity.WalletOtp{
		ID:           uuid.New(),
		UserWalletID: walletID,
		OtpHash:      "hash-valid",
		ExpiresAt:    now.Add(15 * time.Minute),
		CreatedAt:    now,
	}
	if err := freshRepo.Create(ctx, validOtp); err != nil {
		t.Fatalf("Create validOtp failed: %v", err)
	}

	latest, err := freshRepo.FindLatestActive(ctx, walletID)
	if err != nil || latest.ID != validOtp.ID {
		t.Fatalf("expected validOtp to be returned, got %v (err: %v)", latest, err)
	}

	// 6. Mutate to used via Update and verify it expires
	validOtp.UsedAt = &now
	if err := freshRepo.Update(ctx, validOtp); err != nil {
		t.Fatalf("Update validOtp failed: %v", err)
	}
	_, err = freshRepo.FindLatestActive(ctx, walletID)
	if !errors.Is(err, repository.ErrOtpExpired) {
		t.Fatalf("expected ErrOtpExpired after marking OTP used, got %v", err)
	}
}


func TestMockWithdrawalRepository(t *testing.T) {
	ctx := context.Background()
	wID := uuid.New()
	tenantID := uuid.New()
	key := "idem-key"

	repo := &testutil.MockWithdrawalRepository{}

	// Default FindByID returns ErrWithdrawalNotFound
	_, err := repo.FindByID(ctx, wID)
	if !errors.Is(err, repository.ErrWithdrawalNotFound) {
		t.Fatalf("expected ErrWithdrawalNotFound, got %v", err)
	}

	// Default FindByIdempotencyKey returns nil, nil
	w, err := repo.FindByIdempotencyKey(ctx, tenantID, key)
	if err != nil || w != nil {
		t.Fatalf("expected nil, nil, got %v, %v", w, err)
	}

	// Default Create and TransitionStatus return nil
	if err := repo.Create(ctx, &entity.Withdrawal{ID: wID}); err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if err := repo.TransitionStatus(ctx, wID, []string{entity.WithdrawalStatusPending}, repository.WithdrawalTransition{Status: entity.WithdrawalStatusConfirmed}); err != nil {
		t.Fatalf("TransitionStatus failed: %v", err)
	}

	// Default FindByIDForUpdate falls back to FindByID
	if _, err := repo.FindByIDForUpdate(ctx, wID); !errors.Is(err, repository.ErrWithdrawalNotFound) {
		t.Fatalf("expected ErrWithdrawalNotFound from FindByIDForUpdate, got %v", err)
	}

	// Function pointer override
	expectedWithdrawal := &entity.Withdrawal{ID: wID}
	repo.FindByIDFn = func(_ context.Context, id uuid.UUID) (*entity.Withdrawal, error) {
		return expectedWithdrawal, nil
	}
	got, err := repo.FindByID(ctx, wID)
	if err != nil || got.ID != wID {
		t.Fatalf("override FindByID failed: %v", err)
	}
}

func TestMockWalletRepository(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	tuID := uuid.New()
	walletID := uuid.New()

	repo := &testutil.MockWalletRepository{}

	// Default FindByTenantUser returns ErrWalletNotFound
	_, err := repo.FindByTenantUser(ctx, tenantID, tuID, "USD")
	if !errors.Is(err, repository.ErrWalletNotFound) {
		t.Fatalf("expected ErrWalletNotFound, got %v", err)
	}

	// GetOrCreate creates once; GetOrCreateForUpdate returns the same wallet
	w1, err := repo.GetOrCreate(ctx, tenantID, tuID, "USD")
	if err != nil || w1.TenantID != tenantID || w1.Status != entity.WalletStatusActive {
		t.Fatalf("GetOrCreate failed: %v", err)
	}
	w2, err := repo.GetOrCreateForUpdate(ctx, tenantID, tuID, "USD")
	if err != nil || w2.ID != w1.ID {
		t.Fatalf("GetOrCreateForUpdate should return the stored wallet: %v", err)
	}

	// AdjustBalances on an unknown wallet returns ErrWalletNotFound
	if _, err := repo.AdjustBalances(ctx, walletID, decimal.Zero, decimal.Zero, decimal.Zero); !errors.Is(err, repository.ErrWalletNotFound) {
		t.Fatalf("expected ErrWalletNotFound, got %v", err)
	}

	// AdjustBalances applies deltas and bumps row_version
	updated, err := repo.AdjustBalances(ctx, w1.ID, decimal.NewFromInt(-10), decimal.NewFromInt(10), decimal.Zero)
	if err != nil {
		t.Fatalf("AdjustBalances failed: %v", err)
	}
	if !updated.AvailableBalance.Equal(decimal.NewFromInt(-10)) || !updated.PendingBalance.Equal(decimal.NewFromInt(10)) || updated.RowVersion != w1.RowVersion+1 {
		t.Fatalf("unexpected wallet after AdjustBalances: %+v", updated)
	}

	// Pending may not go negative, mirroring the DB CHECK constraint
	if _, err := repo.AdjustBalances(ctx, w1.ID, decimal.Zero, decimal.NewFromInt(-11), decimal.Zero); !errors.Is(err, repository.ErrBalanceInvariant) {
		t.Fatalf("expected ErrBalanceInvariant, got %v", err)
	}

	// ApplyAvailableDelta credits an existing wallet and creates a missing one
	credited, err := repo.ApplyAvailableDelta(ctx, tenantID, tuID, "USD", decimal.NewFromInt(25))
	if err != nil || credited.ID != w1.ID || !credited.AvailableBalance.Equal(decimal.NewFromInt(15)) {
		t.Fatalf("ApplyAvailableDelta on existing wallet failed: %+v, %v", credited, err)
	}
	otherUser := uuid.New()
	created, err := repo.ApplyAvailableDelta(ctx, tenantID, otherUser, "USD", decimal.NewFromInt(-5))
	if err != nil || !created.AvailableBalance.Equal(decimal.NewFromInt(-5)) || repo.ByTenantUser(otherUser) == nil {
		t.Fatalf("ApplyAvailableDelta should create the wallet: %+v, %v", created, err)
	}

	// CreateLedger stores; ListLedgers filters by wallet
	if err := repo.CreateLedger(ctx, &entity.WalletLedger{WalletAccountID: w1.ID}); err != nil {
		t.Fatalf("CreateLedger failed: %v", err)
	}
	ledgers, err := repo.ListLedgers(ctx, walletID, 0, 0)
	if err != nil || ledgers != nil {
		t.Fatalf("ListLedgers for unknown wallet should be empty: %v, %v", ledgers, err)
	}
	ledgers, err = repo.ListLedgers(ctx, w1.ID, 0, 0)
	if err != nil || len(ledgers) != 1 {
		t.Fatalf("ListLedgers failed: %v, %v", ledgers, err)
	}
}

func TestMockTransactionRepository(t *testing.T) {
	ctx := context.Background()
	txID := uuid.New()
	tenantID := uuid.New()

	repo := &testutil.MockTransactionRepository{}

	// Default FindByID returns ErrTransactionNotFound
	_, err := repo.FindByID(ctx, txID)
	if !errors.Is(err, repository.ErrTransactionNotFound) {
		t.Fatalf("expected ErrTransactionNotFound, got %v", err)
	}

	// Default FindByExternalID returns ErrTransactionNotFound
	_, err = repo.FindByExternalID(ctx, tenantID, "ext-1")
	if !errors.Is(err, repository.ErrTransactionNotFound) {
		t.Fatalf("expected ErrTransactionNotFound, got %v", err)
	}

	// Default SumClawbackUsd returns zero
	sum, err := repo.SumClawbackUsd(ctx, txID)
	if err != nil || !sum.IsZero() {
		t.Fatalf("expected zero sum, got %v", sum)
	}

	// Default Create and UpdateStatus
	if err := repo.Create(ctx, &entity.Transaction{ID: txID}); err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if err := repo.UpdateStatus(ctx, txID, "COMPLETED"); err != nil {
		t.Fatalf("UpdateStatus failed: %v", err)
	}
}

func TestMockCommissionRepository(t *testing.T) {
	ctx := context.Background()
	txID := uuid.New()

	repo := &testutil.MockCommissionRepository{}

	if err := repo.CreateCommissionTransactions(ctx, []*entity.CommissionTransaction{}); err != nil {
		t.Fatalf("CreateCommissionTransactions failed: %v", err)
	}
	comms, err := repo.FindByTransactionID(ctx, txID)
	if err != nil || comms != nil {
		t.Fatalf("FindByTransactionID failed: %v", err)
	}
	origComms, err := repo.FindOriginalCommissionTransactions(ctx, txID)
	if err != nil || origComms != nil {
		t.Fatalf("FindOriginalCommissionTransactions failed: %v", err)
	}
}

func TestMockAgreementRepository(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	f0ID := uuid.New()
	f1ID := uuid.New()

	repo := &testutil.MockAgreementRepository{}

	// Default FindEffectiveR1 and FindEffectiveR2 return nil, nil
	r1, err := repo.FindEffectiveR1(ctx, tenantID, f0ID, f1ID, time.Now())
	if err != nil || r1 != nil {
		t.Fatalf("FindEffectiveR1 failed: %v", err)
	}
	r2, err := repo.FindEffectiveR2(ctx, tenantID, f1ID, time.Now())
	if err != nil || r2 != nil {
		t.Fatalf("FindEffectiveR2 failed: %v", err)
	}

	// Default FindCurrentR1 and FindCurrentR2 return ErrAgreementNotFound
	_, err = repo.FindCurrentR1(ctx, tenantID, f0ID, f1ID)
	if !errors.Is(err, repository.ErrAgreementNotFound) {
		t.Fatalf("expected ErrAgreementNotFound, got %v", err)
	}
	_, err = repo.FindCurrentR2(ctx, tenantID, f1ID)
	if !errors.Is(err, repository.ErrAgreementNotFound) {
		t.Fatalf("expected ErrAgreementNotFound, got %v", err)
	}

	// Default Create, CloseAgreement, ListHistory
	if err := repo.Create(ctx, &entity.CommissionAgreement{ID: uuid.New()}); err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if err := repo.CloseAgreement(ctx, uuid.New(), time.Now()); err != nil {
		t.Fatalf("CloseAgreement failed: %v", err)
	}
	history, err := repo.ListHistory(ctx, tenantID, f0ID, 0, 0)
	if err != nil || history != nil {
		t.Fatalf("ListHistory failed: %v", err)
	}
}
