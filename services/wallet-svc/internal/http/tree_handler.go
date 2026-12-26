package http

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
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
// @Summary Create Master IB (F0) (SUPER_ADMIN)
// @Description Makes a user the top-level IB of a tenant. A user who already logged in via SSO (unlinked, no downline) is promoted; external_uuid is then optional.
// @Tags Tree & Referrals
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.CreateF0Request true "F0 Creation Payload"
// @Success 201 {object} response.ResponseModel{data=entity.TenantUser} "F0 created"
// @Failure 400 {object} response.ResponseModel "Bad request, the tenant already has an F0, the user is linked in the tree, or the code is taken"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 422 {object} response.ResponseModel "member_suspended"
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

	if denied, err := denyOutOfScope(ctx, tID); denied {
		return err
	}

	var f0 *entity.TenantUser
	err = withAudit(ctx, func(txCtx context.Context) (adminaccess.Entry, error) {
		var err error
		if f0, err = h.treeService.CreateF0(txCtx, tID, body.UserID, body.ExternalUUID, body.ReferralCode, adminaccess.From(ctx).IsSuperAdmin()); err != nil {
			return adminaccess.Entry{}, err
		}
		return memberAudit("tree.create_f0", tID, f0), nil
	})
	if errors.Is(err, service.ErrMembershipNotFound) {
		return response.NotFound(ctx, err.Error())
	}
	if err != nil {
		return memberActionError(ctx, http.StatusBadRequest, err)
	}

	return response.Success(ctx, http.StatusCreated, "F0 master IB created", f0)
}

// RegisterTrader godoc
// @Summary Register Trader in Tenant (member or SUPER_ADMIN)
// @Description Returns the membership of external_uuid. A member may only name their own; a super admin also creates a missing one, as an unlinked F2. Admins also get parent_tenant_user_id and tree_path.
// @Tags Tree & Referrals
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.RegisterTraderRequest true "Register Trader Payload"
// @Success 200 {object} response.ResponseModel{data=dto.MemberResponse} "Trader registered"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 403 {object} response.ResponseModel "Not the member's own identity, or an operator"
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

	if denied, err := denyOutOfScope(ctx, tID); denied {
		return err
	}

	var tu *entity.TenantUser
	err = withAudit(ctx, func(txCtx context.Context) (adminaccess.Entry, error) {
		var err error
		if tu, err = h.treeService.RegisterTrader(txCtx, tID, body.UserID, body.ExternalUUID, adminaccess.From(ctx).IsSuperAdmin()); err != nil {
			return adminaccess.Entry{}, err
		}
		return memberAudit("tree.register_trader", tID, tu), nil
	})
	if errors.Is(err, service.ErrMembershipNotFound) {
		return response.NotFound(ctx, err.Error())
	}
	if err != nil {
		return requestError(ctx, http.StatusBadRequest, err)
	}

	return response.Success(ctx, http.StatusOK, "trader registered in tenant", memberView(ctx, tu, false))
}

// LinkReferral godoc
// @Summary Link User to Referral Code (member or SUPER_ADMIN)
// @Description Binds a trader or IB to an upline using a referral code, once: an F0's code makes them F1 with a code of their own, an F1's code makes them F2. Admins also get parent_tenant_user_id and tree_path.
// @Tags Tree & Referrals
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.LinkReferralRequest true "Link Referral Payload"
// @Success 200 {object} response.ResponseModel{data=dto.MemberResponse} "Referral linked"
// @Failure 400 {object} response.ResponseModel "Bad request, unknown code, or the user already has an upline"
// @Failure 403 {object} response.ResponseModel "Another member's account, or an operator"
// @Failure 404 {object} response.ResponseModel "Tenant user not found"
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

	var linkedUser *entity.TenantUser
	err = withAudit(ctx, func(txCtx context.Context) (adminaccess.Entry, error) {
		var err error
		if linkedUser, err = h.treeService.LinkReferral(txCtx, tID, tuID, body.ReferralCode); err != nil {
			return adminaccess.Entry{}, err
		}
		return memberAudit("tree.link", tID, linkedUser), nil
	})
	if err != nil {
		return requestError(ctx, http.StatusBadRequest, err)
	}

	return response.Success(ctx, http.StatusOK, "referral link successful", memberView(ctx, linkedUser, false))
}

