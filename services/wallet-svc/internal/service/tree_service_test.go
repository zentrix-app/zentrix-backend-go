package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/testutil"
)

var exnessID = uuid.MustParse("00000000-0000-0000-0000-00000000e001")

// unlinked is what auth-svc creates on a user's first SSO login.
func unlinked(userID uint64, ext string) *entity.TenantUser {
	id := uuid.New()
	return &entity.TenantUser{ID: id, TenantID: exnessID, UserID: userID, ExternalUserUUID: ext, Role: entity.RoleF2, TreePath: id.String(), Status: entity.WalletStatusActive}
}

func newTree(rows ...*entity.TenantUser) (*treeService, *testutil.MockTenantUserRepository) {
	repo := testutil.NewMockTenantUserRepository(rows...)
	return &treeService{txManager: &testutil.MockTransactionManager{}, tenantUserRepo: repo}, repo
}

func TestCreateF0PromotesMembershipFromFirstSSOLogin(t *testing.T) {
	minh := unlinked(1001, "exn-minh")
	svc, repo := newTree(minh)

	f0, err := svc.CreateF0(context.Background(), exnessID, 1001, "", " minh888 ", true)
	if err != nil {
		t.Fatal(err)
	}
	if f0.ID != minh.ID || repo.CreateCount != 0 {
		t.Fatal("must promote the existing membership, not insert a second one")
	}
	if f0.Role != entity.RoleF0 || f0.ReferralCode == nil || *f0.ReferralCode != "MINH888" {
		t.Fatalf("not promoted to F0: %+v", f0)
	}
}

func TestCreateF0WithMatchingExternalUUID(t *testing.T) {
	minh := unlinked(1001, "exn-minh")
	svc, _ := newTree(minh)
	if _, err := svc.CreateF0(context.Background(), exnessID, 1001, "exn-minh", "MINH888", true); err != nil {
		t.Fatal(err)
	}
}

func TestCreateF0WithoutMembershipCreatesOne(t *testing.T) {
	svc, repo := newTree()
	f0, err := svc.CreateF0(context.Background(), exnessID, 1001, "exn-minh", "MINH888", true)
	if err != nil {
		t.Fatal(err)
	}
	if repo.CreateCount != 1 || f0.Role != entity.RoleF0 || f0.ExternalUserUUID != "exn-minh" {
		t.Fatalf("not created: %+v", f0)
	}

	fresh, _ := newTree()
	if _, err := fresh.CreateF0(context.Background(), exnessID, 1001, "", "MINH888", true); err == nil {
		t.Fatal("creating a brand-new membership needs external_uuid")
	}
}

func TestOnlySuperAdminMayCreateAMembership(t *testing.T) {
	svc, repo := newTree()
	if _, err := svc.CreateF0(context.Background(), exnessID, 1001, "made-up", "EVIL", false); !errors.Is(err, ErrMembershipNotFound) {
		t.Fatalf("CreateF0: %v", err)
	}
	if _, err := svc.RegisterTrader(context.Background(), exnessID, 1001, "made-up", false); !errors.Is(err, ErrMembershipNotFound) {
		t.Fatalf("RegisterTrader: %v", err)
	}
	if repo.CreateCount != 0 {
		t.Fatal("no membership may be created")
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
			_, err := svc.CreateF0(context.Background(), exnessID, tc.userID, tc.ext, "CODE1", true)
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
			if repo.CreateCount != 0 {
				t.Fatal("nothing may be created on rejection")
			}
		})
	}
}

func TestGetDownlineBatchF2(t *testing.T) {
	f0 := unlinked(1000, "f0")
	f0.Role = entity.RoleF0

	f1a := unlinked(1001, "f1a")
	f1a.Role = entity.RoleF1
	f1a.ParentTenantUserID = &f0.ID

	f1b := unlinked(1002, "f1b")
	f1b.Role = entity.RoleF1
	f1b.ParentTenantUserID = &f0.ID

	f2a1 := unlinked(1003, "f2a1")
	f2a1.Role = entity.RoleF2
	f2a1.ParentTenantUserID = &f1a.ID

	f2b1 := unlinked(1004, "f2b1")
	f2b1.Role = entity.RoleF2
	f2b1.ParentTenantUserID = &f1b.ID

	svc, _ := newTree(f0, f1a, f1b, f2a1, f2b1)

	viewer, downlines, err := svc.GetDownline(context.Background(), exnessID, f0.ID)
	if err != nil {
		t.Fatalf("GetDownline failed: %v", err)
	}
	if viewer.ID != f0.ID {
		t.Errorf("expected viewer %s, got %s", f0.ID, viewer.ID)
	}
	// Downline must contain 2 F1s and 2 F2s = 4 users
	if len(downlines) != 4 {
		t.Fatalf("expected 4 downlines, got %d", len(downlines))
	}
}

