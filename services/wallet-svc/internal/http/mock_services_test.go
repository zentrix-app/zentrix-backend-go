package http

import (
	"context"
	"io"
	"net/http/httptest"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	coremw "github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/testutil"
)

type mockWalletService struct {
	service.WalletAdminService // unset methods panic

	withdrawalTenant    uuid.UUID
	settleErr           error
	approved            int
	getWalletFn         func(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.WalletAccount, error)
	listWithdrawalsFn   func(ctx context.Context, tenantID, tenantUserID uuid.UUID, limit, offset int) ([]entity.Withdrawal, int64, error)
	requestWithdrawalFn func(ctx context.Context, cmd service.RequestWithdrawalCommand) (*entity.Withdrawal, error)
	confirmWithdrawalFn func(ctx context.Context, withdrawalID uuid.UUID, blockNumber int64, txHash string) (*entity.Withdrawal, error)
	failWithdrawalFn    func(ctx context.Context, withdrawalID uuid.UUID, reason string) (*entity.Withdrawal, error)
	lastAdminID         uuid.UUID
}

func (m *mockWalletService) WithdrawalLimits() service.WithdrawalLimits {
	return service.WithdrawalLimits{MinAmount: decimal.NewFromInt(10), MaxAmount: decimal.NewFromInt(200), ApprovalThreshold: decimal.NewFromInt(100), Fee: decimal.RequireFromString("0.2")}
}

func (m *mockWalletService) AutoApproveRemaining(context.Context, uuid.UUID, uuid.UUID) (*decimal.Decimal, error) {
	return nil, nil
}

func (m *mockWalletService) GetWithdrawal(_ context.Context, id uuid.UUID) (*entity.Withdrawal, error) {
	return &entity.Withdrawal{ID: id, TenantID: m.withdrawalTenant}, nil
}

func (m *mockWalletService) CancelWithdrawal(_ context.Context, id, _, _ uuid.UUID) (*entity.Withdrawal, error) {
	return &entity.Withdrawal{ID: id}, m.settleErr
}

func (m *mockWalletService) ApproveWithdrawal(_ context.Context, id, adminID uuid.UUID, _ bool) (*entity.Withdrawal, error) {
	m.approved++
	m.lastAdminID = adminID
	return &entity.Withdrawal{ID: id}, m.settleErr
}

func (m *mockWalletService) RejectWithdrawal(_ context.Context, id uuid.UUID, _ string, adminID uuid.UUID) (*entity.Withdrawal, error) {
	m.lastAdminID = adminID
	return &entity.Withdrawal{ID: id}, m.settleErr
}

func (m *mockWalletService) FreezeWallet(context.Context, uuid.UUID, uuid.UUID, string, uuid.UUID) (*entity.WalletAccount, error) {
	return &entity.WalletAccount{}, m.settleErr
}

func (m *mockWalletService) UnfreezeWallet(context.Context, uuid.UUID, uuid.UUID, string, uuid.UUID) (*entity.WalletAccount, error) {
	return &entity.WalletAccount{}, m.settleErr
}

func (m *mockWalletService) AdjustWallet(context.Context, service.AdjustWalletCommand) (*entity.WalletAdjustment, *entity.WalletAccount, error) {
	return &entity.WalletAdjustment{}, &entity.WalletAccount{}, m.settleErr
}

func (m *mockWalletService) ListLedger(context.Context, uuid.UUID, uuid.UUID, int, int) ([]entity.LedgerEntry, int64, error) {
	return []entity.LedgerEntry{}, 0, nil
}

func (m *mockWalletService) GetWallet(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.WalletAccount, error) {
	if m.getWalletFn != nil {
		return m.getWalletFn(ctx, tenantID, tenantUserID)
	}
	return &entity.WalletAccount{ID: uuid.New(), TenantID: tenantID, TenantUserID: tenantUserID}, nil
}

func (m *mockWalletService) ListWithdrawals(ctx context.Context, tenantID, tenantUserID uuid.UUID, limit, offset int) ([]entity.Withdrawal, int64, error) {
	if m.listWithdrawalsFn != nil {
		return m.listWithdrawalsFn(ctx, tenantID, tenantUserID, limit, offset)
	}
	return []entity.Withdrawal{}, 0, nil
}

func (m *mockWalletService) RequestWithdrawal(ctx context.Context, cmd service.RequestWithdrawalCommand) (*entity.Withdrawal, error) {
	if m.requestWithdrawalFn != nil {
		return m.requestWithdrawalFn(ctx, cmd)
	}
	return &entity.Withdrawal{ID: uuid.New(), TenantID: cmd.TenantID, TenantUserID: cmd.TenantUserID}, nil
}

