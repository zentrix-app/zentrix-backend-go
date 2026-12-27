package http

import (
	"context"
	"errors"
	"net/http"
	"regexp"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	coremw "github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

// Must hold a real hash: a confirm overwrites the tx_hash stored at broadcast.
var txHashRegex = regexp.MustCompile(`^0x[0-9a-fA-F]{64}$`)

var errOverrideDenied = errors.New("only a super admin can override the chain check")

// withdrawalRuleErrors refuse a well-formed withdrawal because of a business rule; adminRefusals has their codes.
var withdrawalRuleErrors = []error{
	service.ErrWithdrawalAboveMax, service.ErrWithdrawalsDisabled, service.ErrMemberSuspended,
	service.ErrKYCRequired, service.ErrPayoutWalletCoolingDown,
	repository.ErrWalletFrozen, repository.ErrNegativeBalanceBlock,
}

// userWithdrawalLimits adds the caller's own allowance; null means approval is off.
type userWithdrawalLimits struct {
	service.WithdrawalLimits
	AutoApproveRemaining *decimal.Decimal `json:"auto_approve_remaining"`
}

// adminWithdrawalLimits adds what an operator may approve.
type adminWithdrawalLimits struct {
	service.WithdrawalLimits
	OperatorApprovalMax decimal.Decimal `json:"operator_approval_max"`
}

type WithdrawalHandler struct {
	logger    logger.Logger
	walletSvc service.WalletService
}

func NewWithdrawalHandler(log logger.Logger, walletSvc service.WalletService) *WithdrawalHandler {
	return &WithdrawalHandler{
		logger:    log,
		walletSvc: walletSvc,
	}
}

// RequestWithdrawal godoc
// @Summary Request USDT Withdrawal (BEP-20) (member or SUPER_ADMIN)
// @Description Submits a withdrawal request (1 USD = 1 USDT, min 10 USDT, fee 0.2 USDT). When the user's total of the last 24 hours exceeds the approval threshold it waits in PENDING_APPROVAL. Sending the same idempotency_key again returns the first withdrawal. approved_by, reviewed_by and requested_by_admin are returned to admins only.
// @Tags Withdrawals
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.RequestWithdrawalRequest true "Withdrawal Request Payload"
// @Success 201 {object} response.ResponseModel{data=entity.Withdrawal} "Withdrawal requested"
// @Failure 400 {object} response.ResponseModel "Bad request, insufficient balance, payout wallet not verified, or idempotency key used by another request"
// @Failure 403 {object} response.ResponseModel "Another member, or an operator"
// @Failure 404 {object} response.ResponseModel "Tenant user not found"
// @Failure 422 {object} response.ResponseModel "above_max_amount, wallet_frozen, member_suspended, negative_balance, withdrawals_disabled, kyc_required or payout_wallet_cooling_down"
// @Router /withdrawals/request [post]
func (h *WithdrawalHandler) RequestWithdrawal(ctx echo.Context) error {
	var body dto.RequestWithdrawalRequest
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
	uwID, err := uuid.Parse(body.UserWalletID)
	if err != nil {
		return response.BadRequest(ctx, "invalid user_wallet_id")
	}
	amount, err := decimal.NewFromString(body.Amount)
	if err != nil {
		return response.BadRequest(ctx, "invalid amount")
	}

	cmd := service.RequestWithdrawalCommand{
		TenantID:       tID,
		TenantUserID:   tuID,
		UserWalletID:   uwID,
		Amount:         amount,
		IdempotencyKey: body.IdempotencyKey,
		WalletAddress:  body.WalletAddress,
		AdminID:        actingAdmin(ctx),
	}
	var w *entity.Withdrawal
	err = withAudit(ctx, func(txCtx context.Context) (adminaccess.Entry, error) {
		var err error
		if w, err = h.walletSvc.RequestWithdrawal(txCtx, cmd); err != nil {
			return adminaccess.Entry{}, err
		}
		return adminaccess.Entry{
			Action:     "withdrawal.request",
			Category:   adminaccess.CategoryWithdrawal,
			TenantID:   &tID,
			TargetType: "withdrawal",
			TargetID:   w.ID.String(),
			NewValue:   map[string]any{"tenant_user_id": tuID, "amount": w.Amount, "status": w.Status},
		}, nil
	})
	if err != nil {
		for _, rule := range withdrawalRuleErrors {
			if errors.Is(err, rule) {
				return adminActionError(ctx, err, "failed to request withdrawal")
			}
		}
		return requestError(ctx, http.StatusBadRequest, err)
	}

	return response.Success(ctx, http.StatusCreated, "withdrawal requested", withoutAdminIDs(ctx, *w))
}

// ConfirmWithdrawal godoc
// @Summary Confirm On-Chain Withdrawal (Admin)
// @Description Closes a NEEDS_REVIEW withdrawal as CONFIRMED once the chain shows that tx_hash paid it; the block read from the chain replaces block_number. override_chain_check (super admin only) skips a refusal that allows it. Repeating it on a CONFIRMED withdrawal changes nothing.
// @Tags Withdrawals
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Withdrawal UUID"
// @Param request body dto.ConfirmWithdrawalRequest true "On-chain Confirmation Details"
// @Success 200 {object} response.ResponseModel{data=entity.Withdrawal} "Withdrawal confirmed"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 403 {object} response.ResponseModel "Tenant outside the admin's scope, or override_needs_super_admin"
// @Failure 404 {object} response.ResponseModel "withdrawal_not_found"
// @Failure 409 {object} response.ResponseModel "Not in review (withdrawal_state_changed), or the transaction did not pay this withdrawal"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Failure 503 {object} response.ResponseModel "The blockchain or the payout record cannot be read"
// @Router /withdrawals/{id}/confirm [post]
func (h *WithdrawalHandler) ConfirmWithdrawal(ctx echo.Context) error {
	wID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid withdrawal id")
	}

	var body dto.ConfirmWithdrawalRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	if !txHashRegex.MatchString(body.TxHash) {
		return response.BadRequest(ctx, "tx_hash must be a 0x-prefixed 32-byte hash")
	}
	if body.BlockNumber <= 0 {
		return response.BadRequest(ctx, "block_number must be positive")
	}

	adminID, ok := reviewerID(ctx)
	if !ok {
		return response.Forbidden(ctx, "admin identity required")
	}

	if handled, err := h.denyWithdrawalOutOfScope(ctx, wID); handled {
		return err
	}

	if body.OverrideChainCheck && !adminaccess.From(ctx).IsSuperAdmin() {
		return response.ErrorWithCode(ctx, http.StatusForbidden, "override_needs_super_admin", errOverrideDenied.Error(), errOverrideDenied)
	}

	w, err := h.walletSvc.AdminConfirmWithdrawal(ctx.Request().Context(), wID, body.BlockNumber, body.TxHash, adminID, body.OverrideChainCheck)
	if err != nil {
		return settlementError(ctx, err)
	}

	return response.Success(ctx, http.StatusOK, "withdrawal confirmed", w)
}

