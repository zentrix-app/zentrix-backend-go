package service

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
)

type fakeAdmins struct {
	repository.AdminRepository // only FindByID is used
	active                     map[uuid.UUID]*entity.Admin
}

func (f *fakeAdmins) FindByID(_ context.Context, id uuid.UUID) (*entity.Admin, error) {
	if a, ok := f.active[id]; ok {
		return a, nil
	}
	return nil, repository.ErrAdminNotFound
}

type refreshFixture struct {
	svc        *authService
	keys       *jwttest.Pair
	store      *fakeStore
	tenant     *entity.Tenant
	user       *entity.User
	membership *entity.TenantUser
	admin      *entity.Admin
}

func newRefreshFixture(t *testing.T) *refreshFixture {
	t.Helper()
	keys := jwttest.NewPair(t)
	store := newFakeStore()
	tenant := &entity.Tenant{ID: exness, Code: "exness", Status: entity.TenantStatusActive}
	store.tenants[tenant.ID] = tenant
	user := store.addUser("lan@gmail.com", entity.UserStatusActive)
	membership := store.addMembership(exness, "exn-lan", user.ID)
	admin := &entity.Admin{ID: uuid.New(), Role: entity.AdminRoleOperator, Status: entity.AdminStatusActive}

	svc := newTestService(store)
	svc.jwtManager = keys.Signer
	svc.adminRepo = &fakeAdmins{active: map[uuid.UUID]*entity.Admin{admin.ID: admin}}
	return &refreshFixture{svc, keys, store, tenant, user, membership, admin}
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
	refresh := f.userRefresh(t) // issued while still an unlinked F2
	f.membership.Role = entity.RoleF1    // then linked under an F0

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
			other := f.store.addUser("mai@gmail.com", entity.UserStatusActive)
			tok, _ := f.keys.Signer.GenerateRefreshToken(security.UserTokenClaims{
				UserID: uint(other.ID), TenantID: f.tenant.ID, TenantUserID: f.membership.ID,
			})
			return tok
		}, nil, ErrUnauthorized},
		{"locked user", (*refreshFixture).userRefresh, func(f *refreshFixture) { f.store.users[f.user.ID].Status = entity.UserStatusLocked }, ErrAccountLocked},
		{"suspended membership", (*refreshFixture).userRefresh, func(f *refreshFixture) { f.membership.Status = entity.TenantUserStatusSuspended }, ErrAccountLocked},
		{"suspended tenant", (*refreshFixture).userRefresh, func(f *refreshFixture) { f.tenant.Status = entity.TenantStatusSuspended }, ErrAccountLocked},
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
