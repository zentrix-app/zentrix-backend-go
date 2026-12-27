package http

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/admin-svc/internal/repository"
)

const (
	defaultPageSize   = 50
	maxPageSize       = 500
	defaultWindowDays = 30
	// factsWindowDays covers two 180-day periods, the longest range the overview compares.
	factsWindowDays = 366
	maxWindowDays   = 400
	defaultActivity = 30
	maxActivity     = 240
)

// Handler serves admin views of broker data and the billing, audit and feature flag APIs.
type Handler struct {
	repo *repository.Repository
	log  logger.Logger
	now  func() time.Time
	// vault reads the payout vault's USDT; nil when payouts are not wired.
	vault VaultBalance
}

func NewHandler(repo *repository.Repository, log logger.Logger, vault VaultBalance) *Handler {
	return &Handler{repo: repo, log: log, now: time.Now, vault: vault}
}

var (
	errBadParam = errors.New("bad parameter")
	errScope    = errors.New("tenant is outside your scope")
)

// inScope rejects a tenant the caller may not see.
func inScope(c echo.Context, id uuid.UUID) error {
	if !adminaccess.From(c).CanAccessTenant(id) {
		return errScope
	}
	return nil
}

func (h *Handler) fail(c echo.Context, err error) error {
	switch {
	case errors.Is(err, errBadParam), errors.Is(err, errBadBody):
		return response.Error(c, http.StatusBadRequest, err.Error(), err)
	case errors.Is(err, errScope):
		return response.Error(c, http.StatusForbidden, err.Error(), err)
	case errors.Is(err, repository.ErrConflict):
		return response.Error(c, http.StatusConflict, err.Error(), err)
	case errors.Is(err, repository.ErrInvalid):
		return response.Error(c, http.StatusUnprocessableEntity, err.Error(), err)
	case errors.Is(err, repository.ErrNotFound):
		return response.Error(c, http.StatusNotFound, "not found", err)
	}
	h.log.WithContext(c.Request().Context()).Error("admin query failed", logger.String("path", c.Path()), logger.Error(err))
	return response.Error(c, http.StatusInternalServerError, "admin query failed", nil)
}

func badParam(name, value string) error {
	return fmt.Errorf("%w: %s=%q is invalid", errBadParam, name, value)
}

// filter parses tenant_id, from, to, status, type, role, symbol, search, latest, page and page_size.
func (h *Handler) filter(c echo.Context) (repository.Filter, int, error) {
	f := repository.Filter{
		// Nil access yields an empty allow list, so a route mounted without the middleware shows nothing
		Tenants: adminaccess.From(c).TenantFilter(),
		Status:  strings.ToUpper(c.QueryParam("status")),
		Type:    strings.ToUpper(c.QueryParam("type")),
		Role:    strings.ToUpper(c.QueryParam("role")),
		Symbol:  strings.ToUpper(c.QueryParam("symbol")),
		Search:  strings.TrimSpace(c.QueryParam("search")),
	}
	if v := c.QueryParam("tenant_id"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			return f, 0, badParam("tenant_id", v)
		}
		if err := inScope(c, id); err != nil {
			return f, 0, err
		}
		f.TenantID = &id
	}
	for name, dst := range map[string]**time.Time{"from": &f.From, "to": &f.To} {
		v := c.QueryParam(name)
		if v == "" {
			continue
		}
		t, err := parseTime(v)
		if err != nil {
			return f, 0, badParam(name, v)
		}
		*dst = &t
	}
	switch v := c.QueryParam("latest"); v {
	case "", "false", "0":
	case "true", "1":
		f.Latest = true
	default:
		return f, 0, badParam("latest", v)
	}
	page, err := intParam(c, "page", 1, 1, 1<<20)
	if err != nil {
		return f, 0, err
	}
	if f.Limit, err = intParam(c, "page_size", defaultPageSize, 1, maxPageSize); err != nil {
		return f, 0, err
	}
	f.Offset = (page - 1) * f.Limit
	return f, page, nil
}

// window resolves from/to, defaulting to the last days days.
func (h *Handler) window(f repository.Filter, days int) (time.Time, time.Time, error) {
	to := h.now()
	if f.To != nil {
		to = *f.To
	}
	from := to.AddDate(0, 0, -days)
	if f.From != nil {
		from = *f.From
	}
	if !from.Before(to) || to.Sub(from) > maxWindowDays*24*time.Hour {
		return from, to, badParam("from/to", from.Format(time.RFC3339)+".."+to.Format(time.RFC3339))
	}
	return from, to, nil
}

// parseTime accepts RFC 3339 or a YYYY-MM-DD day starting at midnight in the report time zone.
func parseTime(v string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	loc, err := time.LoadLocation(repository.ReportTimeZone)
	if err != nil {
		loc = time.UTC
	}
	return time.ParseInLocation(time.DateOnly, v, loc)
}

// intParam returns def when the parameter is absent, clamps it to [lo, hi], and rejects non-integers.
func intParam(c echo.Context, name string, def, lo, hi int) (int, error) {
	v := c.QueryParam(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, badParam(name, v)
	}
	return min(max(n, lo), hi), nil
}

func paged[T any](c echo.Context, list []T, total int64, page int, f repository.Filter, err error, h *Handler) error {
	if err != nil {
		return h.fail(c, err)
	}
	if list == nil {
		list = []T{}
	}
	return response.SuccessPagination(c, http.StatusOK, "ok", response.NewPagination(page, f.Limit, total), list)
}

