package http

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

// MoveBranch godoc
// @Summary Move a Branch (SUPER_ADMIN)
// @Description Puts every F2 of one F1 under another. Trades closed before the move keep paying the old F1 at the old rates.
// @Tags Tree & Referrals
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.MoveBranchRequest true "Branch to move"
// @Success 200 {object} response.ResponseModel{data=dto.MoveBranchResponse} "Branch moved"
// @Failure 400 {object} response.ResponseModel "Bad request or invalid_reason"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Failure 422 {object} response.ResponseModel "invalid_branch: not two different F1s of the tenant"
// @Router /tree/move-branch [post]
func (h *TreeHandler) MoveBranch(ctx echo.Context) error {
	var body dto.MoveBranchRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	tenantID, err := uuid.Parse(body.TenantID)
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_id")
	}
	from, err := uuid.Parse(body.FromF1ID)
	if err != nil {
		return response.BadRequest(ctx, "invalid from_f1_id")
	}
	to, err := uuid.Parse(body.ToF1ID)
	if err != nil {
		return response.BadRequest(ctx, "invalid to_f1_id")
	}
	if denied, err := denyOutOfScope(ctx, tenantID); denied {
		return err
	}
	adminID, ok := reviewerID(ctx)
	if !ok {
		return response.Forbidden(ctx, "admin identity required")
	}

	moved := 0
	err = withAudit(ctx, func(txCtx context.Context) (adminaccess.Entry, error) {
		var err error
		if moved, err = h.treeService.MoveBranch(txCtx, tenantID, from, to, body.Reason, adminID); err != nil {
			return adminaccess.Entry{}, err
		}
		return adminaccess.Entry{
			Action:     "tree.move_branch",
			Category:   adminaccess.CategoryTenant,
			TenantID:   &tenantID,
			TargetType: "tenant_user",
			TargetID:   from.String(),
			OldValue:   map[string]any{"f1_id": from},
			NewValue:   map[string]any{"f1_id": to, "moved": moved, "reason": body.Reason},
		}, nil
	})
	if err != nil {
		return memberActionError(ctx, http.StatusBadRequest, err)
	}
	return response.Success(ctx, http.StatusOK, "branch moved", dto.MoveBranchResponse{Moved: moved})
}

// ReplaceF0 godoc
// @Summary Replace the Master IB (SUPER_ADMIN)
// @Description Hands the tree, its R1 deals and, without a new code, the referral code to another member. The old F0 becomes an unlinked F2 and keeps his balance; trades closed before the change still pay him.
// @Tags Tree & Referrals
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.ReplaceF0Request true "New F0"
// @Success 200 {object} response.ResponseModel{data=entity.TenantUser} "New F0"
// @Failure 400 {object} response.ResponseModel "Bad request, invalid_reason, or the user cannot become F0"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Failure 422 {object} response.ResponseModel "tenant_has_no_f0 or member_suspended"
// @Router /tree/replace-f0 [post]
func (h *TreeHandler) ReplaceF0(ctx echo.Context) error {
	var body dto.ReplaceF0Request
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	tenantID, err := uuid.Parse(body.TenantID)
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_id")
	}
	if body.NewUserID == 0 {
		return response.BadRequest(ctx, "new_user_id is required")
	}
	if denied, err := denyOutOfScope(ctx, tenantID); denied {
		return err
	}
	adminID, ok := reviewerID(ctx)
	if !ok {
		return response.Forbidden(ctx, "admin identity required")
	}

	var newF0 *entity.TenantUser
	err = withAudit(ctx, func(txCtx context.Context) (adminaccess.Entry, error) {
		f0, old, err := h.treeService.ReplaceF0(txCtx, service.ReplaceF0Command{
			TenantID:     tenantID,
			NewUserID:    body.NewUserID,
			ExternalUUID: body.ExternalUUID,
			ReferralCode: body.ReferralCode,
			Reason:       body.Reason,
			AdminID:      adminID,
		})
		if err != nil {
			return adminaccess.Entry{}, err
		}
		newF0 = f0
		return adminaccess.Entry{
			Action:     "tree.replace_f0",
			Category:   adminaccess.CategoryTenant,
			TenantID:   &tenantID,
			TargetType: "tenant_user",
			TargetID:   f0.ID.String(),
			OldValue:   map[string]any{"f0_id": old.ID, "user_id": old.UserID, "referral_code": old.ReferralCode},
			NewValue:   map[string]any{"f0_id": f0.ID, "user_id": f0.UserID, "referral_code": f0.ReferralCode, "reason": body.Reason},
		}, nil
	})
	if err != nil {
		return memberActionError(ctx, http.StatusBadRequest, err)
	}
	return response.Success(ctx, http.StatusOK, "F0 replaced", newF0)
}

