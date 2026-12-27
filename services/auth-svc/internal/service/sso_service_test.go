package service

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/sso"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/testutil"
	"go.uber.org/zap"
)

func newTestService(
	userRepo repository.UserRepository,
	tenantRepo repository.TenantRepository,
	tenantUserRepo repository.TenantUserRepository,
) *authService {
	return &authService{
		userRepo:       userRepo,
		tenantRepo:     tenantRepo,
		tenantUserRepo: tenantUserRepo,
		logger:         logger.NewZapLogger(zap.NewNop()),
	}
}

var exness = uuid.MustParse("00000000-0000-0000-0000-00000000e001")

func wantErr(t *testing.T, err error, want error) {
	t.Helper()
	if err == nil || (!errors.Is(err, want) && err.Error() != want.Error()) {
		t.Fatalf("want %q, got %v", want.Error(), err)
	}
}

func TestResolveExistingMembershipUsesSubNotEmail(t *testing.T) {
	hung := &entity.User{ID: 1, Email: "hung@gmail.com", Status: entity.UserStatusActive}
	userRepo := testutil.NewMockUserRepository(hung)
	tu := &entity.TenantUser{
		ID:               uuid.New(),
		TenantID:         exness,
		ExternalUserUUID: "exn-8f3a21",
		UserID:           hung.ID,
		Role:             entity.RoleF2,
		Status:           entity.TenantUserStatusActive,
	}
	tenantUserRepo := testutil.NewMockTenantUserRepository(tu)
	tenantUserRepo.UserRepo = userRepo
	tenantRepo := testutil.NewMockTenantRepository()
	svc := newTestService(userRepo, tenantRepo, tenantUserRepo)

	// The broker now reports a different email: the account is still found by sub.
	user, membership, err := svc.resolveSSOUser(context.Background(), &entity.Tenant{ID: exness},
		&sso.Identity{Subject: "exn-8f3a21", Email: "new@gmail.com", EmailVerified: true, Name: "Hùng"}, loginRetries)
	if err != nil {
		t.Fatal(err)
	}
	if user.ID != hung.ID || membership.ID != tu.ID {
		t.Fatalf("resolved wrong account: user %d membership %s", user.ID, membership.ID)
	}
	savedUser, err := userRepo.FindByID(context.Background(), hung.ID)
	if err != nil {
		t.Fatal(err)
	}
	if savedUser.Email != "hung@gmail.com" {
		t.Fatal("email must not be overwritten from the broker")
	}
	if savedUser.Name != "" || savedUser.LastLoginAt == nil {
		t.Fatal("last login must be refreshed and the shared name left alone")
	}
	if saved, _ := tenantUserRepo.FindByID(context.Background(), tu.ID); saved.DisplayName != "Hùng" {
		t.Fatal("the provider's name belongs to its own membership")
	}
	if tenantUserRepo.CreateMembershipCount != 0 || userRepo.CreateCount != 0 {
		t.Fatal("must not create anything for a known identity")
	}
}

func TestResolveFirstLoginProvisionsUnlinkedF2(t *testing.T) {
	userRepo := testutil.NewMockUserRepository()
	tenantRepo := testutil.NewMockTenantRepository()
	tenantUserRepo := testutil.NewMockTenantUserRepository()
	tenantUserRepo.UserRepo = userRepo
	svc := newTestService(userRepo, tenantRepo, tenantUserRepo)

	user, membership, err := svc.resolveSSOUser(context.Background(), &entity.Tenant{ID: exness},
		&sso.Identity{Subject: "exn-new", Email: "lan@gmail.com", EmailVerified: true, Name: "Lan"}, loginRetries)
	if err != nil {
		t.Fatal(err)
	}
	if user.ID == 0 || user.Email != "lan@gmail.com" || !user.EmailVerified {
		t.Fatalf("user not provisioned: %+v", user)
	}
	if membership.Role != entity.RoleF2 || membership.ExternalUserUUID != "exn-new" || membership.TenantID != exness || membership.UserID != user.ID {
		t.Fatalf("membership not provisioned as unlinked F2: %+v", membership)
	}
	if membership.TreePath != membership.ID.String() {
		t.Fatal("tree path must start at the membership itself")
	}
}

