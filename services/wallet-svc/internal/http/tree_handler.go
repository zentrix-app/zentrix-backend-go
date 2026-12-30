package http

import (
	"cmp"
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

// RegisterTrader godoc
// @Summary Register Trader in Tenant (member or SUPER_ADMIN)
// @Description Returns the membership of external_uuid. A member may only name their own; a super admin also creates a missing one, as an unlinked F2. Admins also get parent_tenant_user_id and tree_path.
// @Tags Tree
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

// GetMyNode godoc
// @Summary Get My Tree Node
// @Description Returns the caller's own role and link time in the tenant tree; the upline is never shown. Identity comes only from the token (tenant_id, tenant_user_id); tokens without tenant claims are rejected.
// @Tags Tree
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

// toTreeMeResponse maps a membership to the /tree/me contract.
func toTreeMeResponse(tu *entity.TenantUser) dto.TreeMeResponse {
	resp := dto.TreeMeResponse{
		TenantID:     tu.TenantID.String(),
		TenantUserID: tu.ID.String(),
		Role:         tu.Role,
	}
	if tu.LinkedAt != nil {
		linked := tu.LinkedAt.UTC().Format(time.RFC3339)
		resp.LinkedAt = &linked
	}
	return resp
}

// GetDownline godoc
// @Summary Get Downline Tree
// @Description Retrieves downline tree hierarchy (transparent downwards, hiding upline). An F0 gets its F1s and their F2s plus unlinked, its F2s without an agent; an F1 gets its F2s and no unlinked. On each downline node `flow` is where the rebate of their trades that paid the viewer went. On an F1's own node `rebate_rate` is the R2 he gives and `received_rate` the R1 he gets. Admins also get tree_path on every node.
// @Tags Tree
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
		"viewer":    viewerNode(ctx, viewer),
		"downlines": memberViews(ctx, downlines),
	}

	// For F0 IB, also retrieve the traders without an agent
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
		LinkedAt: tu.LinkedAt, Status: tu.Status, CreatedAt: tu.CreatedAt, UpdatedAt: tu.UpdatedAt,
		SignedIn: tu.SignedIn, UserName: tu.UserName, UserEmail: cmp.Or(tu.ContactEmail, tu.UserEmail), AccountNumber: tu.AccountNumber, RebateRate: tu.RebateRate,
		TotalLots: tu.TotalLots, TotalCommission: tu.TotalCommission,
		BranchRebate: tu.BranchRebate, ViewerCommission: tu.ViewerCommission, Flow: tu.Flow,
	}
	if withParent {
		view.ParentTenantUserID = tu.ParentTenantUserID
	}
	return view
}

// viewerNode is the viewer's own node; an F1 also sees the rate he receives.
func viewerNode(ctx echo.Context, tu *entity.TenantUser) any {
	view := memberView(ctx, tu, false)
	if own, ok := view.(dto.MemberResponse); ok && tu.Role == entity.RoleF1 {
		return dto.AgentNodeResponse{MemberResponse: own, ReceivedRate: tu.ReceivedRate}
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
			"user_id": tu.UserID, "role": tu.Role, "parent_tenant_user_id": tu.ParentTenantUserID,
		},
	}
}
