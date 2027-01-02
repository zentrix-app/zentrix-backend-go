package http

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

type TradeQueryHandler struct {
	logger        logger.Logger
	tradeQuerySvc service.TradeQueryService
}

func NewTradeQueryHandler(log logger.Logger, tradeQuerySvc service.TradeQueryService) *TradeQueryHandler {
	return &TradeQueryHandler{
		logger:        log,
		tradeQuerySvc: tradeQuerySvc,
	}
}

// GetTradeDetail handles GET /api/v1/wallet/trades/:tenantId/:tenantUserId/:ticket
// @Summary Get Trade Detail of a Member
// @Description The trade as that member sees it. scope tells which fields are set: exchange (F0: commission, splitRates, recipients), branch (F1: branchAmount, traderRate, recipients without the F0) or own (F2: rebate, rebateClawback, balanceAfterClawback). clawback is null when nothing was recalled. Every amount is in USD.
// @Tags Trades
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param tenantUserId path string true "Tenant User UUID"
// @Param ticket path string true "Broker ticket (external transaction id)"
// @Success 200 {object} response.ResponseModel{data=dto.TradeDetailResponse} "Trade detail retrieved"
// @Failure 400 {object} response.ResponseModel "Invalid UUID"
// @Failure 403 {object} response.ResponseModel "Another member's account, a tenant outside the admin's scope, or a trade outside the member's branch"
// @Failure 404 {object} response.ResponseModel "Trade or tenant user not found"
// @Router /trades/{tenantId}/{tenantUserId}/{ticket} [get]
func (h *TradeQueryHandler) GetTradeDetail(c echo.Context) error {
	tenantID, err := uuid.Parse(c.Param("tenantId"))
	if err != nil {
		return response.BadRequest(c, "invalid tenantId")
	}

	tenantUserID, err := uuid.Parse(c.Param("tenantUserId"))
	if err != nil {
		return response.BadRequest(c, "invalid tenantUserId")
	}

	ticket := c.Param("ticket")
	if ticket == "" {
		return response.BadRequest(c, "missing ticket")
	}

	detail, err := h.tradeQuerySvc.GetTradeDetail(viewerContext(c), tenantID, tenantUserID, ticket)
	if err != nil {
		if errors.Is(err, service.ErrTradeNotFound) {
			return response.NotFound(c, "trade not found")
		}
		if errors.Is(err, service.ErrTradeAccessDenied) {
			return response.Forbidden(c, "trade outside your affiliate scope")
		}
		if errors.Is(err, service.ErrViewerNotFound) {
			return response.NotFound(c, "user not found")
		}
		h.logger.WithContext(c.Request().Context()).Error("failed to get trade detail", logger.Error(err))
		return response.InternalError(c, "failed to get trade detail", err)
	}

	return response.Success(c, http.StatusOK, "trade detail retrieved", detail)
}

// GetTradeDetailByTicket handles GET /api/v1/wallet/trades/:ticket (viewer from resolveQueryViewer).
// @Summary Get Trade Detail
// @Description The trade as the caller sees it; an admin names the member to view as. scope tells which fields are set: exchange (F0: commission, splitRates, recipients), branch (F1: branchAmount, traderRate, recipients without the F0) or own (F2: rebate, rebateClawback, balanceAfterClawback). clawback is null when nothing was recalled. Every amount is in USD.
// @Tags Trades
// @Produce json
// @Security BearerAuth
// @Param ticket path string true "Broker ticket (external transaction id)"
// @Param tenantId query string false "Tenant UUID to view as; admins only, required for them"
// @Param tenantUserId query string false "Tenant User UUID to view as; admins only, required for them"
// @Success 200 {object} response.ResponseModel{data=dto.TradeDetailResponse} "Trade detail retrieved"
// @Failure 400 {object} response.ResponseModel "An admin did not send tenantId and tenantUserId"
// @Failure 403 {object} response.ResponseModel "Trade outside the caller's branch, or a tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "Trade or user not found"
// @Router /trades/{ticket} [get]
func (h *TradeQueryHandler) GetTradeDetailByTicket(c echo.Context) error {
	ticket := c.Param("ticket")
	if ticket == "" {
		return response.BadRequest(c, "missing ticket")
	}

	tenantID, tenantUserID, handled, err := resolveQueryViewer(c)
	if handled {
		return err
	}

	detail, err := h.tradeQuerySvc.GetTradeDetail(viewerContext(c), tenantID, tenantUserID, ticket)
	if err != nil {
		if errors.Is(err, service.ErrTradeNotFound) {
			return response.NotFound(c, "trade not found")
		}
		if errors.Is(err, service.ErrTradeAccessDenied) {
			return response.Forbidden(c, "trade outside your affiliate scope")
		}
		if errors.Is(err, service.ErrViewerNotFound) {
			return response.NotFound(c, "user not found")
		}
		h.logger.WithContext(c.Request().Context()).Error("failed to get trade detail by ticket", logger.Error(err))
		return response.InternalError(c, "failed to get trade detail", err)
	}

	return response.Success(c, http.StatusOK, "trade detail retrieved", detail)
}

