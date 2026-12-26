package http

import (
	"net/http"

	"github.com/labstack/echo/v4"
	echoSwagger "github.com/swaggo/echo-swagger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	_ "github.com/zentrix-app/zentrix-backend-go/services/notification-svc/docs"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
)

type Handlers struct {
	NotificationHandler *NotificationHandler
}

// SetupRoutes registers notification routes. test-send is for super admins and preview for admins:
// test-send dispatches emails/alerts to arbitrary addresses/chats (anti-spam protection),
// and preview allows administrative inspection of rendered templates. access is useraccess.Callers.
func SetupRoutes(e *echo.Echo, notifSvc service.NotificationService, emailProvider string, log logger.Logger, jwtManager *security.JWTManager, access echo.MiddlewareFunc) {
	e.GET("/swagger/notification", func(c echo.Context) error {
		return c.Redirect(http.StatusMovedPermanently, "/swagger/notification/index.html")
	})
	e.GET("/swagger/notification/*", echoSwagger.EchoWrapHandler(echoSwagger.InstanceName("notification")))

	handler := NewNotificationHandler(notifSvc, emailProvider, log)

	e.GET("/health", handler.HealthCheck)

	v1 := e.Group("/api/v1")
	notifications := v1.Group("/notifications")

	admin := middleware.RequireAdminToken(jwtManager)
	notifications.POST("/test-send", handler.SendTestNotification, admin, access, adminaccess.RequireSuperAdmin())
	notifications.POST("/preview", handler.PreviewTemplate, admin, access)

	userAuth := middleware.RequireAuth(jwtManager)
	notifications.GET("", handler.ListNotifications, userAuth, access)
	notifications.PATCH("/:id/read", handler.MarkAsRead, userAuth, access)
	notifications.POST("/read-all", handler.MarkAllAsRead, userAuth, access)
	notifications.GET("/preferences", handler.GetPreferences, userAuth, access)
	notifications.PUT("/preferences", handler.UpdatePreferences, userAuth, access)
}
