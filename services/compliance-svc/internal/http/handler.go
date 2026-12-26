package http

import (
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/api"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/compliance-svc/internal/repository"
)

const (
	maxBodyBytes = 64 << 10
	maxReason    = 500
	// parallelUploads bounds the memory held by identity images, which is about 60 MB per upload while encrypting.
	parallelUploads = 4
)

type Handler struct {
	repo    *repository.Repository
	log     logger.Logger
	uploads chan struct{}
	now     func() time.Time
}

func NewHandler(repo *repository.Repository, log logger.Logger) *Handler {
	return &Handler{repo: repo, log: log, uploads: make(chan struct{}, parallelUploads), now: time.Now}
}

func (h *Handler) fail(c echo.Context, err error) error {
	return api.Fail(c, h.log, "compliance request failed", err)
}

func (h *Handler) respond(c echo.Context, status int, data any, err error) error {
	if err != nil {
		return h.fail(c, err)
	}
	return response.Success(c, status, "ok", data)
}

func paged[T any](h *Handler, c echo.Context, page, size int, list []T, total int64, err error) error {
	if err != nil {
		return h.fail(c, err)
	}
	return response.SuccessPagination(c, http.StatusOK, "ok", response.NewPagination(page, size, total), list)
}

// requireMember keeps admins out: these routes act on the caller's own membership.
func requireMember(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		if caller(c).IsAdmin {
			return response.Forbidden(c, "a member account is required")
		}
		return next(c)
	}
}

// caller is set by RequireAuth on every member route.
func caller(c echo.Context) *security.CallerClaims {
	return c.Get(middleware.LocalsCaller).(*security.CallerClaims)
}

func adminID(c echo.Context) uuid.UUID { return adminaccess.From(c).AdminID }

// adminFilter parses status, tenant_id, page and page_size; the tenants never exceed the admin's scope.
func adminFilter(c echo.Context, statuses ...string) (f repository.Filter, page int, err error) {
	access := adminaccess.From(c)
	f.Tenants = access.TenantFilter()
	if v := c.QueryParam("tenant_id"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			return f, 0, api.BadRequest("tenant_id is not a valid id")
		}
		if !access.CanAccessTenant(id) {
			return f, 0, errScope
		}
		f.Tenants = []uuid.UUID{id}
	}
	f.Status = strings.ToUpper(c.QueryParam("status"))
	if f.Status != "" && !slices.Contains(statuses, f.Status) {
		return f, 0, api.BadRequest("status must be one of %s", strings.Join(statuses, ", "))
	}
	page, f.Limit, err = api.Paging(c)
	f.Offset = (page - 1) * f.Limit
	return f, page, err
}

var errScope = api.Refuse(http.StatusForbidden, "tenant_out_of_scope", "tenant is outside your scope")

// text trims v and requires lo..hi characters; control characters other than line breaks and tabs are refused.
func text(name, v string, lo, hi int) (string, error) {
	v = strings.TrimSpace(strings.ReplaceAll(v, "\r\n", "\n"))
	n := utf8.RuneCountInString(v)
	if n < lo || n > hi || !utf8.ValidString(v) ||
		strings.ContainsFunc(v, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) {
		return "", api.Invalid("invalid_"+name, "%s must have %d to %d characters", name, lo, hi)
	}
	return v, nil
}
