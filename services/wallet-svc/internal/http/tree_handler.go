package http

import (
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	coremw "github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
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
	if denied, err := denyForeignBody(ctx, tID, tuID); denied {
		return err
	}

	linkedUser, err := h.treeService.LinkReferral(ctx.Request().Context(), tID, tuID, body.ReferralCode)
	if err != nil {
		return response.Error(ctx, http.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, http.StatusOK, "referral link successful", linkedUser)
}

// GetMyNode godoc
// @Summary Get My Tree Node
// @Description Returns the caller's own role, referral code and upline link in the tenant tree. Identity comes only from the token (tenant_id, tenant_user_id); tokens without tenant claims are rejected.
// @Tags Tree & Referrals
// @Produce json
// @Security BearerAuth
// @Success 200 {object} response.ResponseModel{data=dto.TreeMeResponse} "Tree node retrieved"
// @Failure 400 {object} response.ResponseModel "Token has no tenant membership"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 404 {object} response.ResponseModel "Membership not found"
// @Router /tree/me [get]
func (h *TreeHandler) GetMyNode(ctx echo.Context) error {
	caller, _ := ctx.Get(coremw.LocalsCaller).(*security.CallerClaims)
	if caller == nil {
		return response.Unauthorized(ctx, "Authentication required")
	}
	if caller.TenantID == uuid.Nil || caller.TenantUserID == uuid.Nil {
		return response.BadRequest(ctx, "token has no tenant membership")
	}

	tu, err := h.treeService.GetMembership(ctx.Request().Context(), caller.TenantID, caller.TenantUserID)
	if errors.Is(err, service.ErrMembershipNotFound) {
		return response.NotFound(ctx, "tenant membership not found")
	}
	if err != nil {
		h.logger.Error("failed to get tree node", logger.Error(err))
		return response.InternalError(ctx, "failed to get tree node", err)
	}

	return response.Success(ctx, http.StatusOK, "tree node retrieved", toTreeMeResponse(tu))
}

// toTreeMeResponse maps a membership to the /tree/me contract; F2 never exposes a referral code.
func toTreeMeResponse(tu *entity.TenantUser) dto.TreeMeResponse {
	resp := dto.TreeMeResponse{
		TenantID:     tu.TenantID.String(),
		TenantUserID: tu.ID.String(),
		Role:         tu.Role,
	}
	if tu.Role != entity.RoleF2 && tu.ReferralCode != nil {
		code := *tu.ReferralCode
		resp.ReferralCode = &code
	}
	if tu.ParentTenantUserID != nil {
		parent := tu.ParentTenantUserID.String()
		resp.ParentTenantUserID = &parent
	}
	if tu.LinkedAt != nil {
		linked := tu.LinkedAt.UTC().Format(time.RFC3339)
		resp.LinkedAt = &linked
	}
	return resp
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