// ListTrades handles GET /api/v1/wallet/trades/:tenantId/:tenantUserId
// @Summary List Trades (Paginated)
// @Description Returns paginated and optionally filtered trade/clawback history scoped to the viewer: what paid him, his own, and his branch's since each member linked (F0: the whole tenant). `mine` is his own share and `split` how the trade was split (never for an F2). rebateUsd is the whole commission to split for F0 and admins, the branch's share for F1 and the own share for F2 (0 while a trade has no commission).
// @Tags Trades
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param tenantUserId path string true "Tenant User UUID"
// @Param page query int false "Page number (1-indexed, default 1)"
// @Param page_size query int false "Items per page (default 20, max 100)"
// @Param limit query int false "Pagination limit (legacy, default 20, max 100)"
// @Param offset query int false "Pagination offset (legacy, default 0)"
// @Param type query string false "Filter by type (TRADE or CLAWBACK)"
// @Param status query string false "Filter by status (PENDING, PROCESSED, FAILED)"
// @Param symbol query string false "Filter by trading symbol (e.g. XAUUSD)"
// @Param search query string false "Search part of the ticket, symbol, account number or trader name"
// @Param traderId query string false "Tenant User UUID: only trades this member owns"
// @Param agentId query string false "F1 Tenant User UUID: trades made under this F1; where no F1 was paid, its own and its downline's since they linked"
// @Param account query string false "Exact trading account number"
// @Param from query string false "Filter close_time >= from (RFC3339 or YYYY-MM-DD)"
// @Param to query string false "Filter close_time < to (RFC3339 or YYYY-MM-DD)"
// @Success 200 {object} response.ResponsePaginationModel{data=[]dto.TradeListItem} "Trades retrieved"
// @Failure 400 {object} response.ResponseModel "Invalid UUID or date"
// @Failure 403 {object} response.ResponseModel "Another member's account, or a tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "Tenant user not found"
// @Router /trades/{tenantId}/{tenantUserId} [get]
func (h *TradeQueryHandler) ListTrades(c echo.Context) error {
	tenantID, err := uuid.Parse(c.Param("tenantId"))
	if err != nil {
		return response.BadRequest(c, "invalid tenantId")
	}

	tenantUserID, err := uuid.Parse(c.Param("tenantUserId"))
	if err != nil {
		return response.BadRequest(c, "invalid tenantUserId")
	}

	return h.listTrades(c, tenantID, tenantUserID)
}

// ListTradesDefault handles GET /api/v1/wallet/trades (viewer from resolveQueryViewer).
// @Summary List Own Trades (Paginated)
// @Description Returns paginated and optionally filtered trade/clawback history for the authenticated viewer (an admin names the member to view as): what paid him, his own, and his branch's since each member linked (F0: the whole tenant). `mine` is his own share and `split` how the trade was split (never for an F2). rebateUsd is the whole commission to split for F0 and admins, the branch's share for F1 and the own share for F2 (0 while a trade has no commission).
// @Tags Trades
// @Produce json
// @Security BearerAuth
// @Param tenantId query string false "Tenant UUID to view as; admins only, required for them"
// @Param tenantUserId query string false "Tenant User UUID to view as; admins only, required for them"
// @Param page query int false "Page number (1-indexed, default 1)"
// @Param page_size query int false "Items per page (default 20, max 100)"
// @Param limit query int false "Pagination limit (legacy, default 20, max 100)"
// @Param offset query int false "Pagination offset (legacy, default 0)"
// @Param type query string false "Filter by type (TRADE or CLAWBACK)"
// @Param status query string false "Filter by status (PENDING, PROCESSED, FAILED)"
// @Param symbol query string false "Filter by trading symbol (e.g. XAUUSD)"
// @Param search query string false "Search part of the ticket, symbol, account number or trader name"
// @Param traderId query string false "Tenant User UUID: only trades this member owns"
// @Param agentId query string false "F1 Tenant User UUID: trades made under this F1; where no F1 was paid, its own and its downline's since they linked"
// @Param account query string false "Exact trading account number"
// @Param from query string false "Filter close_time >= from (RFC3339 or YYYY-MM-DD)"
// @Param to query string false "Filter close_time < to (RFC3339 or YYYY-MM-DD)"
// @Success 200 {object} response.ResponsePaginationModel{data=[]dto.TradeListItem} "Trades retrieved"
// @Failure 400 {object} response.ResponseModel "Invalid UUID or date, or an admin did not send tenantId and tenantUserId"
// @Failure 403 {object} response.ResponseModel "Tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "User not found"
// @Router /trades [get]
func (h *TradeQueryHandler) ListTradesDefault(c echo.Context) error {
	tenantID, tenantUserID, handled, err := resolveQueryViewer(c)
	if handled {
		return err
	}
	return h.listTrades(c, tenantID, tenantUserID)
}

