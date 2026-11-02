package http

import (
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/template"
)

type NotificationHandler struct {
	notifSvc      service.NotificationService
	emailProvider string
	log           logger.Logger
}

func NewNotificationHandler(svc service.NotificationService, provider string, log logger.Logger) *NotificationHandler {
	return &NotificationHandler{
		notifSvc:      svc,
		emailProvider: provider,
		log:           log,
	}
}

// HealthCheck handles GET /health and /api/v1/notifications/health
// @Summary Notification Service Health
// @Description Health check and service readiness probe for the notification service
// @Tags System
// @Produce json
// @Success 200 {object} response.ResponseModel{data=entity.NotificationHealthResponse} "notification service is healthy"
// @Router /health [get]
func (h *NotificationHandler) HealthCheck(c echo.Context) error {
	return response.Success(c, http.StatusOK, "notification service is healthy", entity.NotificationHealthResponse{
		Service:   "notification-svc",
		Status:    "UP",
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Provider:  h.emailProvider,
	})
}

// TestSendRequest defines the payload for testing notification dispatch.
type TestSendRequest struct {
	Recipient string         `json:"recipient" example:"trader@example.com"`
	Subject   string         `json:"subject,omitempty" example:"Test Notification"`
	Template  string         `json:"template,omitempty" example:"WALLET_OTP" enums:"WALLET_OTP,PAYOUT_RECEIPT,ADMIN_ALERT"`
	Data      map[string]any `json:"data,omitempty"`
}

// SendTestEmail handles POST /api/v1/notifications/test-send
// @Summary Send Test Notification Email
// @Description Dispatch a test email directly via the configured email provider (SMTP or Mock).
// @Tags Notifications
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param payload body TestSendRequest true "Notification test send payload"
// @Success 200 {object} response.ResponseModel{data=entity.TestSendResponse} "test email sent successfully"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 401 {object} response.ResponseModel "Admin token required"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /notifications/test-send [post]
func (h *NotificationHandler) SendTestEmail(c echo.Context) error {
	var req TestSendRequest
	if err := c.Bind(&req); err != nil {
		return response.BadRequest(c, "invalid JSON payload")
	}

	if req.Recipient == "" {
		return response.BadRequest(c, "recipient email is required")
	}

	if req.Data == nil {
		req.Data = make(map[string]any)
	}

	templateID := contracts.TemplateID(req.Template)
	if templateID == "" {
		templateID = contracts.TemplateWalletOtp
		if _, ok := req.Data["otp_code"]; !ok {
			req.Data["otp_code"] = "888999"
			req.Data["expired_minutes"] = 15
		}
	}

	event := &contracts.NotificationEvent{
		ID:        uuid.New().String(),
		Channel:   contracts.ChannelEmail,
		Template:  templateID,
		Recipient: req.Recipient,
		Subject:   req.Subject,
		Data:      req.Data,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}

	if err := h.notifSvc.ProcessNotification(c.Request().Context(), event); err != nil {
		return response.InternalError(c, "failed to send test email", err)
	}

	return response.Success(c, http.StatusOK, "test email sent successfully", echo.Map{
		"recipient": req.Recipient,
		"template":  templateID,
		"provider":  h.emailProvider,
	})
}

// PreviewRequest defines the payload for template rendering preview.
type PreviewRequest struct {
	Template string         `json:"template" example:"WALLET_OTP" enums:"WALLET_OTP,PAYOUT_RECEIPT,ADMIN_ALERT"`
	Data     map[string]any `json:"data,omitempty"`
}

// PreviewTemplate handles POST /api/v1/notifications/preview
// @Summary Preview Rendered Email Template
// @Description Render and preview HTML and plain text email content for a given template and dataset.
// @Tags Notifications
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param payload body PreviewRequest true "Template preview payload"
// @Success 200 {object} response.ResponseModel{data=template.RenderedEmail} "template preview rendered"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 401 {object} response.ResponseModel "Admin token required"
// @Router /notifications/preview [post]
func (h *NotificationHandler) PreviewTemplate(c echo.Context) error {
	var req PreviewRequest
	if err := c.Bind(&req); err != nil {
		return response.BadRequest(c, "invalid JSON payload")
	}

	if req.Data == nil {
		req.Data = make(map[string]any)
	}

	var rendered *template.RenderedEmail
	var err error
	rendered, err = h.notifSvc.RenderPreview(contracts.TemplateID(req.Template), req.Data)
	if err != nil {
		return response.BadRequest(c, "failed to render template: "+err.Error())
	}

	return response.Success(c, http.StatusOK, "template preview rendered", rendered)
}