func (m *mockWalletService) ConfirmWithdrawal(ctx context.Context, withdrawalID uuid.UUID, blockNumber int64, txHash string) (*entity.Withdrawal, error) {
	if m.confirmWithdrawalFn != nil {
		return m.confirmWithdrawalFn(ctx, withdrawalID, blockNumber, txHash)
	}
	return &entity.Withdrawal{ID: withdrawalID, Status: "CONFIRMED"}, nil
}

func (m *mockWalletService) FailWithdrawal(ctx context.Context, withdrawalID uuid.UUID, reason string) (*entity.Withdrawal, error) {
	if m.failWithdrawalFn != nil {
		return m.failWithdrawalFn(ctx, withdrawalID, reason)
	}
	return &entity.Withdrawal{ID: withdrawalID, Status: "FAILED", FailureReason: &reason}, nil
}

func (m *mockWalletService) MarkWithdrawalNeedsReview(context.Context, uuid.UUID, string) error {
	return nil
}

func (m *mockWalletService) BroadcastWithdrawal(ctx context.Context, withdrawalID uuid.UUID, txHash *string) error {
	return nil
}

func (m *mockWalletService) AdminConfirmWithdrawal(ctx context.Context, withdrawalID uuid.UUID, blockNumber int64, txHash string, adminID uuid.UUID, _ bool) (*entity.Withdrawal, error) {
	m.lastAdminID = adminID
	return m.ConfirmWithdrawal(ctx, withdrawalID, blockNumber, txHash)
}

func (m *mockWalletService) AdminFailWithdrawal(ctx context.Context, withdrawalID uuid.UUID, reason string, adminID uuid.UUID, _ bool) (*entity.Withdrawal, error) {
	m.lastAdminID = adminID
	return m.FailWithdrawal(ctx, withdrawalID, reason)
}

type mockPayoutWalletService struct {
	service.PayoutWalletService // unset methods panic

	registerWalletFn  func(ctx context.Context, tenantID, tenantUserID uuid.UUID, walletAddress string) (*entity.UserWallet, string, error)
	verifyWalletOtpFn func(ctx context.Context, tenantID, tenantUserID, userWalletID uuid.UUID, otpCode string) (*entity.UserWallet, error)
	listWalletsFn     func(ctx context.Context, tenantID, tenantUserID uuid.UUID) ([]*entity.UserWallet, error)
}

func (m *mockPayoutWalletService) RegisterWallet(ctx context.Context, tenantID, tenantUserID uuid.UUID, walletAddress string) (*entity.UserWallet, string, error) {
	if m.registerWalletFn != nil {
		return m.registerWalletFn(ctx, tenantID, tenantUserID, walletAddress)
	}
	return &entity.UserWallet{ID: uuid.New(), TenantID: tenantID, TenantUserID: tenantUserID, WalletAddress: walletAddress}, "123456", nil
}

func (m *mockPayoutWalletService) VerifyWalletOtp(ctx context.Context, tenantID, tenantUserID, userWalletID uuid.UUID, otpCode string) (*entity.UserWallet, error) {
	if m.verifyWalletOtpFn != nil {
		return m.verifyWalletOtpFn(ctx, tenantID, tenantUserID, userWalletID, otpCode)
	}
	return &entity.UserWallet{ID: userWalletID, TenantID: tenantID, TenantUserID: tenantUserID, Status: "ACTIVE"}, nil
}

func (m *mockPayoutWalletService) ListWallets(ctx context.Context, tenantID, tenantUserID uuid.UUID) ([]*entity.UserWallet, error) {
	if m.listWalletsFn != nil {
		return m.listWalletsFn(ctx, tenantID, tenantUserID)
	}
	return []*entity.UserWallet{}, nil
}

type mockAffiliateService struct {
	processTradeFn    func(ctx context.Context, cmd service.IngestTradeCommand) (*entity.Transaction, []*entity.CommissionTransaction, error)
	processClawbackFn func(ctx context.Context, cmd service.IngestClawbackCommand) (*entity.Transaction, []*entity.CommissionTransaction, error)
}

func (m *mockAffiliateService) ProcessTrade(ctx context.Context, cmd service.IngestTradeCommand) (*entity.Transaction, []*entity.CommissionTransaction, error) {
	if m.processTradeFn != nil {
		return m.processTradeFn(ctx, cmd)
	}
	return &entity.Transaction{ID: uuid.New(), ExternalTransactionID: cmd.ExternalTransactionID}, nil, nil
}

