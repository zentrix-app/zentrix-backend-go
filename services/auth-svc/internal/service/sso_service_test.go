package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	_const "github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/const"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/sso"
	"go.uber.org/zap"
)

// fakeStore implements both SSORepository and UserRepository in memory.
type fakeStore struct {
	tenants     map[uuid.UUID]*entity.Tenant
	users       map[uint64]*entity.User
	memberships []*entity.TenantUser
	nextID      uint64
	creates     int
	// onCreate, when set, runs instead of the normal insert (to simulate races).
	onCreate func(user *entity.User, tu *entity.TenantUser) error
}

func newFakeStore() *fakeStore {
	return &fakeStore{tenants: map[uuid.UUID]*entity.Tenant{}, users: map[uint64]*entity.User{}, nextID: 1}
}

func (f *fakeStore) addUser(email, status string) *entity.User {
	u := &entity.User{ID: f.nextID, Email: email, Status: status}
	f.users[u.ID] = u
	f.nextID++
	return u
}

func (f *fakeStore) addMembership(tenantID uuid.UUID, sub string, userID uint64) *entity.TenantUser {
	tu := &entity.TenantUser{ID: uuid.New(), TenantID: tenantID, ExternalUserUUID: sub, UserID: userID, Role: roleF2, Status: statusActive}
	f.memberships = append(f.memberships, tu)
	return tu
}

func (f *fakeStore) FindTenantByCode(context.Context, string) (*entity.Tenant, error) {
	return nil, repository.ErrTenantNotFound
}

func (f *fakeStore) FindTenantByID(_ context.Context, id uuid.UUID) (*entity.Tenant, error) {
	if t, ok := f.tenants[id]; ok {
		return t, nil
	}
	return nil, repository.ErrTenantNotFound
}

func (f *fakeStore) FindTenantUserByID(_ context.Context, id uuid.UUID) (*entity.TenantUser, error) {
	for _, tu := range f.memberships {
		if tu.ID == id {
			return tu, nil
		}
	}
	return nil, repository.ErrTenantUserNotFound
}

func (f *fakeStore) FindTenantUserByExternalUUID(_ context.Context, tenantID uuid.UUID, sub string) (*entity.TenantUser, error) {
	for _, tu := range f.memberships {
		if tu.TenantID == tenantID && tu.ExternalUserUUID == sub {
			return tu, nil
		}
	}
	return nil, repository.ErrTenantUserNotFound
}

func (f *fakeStore) FindUserByEmailAnyStatus(_ context.Context, email string) (*entity.User, error) {
	for _, u := range f.users {
		if strings.EqualFold(u.Email, email) {
			cp := *u
			return &cp, nil
		}
	}
	return nil, repository.ErrUserNotFound
}

func (f *fakeStore) FindUserByIDAnyStatus(_ context.Context, id uint64) (*entity.User, error) {
	if u, ok := f.users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, repository.ErrUserNotFound
}

func (f *fakeStore) CreateMembership(_ context.Context, user *entity.User, tu *entity.TenantUser) error {
	f.creates++
	if f.onCreate != nil {
		return f.onCreate(user, tu)
	}
	if user.ID == 0 {
		user.ID = f.nextID
		f.nextID++
		cp := *user
		f.users[user.ID] = &cp
	}
	tu.UserID = user.ID
	f.memberships = append(f.memberships, tu)
	return nil
}

func (f *fakeStore) FindByEmail(ctx context.Context, email string) (*entity.User, error) {
	return f.FindUserByEmailAnyStatus(ctx, email)
}
func (f *fakeStore) FindByID(ctx context.Context, id uint64) (*entity.User, error) {
	return f.FindUserByIDAnyStatus(ctx, id)
}
func (f *fakeStore) Create(context.Context, *entity.User) error { return errors.New("not used") }
func (f *fakeStore) Update(_ context.Context, user *entity.User) error {
	cp := *user
	f.users[user.ID] = &cp
	return nil
}

func newTestService(store *fakeStore) *authService {
	return &authService{
		userRepo: store,
		ssoRepo:  store,
		logger:   logger.NewZapLogger(zap.NewNop()),
	}
}

var exness = uuid.MustParse("00000000-0000-0000-0000-00000000e001")

func wantErr(t *testing.T, err error, code interface{ Message() string }) {
	t.Helper()
	if err == nil || err.Error() != code.Message() {
		t.Fatalf("want %q, got %v", code.Message(), err)
	}
}

