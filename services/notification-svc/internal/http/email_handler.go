package http

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/template"
)

const (
	maxEmailBody       = 32 << 10
	defaultLogPageSize = 50
	maxLogPageSize     = 100
	maxLogPage         = 10_000
)

// EmailHandler serves the admin email console and the broker's login emails.
type EmailHandler struct {
	center       *service.EmailCenter
	provider     string
	serviceToken string
	log          logger.Logger
}

// SetupEmailRoutes mounts the console for super admins only, and the broker API when serviceToken is set.
func SetupEmailRoutes(e *echo.Echo, center *service.EmailCenter, provider, serviceToken string, log logger.Logger, jwt *security.JWTManager, access echo.MiddlewareFunc) {
	h := &EmailHandler{center: center, provider: provider, serviceToken: serviceToken, log: log}
	super := []echo.MiddlewareFunc{middleware.RequireAdminToken(jwt), access, adminaccess.RequireSuperAdmin()}
	const base = "/api/v1/admin/emails"
	e.GET(base+"/templates", h.templates, super...)
	e.PUT(base+"/templates/:key/content", h.saveContent, super...)
	e.DELETE(base+"/templates/:key/content", h.resetContent, super...)
	e.PUT(base+"/templates/:key/enabled", h.setEnabled, super...)
	e.POST(base+"/templates/:key/preview", h.preview, super...)
	e.POST(base+"/templates/:key/test", h.test, super...)
	e.GET(base+"/logs", h.logs, super...)
	e.POST(base+"/logs/:id/resend", h.resend, super...)
	e.GET(base+"/settings", h.settings, super...)
	e.PUT(base+"/settings", h.saveSettings, super...)

	const broker = "/api/v1/notifications/service"
	e.GET(broker+"/templates/:key", h.brokerTemplate, h.requireService)
	e.POST(broker+"/logs", h.brokerLog, h.requireService)
}

func (h *EmailHandler) requireService(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		if h.serviceToken == "" {
			return response.NotFound(c, "not found")
		}
		got := sha256.Sum256([]byte(strings.TrimPrefix(c.Request().Header.Get("Authorization"), "Bearer ")))
		want := sha256.Sum256([]byte(h.serviceToken))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			return response.Unauthorized(c, "invalid service token")
		}
		return next(c)
	}
}

func (h *EmailHandler) fail(c echo.Context, err error) error {
	switch {
	case errors.Is(err, service.ErrEmailUnknown), errors.Is(err, repository.ErrEmailLogNotFound):
		return response.NotFound(c, err.Error())
	case errors.Is(err, template.ErrContent), errors.Is(err, service.ErrEmailInvalid):
		return response.BadRequest(c, err.Error())
	case errors.Is(err, service.ErrEmailRequired), errors.Is(err, service.ErrEmailNotResendable):
		return response.Conflict(c, err.Error())
	case errors.Is(err, service.ErrEmailQuota):
		return response.TooManyRequests(c, err.Error())
	}
	return response.InternalError(c, "email request failed", err)
}

// failSend reports a refused delivery; the reason is in the history.
func (h *EmailHandler) failSend(c echo.Context, err error) error {
	if h.known(err) {
		return h.fail(c, err)
	}
	h.log.WithContext(c.Request().Context()).Warn("email sent by an admin failed", logger.Error(err))
	return response.UnprocessableEntity(c, "máy chủ email từ chối, xem lý do trong lịch sử gửi")
}

func (h *EmailHandler) known(err error) bool {
	for _, target := range []error{service.ErrEmailUnknown, repository.ErrEmailLogNotFound, template.ErrContent,
		service.ErrEmailInvalid, service.ErrEmailNotResendable, service.ErrEmailQuota} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

func (h *EmailHandler) done(c echo.Context, data any, err error) error {
	if err != nil {
		return h.fail(c, err)
	}
	return response.Success(c, http.StatusOK, "ok", data)
}

func bind(c echo.Context, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(c.Response(), c.Request().Body, maxEmailBody))
	if dec.Decode(dst) != nil {
		return service.ErrEmailInvalid
	}
	return nil
}