func (m *mockAffiliateService) ProcessClawback(ctx context.Context, cmd service.IngestClawbackCommand) (*entity.Transaction, []*entity.CommissionTransaction, error) {
	if m.processClawbackFn != nil {
		return m.processClawbackFn(ctx, cmd)
	}
	return &entity.Transaction{ID: uuid.New(), ExternalTransactionID: cmd.ExternalTransactionID}, nil, nil
}

type mockAgreementService struct {
	setR1Fn                func(ctx context.Context, tenantID uuid.UUID, f0TenantUserID, f1TenantUserID uuid.UUID, rate decimal.Decimal) (*entity.CommissionAgreement, error)
	setR2Fn                func(ctx context.Context, tenantID uuid.UUID, f1TenantUserID uuid.UUID, rate decimal.Decimal) (*entity.CommissionAgreement, error)
	getCurrentR1Fn         func(ctx context.Context, tenantID, f0TenantUserID, f1TenantUserID uuid.UUID) (*entity.CommissionAgreement, error)
	getCurrentR2Fn         func(ctx context.Context, tenantID, f1TenantUserID uuid.UUID) (*entity.CommissionAgreement, error)
	listAgreementHistoryFn func(ctx context.Context, tenantID, parentTenantUserID uuid.UUID, limit, offset int) ([]*entity.CommissionAgreement, error)
}

func (m *mockAgreementService) SetR1(ctx context.Context, tenantID uuid.UUID, f0TenantUserID, f1TenantUserID uuid.UUID, rate decimal.Decimal) (*entity.CommissionAgreement, error) {
	if m.setR1Fn != nil {
		return m.setR1Fn(ctx, tenantID, f0TenantUserID, f1TenantUserID, rate)
	}
	return &entity.CommissionAgreement{ID: uuid.New(), Rate: rate}, nil
}

func (m *mockAgreementService) SetR2(ctx context.Context, tenantID uuid.UUID, f1TenantUserID uuid.UUID, rate decimal.Decimal) (*entity.CommissionAgreement, error) {
	if m.setR2Fn != nil {
		return m.setR2Fn(ctx, tenantID, f1TenantUserID, rate)
	}
	return &entity.CommissionAgreement{ID: uuid.New(), Rate: rate}, nil
}

func (m *mockAgreementService) GetCurrentR1(ctx context.Context, tenantID, f0TenantUserID, f1TenantUserID uuid.UUID) (*entity.CommissionAgreement, error) {
	if m.getCurrentR1Fn != nil {
		return m.getCurrentR1Fn(ctx, tenantID, f0TenantUserID, f1TenantUserID)
	}
	return &entity.CommissionAgreement{ID: uuid.New(), Rate: decimal.NewFromFloat(0.5)}, nil
}

func (m *mockAgreementService) GetCurrentR2(ctx context.Context, tenantID, f1TenantUserID uuid.UUID) (*entity.CommissionAgreement, error) {
	if m.getCurrentR2Fn != nil {
		return m.getCurrentR2Fn(ctx, tenantID, f1TenantUserID)
	}
	return &entity.CommissionAgreement{ID: uuid.New(), Rate: decimal.NewFromFloat(0.2)}, nil
}

func (m *mockAgreementService) ListAgreementHistory(ctx context.Context, tenantID, parentTenantUserID uuid.UUID, limit, offset int) ([]*entity.CommissionAgreement, error) {
	if m.listAgreementHistoryFn != nil {
		return m.listAgreementHistoryFn(ctx, tenantID, parentTenantUserID, limit, offset)
	}
	return []*entity.CommissionAgreement{}, nil
}

type mockTreeService struct {
	service.TreeAdminService // unset methods panic

	createF0Fn       func(ctx context.Context, tenantID uuid.UUID, userID uint64, externalUUID string, referralCode string) (*entity.TenantUser, error)
	linkReferralFn   func(ctx context.Context, tenantID uuid.UUID, tenantUserID uuid.UUID, referralCode string) (*entity.TenantUser, error)
	getDownlineFn    func(ctx context.Context, tenantID uuid.UUID, viewerTenantUserID uuid.UUID) (*entity.TenantUser, []*entity.TenantUser, error)
	getUnlinkedFn    func(ctx context.Context, tenantID uuid.UUID) ([]*entity.TenantUser, error)
	registerTraderFn func(ctx context.Context, tenantID uuid.UUID, userID uint64, externalUUID string) (*entity.TenantUser, error)
	getMembershipFn  func(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.TenantUser, error)
}

func (m *mockTreeService) GetMembership(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.TenantUser, error) {
	if m.getMembershipFn != nil {
		return m.getMembershipFn(ctx, tenantID, tenantUserID)
	}
	return &entity.TenantUser{ID: tenantUserID, TenantID: tenantID, Role: entity.RoleF2}, nil
}

