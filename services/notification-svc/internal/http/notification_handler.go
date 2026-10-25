package http

import (
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/domain"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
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
func (h *NotificationHandler) HealthCheck(c *fiber.Ctx) error {
	return response.Success(c, fiber.StatusOK, "notification service is healthy", fiber.Map{
		"service":   "notification-svc",
		"status":    "UP",
		"timestamp": time.Now().UTC().Format(time.RFC3339),
		"provider":  h.emailProvider,
	})
}

type TestSendRequest struct {
	Recipient string                 `json:"recipient"`
	Subject   string                 `json:"subject"`
	Template  string                 `json:"template"` // "WALLET_OTP", "PAYOUT_RECEIPT", or ""
	Data      map[string]interface{} `json:"data"`
}

// SendTestEmail handles POST /api/v1/notifications/test-send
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

type PreviewRequest struct {
	Template string                 `json:"template"`
	Data     map[string]interface{} `json:"data"`
}

// PreviewTemplate handles POST /api/v1/notifications/preview
func (h *NotificationHandler) PreviewTemplate(c *fiber.Ctx) error {
	var req PreviewRequest
	if err := c.BodyParser(&req); err != nil {
		return response.BadRequest(c, "invalid JSON payload")
	}

	if req.Data == nil {
		req.Data = make(map[string]interface{})
	}

	rendered, err := h.notifSvc.RenderPreview(domain.TemplateID(req.Template), req.Data)
	if err != nil {
		return response.BadRequest(c, "failed to render template: "+err.Error())
	}

	return response.Success(c, fiber.StatusOK, "template preview rendered", rendered)
}