// FailWithdrawal godoc
// @Summary Fail and Refund Withdrawal (Admin)
// @Description Refunds a NEEDS_REVIEW withdrawal once the chain shows its transfer can never land. override_chain_check (super admin only) skips the check, but never after a transfer that succeeded.
// @Tags Withdrawals
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Withdrawal UUID"
// @Param request body dto.FailWithdrawalRequest true "Failure Reason"
// @Success 200 {object} response.ResponseModel{data=entity.Withdrawal} "Withdrawal failed and refunded"
// @Failure 400 {object} response.ResponseModel "Bad request or invalid_reason"
// @Failure 403 {object} response.ResponseModel "Tenant outside the admin's scope, or override_needs_super_admin"
// @Failure 404 {object} response.ResponseModel "withdrawal_not_found"
// @Failure 409 {object} response.ResponseModel "Not in review (withdrawal_state_changed), or the transfer succeeded or can still land"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Failure 503 {object} response.ResponseModel "The blockchain or the payout record cannot be read"
// @Router /withdrawals/{id}/fail [post]
func (h *WithdrawalHandler) FailWithdrawal(ctx echo.Context) error {
	wID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid withdrawal id")
	}

	var body dto.FailWithdrawalRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	adminID, ok := reviewerID(ctx)
	if !ok {
		return response.Forbidden(ctx, "admin identity required")
	}

	if handled, err := h.denyWithdrawalOutOfScope(ctx, wID); handled {
		return err
	}

	if body.OverrideChainCheck && !adminaccess.From(ctx).IsSuperAdmin() {
		return response.ErrorWithCode(ctx, http.StatusForbidden, "override_needs_super_admin", errOverrideDenied.Error(), errOverrideDenied)
	}

	w, err := h.walletSvc.AdminFailWithdrawal(ctx.Request().Context(), wID, body.Reason, adminID, body.OverrideChainCheck)
	if err != nil {
		return settlementError(ctx, err)
	}

	return response.Success(ctx, http.StatusOK, "withdrawal failed and refunded", w)
}

