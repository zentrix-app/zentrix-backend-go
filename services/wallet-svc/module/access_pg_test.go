//go:build pgintegration

package module

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
)

var suspensions = map[string][2]string{
	"membership": {`UPDATE tenant_users SET status = 'SUSPENDED' WHERE id = $1`, `UPDATE tenant_users SET status = 'ACTIVE' WHERE id = $1`},
	"user": {`UPDATE users SET status = 'LOCKED' WHERE id = (SELECT user_id FROM tenant_users WHERE id = $1)`,
		`UPDATE users SET status = 'ACTIVE' WHERE id = (SELECT user_id FROM tenant_users WHERE id = $1)`},
	"tenant": {`UPDATE tenants SET status = 'SUSPENDED' WHERE id = (SELECT tenant_id FROM tenant_users WHERE id = $1)`,
		`UPDATE tenants SET status = 'ACTIVE' WHERE id = (SELECT tenant_id FROM tenant_users WHERE id = $1)`},
}

// Goes through New and Mount, so it also fails when a route loses the live access check.
func TestPG_RoutesCheckLiveMembership(t *testing.T) {
	p := newPgEnv(t)
	t.Setenv("AUTH_JWT_PUBLIC_KEY", p.keys.PublicKeyPEM)
	t.Setenv("AUTH_JWT_KEY_ID", jwttest.KeyID)
	t.Setenv("APP_ENV", "development")
	mod, err := New(WithDatabase(p.db), WithLogger(logger.NewNopLogger()))
	if err != nil {
		t.Fatal(err)
	}
	p.e = echo.New()
	mod.Mount(p.e)
	m := p.member("1000")
	token := m.token()

	check := func(state string, want int) {
		t.Helper()
		checked := 0
		for _, r := range p.e.Routes() {
			if !strings.HasPrefix(r.Path, "/api/v1/wallet/") || r.Method == echo.RouteNotFound {
				continue
			}
			checked++
			path := strings.NewReplacer(":tenantId", m.tenant.String(), ":tenantUserId", m.id.String()).Replace(r.Path)
			req := httptest.NewRequest(r.Method, path, strings.NewReader(`{}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			p.e.ServeHTTP(rec, req)
			if rec.Code != want {
				t.Errorf("%s: %s %s = %d, want %d: %s", state, r.Method, r.Path, rec.Code, want, rec.Body)
			}
		}
		if checked < 25 {
			t.Fatal("only", checked, "routes checked")
		}
		// The old token: one minted here could be a second younger than the revocation, and rightly pass.
		code, body := p.do(token, http.MethodPost, "/withdrawals/request", fmt.Sprintf(
			`{"tenant_id":%q,"tenant_user_id":%q,"user_wallet_id":%q,"amount":"10","idempotency_key":"suspended"}`, m.tenant, m.id, m.payout))
		equal(t, want, code, state, body)
	}
	for name, sql := range suspensions {
		p.exec(sql[0], m.id)
		check(name, http.StatusForbidden)
		p.exec(sql[1], m.id)
	}
	p.exec(`UPDATE tenants SET sessions_revoked_at = NOW() WHERE id = $1`, m.tenant)
	check("sessions revoked", http.StatusUnauthorized)
	p.exec(`UPDATE tenants SET sessions_revoked_at = NULL WHERE id = $1`, m.tenant)
	equal(t, 0, m.withdrawals())
	m.mustWithdraw("10", "active", "PENDING")
	code, body := p.call(p.super, http.MethodGet, "/balances/"+m.path(), "")
	equal(t, http.StatusOK, code, body)
}

func TestPG_SuspendedMembersGetNoMoneyOut(t *testing.T) {
	p := newPgEnv(t)
	for name, sql := range suspensions {
		m := p.member("1000")
		waiting, rejected := m.mustWithdraw("150", "big1", "PENDING_APPROVAL"), m.mustWithdraw("150", "big2", "PENDING_APPROVAL")

		// The request is past the middleware and waits for the wallet when the suspension commits.
		tx, err := p.db.Begin(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(context.Background(), `SELECT 1 FROM wallet_accounts WHERE id = $1 FOR UPDATE`, m.wallet); err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(300*time.Millisecond, func() {
			_, _ = p.db.Exec(context.Background(), sql[0], m.id)
			_ = tx.Commit(context.Background())
		})
		racing := []func() int{func() int { return p.superPost("/withdrawals/"+waiting+"/approve", "") }}
		if name != "membership" { // a request locks its member row, so that suspension waits for the request instead
			racing = append(racing, func() int { code, _ := m.withdraw("10", "race"); return code })
		}
		codes := parallel(racing...)
		equal(t, len(racing), tally(codes, http.StatusUnprocessableEntity), name, codes)
		equal(t, 2, m.withdrawals(), name)
		equal(t, 0, m.payoutEvents(), name)

		equal(t, http.StatusUnprocessableEntity, p.superPost("/withdrawals/"+waiting+"/approve", ""), name)
		code, body := p.call(p.super, http.MethodPost, "/withdrawals/request", fmt.Sprintf(
			`{"tenant_id":%q,"tenant_user_id":%q,"user_wallet_id":%q,"amount":"10","idempotency_key":"admin"}`, m.tenant, m.id, m.payout))
		equal(t, http.StatusUnprocessableEntity, code, name, body)
		equal(t, http.StatusOK, p.superPost("/withdrawals/"+rejected+"/reject", `{"reason":"suspended"}`), name)
		m.requireBalances("850", "150")

		p.exec(sql[1], m.id)
		equal(t, http.StatusOK, p.superPost("/withdrawals/"+waiting+"/approve", ""), name)
		equal(t, 1, m.payoutEvents(), name)
	}

	m := p.member("50")
	m.enableAuto("20")
	p.exec(suspensions["user"][0], m.id)
	p.run()
	equal(t, 0, m.withdrawals())
}
