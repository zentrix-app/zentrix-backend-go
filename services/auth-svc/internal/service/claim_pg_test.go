//go:build pgintegration

package service

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/sso"
)

// placed is an F2 with money whom the broker's tree created and who never signed in.
type placed struct {
	t           *testing.T
	pool        *pgxpool.Pool
	id, parent  uuid.UUID
	sub         string
	placeholder uint64
	before      string
}

func (p *placed) scan(dst any, sql string, args ...any) {
	p.t.Helper()
	if err := p.pool.QueryRow(context.Background(), sql, args...).Scan(dst); err != nil {
		p.t.Fatal(err)
	}
}

// money is everything a claim must leave alone.
func (p *placed) money() (v string) {
	p.t.Helper()
	p.scan(&v, `SELECT CONCAT_WS('|', tu.role, tu.parent_tenant_user_id, tu.tree_path, tu.linked_at, tu.external_user_uuid,
			(SELECT STRING_AGG(w::text, ';') FROM wallet_accounts w WHERE w.tenant_user_id = tu.id),
			(SELECT STRING_AGG(l::text, ';' ORDER BY l.id) FROM wallet_ledgers l JOIN wallet_accounts w ON w.id = l.wallet_account_id WHERE w.tenant_user_id = tu.id),
			(SELECT STRING_AGG(a::text, ';') FROM trading_accounts a WHERE a.tenant_user_id = tu.id),
			(SELECT STRING_AGG(n::text, ';') FROM user_notifications n WHERE n.tenant_user_id = tu.id))
		FROM tenant_users tu WHERE tu.id = $1`, p.id)
	return v
}

func place(t *testing.T, pool *pgxpool.Pool, tenant uuid.UUID) *placed {
	t.Helper()
	p := &placed{t: t, pool: pool, sub: "exn-" + uuid.NewString()}
	add := func(role, sub string, parent *uuid.UUID) (uuid.UUID, uint64) {
		id := uuid.New()
		var user uint64
		p.scan(&user, `INSERT INTO users (name, email) VALUES ('Báo từ sàn', $1) RETURNING id`, contracts.UnclaimedEmail(id))
		if _, err := pool.Exec(context.Background(), `INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, display_name, role, parent_tenant_user_id, tree_path, linked_at)
			VALUES ($1, $2, $3, $4, 'Báo từ sàn', $5, $6, $7, NOW() - INTERVAL '1 day')`, id, tenant, user, sub, role, parent, id.String()); err != nil {
			t.Fatal(err)
		}
		return id, user
	}
	p.parent, _ = add("F1", "exn-"+uuid.NewString(), nil)
	p.id, p.placeholder = add("F2", p.sub, &p.parent)
	var wallet uuid.UUID
	p.scan(&wallet, `INSERT INTO wallet_accounts (tenant_id, tenant_user_id, available_balance, held_balance) VALUES ($1, $2, 12.345678, 5) RETURNING id`, tenant, p.id)
	for _, sql := range []string{
		`INSERT INTO wallet_ledgers (tenant_id, wallet_account_id, type, amount, available_before, available_after, pending_before, pending_after, reference_type, reference_id)
			VALUES ($1, $2, 'COMMISSION', 12.345678, 0, 12.345678, 0, 0, 'COMMISSION_TRANSACTION', $3)`,
		`INSERT INTO trading_accounts (tenant_id, tenant_user_id, account_number) VALUES ($1, $3, $2::uuid::text)`,
		`INSERT INTO user_notifications (id, tenant_id, tenant_user_id, topic, title, message, channel) VALUES ($2, $1, $3, 't', 't', 'm', 'IN_APP')`,
	} {
		if _, err := pool.Exec(context.Background(), sql, tenant, wallet, p.id); err != nil {
			t.Fatal(err)
		}
	}
	p.before = p.money()
	return p
}

// owner returns the membership's user and fails when the claim touched anything else.
func (p *placed) owner() (user uint64) {
	p.t.Helper()
	p.scan(&user, `SELECT user_id FROM tenant_users WHERE id = $1`, p.id)
	if now := p.money(); now != p.before {
		p.t.Fatalf("the claim changed money or history:\n%s\n%s", p.before, now)
	}
	return user
}

func (p *placed) exists(user uint64) bool {
	p.t.Helper()
	return countRows(p.t, p.pool, `SELECT COUNT(*) FROM users WHERE id = $1`, user) == 1
}

