//go:build pgintegration

package main

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

type tenantRow struct{ code, name, status, issuer, clientID, secret, updated string }

// SERVER_PG_TEST_DSN=postgres://... go test -tags pgintegration . (database migrated with cmd/migrate)
func TestPG_BootstrapTenant(t *testing.T) {
	dsn := os.Getenv("SERVER_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("SERVER_PG_TEST_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	read := func(id uuid.UUID) (r tenantRow) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT code, name, status, sso_issuer, sso_client_id, sso_client_secret_enc, updated_at::text FROM tenants WHERE id = $1`, id).
			Scan(&r.code, &r.name, &r.status, &r.issuer, &r.clientID, &r.secret, &r.updated); err != nil {
			t.Fatal(err)
		}
		return r
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	boot := func(cfg tenantBootstrapConfig) { bootstrapTenant(ctx, pool, cfg, logger.NewNopLogger()) }

	id := uuid.New()
	code := "b-" + id.String()[:8]
	cfg := tenantBootstrapConfig{TenantID: id, BrokerCode: code, BrokerName: "Env", SSOIssuer: "https://env", SSOClientID: "env", Valid: true}
	boot(cfg)
	created := read(id)
	if want := (tenantRow{code, "Env", "ACTIVE", "https://env", "env", "", created.updated}); created != want {
		t.Fatalf("created %+v, want %+v", created, want)
	}
	boot(cfg)
	if got := read(id); got != created {
		t.Fatalf("an unchanged restart wrote the row: %+v, want %+v", got, created)
	}

	// Admin API edits survive, and an env secret is not paired with the issuer an admin set.
	exec(`UPDATE tenants SET code = $2, name = 'Edited', status = 'SUSPENDED', sso_issuer = 'https://edited' WHERE id = $1`, id, code+"-new")
	cfg.SSOClientID, cfg.SSOClientSecretEnc = "env-2", "enc"
	boot(cfg)
	got := read(id)
	if want := (tenantRow{code + "-new", "Edited", "SUSPENDED", "https://edited", "env", "", got.updated}); got != want {
		t.Fatalf("after restart %+v, want %+v", got, want)
	}

	// Any single value blocks the unit; only a fully empty one is filled.
	cfg.BrokerCode = code + "-new"
	for _, column := range []string{"sso_issuer", "sso_client_id", "sso_client_secret_enc"} {
		exec(`UPDATE tenants SET sso_issuer = '', sso_client_id = '', sso_client_secret_enc = '' WHERE id = $1`, id)
		exec(`UPDATE tenants SET `+column+` = 'admin' WHERE id = $1`, id)
		partial := read(id)
		boot(cfg)
		if got := read(id); got != partial {
			t.Fatalf("%s set by an admin, but bootstrap wrote %+v", column, got)
		}
	}
	exec(`UPDATE tenants SET sso_issuer = '', sso_client_id = '', sso_client_secret_enc = '' WHERE id = $1`, id)
	boot(cfg)
	if got := read(id); got.issuer != "https://env" || got.clientID != "env-2" || got.secret != "enc" {
		t.Fatalf("empty SSO not filled as one unit: %+v", got)
	}

	// The code is owned by another tenant: neither row changes and none is created.
	other := uuid.New()
	otherCode := "o-" + other.String()[:8]
	exec(`INSERT INTO tenants (id, code, name, status) VALUES ($1, $2, 'Other', 'SUSPENDED')`, other, otherCode)
	otherBefore := read(other)
	exec(`UPDATE tenants SET sso_client_id = '' WHERE id = $1`, id)
	before := read(id)
	cfg.BrokerCode = otherCode
	boot(cfg)
	missing := cfg
	missing.TenantID = uuid.New()
	boot(missing)
	if read(other) != otherBefore || read(id) != before {
		t.Fatal("a BROKER_CODE clash must not change any tenant")
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM tenants WHERE id = $1`, missing.TenantID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("clashing tenant created: %d, %v", n, err)
	}
}