func admin(c echo.Context) uuid.UUID { return adminaccess.From(c).AdminID }

// templates godoc
// @Summary List email templates (SUPER_ADMIN)
// @Description Every email with its current and default text, its variables and whether it can be switched off (required is false).
// @Tags Email Admin
// @Produce json
// @Security BearerAuth
// @Success 200 {object} response.ResponseModel{data=[]entity.EmailTemplateView}
// @Failure 401 {object} response.ResponseModel "Admin token required"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /admin/emails/templates [get]
func (h *EmailHandler) templates(c echo.Context) error {
	list, err := h.center.Templates(c.Request().Context())
	return h.done(c, list, err)
}

// saveContent godoc
// @Summary Replace the text of an email (SUPER_ADMIN)
// @Description All four fields are saved together. Placeholders are variable names in double curly braces and must be variables of this template.
// @Tags Email Admin
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param key path string true "Template key" example(PAYOUT_RECEIPT)
// @Param request body template.Content true "New text"
// @Success 200 {object} response.ResponseModel
// @Failure 400 {object} response.ResponseModel "Empty or too long field, or unknown variable"
// @Failure 401 {object} response.ResponseModel "Admin token required"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "Unknown template key"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /admin/emails/templates/{key}/content [put]
func (h *EmailHandler) saveContent(c echo.Context) error {
	var body template.Content
	if err := bind(c, &body); err != nil {
		return h.fail(c, err)
	}
	return h.done(c, nil, h.center.SaveContent(c.Request().Context(), admin(c), c.Param("key"), &body))
}

// resetContent godoc
// @Summary Restore the default text of an email (SUPER_ADMIN)
// @Tags Email Admin
// @Produce json
// @Security BearerAuth
// @Param key path string true "Template key" example(PAYOUT_RECEIPT)
// @Success 200 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel "Admin token required"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "Unknown template key"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /admin/emails/templates/{key}/content [delete]
func (h *EmailHandler) resetContent(c echo.Context) error {
	return h.done(c, nil, h.center.SaveContent(c.Request().Context(), admin(c), c.Param("key"), nil))
}

type setEnabledRequest struct {
	Enabled *bool `json:"enabled"`
}

// setEnabled godoc
// @Summary Switch an email on or off (SUPER_ADMIN)
// @Description Required emails cannot be switched off. With MEMBER_NOTICE off, security notices are still emailed.
// @Tags Email Admin
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param key path string true "Template key" example(PAYOUT_RECEIPT)
// @Param request body setEnabledRequest true "Switch"
// @Success 200 {object} response.ResponseModel
// @Failure 400 {object} response.ResponseModel "enabled is missing"
// @Failure 401 {object} response.ResponseModel "Admin token required"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "Unknown template key"
// @Failure 409 {object} response.ResponseModel "Required email"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /admin/emails/templates/{key}/enabled [put]
func (h *EmailHandler) setEnabled(c echo.Context) error {
	var body setEnabledRequest
	if err := bind(c, &body); err != nil || body.Enabled == nil {
		return h.fail(c, service.ErrEmailInvalid)
	}
	return h.done(c, nil, h.center.SetEnabled(c.Request().Context(), admin(c), c.Param("key"), *body.Enabled))
}

// preview godoc
// @Summary Preview unsaved email text (SUPER_ADMIN)
// @Description Renders the text with sample data. Nothing is saved or sent.
// @Tags Email Admin
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param key path string true "Template key" example(PAYOUT_RECEIPT)
// @Param request body template.Content true "Text to preview"
// @Success 200 {object} response.ResponseModel{data=object{subject=string,html=string,text=string}}
// @Failure 400 {object} response.ResponseModel "Empty or too long field, or unknown variable"
// @Failure 401 {object} response.ResponseModel "Admin token required"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "Unknown template key"
// @Router /admin/emails/templates/{key}/preview [post]
func (h *EmailHandler) preview(c echo.Context) error {
	var body template.Content
	if err := bind(c, &body); err != nil {
		return h.fail(c, err)
	}
	r, err := h.center.Preview(c.Param("key"), body)
	if err != nil {
		return h.fail(c, err)
	}
	return h.done(c, map[string]string{"subject": r.Subject, "html": r.HTMLBody, "text": r.TextBody}, nil)
}

