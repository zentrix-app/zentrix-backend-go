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

// Trades handles GET /api/v1/partner/trades?from&to&page&page_size, windowed by close time; to is exclusive.
func (h *Handler) Trades(c echo.Context) error { return serve(h, c, h.repo.Trades) }

// Members handles GET /api/v1/partner/members, windowed by the day the member joined.
func (h *Handler) Members(c echo.Context) error { return serve(h, c, h.repo.Members) }

// Commissions handles GET /api/v1/partner/commissions, windowed by the trade's close time.
func (h *Handler) Commissions(c echo.Context) error { return serve(h, c, h.repo.Commissions) }

// Withdrawals handles GET /api/v1/partner/withdrawals, windowed by request time.
func (h *Handler) Withdrawals(c echo.Context) error { return serve(h, c, h.repo.Withdrawals) }