// SuspendMember godoc
// @Summary Suspend Member (Admin)
// @Description The member cannot sign in or withdraw but still receives commission.
// @Tags Members
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param tenantUserId path string true "Tenant User UUID"
// @Param request body dto.AdminReasonRequest true "Reason"
// @Success 200 {object} response.ResponseModel{data=entity.TenantUser} "Member suspended"
// @Failure 400 {object} response.ResponseModel "Bad request or invalid_reason"
// @Failure 403 {object} response.ResponseModel "Not an admin, or a tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "Tenant user not found"
// @Failure 409 {object} response.ResponseModel "member_is_f0 or member_state_unchanged"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Router /members/{tenantId}/{tenantUserId}/suspend [post]
func (h *TreeHandler) SuspendMember(ctx echo.Context) error {
	return h.setMemberActive(ctx, false)
}

// ActivateMember godoc
// @Summary Activate Member (Admin)
// @Tags Members
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param tenantUserId path string true "Tenant User UUID"
// @Param request body dto.AdminReasonRequest true "Reason"
// @Success 200 {object} response.ResponseModel{data=entity.TenantUser} "Member activated"
// @Failure 400 {object} response.ResponseModel "Bad request or invalid_reason"
// @Failure 403 {object} response.ResponseModel "Not an admin, or a tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "Tenant user not found"
// @Failure 409 {object} response.ResponseModel "member_state_unchanged: already active"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Router /members/{tenantId}/{tenantUserId}/activate [post]
func (h *TreeHandler) ActivateMember(ctx echo.Context) error {
	return h.setMemberActive(ctx, true)
}

func (h *TreeHandler) setMemberActive(ctx echo.Context, active bool) error {
	tenantID, tenantUserID, adminID, handled, err := adminWalletTarget(ctx)
	if handled {
		return err
	}
	var body dto.AdminReasonRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	action, message, before := "member.suspend", "member suspended", entity.MemberStatusActive
	if active {
		action, message, before = "member.activate", "member activated", entity.MemberStatusSuspended
	}

	var member *entity.TenantUser
	err = withAudit(ctx, func(txCtx context.Context) (adminaccess.Entry, error) {
		var err error
		if member, err = h.treeService.SetMemberActive(txCtx, tenantID, tenantUserID, active, body.Reason, adminID); err != nil {
			return adminaccess.Entry{}, err
		}
		return adminaccess.Entry{
			Action:     action,
			Category:   adminaccess.CategoryMember,
			TenantID:   &tenantID,
			TargetType: "tenant_user",
			TargetID:   tenantUserID.String(),
			OldValue:   map[string]any{"status": before},
			NewValue:   map[string]any{"status": member.Status, "reason": body.Reason},
		}, nil
	})
	if err != nil {
		return memberActionError(ctx, http.StatusBadRequest, err)
	}
	return response.Success(ctx, http.StatusOK, message, member)
}

// memberRefusals carry a code because clients branch on it; never rename one.
var memberRefusals = []struct {
	err    error
	status int
	code   string
}{
	{service.ErrInvalidReason, http.StatusBadRequest, "invalid_reason"},
	{service.ErrMemberIsF0, http.StatusConflict, "member_is_f0"},
	{service.ErrMemberStateUnchanged, http.StatusConflict, "member_state_unchanged"},
	{service.ErrMemberSuspended, http.StatusUnprocessableEntity, "member_suspended"},
	{service.ErrInvalidBranchMove, http.StatusUnprocessableEntity, "invalid_branch"},
	{service.ErrF0NotFound, http.StatusUnprocessableEntity, "tenant_has_no_f0"},
	{service.ErrWalletNotFoundOrNotOwned, http.StatusNotFound, "wallet_not_found"},
	{service.ErrPayoutWalletInUse, http.StatusConflict, "wallet_in_use"},
	{service.ErrAddressSanctioned, http.StatusUnprocessableEntity, "address_sanctioned"},
}

// memberActionError answers a refusal with its code; any other error goes through requestError with the given status.
func memberActionError(ctx echo.Context, status int, err error) error {
	if errors.Is(err, service.ErrAddressScreenUnavailable) {
		ctx.Set(response.ErrorLocalsKey, err)
		return response.ErrorWithCode(ctx, http.StatusServiceUnavailable, "address_screen_unavailable", service.ErrAddressScreenUnavailable.Error(), nil)
	}
	for _, r := range memberRefusals {
		if errors.Is(err, r.err) {
			return response.ErrorWithCode(ctx, r.status, r.code, r.err.Error(), nil)
		}
	}
	return requestError(ctx, status, err)
}