func (h *TradeQueryHandler) listTrades(c echo.Context, tenantID, tenantUserID uuid.UUID) error {
	pg := parsePaginationParams(c)

	from, ok := parseOptionalTimeParam(c.QueryParam("from"), false)
	if !ok {
		return response.BadRequest(c, "invalid from date (use RFC3339 or YYYY-MM-DD)")
	}
	to, ok := parseOptionalTimeParam(c.QueryParam("to"), true)
	if !ok {
		return response.BadRequest(c, "invalid to date (use RFC3339 or YYYY-MM-DD)")
	}

	traderID, ok := parseOptionalUUIDParam(c.QueryParam("traderId"))
	if !ok {
		return response.BadRequest(c, "invalid traderId")
	}
	agentID, ok := parseOptionalUUIDParam(c.QueryParam("agentId"))
	if !ok {
		return response.BadRequest(c, "invalid agentId")
	}

	query := dto.TradeListQuery{
		Page:     pg.Page,
		PageSize: pg.PageSize,
		Limit:    pg.Limit,
		Offset:   pg.Offset,
		HasPage:  pg.HasPage,
		Type:     c.QueryParam("type"),
		Status:   c.QueryParam("status"),
		Symbol:   c.QueryParam("symbol"),
		Search:   strings.TrimSpace(c.QueryParam("search")),
		TraderID: traderID,
		AgentID:  agentID,
		Account:  strings.TrimSpace(c.QueryParam("account")),
		From:     from,
		To:       to,
	}

	trades, pagination, err := h.tradeQuerySvc.ListTrades(viewerContext(c), tenantID, tenantUserID, query)
	if err != nil {
		if handled, rErr := writeViewerError(c, err); handled {
			return rErr
		}
		h.logger.WithContext(c.Request().Context()).Error("failed to list trades", logger.Error(err))
		return response.InternalError(c, "failed to list trades", err)
	}

	return response.SuccessPagination(c, http.StatusOK, "trades retrieved", pagination, trades)
}

// writeViewerError maps viewer lookup / scope errors to 404 / 403.
func writeViewerError(c echo.Context, err error) (bool, error) {
	switch {
	case errors.Is(err, service.ErrViewerNotFound):
		return true, response.NotFound(c, "user not found")
	case errors.Is(err, service.ErrTradeAccessDenied):
		return true, response.Forbidden(c, "access denied: outside your affiliate scope")
	}
	return false, nil
}

// GetOverviewAnalytics handles GET /api/v1/wallet/analytics/overview/:tenantId/:tenantUserId
// @Summary Get Overview Analytics of a Member
// @Description Dashboard numbers in that member's scope; a value that cannot be computed is left out. Also served at /api/v1/analytics/overview/{tenantId}/{tenantUserId}.
// @Tags Analytics
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param tenantUserId path string true "Tenant User UUID"
// @Success 200 {object} response.ResponseModel{data=dto.OverviewAnalyticsResponse} "Overview analytics retrieved"
// @Failure 400 {object} response.ResponseModel "Invalid UUID"
// @Failure 403 {object} response.ResponseModel "Another member's account, or a tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "Tenant user not found"
// @Router /analytics/overview/{tenantId}/{tenantUserId} [get]
func (h *TradeQueryHandler) GetOverviewAnalytics(c echo.Context) error {
	tenantID, err := uuid.Parse(c.Param("tenantId"))
	if err != nil {
		return response.BadRequest(c, "invalid tenantId")
	}

	tenantUserID, err := uuid.Parse(c.Param("tenantUserId"))
	if err != nil {
		return response.BadRequest(c, "invalid tenantUserId")
	}

	overview, err := h.tradeQuerySvc.GetOverviewAnalytics(viewerContext(c), tenantID, tenantUserID)
	if err != nil {
		if handled, rErr := writeViewerError(c, err); handled {
			return rErr
		}
		h.logger.WithContext(c.Request().Context()).Error("failed to get overview analytics", logger.Error(err))
		return response.InternalError(c, "failed to get overview analytics", err)
	}

	return response.Success(c, http.StatusOK, "overview analytics retrieved", overview)
}

