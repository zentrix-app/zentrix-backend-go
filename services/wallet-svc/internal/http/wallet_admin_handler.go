package http

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

// FreezeWallet godoc
// @Summary Freeze Wallet (Admin)
// @Description Blocks new withdrawals; commissions, clawbacks and running withdrawals are unaffected.
// @Tags Wallet Admin
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param tenantUserId path string true "Tenant User UUID"
// @Param request body dto.AdminReasonRequest true "Reason"
// @Success 200 {object} response.ResponseModel{data=entity.WalletAccount} "Wallet frozen"
// @Failure 400 {object} response.ResponseModel "Bad request or invalid_reason"
// @Failure 403 {object} response.ResponseModel "Not an admin, or a tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "Tenant user not found"
// @Failure 409 {object} response.ResponseModel "wallet_already_frozen"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Router /accounts/{tenantId}/{tenantUserId}/freeze [post]
func (h *WalletHandler) FreezeWallet(ctx echo.Context) error {
	return h.setFrozen(ctx, h.walletSvc.FreezeWallet, "wallet frozen")
}

// UnfreezeWallet godoc
// @Summary Unfreeze Wallet (Admin)
// @Tags Wallet Admin
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param tenantUserId path string true "Tenant User UUID"
// @Param request body dto.AdminReasonRequest true "Reason"
// @Success 200 {object} response.ResponseModel{data=entity.WalletAccount} "Wallet unfrozen"
// @Failure 400 {object} response.ResponseModel "Bad request or invalid_reason"
// @Failure 403 {object} response.ResponseModel "Not an admin, or a tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "Tenant user not found"
// @Failure 409 {object} response.ResponseModel "wallet_not_frozen"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Router /accounts/{tenantId}/{tenantUserId}/unfreeze [post]
func (h *WalletHandler) UnfreezeWallet(ctx echo.Context) error {
	return h.setFrozen(ctx, h.walletSvc.UnfreezeWallet, "wallet unfrozen")
}

func (h *WalletHandler) setFrozen(
	ctx echo.Context,
	apply func(ctx context.Context, tenantID, tenantUserID uuid.UUID, reason string, adminID uuid.UUID) (*entity.WalletAccount, error),
	message string,
) error {
	tID, tuID, adminID, handled, err := adminWalletTarget(ctx)
	if handled {
		return err
	}
	var body dto.AdminReasonRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	wallet, err := apply(ctx.Request().Context(), tID, tuID, body.Reason, adminID)
	if err != nil {
		return adminActionError(ctx, err, "failed to update wallet status")
	}
	return response.Success(ctx, http.StatusOK, message, wallet)
}

// AdjustWallet godoc
// @Summary Adjust Available Balance (SUPER_ADMIN)
// @Description Signed correction, once per idempotency_key; a negative amount cannot make Available negative.
// @Tags Wallet Admin
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param tenantUserId path string true "Tenant User UUID"
// @Param request body dto.AdjustWalletRequest true "Adjustment"
// @Success 200 {object} response.ResponseModel{data=object{adjustment=entity.WalletAdjustment,wallet=entity.WalletAccount}} "Wallet adjusted"
// @Failure 400 {object} response.ResponseModel "Bad request, invalid_reason, invalid_adjustment or invalid_idempotency_key"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "Tenant user not found"
// @Failure 409 {object} response.ResponseModel "idempotency_key_conflict: key used by another adjustment"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Failure 422 {object} response.ResponseModel "balance_below_zero: available would become negative"
// @Router /accounts/{tenantId}/{tenantUserId}/adjust [post]
func (h *WalletHandler) AdjustWallet(ctx echo.Context) error {
	tID, tuID, adminID, handled, err := adminWalletTarget(ctx)
	if handled {
		return err
	}
	var body dto.AdjustWalletRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	amount, err := decimal.NewFromString(body.Amount)
	if err != nil {
		return response.BadRequest(ctx, "invalid amount")
	}
	adjustment, wallet, err := h.walletSvc.AdjustWallet(ctx.Request().Context(), service.AdjustWalletCommand{
		TenantID:       tID,
		TenantUserID:   tuID,
		Amount:         amount,
		Reason:         body.Reason,
		IdempotencyKey: body.IdempotencyKey,
		AdminID:        adminID,
	})
	if err != nil {
		return adminActionError(ctx, err, "failed to adjust wallet")
	}
	return response.Success(ctx, http.StatusOK, "wallet adjusted", echo.Map{"adjustment": adjustment, "wallet": wallet})
}