// ListTenants handles GET /api/v1/admin/tenants?days=30
func (h *Handler) ListTenants(c echo.Context) error {
	days, err := intParam(c, "days", defaultWindowDays, 1, maxWindowDays)
	if err != nil {
		return h.fail(c, err)
	}
	f, _, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	list, err := h.repo.ListTenants(c.Request().Context(), f.Scope(), days, h.now())
	if err != nil {
		return h.fail(c, err)
	}
	return response.Success(c, http.StatusOK, "ok", list)
}

// GetTenant handles GET /api/v1/admin/tenants/:id?days=30
func (h *Handler) GetTenant(c echo.Context) error {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return h.fail(c, badParam("id", c.Param("id")))
	}
	if err := inScope(c, id); err != nil {
		return h.fail(c, err)
	}
	days, err := intParam(c, "days", defaultWindowDays, 1, maxWindowDays)
	if err != nil {
		return h.fail(c, err)
	}
	t, err := h.repo.GetTenant(c.Request().Context(), id, days, h.now())
	if err != nil {
		return h.fail(c, err)
	}
	return response.Success(c, http.StatusOK, "ok", t)
}

// BrokerTree handles GET /api/v1/admin/tenants/:id/broker-tree
func (h *Handler) BrokerTree(c echo.Context) error {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return h.fail(c, badParam("id", c.Param("id")))
	}
	if err := inScope(c, id); err != nil {
		return h.fail(c, err)
	}
	b, err := h.repo.BrokerTree(c.Request().Context(), id)
	if err != nil {
		return h.fail(c, err)
	}
	return response.Success(c, http.StatusOK, "ok", b)
}

// ListMembers handles GET /api/v1/admin/members
func (h *Handler) ListMembers(c echo.Context) error {
	f, page, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	list, total, err := h.repo.ListMembers(c.Request().Context(), f)
	if adminaccess.From(c).IsTenant() {
		for i := range list {
			list[i].FrozenReason, list[i].StatusReason = nil, nil
		}
	}
	return paged(c, list, total, page, f, err, h)
}

// ListUnownedAccounts handles GET /api/v1/admin/trading-accounts/unowned
func (h *Handler) ListUnownedAccounts(c echo.Context) error {
	f, page, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	list, total, err := h.repo.ListUnownedAccounts(c.Request().Context(), f)
	return paged(c, list, total, page, f, err, h)
}

// ListTrades handles GET /api/v1/admin/trades
func (h *Handler) ListTrades(c echo.Context) error {
	f, page, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	list, total, err := h.repo.ListTrades(c.Request().Context(), f)
	return paged(c, list, total, page, f, err, h)
}

// ListWithdrawals handles GET /api/v1/admin/withdrawals
func (h *Handler) ListWithdrawals(c echo.Context) error {
	f, page, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	list, total, err := h.repo.ListWithdrawals(c.Request().Context(), f)
	if adminaccess.From(c).IsTenant() {
		for i := range list {
			list[i].ReviewedBy, list[i].ApprovedBy = nil, nil
		}
	}
	return paged(c, list, total, page, f, err, h)
}

// WithdrawalSummary handles GET /api/v1/admin/withdrawals/summary
func (h *Handler) WithdrawalSummary(c echo.Context) error {
	f, _, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	list, err := h.repo.WithdrawalSummary(c.Request().Context(), f)
	if err != nil {
		return h.fail(c, err)
	}
	return response.Success(c, http.StatusOK, "ok", nonNil(list))
}

// ListStatements handles GET /api/v1/admin/statements
func (h *Handler) ListStatements(c echo.Context) error {
	f, page, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	list, total, err := h.repo.ListStatements(c.Request().Context(), f)
	return paged(c, list, total, page, f, err, h)
}

// Analytics handles GET /api/v1/admin/analytics?from&to: grouped facts, last 366 days by default.
func (h *Handler) Analytics(c echo.Context) error {
	f, _, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	from, to, err := h.window(f, factsWindowDays)
	if err != nil {
		return h.fail(c, err)
	}
	a, err := h.repo.AnalyticsFacts(c.Request().Context(), f.Scope(), from, to)
	if err != nil {
		return h.fail(c, err)
	}
	return response.Success(c, http.StatusOK, "ok", a)
}

// ListAgents handles GET /api/v1/admin/agents?from&to&tenant_id
func (h *Handler) ListAgents(c echo.Context) error {
	f, _, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	from, to, err := h.window(f, defaultWindowDays)
	if err != nil {
		return h.fail(c, err)
	}
	list, err := h.repo.ListAgents(c.Request().Context(), f.Scope(), from, to)
	if err != nil {
		return h.fail(c, err)
	}
	return response.Success(c, http.StatusOK, "ok", nonNil(list))
}

// Activity handles GET /api/v1/admin/activity?minutes=30
func (h *Handler) Activity(c echo.Context) error {
	minutes, err := intParam(c, "minutes", defaultActivity, 1, maxActivity)
	if err != nil {
		return h.fail(c, err)
	}
	f, _, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	a, err := h.repo.Activity(c.Request().Context(), f.Scope(), minutes, h.now())
	if err != nil {
		return h.fail(c, err)
	}
	return response.Success(c, http.StatusOK, "ok", a)
}

func nonNil[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}
