package http

import (
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/domain"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/template"
)

type NotificationHandler struct {
	notifSvc      service.NotificationService
	emailProvider string
	logger        logger.Logger
}

func NewNotificationHandler(svc service.NotificationService, provider string, log logger.Logger) *NotificationHandler {
	return &NotificationHandler{
		notifSvc:      svc,
		emailProvider: provider,
		logger:        log,
	}
}

// HealthCheck handles GET /health and /api/v1/notifications/health
// @Summary Notification Service Health
// @Description Health check and service readiness probe for the notification service
// @Tags System
// @Produce json
// @Success 200 {object} response.ResponseModel{data=domain.NotificationHealthResponse} "notification service is healthy"
// @Router /health [get]
func (h *NotificationHandler) HealthCheck(c *fiber.Ctx) error {
	return response.Success(c, fiber.StatusOK, "notification service is healthy", fiber.Map{
		"service":   "notification-svc",
		"status":    "UP",
		"timestamp": time.Now().UTC().Format(time.RFC3339),
		"provider":  h.emailProvider,
	})
}

// TestSendRequest defines the payload for testing notification dispatch.
type TestSendRequest struct {
	Recipient string                 `json:"recipient" example:"trader@example.com"`
	Subject   string                 `json:"subject,omitempty" example:"Test Notification"`
	Template  string                 `json:"template,omitempty" example:"WALLET_OTP" enums:"WALLET_OTP,PAYOUT_RECEIPT,ADMIN_ALERT"`
	Data      map[string]interface{} `json:"data,omitempty"`
}

// SendTestEmail handles POST /api/v1/notifications/test-send
// @Summary Send Test Notification Email
// @Description Dispatch a test email directly via the configured email provider (SMTP or Mock).
// @Tags Notifications
// @Accept json
// @Produce json
// @Param payload body TestSendRequest true "Notification test send payload"
// @Success 200 {object} response.ResponseModel{data=domain.TestSendResponse} "test email sent successfully"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /notifications/test-send [post]
func (h *NotificationHandler) SendTestEmail(c *fiber.Ctx) error {
	var req TestSendRequest
	if err := c.BodyParser(&req); err != nil {
		return response.BadRequest(c, "invalid JSON payload")
	}

	if req.Recipient == "" {
		return response.BadRequest(c, "recipient email is required")
	}

	if req.Data == nil {
		req.Data = make(map[string]interface{})
	}

	templateID := domain.TemplateID(req.Template)
	if templateID == "" {
		templateID = domain.TemplateWalletOtp
		if _, ok := req.Data["otp_code"]; !ok {
			req.Data["otp_code"] = "888999"
			req.Data["expired_minutes"] = 15
		}
	}

	event := &domain.NotificationEvent{
		ID:        uuid.New().String(),
		Channel:   domain.ChannelEmail,
		Template:  templateID,
		Recipient: req.Recipient,
		Subject:   req.Subject,
		Data:      req.Data,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}

	if err := h.notifSvc.ProcessNotification(c.UserContext(), event); err != nil {
		return response.InternalError(c, "failed to send test email", err)
	}

	return response.Success(c, fiber.StatusOK, "test email sent successfully", fiber.Map{
		"recipient": req.Recipient,
		"template":  templateID,
		"provider":  h.emailProvider,
	})
}

// PreviewRequest defines the payload for template rendering preview.
type PreviewRequest struct {
	Template string                 `json:"template" example:"WALLET_OTP" enums:"WALLET_OTP,PAYOUT_RECEIPT,ADMIN_ALERT"`
	Data     map[string]interface{} `json:"data,omitempty"`
}

// PreviewTemplate handles POST /api/v1/notifications/preview
// @Summary Preview Rendered Email Template
// @Description Render and preview HTML and plain text email content for a given template and dataset.
// @Tags Notifications
// @Accept json
// @Produce json
// @Param payload body PreviewRequest true "Template preview payload"
// @Success 200 {object} response.ResponseModel{data=template.RenderedEmail} "template preview rendered"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /notifications/preview [post]
func (h *NotificationHandler) PreviewTemplate(c *fiber.Ctx) error {
	var req PreviewRequest
	if err := c.BodyParser(&req); err != nil {
		return response.BadRequest(c, "invalid JSON payload")
	}

	if req.Data == nil {
		req.Data = make(map[string]interface{})
	}

	var rendered *template.RenderedEmail
	var err error
	rendered, err = h.notifSvc.RenderPreview(domain.TemplateID(req.Template), req.Data)
	if err != nil {
		return response.BadRequest(c, "failed to render template: "+err.Error())
	}

	return response.Success(c, fiber.StatusOK, "template preview rendered", rendered)
}
