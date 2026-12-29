//go:build pgintegration

package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/sso"
)

// Run against a DB migrated with migrations/000001_init.up.sql:
// AUTH_PG_TEST_DSN=postgres://... go test -tags pgintegration ./internal/service/
func pgService(t *testing.T) (*authService, *pgxpool.Pool, uuid.UUID) {
	t.Helper()
	dsn := os.Getenv("AUTH_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("AUTH_PG_TEST_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	tenantID := uuid.New()
	code := "T" + strings.ReplaceAll(tenantID.String(), "-", "")[:12]
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, code, name) VALUES ($1, $2, $2)`, tenantID, code); err != nil {
		t.Fatal(err)
	}
	svc := newTestService(
		repository.NewUserRepository(pool),
		repository.NewTenantRepository(pool),
		repository.NewTenantUserRepository(pool),
	)
	return svc, pool, tenantID
}

func countRows(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func uniqueEmail() string { return uuid.NewString()[:8] + "@pg.test" }

func TestPG_ConcurrentFirstLoginCreatesOneAccount(t *testing.T) {
	svc, pool, tenantID := pgService(t)
	identity := &sso.Identity{Subject: "sub-" + uuid.NewString(), Email: uniqueEmail(), EmailVerified: true, Name: "Racer"}

	const n = 8
	ids := make([]uint64, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			user, _, err := svc.resolveSSOUser(context.Background(), &entity.Tenant{ID: tenantID}, identity, loginRetries)
			errs[i] = err
			if err == nil {
				ids[i] = user.ID
			}
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("login %d: %v", i, err)
		}
		if ids[i] != ids[0] {
			t.Fatalf("logins resolved to different users: %d vs %d", ids[i], ids[0])
		}
	}
	if c := countRows(t, pool, `SELECT count(*) FROM users WHERE LOWER(email) = LOWER($1)`, identity.Email); c != 1 {
		t.Fatalf("users = %d", c)
	}
	if c := countRows(t, pool, `SELECT count(*) FROM tenant_users WHERE tenant_id = $1`, tenantID); c != 1 {
		t.Fatalf("memberships = %d", c)
	}
}

func TestPG_CreateMembershipRollsBackNewUser(t *testing.T) {
	svc, pool, tenantID := pgService(t)
	ctx := context.Background()
	sub := "sub-" + uuid.NewString()
	if _, _, err := svc.resolveSSOUser(ctx, &entity.Tenant{ID: tenantID}, &sso.Identity{Subject: sub, Email: uniqueEmail(), EmailVerified: true}, loginRetries); err != nil {
		t.Fatal(err)
	}

	// Same sub, new email: the user insert succeeds, the membership insert hits 23505.
	email := uniqueEmail()
	user := &entity.User{Email: email, Status: entity.UserStatusActive}
	err := svc.tenantUserRepo.CreateMembership(ctx, &entity.Tenant{ID: tenantID}, user, &entity.TenantUser{
		TenantID: tenantID, ExternalUserUUID: sub, Role: entity.RoleF2, Status: entity.TenantUserStatusActive,
	})
	if !errors.Is(err, repository.ErrDuplicate) {
		t.Fatalf("want ErrDuplicate, got %v", err)
	}
	if c := countRows(t, pool, `SELECT count(*) FROM users WHERE email = $1`, email); c != 0 {
		t.Fatal("user row survived the failed membership insert")
	}
}

func TestPG_SecondSubForSameUserConflicts(t *testing.T) {
	svc, pool, tenantID := pgService(t)
	ctx := context.Background()
	email := uniqueEmail()
	if _, _, err := svc.resolveSSOUser(ctx, &entity.Tenant{ID: tenantID}, &sso.Identity{Subject: "sub-a-" + email, Email: email, EmailVerified: true}, loginRetries); err != nil {
		t.Fatal(err)
	}
	_, _, err := svc.resolveSSOUser(ctx, &entity.Tenant{ID: tenantID}, &sso.Identity{Subject: "sub-b-" + email, Email: email, EmailVerified: true}, loginRetries)
	if !errors.Is(err, ErrSSOConflict) {
		t.Fatalf("want ErrSSOConflict, got %v", err)
	}
	if c := countRows(t, pool, `SELECT count(*) FROM tenant_users WHERE tenant_id = $1`, tenantID); c != 1 {
		t.Fatalf("memberships = %d", c)
	}
}

func TestPG_Lookups(t *testing.T) {
	svc, _, tenantID := pgService(t)
	ctx := context.Background()
	user, membership, err := svc.resolveSSOUser(ctx, &entity.Tenant{ID: tenantID}, &sso.Identity{Subject: "sub-" + uuid.NewString(), Email: uniqueEmail(), EmailVerified: true}, loginRetries)
	if err != nil {
		t.Fatal(err)
	}

	tenant, err := svc.tenantRepo.FindByID(ctx, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := svc.tenantRepo.FindByCode(ctx, " "+strings.ToLower(tenant.Code)+" "); err != nil || got.ID != tenantID {
		t.Fatalf("FindByCode: %v %v", got, err)
	}
	if got, err := svc.tenantUserRepo.FindByID(ctx, membership.ID); err != nil || got.UserID != user.ID {
		t.Fatalf("tenant user FindByID: %v %v", got, err)
	}
	if got, err := svc.userRepo.FindByIDAnyStatus(ctx, user.ID); err != nil || got.Email != user.Email {
		t.Fatalf("FindByIDAnyStatus: %v %v", got, err)
	}

	for name, err := range map[string]error{
		"tenant":      lookupErr(svc.tenantRepo.FindByID(ctx, uuid.New())),
		"tenant user": lookupErr(svc.tenantUserRepo.FindByID(ctx, uuid.New())),
		"user":        lookupErr(svc.userRepo.FindByIDAnyStatus(ctx, 1<<62)),
	} {
		if !errors.Is(err, repository.ErrTenantNotFound) && !errors.Is(err, repository.ErrTenantUserNotFound) && !errors.Is(err, repository.ErrUserNotFound) {
			t.Fatalf("%s: want not-found sentinel, got %v", name, err)
		}
	}
}

func lookupErr[T any](_ T, err error) error {
	if err == nil {
		return fmt.Errorf("unexpected row")
	}
	return err
}
