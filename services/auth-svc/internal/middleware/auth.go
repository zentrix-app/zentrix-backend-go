package middleware

import (
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

// AuthMiddleware validates JWT bearer token and sets userID to context and echo context.
func AuthMiddleware(jwtManager *security.JWTManager) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			authHeader := c.Request().Header.Get(echo.HeaderAuthorization)
			if authHeader == "" {
				return response.Unauthorized(c, "Authorization header required")
			}

			caller, err := jwtManager.ExtractCaller(authHeader)
			if err != nil {
				return response.Unauthorized(c, "Invalid token: "+err.Error())
			}

			c.Set(middleware.LocalsUserID, caller.UserID)
			c.Set("userID", caller.UserID)
			c.Set(middleware.LocalsCaller, caller)
			ctx := middleware.WithUserID(c.Request().Context(), caller.UserID)
			ctx = middleware.WithCaller(ctx, caller)
			c.SetRequest(c.Request().WithContext(ctx))

			return next(c)
		}
	}
}
