//go:build pgintegration

package http

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/useraccess"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/idempotency"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/sender"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
)

type noticeEnv struct {
	*emailEnv
	tenant, member uuid.UUID
	email, token   string
}

func newNoticeEnv(t *testing.T) *noticeEnv {
	v := &noticeEnv{emailEnv: newEmailEnv(t), tenant: uuid.New(), member: uuid.New()}
	v.restart()
	SetupRoutes(v.e, v.svc, "smtp", logger.NewNopLogger(), v.keys.Verifier, useraccess.Callers(v.pool))
	v.email = v.member.String() + "@z.test"
	var uid int64
	require.NoError(t, v.pool.QueryRow(context.Background(), `INSERT INTO users (email) VALUES ($1) RETURNING id`, v.email).Scan(&uid))
	v.exec(`INSERT INTO tenants (id, code, name) VALUES ($1, $2, 'T')`, v.tenant, "t"+v.tenant.String()[:8])
	v.exec(`INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role) VALUES ($1, $2, $3, $4, 'F2')`, v.member, v.tenant, uid, v.member.String())
	token, err := v.keys.Signer.GenerateAccessToken(security.UserTokenClaims{UserID: uint(uid), TenantID: v.tenant, TenantUserID: v.member, Role: "F2"})
	require.NoError(t, err)
	v.token = token
	return v
}

// restart loses the duplicate memory, as a new process without Redis does.
func (v *noticeEnv) restart() {
	dedup := idempotency.NewInMemoryDeduplicator(time.Hour, time.Minute)
	v.t.Cleanup(func() { _ = dedup.Close() })
	v.svc = service.NewNotificationService(v.mail, nil, dedup, "", logger.NewNopLogger())
	v.svc.SetRepository(repository.NewNotificationRepository(v.pool))
	v.svc.SetEmailCenter(v.center)
}

func (v *noticeEnv) notice(kind contracts.NoticeKind) contracts.NotificationEvent {
	return contracts.MemberNotice{
		TenantID: v.tenant, TenantUserID: v.member, Kind: kind, Title: "Tiêu đề", Message: "Nội dung <b>", Ref: "REF-1",
	}.Event(time.Now())
}

func (v *noticeEnv) process(e contracts.NotificationEvent) error {
	return v.svc.ProcessNotification(context.Background(), &e)
}

func (v *noticeEnv) inbox() []any {
	v.t.Helper()
	list, _ := v.call(http.StatusOK, v.token, "GET", "/notifications", "")["data"].([]any)
	return list
}

func (v *noticeEnv) sent() int { return len(v.mail.GetSentMails()) }

func TestPG_MemberNoticeIsStoredOnceAcrossRetries(t *testing.T) {
	v := newNoticeEnv(t)
	e := v.notice(contracts.NoticeClawback)

	v.mail.SetSimulateError(errors.New("smtp down"))
	for range 2 {
		err := v.process(e)
		require.Error(t, err)
		require.NotErrorIs(t, err, service.ErrPermanent, "a mail server that is down must be retried")
	}
	require.Len(t, v.inbox(), 1, "the inbox does not wait for the email")
	v.call(http.StatusOK, v.token, "POST", "/notifications/read-all", "")

	v.mail.SetSimulateError(nil)
	for range 3 {
		require.NoError(t, v.process(e))
	}
	require.Equal(t, 1, v.sent())
	require.Equal(t, v.email, v.last().To)
	require.Contains(t, v.last().HTMLBody, "Nội dung &lt;b&gt;")

	v.restart()
	require.NoError(t, v.process(e))
	rows := v.inbox()
	require.Len(t, rows, 1)
	row := rows[0].(map[string]any)
	require.Equal(t, "READ", row["status"], "a redelivery must not reset the row")
	require.Equal(t, "Tiêu đề", row["title"])
	require.Equal(t, map[string]any{"kind": "CLAWBACK", "ref": "REF-1"}, row["metadata"])

	require.NoError(t, v.process(v.notice(contracts.NoticeClawback)))
	require.Len(t, v.inbox(), 2, "another event with the same text is another notice")
}

func TestPG_MemberNoticePreferences(t *testing.T) {
	v := newNoticeEnv(t)
	const path = "/notifications/preferences"
	prefs := func() any {
		return v.call(http.StatusOK, v.token, "GET", path, "")["data"].(map[string]any)["email_enabled"]
	}
	require.Equal(t, true, prefs())
	v.call(http.StatusBadRequest, v.token, "PUT", path, `{}`)
	v.call(http.StatusBadRequest, v.token, "PUT", path, `{"email_enabled":"no"}`)
	v.call(http.StatusForbidden, v.admin("SUPER_ADMIN"), "PUT", path, `{"email_enabled":false}`)
	require.Equal(t, true, prefs())

	v.call(http.StatusOK, v.token, "PUT", path, `{"email_enabled":false}`)
	require.Equal(t, false, prefs())
	require.NoError(t, v.process(v.notice(contracts.NoticeCommissionReleased)))
	require.Zero(t, v.sent())
	require.Len(t, v.inbox(), 1)

	require.NoError(t, v.process(v.notice(contracts.NoticePayoutWallet)))
	require.Equal(t, 1, v.sent(), "a security notice ignores the preference")

	v.call(http.StatusOK, v.token, "PUT", path, `{"email_enabled":true}`)
	require.NoError(t, v.process(v.notice(contracts.NoticeCommissionReleased)))
	require.Equal(t, 2, v.sent())
}

