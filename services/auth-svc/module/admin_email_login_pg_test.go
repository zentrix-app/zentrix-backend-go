//go:build pgintegration

package module

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestPG_EmailLoginKeepsOnlyListedAdmins(t *testing.T) {
	p := newPGEnv(t, "production")
	outsider, outsiderToken := p.admin("SUPER_ADMIN")
	boss := "boss-" + uuid.NewString() + "@pg.test"
	gone := "gone-" + uuid.NewString() + "@pg.test"
	p.cfg.Auth.AdminLoginEmails = []string{boss, gone}
	// Tests after this one insert their own admins, so nothing needs restoring.
	p.start()

	var status, role string
	p.scan(&status, `SELECT status FROM admins WHERE id = $1`, outsider)
	p.scan(&role, `SELECT role FROM admins WHERE email = $1`, boss)
	if status != "DISABLED" || role != "SUPER_ADMIN" {
		t.Fatalf("outsider %s, boss %s", status, role)
	}
	p.want(401, p.call("GET", "/admin/me", outsiderToken, nil))

	login := func(email string) string {
		t.Helper()
		id := str(p.want(200, p.call("POST", "/admin/login/code", "", map[string]any{"email": email})).data, "request_id")
		var code string
		// Matched on bytes: other tests leave payloads that are not JSON.
		p.scan(&code, `SELECT convert_from(payload, 'UTF8')::jsonb->'data'->>'code' FROM outbox_messages
			WHERE topic = 'notification-events' AND position(convert_to('"recipient":"' || $1 || '"', 'UTF8') IN payload) > 0 ORDER BY created_at DESC LIMIT 1`, strings.ToLower(email))
		r := p.want(200, p.call("POST", "/admin/login/verify", "", map[string]any{"request_id": id, "code": code}))
		p.want(410, p.call("POST", "/admin/login/verify", "", map[string]any{"request_id": id, "code": code}))
		return str(r.data, "access_token")
	}
	tok := login(strings.ToUpper(boss[:1]) + boss[1:])
	if got := str(p.want(200, p.call("GET", "/admin/me", tok, nil)).data, "login_method"); got != "EMAIL_CODE" {
		t.Fatalf("login_method %q", got)
	}

	p.want(410, p.call("POST", "/admin/login", "", map[string]any{"email": boss, "password": "x", "totp_code": "000000"}))
	p.want(422, p.call("POST", "/admin/admins", tok, map[string]any{"email": "new@pg.test", "name": "N", "role": "OPERATOR", "all_tenants": true}))
	p.want(422, p.call("PATCH", "/admin/admins/"+outsider.String(), tok, map[string]any{"status": "ACTIVE"}))

	// A listed admin disabled by hand gets no code and stays disabled after a restart.
	var goneID uuid.UUID
	p.scan(&goneID, `SELECT id FROM admins WHERE email = $1`, gone)
	p.want(200, p.call("PATCH", "/admin/admins/"+goneID.String(), tok, map[string]any{"status": "DISABLED"}))
	p.start()
	p.want(200, p.call("POST", "/admin/login/code", "", map[string]any{"email": gone}))
	var mails int
	p.scan(&mails, `SELECT count(*) FROM outbox_messages WHERE position(convert_to('"recipient":"' || $1 || '"', 'UTF8') IN payload) > 0`, gone)
	p.scan(&status, `SELECT status FROM admins WHERE id = $1`, goneID)
	if mails != 0 || status != "DISABLED" {
		t.Fatalf("disabled admin: %d emails, status %s", mails, status)
	}

	// Taking an address off the list ends its session at the next start.
	p.cfg.Auth.AdminLoginEmails = []string{gone}
	p.start()
	p.want(401, p.call("GET", "/admin/me", tok, nil))
}
