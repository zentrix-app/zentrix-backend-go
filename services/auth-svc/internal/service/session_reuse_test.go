package service

import (
	"context"
	"testing"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
)

// endGrace drops the grace marker, as if refreshReuseGrace had passed.
func (f *refreshFixture) endGrace(t *testing.T, token string) {
	t.Helper()
	claims, err := f.keys.Verifier.ParseRefreshToken(token)
	if err != nil {
		t.Fatal(err)
	}
	store := f.svc.tokenStore.(*InMemoryTokenStore)
	store.mu.Lock()
	delete(store.tokens, HashToken(refreshGracePrefix+claims.ID))
	store.mu.Unlock()
}

func TestRefreshReuseEndsSession(t *testing.T) {
	ctx := context.Background()
	for name, first := range map[string]func(*refreshFixture, *testing.T) string{
		"user": (*refreshFixture).userRefresh,
		"admin": func(f *refreshFixture, t *testing.T) string {
			tok, err := f.keys.Signer.GenerateAdminRefreshToken(f.admin.ID.String(), f.admin.Role)
			if err != nil {
				t.Fatal(err)
			}
			return tok
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRefreshFixture(t)
			refresh := func(tok string) (string, error) {
				res, err := f.svc.RefreshToken(ctx, &dto.RefreshTokenRequest{RefreshToken: tok})
				if err != nil {
					return "", err
				}
				return res.RefreshToken, nil
			}
			must := func(tok string) string {
				t.Helper()
				next, err := refresh(tok)
				if err != nil {
					t.Fatal(err)
				}
				return next
			}
			stolen := first(f, t)
			other := first(f, t)
			second := must(stolen)

			// A second tab sending the same token right away loses, but nobody is logged out.
			_, err := refresh(stolen)
			wantErr(t, err, ErrUnauthorized)
			third := must(second)

			// The stolen token comes back later: every descendant dies, other sessions do not.
			f.endGrace(t, stolen)
			_, err = refresh(stolen)
			wantErr(t, err, ErrUnauthorized)
			_, err = refresh(third)
			wantErr(t, err, ErrUnauthorized)
			must(other)
		})
	}
}

func TestLogoutEndsRotatedDescendants(t *testing.T) {
	f, ctx := newRefreshFixture(t), context.Background()
	old := f.userRefresh(t)
	res, err := f.svc.RefreshToken(ctx, &dto.RefreshTokenRequest{RefreshToken: old})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Logout(ctx, &dto.LogoutRequest{RefreshToken: old}); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.RefreshToken(ctx, &dto.RefreshTokenRequest{RefreshToken: res.RefreshToken})
	wantErr(t, err, ErrUnauthorized)
}

func TestAccessTokenCarriesNoSessionID(t *testing.T) {
	f := newRefreshFixture(t)
	tok, err := f.keys.Signer.GenerateAccessToken(security.UserTokenClaims{UserID: 1, TenantID: exness, TenantUserID: f.membership.ID, Role: entity.RoleF2, SessionID: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if claims, _ := f.keys.Verifier.ParseClaims(tok); claims["sid"] != nil {
		t.Fatal("access token carries sid")
	}
}
