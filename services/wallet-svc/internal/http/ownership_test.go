package http

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	coremw "github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/testutil"
)

// bodyRoute is a handler whose body names the acting tenant user in ownerField.
type bodyRoute struct {
	name       string
	ownerField string
	extra      string
	call       func(h Handlers, c echo.Context) error
}

func bodyRoutes() []bodyRoute {
	return []bodyRoute{
		{"SetR1", "f0_tenant_user_id", `,"f1_tenant_user_id":"` + uuid.NewString() + `","rate":"0.5"`, func(h Handlers, c echo.Context) error { return h.AgreementHandler.SetR1(c) }},
		{"SetR2", "f1_tenant_user_id", `,"rate":"0.5"`, func(h Handlers, c echo.Context) error { return h.AgreementHandler.SetR2(c) }},
		{"RegisterPayoutWallet", "tenant_user_id", `,"wallet_address":"0x1111111111111111111111111111111111111111"`, func(h Handlers, c echo.Context) error { return h.WalletHandler.RegisterPayoutWallet(c) }},
		{"VerifyPayoutWalletOtp", "tenant_user_id", `,"user_wallet_id":"` + uuid.NewString() + `","otp_code":"123456"`, func(h Handlers, c echo.Context) error { return h.WalletHandler.VerifyPayoutWalletOtp(c) }},
		{"RequestWithdrawal", "tenant_user_id", `,"user_wallet_id":"` + uuid.NewString() + `","amount":"20","idempotency_key":"k1"`, func(h Handlers, c echo.Context) error { return h.WithdrawalHandler.RequestWithdrawal(c) }},
		{"LinkReferral", "tenant_user_id", `,"referral_code":"REF1"`, func(h Handlers, c echo.Context) error { return h.TreeHandler.LinkReferral(c) }},
	}
}

// spyHandlers builds handlers whose services record the tenant user they were asked to act for.
func spyHandlers(acted *uuid.UUID) Handlers {
	log := newTestLogger()
	return Handlers{
		AgreementHandler: NewAgreementHandler(log, &mockAgreementService{
			setR1Fn: func(_ context.Context, _ uuid.UUID, f0, _ uuid.UUID, _ decimal.Decimal) (*entity.CommissionAgreement, error) {
				*acted = f0
				return &entity.CommissionAgreement{}, nil
			},
			setR2Fn: func(_ context.Context, _ uuid.UUID, f1 uuid.UUID, _ decimal.Decimal) (*entity.CommissionAgreement, error) {
				*acted = f1
				return &entity.CommissionAgreement{}, nil
			},
		}),
		WalletHandler: NewWalletHandler(log, &mockWalletService{}, &mockPayoutWalletService{
			registerWalletFn: func(_ context.Context, _, tu uuid.UUID, _ string) (*entity.UserWallet, string, error) {
				*acted = tu
				return &entity.UserWallet{}, "", nil
			},
			verifyWalletOtpFn: func(_ context.Context, _, tu, _ uuid.UUID, _ string) (*entity.UserWallet, error) {
				*acted = tu
				return &entity.UserWallet{}, nil
			},
		}),
		WithdrawalHandler: NewWithdrawalHandler(log, &mockWalletService{
			requestWithdrawalFn: func(_ context.Context, cmd service.RequestWithdrawalCommand) (*entity.Withdrawal, error) {
				*acted = cmd.TenantUserID
				return &entity.Withdrawal{}, nil
			},
		}),
		TreeHandler: NewTreeHandler(log, &mockTreeService{
			linkReferralFn: func(_ context.Context, _ uuid.UUID, tu uuid.UUID, _ string) (*entity.TenantUser, error) {
				*acted = tu
				return &entity.TenantUser{}, nil
			},
		}),
	}
}

