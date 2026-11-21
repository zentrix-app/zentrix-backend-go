package http

import (
	"net/http"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

type TreeHandler struct {
	logger      logger.Logger
	treeService service.TreeService
}

func NewTreeHandler(log logger.Logger, treeService service.TreeService) *TreeHandler {
	return &TreeHandler{
		logger:      log,
		treeService: treeService,
	}
}

// CreateF0 godoc
// @Summary Create Master IB (F0)
// @Description Admin endpoint to make a user the top-level IB of a tenant. A user who already logged in via SSO (unlinked, no downline) is promoted; external_uuid is then optional.
// @Tags Tree & Referrals
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.CreateF0Request true "F0 Creation Payload"
// @Success 201 {object} response.ResponseModel "F0 created"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /tree/f0 [post]
func (h *TreeHandler) CreateF0(ctx echo.Context) error {
	var body dto.CreateF0Request
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	tID, err := uuid.Parse(body.TenantID)
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_id")
	}
	// external_uuid is only needed when the user has never logged in to this broker;
	// otherwise the membership created at their first SSO login is promoted.
	if body.UserID == 0 || body.ReferralCode == "" {
		return response.BadRequest(ctx, "user_id and referral_code are required")
	}

	f0, err := h.treeService.CreateF0(ctx.Request().Context(), tID, body.UserID, body.ExternalUUID, body.ReferralCode)
	if err != nil {
		return response.Error(ctx, http.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, http.StatusCreated, "F0 master IB created", f0)
}

// RegisterTrader godoc
// @Summary Register Trader in Tenant
// @Description Registers a trader under a broker tenant.
// @Tags Tree & Referrals
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.RegisterTraderRequest true "Register Trader Payload"
// @Success 200 {object} response.ResponseModel "Trader registered"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /tree/register-trader [post]
func (h *TreeHandler) RegisterTrader(ctx echo.Context) error {
	var body dto.RegisterTraderRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	tID, err := uuid.Parse(body.TenantID)
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_id")
	}

	tu, err := h.treeService.RegisterTrader(ctx.Request().Context(), tID, body.UserID, body.ExternalUUID)
	if err != nil {
		return response.Error(ctx, http.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, http.StatusOK, "trader registered in tenant", tu)
}

// LinkReferral godoc
// @Summary Link User to Referral Code
// @Description Binds a trader or IB to an upline using a referral code.
// @Tags Tree & Referrals
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.LinkReferralRequest true "Link Referral Payload"
// @Success 200 {object} response.ResponseModel "Referral linked"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /tree/link [post]
func (h *TreeHandler) LinkReferral(ctx echo.Context) error {
	var body dto.LinkReferralRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	tID, err := uuid.Parse(body.TenantID)
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_id")
	}
	tuID, err := uuid.Parse(body.TenantUserID)
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_user_id")
	}

	linkedUser, err := h.treeService.LinkReferral(ctx.Request().Context(), tID, tuID, body.ReferralCode)
	if err != nil {
		return response.Error(ctx, http.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, http.StatusOK, "referral link successful", linkedUser)
}

// GetDownline godoc
// @Summary Get Downline Tree
// @Description Retrieves downline tree hierarchy (transparent downwards, hiding upline).
// @Tags Tree & Referrals
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param tenantUserId path string true "Tenant User UUID"
// @Success 200 {object} response.ResponseModel "Downline retrieved"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /tree/{tenantId}/{tenantUserId} [get]
func (h *TreeHandler) GetDownline(ctx echo.Context) error {
	tID, err := uuid.Parse(ctx.Param("tenantId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenantId")
	}
	tuID, err := uuid.Parse(ctx.Param("tenantUserId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenantUserId")
	}

	viewer, downlines, err := h.treeService.GetDownline(ctx.Request().Context(), tID, tuID)
	if err != nil {
		return response.Error(ctx, http.StatusForbidden, err.Error(), err)
	}

	data := echo.Map{
		"viewer":    viewer,
		"downlines": downlines,
	}

	// For F0 IB, also retrieve unlinked traders who have no parent code
	if viewer.Role == entity.RoleF0 {
		unlinked, err := h.treeService.GetUnlinked(ctx.Request().Context(), tID)
		if err == nil && unlinked != nil {
			data["unlinked"] = unlinked
		} else {
			data["unlinked"] = []*entity.TenantUser{}
		}
	}

	return response.Success(ctx, http.StatusOK, "downline retrieved", data)
}