// GetOverviewAnalyticsDefault handles GET /api/v1/analytics/overview and /api/v1/wallet/analytics/overview.
// @Summary Get Overview Analytics
// @Description Dashboard numbers in the caller's own scope; an admin names the member to view as. A value that cannot be computed is left out. Also served at /api/v1/analytics/overview and /api/v1/analytics/metrics.
// @Tags Analytics
// @Produce json
// @Security BearerAuth
// @Param tenantId query string false "Tenant UUID to view as; admins only, required for them"
// @Param tenantUserId query string false "Tenant User UUID to view as; admins only, required for them"
// @Success 200 {object} response.ResponseModel{data=dto.OverviewAnalyticsResponse} "Overview analytics retrieved"
// @Failure 400 {object} response.ResponseModel "An admin did not send tenantId and tenantUserId"
// @Failure 403 {object} response.ResponseModel "Tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "User not found"
// @Router /analytics/overview [get]
func (h *TradeQueryHandler) GetOverviewAnalyticsDefault(c echo.Context) error {
	tenantID, tenantUserID, handled, err := resolveQueryViewer(c)
	if handled {
		return err
	}

	overview, err := h.tradeQuerySvc.GetOverviewAnalytics(viewerContext(c), tenantID, tenantUserID)
	if err != nil {
		if handled, rErr := writeViewerError(c, err); handled {
			return rErr
		}
		h.logger.WithContext(c.Request().Context()).Error("failed to get default overview analytics", logger.Error(err))
		return response.InternalError(c, "failed to get overview analytics", err)
	}

	return response.Success(c, http.StatusOK, "overview analytics retrieved", overview)
}

// GetEarningsSummary handles GET /api/v1/wallet/earnings/summary (viewer from resolveQueryViewer).
// @Summary Earnings Summary
// @Description Sums the trades that paid the viewer, net of clawbacks, by close time. F0 and F1 get where the rebate went, in total and per group of trades, with `master` only for an F0. An F2 gets only his own amounts and `perLot`.
// @Tags Trades
// @Produce json
// @Security BearerAuth
// @Param days query int false "Last 7, 30 or 90 days; 0 for all time (default 30)" Enums(0, 7, 30, 90)
// @Success 200 {object} response.ResponseModel{data=dto.EarningsSummaryResponse} "Earnings summary retrieved"
// @Failure 400 {object} response.ResponseModel "Unknown period"
// @Router /earnings/summary [get]
func (h *TradeQueryHandler) GetEarningsSummary(c echo.Context) error {
	tenantID, tenantUserID, handled, err := resolveQueryViewer(c)
	if handled {
		return err
	}
	days := 30
	switch c.QueryParam("days") {
	case "", "30":
	case "0":
		days = 0
	case "7":
		days = 7
	case "90":
		days = 90
	default:
		return response.BadRequest(c, "days must be 0, 7, 30 or 90")
	}

	summary, err := h.tradeQuerySvc.GetEarningsSummary(viewerContext(c), tenantID, tenantUserID, days)
	if err != nil {
		if handled, rErr := writeViewerError(c, err); handled {
			return rErr
		}
		h.logger.WithContext(c.Request().Context()).Error("failed to get earnings summary", logger.Error(err))
		return response.InternalError(c, "failed to get earnings summary", err)
	}
	return response.Success(c, http.StatusOK, "earnings summary retrieved", summary)
}

// viewerContext tells the service when an admin is reading through a member's scope.
func viewerContext(c echo.Context) context.Context {
	ctx := c.Request().Context()
	if caller, _ := c.Get(middleware.LocalsCaller).(*security.CallerClaims); caller != nil && caller.IsAdmin {
		return service.WithAdminViewer(ctx)
	}
	return ctx
}

// resolveQueryViewer: non-admins always view as themselves; only admins may pick a viewer via query params.
func resolveQueryViewer(c echo.Context) (tenantID, tenantUserID uuid.UUID, handled bool, err error) {
	caller, _ := c.Get(middleware.LocalsCaller).(*security.CallerClaims)
	if caller == nil {
		return uuid.Nil, uuid.Nil, true, response.Unauthorized(c, "Authentication required")
	}
	if !caller.IsAdmin {
		if caller.TenantID == uuid.Nil || caller.TenantUserID == uuid.Nil {
			return uuid.Nil, uuid.Nil, true, response.Forbidden(c, "access denied: token has no tenant membership")
		}
		return caller.TenantID, caller.TenantUserID, false, nil
	}

	tenantID, tErr := uuid.Parse(c.QueryParam("tenantId"))
	tenantUserID, tuErr := uuid.Parse(c.QueryParam("tenantUserId"))
	if tErr != nil || tuErr != nil || tenantID == uuid.Nil || tenantUserID == uuid.Nil {
		return uuid.Nil, uuid.Nil, true, response.BadRequest(c, "tenantId and tenantUserId query params are required")
	}
	denied, err := denyOutOfScope(c, tenantID)
	return tenantID, tenantUserID, denied, err
}