type testEmailRequest struct {
	Recipient string           `json:"recipient"`
	Content   template.Content `json:"content"`
}

// test godoc
// @Summary Send a test email with unsaved text (SUPER_ADMIN)
// @Description Uses sample data and adds "[Thử]" to the subject. At most 20 test and resent emails per hour, counted for all admins together.
// @Tags Email Admin
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param key path string true "Template key" example(PAYOUT_RECEIPT)
// @Param request body testEmailRequest true "Recipient and text"
// @Success 200 {object} response.ResponseModel
// @Failure 400 {object} response.ResponseModel "Invalid recipient or text"
// @Failure 401 {object} response.ResponseModel "Admin token required"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "Unknown template key"
// @Failure 422 {object} response.ResponseModel "Not sent, usually refused by the mail server; see the email history"
// @Failure 429 {object} response.ResponseModel "Hourly limit reached"
// @Router /admin/emails/templates/{key}/test [post]
func (h *EmailHandler) test(c echo.Context) error {
	var body testEmailRequest
	if err := bind(c, &body); err != nil {
		return h.fail(c, err)
	}
	if err := h.center.SendTest(c.Request().Context(), admin(c), c.Param("key"), body.Recipient, body.Content); err != nil {
		return h.failSend(c, err)
	}
	return h.done(c, nil, nil)
}

// logs godoc
// @Summary List the email history (SUPER_ADMIN)
// @Description Newest first, kept for 90 days. One-time codes are masked in the subject.
// @Tags Email Admin
// @Produce json
// @Security BearerAuth
// @Param template query string false "Template key"
// @Param status query string false "Result" Enums(SENT, FAILED, SKIPPED)
// @Param q query string false "Part of the recipient address"
// @Param page query int false "Page, from 1" default(1)
// @Param page_size query int false "Items per page" default(50) maximum(100)
// @Success 200 {object} response.ResponsePaginationModel{data=[]entity.EmailLog}
// @Failure 401 {object} response.ResponseModel "Admin token required"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /admin/emails/logs [get]
func (h *EmailHandler) logs(c echo.Context) error {
	page, _ := strconv.Atoi(c.QueryParam("page"))
	size, _ := strconv.Atoi(c.QueryParam("page_size"))
	page = min(max(page, 1), maxLogPage)
	if size < 1 {
		size = defaultLogPageSize
	}
	size = min(size, maxLogPageSize)
	list, total, err := h.center.Logs(c.Request().Context(), entity.EmailLogFilter{
		Template: c.QueryParam("template"), Status: c.QueryParam("status"), Search: strings.TrimSpace(c.QueryParam("q")),
		Limit: size, Offset: (page - 1) * size,
	})
	if err != nil {
		return h.fail(c, err)
	}
	return response.SuccessPagination(c, http.StatusOK, "ok", response.NewPagination(page, size, total), list)
}

// resend godoc
// @Summary Send a recorded email again (SUPER_ADMIN)
// @Description Uses the recorded data with today's text and sender. Only entries with resendable true. Shares the limit of 20 per hour with test emails.
// @Tags Email Admin
// @Produce json
// @Security BearerAuth
// @Param id path string true "Email log ID"
// @Success 200 {object} response.ResponseModel
// @Failure 400 {object} response.ResponseModel "Invalid id"
// @Failure 401 {object} response.ResponseModel "Admin token required"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "No such entry"
// @Failure 409 {object} response.ResponseModel "Test email, email with a one-time code, or email sent by the broker"
// @Failure 422 {object} response.ResponseModel "Not sent, usually refused by the mail server; see the email history"
// @Failure 429 {object} response.ResponseModel "Hourly limit reached"
// @Router /admin/emails/logs/{id}/resend [post]
func (h *EmailHandler) resend(c echo.Context) error {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return h.fail(c, service.ErrEmailInvalid)
	}
	if err := h.center.Resend(c.Request().Context(), admin(c), id); err != nil {
		return h.failSend(c, err)
	}
	return h.done(c, nil, nil)
}