func TestPG_MemberNoticeSwitchedOffByAdmin(t *testing.T) {
	v := newNoticeEnv(t)
	super := v.admin("SUPER_ADMIN")
	v.call(http.StatusOK, super, "PUT", "/admin/emails/templates/MEMBER_NOTICE/enabled", `{"enabled":false}`)
	require.NoError(t, v.process(v.notice(contracts.NoticeRateChanged)))
	require.Zero(t, v.sent())
	require.Len(t, v.inbox(), 1)
	require.Len(t, v.logs(super, "status=SKIPPED&template=MEMBER_NOTICE"), 1)

	require.NoError(t, v.process(v.notice(contracts.NoticeWalletFrozen)))
	require.Equal(t, 1, v.sent())
	v.call(http.StatusConflict, super, "PUT", "/admin/emails/templates/INVOICE_ISSUED/enabled", `{"enabled":false}`)
}

func TestPG_MemberNoticeAddress(t *testing.T) {
	v := newNoticeEnv(t)
	v.exec(`UPDATE tenant_users SET contact_email = 'new@z.test' WHERE id = $1`, v.member)
	require.NoError(t, v.process(v.notice(contracts.NoticeKYC)))
	require.Equal(t, "new@z.test", v.last().To)
	require.Len(t, v.inbox(), 1)

	e := v.notice(contracts.NoticeContactEmail)
	e.Recipient = "previous@z.test"
	require.NoError(t, v.process(e))
	require.Equal(t, "previous@z.test", v.last().To)
	require.Len(t, v.inbox(), 1, "a notice for another address is not shown in the app")
}

func TestPG_UndeliverableMemberNoticeIsPermanent(t *testing.T) {
	v := newNoticeEnv(t)
	stranger := v.notice(contracts.NoticeKYC)
	stranger.Data["tenant_id"] = uuid.NewString()
	require.ErrorIs(t, v.process(stranger), service.ErrPermanent)
	require.Empty(t, v.inbox())

	v.mail.SetSimulateError(fmt.Errorf("rcpt: %w", sender.ErrRecipientRefused))
	require.ErrorIs(t, v.process(v.notice(contracts.NoticeKYC)), service.ErrPermanent)

	v.mail.SetSimulateError(errors.New("452 mailbox full"))
	old := v.notice(contracts.NoticeKYC)
	old.CreatedAt = time.Now().Add(-25 * time.Hour).UTC().Format(time.RFC3339)
	require.ErrorIs(t, v.process(old), service.ErrPermanent, "one mailbox must not hold back the member's later notices for days")

	v.mail.SetSimulateError(nil)
	v.exec(`UPDATE tenant_users SET contact_email = 'not an address' WHERE id = $1`, v.member)
	require.ErrorIs(t, v.process(v.notice(contracts.NoticeKYC)), service.ErrPermanent)
	require.Zero(t, v.sent())
	require.Len(t, v.inbox(), 3, "every notice stays readable in the app")
}

// A client the broker placed who never signed in has only a placeholder address.
func TestPG_NothingIsEmailedToUnclaimedMembers(t *testing.T) {
	v := newNoticeEnv(t)
	placeholder := contracts.UnclaimedEmail(v.member)
	v.exec(`UPDATE users SET email = $2 WHERE id = (SELECT user_id FROM tenant_users WHERE id = $1)`, v.member, placeholder)
	require.NoError(t, v.process(v.notice(contracts.NoticeBranchMoved)))
	require.NoError(t, v.process(v.notice(contracts.NoticeWalletFrozen)), "not even a security notice")
	require.Len(t, v.inbox(), 2)

	direct := v.notice(contracts.NoticeKYC)
	direct.Channel, direct.Recipient = contracts.ChannelEmail, " "+placeholder
	require.NoError(t, v.process(direct), "an event nobody can receive is settled, not retried")
	require.Len(t, v.inbox(), 3)
	require.Zero(t, v.sent())
	require.Empty(t, v.logs(v.admin("SUPER_ADMIN"), "q="+v.member.String()), "no failed email in the history")

	v.exec(`UPDATE tenant_users SET contact_email = 'claimed@z.test' WHERE id = $1`, v.member)
	require.NoError(t, v.process(v.notice(contracts.NoticeBranchMoved)))
	require.Equal(t, "claimed@z.test", v.last().To)
}

func TestPG_InvoiceEmail(t *testing.T) {
	v := newNoticeEnv(t)
	require.NoError(t, v.process(contracts.NotificationEvent{
		ID: uuid.NewString(), Channel: contracts.ChannelEmail, Template: "INVOICE_ISSUED", Recipient: "billing@broker.test",
		Data: map[string]any{"number": "INV-7", "period": "11/2026", "total_usd": "499.00", "due_at": "15/12/2026", "lines_text": "Gói Pro: 399.00\nVượt mức: 100.00"},
	}))
	m := v.last()
	require.Equal(t, "Hóa đơn INV-7 kỳ 11/2026 - Zentrix", m.Subject)
	for _, want := range []string{"499.00 USD", "15/12/2026", "Gói Pro: 399.00", "Vượt mức: 100.00"} {
		require.Contains(t, m.TextBody, want)
	}
}
