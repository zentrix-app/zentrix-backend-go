package http

import (
	"context"
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/admin-svc/internal/repository"
)

var platformLedgerTypes = []string{
	repository.PlatformLedgerFee, repository.PlatformLedgerClawback, repository.PlatformLedgerTransfer, repository.PlatformLedgerTransferVoid,
}

// pageFilter is filter with limit as another name of page_size.
func (h *Handler) pageFilter(c echo.Context) (repository.Filter, int, error) {
	f, page, err := h.filter(c)
	if err != nil || c.QueryParam("limit") == "" {
		return f, page, err
	}
	f.Limit, err = intParam(c, "limit", defaultPageSize, 1, maxPageSize)
	f.Offset = (page - 1) * f.Limit
	return f, page, err
}

// PlatformFees godoc
// @Summary Zentrix's fee per lot of one broker (SUPER_ADMIN)
// @Description rates lists the current ones first, then the ended ones, newest first; "*" is the broker's default. symbols are the ones traded in the last 30 days with the rate in force now, null when there is none.
// @Tags Platform fee
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string true "Tenant UUID" Format(uuid)
// @Success 200 {object} response.ResponseModel{data=repository.PlatformFees}
// @Failure 400 {object} response.ResponseModel "tenant_id is missing or invalid"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Router /admin/platform-fees [get]
func (h *Handler) PlatformFees(c echo.Context) error {
	f, _, err := h.filter(c)
	if err == nil && f.TenantID == nil {
		err = badParam("tenant_id", "")
	}
	if err != nil {
		return h.fail(c, err)
	}
	v, err := h.repo.PlatformFees(c.Request().Context(), *f.TenantID, h.now())
	return respond(c, h, http.StatusOK, v, err)
}

// PlatformWallet godoc
// @Summary Zentrix's own balance (SUPER_ADMIN)
// @Description balance_usd = earned_usd - transferred_usd and may be negative after a recall. held_usd is the fee of trades whose settlement is not released yet; the balance does not include it.
// @Tags Platform fee
// @Produce json
// @Security BearerAuth
// @Success 200 {object} response.ResponseModel{data=repository.PlatformWallet}
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Router /admin/platform-wallet [get]
func (h *Handler) PlatformWallet(c echo.Context) error {
	v, err := h.repo.PlatformWallet(c.Request().Context())
	return respond(c, h, http.StatusOK, v, err)
}

// ListPlatformLedger godoc
// @Summary List the changes of Zentrix's balance (SUPER_ADMIN)
// @Description Newest first. amount_usd is signed. Transfers belong to no tenant, so tenant_id leaves them out.
// @Tags Platform fee
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Param type query string false "Type, any case" Enums(FEE, CLAWBACK, TRANSFER, TRANSFER_VOID)
// @Param page query int false "Page" default(1) minimum(1)
// @Param limit query int false "Rows per page; clamped to the range. page_size works too" default(50) minimum(1) maximum(500)
// @Success 200 {object} response.ResponsePaginationModel{data=[]repository.PlatformLedgerEntry}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Router /admin/platform-wallet/ledger [get]
func (h *Handler) ListPlatformLedger(c echo.Context) error {
	f, page, err := h.pageFilter(c)
	if err == nil {
		err = oneOf("type", f.Type, platformLedgerTypes)
	}
	if err != nil {
		return h.fail(c, err)
	}
	list, total, err := h.repo.ListPlatformLedger(c.Request().Context(), f)
	return paged(c, list, total, page, f, err, h)
}

// ListPlatformTransfers godoc
// @Summary List the transfers to Zentrix's own wallet (SUPER_ADMIN)
// @Description Newest first, voided ones included. A person sends the money; the server only records it.
// @Tags Platform fee
// @Produce json
// @Security BearerAuth
// @Param page query int false "Page" default(1) minimum(1)
// @Param limit query int false "Rows per page; clamped to the range. page_size works too" default(50) minimum(1) maximum(500)
// @Success 200 {object} response.ResponsePaginationModel{data=[]repository.PlatformTransfer}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Router /admin/platform-wallet/transfers [get]
func (h *Handler) ListPlatformTransfers(c echo.Context) error {
	f, page, err := h.pageFilter(c)
	if err != nil {
		return h.fail(c, err)
	}
	list, total, err := h.repo.ListPlatformTransfers(c.Request().Context(), f)
	return paged(c, list, total, page, f, err, h)
}

// platformFeeNotices reports the fee invariants to monitoring only: they read every unreleased trade, and brokers must not see the fee.
func (h *Handler) platformFeeNotices(ctx context.Context) ([]repository.Notice, error) {
	checks, err := h.repo.CheckPlatformFee(ctx)
	if err != nil {
		return nil, err
	}
	log := h.log.WithContext(ctx)
	var out []repository.Notice
	if checks.WalletBroken {
		log.Error("platform wallet balance differs from its ledger", logger.String("balance_usd", checks.BalanceUSD.String()))
		out = append(out, repository.Notice{Kind: repository.NoticePlatformWallet, Level: repository.LevelCritical})
	}
	if checks.BalanceUSD.IsNegative() {
		out = append(out, repository.Notice{Kind: repository.NoticePlatformWallet, Level: repository.LevelWarn})
	}
	for _, v := range checks.Splits {
		log.Error("trades whose rebate is not the fee plus the commission", logger.String("tenant", v.TenantCode),
			logger.Int64("trades", v.Trades), logger.String("example_ticket", v.Example))
		out = append(out, repository.Notice{Kind: repository.NoticeSplit, Level: repository.LevelCritical, TenantID: &v.TenantID, TenantCode: &v.TenantCode})
	}
	return out, nil
}
