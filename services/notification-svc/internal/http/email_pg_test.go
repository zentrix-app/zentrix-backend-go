//go:build pgintegration

package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/useraccess"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/sender"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
)

const testServiceToken = "service-token-for-tests-0123456789"

// pickySender refuses one sender address the way a mail server does for an unverified domain.
type pickySender struct {
	*sender.MockEmailSender
	refuse string
}

func (p *pickySender) SendEmailFrom(ctx context.Context, from sender.Address, to, subject, html, text string) error {
	if from.Email == p.refuse {
		return &textproto.Error{Code: 550, Msg: "domain is not verified"}
	}
	return p.MockEmailSender.SendEmailFrom(ctx, from, to, subject, html, text)
}

type emailEnv struct {
	t      *testing.T
	pool   *pgxpool.Pool
	e      *echo.Echo
	keys   *jwttest.Pair
	mail   *pickySender
	svc    service.NotificationService
	center *service.EmailCenter
}

func newEmailEnv(t *testing.T) *emailEnv {
	dsn := os.Getenv("NOTIFICATION_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("NOTIFICATION_PG_TEST_DSN not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	v := &emailEnv{t: t, pool: pool, e: echo.New(), keys: jwttest.NewPair(t), mail: &pickySender{MockEmailSender: sender.NewMockEmailSender(nil)}}
	v.exec(`TRUNCATE email_logs, email_settings, email_templates`)
	v.center = service.NewEmailCenter(repository.NewEmailRepository(pool), v.mail, sender.Address{Name: "Zentrix", Email: "server@zentrix.test"}, logger.NewNopLogger())
	v.svc = service.NewNotificationService(v.mail, nil, nil, "", logger.NewNopLogger())
	v.svc.SetEmailCenter(v.center)
	SetupEmailRoutes(v.e, v.center, "smtp", testServiceToken, logger.NewNopLogger(), v.keys.Verifier, useraccess.Callers(pool))
	return v
}

func (v *emailEnv) exec(sql string, args ...any) {
	v.t.Helper()
	_, err := v.pool.Exec(context.Background(), sql, args...)
	require.NoError(v.t, err)
}

func (v *emailEnv) admin(role string) string {
	id := uuid.New()
	v.exec(`INSERT INTO admins (id, email, password_hash, role, all_tenants, name) VALUES ($1, $2, 'x', $3, TRUE, 'Adm')`, id, id.String()+"@z.local", role)
	token, err := v.keys.Signer.GenerateAdminAccessToken(id.String(), role)
	require.NoError(v.t, err)
	return token
}

func (v *emailEnv) call(want int, token, method, path, body string) map[string]any {
	v.t.Helper()
	req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	v.e.ServeHTTP(rec, req)
	require.Equal(v.t, want, rec.Code, "%s %s: %s", method, path, rec.Body)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

func (v *emailEnv) send(template contracts.TemplateID, data map[string]any) {
	v.t.Helper()
	require.NoError(v.t, v.svc.ProcessNotification(context.Background(), &contracts.NotificationEvent{
		Channel: contracts.ChannelEmail, Template: template, Recipient: "member@z.test", Data: data,
	}))
}

func (v *emailEnv) last() sender.SentRecord {
	v.t.Helper()
	all := v.mail.GetSentMails()
	require.NotEmpty(v.t, all)
	return all[len(all)-1]
}

func (v *emailEnv) logs(token, query string) []any {
	v.t.Helper()
	list, _ := v.call(200, token, "GET", "/admin/emails/logs?"+query, "")["data"].([]any)
	return list
}

var receipt = map[string]any{"receive_amount": "99.5", "amount": "100", "fee": "0.5", "wallet_address": "0xabc", "tx_hash": "0xdef", "tenant_id": "secret-tenant"}

func TestPG_EmailConsoleIsForSuperAdminsOnly(t *testing.T) {
	v := newEmailEnv(t)
	operator, id := v.admin("OPERATOR"), uuid.NewString()
	routes := 0
	for _, r := range v.e.Routes() {
		if !strings.HasPrefix(r.Path, "/api/v1/admin/emails") {
			continue
		}
		routes++
		path := strings.NewReplacer(":key", "WALLET_OTP", ":id", id, "/api/v1", "").Replace(r.Path)
		v.call(http.StatusForbidden, operator, r.Method, path, "{}")
		v.call(http.StatusForbidden, v.keys.UserToken(t), r.Method, path, "{}")
		v.call(http.StatusUnauthorized, testServiceToken, r.Method, path, "{}")
	}
	require.Equal(t, 10, routes)
	require.Empty(t, v.mail.GetSentMails())
}

func TestPG_EmailContent(t *testing.T) {
	v := newEmailEnv(t)
	super := v.admin("SUPER_ADMIN")
	const path = "/admin/emails/templates/WALLET_OTP"
	otp := map[string]any{"otp_code": "735291", "expired_minutes": 15}

	v.call(200, super, "PUT", path+"/content", `{"subject":"Mã {{otp_code}}","title":"Ví <b>mới</b>","body":"Dòng 1\nCòn {{ expired_minutes }} phút","note":""}`)
	v.send(contracts.TemplateWalletOtp, otp)
	m := v.last()
	require.Equal(t, "Mã 735291", m.Subject)
	require.Contains(t, m.HTMLBody, "Ví &lt;b&gt;mới&lt;/b&gt;")
	require.Contains(t, m.HTMLBody, "Còn 15 phút")
	require.Contains(t, m.HTMLBody, ">735291<", "the code box cannot be edited away")

	for name, body := range map[string]string{
		"unknown variable": `{"subject":"{{tenant_secret}}","title":"a","body":"b"}`,
		"broken variable":  `{"subject":"{{otp_code","title":"a","body":"b"}`,
		"header injection": `{"subject":"a\nBcc: x@y.z","title":"a","body":"b"}`,
		"empty body":       `{"subject":"a","title":"a","body":"  "}`,
		"not json":         `{`,
	} {
		t.Run(name, func(t *testing.T) { v.call(400, super, "PUT", path+"/content", body) })
	}
	v.call(404, super, "PUT", "/admin/emails/templates/NOPE/content", `{"subject":"a","title":"a","body":"b"}`)

	v.call(200, super, "DELETE", path+"/content", "")
	v.send(contracts.TemplateWalletOtp, otp)
	require.Equal(t, "Mã xác thực OTP đăng ký ví rút tiền - Zentrix", v.last().Subject)

	var actions int
	require.NoError(t, v.pool.QueryRow(context.Background(), `SELECT count(*) FROM admin_audit_logs a JOIN email_templates t ON t.updated_by = a.admin_id
		WHERE a.category = 'EMAIL' AND a.target_id = 'WALLET_OTP'`).Scan(&actions))
	require.Equal(t, 2, actions)
}

func TestPG_EmailCodesAreNeverStored(t *testing.T) {
	v := newEmailEnv(t)
	super := v.admin("SUPER_ADMIN")
	v.call(200, super, "PUT", "/admin/emails/templates/WALLET_OTP/content", `{"subject":"Mã {{otp_code}}","title":"{{otp_code}}","body":"{{otp_code}}"}`)
	v.send(contracts.TemplateWalletOtp, map[string]any{"otp": "735291"})
	v.call(200, testServiceToken, "POST", "/notifications/service/logs", `{"template":"LOGIN_CODE","recipient":"a@b.vn","subject":"Mã đăng nhập: 735291","status":"SENT","payload":{"code":"735291"},"is_test":true}`)

	var leaked int
	require.NoError(t, v.pool.QueryRow(context.Background(), `SELECT count(*) FROM email_logs l WHERE l::text LIKE '%735291%' OR payload IS NOT NULL OR is_test`).Scan(&leaked))
	require.Zero(t, leaked)
	rows := v.logs(super, "")
	require.Len(t, rows, 2)
	for _, r := range rows {
		row := r.(map[string]any)
		require.Equal(t, false, row["resendable"])
		require.NotContains(t, row, "payload")
		v.call(409, super, "POST", "/admin/emails/logs/"+row["id"].(string)+"/resend", "")
	}
}

func TestPG_EmailSwitchesAndResend(t *testing.T) {
	v := newEmailEnv(t)
	super := v.admin("SUPER_ADMIN")
	for _, key := range []string{"WALLET_OTP", "LOGIN_CODE", "ADMIN_ALERT"} {
		v.call(409, super, "PUT", "/admin/emails/templates/"+key+"/enabled", `{"enabled":false}`)
	}
	v.call(400, super, "PUT", "/admin/emails/templates/PAYOUT_RECEIPT/enabled", `{}`)
	v.call(200, super, "PUT", "/admin/emails/templates/PAYOUT_RECEIPT/enabled", `{"enabled":false}`)
	v.send(contracts.TemplatePayoutReceipt, receipt)
	require.Empty(t, v.mail.GetSentMails())
	rows := v.logs(super, "status=SKIPPED&template=PAYOUT_RECEIPT&q=MEMBER@")
	require.Len(t, rows, 1)

	id := rows[0].(map[string]any)["id"].(string)
	v.call(200, super, "POST", "/admin/emails/logs/"+id+"/resend", "")
	require.Contains(t, v.last().HTMLBody, "99.5 USDT")
	require.Equal(t, id, v.logs(super, "status=SENT")[0].(map[string]any)["resent_from"])
	v.call(404, super, "POST", "/admin/emails/logs/"+uuid.NewString()+"/resend", "")

	var payload string
	require.NoError(t, v.pool.QueryRow(context.Background(), `SELECT payload::text FROM email_logs WHERE id = $1`, id).Scan(&payload))
	require.NotContains(t, payload, "secret-tenant")
}

func TestPG_EmailTestSendAndQuota(t *testing.T) {
	v := newEmailEnv(t)
	super := v.admin("SUPER_ADMIN")
	const path, draft = "/admin/emails/templates/LOGIN_CODE/test", `"content":{"subject":"Nháp {{code}}","title":"T","body":"B"}`
	v.call(400, super, "POST", path, `{"recipient":"a@b.vn, c@d.vn",`+draft+`}`)
	for range 20 {
		v.call(200, super, "POST", path, `{"recipient":"me@z.test",`+draft+`}`)
	}
	require.Equal(t, "[Thử] Nháp 491478", v.last().Subject)
	v.call(429, super, "POST", path, `{"recipient":"me@z.test",`+draft+`}`)
	require.Len(t, v.mail.GetSentMails(), 20)
	require.Equal(t, "[Thử] Nháp ••••••", v.logs(super, "")[0].(map[string]any)["subject"])
	// The cap is for emails sent by hand; members still get their codes.
	v.send(contracts.TemplateWalletOtp, map[string]any{"otp_code": "111222"})
	require.Len(t, v.mail.GetSentMails(), 21)
}

func TestPG_EmailSender(t *testing.T) {
	v := newEmailEnv(t)
	super := v.admin("SUPER_ADMIN")
	for _, bad := range []string{`{"from_email":"x"}`, `{"from_email":"A <a@b.vn>"}`, `{"from_name":"a\r\nBcc: x"}`, `{"from_name":"boss@bank.vn"}`} {
		v.call(400, super, "PUT", "/admin/emails/settings", bad)
	}
	v.call(200, super, "PUT", "/admin/emails/settings", `{"from_name":"Zentrix Việt Nam","from_email":"Hello@zentrix.test"}`)
	v.send(contracts.TemplatePayoutReceipt, receipt)
	require.Equal(t, sender.Address{Name: "Zentrix Việt Nam", Email: "hello@zentrix.test"}, v.last().From)

	v.mail.refuse = "hello@zentrix.test"
	v.send(contracts.TemplateWalletOtp, map[string]any{"otp_code": "111222"})
	require.Equal(t, "server@zentrix.test", v.last().From.Email, "a refused sender must not stop codes")
	row := v.logs(super, "")[0].(map[string]any)
	require.Equal(t, "SENT", row["status"])
	require.Contains(t, row["error"], "not verified")

	got := v.call(200, testServiceToken, "GET", "/notifications/service/templates/LOGIN_CODE", "")["data"].(map[string]any)
	require.Equal(t, "hello@zentrix.test", got["from_email"])
	require.Nil(t, got["content"])
}

func TestPG_EmailBrokerAPI(t *testing.T) {
	v := newEmailEnv(t)
	super := v.admin("SUPER_ADMIN")
	for _, token := range []string{"", "wrong", super} {
		v.call(401, token, "GET", "/notifications/service/templates/LOGIN_CODE", "")
		v.call(401, token, "POST", "/notifications/service/logs", `{}`)
	}
	v.call(404, testServiceToken, "GET", "/notifications/service/templates/WALLET_OTP", "")
	v.call(404, testServiceToken, "POST", "/notifications/service/logs", `{"template":"WALLET_OTP","recipient":"a@b.vn","status":"SENT"}`)
	v.call(400, testServiceToken, "POST", "/notifications/service/logs", `{"template":"LOGIN_CODE","recipient":"<script>","status":"SENT"}`)
	v.call(400, testServiceToken, "POST", "/notifications/service/logs", `{"template":"LOGIN_CODE","recipient":"a@b.vn","status":"OK"}`)
}

func TestPG_EmailStillSentWithoutItsTables(t *testing.T) {
	v := newEmailEnv(t)
	dead, err := pgxpool.New(context.Background(), os.Getenv("NOTIFICATION_PG_TEST_DSN"))
	require.NoError(t, err)
	dead.Close()
	v.svc.SetEmailCenter(service.NewEmailCenter(repository.NewEmailRepository(dead), v.mail, sender.Address{Email: "server@zentrix.test"}, logger.NewNopLogger()))
	v.send(contracts.TemplateWalletOtp, map[string]any{"otp_code": "111222"})
	require.Contains(t, v.last().HTMLBody, "111222")
}

func TestPG_EmailHistoryIsPruned(t *testing.T) {
	v := newEmailEnv(t)
	v.send(contracts.TemplatePayoutReceipt, receipt)
	v.send(contracts.TemplatePayoutReceipt, receipt)
	v.exec(`UPDATE email_logs SET created_at = NOW() - INTERVAL '91 days' WHERE id = (SELECT id FROM email_logs LIMIT 1)`)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	v.center.PruneLoop(ctx)
	require.Len(t, v.logs(v.admin("SUPER_ADMIN"), ""), 1)
}