func TestResolveLinksVerifiedEmailFromAnotherBroker(t *testing.T) {
	hung := &entity.User{ID: 1, Email: "hung@gmail.com", Status: entity.UserStatusActive}
	userRepo := testutil.NewMockUserRepository(hung)
	xmMembership := &entity.TenantUser{
		ID:               uuid.New(),
		TenantID:         uuid.New(), // known from XM
		ExternalUserUUID: "xm-123",
		UserID:           hung.ID,
		Role:             entity.RoleF2,
		Status:           entity.TenantUserStatusActive,
	}
	tenantUserRepo := testutil.NewMockTenantUserRepository(xmMembership)
	tenantUserRepo.UserRepo = userRepo
	tenantRepo := testutil.NewMockTenantRepository()
	svc := newTestService(userRepo, tenantRepo, tenantUserRepo)

	user, membership, err := svc.resolveSSOUser(context.Background(), &entity.Tenant{ID: exness},
		&sso.Identity{Subject: "exn-8f3a21", Email: "hung@gmail.com", EmailVerified: true}, loginRetries)
	if err != nil {
		t.Fatal(err)
	}
	if user.ID != hung.ID || membership.UserID != hung.ID || membership.TenantID != exness {
		t.Fatal("verified email must link to the existing user")
	}
}

func TestResolveRejectsUnverifiedEmailTakeover(t *testing.T) {
	victim := &entity.User{ID: 1, Email: "victim@gmail.com", Status: entity.UserStatusActive}
	userRepo := testutil.NewMockUserRepository(victim)
	xmMembership := &entity.TenantUser{
		ID:               uuid.New(),
		TenantID:         uuid.New(),
		ExternalUserUUID: "xm-victim",
		UserID:           victim.ID,
		Role:             entity.RoleF2,
		Status:           entity.TenantUserStatusActive,
	}
	tenantUserRepo := testutil.NewMockTenantUserRepository(xmMembership)
	tenantUserRepo.UserRepo = userRepo
	tenantRepo := testutil.NewMockTenantRepository()
	svc := newTestService(userRepo, tenantRepo, tenantUserRepo)

	_, _, err := svc.resolveSSOUser(context.Background(), &entity.Tenant{ID: exness},
		&sso.Identity{Subject: "exn-attacker", Email: "victim@gmail.com", EmailVerified: false}, loginRetries)
	wantErr(t, err, ErrSSOEmailNotVerified)
	if tenantUserRepo.CreateMembershipCount != 0 || userRepo.CreateCount != 0 {
		t.Fatal("must not link an unverified email to an existing user")
	}
}

