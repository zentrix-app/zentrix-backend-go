package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
)

func TestRefreshAdminAfterSessionCutoff(t *testing.T) {
	f := newRefreshFixture(t)
	ctx := context.Background()
	refresh := func() error {
		tok, err := f.keys.Signer.GenerateAdminRefreshToken(f.admin.ID.String(), f.admin.Role)
		if err != nil {
			t.Fatal(err)
		}
		// A new token store stands for lost Redis data: the cut-off must not depend on it.
		f.svc.tokenStore = NewInMemoryTokenStore()
		_, err = f.svc.RefreshToken(ctx, &dto.RefreshTokenRequest{RefreshToken: tok})
		return err
	}
	cutoff := time.Now()
	f.admin.SessionsRevokedAt = &cutoff
	if err := f.adminRepo.Update(ctx, f.admin); err != nil {
		t.Fatal(err)
	}
	if err := refresh(); time.Now().Unix() == cutoff.Unix() && !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("token from the cut-off second refreshed: %v", err)
	}
	if err := waitPastSessionCutoff(ctx, &cutoff); err != nil {
		t.Fatal(err)
	}
	if err := refresh(); err != nil {
		t.Fatalf("new session refused: %v", err)
	}
}

func TestWaitPastSessionCutoff(t *testing.T) {
	ctx := context.Background()
	old, now, future := time.Now().Add(-time.Hour), time.Now(), time.Now().Add(time.Minute)
	for _, c := range []*time.Time{nil, &old, &now} {
		if err := waitPastSessionCutoff(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	if time.Now().Unix() <= now.Unix() {
		t.Fatal("returned inside the cut-off second")
	}
	if err := waitPastSessionCutoff(ctx, &future); !errors.Is(err, errCutoffAhead) {
		t.Fatalf("got %v", err)
	}
}