func TestGetMembership(t *testing.T) {
	minh := unlinked(1001, "exn-minh")
	svc, _ := newTree(minh)
	ctx := context.Background()

	got, err := svc.GetMembership(ctx, exnessID, minh.ID)
	if err != nil || got.ID != minh.ID {
		t.Fatalf("own membership: got %+v, %v", got, err)
	}
	if _, err := svc.GetMembership(ctx, uuid.New(), minh.ID); !errors.Is(err, ErrMembershipNotFound) {
		t.Fatalf("other tenant: got %v, want ErrMembershipNotFound", err)
	}
	if _, err := svc.GetMembership(ctx, exnessID, uuid.New()); !errors.Is(err, ErrMembershipNotFound) {
		t.Fatalf("missing row: got %v, want ErrMembershipNotFound", err)
	}
}

func TestGetDownlineEnrichesRebateRates(t *testing.T) {
	f0 := unlinked(1000, "f0")
	f0.Role = entity.RoleF0

	f1 := unlinked(1001, "f1")
	f1.Role = entity.RoleF1
	f1.ParentTenantUserID = &f0.ID

	f2 := unlinked(1002, "f2")
	f2.Role = entity.RoleF2
	f2.ParentTenantUserID = &f1.ID

	repo := testutil.NewMockTenantUserRepository(f0, f1, f2)
	agRepo := &testutil.MockAgreementRepository{
		FindCurrentR1Fn: func(_ context.Context, _, _, f1ID uuid.UUID) (*entity.CommissionAgreement, error) {
			if f1ID == f1.ID {
				return &entity.CommissionAgreement{Rate: decimal.NewFromInt(70)}, nil
			}
			return nil, errors.New("not found")
		},
		FindCurrentR2Fn: func(_ context.Context, _, f1ID uuid.UUID) (*entity.CommissionAgreement, error) {
			if f1ID == f1.ID {
				return &entity.CommissionAgreement{Rate: decimal.NewFromInt(40)}, nil
			}
			return nil, errors.New("not found")
		},
	}

	svc := NewTreeService(&testutil.MockTransactionManager{}, repo, agRepo, nil)
	_, downlines, err := svc.GetDownline(context.Background(), exnessID, f0.ID)
	if err != nil {
		t.Fatalf("GetDownline failed: %v", err)
	}
	if len(downlines) != 2 {
		t.Fatalf("expected 2 downlines, got %d", len(downlines))
	}
	if downlines[0].RebateRate == nil || !downlines[0].RebateRate.Equal(decimal.NewFromInt(70)) {
		t.Fatalf("expected F1 rebate_rate 70, got %v", downlines[0].RebateRate)
	}
	if downlines[1].RebateRate == nil || !downlines[1].RebateRate.Equal(decimal.NewFromInt(40)) {
		t.Fatalf("expected F2 rebate_rate 40, got %v", downlines[1].RebateRate)
	}
}

func TestGetDownline_UnreadableRateIsNoMissingDeal(t *testing.T) {
	tenant, down := uuid.New(), errors.New("db down")
	f0 := &entity.TenantUser{ID: uuid.New(), TenantID: tenant, Role: entity.RoleF0}
	f1 := &entity.TenantUser{ID: uuid.New(), TenantID: tenant, Role: entity.RoleF1, ParentTenantUserID: &f0.ID}
	f2 := &entity.TenantUser{ID: uuid.New(), TenantID: tenant, Role: entity.RoleF2, ParentTenantUserID: &f1.ID}
	r1 := func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (*entity.CommissionAgreement, error) {
		return nil, down
	}
	r2 := func(context.Context, uuid.UUID, uuid.UUID) (*entity.CommissionAgreement, error) { return nil, down }
	for name, tc := range map[string]struct {
		viewer *entity.TenantUser
		deals  *testutil.MockAgreementRepository
		want   error
	}{
		"no deal":       {f0, &testutil.MockAgreementRepository{}, nil},
		"R1 for the F0": {f0, &testutil.MockAgreementRepository{FindCurrentR1Fn: r1}, down},
		"R2 for the F0": {f0, &testutil.MockAgreementRepository{FindCurrentR2Fn: r2}, down},
		"R2 for the F1": {f1, &testutil.MockAgreementRepository{FindCurrentR2Fn: r2}, down},
	} {
		svc := NewTreeService(nil, testutil.NewMockTenantUserRepository(f0, f1, f2), tc.deals, nil)
		if _, _, err := svc.GetDownline(context.Background(), tenant, tc.viewer.ID); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	svc := NewTreeService(nil, testutil.NewMockTenantUserRepository(f0, f1, f2), nil, nil)
	if _, err := svc.GetUnlinked(context.Background(), f1); err == nil {
		t.Error("the unlinked list is for an F0 only")
	}
}
