package http

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/admin-svc/internal/repository"
)

// vaultTimeout keeps a slow blockchain node from holding up the page.
const vaultTimeout = 5 * time.Second

var (
	settlementStatuses = []string{"OPEN", "RELEASED"}
	failureStatuses    = []string{"OPEN", "RESOLVED", "IGNORED"}
	failureSources     = []string{"STATEMENT", "WEBHOOK", "WALLET"}
)

// VaultBalance returns the USDT the payout vault can pay now.
type VaultBalance func(ctx context.Context) (decimal.Decimal, error)

// vaultBalance returns nil when the vault is not wired or could not be read.
func (h *Handler) vaultBalance(ctx context.Context) *decimal.Decimal {
	if h.vault == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, vaultTimeout)
	defer cancel()
	v, err := h.vault(ctx)
	if err != nil {
		h.log.WithContext(ctx).Warn("read vault balance failed", logger.Error(err))
		return nil
	}
	return &v
}

// oneOf rejects a filter value that could never match, instead of answering with an empty list.
func oneOf(name, v string, allowed []string) error {
	if v != "" && !slices.Contains(allowed, v) {
		return badParam(name, v)
	}
	return nil
}

// dayParam reads a calendar day; nil means the parameter is absent.
func dayParam(c echo.Context, name string) (*time.Time, error) {
	v := c.QueryParam(name)
	if v == "" {
		return nil, nil
	}
	day, err := time.Parse(time.DateOnly, v)
	if err != nil {
		return nil, badParam(name, v)
	}
	return &day, nil
}

// hideInvoiceInternals removes what a broker's own account must not see: admin ids and the internal billing check.
func hideInvoiceInternals(v *repository.Invoice) {
	v.RevenueShareCheck = nil
	for i := range v.Payments {
		v.Payments[i].RecordedBy = nil
	}
}

// ListSettlements handles GET /api/v1/admin/settlements?tenant_id&status
func (h *Handler) ListSettlements(c echo.Context) error {
	f, page, err := h.filter(c)
	if err == nil {
		err = oneOf("status", f.Status, settlementStatuses)
	}
	if err != nil {
		return h.fail(c, err)
	}
	list, total, err := h.repo.ListSettlements(c.Request().Context(), f)
	return paged(c, list, total, page, f, err, h)
}

// ListReceivables handles GET /api/v1/admin/receivables
func (h *Handler) ListReceivables(c echo.Context) error {
	f, _, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	list, err := h.repo.ListReceivables(c.Request().Context(), f.Scope())
	return respond(c, h, http.StatusOK, list, err)
}

// Reconciliation handles GET /api/v1/admin/reconciliation?date=YYYY-MM-DD&tenant_id; the date is a UTC day, yesterday by default.
func (h *Handler) Reconciliation(c echo.Context) error {
	f, _, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	day, err := dayParam(c, "date")
	if err != nil {
		return h.fail(c, err)
	}
	if day == nil {
		yesterday := h.now().UTC().AddDate(0, 0, -1)
		day = &yesterday
	}
	list, err := h.repo.Reconcile(c.Request().Context(), f.Scope(), *day)
	return respond(c, h, http.StatusOK, list, err)
}

// Solvency handles GET /api/v1/admin/solvency
func (h *Handler) Solvency(c echo.Context) error {
	ctx := c.Request().Context()
	s, err := h.repo.Solvency(ctx, h.vaultBalance(ctx))
	return respond(c, h, http.StatusOK, s, err)
}

// ListIngestFailures handles GET /api/v1/admin/ingest-failures?status&source&tenant_id&date
func (h *Handler) ListIngestFailures(c echo.Context) error {
	f, page, err := h.filter(c)
	source := strings.ToUpper(c.QueryParam("source"))
	if err == nil {
		err = oneOf("status", f.Status, failureStatuses)
	}
	if err == nil {
		err = oneOf("source", source, failureSources)
	}
	if err != nil {
		return h.fail(c, err)
	}
	day, err := dayParam(c, "date")
	if err != nil {
		return h.fail(c, err)
	}
	list, total, err := h.repo.ListIngestFailures(c.Request().Context(), f, source, day)
	return paged(c, list, total, page, f, err, h)
}

// ListNotices handles GET /api/v1/admin/notices
func (h *Handler) ListNotices(c echo.Context) error {
	f, _, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	ctx := c.Request().Context()
	var platform *repository.Platform
	if adminaccess.From(c).IsSuperAdmin() {
		platform = &repository.Platform{Vault: h.vaultBalance(ctx)}
	}
	list, err := h.repo.Notices(ctx, f.Scope(), platform, h.clock(), false)
	return respond(c, h, http.StatusOK, nonNil(list), err)
}

// PlatformNotices returns every live warning, for monitoring.
func (h *Handler) PlatformNotices(ctx context.Context) ([]repository.Notice, error) {
	return h.repo.Notices(ctx, nil, &repository.Platform{Vault: h.vaultBalance(ctx)}, h.clock(), true)
}
