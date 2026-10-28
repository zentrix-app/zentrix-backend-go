package middleware_test

import (
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
)

func TestRequireAdminToken(t *testing.T) {
	keys := jwttest.NewPair(t)
	app := fiber.New()
	app.Get("/x", middleware.RequireAdminToken(keys.Verifier), func(c *fiber.Ctx) error { return c.SendStatus(200) })
	app.Get("/nil", middleware.RequireAdminToken(nil), func(c *fiber.Ctx) error { return c.SendStatus(200) })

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
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != tc.want {
			t.Errorf("%s: status %d, want %d", tc.name, resp.StatusCode, tc.want)
		}
	}
}
