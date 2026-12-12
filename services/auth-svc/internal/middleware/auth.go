package middleware

import (
	"github.com/labstack/echo/v4"
	coremw "github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

// AuthMiddleware validates the RS256 bearer token via pkg/core/middleware.RequireAuth.
func AuthMiddleware(jwtManager *security.JWTManager) echo.MiddlewareFunc {
	return coremw.RequireAuth(jwtManager)
}