func TestBodyHandlers_RecheckBoundIDsAgainstToken(t *testing.T) {
	tenantID, ownID, victimID := uuid.New(), uuid.New(), uuid.New()
	member := &security.CallerClaims{UserID: 1, TenantID: tenantID, TenantUserID: ownID}
	admin := &security.CallerClaims{IsAdmin: true, AdminID: uuid.NewString()}

	cases := []struct {
		name      string
		caller    *security.CallerClaims
		tenant    uuid.UUID
		owner     uuid.UUID
		wantCode  int
		wantActed uuid.UUID
	}{
		{"member acting for self", member, tenantID, ownID, 0, ownID},
		{"member naming another tenant user", member, tenantID, victimID, http.StatusForbidden, uuid.Nil},
		{"member naming another tenant", member, uuid.New(), ownID, http.StatusForbidden, uuid.Nil},
		{"no caller", nil, tenantID, ownID, http.StatusUnauthorized, uuid.Nil},
		{"admin acting for anyone", admin, tenantID, victimID, 0, victimID},
	}

	for _, r := range bodyRoutes() {
		for _, tc := range cases {
			t.Run(r.name+"/"+tc.name, func(t *testing.T) {
				var acted uuid.UUID
				h := spyHandlers(&acted)
				body := `{"tenant_id":"` + tc.tenant.String() + `","` + r.ownerField + `":"` + tc.owner.String() + `"` + r.extra + `}`
				c, rec := newTestContext(http.MethodPost, "/", bytes.NewBufferString(body))
				if tc.caller == admin {
					asAdmin(c, uuid.New())
				} else if tc.caller != nil {
					c.Set(coremw.LocalsCaller, tc.caller)
				}
				if err := r.call(h, c); err != nil {
					t.Fatal(err)
				}
				if tc.wantCode != 0 && rec.Code != tc.wantCode {
					t.Fatalf("expected %d, got %d: %s", tc.wantCode, rec.Code, rec.Body.String())
				}
				if tc.wantCode == 0 && rec.Code >= 300 {
					t.Fatalf("expected success, got %d: %s", rec.Code, rec.Body.String())
				}
				if acted != tc.wantActed {
					t.Fatalf("service acted for %s, want %s", acted, tc.wantActed)
				}
			})
		}
	}
}

// Full stack: a member puts their own id in the lowercase key and the victim in a case variant.
func TestRoutes_BodyOwnershipRejectsCaseVariantKeys(t *testing.T) {
	keys := newRouteKeys(t)
	tenantID, ownID, victimID := uuid.New(), uuid.New(), uuid.New()
	var acted uuid.UUID
	e := newRouterWith(t, keys, spyHandlers(&acted), &entity.TenantUser{ID: ownID, TenantID: tenantID, UserID: 1001, Role: entity.RoleF1})
	tok := keys.memberToken(t, 1001, tenantID, ownID)

	paths := map[string]string{
		"SetR1":                 "/api/v1/wallet/agreements/r1",
		"SetR2":                 "/api/v1/wallet/agreements/r2",
		"RegisterPayoutWallet":  "/api/v1/wallet/payout-wallets",
		"VerifyPayoutWalletOtp": "/api/v1/wallet/payout-wallets/verify-otp",
		"RequestWithdrawal":     "/api/v1/wallet/withdrawals/request",
		"LinkReferral":          "/api/v1/wallet/tree/link",
	}
	upper := map[string]string{"tenant_user_id": "TENANT_USER_ID", "f0_tenant_user_id": "F0_TENANT_USER_ID", "f1_tenant_user_id": "F1_Tenant_User_Id"}

	for _, r := range bodyRoutes() {
		t.Run(r.name, func(t *testing.T) {
			acted = uuid.Nil
			body := `{"tenant_id":"` + tenantID.String() + `","` + r.ownerField + `":"` + ownID.String() + `","` +
				upper[r.ownerField] + `":"` + victimID.String() + `"` + r.extra + `}`
			req := httptest.NewRequest(http.MethodPost, paths[r.name], bytes.NewBufferString(body))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			req.Header.Set("Authorization", "Bearer "+tok)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
			}
			if acted != uuid.Nil {
				t.Fatalf("service was called for %s", acted)
			}
		})
	}
}

type routeKeys struct{ *jwttest.Pair }

func newRouteKeys(t *testing.T) routeKeys { return routeKeys{jwttest.NewPair(t)} }

func (k routeKeys) memberToken(t *testing.T, userID uint, tenantID, tenantUserID uuid.UUID) string {
	t.Helper()
	tok, err := k.Signer.GenerateAccessToken(security.UserTokenClaims{UserID: userID, TenantID: tenantID, TenantUserID: tenantUserID, Role: "F1"})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// newRouterWith wires SetupRoutes with the given handlers and a repo that knows only member.
func newRouterWith(t *testing.T, keys routeKeys, h Handlers, member *entity.TenantUser) *echo.Echo {
	t.Helper()
	repo := &testutil.MockTenantUserRepository{FindByIDFn: func(_ context.Context, id uuid.UUID) (*entity.TenantUser, error) {
		if id == member.ID {
			return member, nil
		}
		return nil, errors.New("not found")
	}}
	if h.TradeHandler == nil {
		h.TradeHandler = NewTradeHandler(newTestLogger(), &mockAffiliateService{})
	}
	e := echo.New()
	SetupRoutes(e, h, nil, keys.Verifier, repo, superAdminGuard())
	return e
}
