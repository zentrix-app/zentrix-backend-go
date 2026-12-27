package http

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/template"
)

const inboxPageSize = 20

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

// HealthCheck handles GET /health
// @Summary Notification Service Health
// @Description Health check and service readiness probe for the notification service. Served at /health, without the /api/v1 prefix.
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
	Channel   string         `json:"channel,omitempty" example:"EMAIL" enums:"EMAIL,TELEGRAM,DISCORD,WEBHOOK,ADMIN_ALERT"`
	Recipient string         `json:"recipient,omitempty" example:"trader@example.com"`
	Subject   string         `json:"subject,omitempty" example:"Test Notification"`
	Template  string         `json:"template,omitempty" example:"WALLET_OTP" enums:"LOGIN_CODE,WALLET_OTP,PAYOUT_RECEIPT,MEMBER_NOTICE,INVOICE_ISSUED,ADMIN_ALERT"`
	Data      map[string]any `json:"data,omitempty"`
}

// SendTestNotification handles POST /api/v1/notifications/test-send
// @Summary Send Test Notification (SUPER_ADMIN)
// @Description Dispatch a test notification via Email (SMTP or Mock), Telegram (Bot API or Mock) or the admin alert webhook. The channel defaults to EMAIL, which needs a recipient.
// @Tags Notifications
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param payload body TestSendRequest true "Notification test send payload"
// @Success 200 {object} response.ResponseModel{data=entity.TestSendResponse} "test notification sent successfully"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 401 {object} response.ResponseModel "Admin token required"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /notifications/test-send [post]
func (h *NotificationHandler) SendTestNotification(c echo.Context) error {
	var req TestSendRequest
	if err := c.Bind(&req); err != nil {
		return response.BadRequest(c, "invalid JSON payload")
	}

	if req.Data == nil {
		req.Data = make(map[string]any)
	}

	// Determine notification channel (default to EMAIL if unspecified)
	channelStr := strings.ToUpper(strings.TrimSpace(req.Channel))
	if channelStr == "" {
		channelStr = string(contracts.ChannelEmail)
	}

	var channel contracts.Channel
	var templateID contracts.TemplateID
	var recipient string
	var provider string

	switch contracts.Channel(channelStr) {
	case contracts.ChannelEmail:
		channel = contracts.ChannelEmail
		recipient = strings.TrimSpace(req.Recipient)
		if recipient == "" {
			return response.BadRequest(c, "recipient email is required")
		}

		templateID = contracts.TemplateID(req.Template)
		if templateID == "" {
			templateID = contracts.TemplateWalletOtp
		}

		if templateID == contracts.TemplateWalletOtp {
			if _, ok := req.Data["otp_code"]; !ok {
				if _, ok2 := req.Data["otp"]; !ok2 {
					req.Data["otp_code"] = "888999"
				}
			}
			if _, ok := req.Data["expired_minutes"]; !ok {
				req.Data["expired_minutes"] = 15
			}
		}
		provider = h.emailProvider

	case contracts.ChannelTelegram, contracts.ChannelDiscord, contracts.ChannelWebhook, contracts.ChannelAdminAlert:
		channel = contracts.Channel(channelStr)
		recipient = strings.TrimSpace(req.Recipient)
		if recipient == "" {
			// Fallback to admin-alert-group which resolves to configured adminChatID / webhook in service
			recipient = "admin-alert-group"
		}

		templateID = contracts.TemplateID(req.Template)
		if templateID == "" {
			templateID = contracts.TemplateAdminAlert
		}

		if templateID == contracts.TemplateAdminAlert {
			if _, ok := req.Data["reason"]; !ok {
				req.Data["reason"] = "Test admin alert from test-send endpoint"
			}
			if _, ok := req.Data["severity"]; !ok {
				req.Data["severity"] = "HIGH"
			}
		}
		provider = strings.ToLower(string(channel))

	default:
		return response.BadRequest(c, fmt.Sprintf("unsupported notification channel: %s", req.Channel))
	}

	event := &contracts.NotificationEvent{
		ID:        uuid.New().String(),
		Channel:   channel,
		Template:  templateID,
		Recipient: recipient,
		Subject:   req.Subject,
		Data:      req.Data,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}

	if err := h.notifSvc.ProcessNotification(c.Request().Context(), event); err != nil {
		if h.log != nil {
			h.log.WithContext(c.Request().Context()).Error("failed to process test notification",
				logger.String("channel", string(channel)),
				logger.String("recipient", recipient),
				logger.Error(err),
			)
		}
		return response.InternalError(c, "failed to send test notification", err)
	}

	return response.Success(c, http.StatusOK, "test notification sent successfully", entity.TestSendResponse{
		Channel:   channel,
		Recipient: recipient,
		Template:  templateID,
		Provider:  provider,
	})
}

