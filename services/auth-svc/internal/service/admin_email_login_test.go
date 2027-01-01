package service

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
)

type codeLogin struct {
	t    *testing.T
	a    *totpAdmin
	svc  AuthService
	sent []contracts.NotificationEvent
}

func newCodeLogin(t *testing.T, emails ...string) *codeLogin {
	l := &codeLogin{t: t, a: newTOTPAdmin(t, entity.AdminStatusActive)}
	if len(emails) == 0 {
		emails = []string{l.a.admin.Email}
	}
	l.svc, _ = l.a.service(t, jwttest.NewPair(t), WithAdminEmailLogin(emails, func(_ context.Context, e contracts.NotificationEvent) error {
		l.sent = append(l.sent, e)
		return nil
	}))
	return l
}

func (l *codeLogin) request(email string) string {
	l.t.Helper()
	res, err := l.svc.RequestAdminLoginCode(context.Background(), &dto.AdminLoginCodeRequest{Email: email, IPAddress: "203.0.113.7"})
	if err != nil {
		l.t.Fatal(err)
	}
	return res.RequestID
}

func (l *codeLogin) lastCode() string { return l.sent[len(l.sent)-1].Data["code"].(string) }

func (l *codeLogin) verify(requestID, code string) error {
	_, err := l.svc.VerifyAdminLoginCode(context.Background(), &dto.AdminLoginVerifyRequest{RequestID: requestID, Code: code})
	return err
}

func TestAdminCodeLogin_WorksOnce(t *testing.T) {
	l := newCodeLogin(t)
	id := l.request("ADMIN@zentrix.com ")
	e := l.sent[0]
	if e.Template != contracts.TemplateLoginCode || e.Channel != contracts.ChannelEmail || e.Recipient != l.a.admin.Email ||
		!regexp.MustCompile(`^\d{8}$`).MatchString(l.lastCode()) {
		t.Fatalf("unexpected email %+v", e)
	}
	res, err := l.svc.VerifyAdminLoginCode(context.Background(), &dto.AdminLoginVerifyRequest{RequestID: id, Code: l.lastCode()})
	if err != nil || res.AdminID != l.a.admin.ID || res.AccessToken == "" || res.RefreshToken == "" {
		t.Fatalf("res %+v, err %v", res, err)
	}
	if err := l.verify(id, l.lastCode()); !errors.Is(err, ErrLoginCodeEnded) {
		t.Fatalf("second use: %v", err)
	}
}

func TestAdminCodeLogin_ParallelUseGivesOneSession(t *testing.T) {
	l := newCodeLogin(t)
	id := l.request(l.a.admin.Email)
	var ok atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if l.verify(id, l.lastCode()) == nil {
				ok.Add(1)
			}
		})
	}
	wg.Wait()
	if ok.Load() != 1 {
		t.Fatalf("%d sessions from one code", ok.Load())
	}
}

func TestAdminCodeLogin_FiveWrongTriesEndOnlyThatCode(t *testing.T) {
	l := newCodeLogin(t)
	id := l.request(l.a.admin.Email)
	good := l.lastCode()
	for range adminMaxFailedAttempts {
		if err := l.verify(id, "x"); !errors.Is(err, ErrLoginCodeWrong) {
			t.Fatal(err)
		}
	}
	if err := l.verify(id, good); !errors.Is(err, ErrLoginCodeEnded) {
		t.Fatalf("right code after five wrong tries: %v", err)
	}
	if err := l.verify(l.request(l.a.admin.Email), l.lastCode()); err != nil {
		t.Fatalf("a new code must still work: %v", err)
	}
}

func TestAdminCodeLogin_CodeBelongsToItsRequest(t *testing.T) {
	l := newCodeLogin(t)
	first := l.request(l.a.admin.Email)
	l.request(l.a.admin.Email)
	if err := l.verify(first, l.lastCode()); !errors.Is(err, ErrLoginCodeWrong) {
		t.Fatal(err)
	}
}

func TestAdminCodeLogin_OthersGetTheSameAnswerButNoEmail(t *testing.T) {
	l := newCodeLogin(t, "listed@zentrix.com") // the stored admin is active but not listed
	for _, email := range []string{l.a.admin.Email, "stranger@zentrix.com"} {
		if id := l.request(email); id == "" || len(l.sent) != 0 {
			t.Fatalf("%s: id %q, %d emails", email, id, len(l.sent))
		}
	}
}

func TestAdminCodeLogin_ForgedOrExpiredRequest(t *testing.T) {
	l := newCodeLogin(t)
	plain, _ := json.Marshal(loginCodeTicket{AdminID: l.a.admin.ID, Code: "12345678", ExpiresAt: time.Now().Add(-time.Second)})
	expired, _ := l.a.cipher.EncryptWithAAD(plain, loginCodeAAD)
	plain, _ = json.Marshal(loginCodeTicket{AdminID: l.a.admin.ID, Code: "12345678", ExpiresAt: time.Now().Add(time.Hour)})
	otherPurpose, _ := l.a.cipher.EncryptWithAAD(plain, []byte("other"))
	for _, id := range []string{"", "junk", expired, otherPurpose} {
		if err := l.verify(id, "12345678"); !errors.Is(err, ErrLoginCodeEnded) {
			t.Fatalf("%q: %v", id, err)
		}
	}
}

func TestAdminCodeLogin_SendsAreLimited(t *testing.T) {
	l := newCodeLogin(t)
	for range loginCodeMaxSends {
		l.request(l.a.admin.Email)
	}
	_, err := l.svc.RequestAdminLoginCode(context.Background(), &dto.AdminLoginCodeRequest{Email: l.a.admin.Email})
	if _, throttled := errors.AsType[*ThrottledError](err); !throttled || len(l.sent) != loginCodeMaxSends {
		t.Fatalf("err %v after %d emails", err, len(l.sent))
	}
}

func TestAdminCodeLogin_ReplacesPasswordLogin(t *testing.T) {
	l := newCodeLogin(t)
	req := &dto.AdminLoginRequest{Email: l.a.admin.Email, Password: l.a.password, TotpCode: l.a.code()}
	if _, err := l.svc.AdminLogin(context.Background(), req); !errors.Is(err, ErrPasswordLoginOff) {
		t.Fatal(err)
	}
	off, _ := l.a.service(t, jwttest.NewPair(t), WithAdminEmailLogin(nil, nil))
	if _, err := off.RequestAdminLoginCode(context.Background(), &dto.AdminLoginCodeRequest{Email: "a@b.c"}); !errors.Is(err, ErrEmailLoginOff) {
		t.Fatal(err)
	}
	if _, err := off.VerifyAdminLoginCode(context.Background(), &dto.AdminLoginVerifyRequest{}); !errors.Is(err, ErrEmailLoginOff) {
		t.Fatal(err)
	}
}