// GetLimits godoc
// @Summary Get Withdrawal Limits
// @Description max_amount is the lower of the wallet setting and what the payout vault accepts right now; approval_threshold 0 means no manual approval. Admins also get operator_approval_max. Users also get auto_approve_remaining, what they can still withdraw before the total of the last 24 hours needs an admin (null when approval is off).
// @Tags Withdrawals
// @Produce json
// @Security BearerAuth
// @Success 200 {object} response.ResponseModel{data=userWithdrawalLimits} "Withdrawal limits retrieved; admins get operator_approval_max instead of auto_approve_remaining"
// @Router /withdrawals/limits [get]
func (h *WithdrawalHandler) GetLimits(ctx echo.Context) error {
	caller, _ := ctx.Get(coremw.LocalsCaller).(*security.CallerClaims)
	if caller == nil {
		return response.Unauthorized(ctx, "Authentication required")
	}
	limits := h.walletSvc.WithdrawalLimits()
	if caller.IsAdmin {
		return response.Success(ctx, http.StatusOK, "withdrawal limits retrieved", adminWithdrawalLimits{limits, limits.OperatorApprovalMax})
	}
	if caller.TenantID == uuid.Nil || caller.TenantUserID == uuid.Nil {
		return response.Forbidden(ctx, "access denied: token has no tenant membership")
	}
	remaining, err := h.walletSvc.AutoApproveRemaining(ctx.Request().Context(), caller.TenantID, caller.TenantUserID)
	if err != nil {
		return response.InternalError(ctx, "failed to get withdrawal limits", err)
	}
	return response.Success(ctx, http.StatusOK, "withdrawal limits retrieved", userWithdrawalLimits{limits, remaining})
}

// ApproveWithdrawal godoc
// @Summary Approve Withdrawal (Admin)
// @Description PENDING_APPROVAL to PENDING; only now is it handed to payout. An operator may approve up to operator_approval_max. No body, but Content-Type must be application/json.
// @Tags Withdrawals
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Withdrawal UUID"
// @Success 200 {object} response.ResponseModel{data=entity.Withdrawal} "Withdrawal approved"
// @Failure 400 {object} response.ResponseModel "Invalid id"
// @Failure 403 {object} response.ResponseModel "Tenant outside the admin's scope, own_withdrawal (this admin created the withdrawal or its auto-withdraw setting) or above_operator_limit"
// @Failure 404 {object} response.ResponseModel "withdrawal_not_found"
// @Failure 409 {object} response.ResponseModel "withdrawal_state_changed: not waiting for approval"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Failure 422 {object} response.ResponseModel "above_max_amount, wallet_frozen, member_suspended, negative_balance, withdrawals_disabled, kyc_required or payout_wallet_cooling_down"
// @Router /withdrawals/{id}/approve [post]
func (h *WithdrawalHandler) ApproveWithdrawal(ctx echo.Context) error {
	wID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid withdrawal id")
	}
	adminID, ok := reviewerID(ctx)
	if !ok {
		return response.Forbidden(ctx, "admin identity required")
	}
	if handled, err := h.denyWithdrawalOutOfScope(ctx, wID); handled {
		return err
	}
	w, err := h.walletSvc.ApproveWithdrawal(ctx.Request().Context(), wID, adminID, adminaccess.From(ctx).IsSuperAdmin())
	if err != nil {
		return settlementError(ctx, err)
	}
	return response.Success(ctx, http.StatusOK, "withdrawal approved", w)
}