// PreviewRequest defines the payload for template rendering preview.
type PreviewRequest struct {
	Template string         `json:"template" example:"WALLET_OTP" enums:"LOGIN_CODE,WALLET_OTP,PAYOUT_RECEIPT,MEMBER_NOTICE,INVOICE_ISSUED,ADMIN_ALERT"`
	Data     map[string]any `json:"data,omitempty"`
}

// PreviewTemplate handles POST /api/v1/notifications/preview
// @Summary Preview Rendered Notification Template
// @Description Render and preview HTML and plain text email content or Telegram HTML for a given template and dataset.
// @Tags Notifications
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param payload body PreviewRequest true "Template preview payload"
// @Success 200 {object} response.ResponseModel{data=entity.PreviewResponse} "template preview rendered"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 401 {object} response.ResponseModel "Admin token required"
// @Failure 403 {object} response.ResponseModel "Forbidden - admin access required"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /notifications/preview [post]
func (h *NotificationHandler) PreviewTemplate(c echo.Context) error {
	var req PreviewRequest
	if err := c.Bind(&req); err != nil {
		return response.BadRequest(c, "invalid JSON payload")
	}

	if req.Data == nil {
		req.Data = make(map[string]any)
	}

	templateID := contracts.TemplateID(req.Template)
	if templateID == "" {
		return response.BadRequest(c, "template is required")
	}

	var preview entity.PreviewResponse

	if templateID == contracts.TemplateAdminAlert {
		alert, err := template.RenderAdminAlert(req.Data)
		if err != nil {
			return response.BadRequest(c, "failed to render template: "+err.Error())
		}
		preview = entity.PreviewResponse{
			Subject:      alert.Subject,
			HTMLBody:     alert.HTMLBody,
			TelegramHTML: alert.TelegramHTML,
			TextBody:     alert.TextBody,
		}
	} else {
		rendered, err := h.notifSvc.RenderPreview(templateID, req.Data)
		if err != nil {
			return response.BadRequest(c, "failed to render template: "+err.Error())
		}
		preview = entity.PreviewResponse{
			Subject:  rendered.Subject,
			HTMLBody: rendered.HTMLBody,
			TextBody: rendered.TextBody,
		}
	}

	return response.Success(c, http.StatusOK, "template preview rendered", preview)
}

// ListNotifications handles GET /api/v1/notifications; only admins may pick the inbox via query params.
// @Summary List Notifications
// @Description The 20 newest notifications. Members always get their own inbox; admins must name the member with tenantId and tenantUserId.
// @Tags Notifications
// @Produce json
// @Security BearerAuth
// @Param tenantId query string false "Tenant ID, required for admins and ignored for members"
// @Param tenantUserId query string false "Member ID, required for admins and ignored for members"
// @Success 200 {object} response.ResponseModel{data=[]entity.UserNotification} "notifications retrieved"
// @Failure 400 {object} response.ResponseModel "Admin caller without valid tenantId and tenantUserId"
// @Failure 401 {object} response.ResponseModel "Authentication required"
// @Failure 403 {object} response.ResponseModel "Tenant outside the admin's scope, or account suspended"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /notifications [get]
func (h *NotificationHandler) ListNotifications(c echo.Context) error {
	caller, _ := c.Get(middleware.LocalsCaller).(*security.CallerClaims)
	var tenantID, tenantUserID uuid.UUID
	if caller != nil && caller.IsAdmin {
		var errT, errU error
		tenantID, errT = uuid.Parse(c.QueryParam("tenantId"))
		tenantUserID, errU = uuid.Parse(c.QueryParam("tenantUserId"))
		if errT != nil || errU != nil || tenantID == uuid.Nil || tenantUserID == uuid.Nil {
			return response.BadRequest(c, "tenantId and tenantUserId are required for admin callers")
		}
		if !adminaccess.From(c).CanAccessTenant(tenantID) {
			return response.Forbidden(c, "access denied: tenant outside your scope")
		}
	} else {
		var ok bool
		if tenantID, tenantUserID, ok = callerInbox(caller); !ok {
			return response.Forbidden(c, "token has no tenant membership")
		}
	}

	list, err := h.notifSvc.ListNotifications(c.Request().Context(), tenantID, tenantUserID, inboxPageSize, 0)
	if err != nil {
		return response.InternalError(c, "failed to list notifications", err)
	}

	return response.Success(c, http.StatusOK, "notifications retrieved", list)
}