// GetMyNode godoc
// @Summary Get My Tree Node
// @Description Returns the caller's own role, referral code and link time in the tenant tree; the upline is never shown. Identity comes only from the token (tenant_id, tenant_user_id); tokens without tenant claims are rejected.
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
		h.logger.WithContext(ctx.Request().Context()).Error("failed to get tree node", logger.Error(err))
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
	if tu.LinkedAt != nil {
		linked := tu.LinkedAt.UTC().Format(time.RFC3339)
		resp.LinkedAt = &linked
	}
	return resp
}

// GetDownline godoc
// @Summary Get Downline Tree
// @Description Retrieves downline tree hierarchy (transparent downwards, hiding upline). An F0 gets its F1s and their F2s plus unlinked, the members without an upline; an F1 gets its F2s and no unlinked. Admins also get tree_path on every node.
// @Tags Tree & Referrals
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param tenantUserId path string true "Tenant User UUID"
// @Success 200 {object} response.ResponseModel{data=object{viewer=dto.MemberResponse,downlines=[]dto.MemberResponse,unlinked=[]dto.MemberResponse}} "Downline retrieved"
// @Failure 400 {object} response.ResponseModel "Invalid UUID"
// @Failure 403 {object} response.ResponseModel "The viewer is an F2, another member's account, or a tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "Tenant user not found"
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

	viewer, downlines, err := h.treeService.GetDownline(viewerContext(ctx), tID, tuID)
	if err != nil {
		return requestError(ctx, http.StatusForbidden, err)
	}

	data := echo.Map{
		"viewer":    memberView(ctx, viewer, false),
		"downlines": memberViews(ctx, downlines),
	}

	// For F0 IB, also retrieve unlinked traders who have no parent code
	if viewer.Role == entity.RoleF0 {
		unlinked, err := h.treeService.GetUnlinked(ctx.Request().Context(), viewer)
		if err != nil {
			return requestError(ctx, http.StatusForbidden, err)
		}
		data["unlinked"] = memberViews(ctx, unlinked)
	}

	return response.Success(ctx, http.StatusOK, "downline retrieved", data)
}

// memberView hides the tree path, and the upline unless withParent, from everyone but admins.
func memberView(ctx echo.Context, tu *entity.TenantUser, withParent bool) any {
	if isAdminCaller(ctx) {
		return tu
	}
	view := dto.MemberResponse{
		ID: tu.ID, TenantID: tu.TenantID, UserID: tu.UserID, ExternalUserUUID: tu.ExternalUserUUID, Role: tu.Role,
		ReferralCode: tu.ReferralCode, LinkedAt: tu.LinkedAt, Status: tu.Status, CreatedAt: tu.CreatedAt, UpdatedAt: tu.UpdatedAt,
		UserName: tu.UserName, UserEmail: tu.UserEmail, AccountNumber: tu.AccountNumber, RebateRate: tu.RebateRate,
		TotalLots: tu.TotalLots, TotalCommission: tu.TotalCommission,
		BranchRebate: tu.BranchRebate, ViewerCommission: tu.ViewerCommission,
	}
	if withParent {
		view.ParentTenantUserID = tu.ParentTenantUserID
	}
	return view
}

// memberViews maps downline nodes; their parent is the viewer or someone below the viewer.
func memberViews(ctx echo.Context, nodes []*entity.TenantUser) []any {
	views := make([]any, len(nodes))
	for i, n := range nodes {
		views[i] = memberView(ctx, n, true)
	}
	return views
}

func memberAudit(action string, tenantID uuid.UUID, tu *entity.TenantUser) adminaccess.Entry {
	return adminaccess.Entry{
		Action:     action,
		Category:   adminaccess.CategoryTenant,
		TenantID:   &tenantID,
		TargetType: "tenant_user",
		TargetID:   tu.ID.String(),
		NewValue: map[string]any{
			"user_id": tu.UserID, "role": tu.Role, "referral_code": tu.ReferralCode, "parent_tenant_user_id": tu.ParentTenantUserID,
		},
	}
}
