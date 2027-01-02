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
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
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
	vault  VaultBalance
	system SystemSource
	// treasury is where brokers pay; nil when none is configured.
	treasury *contracts.DepositAccount
}

func NewHandler(repo *repository.Repository, log logger.Logger, vault VaultBalance, treasury *contracts.DepositAccount, system SystemSource) *Handler {
	return &Handler{repo: repo, log: log, now: time.Now, vault: vault, treasury: treasury, system: system}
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
	access := adminaccess.From(c)
	f := repository.Filter{
		// Nil access yields an empty allow list, so a route mounted without the middleware shows nothing
		Tenants: access.TenantFilter(),
		Status:  strings.ToUpper(c.QueryParam("status")),
		Type:    strings.ToUpper(c.QueryParam("type")),
		Role:    strings.ToUpper(c.QueryParam("role")),
		Symbol:  strings.ToUpper(c.QueryParam("symbol")),
		Search:  strings.TrimSpace(c.QueryParam("search")),

		PlatformFee: access.IsSuperAdmin(),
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

// ListTenants godoc
// @Summary List tenants
// @Description Tenants in the caller's scope with member counts, feed health and withdrawal counts. The window sums cover the last N days, set by the days parameter.
// @Tags Tenants & Members
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Param days query int false "Days in the window; clamped to the range" default(30) minimum(1) maximum(400)
// @Success 200 {object} response.ResponseModel{data=[]repository.Tenant}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Router /admin/tenants [get]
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

// GetTenant godoc
// @Summary Get a tenant
// @Description Same fields as the tenant list. The window sums cover the last N days, set by the days parameter.
// @Tags Tenants & Members
// @Produce json
// @Security BearerAuth
// @Param id path string true "Tenant UUID" Format(uuid)
// @Param days query int false "Days in the window; clamped to the range" default(30) minimum(1) maximum(400)
// @Success 200 {object} response.ResponseModel{data=repository.Tenant}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Failure 404 {object} response.ResponseModel "Tenant not found"
// @Router /admin/tenants/{id} [get]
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

// BrokerTree godoc
// @Summary Broker tree status
// @Description What the broker's own F0/F1/F2 data says about the tenant: counts and the clients that could not be placed (at most 100, newest report first). last_reported_at is null while the broker does not send the tree.
// @Tags Tenants & Members
// @Produce json
// @Security BearerAuth
// @Param id path string true "Tenant UUID" Format(uuid)
// @Success 200 {object} response.ResponseModel{data=repository.BrokerTree}
// @Failure 400 {object} response.ResponseModel "Invalid id"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Failure 404 {object} response.ResponseModel "Tenant not found"
// @Router /admin/tenants/{id}/broker-tree [get]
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

// ListMembers godoc
// @Summary List members
// @Description Members with their MT accounts, earnings and wallet. frozen_reason and status_reason are null for a TENANT account.
// @Tags Tenants & Members
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Param role query string false "Role, any case" Enums(F0, F1, F2)
// @Param status query string false "Status, any case" Enums(ACTIVE, SUSPENDED, DISABLED)
// @Param search query string false "Part of the name, email or account number"
// @Param page query int false "Page" default(1) minimum(1)
// @Param page_size query int false "Rows per page; clamped to the range" default(50) minimum(1) maximum(500)
// @Success 200 {object} response.ResponsePaginationModel{data=[]repository.Member}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Router /admin/members [get]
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

// ListUnownedAccounts godoc
// @Summary List unowned trading accounts
// @Description MT accounts the broker reported that no member has linked yet, newest first.
// @Tags Tenants & Members
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Param search query string false "Part of the account number or the broker's client id"
// @Param page query int false "Page" default(1) minimum(1)
// @Param page_size query int false "Rows per page; clamped to the range" default(50) minimum(1) maximum(500)
// @Success 200 {object} response.ResponsePaginationModel{data=[]repository.UnownedAccount}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Router /admin/trading-accounts/unowned [get]
func (h *Handler) ListUnownedAccounts(c echo.Context) error {
	f, page, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	list, total, err := h.repo.ListUnownedAccounts(c.Request().Context(), f)
	return paged(c, list, total, page, f, err, h)
}

// ListTrades godoc
// @Summary List trades and clawbacks
// @Description Newest close first. rebate_usd of a clawback is negative. shares is who was paid, empty while a trade waits for its trader's place in the tree. platform_fee_usd is returned only to a SUPER_ADMIN.
// @Tags Operations
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Param type query string false "Type, any case" Enums(TRADE, CLAWBACK)
// @Param status query string false "Status, any case" Enums(PENDING, PROCESSED, FAILED)
// @Param symbol query string false "Exact symbol, any case"
// @Param from query string false "Close time from, RFC 3339 or YYYY-MM-DD (midnight in Vietnam)"
// @Param to query string false "Close time before, same formats"
// @Param search query string false "Part of the ticket, account number, email or name"
// @Param page query int false "Page" default(1) minimum(1)
// @Param page_size query int false "Rows per page; clamped to the range" default(50) minimum(1) maximum(500)
// @Success 200 {object} response.ResponsePaginationModel{data=[]repository.Trade}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Router /admin/trades [get]
func (h *Handler) ListTrades(c echo.Context) error {
	f, page, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	list, total, err := h.repo.ListTrades(c.Request().Context(), f)
	return paged(c, list, total, page, f, err, h)
}

// ListWithdrawals godoc
// @Summary List withdrawals
// @Description Newest first, with the member and the on-chain payout; payout is null until there is one. reviewed_by and approved_by are null for a TENANT account.
// @Tags Operations
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Param status query string false "Status, any case" Enums(PENDING_APPROVAL, PENDING, BROADCAST, CONFIRMED, FAILED, NEEDS_REVIEW)
// @Param from query string false "Requested from, RFC 3339 or YYYY-MM-DD (midnight in Vietnam)"
// @Param to query string false "Requested before, same formats"
// @Param search query string false "Part of the name, email, wallet address, tx hash or withdrawal id"
// @Param page query int false "Page" default(1) minimum(1)
// @Param page_size query int false "Rows per page; clamped to the range" default(50) minimum(1) maximum(500)
// @Success 200 {object} response.ResponsePaginationModel{data=[]repository.Withdrawal}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Router /admin/withdrawals [get]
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

// WithdrawalSummary godoc
// @Summary Withdrawal count and amount per status
// @Description Covers all time; only tenant_id narrows it.
// @Tags Operations
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Success 200 {object} response.ResponseModel{data=[]repository.WithdrawalStatusCount}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Router /admin/withdrawals/summary [get]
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

// ListStatements godoc
// @Summary List daily broker statements
// @Tags Operations
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Param status query string false "Status, any case" Enums(PROCESSED, PARTIAL, FAILED)
// @Param from query string false "Statement date from, RFC 3339 or YYYY-MM-DD"
// @Param to query string false "Statement date before, same formats"
// @Param latest query bool false "Keep only the newest receipt per tenant and day" default(false)
// @Param page query int false "Page" default(1) minimum(1)
// @Param page_size query int false "Rows per page; clamped to the range" default(50) minimum(1) maximum(500)
// @Success 200 {object} response.ResponsePaginationModel{data=[]repository.Statement}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Router /admin/statements [get]
func (h *Handler) ListStatements(c echo.Context) error {
	f, page, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	list, total, err := h.repo.ListStatements(c.Request().Context(), f)
	return paged(c, list, total, page, f, err, h)
}

// Analytics godoc
// @Summary Analytics facts
// @Description Grouped facts that the client filters and sums, last 366 days by default. The range may span at most 400 days.
// @Tags Operations
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Param from query string false "Start, RFC 3339 or YYYY-MM-DD (midnight in Vietnam); default 366 days before to"
// @Param to query string false "End (exclusive), same formats; default now"
// @Success 200 {object} response.ResponseModel{data=repository.AnalyticsFacts}
// @Failure 400 {object} response.ResponseModel "Invalid parameter or range"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Router /admin/analytics [get]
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

// ListAgents godoc
// @Summary Rank F1 agents by commission
// @Description Compares with the previous period of the same length. The range may span at most 400 days.
// @Tags Tenants & Members
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Param from query string false "Start, RFC 3339 or YYYY-MM-DD (midnight in Vietnam); default 30 days before to"
// @Param to query string false "End (exclusive), same formats; default now"
// @Success 200 {object} response.ResponseModel{data=[]repository.Agent}
// @Failure 400 {object} response.ResponseModel "Invalid parameter or range"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Router /admin/agents [get]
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

// Activity godoc
// @Summary Trades received per minute
// @Tags Operations
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Param minutes query int false "Minutes to look back; clamped to the range" default(30) minimum(1) maximum(240)
// @Success 200 {object} response.ResponseModel{data=repository.Activity}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Router /admin/activity [get]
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
