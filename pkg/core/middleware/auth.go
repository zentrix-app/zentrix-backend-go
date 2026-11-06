package middleware

import (
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

// RequireAdminToken accepts only a valid admin access token. It is meant for
// internal services (payout, notification, broker admin APIs) that no
// trader or IB should ever call. It fails closed when jwtManager is nil.
func RequireAdminToken(jwtManager *security.JWTManager) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			authHeader := c.Request().Header.Get(echo.HeaderAuthorization)
			if authHeader == "" {
				return response.Unauthorized(c, "Authorization header required")
			}
			caller, err := jwtManager.ExtractCaller(authHeader)
			if err != nil {
				return response.Unauthorized(c, "Invalid token")
			}
			if !caller.IsAdmin {
				return response.Forbidden(c, "admin access required")
			}
			c.Set(LocalsCaller, caller)
			ctx := WithCaller(c.Request().Context(), caller)
			c.SetRequest(c.Request().WithContext(ctx))
			return next(c)
		}
	}
}

// RequireAuth accepts any valid user or admin access token. It populates
// the Echo context locals and request context with security.CallerClaims.
// It fails closed when jwtManager is nil.
func RequireAuth(jwtManager *security.JWTManager) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			authHeader := c.Request().Header.Get(echo.HeaderAuthorization)
			if authHeader == "" {
				return response.Unauthorized(c, "Authorization header required")
			}
			caller, err := jwtManager.ExtractCaller(authHeader)
			if err != nil {
				return response.Unauthorized(c, "Invalid token")
			}
			c.Set(LocalsCaller, caller)
			ctx := WithCaller(c.Request().Context(), caller)
			c.SetRequest(c.Request().WithContext(ctx))
			return next(c)
		}
	}
}