func TestPG_ClaimWithNewEmail(t *testing.T) {
	for _, verified := range []bool{true, false} {
		svc, pool, tenant := pgService(t)
		p, email := place(t, pool, tenant), uniqueEmail()
		identity := &sso.Identity{Subject: p.sub, Email: email, EmailVerified: verified, Name: "Hùng"}
		user, membership, err := svc.resolveSSOUser(context.Background(), &entity.Tenant{ID: tenant}, identity, loginRetries)
		if err != nil {
			t.Fatal(err)
		}
		if membership.ID != p.id || membership.Role != "F2" || user.ID != p.placeholder || p.owner() != p.placeholder {
			t.Fatalf("user %d membership %+v", user.ID, membership)
		}
		var row string
		p.scan(&row, `SELECT CONCAT_WS('|', u.email, u.email_verified, u.name, u.last_login_at IS NOT NULL, tu.display_name, COALESCE(tu.contact_email, 'none'))
			FROM users u JOIN tenant_users tu ON tu.user_id = u.id WHERE tu.id = $1`, p.id)
		want := email + "|t|Hùng|t|Hùng|" + email
		if !verified {
			want = email + "|f|Hùng|t|Hùng|none"
		}
		if row != want {
			t.Fatalf("after the claim: %s, want %s", row, want)
		}
		if n := countRows(t, pool, `SELECT COUNT(*) FROM outbox_messages WHERE key = $1`, p.id.String()); n != 0 {
			t.Fatalf("%d notices to the placeholder address", n)
		}

		// From now on he is found by the subject, whatever email the provider reports.
		identity.Email = ""
		if again, _, err := svc.resolveSSOUser(context.Background(), &entity.Tenant{ID: tenant}, identity, loginRetries); err != nil || again.ID != user.ID {
			t.Fatalf("second login: %v %v", again, err)
		}
	}
}

func TestPG_ClaimWithoutNameKeepsTheReportedOne(t *testing.T) {
	svc, pool, tenant := pgService(t)
	p := place(t, pool, tenant)
	if _, _, err := svc.resolveSSOUser(context.Background(), &entity.Tenant{ID: tenant}, &sso.Identity{Subject: p.sub, Email: uniqueEmail()}, loginRetries); err != nil {
		t.Fatal(err)
	}
	var name string
	p.scan(&name, `SELECT display_name FROM tenant_users WHERE id = $1`, p.id)
	if name != "Báo từ sàn" {
		t.Fatalf("display name = %q", name)
	}
}

func TestPG_ClaimWithEmailKnownFromAnotherBroker(t *testing.T) {
	ctx := context.Background()
	svc, pool, tenant := pgService(t)
	_, _, other := pgService(t)
	email := uniqueEmail()
	known, _, err := svc.resolveSSOUser(ctx, &entity.Tenant{ID: other}, &sso.Identity{Subject: "x-1", Email: email, EmailVerified: true, Name: "Hùng"}, loginRetries)
	if err != nil {
		t.Fatal(err)
	}
	p, second := place(t, pool, tenant), place(t, pool, tenant)
	login := func(p *placed, verified bool) (*entity.User, error) {
		user, _, err := svc.resolveSSOUser(ctx, &entity.Tenant{ID: tenant}, &sso.Identity{Subject: p.sub, Email: email, EmailVerified: verified, Name: "Other"}, loginRetries)
		return user, err
	}

	if _, err := login(p, false); !errors.Is(err, ErrSSOEmailNotVerified) {
		t.Fatalf("unverified email of somebody else: %v", err)
	}
	if p.owner() != p.placeholder || !p.exists(p.placeholder) {
		t.Fatal("a refused login changed the membership")
	}

	user, err := login(p, true)
	if err != nil || user.ID != known.ID || p.owner() != known.ID {
		t.Fatalf("claim by a known user: %v %v", user, err)
	}
	if p.exists(p.placeholder) {
		t.Fatal("the placeholder user is left behind")
	}
	var shared string
	p.scan(&shared, `SELECT name || '|' || email FROM users WHERE id = $1`, known.ID)
	if shared != "Hùng|"+email {
		t.Fatalf("the shared profile became %s", shared)
	}

	// The same person as a second client of this broker is refused, as on a first login.
	if _, err := login(second, true); !errors.Is(err, ErrSSOConflict) {
		t.Fatalf("second client: %v", err)
	}
	if second.owner() != second.placeholder || !second.exists(second.placeholder) {
		t.Fatal("the refused claim changed the second client")
	}
}