func TestResolveExistingMembershipUsesSubNotEmail(t *testing.T) {
	store := newFakeStore()
	hung := store.addUser("hung@gmail.com", statusActive)
	tu := store.addMembership(exness, "exn-8f3a21", hung.ID)
	svc := newTestService(store)

	// The broker now reports a different email: the account is still found by sub.
	user, membership, err := svc.resolveSSOUser(context.Background(), exness,
		&sso.Identity{Subject: "exn-8f3a21", Email: "new@gmail.com", EmailVerified: true, Name: "Hùng"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if user.ID != hung.ID || membership.ID != tu.ID {
		t.Fatalf("resolved wrong account: user %d membership %s", user.ID, membership.ID)
	}
	if store.users[hung.ID].Email != "hung@gmail.com" {
		t.Fatal("email must not be overwritten from the broker")
	}
	if store.users[hung.ID].Name != "Hùng" || store.users[hung.ID].LastLoginAt == nil {
		t.Fatal("name and last login must be refreshed")
	}
	if store.creates != 0 {
		t.Fatal("must not create anything for a known identity")
	}
}

func TestResolveFirstLoginProvisionsUnlinkedF2(t *testing.T) {
	store := newFakeStore()
	svc := newTestService(store)

	user, membership, err := svc.resolveSSOUser(context.Background(), exness,
		&sso.Identity{Subject: "exn-new", Email: "lan@gmail.com", EmailVerified: true, Name: "Lan"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if user.ID == 0 || user.Email != "lan@gmail.com" || !user.EmailVerified {
		t.Fatalf("user not provisioned: %+v", user)
	}
	if membership.Role != roleF2 || membership.ExternalUserUUID != "exn-new" || membership.TenantID != exness || membership.UserID != user.ID {
		t.Fatalf("membership not provisioned as unlinked F2: %+v", membership)
	}
	if membership.TreePath != membership.ID.String() {
		t.Fatal("tree path must start at the membership itself")
	}
}

func TestResolveLinksVerifiedEmailFromAnotherBroker(t *testing.T) {
	store := newFakeStore()
	hung := store.addUser("hung@gmail.com", statusActive)
	store.addMembership(uuid.New(), "xm-123", hung.ID) // known from XM
	svc := newTestService(store)

	user, membership, err := svc.resolveSSOUser(context.Background(), exness,
		&sso.Identity{Subject: "exn-8f3a21", Email: "hung@gmail.com", EmailVerified: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	if user.ID != hung.ID || membership.UserID != hung.ID || membership.TenantID != exness {
		t.Fatal("verified email must link to the existing user")
	}
}

func TestResolveRejectsUnverifiedEmailTakeover(t *testing.T) {
	store := newFakeStore()
	victim := store.addUser("victim@gmail.com", statusActive)
	store.addMembership(uuid.New(), "xm-victim", victim.ID)
	svc := newTestService(store)

	_, _, err := svc.resolveSSOUser(context.Background(), exness,
		&sso.Identity{Subject: "exn-attacker", Email: "victim@gmail.com", EmailVerified: false}, true)
	wantErr(t, err, _const.CodeSSOEmailNotVerified)
	if store.creates != 0 {
		t.Fatal("must not link an unverified email to an existing user")
	}
}

func TestResolveRejections(t *testing.T) {
	t.Run("locked user via membership", func(t *testing.T) {
		store := newFakeStore()
		u := store.addUser("a@gmail.com", "LOCKED")
		store.addMembership(exness, "sub-a", u.ID)
		_, _, err := newTestService(store).resolveSSOUser(context.Background(), exness, &sso.Identity{Subject: "sub-a"}, true)
		wantErr(t, err, _const.CodeLockingAccount)
	})
	t.Run("suspended membership", func(t *testing.T) {
		store := newFakeStore()
		u := store.addUser("a@gmail.com", statusActive)
		store.addMembership(exness, "sub-a", u.ID).Status = "SUSPENDED"
		_, _, err := newTestService(store).resolveSSOUser(context.Background(), exness, &sso.Identity{Subject: "sub-a"}, true)
		wantErr(t, err, _const.CodeLockingAccount)
	})
	t.Run("locked user via email", func(t *testing.T) {
		store := newFakeStore()
		store.addUser("a@gmail.com", "LOCKED")
		_, _, err := newTestService(store).resolveSSOUser(context.Background(), exness,
			&sso.Identity{Subject: "sub-a", Email: "a@gmail.com", EmailVerified: true}, true)
		wantErr(t, err, _const.CodeLockingAccount)
	})
	t.Run("first login without email", func(t *testing.T) {
		_, _, err := newTestService(newFakeStore()).resolveSSOUser(context.Background(), exness, &sso.Identity{Subject: "sub-a"}, true)
		wantErr(t, err, _const.CodeSSOEmailRequired)
	})
}

func TestResolveConcurrentFirstLoginRetriesOnce(t *testing.T) {
	store := newFakeStore()
	svc := newTestService(store)
	// Another request inserts the same identity first; ours hits the unique index.
	store.onCreate = func(*entity.User, *entity.TenantUser) error {
		store.onCreate = nil
		winner := store.addUser("lan@gmail.com", statusActive)
		store.addMembership(exness, "exn-new", winner.ID)
		return repository.ErrDuplicate
	}

	user, _, err := svc.resolveSSOUser(context.Background(), exness,
		&sso.Identity{Subject: "exn-new", Email: "lan@gmail.com", EmailVerified: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	if user.Email != "lan@gmail.com" {
		t.Fatal("retry must return the row created by the concurrent login")
	}
}

func TestResolveSecondSubForSameUserInTenantConflicts(t *testing.T) {
	store := newFakeStore()
	svc := newTestService(store)
	store.onCreate = func(*entity.User, *entity.TenantUser) error { return repository.ErrDuplicate }

	_, _, err := svc.resolveSSOUser(context.Background(), exness,
		&sso.Identity{Subject: "exn-other", Email: "lan@gmail.com", EmailVerified: true}, true)
	wantErr(t, err, _const.CodeSSOConflict)
	if store.creates != 2 {
		t.Fatalf("must retry exactly once, got %d attempts", store.creates)
	}
}
