package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/repository/repository_impl"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)
func setupTestDB(t *testing.T) *gorm.DB {
	dbPath := t.TempDir() + "/test.db"
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	require.NoError(t, err)

	err = db.AutoMigrate(
		&entity.Tenant{},
		&entity.TenantUser{},
		&entity.TradingAccount{},
		&entity.CommissionAgreement{},
		&entity.Transaction{},
		&entity.CommissionTransaction{},
		&entity.WalletAccount{},
		&entity.WalletLedger{},
		&entity.UserWallet{},
		&entity.WalletOtp{},
		&entity.Withdrawal{},
	)
	require.NoError(t, err)
	return db
}

// TestAffiliateEndToEndSection14 reproduces the exact story from docs/database/schema.md Section 14:
// 1. 01/10: Admin creates Exness (t-exness) and F0 Minh (tu-minh).
// 2. 03/10 14:00: Lan logs in, links under Minh -> F1 (tu-lan). Minh sets R1 = 70% for Lan (ag-r1-1).
// 3. 03/10 14:30: Lan sets R2 = 40% for all her F2s (ag-r2-1).
// 4. 05/10 10:00: Hùng logs in, links under Lan -> F2 (tu-hung, LinkedAt = 05/10 10:00), adds MT5 51234567.
// 5. 10/10 09:00: Hùng trades 125 lot XAUUSD, closed 09:00. P = 1,000 USD (tx-001).
//    -> Rates: R1 = 70%, R2 = 40%.
//    -> Split: Minh = 300 USD, Lan = 420 USD, Hùng = 280 USD.
// 6. 12/10: Lan withdraws 400 USDT (wd-001): Avail: 420 -> 20, Pending: 400.
//    Confirmed -> Pending: 0, TotalWithdrawn: 400. Lan receives 399.8 USDT (fee 0.2).
// 7. 20/10 10:00: Lan changes R2 to 50% (ag-r2-2). Old trades not recalculated.
// 8. 22/10: Broker claws back 200 USD of tx-001 (tx-002).
//    -> Uses original rates (70% / 40%), NOT 50%.
//    -> Recalled: Minh = 60, Lan = 84, Hùng = 56.
//    -> Lan wallet: 20 - 84 = -64 USD (negative!).
// 9. Final balances:
//    - Minh: Available = 240, Pending = 0, Withdrawn = 0
//    - Lan:  Available = -64, Pending = 0, Withdrawn = 400
//    - Hùng: Available = 224, Pending = 0, Withdrawn = 0
// 10. Withdrawal blocked when available balance is negative.
func TestAffiliateEndToEndSection14(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t)

	txManager := repository_impl.NewTransactionManager(db)
	tenantUserRepo := repository_impl.NewTenantUserRepository(db)
	agreementRepo := repository_impl.NewAgreementRepository(db)
	txRepo := repository_impl.NewTransactionRepository(db)
	commRepo := repository_impl.NewCommissionRepository(db)
	walletRepo := repository_impl.NewWalletRepository(db)
	withdrawalRepo := repository_impl.NewWithdrawalRepository(db)

	affiliateSvc := service.NewAffiliateService(txManager, tenantUserRepo, agreementRepo, txRepo, commRepo, walletRepo)
	walletSvc := service.NewWalletService(txManager, walletRepo, withdrawalRepo)

	// Step 1: 01/10 - Tenant Exness & F0 Minh
	tenantID := uuid.New()
	tenant := &entity.Tenant{
		ID:     tenantID,
		Code:   "exness",
		Name:   "Exness",
		Status: "ACTIVE",
	}
	require.NoError(t, db.Create(tenant).Error)

	minhID := uuid.New()
	minhRef := "MINH888"
	minhF0 := &entity.TenantUser{
		ID:               minhID,
		TenantID:         tenantID,
		UserID:           1001,
		ExternalUserUUID: "exn-minh-01",
		Role:             entity.RoleF0,
		ReferralCode:     &minhRef,
		Status:           "ACTIVE",
	}
	require.NoError(t, tenantUserRepo.Create(ctx, minhF0))

	// Step 2: 03/10 14:00 - F1 Lan links under Minh, R1 = 70%
	t03Oct1400 := time.Date(2026, 10, 3, 14, 0, 0, 0, time.UTC)
	lanID := uuid.New()
	lanRef := "LAN2025"
	lanF1 := &entity.TenantUser{
		ID:                 lanID,
		TenantID:           tenantID,
		UserID:             1002,
		ExternalUserUUID:   "exn-lan-02",
		Role:               entity.RoleF1,
		ReferralCode:       &lanRef,
		ParentTenantUserID: &minhID,
		LinkedAt:           &t03Oct1400,
		Status:             "ACTIVE",
	}
	require.NoError(t, tenantUserRepo.Create(ctx, lanF1))

	r1Ag := &entity.CommissionAgreement{
		ID:                 uuid.New(),
		TenantID:           tenantID,
		ParentTenantUserID: minhID,
		ChildTenantUserID:  &lanID,
		Rate:               decimal.NewFromFloat(70.00),
		EffectiveFrom:      t03Oct1400,
		EffectiveTo:        nil,
		CreatedBy:          minhID,
	}
	require.NoError(t, agreementRepo.Create(ctx, r1Ag))

	// Step 3: 03/10 14:30 - Lan sets R2 = 40% for all her F2s
	t03Oct1430 := time.Date(2026, 10, 3, 14, 30, 0, 0, time.UTC)
	r2Ag1 := &entity.CommissionAgreement{
		ID:                 uuid.New(),
		TenantID:           tenantID,
		ParentTenantUserID: lanID,
		ChildTenantUserID:  nil, // all F2s
		Rate:               decimal.NewFromFloat(40.00),
		EffectiveFrom:      t03Oct1430,
		EffectiveTo:        nil,
		CreatedBy:          lanID,
	}
	require.NoError(t, agreementRepo.Create(ctx, r2Ag1))

	// Step 4: 05/10 10:00 - F2 Hùng links under Lan
	t05Oct1000 := time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC)
	hungID := uuid.New()
	hungF2 := &entity.TenantUser{
		ID:                 hungID,
		TenantID:           tenantID,
		UserID:             1003,
		ExternalUserUUID:   "exn-hung-03",
		Role:               entity.RoleF2,
		ParentTenantUserID: &lanID,
		LinkedAt:           &t05Oct1000,
		Status:             "ACTIVE",
	}
	require.NoError(t, tenantUserRepo.Create(ctx, hungF2))

	taHungID := uuid.New()
	taHung := &entity.TradingAccount{
		ID:            taHungID,
		TenantID:      tenantID,
		TenantUserID:  hungID,
		AccountNumber: "51234567",
		Platform:      "MT5",
		Currency:      "USD",
		Status:        "ACTIVE",
	}
	require.NoError(t, db.Create(taHung).Error)

	// Step 5: 10/10 09:00 - Hùng trades 125 lot XAUUSD, closed 09:00. P = 1,000 USD
	t10Oct0900 := time.Date(2026, 10, 10, 9, 0, 0, 0, time.UTC)
	tradeCmd := service.IngestTradeCommand{
		TenantID:              tenantID,
		TenantUserID:          hungID,
		TradingAccountID:      taHungID,
		ExternalTransactionID: "88812345", // tx-001
		Symbol:                "XAUUSD",
		Lots:                  decimal.NewFromFloat(125.00),
		CloseTime:             t10Oct0900,
		RebateAmount:          decimal.NewFromInt(1000),
		RebateCurrency:        "USD",
	}
	tx, commSlices, err := affiliateSvc.ProcessTrade(ctx, tradeCmd)
	require.NoError(t, err)
	require.NotNil(t, tx)
	require.Len(t, commSlices, 3)

	// Verify split: Minh = 300, Lan = 420, Hùng = 280
	var f0Share, f1Share, f2Share decimal.Decimal
	for _, slice := range commSlices {
		switch slice.BeneficiaryTenantUserID {
		case minhID:
			f0Share = slice.CommissionAmount
		case lanID:
			f1Share = slice.CommissionAmount
		case hungID:
			f2Share = slice.CommissionAmount
		}
	}
	assert.True(t, f0Share.Equal(decimal.NewFromInt(300)), "Minh must receive 300 USD")
	assert.True(t, f1Share.Equal(decimal.NewFromInt(420)), "Lan must receive 420 USD")
	assert.True(t, f2Share.Equal(decimal.NewFromInt(280)), "Hung must receive 280 USD")
	assert.True(t, f0Share.Add(f1Share).Add(f2Share).Equal(decimal.NewFromInt(1000)), "Sum must equal 1,000 USD")

	// Verify wallet balances after step 5
	wMinh, err := walletSvc.GetWallet(ctx, tenantID, minhID)
	require.NoError(t, err)
	assert.True(t, wMinh.AvailableBalance.Equal(decimal.NewFromInt(300)))

	wLan, err := walletSvc.GetWallet(ctx, tenantID, lanID)
	require.NoError(t, err)
	assert.True(t, wLan.AvailableBalance.Equal(decimal.NewFromInt(420)))

	wHung, err := walletSvc.GetWallet(ctx, tenantID, hungID)
	require.NoError(t, err)
	assert.True(t, wHung.AvailableBalance.Equal(decimal.NewFromInt(280)))

	// Step 6: 12/10 - Lan withdraws 400 USDT (wd-001)
	userWalletID := uuid.New()
	withdrawal, err := walletSvc.RequestWithdrawal(ctx, service.RequestWithdrawalCommand{
		TenantID:       tenantID,
		TenantUserID:   lanID,
		UserWalletID:   userWalletID,
		Amount:         decimal.NewFromInt(400),
		IdempotencyKey: "wd-001-idemp",
		WalletAddress:  "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed",
	})
	require.NoError(t, err)
	assert.Equal(t, entity.WithdrawalStatusPending, withdrawal.Status)
	assert.True(t, withdrawal.ReceiveAmount.Equal(decimal.NewFromFloat(399.8)), "User receives 399.8 after 0.2 fee")

	// Check Lan wallet during hold: Available = 20, Pending = 400
	wLanAfterHold, err := walletSvc.GetWallet(ctx, tenantID, lanID)
	require.NoError(t, err)
	assert.True(t, wLanAfterHold.AvailableBalance.Equal(decimal.NewFromInt(20)))
	assert.True(t, wLanAfterHold.PendingBalance.Equal(decimal.NewFromInt(400)))

	// Chain confirms after 15 blocks -> CONFIRMED
	confirmedWd, err := walletSvc.ConfirmWithdrawal(ctx, withdrawal.ID, 43128765, "0x9c1fe2a4...")
	require.NoError(t, err)
	assert.Equal(t, entity.WithdrawalStatusConfirmed, confirmedWd.Status)

	wLanConfirmed, err := walletSvc.GetWallet(ctx, tenantID, lanID)
	require.NoError(t, err)
	assert.True(t, wLanConfirmed.AvailableBalance.Equal(decimal.NewFromInt(20)))
	assert.True(t, wLanConfirmed.PendingBalance.Equal(decimal.Zero))
	assert.True(t, wLanConfirmed.TotalWithdrawn.Equal(decimal.NewFromInt(400)))

	// Step 7: 20/10 10:00 - Lan changes R2 to 50%
	t20Oct1000 := time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC)
	require.NoError(t, agreementRepo.CloseAgreement(ctx, r2Ag1.ID, t20Oct1000))

	r2Ag2 := &entity.CommissionAgreement{
		ID:                 uuid.New(),
		TenantID:           tenantID,
		ParentTenantUserID: lanID,
		ChildTenantUserID:  nil,
		Rate:               decimal.NewFromFloat(50.00),
		EffectiveFrom:      t20Oct1000,
		EffectiveTo:        nil,
		CreatedBy:          lanID,
	}
	require.NoError(t, agreementRepo.Create(ctx, r2Ag2))

	// Step 8: 22/10 - Broker claws back 200 USD of tx-001 (scalping)
	clawCmd := service.IngestClawbackCommand{
		TenantID:                      tenantID,
		ExternalTransactionID:         "CB-88812345",
		OriginalExternalTransactionID: "88812345",
		CloseTime:                     time.Date(2026, 10, 22, 11, 0, 0, 0, time.UTC),
		RecallAmount:                  decimal.NewFromInt(200),
		Currency:                      "USD",
	}
	clawTx, clawSlices, err := affiliateSvc.ProcessClawback(ctx, clawCmd)
	require.NoError(t, err)
	require.NotNil(t, clawTx)
	require.Len(t, clawSlices, 3)

	// Verify clawback: Minh = -60, Lan = -84, Hùng = -56
	var f0Claw, f1Claw, f2Claw decimal.Decimal
	for _, slice := range clawSlices {
		switch slice.BeneficiaryTenantUserID {
		case minhID:
			f0Claw = slice.CommissionAmount
		case lanID:
			f1Claw = slice.CommissionAmount
		case hungID:
			f2Claw = slice.CommissionAmount
		}
	}
	assert.True(t, f0Claw.Equal(decimal.NewFromInt(-60)), "Minh must be deducted 60 USD")
	assert.True(t, f1Claw.Equal(decimal.NewFromInt(-84)), "Lan must be deducted 84 USD")
	assert.True(t, f2Claw.Equal(decimal.NewFromInt(-56)), "Hung must be deducted 56 USD")
	assert.True(t, f0Claw.Add(f1Claw).Add(f2Claw).Equal(decimal.NewFromInt(-200)), "Clawback sum must equal -200 USD")

	// Step 9: Final wallet balance verification per table in Section 14
	// Minh: Available = 240, Pending = 0, Withdrawn = 0
	finalMinh, err := walletSvc.GetWallet(ctx, tenantID, minhID)
	require.NoError(t, err)
	assert.True(t, finalMinh.AvailableBalance.Equal(decimal.NewFromInt(240)), "Minh final available balance = 240")
	assert.True(t, finalMinh.PendingBalance.Equal(decimal.Zero))
	assert.True(t, finalMinh.TotalWithdrawn.Equal(decimal.Zero))

	// Lan: Available = -64, Pending = 0, Withdrawn = 400
	finalLan, err := walletSvc.GetWallet(ctx, tenantID, lanID)
	require.NoError(t, err)
	assert.True(t, finalLan.AvailableBalance.Equal(decimal.NewFromInt(-64)), "Lan final available balance = -64 (negative!)")
	assert.True(t, finalLan.PendingBalance.Equal(decimal.Zero))
	assert.True(t, finalLan.TotalWithdrawn.Equal(decimal.NewFromInt(400)))

	// Hùng: Available = 224, Pending = 0, Withdrawn = 0
	finalHung, err := walletSvc.GetWallet(ctx, tenantID, hungID)
	require.NoError(t, err)
	assert.True(t, finalHung.AvailableBalance.Equal(decimal.NewFromInt(224)), "Hung final available balance = 224")
	assert.True(t, finalHung.PendingBalance.Equal(decimal.Zero))
	assert.True(t, finalHung.TotalWithdrawn.Equal(decimal.Zero))

	// Step 10: Verify Lan cannot withdraw when balance is negative
	_, err = walletSvc.RequestWithdrawal(ctx, service.RequestWithdrawalCommand{
		TenantID:       tenantID,
		TenantUserID:   lanID,
		UserWalletID:   userWalletID,
		Amount:         decimal.NewFromInt(10),
		IdempotencyKey: "wd-lan-negative-attempt",
		WalletAddress:  "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed",
	})
	require.ErrorIs(t, err, repository.ErrNegativeBalanceBlock, "Must block withdrawal when available balance is negative")
}