// MarkAsRead handles PATCH /api/v1/notifications/:id/read
// @Summary Mark One Notification As Read
// @Description Members only. An id that is not in the caller's inbox changes nothing and also returns 200.
// @Tags Notifications
// @Produce json
// @Security BearerAuth
// @Param id path string true "Notification ID"
// @Success 200 {object} response.ResponseModel{data=object{id=string,status=string}} "notification marked as read"
// @Failure 400 {object} response.ResponseModel "Invalid notification id"
// @Failure 401 {object} response.ResponseModel "Member token required"
// @Failure 403 {object} response.ResponseModel "Members only, or account suspended"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /notifications/{id}/read [patch]
func (h *NotificationHandler) MarkAsRead(c echo.Context) error {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return response.BadRequest(c, "invalid notification id")
	}

	caller, _ := c.Get(middleware.LocalsCaller).(*security.CallerClaims)
	tenantID, tenantUserID, ok := callerInbox(caller)
	if !ok {
		return response.Forbidden(c, "token has no tenant membership")
	}

	if err := h.notifSvc.MarkAsRead(c.Request().Context(), tenantID, tenantUserID, id); err != nil {
		return response.InternalError(c, "failed to mark notification as read", err)
	}

	return response.Success(c, http.StatusOK, "notification marked as read", echo.Map{"id": id, "status": "READ"})
}

// MarkAllAsRead handles POST /api/v1/notifications/read-all
// @Summary Mark All My Notifications As Read
// @Tags Notifications
// @Produce json
// @Security BearerAuth
// @Success 200 {object} response.ResponseModel{data=object{status=string}} "all notifications marked as read"
// @Failure 401 {object} response.ResponseModel "Member token required"
// @Failure 403 {object} response.ResponseModel "Members only, or account suspended"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /notifications/read-all [post]
func (h *NotificationHandler) MarkAllAsRead(c echo.Context) error {
	caller, _ := c.Get(middleware.LocalsCaller).(*security.CallerClaims)
	tenantID, tenantUserID, ok := callerInbox(caller)
	if !ok {
		return response.Forbidden(c, "token has no tenant membership")
	}

	if err := h.notifSvc.MarkAllAsRead(c.Request().Context(), tenantID, tenantUserID); err != nil {
		return response.InternalError(c, "failed to mark all notifications as read", err)
	}

	return response.Success(c, http.StatusOK, "all notifications marked as read", echo.Map{"status": "READ"})
}

// UpdatePreferencesRequest is the member's email choice.
type UpdatePreferencesRequest struct {
	EmailEnabled *bool `json:"email_enabled" example:"false"`
}

// GetPreferences handles GET /api/v1/notifications/preferences
// @Summary Get My Notification Preferences
// @Tags Notifications
// @Produce json
// @Security BearerAuth
// @Success 200 {object} response.ResponseModel{data=entity.NotificationPreferences} "notification preferences"
// @Failure 401 {object} response.ResponseModel "Member token required"
// @Failure 403 {object} response.ResponseModel "Members only, or account suspended"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /notifications/preferences [get]
func (h *NotificationHandler) GetPreferences(c echo.Context) error {
	caller, _ := c.Get(middleware.LocalsCaller).(*security.CallerClaims)
	tenantID, tenantUserID, ok := callerInbox(caller)
	if !ok {
		return response.Forbidden(c, "token has no tenant membership")
	}
	prefs, err := h.notifSvc.Preferences(c.Request().Context(), tenantID, tenantUserID)
	if err != nil {
		return response.InternalError(c, "failed to read notification preferences", err)
	}
	return response.Success(c, http.StatusOK, "notification preferences", prefs)
}

// UpdatePreferences handles PUT /api/v1/notifications/preferences
// @Summary Update My Notification Preferences
// @Description Turns notice emails on or off. Security notices are always emailed.
// @Tags Notifications
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param payload body UpdatePreferencesRequest true "Email choice"
// @Success 200 {object} response.ResponseModel{data=entity.NotificationPreferences} "notification preferences saved"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 401 {object} response.ResponseModel "Member token required"
// @Failure 403 {object} response.ResponseModel "Members only, or account suspended"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /notifications/preferences [put]
func (h *NotificationHandler) UpdatePreferences(c echo.Context) error {
	caller, _ := c.Get(middleware.LocalsCaller).(*security.CallerClaims)
	_, tenantUserID, ok := callerInbox(caller)
	if !ok {
		return response.Forbidden(c, "token has no tenant membership")
	}
	var req UpdatePreferencesRequest
	if err := c.Bind(&req); err != nil || req.EmailEnabled == nil {
		return response.BadRequest(c, "email_enabled must be true or false")
	}
	if err := h.notifSvc.SetEmailEnabled(c.Request().Context(), tenantUserID, *req.EmailEnabled); err != nil {
		return response.InternalError(c, "failed to save notification preferences", err)
	}
	return response.Success(c, http.StatusOK, "notification preferences saved", entity.NotificationPreferences{EmailEnabled: *req.EmailEnabled})
}

// callerInbox returns the membership a user token owns; admin tokens own no inbox.
func callerInbox(caller *security.CallerClaims) (uuid.UUID, uuid.UUID, bool) {
	if caller == nil || caller.IsAdmin || caller.TenantID == uuid.Nil || caller.TenantUserID == uuid.Nil {
		return uuid.Nil, uuid.Nil, false
	}
	return caller.TenantID, caller.TenantUserID, true
}
