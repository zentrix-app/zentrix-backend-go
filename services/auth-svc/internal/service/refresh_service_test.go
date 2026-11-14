package service

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/testutil"
	"go.uber.org/zap"
)

type refreshFixture struct {
	svc            *authService
	keys           *jwttest.Pair
	userRepo       *testutil.MockUserRepository
	adminRepo      *testutil.MockAdminRepository
	tenantRepo     *testutil.MockTenantRepository
	tenantUserRepo *testutil.MockTenantUserRepository
	tenant         *entity.Tenant
	user           *entity.User
	membership     *entity.TenantUser
	admin          *entity.Admin
}

func newRefreshFixture(t *testing.T) *refreshFixture {
	t.Helper()
	keys := jwttest.NewPair(t)
	tenant := &entity.Tenant{ID: exness, Code: "exness", Status: entity.TenantStatusActive}
	tenantRepo := testutil.NewMockTenantRepository(tenant)
	user := &entity.User{ID: 1, Email: "lan@gmail.com", Status: entity.UserStatusActive}
	userRepo := testutil.NewMockUserRepository(user)
	membership := &entity.TenantUser{
		ID:               uuid.New(),
		TenantID:         exness,
		ExternalUserUUID: "exn-lan",
		UserID:           user.ID,
		Role:             entity.RoleF2,
		Status:           entity.TenantUserStatusActive,
	}
	tenantUserRepo := testutil.NewMockTenantUserRepository(membership)
	tenantUserRepo.UserRepo = userRepo
	admin := &entity.Admin{ID: uuid.New(), Role: entity.AdminRoleOperator, Status: entity.AdminStatusActive}
	adminRepo := testutil.NewMockAdminRepository(admin)

	svc := &authService{
		userRepo:       userRepo,
		adminRepo:      adminRepo,
		tenantRepo:     tenantRepo,
		tenantUserRepo: tenantUserRepo,
		jwtManager:     keys.Signer,
		logger:         logger.NewZapLogger(zap.NewNop()),
	}
	return &refreshFixture{
		svc:            svc,
		keys:           keys,
		userRepo:       userRepo,
		adminRepo:      adminRepo,
		tenantRepo:     tenantRepo,
		tenantUserRepo: tenantUserRepo,
		tenant:         tenant,
		user:           user,
		membership:     membership,
		admin:          admin,
	}
}

func (f *refreshFixture) userRefresh(t *testing.T) string {
	t.Helper()
	tok, err := f.keys.Signer.GenerateRefreshToken(security.UserTokenClaims{
		UserID: uint(f.user.ID), TenantID: f.tenant.ID, TenantUserID: f.membership.ID, Role: entity.RoleF2,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestRefreshUserPicksUpNewRole(t *testing.T) {
	f := newRefreshFixture(t)
	refresh := f.userRefresh(t)       // issued while still an unlinked F2
	f.membership.Role = entity.RoleF1 // then linked under an F0
	_ = f.tenantUserRepo.Update(context.Background(), f.membership)

	res, err := f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: refresh})
	if err != nil {
		t.Fatal(err)
	}
	caller, err := f.keys.Verifier.ExtractCaller(res.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if caller.TenantRole != "F1" || caller.TenantUserID != f.membership.ID || caller.UserID != uint(f.user.ID) {
		t.Fatalf("refreshed caller = %+v", caller)
	}
	if _, err := f.keys.Verifier.ExtractRefreshUser(res.RefreshToken); err != nil {
		t.Fatalf("new refresh token invalid: %v", err)
	}
}

func TestRefreshAdmin(t *testing.T) {
	f := newRefreshFixture(t)
	refresh, _ := f.keys.Signer.GenerateAdminRefreshToken(f.admin.ID.String(), entity.AdminRoleOperator)
	f.admin.Role = entity.AdminRoleSuperAdmin
	_ = f.adminRepo.Update(context.Background(), f.admin)

	res, err := f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: refresh})
	if err != nil {
		t.Fatal(err)
	}
	caller, _ := f.keys.Verifier.ExtractCaller(res.AccessToken)
	if !caller.IsAdmin || caller.AdminRole != entity.AdminRoleSuperAdmin {
		t.Fatalf("refreshed admin = %+v", caller)
	}
}

