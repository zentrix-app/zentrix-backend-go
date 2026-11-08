package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

type inlineTx struct{}

func (inlineTx) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

type memTenantUsers struct {
	repository.TenantUserRepository
	rows    []*entity.TenantUser
	creates int
}

func (m *memTenantUsers) FindByID(_ context.Context, id uuid.UUID) (*entity.TenantUser, error) {
	for _, tu := range m.rows {
		if tu.ID == id {
			return tu, nil
		}
	}
	return nil, repository.ErrTenantUserNotFound
}

func (m *memTenantUsers) FindByUserID(_ context.Context, tenantID uuid.UUID, userID uint64) (*entity.TenantUser, error) {
	for _, tu := range m.rows {
		if tu.TenantID == tenantID && tu.UserID == userID {
			return tu, nil
		}
	}
	return nil, repository.ErrTenantUserNotFound
}

func (m *memTenantUsers) FindByExternalUUID(_ context.Context, tenantID uuid.UUID, ext string) (*entity.TenantUser, error) {
	for _, tu := range m.rows {
		if tu.TenantID == tenantID && tu.ExternalUserUUID == ext {
			return tu, nil
		}
	}
	return nil, repository.ErrTenantUserNotFound
}

func (m *memTenantUsers) FindChildren(_ context.Context, parentID uuid.UUID) ([]*entity.TenantUser, error) {
	var out []*entity.TenantUser
	for _, tu := range m.rows {
		if tu.ParentTenantUserID != nil && *tu.ParentTenantUserID == parentID {
			out = append(out, tu)
		}
	}
	return out, nil
}

func (m *memTenantUsers) FindF0ByTenant(_ context.Context, tenantID uuid.UUID) (*entity.TenantUser, error) {
	for _, tu := range m.rows {
		if tu.TenantID == tenantID && tu.Role == entity.RoleF0 {
			return tu, nil
		}
	}
	return nil, repository.ErrTenantUserNotFound
}

func (m *memTenantUsers) Create(_ context.Context, tu *entity.TenantUser) error {
	m.creates++
	m.rows = append(m.rows, tu)
	return nil
}

func (m *memTenantUsers) Update(context.Context, *entity.TenantUser) error { return nil }

var exnessID = uuid.MustParse("00000000-0000-0000-0000-00000000e001")

// unlinked is what auth-svc creates on a user's first SSO login.
func unlinked(userID uint64, ext string) *entity.TenantUser {
	id := uuid.New()
	return &entity.TenantUser{ID: id, TenantID: exnessID, UserID: userID, ExternalUserUUID: ext, Role: entity.RoleF2, TreePath: id.String(), Status: "ACTIVE"}
}

func newTree(rows ...*entity.TenantUser) (*treeService, *memTenantUsers) {
	repo := &memTenantUsers{rows: rows}
	return &treeService{txManager: inlineTx{}, tenantUserRepo: repo}, repo
}

func TestCreateF0PromotesMembershipFromFirstSSOLogin(t *testing.T) {
	minh := unlinked(1001, "exn-minh")
	svc, repo := newTree(minh)

	f0, err := svc.CreateF0(context.Background(), exnessID, 1001, "", " minh888 ")
	if err != nil {
		t.Fatal(err)
	}
	if f0.ID != minh.ID || repo.creates != 0 {
		t.Fatal("must promote the existing membership, not insert a second one")
	}
	if f0.Role != entity.RoleF0 || f0.ReferralCode == nil || *f0.ReferralCode != "MINH888" {
		t.Fatalf("not promoted to F0: %+v", f0)
	}
}

func TestCreateF0WithMatchingExternalUUID(t *testing.T) {
	minh := unlinked(1001, "exn-minh")
	svc, _ := newTree(minh)
	if _, err := svc.CreateF0(context.Background(), exnessID, 1001, "exn-minh", "MINH888"); err != nil {
		t.Fatal(err)
	}
}

func TestCreateF0WithoutMembershipCreatesOne(t *testing.T) {
	svc, repo := newTree()
	f0, err := svc.CreateF0(context.Background(), exnessID, 1001, "exn-minh", "MINH888")
	if err != nil {
		t.Fatal(err)
	}
	if repo.creates != 1 || f0.Role != entity.RoleF0 || f0.ExternalUserUUID != "exn-minh" {
		t.Fatalf("not created: %+v", f0)
	}

	fresh, _ := newTree()
	if _, err := fresh.CreateF0(context.Background(), exnessID, 1001, "", "MINH888"); err == nil {
		t.Fatal("creating a brand-new membership needs external_uuid")
	}
}

func TestCreateF0Rejections(t *testing.T) {
	now := time.Now()
	f0 := unlinked(1000, "exn-boss")
	f0.Role = entity.RoleF0

	linkedF1 := unlinked(1002, "exn-lan")
	linkedF1.Role = entity.RoleF1
	linkedF1.ParentTenantUserID = &f0.ID
	linkedF1.LinkedAt = &now

	// An unlinked user who somehow has a downline must not be re-rooted either.
	withChild := unlinked(1003, "exn-hung")
	child := unlinked(1004, "exn-child")
	child.ParentTenantUserID = &withChild.ID

	other := unlinked(1005, "exn-mai")

	cases := []struct {
		name   string
		userID uint64
		ext    string
		want   error
	}{
		{"already F0", 1000, "", ErrAlreadyF0},
		{"tenant already has another F0", 1005, "", ErrTenantHasF0},
		{"already linked under an F0", 1002, "", ErrPromoteLinkedUser},
		{"has a downline", 1003, "", ErrPromoteLinkedUser},
		{"external_uuid of another user", 1005, "exn-lan", ErrIdentityMismatch},
		{"external_uuid known, user_id not in tenant", 9999, "exn-mai", ErrIdentityMismatch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, repo := newTree(f0, linkedF1, withChild, child, other)
			_, err := svc.CreateF0(context.Background(), exnessID, tc.userID, tc.ext, "CODE1")
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
			if repo.creates != 0 {
				t.Fatal("nothing may be created on rejection")
			}
		})
	}
}
