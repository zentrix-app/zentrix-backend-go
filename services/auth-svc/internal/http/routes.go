package http

import (
	"net/http"

	"github.com/labstack/echo/v4"
	echoSwagger "github.com/swaggo/echo-swagger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	_ "github.com/zentrix-app/zentrix-backend-go/services/auth-svc/docs"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/middleware"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
)

// Handlers aggregates all HTTP handlers for route registration.
type Handlers struct {
	AuthHandler *AuthHandler
}

// SetupRoutes registers production API routes under /api/v1 and metrics.
func SetupRoutes(e *echo.Echo, handlers Handlers, metrics *telemetry.Metrics, jwtManager *security.JWTManager) {
	if handlers.AuthHandler != nil && handlers.AuthHandler.jwtManager == nil {
		handlers.AuthHandler.WithJWTManager(jwtManager)
	}

	e.GET("/swagger", func(c echo.Context) error {
		return c.Redirect(http.StatusMovedPermanently, "/swagger/index.html")
	})
	e.GET("/swagger/*", echoSwagger.WrapHandler)
	e.GET("/health", healthCheck)
	if metrics != nil {
		e.GET("/metrics", metrics.Handler)
	}

	// OIDC Discovery & JWKS
	if handlers.AuthHandler != nil {
		e.GET("/.well-known/jwks.json", handlers.AuthHandler.JWKS)
		e.GET("/.well-known/openid-configuration", handlers.AuthHandler.OpenIDConfiguration)
	}

	api := e.Group("/api/v1")
	api.GET("/health", healthCheck)
	if metrics != nil {
		api.GET("/metrics", metrics.Handler)
	}

	// Auth routes
	if handlers.AuthHandler != nil {
		authGroup := api.Group("/auth")
		authGroup.POST("/login", handlers.AuthHandler.Login)
		authGroup.POST("/admin/login", handlers.AuthHandler.AdminLogin)
		authGroup.POST("/sso/authorize", handlers.AuthHandler.SSOAuthorize)
		authGroup.POST("/sso/callback", handlers.AuthHandler.SSOLogin)
		authGroup.POST("/token/refresh", handlers.AuthHandler.RefreshToken)
		authGroup.POST("/token/revoke", handlers.AuthHandler.RevokeToken)
		authGroup.POST("/logout", handlers.AuthHandler.Logout)
		authGroup.GET("/jwks", handlers.AuthHandler.JWKS)
		authGroup.GET("/.well-known/openid-configuration", handlers.AuthHandler.OpenIDConfiguration)

		protected := authGroup.Group("", middleware.AuthMiddleware(jwtManager))
		protected.GET("/me", handlers.AuthHandler.GetProfile)
	}
}

// healthCheck godoc
// @Summary Auth Service Health
// @Description Health check and service readiness probe for the auth service
// @Tags System
// @Produce json
// @Success 200 {object} response.ResponseModel{data=dto.AuthHealthResponse} "ok"
// @Router /health [get]
func healthCheck(c echo.Context) error {
	return response.Success(c, http.StatusOK, "ok", dto.AuthHealthResponse{
		Service: "auth-svc",
		Status:  "up",
	})
}