// ListLedger godoc
// @Summary List Wallet Ledger (Admin)
// @Description Newest first.
// @Tags Wallet Admin
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param tenantUserId path string true "Tenant User UUID"
// @Param page query int false "Page number (1-indexed, default 1)"
// @Param page_size query int false "Items per page (default 20, max 100)"
// @Param limit query int false "Pagination limit (legacy, default 20, max 100)"
// @Param offset query int false "Pagination offset (legacy, default 0)"
// @Success 200 {object} response.ResponsePaginationModel{data=[]entity.LedgerEntry} "Ledger retrieved"
// @Failure 400 {object} response.ResponseModel "Invalid UUID"
// @Failure 403 {object} response.ResponseModel "Not an admin, or a tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "Tenant user not found"
// @Router /accounts/{tenantId}/{tenantUserId}/ledger [get]
func (h *WalletHandler) ListLedger(ctx echo.Context) error {
	tID, tuID, _, handled, err := adminWalletTarget(ctx)
	if handled {
		return err
	}
	pg := parsePaginationParams(ctx)
	rows, total, err := h.walletSvc.ListLedger(ctx.Request().Context(), tID, tuID, pg.Limit, pg.Offset)
	if err != nil {
		return response.InternalError(ctx, "failed to list ledger", err)
	}
	pagination := response.NewPagination(pg.Page, pg.PageSize, total)
	pagination.Offset = pg.Offset
	return response.SuccessPagination(ctx, http.StatusOK, "ledger retrieved", pagination, rows)
}

// ListMyLedger godoc
// @Summary List My Wallet Ledger
// @Description Every movement of the member's own wallet, newest first.
// @Tags Wallet
// @Produce json
// @Security BearerAuth
// @Param page query int false "Page number (1-indexed, default 1)"
// @Param page_size query int false "Items per page (default 20, max 100)"
// @Param limit query int false "Pagination limit (legacy, default 20, max 100)"
// @Param offset query int false "Pagination offset (legacy, default 0)"
// @Success 200 {object} response.ResponsePaginationModel{data=[]dto.MemberLedgerRow} "Ledger retrieved"
// @Failure 403 {object} response.ResponseModel "Not a member"
// @Router /ledger [get]
func (h *WalletHandler) ListMyLedger(ctx echo.Context) error {
	tenantID, tenantUserID, ok := memberIDs(ctx)
	if !ok {
		return response.Forbidden(ctx, "access denied: token has no tenant membership")
	}
	pg := parsePaginationParams(ctx)
	entries, total, err := h.walletSvc.ListLedger(ctx.Request().Context(), tenantID, tenantUserID, pg.Limit, pg.Offset)
	if err != nil {
		return response.InternalError(ctx, "failed to list ledger", err)
	}
	rows := make([]dto.MemberLedgerRow, len(entries))
	for i, e := range entries {
		rows[i] = dto.NewMemberLedgerRow(e)
	}
	pagination := response.NewPagination(pg.Page, pg.PageSize, total)
	pagination.Offset = pg.Offset
	return response.SuccessPagination(ctx, http.StatusOK, "ledger retrieved", pagination, rows)
}

// adminWalletTarget parses the route and re-checks identity and scope; handled means a response was written.
func adminWalletTarget(ctx echo.Context) (tenantID, tenantUserID, adminID uuid.UUID, handled bool, err error) {
	tenantID, pErr := uuid.Parse(ctx.Param("tenantId"))
	if pErr != nil {
		return tenantID, tenantUserID, adminID, true, response.BadRequest(ctx, "invalid tenantId")
	}
	tenantUserID, pErr = uuid.Parse(ctx.Param("tenantUserId"))
	if pErr != nil {
		return tenantID, tenantUserID, adminID, true, response.BadRequest(ctx, "invalid tenantUserId")
	}
	adminID, ok := reviewerID(ctx)
	if !ok {
		return tenantID, tenantUserID, adminID, true, response.Forbidden(ctx, "admin identity required")
	}
	denied, err := denyOutOfScope(ctx, tenantID)
	return tenantID, tenantUserID, adminID, denied, err
}