// settings godoc
// @Summary Get the email sender (SUPER_ADMIN)
// @Description Empty from_name or from_email means the server default is used. broker_linked is false until EMAIL_SERVICE_TOKEN is set.
// @Tags Email Admin
// @Produce json
// @Security BearerAuth
// @Success 200 {object} response.ResponseModel{data=entity.EmailSettingsView}
// @Failure 401 {object} response.ResponseModel "Admin token required"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /admin/emails/settings [get]
func (h *EmailHandler) settings(c echo.Context) error {
	s, err := h.center.Settings(c.Request().Context())
	s.Provider, s.BrokerLinked = h.provider, h.serviceToken != ""
	return h.done(c, s, err)
}

type saveSettingsRequest struct {
	FromName  string `json:"from_name"`
	FromEmail string `json:"from_email"`
}

// saveSettings godoc
// @Summary Change the email sender (SUPER_ADMIN)
// @Description Replaces both fields; an empty value goes back to the server default.
// @Tags Email Admin
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body saveSettingsRequest true "Sender"
// @Success 200 {object} response.ResponseModel
// @Failure 400 {object} response.ResponseModel "Invalid name or address"
// @Failure 401 {object} response.ResponseModel "Admin token required"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /admin/emails/settings [put]
func (h *EmailHandler) saveSettings(c echo.Context) error {
	var body saveSettingsRequest
	if err := bind(c, &body); err != nil {
		return h.fail(c, err)
	}
	return h.done(c, nil, h.center.SaveSettings(c.Request().Context(), admin(c), body.FromName, body.FromEmail))
}

// brokerTemplate godoc
// @Summary Text and sender of an email the broker sends itself
// @Description Needs Bearer EMAIL_SERVICE_TOKEN, not a user or admin token. A null content means the broker uses its own default.
// @Tags Service
// @Produce json
// @Security BearerAuth
// @Param key path string true "Template key; only emails sent by the broker" Enums(LOGIN_CODE)
// @Success 200 {object} response.ResponseModel{data=entity.ServiceTemplate}
// @Failure 401 {object} response.ResponseModel "Invalid service token"
// @Failure 404 {object} response.ResponseModel "Not a broker template, or EMAIL_SERVICE_TOKEN is not set"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /notifications/service/templates/{key} [get]
func (h *EmailHandler) brokerTemplate(c echo.Context) error {
	t, err := h.center.ForBroker(c.Request().Context(), c.Param("key"))
	return h.done(c, t, err)
}

// brokerLog godoc
// @Summary Report an email the broker sent
// @Description Needs Bearer EMAIL_SERVICE_TOKEN, not a user or admin token. Only template, recipient, from_email, subject, status (SENT or FAILED) and error are read. Digit runs of 4 or more in the subject are masked.
// @Tags Service
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body entity.EmailLog true "Attempt"
// @Success 200 {object} response.ResponseModel
// @Failure 400 {object} response.ResponseModel "Invalid address or status"
// @Failure 401 {object} response.ResponseModel "Invalid service token"
// @Failure 404 {object} response.ResponseModel "Not a broker template, or EMAIL_SERVICE_TOKEN is not set"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /notifications/service/logs [post]
func (h *EmailHandler) brokerLog(c echo.Context) error {
	var body entity.EmailLog
	if err := bind(c, &body); err != nil {
		return h.fail(c, err)
	}
	return h.done(c, nil, h.center.RecordBroker(c.Request().Context(), body))
}