func TestPG_ClaimRefusals(t *testing.T) {
	ctx := context.Background()
	svc, pool, tenant := pgService(t)
	p, target := place(t, pool, tenant), place(t, pool, tenant)
	login := func(sub, email string) error {
		_, _, err := svc.resolveSSOUser(ctx, &entity.Tenant{ID: tenant}, &sso.Identity{Subject: sub, Email: email, EmailVerified: true}, loginRetries)
		return err
	}
	// The placeholder address of another client must never link anybody to him.
	for _, email := range []string{"", contracts.UnclaimedEmail(target.id), "a@b.INVALID"} {
		for _, sub := range []string{p.sub, "stranger"} {
			if err := login(sub, email); !errors.Is(err, ErrSSOEmailRequired) {
				t.Fatalf("%s with email %q: %v", sub, email, err)
			}
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE tenant_users SET status = 'SUSPENDED' WHERE id = $1`, p.id); err != nil {
		t.Fatal(err)
	}
	if err := login(p.sub, uniqueEmail()); !errors.Is(err, ErrAccountLocked) {
		t.Fatalf("suspended before the first login: %v", err)
	}
	if p.owner() != p.placeholder || target.owner() != target.placeholder {
		t.Fatal("a refused login changed a membership")
	}
}

func TestPG_ParallelClaims(t *testing.T) {
	for _, known := range []bool{false, true} {
		for _, verified := range []bool{true, false} {
			if known && !verified {
				continue
			}
			svc, pool, tenant := pgService(t)
			_, _, other := pgService(t)
			p, elsewhere, email := place(t, pool, tenant), place(t, pool, other), uniqueEmail()
			if known {
				if _, err := pool.Exec(context.Background(), `INSERT INTO users (email) VALUES ($1)`, email); err != nil {
					t.Fatal(err)
				}
			}
			const n = 8
			users, errs := make([]uint64, n), make([]error, n)
			var wg sync.WaitGroup
			for i := range n {
				// Verified logins also race for the same new email at a second broker.
				at, who := tenant, p
				if verified && i%2 == 1 {
					at, who = other, elsewhere
				}
				wg.Go(func() {
					user, _, err := svc.resolveSSOUser(context.Background(), &entity.Tenant{ID: at}, &sso.Identity{Subject: who.sub, Email: email, EmailVerified: verified}, loginRetries)
					if errs[i] = err; err == nil {
						users[i] = user.ID
					}
				})
			}
			wg.Wait()
			for i := range n {
				if errs[i] != nil || users[i] != users[0] {
					t.Fatalf("known=%v verified=%v login %d: user %d, first %d, %v", known, verified, i, users[i], users[0], errs[i])
				}
			}
			if p.owner() != users[0] || (verified && elsewhere.owner() != users[0]) {
				t.Fatal("the logins returned a user who does not own the membership")
			}
			if c := countRows(t, pool, `SELECT COUNT(*) FROM users WHERE LOWER(email) = LOWER($1)`, email); c != 1 {
				t.Fatalf("users with the email = %d", c)
			}
			for _, who := range []*placed{p, elsewhere} {
				if verified && who.placeholder != users[0] && who.exists(who.placeholder) {
					t.Fatal("a placeholder user is left behind")
				}
			}
		}
	}
}

// The broker reports an account, and trades on it, before its client first signs in to Zentrix.
func TestPG_FirstLoginBindsReportedAccounts(t *testing.T) {
	svc, pool, tenant := pgService(t)
	_, _, otherTenant := pgService(t)
	placed := place(t, pool, tenant)
	for name, sub := range map[string]string{"new member": "exn-" + uuid.NewString(), "placed by the broker": placed.sub} {
		t.Run(name, func(t *testing.T) {
			account := func(tenant uuid.UUID, client string) (id uuid.UUID) {
				placed.scan(&id, `INSERT INTO trading_accounts (tenant_id, external_client_id, account_number) VALUES ($1, $2, $3) RETURNING id`, tenant, client, uuid.NewString())
				return id
			}
			own, second := account(tenant, sub), account(tenant, sub)
			stranger, elsewhere := account(tenant, "exn-"+uuid.NewString()), account(otherTenant, sub)

			_, membership, err := svc.resolveSSOUser(context.Background(), &entity.Tenant{ID: tenant}, &sso.Identity{Subject: sub, Email: uniqueEmail(), EmailVerified: true, Name: "Lan"}, loginRetries)
			if err != nil {
				t.Fatal(err)
			}
			if n := countRows(t, pool, `SELECT COUNT(*) FROM trading_accounts WHERE id = ANY($1) AND tenant_user_id = $2`, []uuid.UUID{own, second}, membership.ID); n != 2 {
				t.Fatalf("%d of his 2 accounts bound", n)
			}
			if n := countRows(t, pool, `SELECT COUNT(*) FROM trading_accounts WHERE id = ANY($1) AND tenant_user_id IS NOT NULL`, []uuid.UUID{stranger, elsewhere}); n != 0 {
				t.Fatalf("%d accounts of somebody else bound", n)
			}
		})
	}
}