// CancelWithdrawal godoc
// @Summary Cancel My Withdrawal (member only)
// @Description The member takes back a withdrawal still in PENDING_APPROVAL; it becomes FAILED with failure_reason canceled_by_member and a full refund.
// @Tags Withdrawals
// @Produce json
// @Security BearerAuth
// @Param id path string true "Withdrawal UUID"
// @Success 200 {object} response.ResponseModel{data=entity.Withdrawal} "Withdrawal canceled and refunded"
// @Failure 400 {object} response.ResponseModel "Invalid id"
// @Failure 403 {object} response.ResponseModel "Not a member"
// @Failure 404 {object} response.ResponseModel "withdrawal_not_found: not the member's withdrawal"
// @Failure 409 {object} response.ResponseModel "withdrawal_state_changed: no longer waiting for approval"
// @Router /withdrawals/{id}/cancel [post]
func (h *WithdrawalHandler) CancelWithdrawal(ctx echo.Context) error {
	wID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid withdrawal id")
	}
	tenantID, tenantUserID, ok := memberIDs(ctx)
	if !ok {
		return response.Forbidden(ctx, "access denied: token has no tenant membership")
	}
	w, err := h.walletSvc.CancelWithdrawal(ctx.Request().Context(), wID, tenantID, tenantUserID)
	if err != nil {
		return settlementError(ctx, err)
	}
	return response.Success(ctx, http.StatusOK, "withdrawal canceled and refunded", withoutAdminIDs(ctx, *w))
}

// RejectWithdrawal godoc
// @Summary Reject and Refund Withdrawal (Admin)
// @Description PENDING_APPROVAL to FAILED with a full refund.
// @Tags Withdrawals
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Withdrawal UUID"
// @Param request body dto.AdminReasonRequest true "Reason"
// @Success 200 {object} response.ResponseModel{data=entity.Withdrawal} "Withdrawal rejected and refunded"
// @Failure 400 {object} response.ResponseModel "Bad request, or invalid_reason: reason missing or too long"
// @Failure 403 {object} response.ResponseModel "Tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "withdrawal_not_found"
// @Failure 409 {object} response.ResponseModel "withdrawal_state_changed: not waiting for approval"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Router /withdrawals/{id}/reject [post]
func (h *WithdrawalHandler) RejectWithdrawal(ctx echo.Context) error {
	wID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid withdrawal id")
	}
	var body dto.AdminReasonRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	adminID, ok := reviewerID(ctx)
	if !ok {
		return response.Forbidden(ctx, "admin identity required")
	}
	if handled, err := h.denyWithdrawalOutOfScope(ctx, wID); handled {
		return err
	}
	w, err := h.walletSvc.RejectWithdrawal(ctx.Request().Context(), wID, body.Reason, adminID)
	if err != nil {
		return settlementError(ctx, err)
	}
	return response.Success(ctx, http.StatusOK, "withdrawal rejected and refunded", w)
}

// ListWithdrawals godoc
// @Summary List User Withdrawals
// @Description Returns paginated withdrawal history, newest first. Members always get their own. Admins name a member with tenant_id and tenant_user_id, which win over the path; without a member the list is empty. approved_by, reviewed_by and requested_by_admin are returned to admins only.
// @Tags Withdrawals
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param tenantUserId path string true "Tenant User UUID"
// @Param tenant_id query string false "Tenant UUID (admins only, ignored for members)"
// @Param tenant_user_id query string false "Tenant User UUID (admins only, ignored for members)"
// @Param page query int false "Page number (1-indexed, default 1)"
// @Param page_size query int false "Items per page (default 20, max 100)"
// @Param limit query int false "Pagination limit (default 20, max 100)"
// @Param offset query int false "Pagination offset (default 0)"
// @Success 200 {object} response.ResponsePaginationModel{data=[]entity.Withdrawal} "Withdrawals retrieved"
// @Failure 400 {object} response.ResponseModel "Invalid UUID"
// @Failure 403 {object} response.ResponseModel "Another member's account, or a tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "Tenant user in the path not found"
// @Router /withdrawals [get]
// @Router /withdrawals/{tenantId}/{tenantUserId} [get]
func (h *WithdrawalHandler) ListWithdrawals(ctx echo.Context) error {
	caller, _ := ctx.Get(coremw.LocalsCaller).(*security.CallerClaims)
	if caller == nil {
		return response.Unauthorized(ctx, "Authentication required")
	}

	var tenantID uuid.UUID
	var tenantUserID uuid.UUID

	// Admins can inspect any user's withdrawals via query/route params; regular users are scoped to self.
	if caller.IsAdmin {
		rawTenant := ctx.QueryParam("tenant_id")
		if rawTenant == "" {
			rawTenant = ctx.Param("tenantId")
		}
		rawTU := ctx.QueryParam("tenant_user_id")
		if rawTU == "" {
			rawTU = ctx.Param("tenantUserId")
		}
		if rawTenant != "" {
			var err error
			tenantID, err = uuid.Parse(rawTenant)
			if err != nil {
				return response.BadRequest(ctx, "invalid tenant_id")
			}
		}
		if rawTU != "" {
			var err error
			tenantUserID, err = uuid.Parse(rawTU)
			if err != nil {
				return response.BadRequest(ctx, "invalid tenant_user_id")
			}
		}
	} else {
		tenantID = caller.TenantID
		tenantUserID = caller.TenantUserID

		// IDOR check: if params were supplied, must match own caller
		if pTenant := ctx.Param("tenantId"); pTenant != "" {
			if parsed, err := uuid.Parse(pTenant); err != nil || parsed != caller.TenantID {
				return response.Forbidden(ctx, "access denied: token is not valid for this tenant")
			}
		}
		if pTU := ctx.Param("tenantUserId"); pTU != "" {
			if parsed, err := uuid.Parse(pTU); err != nil || parsed != caller.TenantUserID {
				return response.Forbidden(ctx, "access denied: you do not own this tenant account")
			}
		}
	}

	if tenantID != uuid.Nil {
		if denied, err := denyOutOfScope(ctx, tenantID); denied {
			return err
		}
	}

	pg := parsePaginationParams(ctx)

	withdrawals, totalItems, err := h.walletSvc.ListWithdrawals(ctx.Request().Context(), tenantID, tenantUserID, pg.Limit, pg.Offset)
	if err != nil {
		return response.InternalError(ctx, "failed to list withdrawals", err)
	}

	for i := range withdrawals {
		withdrawals[i] = withoutAdminIDs(ctx, withdrawals[i])
	}

	pagination := response.NewPagination(pg.Page, pg.PageSize, totalItems)
	pagination.Offset = pg.Offset
	return response.SuccessPagination(ctx, http.StatusOK, "withdrawals retrieved", pagination, withdrawals)
}

