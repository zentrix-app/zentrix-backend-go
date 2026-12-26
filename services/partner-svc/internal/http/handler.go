package http

import (
	"net"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/api"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/netguard"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/partner-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/partner-svc/internal/webhook"
)

const (
	maxBodyBytes = 16 << 10
	maxKeyName   = 80
	maxURL       = 500
)

// API key scopes; all of them only read.
const (
	ScopeTrades      = "trades:read"
	ScopeMembers     = "members:read"
	ScopeCommissions = "commissions:read"
	ScopeWithdrawals = "withdrawals:read"
)

var (
	scopes = []string{ScopeTrades, ScopeMembers, ScopeCommissions, ScopeWithdrawals}
	events = []string{string(contracts.PartnerTradeCreated), string(contracts.PartnerCommissionSettled), string(contracts.PartnerWithdrawalConfirmed),
		string(contracts.PartnerMemberLinked), string(contracts.PartnerStatementProcessed)}
)

// Handler serves both audiences; the routes decide which middleware guards a method.
type Handler struct {
	repo         *repository.Repository
	hooks        *webhook.Dispatcher
	log          logger.Logger
	limits       *limiter
	resolver     netguard.Resolver
	allowPrivate bool
}

// NewHandler accepts http and internal webhook URLs only with allowPrivate, which is for local development.
func NewHandler(repo *repository.Repository, hooks *webhook.Dispatcher, allowPrivate bool, log logger.Logger) *Handler {
	return &Handler{repo: repo, hooks: hooks, log: log, limits: newLimiter(requestsPerMinute), resolver: net.DefaultResolver, allowPrivate: allowPrivate}
}

func invalid(format string, a ...any) error {
	return api.Invalid("invalid_input", format, a...)
}

func (h *Handler) fail(c echo.Context, err error) error {
	return api.Fail(c, h.log, "partner request failed", err)
}

func (h *Handler) respond(c echo.Context, status int, data any, err error) error {
	if err != nil {
		return h.fail(c, err)
	}
	return response.Success(c, status, "ok", data)
}

// target parses :tenantId and :id.
func target(c echo.Context) (tenant, id uuid.UUID, err error) {
	if tenant, err = api.PathID(c, "tenantId"); err == nil {
		id, err = api.PathID(c, "id")
	}
	return tenant, id, err
}

func adminID(c echo.Context) uuid.UUID { return adminaccess.From(c).AdminID }

// subset returns the distinct sorted values, refusing an empty list and anything outside allowed.
func subset(name string, values, allowed []string) ([]string, error) {
	out := slices.Clone(values)
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) == 0 || slices.ContainsFunc(out, func(v string) bool { return !slices.Contains(allowed, v) }) {
		return nil, invalid("%s must name at least one of %s", name, strings.Join(allowed, ", "))
	}
	return out, nil
}

func (h *Handler) checkURL(c echo.Context, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || utf8.RuneCountInString(raw) > maxURL {
		return "", invalid("url must have 1 to %d characters", maxURL)
	}
	if err := netguard.CheckPublicURL(c.Request().Context(), h.resolver, raw, h.allowPrivate); err != nil {
		return "", invalid("url %s", err)
	}
	return raw, nil
}