func (m *mockTreeService) CreateF0(ctx context.Context, tenantID uuid.UUID, userID uint64, externalUUID string, referralCode string, _ bool) (*entity.TenantUser, error) {
	if m.createF0Fn != nil {
		return m.createF0Fn(ctx, tenantID, userID, externalUUID, referralCode)
	}
	return &entity.TenantUser{ID: uuid.New(), TenantID: tenantID, UserID: userID, ReferralCode: &referralCode, Role: entity.RoleF0}, nil
}

func (m *mockTreeService) LinkReferral(ctx context.Context, tenantID uuid.UUID, tenantUserID uuid.UUID, referralCode string) (*entity.TenantUser, error) {
	if m.linkReferralFn != nil {
		return m.linkReferralFn(ctx, tenantID, tenantUserID, referralCode)
	}
	return &entity.TenantUser{ID: tenantUserID, TenantID: tenantID}, nil
}

func (m *mockTreeService) GetDownline(ctx context.Context, tenantID uuid.UUID, viewerTenantUserID uuid.UUID) (*entity.TenantUser, []*entity.TenantUser, error) {
	if m.getDownlineFn != nil {
		return m.getDownlineFn(ctx, tenantID, viewerTenantUserID)
	}
	return &entity.TenantUser{ID: viewerTenantUserID, TenantID: tenantID}, []*entity.TenantUser{}, nil
}

func (m *mockTreeService) GetUnlinked(ctx context.Context, f0 *entity.TenantUser) ([]*entity.TenantUser, error) {
	if m.getUnlinkedFn != nil {
		return m.getUnlinkedFn(ctx, f0.TenantID)
	}
	return []*entity.TenantUser{}, nil
}

func (m *mockTreeService) RegisterTrader(ctx context.Context, tenantID uuid.UUID, userID uint64, externalUUID string, _ bool) (*entity.TenantUser, error) {
	if m.registerTraderFn != nil {
		return m.registerTraderFn(ctx, tenantID, userID, externalUUID)
	}
	return &entity.TenantUser{ID: uuid.New(), TenantID: tenantID, UserID: userID, Role: entity.RoleF2}, nil
}

func newTestLogger() logger.Logger {
	return logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{Level: "error", Stdout: false}))
}

func newTestContext(method, path string, body io.Reader) (echo.Context, *httptest.ResponseRecorder) {
	e := echo.New()
	req := httptest.NewRequest(method, path, body)
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	return c, rec
}

// newAdminContext is newTestContext called by a super admin.
func newAdminContext(method, path string, body io.Reader) (echo.Context, *httptest.ResponseRecorder) {
	c, rec := newTestContext(method, path, body)
	asAdmin(c, uuid.New())
	return c, rec
}

// asAdmin sets a super admin caller whose actions can be audited.
func asAdmin(c echo.Context, adminID uuid.UUID) {
	asScopedAdmin(c, &adminaccess.Access{AdminID: adminID, Role: adminaccess.RoleSuperAdmin})
}

func asScopedAdmin(c echo.Context, access *adminaccess.Access) {
	c.Set(coremw.LocalsCaller, &security.CallerClaims{IsAdmin: true, AdminID: access.AdminID.String()})
	adminaccess.Set(c, access)
	c.Set(localsAdminGuard, testGuard(access, nil))
}

// testGuard gives admin callers a fixed access and, when audits is set, collects audit entries.
func testGuard(access *adminaccess.Access, audits *[]adminaccess.Entry) AdminGuard {
	return AdminGuard{
		Access: func(next echo.HandlerFunc) echo.HandlerFunc {
			return func(c echo.Context) error {
				if caller, _ := c.Get(coremw.LocalsCaller).(*security.CallerClaims); caller != nil && caller.IsAdmin {
					// jwttest admin tokens carry a non-UUID id.
					caller.AdminID = access.AdminID.String()
					adminaccess.Set(c, access)
				}
				return next(c)
			}
		},
		Tx: &testutil.MockTransactionManager{},
		Audit: func(_ context.Context, e adminaccess.Entry) error {
			if audits != nil {
				*audits = append(*audits, e)
			}
			return nil
		},
	}
}

func superAdminGuard() AdminGuard {
	return testGuard(&adminaccess.Access{AdminID: uuid.New(), Role: adminaccess.RoleSuperAdmin}, nil)
}

// asMember sets a non-admin caller whose token names the given membership.
func asMember(c echo.Context, tenantID, tenantUserID string) {
	c.Set(coremw.LocalsCaller, &security.CallerClaims{
		UserID: 1, TenantID: uuid.MustParse(tenantID), TenantUserID: uuid.MustParse(tenantUserID),
	})
}
