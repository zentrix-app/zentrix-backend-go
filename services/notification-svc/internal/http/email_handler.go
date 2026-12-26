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

func (h *EmailHandler) templates(c echo.Context) error {
	list, err := h.center.Templates(c.Request().Context())
	return h.done(c, list, err)
}

func (h *EmailHandler) saveContent(c echo.Context) error {
	var body template.Content
	if err := bind(c, &body); err != nil {
		return h.fail(c, err)
	}
	return h.done(c, nil, h.center.SaveContent(c.Request().Context(), admin(c), c.Param("key"), &body))
}

func (h *EmailHandler) resetContent(c echo.Context) error {
	return h.done(c, nil, h.center.SaveContent(c.Request().Context(), admin(c), c.Param("key"), nil))
}

func (h *EmailHandler) setEnabled(c echo.Context) error {
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := bind(c, &body); err != nil || body.Enabled == nil {
		return h.fail(c, service.ErrEmailInvalid)
	}
	return h.done(c, nil, h.center.SetEnabled(c.Request().Context(), admin(c), c.Param("key"), *body.Enabled))
}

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

func (h *EmailHandler) test(c echo.Context) error {
	var body struct {
		Recipient string           `json:"recipient"`
		Content   template.Content `json:"content"`
	}
	if err := bind(c, &body); err != nil {
		return h.fail(c, err)
	}
	if err := h.center.SendTest(c.Request().Context(), admin(c), c.Param("key"), body.Recipient, body.Content); err != nil {
		return h.failSend(c, err)
	}
	return h.done(c, nil, nil)
}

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

func (h *EmailHandler) settings(c echo.Context) error {
	s, err := h.center.Settings(c.Request().Context())
	s.Provider, s.BrokerLinked = h.provider, h.serviceToken != ""
	return h.done(c, s, err)
}

func (h *EmailHandler) saveSettings(c echo.Context) error {
	var body struct {
		FromName  string `json:"from_name"`
		FromEmail string `json:"from_email"`
	}
	if err := bind(c, &body); err != nil {
		return h.fail(c, err)
	}
	return h.done(c, nil, h.center.SaveSettings(c.Request().Context(), admin(c), body.FromName, body.FromEmail))
}

func (h *EmailHandler) brokerTemplate(c echo.Context) error {
	t, err := h.center.ForBroker(c.Request().Context(), c.Param("key"))
	return h.done(c, t, err)
}

func (h *EmailHandler) brokerLog(c echo.Context) error {
	var body entity.EmailLog
	if err := bind(c, &body); err != nil {
		return h.fail(c, err)
	}
	return h.done(c, nil, h.center.RecordBroker(c.Request().Context(), body))
}