func TestRefreshRejections(t *testing.T) {
	cases := []struct {
		name  string
		token func(f *refreshFixture, t *testing.T) string
		setup func(f *refreshFixture)
		want  error
	}{
		{"garbage", func(*refreshFixture, *testing.T) string { return "garbage" }, nil, ErrUnauthorized},
		{"access token instead of refresh", func(f *refreshFixture, t *testing.T) string {
			tok, _ := f.keys.Signer.GenerateAccessToken(security.UserTokenClaims{
				UserID: uint(f.user.ID), TenantID: f.tenant.ID, TenantUserID: f.membership.ID,
			})
			return tok
		}, nil, ErrUnauthorized},
		{"signed by another key", func(_ *refreshFixture, t *testing.T) string {
			other := jwttest.NewPair(t)
			tok, _ := other.Signer.GenerateRefreshToken(security.UserTokenClaims{UserID: 1, TenantID: exness, TenantUserID: uuid.New()})
			return tok
		}, nil, ErrUnauthorized},
		{"membership of another user", func(f *refreshFixture, t *testing.T) string {
			other := &entity.User{ID: 2, Email: "mai@gmail.com", Status: entity.UserStatusActive}
			_ = f.userRepo.Create(context.Background(), other)
			tok, _ := f.keys.Signer.GenerateRefreshToken(security.UserTokenClaims{
				UserID: uint(other.ID), TenantID: f.tenant.ID, TenantUserID: f.membership.ID,
			})
			return tok
		}, nil, ErrUnauthorized},
		{"locked user", (*refreshFixture).userRefresh, func(f *refreshFixture) {
			f.user.Status = entity.UserStatusLocked
			_ = f.userRepo.Update(context.Background(), f.user)
		}, ErrAccountLocked},
		{"suspended membership", (*refreshFixture).userRefresh, func(f *refreshFixture) {
			f.membership.Status = entity.TenantUserStatusSuspended
			_ = f.tenantUserRepo.Update(context.Background(), f.membership)
		}, ErrAccountLocked},
		{"suspended tenant", (*refreshFixture).userRefresh, func(f *refreshFixture) {
			f.tenant.Status = entity.TenantStatusSuspended
			_ = f.tenantRepo.Update(context.Background(), f.tenant)
		}, ErrAccountLocked},
		{"disabled admin", func(f *refreshFixture, t *testing.T) string {
			tok, _ := f.keys.Signer.GenerateAdminRefreshToken(uuid.New().String(), entity.AdminRoleOperator)
			return tok
		}, nil, ErrUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newRefreshFixture(t)
			token := tc.token(f, t)
			if tc.setup != nil {
				tc.setup(f)
			}
			_, err := f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: token})
			wantErr(t, err, tc.want)
		})
	}
}

func TestRefreshToken_RevocationAndRotation(t *testing.T) {
	f := newRefreshFixture(t)
	token := f.userRefresh(t)

	// 1. First refresh succeeds and issues a new pair
	res1, err := f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: token})
	if err != nil {
		t.Fatalf("first refresh failed: %v", err)
	}
	if res1.AccessToken == "" || res1.RefreshToken == "" {
		t.Fatal("expected non-empty token pair")
	}

	// 2. Second refresh with the SAME token MUST FAIL (Token Rotation / Revocation check)
	_, err = f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: token})
	wantErr(t, err, ErrUnauthorized)

	// 3. Refresh with the newly issued token succeeds
	res2, err := f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: res1.RefreshToken})
	if err != nil {
		t.Fatalf("refresh with rotated token failed: %v", err)
	}
	if res2.RefreshToken == "" || res2.RefreshToken == res1.RefreshToken {
		t.Fatal("expected new refresh token after rotation")
	}

	// 4. Old rotated token is also now revoked
	_, err = f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: res1.RefreshToken})
	wantErr(t, err, ErrUnauthorized)
}

func TestAuthService_Logout(t *testing.T) {
	f := newRefreshFixture(t)
	token := f.userRefresh(t)

	// Logout invalidates the token
	err := f.svc.Logout(context.Background(), &dto.LogoutRequest{RefreshToken: token})
	if err != nil {
		t.Fatalf("logout failed: %v", err)
	}

	// Attempting to refresh with logged-out token fails
	_, err = f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: token})
	wantErr(t, err, ErrUnauthorized)

	// Logout with empty token returns ErrBadRequest
	err = f.svc.Logout(context.Background(), &dto.LogoutRequest{RefreshToken: ""})
	wantErr(t, err, ErrBadRequest)
}