// adminRefusals are the refusals an admin may read; clients branch on the code, so never rename one.
var adminRefusals = []struct {
	err    error
	status int
	code   string
}{
	{service.ErrInvalidReason, http.StatusBadRequest, "invalid_reason"},
	{service.ErrInvalidAdjustment, http.StatusBadRequest, "invalid_adjustment"},
	{service.ErrInvalidIdempotencyKey, http.StatusBadRequest, "invalid_idempotency_key"},
	{service.ErrOwnWithdrawal, http.StatusForbidden, "own_withdrawal"},
	{service.ErrAboveOperatorLimit, http.StatusForbidden, "above_operator_limit"},
	{service.ErrWithdrawalNotSettleable, http.StatusConflict, "withdrawal_state_changed"},
	{service.ErrWalletAlreadyFrozen, http.StatusConflict, "wallet_already_frozen"},
	{service.ErrWalletNotFrozen, http.StatusConflict, "wallet_not_frozen"},
	{service.ErrIdempotencyKeyConflict, http.StatusConflict, "idempotency_key_conflict"},
	{service.ErrAdjustmentBelowZero, http.StatusUnprocessableEntity, "balance_below_zero"},
	{service.ErrWithdrawalAboveMax, http.StatusUnprocessableEntity, "above_max_amount"},
	{service.ErrWithdrawalsDisabled, http.StatusUnprocessableEntity, "withdrawals_disabled"},
	{service.ErrMemberSuspended, http.StatusUnprocessableEntity, "member_suspended"},
	{repository.ErrWalletFrozen, http.StatusUnprocessableEntity, "wallet_frozen"},
	{repository.ErrNegativeBalanceBlock, http.StatusUnprocessableEntity, "negative_balance"},
	{service.ErrKYCRequired, http.StatusUnprocessableEntity, "kyc_required"},
	{service.ErrPayoutWalletCoolingDown, http.StatusUnprocessableEntity, "payout_wallet_cooling_down"},
	{service.ErrInvalidNote, http.StatusBadRequest, "invalid_note"},
	{service.ErrInvalidPayment, http.StatusBadRequest, "invalid_payment"},
	{repository.ErrSettlementNotFound, http.StatusNotFound, "settlement_not_found"},
	{repository.ErrSettlementPaymentNotFound, http.StatusNotFound, "settlement_payment_not_found"},
	{repository.ErrDuplicateReference, http.StatusConflict, "duplicate_reference"},
	{service.ErrSettlementNotOpen, http.StatusConflict, "settlement_not_open"},
	{service.ErrSettlementHasPayments, http.StatusConflict, "settlement_has_payments"},
	{service.ErrSettlementUnderpaid, http.StatusConflict, "settlement_underpaid"},
	{service.ErrStatementMismatch, http.StatusConflict, "statement_mismatch"},
	{service.ErrPaymentFromChain, http.StatusConflict, "payment_from_chain"},
	{service.ErrInvalidSettlementMode, http.StatusBadRequest, "invalid_settlement_mode"},
	{service.ErrTreasuryNotConfigured, http.StatusConflict, "treasury_not_configured"},
	{service.ErrInvalidBrokerWallet, http.StatusBadRequest, "invalid_broker_wallet"},
	{repository.ErrTenantNotFound, http.StatusNotFound, "tenant_not_found"},
	{repository.ErrBrokerWalletTaken, http.StatusConflict, "broker_wallet_taken"},
	{repository.ErrBrokerWalletNotFound, http.StatusNotFound, "broker_wallet_not_found"},
	{repository.ErrDepositNotFound, http.StatusNotFound, "deposit_not_found"},
	{repository.ErrDepositState, http.StatusConflict, "deposit_state_conflict"},
	{service.ErrCutoffNotPast, http.StatusUnprocessableEntity, "cutoff_not_past"},
	{service.ErrNothingToSettle, http.StatusUnprocessableEntity, "nothing_to_settle"},
	{service.ErrPaymentAboveOutstanding, http.StatusUnprocessableEntity, "payment_above_outstanding"},
	{service.ErrInvalidPlatformFeeRate, http.StatusBadRequest, "invalid_platform_fee_rate"},
	{service.ErrInvalidPlatformTransfer, http.StatusBadRequest, "invalid_platform_transfer"},
	{repository.ErrPlatformFeeRateNotFound, http.StatusNotFound, "platform_fee_rate_not_found"},
	{repository.ErrPlatformTransferNotFound, http.StatusNotFound, "platform_transfer_not_found"},
	{repository.ErrPlatformBalanceTooLow, http.StatusConflict, "platform_balance_too_low"},
	{repository.ErrDuplicateTransfer, http.StatusConflict, "duplicate_tx_hash"},
	{repository.ErrPlatformTransferVoided, http.StatusConflict, "platform_transfer_voided"},
	{repository.ErrIngestFailureNotFound, http.StatusNotFound, "ingest_failure_not_found"},
	{service.ErrIngestFailureNotOpen, http.StatusConflict, "ingest_failure_not_open"},
	{service.ErrIngestFailureSource, http.StatusUnprocessableEntity, "ingest_failure_source"},
	{service.ErrStillRefused, http.StatusUnprocessableEntity, "still_refused"},
}

// adminActionError maps admin action errors without leaking database details.
func adminActionError(ctx echo.Context, err error, fallback string) error {
	for _, r := range adminRefusals {
		if errors.Is(err, r.err) {
			return response.ErrorWithCode(ctx, r.status, r.code, err.Error(), nil)
		}
	}
	return response.InternalError(ctx, fallback, err)
}
