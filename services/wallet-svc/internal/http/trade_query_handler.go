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

// GetTradeDetailByTicket handles GET /api/v1/wallet/trades/:ticket (viewer from resolveQueryViewer).
func (h *TradeQueryHandler) GetTradeDetailByTicket(c echo.Context) error {
	ticket := c.Param("ticket")
	if ticket == "" {
		return response.BadRequest(c, "missing ticket")
	}

	tenantID, tenantUserID, handled, err := resolveQueryViewer(c)
	if handled {
		return err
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

	return h.listTrades(c, tenantID, tenantUserID)
}

// ListTradesDefault handles GET /api/v1/wallet/trades (viewer from resolveQueryViewer).
func (h *TradeQueryHandler) ListTradesDefault(c echo.Context) error {
	tenantID, tenantUserID, handled, err := resolveQueryViewer(c)
	if handled {
		return err
	}
	return h.listTrades(c, tenantID, tenantUserID)
}

func (h *TradeQueryHandler) listTrades(c echo.Context, tenantID, tenantUserID uuid.UUID) error {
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
		if handled, rErr := writeViewerError(c, err); handled {
			return rErr
		}
		h.logger.Error("failed to list trades", logger.Error(err))
		return response.InternalError(c, "failed to list trades", err)
	}

	return response.Success(c, http.StatusOK, "trades retrieved", trades)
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
		if handled, rErr := writeViewerError(c, err); handled {
			return rErr
		}
		h.logger.Error("failed to get overview analytics", logger.Error(err))
		return response.InternalError(c, "failed to get overview analytics", err)
	}

	return response.Success(c, http.StatusOK, "overview analytics retrieved", overview)
}

// GetOverviewAnalyticsDefault handles GET /api/v1/analytics/overview and /api/v1/wallet/analytics/overview.
func (h *TradeQueryHandler) GetOverviewAnalyticsDefault(c echo.Context) error {
	tenantID, tenantUserID, handled, err := resolveQueryViewer(c)
	if handled {
		return err
	}

	overview, err := h.tradeQuerySvc.GetOverviewAnalytics(c.Request().Context(), tenantID, tenantUserID)
	if err != nil {
		if handled, rErr := writeViewerError(c, err); handled {
			return rErr
		}
		h.logger.Error("failed to get default overview analytics", logger.Error(err))
		return response.InternalError(c, "failed to get overview analytics", err)
	}

	return response.Success(c, http.StatusOK, "overview analytics retrieved", overview)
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
	return tenantID, tenantUserID, false, nil
}
