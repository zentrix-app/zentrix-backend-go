package http

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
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

	detail, err := h.tradeQuerySvc.GetTradeDetail(c.Request().Context(), tenantID, tenantUserID, ticket)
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
		h.logger.Error("failed to get trade detail", logger.Error(err))
		return response.InternalError(c, "failed to get trade detail", err)
	}

	return response.Success(c, http.StatusOK, "trade detail retrieved", detail)
}

// GetTradeDetailByTicket handles GET /api/v1/wallet/trades/:ticket
// Uses caller claims from token or query params
func (h *TradeQueryHandler) GetTradeDetailByTicket(c echo.Context) error {
	ticket := c.Param("ticket")
	if ticket == "" {
		return response.BadRequest(c, "missing ticket")
	}

	caller, _ := c.Get(middleware.LocalsCaller).(*security.CallerClaims)
	var tenantID uuid.UUID
	var tenantUserID uuid.UUID

	// Check query params fallback
	if rawTenant := c.QueryParam("tenantId"); rawTenant != "" {
		tenantID, _ = uuid.Parse(rawTenant)
	}
	if rawUser := c.QueryParam("tenantUserId"); rawUser != "" {
		tenantUserID, _ = uuid.Parse(rawUser)
	}

	if (tenantID == uuid.Nil || tenantUserID == uuid.Nil) && caller != nil {
		tenantID = caller.TenantID
		tenantUserID = caller.TenantUserID
	}

	// Fallback to default simulator tenant and F0 if admin preview
	if tenantID == uuid.Nil {
		tenantID, _ = uuid.Parse("00000000-0000-0000-0000-000000005101")
	}
	if tenantUserID == uuid.Nil {
		tenantUserID, _ = uuid.Parse("10000000-0000-0000-0000-000000000001")
	}

	detail, err := h.tradeQuerySvc.GetTradeDetail(c.Request().Context(), tenantID, tenantUserID, ticket)
	if err != nil {
		if errors.Is(err, service.ErrTradeNotFound) {
			return response.NotFound(c, "trade not found")
		}
		if errors.Is(err, service.ErrTradeAccessDenied) {
			return response.Forbidden(c, "trade outside your affiliate scope")
		}
		h.logger.Error("failed to get trade detail by ticket", logger.Error(err))
		return response.InternalError(c, "failed to get trade detail", err)
	}

	return response.Success(c, http.StatusOK, "trade detail retrieved", detail)
}

// ListTrades handles GET /api/v1/wallet/trades/:tenantId/:tenantUserId
func (h *TradeQueryHandler) ListTrades(c echo.Context) error {
	tenantID, err := uuid.Parse(c.Param("tenantId"))
	if err != nil {
		return response.BadRequest(c, "invalid tenantId")
	}

	tenantUserID, err := uuid.Parse(c.Param("tenantUserId"))
	if err != nil {
		return response.BadRequest(c, "invalid tenantUserId")
	}

	limit := 20
	if lStr := c.QueryParam("limit"); lStr != "" {
		if l, err := strconv.Atoi(lStr); err == nil && l > 0 {
			limit = l
		}
	}

	offset := 0
	if oStr := c.QueryParam("offset"); oStr != "" {
		if o, err := strconv.Atoi(oStr); err == nil && o >= 0 {
			offset = o
		}
	}

	trades, err := h.tradeQuerySvc.ListTrades(c.Request().Context(), tenantID, tenantUserID, limit, offset)
	if err != nil {
		h.logger.Error("failed to list trades", logger.Error(err))
		return response.InternalError(c, "failed to list trades", err)
	}

	return response.Success(c, http.StatusOK, "trades retrieved", trades)
}

// GetOverviewAnalytics handles GET /api/v1/wallet/analytics/overview/:tenantId/:tenantUserId
func (h *TradeQueryHandler) GetOverviewAnalytics(c echo.Context) error {
	tenantID, err := uuid.Parse(c.Param("tenantId"))
	if err != nil {
		return response.BadRequest(c, "invalid tenantId")
	}

	tenantUserID, err := uuid.Parse(c.Param("tenantUserId"))
	if err != nil {
		return response.BadRequest(c, "invalid tenantUserId")
	}

	overview, err := h.tradeQuerySvc.GetOverviewAnalytics(c.Request().Context(), tenantID, tenantUserID)
	if err != nil {
		h.logger.Error("failed to get overview analytics", logger.Error(err))
		return response.InternalError(c, "failed to get overview analytics", err)
	}

	return response.Success(c, http.StatusOK, "overview analytics retrieved", overview)
}

// GetOverviewAnalyticsDefault handles GET /api/v1/analytics/overview or GET /api/v1/wallet/analytics/overview
func (h *TradeQueryHandler) GetOverviewAnalyticsDefault(c echo.Context) error {
	caller, _ := c.Get(middleware.LocalsCaller).(*security.CallerClaims)
	var tenantID uuid.UUID
	var tenantUserID uuid.UUID

	if rawTenant := c.QueryParam("tenantId"); rawTenant != "" {
		tenantID, _ = uuid.Parse(rawTenant)
	}
	if rawUser := c.QueryParam("tenantUserId"); rawUser != "" {
		tenantUserID, _ = uuid.Parse(rawUser)
	}

	if (tenantID == uuid.Nil || tenantUserID == uuid.Nil) && caller != nil {
		tenantID = caller.TenantID
		tenantUserID = caller.TenantUserID
	}

	if tenantID == uuid.Nil {
		tenantID, _ = uuid.Parse("00000000-0000-0000-0000-000000005101")
	}
	if tenantUserID == uuid.Nil {
		tenantUserID, _ = uuid.Parse("10000000-0000-0000-0000-000000000001")
	}

	overview, err := h.tradeQuerySvc.GetOverviewAnalytics(c.Request().Context(), tenantID, tenantUserID)
	if err != nil {
		h.logger.Error("failed to get default overview analytics", logger.Error(err))
		return response.InternalError(c, "failed to get overview analytics", err)
	}

	return response.Success(c, http.StatusOK, "overview analytics retrieved", overview)
}
