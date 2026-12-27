package http

import (
	"context"
	"crypto/sha256"
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/api"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/partner-svc/internal/repository"
)

const (
	keyPrefix = "zx_live_"
	keyLength = len(keyPrefix) + 2*secretBytes
	// shownKeyChars is how much of a key admins see to tell keys apart.
	shownKeyChars     = len(keyPrefix) + 6
	requestsPerMinute = 120
	localsKey         = "partner_key"
)

func hashKey(secret string) []byte {
	h := sha256.Sum256([]byte(secret))
	return h[:]
}

func bearer(c echo.Context) string {
	scheme, token, _ := strings.Cut(c.Request().Header.Get(echo.HeaderAuthorization), " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

// requireKey admits a live key of an ACTIVE tenant, within its rate limit.
func (h *Handler) requireKey(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		secret := bearer(c)
		if len(secret) != keyLength || !strings.HasPrefix(secret, keyPrefix) {
			return response.ErrorWithCode(c, http.StatusUnauthorized, "invalid_api_key", "a valid API key is required", nil)
		}
		key, err := h.repo.Authenticate(c.Request().Context(), hashKey(secret))
		if errors.Is(err, api.ErrNotFound) {
			return response.ErrorWithCode(c, http.StatusUnauthorized, "invalid_api_key", "a valid API key is required", nil)
		}
		if err != nil {
			return h.fail(c, err)
		}
		if !key.TenantActive {
			return response.ErrorWithCode(c, http.StatusForbidden, "tenant_not_active", "the broker account is not active", nil)
		}
		if wait := h.limits.take(key.ID, time.Now()); wait > 0 {
			c.Response().Header().Set(echo.HeaderRetryAfter, strconv.Itoa(int(math.Ceil(wait.Seconds()))))
			return response.ErrorWithCode(c, http.StatusTooManyRequests, "rate_limited", "too many requests for this key", nil)
		}
		c.Set(localsKey, key)
		return next(c)
	}
}

func requireScope(scope string) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			key, _ := c.Get(localsKey).(*repository.KeyAccess)
			if key == nil || !slices.Contains(key.Scopes, scope) {
				return response.ErrorWithCode(c, http.StatusForbidden, "missing_scope", "the key needs scope "+scope, nil)
			}
			return next(c)
		}
	}
}

// parseTime accepts RFC 3339, or YYYY-MM-DD for midnight UTC.
func parseTime(v string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	return time.Parse(time.DateOnly, v)
}

// serve answers one window of the key's own tenant.
func serve[T any](h *Handler, c echo.Context, read func(context.Context, repository.Window) ([]T, int64, error)) error {
	w := repository.Window{TenantID: c.Get(localsKey).(*repository.KeyAccess).TenantID}
	for name, dst := range map[string]**time.Time{"from": &w.From, "to": &w.To} {
		if v := c.QueryParam(name); v != "" {
			t, err := parseTime(v)
			if err != nil {
				return h.fail(c, api.BadRequest("%s must be RFC 3339 or YYYY-MM-DD", name))
			}
			*dst = &t
		}
	}
	page, size, err := api.Paging(c)
	if err != nil {
		return h.fail(c, err)
	}
	w.Limit, w.Offset = size, (page-1)*size
	list, total, err := read(c.Request().Context(), w)
	if err != nil {
		return h.fail(c, err)
	}
	return response.SuccessPagination(c, http.StatusOK, "ok", response.NewPagination(page, size, total), list)
}

// Trades godoc
// @Summary List the broker's trades
// @Description Needs scope trades:read. Windowed by close time, newest first. type is TRADE or CLAWBACK; a clawback has a negative rebate and names its original_ticket. 120 requests per minute per key.
// @Tags Partner API
// @Produce json
// @Security PartnerKey
// @Param from query string false "Closed at or after, RFC 3339 or YYYY-MM-DD (midnight UTC)"
// @Param to query string false "Closed before (exclusive), RFC 3339 or YYYY-MM-DD (midnight UTC)"
// @Param page query int false "Page (default 1)"
// @Param page_size query int false "Page size (default 50, max 200)"
// @Success 200 {object} response.ResponsePaginationModel{data=[]repository.Trade}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel "invalid_api_key"
// @Failure 403 {object} response.ResponseModel "tenant_not_active or missing_scope"
// @Failure 429 {object} response.ResponseModel "rate_limited, see Retry-After"
// @Router /partner/trades [get]
func (h *Handler) Trades(c echo.Context) error { return serve(h, c, h.repo.Trades) }

// Members godoc
// @Summary List the broker's members
// @Description Needs scope members:read. Windowed by the time the member joined, newest first. Contact details are left out. 120 requests per minute per key.
// @Tags Partner API
// @Produce json
// @Security PartnerKey
// @Param from query string false "Joined at or after, RFC 3339 or YYYY-MM-DD (midnight UTC)"
// @Param to query string false "Joined before (exclusive), RFC 3339 or YYYY-MM-DD (midnight UTC)"
// @Param page query int false "Page (default 1)"
// @Param page_size query int false "Page size (default 50, max 200)"
// @Success 200 {object} response.ResponsePaginationModel{data=[]repository.Member}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel "invalid_api_key"
// @Failure 403 {object} response.ResponseModel "tenant_not_active or missing_scope"
// @Failure 429 {object} response.ResponseModel "rate_limited, see Retry-After"
// @Router /partner/members [get]
func (h *Handler) Members(c echo.Context) error { return serve(h, c, h.repo.Members) }

// Commissions godoc
// @Summary List the commissions of the broker's members
// @Description Needs scope commissions:read. One row per member's share of a trade, windowed by the trade's close time, newest first; a reversal has a negative amount. 120 requests per minute per key.
// @Tags Partner API
// @Produce json
// @Security PartnerKey
// @Param from query string false "Trade closed at or after, RFC 3339 or YYYY-MM-DD (midnight UTC)"
// @Param to query string false "Trade closed before (exclusive), RFC 3339 or YYYY-MM-DD (midnight UTC)"
// @Param page query int false "Page (default 1)"
// @Param page_size query int false "Page size (default 50, max 200)"
// @Success 200 {object} response.ResponsePaginationModel{data=[]repository.Commission}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel "invalid_api_key"
// @Failure 403 {object} response.ResponseModel "tenant_not_active or missing_scope"
// @Failure 429 {object} response.ResponseModel "rate_limited, see Retry-After"
// @Router /partner/commissions [get]
func (h *Handler) Commissions(c echo.Context) error { return serve(h, c, h.repo.Commissions) }

// Withdrawals godoc
// @Summary List the withdrawals of the broker's members
// @Description Needs scope withdrawals:read. Windowed by request time, newest first. 120 requests per minute per key.
// @Tags Partner API
// @Produce json
// @Security PartnerKey
// @Param from query string false "Requested at or after, RFC 3339 or YYYY-MM-DD (midnight UTC)"
// @Param to query string false "Requested before (exclusive), RFC 3339 or YYYY-MM-DD (midnight UTC)"
// @Param page query int false "Page (default 1)"
// @Param page_size query int false "Page size (default 50, max 200)"
// @Success 200 {object} response.ResponsePaginationModel{data=[]repository.Withdrawal}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel "invalid_api_key"
// @Failure 403 {object} response.ResponseModel "tenant_not_active or missing_scope"
// @Failure 429 {object} response.ResponseModel "rate_limited, see Retry-After"
// @Router /partner/withdrawals [get]
func (h *Handler) Withdrawals(c echo.Context) error { return serve(h, c, h.repo.Withdrawals) }
