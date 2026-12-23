package http

import (
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

// callerErrors are written for the caller; every other error may carry database or network details.
var callerErrors = []error{
	service.ErrInvalidAgreementRate, service.ErrNotF0IB, service.ErrNotF1IB, service.ErrNotChildOfF0,
	service.ErrInvalidTradeInput, service.ErrInvalidCurrency, service.ErrClawbackCurrency, service.ErrClawbackExceedsOriginal,
	service.ErrTraderTenantMismatch, service.ErrTradingAccountMismatch, service.ErrTransactionConflict,
	service.ErrOriginalTradeNotFound, service.ErrParentNotFound, service.ErrF0NotFound,
	service.ErrCannotChangeUpline, service.ErrCannotLinkSelf, service.ErrInvalidReferralCode, service.ErrF2HasNoReferralCode,
	service.ErrCircularTreeDependency, service.ErrF2CannotViewTree, service.ErrAlreadyF0, service.ErrTenantHasF0,
	service.ErrPromoteLinkedUser, service.ErrIdentityMismatch, service.ErrMembershipNotFound,
	service.ErrF0InputRequired, service.ErrExternalUUIDRequired, service.ErrReferralCodeTaken,
	service.ErrInvalidWalletAddress, service.ErrOtpExpired, service.ErrOtpTooManyFailedAttempts, service.ErrInvalidOtp,
	service.ErrNoActiveOtp, service.ErrWalletNotFoundOrNotOwned, service.ErrOtpCooldown, service.ErrOtpDailyLimit, service.ErrEmailNotVerified,
	service.ErrInvalidWithdrawalAmount, service.ErrWithdrawalPrecision, service.ErrWithdrawalAboveMax, service.ErrIdempotencyKeyConflict,
	service.ErrInvalidIdempotencyKey, service.ErrReservedIdempotencyKey, service.ErrPayoutWalletNotActive, service.ErrWithdrawalsDisabled,
	service.ErrWithdrawalNotSettleable, service.ErrMemberSuspended,
	repository.ErrTenantUserNotFound, repository.ErrAgreementNotFound, repository.ErrWalletNotFound, repository.ErrInsufficientBalance,
	repository.ErrNegativeBalanceBlock, repository.ErrWalletFrozen, repository.ErrWithdrawalNotFound, repository.ErrWithdrawalStateConflict,
}

// requestError answers with status and the reason when the caller may read it, and hides anything else.
func requestError(ctx echo.Context, status int, err error) error {
	if errors.Is(err, service.ErrTransactionConflict) {
		status = http.StatusConflict
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		// Class 22 is a value the column cannot hold, 23 a broken constraint: the request is at fault, not the server.
		if len(pgErr.Code) == 5 && (pgErr.Code[:2] == "22" || pgErr.Code[:2] == "23") {
			return response.Error(ctx, http.StatusBadRequest, "request contains a value that cannot be stored", nil)
		}
		return response.InternalError(ctx, "request failed", err)
	}
	for _, known := range callerErrors {
		if errors.Is(err, known) {
			return response.Error(ctx, status, err.Error(), err)
		}
	}
	return response.InternalError(ctx, "request failed", err)
}
