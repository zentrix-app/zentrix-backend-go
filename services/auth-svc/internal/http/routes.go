package http

import (
	"net/http"

	"github.com/labstack/echo/v4"
	echoSwagger "github.com/swaggo/echo-swagger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	_ "github.com/zentrix-app/zentrix-backend-go/services/auth-svc/docs"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/middleware"
)

// Handlers aggregates all HTTP handlers for route registration.
type Handlers struct {
	AuthHandler *AuthHandler
	// AdminHandler may be nil in tests, which leaves its routes unmounted.
	AdminHandler *AdminHandler
}

// SetupRoutes registers production API routes under /api/v1 and metrics; userAccess is useraccess.Middleware.
func SetupRoutes(e *echo.Echo, handlers Handlers, metrics *telemetry.Metrics, jwtManager *security.JWTManager, userAccess echo.MiddlewareFunc) {
	e.GET("/swagger/auth", func(c echo.Context) error {
		return c.Redirect(http.StatusMovedPermanently, "/swagger/auth/index.html")
	})
	e.GET("/swagger/auth/*", echoSwagger.EchoWrapHandler(echoSwagger.InstanceName("auth")))
	e.GET("/health", healthCheck)
	if metrics != nil {
		e.GET("/metrics", metrics.Handler)
	}
	e.GET("/.well-known/jwks.json", jwksHandler(jwtManager))

	v1 := e.Group("/api/v1")
	auth := v1.Group("/auth")
	auth.POST("/login", handlers.AuthHandler.Login)
	auth.POST("/admin/login", handlers.AuthHandler.AdminLogin)
	auth.POST("/sso/authorize", handlers.AuthHandler.SSOAuthorize)
	auth.POST("/sso/callback", handlers.AuthHandler.SSOLogin)
	auth.POST("/token/refresh", handlers.AuthHandler.RefreshToken)
	auth.POST("/logout", handlers.AuthHandler.Logout)

	protected := auth.Group("", middleware.AuthMiddleware(jwtManager), userAccess)
	protected.GET("/me", handlers.AuthHandler.GetProfile)

	if handlers.AdminHandler != nil {
		handlers.AdminHandler.mount(auth, jwtManager)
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