func TestResolveRejections(t *testing.T) {
	t.Run("locked user via membership", func(t *testing.T) {
		u := &entity.User{ID: 1, Email: "a@gmail.com", Status: entity.UserStatusLocked}
		userRepo := testutil.NewMockUserRepository(u)
		tu := &entity.TenantUser{
			ID:               uuid.New(),
			TenantID:         exness,
			ExternalUserUUID: "sub-a",
			UserID:           u.ID,
			Role:             entity.RoleF2,
			Status:           entity.TenantUserStatusActive,
		}
		tenantUserRepo := testutil.NewMockTenantUserRepository(tu)
		svc := newTestService(userRepo, testutil.NewMockTenantRepository(), tenantUserRepo)
		_, _, err := svc.resolveSSOUser(context.Background(), &entity.Tenant{ID: exness}, &sso.Identity{Subject: "sub-a"}, loginRetries)
		wantErr(t, err, ErrAccountLocked)
	})
	t.Run("suspended membership", func(t *testing.T) {
		u := &entity.User{ID: 1, Email: "a@gmail.com", Status: entity.UserStatusActive}
		userRepo := testutil.NewMockUserRepository(u)
		tu := &entity.TenantUser{
			ID:               uuid.New(),
			TenantID:         exness,
			ExternalUserUUID: "sub-a",
			UserID:           u.ID,
			Role:             entity.RoleF2,
			Status:           entity.TenantUserStatusSuspended,
		}
		tenantUserRepo := testutil.NewMockTenantUserRepository(tu)
		svc := newTestService(userRepo, testutil.NewMockTenantRepository(), tenantUserRepo)
		_, _, err := svc.resolveSSOUser(context.Background(), &entity.Tenant{ID: exness}, &sso.Identity{Subject: "sub-a"}, loginRetries)
		wantErr(t, err, ErrAccountLocked)
	})
	t.Run("locked user via email", func(t *testing.T) {
		u := &entity.User{ID: 1, Email: "a@gmail.com", Status: entity.UserStatusLocked}
		userRepo := testutil.NewMockUserRepository(u)
		tenantUserRepo := testutil.NewMockTenantUserRepository()
		svc := newTestService(userRepo, testutil.NewMockTenantRepository(), tenantUserRepo)
		_, _, err := svc.resolveSSOUser(context.Background(), &entity.Tenant{ID: exness},
			&sso.Identity{Subject: "sub-a", Email: "a@gmail.com", EmailVerified: true}, loginRetries)
		wantErr(t, err, ErrAccountLocked)
	})
	t.Run("first login without email", func(t *testing.T) {
		svc := newTestService(testutil.NewMockUserRepository(), testutil.NewMockTenantRepository(), testutil.NewMockTenantUserRepository())
		_, _, err := svc.resolveSSOUser(context.Background(), &entity.Tenant{ID: exness}, &sso.Identity{Subject: "sub-a"}, loginRetries)
		wantErr(t, err, ErrSSOEmailRequired)
	})
}

func TestResolveConcurrentFirstLoginRetries(t *testing.T) {
	userRepo := testutil.NewMockUserRepository()
	tenantRepo := testutil.NewMockTenantRepository()
	tenantUserRepo := testutil.NewMockTenantUserRepository()
	tenantUserRepo.UserRepo = userRepo
	svc := newTestService(userRepo, tenantRepo, tenantUserRepo)

	// Another request inserts the same identity first; ours hits the unique index.
	onCreateCalled := false
	tenantUserRepo.CreateMembershipFn = func(ctx context.Context, u *entity.User, tu *entity.TenantUser) error {
		if !onCreateCalled {
			onCreateCalled = true
			winner := &entity.User{ID: 10, Email: "lan@gmail.com", Status: entity.UserStatusActive}
			_ = userRepo.Create(ctx, winner)
			_ = tenantUserRepo.Create(ctx, &entity.TenantUser{
				ID:               uuid.New(),
				TenantID:         exness,
				ExternalUserUUID: "exn-new",
				UserID:           winner.ID,
				Role:             entity.RoleF2,
				Status:           entity.TenantUserStatusActive,
			})
			return repository.ErrDuplicate
		}
		return nil
	}

	user, _, err := svc.resolveSSOUser(context.Background(), &entity.Tenant{ID: exness},
		&sso.Identity{Subject: "exn-new", Email: "lan@gmail.com", EmailVerified: true}, loginRetries)
	if err != nil {
		t.Fatal(err)
	}
	if user.Email != "lan@gmail.com" {
		t.Fatal("retry must return the row created by the concurrent login")
	}
}

func TestResolveSecondSubForSameUserInTenantConflicts(t *testing.T) {
	userRepo := testutil.NewMockUserRepository()
	tenantRepo := testutil.NewMockTenantRepository()
	tenantUserRepo := testutil.NewMockTenantUserRepository()
	tenantUserRepo.UserRepo = userRepo

	var creates int
	tenantUserRepo.CreateMembershipFn = func(ctx context.Context, u *entity.User, tu *entity.TenantUser) error {
		creates++
		return repository.ErrDuplicate
	}
	svc := newTestService(userRepo, tenantRepo, tenantUserRepo)

	_, _, err := svc.resolveSSOUser(context.Background(), &entity.Tenant{ID: exness},
		&sso.Identity{Subject: "exn-other", Email: "lan@gmail.com", EmailVerified: true}, loginRetries)
	wantErr(t, err, ErrSSOConflict)
	if creates != 1+loginRetries {
		t.Fatalf("must stop retrying, got %d attempts", creates)
	}
}
