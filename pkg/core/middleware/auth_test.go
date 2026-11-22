package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
)

func TestRequireAdminToken(t *testing.T) {
	keys := jwttest.NewPair(t)
	e := echo.New()
	e.GET("/x", func(c echo.Context) error { return c.NoContent(http.StatusOK) }, middleware.RequireAdminToken(keys.Verifier))
	e.GET("/nil", func(c echo.Context) error { return c.NoContent(http.StatusOK) }, middleware.RequireAdminToken(nil))

	cases := []struct {
		name, path, token string
		want              int
	}{
		{"no token", "/x", "", 401},
		{"garbage", "/x", "garbage", 401},
		{"user token", "/x", keys.UserToken(t), 403},
		{"admin token", "/x", keys.AdminToken(t), 200},
		{"admin token but no verifier configured", "/nil", keys.AdminToken(t), 401},
	}
	for _, tc := range cases {
		req := httptest.NewRequest("GET", tc.path, nil)
		if tc.token != "" {
			req.Header.Set("Authorization", "Bearer "+tc.token)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		resp := rec.Result()
		if resp.StatusCode != tc.want {
			t.Errorf("%s: status %d, want %d", tc.name, resp.StatusCode, tc.want)
		}
	}
}

func TestRequireAuth(t *testing.T) {
	keys := jwttest.NewPair(t)
	e := echo.New()
	e.GET("/auth", func(c echo.Context) error { return c.NoContent(http.StatusOK) }, middleware.RequireAuth(keys.Verifier))
	e.GET("/auth-nil", func(c echo.Context) error { return c.NoContent(http.StatusOK) }, middleware.RequireAuth(nil))

	cases := []struct {
		name, path, token string
		want              int
	}{
		{"no token", "/auth", "", 401},
		{"garbage", "/auth", "garbage", 401},
		{"user token allowed", "/auth", keys.UserToken(t), 200},
		{"admin token allowed", "/auth", keys.AdminToken(t), 200},
		{"token but no verifier configured", "/auth-nil", keys.UserToken(t), 401},
	}
	for _, tc := range cases {
		req := httptest.NewRequest("GET", tc.path, nil)
		if tc.token != "" {
			req.Header.Set("Authorization", "Bearer "+tc.token)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		resp := rec.Result()
		if resp.StatusCode != tc.want {
			t.Errorf("%s: status %d, want %d", tc.name, resp.StatusCode, tc.want)
		}
	}
}