// TestRoundingPrecisionSection44 reproduces the exact rounding example from Section 4.4:
// P = 0.123457 USD, R1 = 70%, R2 = 33%
// Step 1: F0 -> F1: 0.123457 * 70% = 0.0864199 -> floor 0.086419, F0 keeps 0.123457 - 0.086419 = 0.037038
// Step 2: F1 -> F2: 0.086419 * 33% = 0.02851827 -> floor 0.028518, F1 keeps 0.086419 - 0.028518 = 0.057901
// Expected result:
// - F0 = 0.037038
// - F1 = 0.057901
// - F2 = 0.028518
// Total: 0.037038 + 0.057901 + 0.028518 = 0.123457 (100% exact!).
func TestRoundingPrecisionSection44(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t)

	txManager := repository_impl.NewTransactionManager(db)
	tenantUserRepo := repository_impl.NewTenantUserRepository(db)
	agreementRepo := repository_impl.NewAgreementRepository(db)
	txRepo := repository_impl.NewTransactionRepository(db)
	commRepo := repository_impl.NewCommissionRepository(db)
	walletRepo := repository_impl.NewWalletRepository(db)

	affiliateSvc := service.NewAffiliateService(txManager, tenantUserRepo, agreementRepo, txRepo, commRepo, walletRepo)

	tenantID := uuid.New()
	require.NoError(t, db.Create(&entity.Tenant{ID: tenantID, Code: "exness", Name: "Exness"}).Error)

	f0ID := uuid.New()
	require.NoError(t, tenantUserRepo.Create(ctx, &entity.TenantUser{
		ID: f0ID, TenantID: tenantID, UserID: 1, ExternalUserUUID: "exn-round-f0", Role: entity.RoleF0, Status: "ACTIVE",
	}))

	tLinked := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	f1ID := uuid.New()
	require.NoError(t, tenantUserRepo.Create(ctx, &entity.TenantUser{
		ID: f1ID, TenantID: tenantID, UserID: 2, ExternalUserUUID: "exn-round-f1", Role: entity.RoleF1,
		ParentTenantUserID: &f0ID, LinkedAt: &tLinked, Status: "ACTIVE",
	}))

	f2ID := uuid.New()
	require.NoError(t, tenantUserRepo.Create(ctx, &entity.TenantUser{
		ID: f2ID, TenantID: tenantID, UserID: 3, ExternalUserUUID: "exn-round-f2", Role: entity.RoleF2,
		ParentTenantUserID: &f1ID, LinkedAt: &tLinked, Status: "ACTIVE",
	}))

	// R1 = 70%
	require.NoError(t, agreementRepo.Create(ctx, &entity.CommissionAgreement{
		ID:                 uuid.New(),
		TenantID:           tenantID,
		ParentTenantUserID: f0ID,
		ChildTenantUserID:  &f1ID,
		Rate:               decimal.NewFromFloat(70.00),
		EffectiveFrom:      tLinked,
	}))

	// R2 = 33%
	require.NoError(t, agreementRepo.Create(ctx, &entity.CommissionAgreement{
		ID:                 uuid.New(),
		TenantID:           tenantID,
		ParentTenantUserID: f1ID,
		ChildTenantUserID:  nil,
		Rate:               decimal.NewFromFloat(33.00),
		EffectiveFrom:      tLinked,
	}))

	p, err := decimal.NewFromString("0.123457")
	require.NoError(t, err)

	tradeCmd := service.IngestTradeCommand{
		TenantID:              tenantID,
		TenantUserID:          f2ID,
		TradingAccountID:      uuid.New(),
		ExternalTransactionID: "tx-small-001",
		Symbol:                "EURUSD",
		Lots:                  decimal.NewFromFloat(0.1),
		CloseTime:             tLinked.Add(time.Hour),
		RebateAmount:          p,
		RebateCurrency:        "USD",
	}

	_, commSlices, err := affiliateSvc.ProcessTrade(ctx, tradeCmd)
	require.NoError(t, err)
	require.Len(t, commSlices, 3)

	var f0Amount, f1Amount, f2Amount decimal.Decimal
	for _, slice := range commSlices {
		switch slice.BeneficiaryTenantUserID {
		case f0ID:
			f0Amount = slice.CommissionAmount
		case f1ID:
			f1Amount = slice.CommissionAmount
		case f2ID:
			f2Amount = slice.CommissionAmount
		}
	}

	expF0 := entity.MustParseAmount("0.037038")
	expF1 := entity.MustParseAmount("0.057901")
	expF2 := entity.MustParseAmount("0.028518")

	assert.True(t, f0Amount.Equal(expF0), "F0 expected 0.037038, got %s", f0Amount)
	assert.True(t, f1Amount.Equal(expF1), "F1 expected 0.057901, got %s", f1Amount)
	assert.True(t, f2Amount.Equal(expF2), "F2 expected 0.028518, got %s", f2Amount)

	sum := f0Amount.Add(f1Amount).Add(f2Amount)
	assert.True(t, sum.Equal(p), "Sum must equal exactly 0.123457, got %s", sum)
}