// withoutAdminIDs hides which admin handled a withdrawal from everyone but admins.
func withoutAdminIDs(ctx echo.Context, w entity.Withdrawal) entity.Withdrawal {
	if _, isAdmin := reviewerID(ctx); !isAdmin {
		w.ReviewedBy, w.ApprovedBy, w.RequestedByAdmin = nil, nil, nil
	}
	return w
}

// denyWithdrawalOutOfScope checks the tenant the withdrawal itself belongs to; handled means a response was written.
func (h *WithdrawalHandler) denyWithdrawalOutOfScope(ctx echo.Context, id uuid.UUID) (handled bool, err error) {
	w, err := h.walletSvc.GetWithdrawal(ctx.Request().Context(), id)
	if err != nil {
		return true, settlementError(ctx, err)
	}
	return denyOutOfScope(ctx, w.TenantID)
}

func settlementError(ctx echo.Context, err error) error {
	if errors.Is(err, repository.ErrWithdrawalNotFound) {
		return response.ErrorWithCode(ctx, http.StatusNotFound, "withdrawal_not_found", "withdrawal not found", err)
	}
	var refusal *service.ChainRefusal
	if errors.As(err, &refusal) {
		return response.ErrorWithCode(ctx, http.StatusConflict, refusal.Check.Code, err.Error(), err)
	}
	if errors.Is(err, service.ErrPayoutUnreadable) {
		return response.ErrorWithCode(ctx, http.StatusServiceUnavailable, "payout_unreadable", service.ErrPayoutUnreadable.Error(), err)
	}
	if errors.Is(err, service.ErrChainUnreadable) {
		return response.ErrorWithCode(ctx, http.StatusServiceUnavailable, "chain_unreadable", service.ErrChainUnreadable.Error(), err)
	}
	return adminActionError(ctx, err, "failed to settle withdrawal")
}

// actingAdmin is the admin working in a member's place, nil when the member acts.
func actingAdmin(c echo.Context) *uuid.UUID {
	if id, ok := reviewerID(c); ok {
		return &id
	}
	return nil
}

// reviewerID returns the admin from the access token, recorded as withdrawals.reviewed_by.
func reviewerID(c echo.Context) (uuid.UUID, bool) {
	caller, _ := c.Get(coremw.LocalsCaller).(*security.CallerClaims)
	if caller == nil || !caller.IsAdmin {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(caller.AdminID)
	return id, err == nil
}
