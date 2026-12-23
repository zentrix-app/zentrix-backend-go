//go:build pgintegration

// Runs against a database migrated with migrations/000001 and 000002:
//
//	NOTIFICATION_PG_TEST_DSN=postgres://... go test -tags pgintegration ./internal/repository/
package repository

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/entity"
)

func pgMember(t *testing.T, pool *pgxpool.Pool, tenant uuid.UUID) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	var uid int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (email) VALUES ($1) RETURNING id`, uuid.NewString()+"@x").Scan(&uid); err != nil {
		t.Fatal(err)
	}
	tu := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role) VALUES ($1,$2,$3,$4,'F2')`, tu, tenant, uid, tu.String()); err != nil {
		t.Fatal(err)
	}
	return tu
}

func TestPG_NotificationsAreScopedToOwner(t *testing.T) {
	dsn := os.Getenv("NOTIFICATION_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("NOTIFICATION_PG_TEST_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	tenant := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, code, name) VALUES ($1, $2, 'T')`, tenant, tenant.String()[:8]); err != nil {
		t.Fatal(err)
	}
	alice, bob := pgMember(t, pool, tenant), pgMember(t, pool, tenant)
	repo := NewNotificationRepository(pool)

	withdrawal := uuid.New()
	for _, sql := range []string{
		`INSERT INTO wallet_accounts (id, tenant_id, tenant_user_id, currency) VALUES ($1, $2, $1, 'USD')`,
		`INSERT INTO user_wallets (id, tenant_id, tenant_user_id, wallet_address, status) VALUES ($1, $2, $1, '0x1111111111111111111111111111111111111111', 'ACTIVE')`,
	} {
		if _, err := pool.Exec(ctx, sql, bob, tenant); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO withdrawals (id, tenant_id, tenant_user_id, wallet_account_id, user_wallet_id, amount, fee, receive_amount, wallet_address, idempotency_key)
		VALUES ($1::uuid, $2, $3, $3, $3, 100, 0.2, 99.8, '0x1111111111111111111111111111111111111111', $1::uuid::text)`, withdrawal, tenant, bob); err != nil {
		t.Fatal(err)
	}
	if amount, err := repo.ReceivedAmount(ctx, tenant, bob, withdrawal); err != nil || amount != "99.8" {
		t.Fatalf("bob's withdrawal = %q, %v", amount, err)
	}
	for _, other := range [][2]uuid.UUID{{tenant, alice}, {uuid.New(), bob}} {
		if amount, err := repo.ReceivedAmount(ctx, other[0], other[1], withdrawal); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("someone else reads bob's withdrawal: %q, %v", amount, err)
		}
	}

	bobNote := &entity.UserNotification{TenantID: tenant, TenantUserID: bob, Topic: "PAYOUT_RECEIPT", Title: "t", Message: "m", Metadata: map[string]any{"k": "v"}}
	if err := repo.Create(ctx, bobNote); err != nil {
		t.Fatal(err)
	}

	list, err := repo.ListByUser(ctx, tenant, alice, 20, 0)
	if err != nil || len(list) != 0 {
		t.Fatalf("alice sees %d rows (err %v), want none", len(list), err)
	}

	if err := repo.MarkAsRead(ctx, tenant, alice, bobNote.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.MarkAllAsRead(ctx, tenant, alice); err != nil {
		t.Fatal(err)
	}
	list, err = repo.ListByUser(ctx, tenant, bob, 20, 0)
	if err != nil || len(list) != 1 || list[0].Status != "UNREAD" {
		t.Fatalf("bob's row must stay UNREAD after alice's calls: %+v err %v", list, err)
	}

	if err := repo.MarkAsRead(ctx, tenant, bob, bobNote.ID); err != nil {
		t.Fatal(err)
	}
	list, _ = repo.ListByUser(ctx, tenant, bob, 20, 0)
	if len(list) != 1 || list[0].Status != "READ" {
		t.Fatalf("owner mark-read failed: %+v", list)
	}
}