// TestTradeBeforeLinkedAt verifies that trades closed before LinkedAt give 100% to F0.
func TestTradeBeforeLinkedAt(t *testing.T) {
	ctx := context.Background()
	db := setupTestDB(t)

	txManager := repository_impl.NewTransactionManager(db)
	tenantUserRepo := repository_impl.NewTenantUserRepository(db)
	agreementRepo := repository_impl.NewAgreementRepository(db)
	txRepo := repository_impl.NewTransactionRepository(db)
	commRepo := repository_impl.NewCommissionRepository(db)
	walletRepo := repository_impl.NewWalletRepository(db)

	affiliateSvc := service.NewAffiliateService(txManager, tenantUserRepo, agreementRepo, txRepo, commRepo, walletRepo)

	tenantID := uuid.New()
	require.NoError(t, db.Create(&entity.Tenant{ID: tenantID, Code: "xm", Name: "XM"}).Error)

	f0ID := uuid.New()
	require.NoError(t, tenantUserRepo.Create(ctx, &entity.TenantUser{
		ID: f0ID, TenantID: tenantID, UserID: 10, ExternalUserUUID: "xm-f0", Role: entity.RoleF0, Status: "ACTIVE",
	}))

	f1ID := uuid.New()
	require.NoError(t, tenantUserRepo.Create(ctx, &entity.TenantUser{
		ID: f1ID, TenantID: tenantID, UserID: 11, ExternalUserUUID: "xm-f1", Role: entity.RoleF1,
		ParentTenantUserID: &f0ID, Status: "ACTIVE",
	}))

	// F2 linked at 09:30
	tLinked := time.Date(2026, 10, 10, 9, 30, 0, 0, time.UTC)
	f2ID := uuid.New()
	require.NoError(t, tenantUserRepo.Create(ctx, &entity.TenantUser{
		ID: f2ID, TenantID: tenantID, UserID: 12, ExternalUserUUID: "xm-f2", Role: entity.RoleF2,
		ParentTenantUserID: &f1ID, LinkedAt: &tLinked, Status: "ACTIVE",
	}))

	// Trade closed at 09:00 (BEFORE 09:30 linkage) per Example 1 in Section 2
	tClosed := time.Date(2026, 10, 10, 9, 0, 0, 0, time.UTC)
	tradeCmd := service.IngestTradeCommand{
		TenantID:              tenantID,
		TenantUserID:          f2ID,
		TradingAccountID:      uuid.New(),
		ExternalTransactionID: "trade-before-link",
		Symbol:                "XAUUSD",
		Lots:                  decimal.NewFromInt(10),
		CloseTime:             tClosed,
		RebateAmount:          decimal.NewFromInt(100),
		RebateCurrency:        "USD",
	}

	_, commSlices, err := affiliateSvc.ProcessTrade(ctx, tradeCmd)
	require.NoError(t, err)
	require.Len(t, commSlices, 1, "Only F0 should receive commission when trade closed before linked")
	assert.Equal(t, f0ID, commSlices[0].BeneficiaryTenantUserID)
	assert.True(t, commSlices[0].CommissionAmount.Equal(decimal.NewFromInt(100)), "F0 gets 100% of rebate")
}
