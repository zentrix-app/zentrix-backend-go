package http

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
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
	depositStatuses    = []string{repository.DepositUnknown, repository.DepositWaiting, repository.DepositUsed, repository.DepositIgnored}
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

// ListSettlements godoc
// @Summary List broker settlements
// @Description Newest first, with their payments. expected_usd is the live sum of the settlement's transactions. platform_fee_usd is returned only to a SUPER_ADMIN.
// @Tags Finance
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Param status query string false "Status, any case" Enums(OPEN, RELEASED)
// @Param page query int false "Page" default(1) minimum(1)
// @Param page_size query int false "Rows per page; clamped to the range" default(50) minimum(1) maximum(500)
// @Success 200 {object} response.ResponsePaginationModel{data=[]repository.Settlement}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Router /admin/settlements [get]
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

// ListReceivables godoc
// @Summary What each broker still has to pay
// @Description Covers trades in no settlement yet and open settlements, one row per tenant.
// @Tags Finance
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Success 200 {object} response.ResponseModel{data=[]repository.Receivable}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Router /admin/receivables [get]
func (h *Handler) ListReceivables(c echo.Context) error {
	f, _, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	list, err := h.repo.ListReceivables(c.Request().Context(), f.Scope())
	return respond(c, h, http.StatusOK, list, err)
}

// SettlementAutomation godoc
// @Summary How each broker is settled and where it pays
// @Description One row per tenant; a broker without a rule is MANUAL. treasury is null when the server reads no treasury.
// @Tags Finance
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Success 200 {object} response.ResponseModel{data=repository.SettlementAutomation}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Router /admin/settlement-automation [get]
func (h *Handler) SettlementAutomation(c echo.Context) error {
	f, _, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	v, err := h.repo.SettlementAutomation(c.Request().Context(), f.Scope(), h.treasury)
	return respond(c, h, http.StatusOK, v, err)
}

// ListDeposits godoc
// @Summary List USDT received by the treasury
// @Description Newest first. Transfers of an unknown or ignored sender belong to no tenant, so only an admin of every broker sees them.
// @Tags Finance
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Param status query string false "Status, any case" Enums(UNKNOWN, WAITING, USED, IGNORED)
// @Param page query int false "Page" default(1) minimum(1)
// @Param page_size query int false "Rows per page; clamped to the range" default(50) minimum(1) maximum(500)
// @Success 200 {object} response.ResponsePaginationModel{data=[]repository.Deposit}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Router /admin/deposits [get]
func (h *Handler) ListDeposits(c echo.Context) error {
	f, page, err := h.filter(c)
	if err == nil {
		err = oneOf("status", f.Status, depositStatuses)
	}
	if err != nil {
		return h.fail(c, err)
	}
	list, total, err := h.repo.ListDeposits(c.Request().Context(), f)
	return paged(c, list, total, page, f, err, h)
}

// Reconciliation godoc
// @Summary Compare a day's broker statement with recorded transactions
// @Description One row per tenant. Each difference list holds at most 100 lines, biggest first; counts are complete.
// @Tags Finance
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Param date query string false "UTC day, YYYY-MM-DD; default yesterday" Format(date)
// @Success 200 {object} response.ResponseModel{data=[]repository.Reconciliation}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Router /admin/reconciliation [get]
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

// Solvency godoc
// @Summary Compare the vault with what members may withdraw (SUPER_ADMIN)
// @Description payable_usd is the positive available balances plus the pending ones. When the vault cannot be read, vault_usdt is null and covered is false.
// @Tags Finance
// @Produce json
// @Security BearerAuth
// @Success 200 {object} response.ResponseModel{data=repository.Solvency}
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Router /admin/solvency [get]
func (h *Handler) Solvency(c echo.Context) error {
	ctx := c.Request().Context()
	s, err := h.repo.Solvency(ctx, h.vaultBalance(ctx))
	return respond(c, h, http.StatusOK, s, err)
}

// ListIngestFailures godoc
// @Summary List refused broker data
// @Description Newest first. The refused payload is not returned.
// @Tags Operations
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Param status query string false "Status, any case" Enums(OPEN, RESOLVED, IGNORED)
// @Param source query string false "Source, any case" Enums(STATEMENT, WEBHOOK, WALLET)
// @Param date query string false "Statement date, YYYY-MM-DD" Format(date)
// @Param page query int false "Page" default(1) minimum(1)
// @Param page_size query int false "Rows per page; clamped to the range" default(50) minimum(1) maximum(500)
// @Success 200 {object} response.ResponsePaginationModel{data=[]repository.IngestFailure}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Router /admin/ingest-failures [get]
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

// ListNotices godoc
// @Summary List live warnings
// @Description Critical ones first; a warning never blocks anything. Vault, treasury, release and statement submission warnings are only for SUPER_ADMIN. Quota and reconciliation warnings may be up to 10 minutes old.
// @Tags Operations
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Success 200 {object} response.ResponseModel{data=[]repository.Notice}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Router /admin/notices [get]
func (h *Handler) ListNotices(c echo.Context) error {
	f, _, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	ctx := c.Request().Context()
	var platform *repository.Platform
	if adminaccess.From(c).IsSuperAdmin() {
		platform = h.platform(ctx)
	}
	list, err := h.repo.Notices(ctx, f.Scope(), platform, h.clock(), false)
	return respond(c, h, http.StatusOK, nonNil(list), err)
}

func (h *Handler) platform(ctx context.Context) *repository.Platform {
	return &repository.Platform{Vault: h.vaultBalance(ctx), Treasury: h.treasury}
}

// PlatformNotices returns every live warning and the broken fee invariants, for monitoring.
func (h *Handler) PlatformNotices(ctx context.Context) ([]repository.Notice, error) {
	list, err := h.repo.Notices(ctx, nil, h.platform(ctx), h.clock(), true)
	if err != nil {
		return nil, err
	}
	fee, err := h.platformFeeNotices(ctx)
	return append(list, fee...), err
}

// StatementMismatches serves wallet-svc's releases; see repository.StatementMismatches.
func (h *Handler) StatementMismatches(ctx context.Context, tenantID uuid.UUID, days []string) ([]string, error) {
	return h.repo.StatementMismatches(ctx, tenantID, days, h.clock())
}
