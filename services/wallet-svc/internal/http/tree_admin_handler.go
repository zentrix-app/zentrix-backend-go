package http

import (
	"context"
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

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
