package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/admin-svc/internal/repository"
)

const (
	maxBodyBytes       = 64 << 10
	defaultMRRMonths   = 12
	maxMRRMonths       = 36
	maxPlanName        = 80
	maxPlanDescription = 500
	maxReference       = 120
	maxNote            = 500
	maxFeatures        = 50
	// paidAtSkew tolerates an admin's clock running slightly ahead.
	paidAtSkew = 5 * time.Minute
)

var (
	errBadBody     = errors.New("bad request body")
	featurePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
	planTiers      = []string{"STARTER", "GROWTH", "ENTERPRISE"}
	paymentMethods = []string{"CARD", "BANK_TRANSFER"}
	maxMoney       = decimal.New(1, 12)
)

// clock is now at the precision Postgres stores.
func (h *Handler) clock() time.Time { return h.now().UTC().Truncate(time.Microsecond) }

func decode(c echo.Context, dst any) error {
	if err := json.NewDecoder(http.MaxBytesReader(c.Response(), c.Request().Body, maxBodyBytes)).Decode(dst); err != nil {
		return fmt.Errorf("%w: %v", errBadBody, err)
	}
	return nil
}

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{repository.ErrInvalid}, a...)...)
}

func pathID(c echo.Context, name string) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Param(name))
	if err != nil {
		return id, badParam(name, c.Param(name))
	}
	return id, nil
}

// validDecimal bounds v to [0, 1e12] with at most two decimals; the exponent check keeps hostile input cheap.
func validDecimal(v decimal.Decimal) bool {
	return v.Exponent() <= 12 && v.Exponent() >= -12 && !v.IsNegative() && v.LessThanOrEqual(maxMoney) && v.Equal(v.Round(2))
}

func respond(c echo.Context, h *Handler, status int, data any, err error) error {
	if err != nil {
		return h.fail(c, err)
	}
	return response.Success(c, status, "ok", data)
}

func adminID(c echo.Context) uuid.UUID { return adminaccess.From(c).AdminID }

// ListAuditLogs handles GET /api/v1/admin/audit-logs
func (h *Handler) ListAuditLogs(c echo.Context) error {
	f, page, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	af := repository.AuditFilter{Filter: f, Category: strings.ToUpper(c.QueryParam("category")), Platform: adminaccess.From(c).IsSuperAdmin()}
	if v := c.QueryParam("admin_id"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			return h.fail(c, badParam("admin_id", v))
		}
		af.AdminID = &id
	}
	list, total, err := h.repo.ListAuditLogs(c.Request().Context(), af)
	return paged(c, list, total, page, f, err, h)
}

// ListPlans handles GET /api/v1/admin/plans
func (h *Handler) ListPlans(c echo.Context) error {
	list, err := h.repo.ListPlans(c.Request().Context(), adminaccess.From(c).TenantFilter(), adminaccess.From(c).IsTenant())
	return respond(c, h, http.StatusOK, list, err)
}

// planBody is a create or patch body; an absent field keeps its current value.
type planBody struct {
	Tier            *string           `json:"tier"`
	Name            *string           `json:"name"`
	Description     *string           `json:"description"`
	MonthlyPriceUSD *decimal.Decimal  `json:"monthly_price_usd"`
	RevenueSharePct *decimal.Decimal  `json:"revenue_share_pct"`
	Limits          repository.Limits `json:"limits"`
	Features        *[]string         `json:"features"`
	IsPublic        *bool             `json:"is_public"`
}

// apply merges the body into p and validates the result.
func (b planBody) apply(p *repository.PlanInput) error {
	if b.Tier != nil {
		p.Tier = strings.ToUpper(strings.TrimSpace(*b.Tier))
	}
	if b.Name != nil {
		p.Name = strings.TrimSpace(*b.Name)
	}
	if b.Description != nil {
		p.Description = strings.TrimSpace(*b.Description)
	}
	if b.MonthlyPriceUSD != nil {
		p.MonthlyPriceUSD = *b.MonthlyPriceUSD
	}
	if b.RevenueSharePct != nil {
		p.RevenueSharePct = *b.RevenueSharePct
	}
	if b.IsPublic != nil {
		p.IsPublic = *b.IsPublic
	}
	if b.Limits != nil || p.Limits == nil {
		limits, err := normalizeLimits(b.Limits)
		if err != nil {
			return err
		}
		p.Limits = limits
	}
	if b.Features != nil {
		p.Features = slices.Clone(*b.Features)
		slices.Sort(p.Features)
		p.Features = slices.Compact(p.Features)
	}
	if p.Features == nil {
		p.Features = []string{}
	}
	switch {
	case !slices.Contains(planTiers, p.Tier):
		return invalid("tier must be one of %s", strings.Join(planTiers, ", "))
	case p.Name == "" || len([]rune(p.Name)) > maxPlanName:
		return invalid("name must have 1 to %d characters", maxPlanName)
	case len([]rune(p.Description)) > maxPlanDescription:
		return invalid("description must have at most %d characters", maxPlanDescription)
	case !validDecimal(p.MonthlyPriceUSD):
		return invalid("monthly_price_usd must be 0 or more with at most 2 decimals")
	case !validDecimal(p.RevenueSharePct) || p.RevenueSharePct.GreaterThan(decimal.NewFromInt(100)):
		return invalid("revenue_share_pct must be between 0 and 100 with at most 2 decimals")
	case len(p.Features) > maxFeatures || slices.ContainsFunc(p.Features, func(f string) bool { return !featurePattern.MatchString(f) }):
		return invalid("features must be at most %d upper-case codes", maxFeatures)
	}
	return nil
}

// normalizeLimits returns every metered key; an unmetered key may only be null because nothing would enforce it.
func normalizeLimits(in repository.Limits) (repository.Limits, error) {
	out := repository.Limits{}
	for _, k := range repository.MeteredLimits {
		out[k] = nil
	}
	for k, v := range in {
		key := strings.ToLower(k)
		if _, ok := out[key]; !ok {
			if v == nil {
				continue
			}
			return nil, invalid("limits.%s is not measured, use %s", key, strings.Join(repository.MeteredLimits, ", "))
		}
		if v != nil && *v < 0 {
			return nil, invalid("limits.%s must be 0 or more", key)
		}
		out[key] = v
	}
	return out, nil
}

// CreatePlan handles POST /api/v1/admin/plans
func (h *Handler) CreatePlan(c echo.Context) error {
	var b planBody
	if err := decode(c, &b); err != nil {
		return h.fail(c, err)
	}
	if b.MonthlyPriceUSD == nil {
		return h.fail(c, invalid("monthly_price_usd is required"))
	}
	var in repository.PlanInput
	if err := b.apply(&in); err != nil {
		return h.fail(c, err)
	}
	p, err := h.repo.CreatePlan(c.Request().Context(), adminID(c), in)
	return respond(c, h, http.StatusCreated, p, err)
}

// UpdatePlan handles PATCH /api/v1/admin/plans/:id
func (h *Handler) UpdatePlan(c echo.Context) error {
	id, err := pathID(c, "id")
	if err != nil {
		return h.fail(c, err)
	}
	var b planBody
	if err := decode(c, &b); err != nil {
		return h.fail(c, err)
	}
	p, err := h.repo.UpdatePlan(c.Request().Context(), adminID(c), id, h.clock, b.apply)
	return respond(c, h, http.StatusOK, p, err)
}

// DeletePlan handles DELETE /api/v1/admin/plans/:id
func (h *Handler) DeletePlan(c echo.Context) error {
	id, err := pathID(c, "id")
	if err != nil {
		return h.fail(c, err)
	}
	return respond(c, h, http.StatusOK, nil, h.repo.ArchivePlan(c.Request().Context(), adminID(c), id))
}

// ListSubscriptions handles GET /api/v1/admin/subscriptions
func (h *Handler) ListSubscriptions(c echo.Context) error {
	f, _, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	list, err := h.repo.ListSubscriptions(c.Request().Context(), f.Scope(), h.clock())
	return respond(c, h, http.StatusOK, list, err)
}

// PutSubscription handles PUT /api/v1/admin/subscriptions/:tenantId
func (h *Handler) PutSubscription(c echo.Context) error {
	tenant, err := pathID(c, "tenantId")
	if err != nil {
		return h.fail(c, err)
	}
	var b struct {
		PlanID         uuid.UUID        `json:"plan_id"`
		Cycle          string           `json:"cycle"`
		CustomPriceUSD *decimal.Decimal `json:"custom_price_usd"`
		TrialEndsAt    *string          `json:"trial_ends_at"`
	}
	if err := decode(c, &b); err != nil {
		return h.fail(c, err)
	}
	in := repository.SubscriptionInput{PlanID: b.PlanID, Cycle: strings.ToUpper(b.Cycle), CustomPriceUSD: b.CustomPriceUSD}
	if in.Cycle != repository.CycleMonthly && in.Cycle != repository.CycleYearly {
		return h.fail(c, invalid("cycle must be MONTHLY or YEARLY"))
	}
	if in.CustomPriceUSD != nil && !validDecimal(*in.CustomPriceUSD) {
		return h.fail(c, invalid("custom_price_usd must be 0 or more with at most 2 decimals"))
	}
	if b.TrialEndsAt != nil && *b.TrialEndsAt != "" {
		t, err := parseTime(*b.TrialEndsAt)
		if err != nil {
			return h.fail(c, badParam("trial_ends_at", *b.TrialEndsAt))
		}
		t = t.Truncate(time.Microsecond)
		in.TrialEndsAt = &t
	}
	s, err := h.repo.SetSubscription(c.Request().Context(), adminID(c), tenant, in, h.clock)
	return respond(c, h, http.StatusOK, s, err)
}

// DeleteSubscription handles DELETE /api/v1/admin/subscriptions/:tenantId
func (h *Handler) DeleteSubscription(c echo.Context) error {
	tenant, err := pathID(c, "tenantId")
	if err != nil {
		return h.fail(c, err)
	}
	return respond(c, h, http.StatusOK, nil, h.repo.CancelSubscription(c.Request().Context(), adminID(c), tenant, h.clock))
}

// ListUsage handles GET /api/v1/admin/usage?month=YYYY-MM
func (h *Handler) ListUsage(c echo.Context) error {
	f, _, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	now := h.clock()
	month := repository.MonthOf(now)
	if v := c.QueryParam("month"); v != "" {
		m, err := repository.ParseMonth(v)
		if err != nil || m.After(now) {
			return h.fail(c, badParam("month", v))
		}
		month = m
	}
	list, err := h.repo.ListUsage(c.Request().Context(), f.Scope(), month, now)
	return respond(c, h, http.StatusOK, list, err)
}

// BillingOverview handles GET /api/v1/admin/billing/overview?months=12
func (h *Handler) BillingOverview(c echo.Context) error {
	months, err := intParam(c, "months", defaultMRRMonths, 1, maxMRRMonths)
	if err != nil {
		return h.fail(c, err)
	}
	o, err := h.repo.BillingOverview(c.Request().Context(), months, h.clock())
	return respond(c, h, http.StatusOK, o, err)
}

// ListInvoices handles GET /api/v1/admin/invoices?status&tenant_id
func (h *Handler) ListInvoices(c echo.Context) error {
	f, page, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	broker := adminaccess.From(c).IsTenant()
	f.Issued = broker
	list, total, err := h.repo.ListInvoices(c.Request().Context(), f, h.clock())
	if broker {
		for i := range list {
			hideInvoiceInternals(&list[i])
		}
	}
	return paged(c, list, total, page, f, err, h)
}

// GetInvoice handles GET /api/v1/admin/invoices/:id
func (h *Handler) GetInvoice(c echo.Context) error {
	id, err := pathID(c, "id")
	if err != nil {
		return h.fail(c, err)
	}
	v, err := h.repo.InvoiceDetail(c.Request().Context(), id, h.clock())
	if err == nil {
		err = inScope(c, v.TenantID)
	}
	if err == nil && adminaccess.From(c).IsTenant() {
		if v.IssuedAt == nil {
			err = repository.ErrNotFound
		}
		hideInvoiceInternals(v)
	}
	return respond(c, h, http.StatusOK, v, err)
}

// GenerateInvoices handles POST /api/v1/admin/invoices/generate
func (h *Handler) GenerateInvoices(c echo.Context) error {
	var b struct {
		Month string `json:"month"`
	}
	if err := decode(c, &b); err != nil {
		return h.fail(c, err)
	}
	month, err := repository.ParseMonth(b.Month)
	if err != nil {
		return h.fail(c, badParam("month", b.Month))
	}
	res, err := h.repo.GenerateInvoices(c.Request().Context(), adminID(c), month, h.clock)
	return respond(c, h, http.StatusOK, res, err)
}

// SendInvoice handles POST /api/v1/admin/invoices/:id/send
func (h *Handler) SendInvoice(c echo.Context) error {
	id, err := pathID(c, "id")
	if err != nil {
		return h.fail(c, err)
	}
	v, err := h.repo.SendInvoice(c.Request().Context(), adminID(c), id, h.clock)
	return respond(c, h, http.StatusOK, v, err)
}

// VoidInvoice handles POST /api/v1/admin/invoices/:id/void
func (h *Handler) VoidInvoice(c echo.Context) error {
	id, err := pathID(c, "id")
	if err != nil {
		return h.fail(c, err)
	}
	v, err := h.repo.VoidInvoice(c.Request().Context(), adminID(c), id, h.clock)
	return respond(c, h, http.StatusOK, v, err)
}

// AddPayment handles POST /api/v1/admin/invoices/:id/payments
func (h *Handler) AddPayment(c echo.Context) error {
	id, err := pathID(c, "id")
	if err != nil {
		return h.fail(c, err)
	}
	var b struct {
		AmountUSD decimal.Decimal `json:"amount_usd"`
		Method    string          `json:"method"`
		Reference string          `json:"reference"`
		Note      *string         `json:"note"`
		PaidAt    string          `json:"paid_at"`
	}
	if err := decode(c, &b); err != nil {
		return h.fail(c, err)
	}
	paidAt, err := parseTime(b.PaidAt)
	if err != nil {
		return h.fail(c, badParam("paid_at", b.PaidAt))
	}
	in := repository.PaymentInput{AmountUSD: b.AmountUSD, Method: strings.ToUpper(b.Method), Reference: strings.TrimSpace(b.Reference), Note: b.Note, PaidAt: paidAt}
	switch {
	case !validDecimal(in.AmountUSD) || in.AmountUSD.IsZero():
		err = invalid("amount_usd must be above 0 with at most 2 decimals")
	case !slices.Contains(paymentMethods, in.Method):
		err = invalid("method must be one of %s", strings.Join(paymentMethods, ", "))
	case in.Reference == "" || len([]rune(in.Reference)) > maxReference:
		err = invalid("reference must have 1 to %d characters", maxReference)
	case in.Note != nil && len([]rune(*in.Note)) > maxNote:
		err = invalid("note must have at most %d characters", maxNote)
	case paidAt.After(h.now().Add(paidAtSkew)):
		err = invalid("paid_at must not be in the future")
	}
	if err != nil {
		return h.fail(c, err)
	}
	v, err := h.repo.AddPayment(c.Request().Context(), adminID(c), id, in, h.clock)
	return respond(c, h, http.StatusCreated, v, err)
}

// ListFlags handles GET /api/v1/admin/feature-flags
func (h *Handler) ListFlags(c echo.Context) error {
	list, err := h.repo.ListFlags(c.Request().Context(), adminaccess.From(c).TenantFilter())
	return respond(c, h, http.StatusOK, list, err)
}

func decodeEnabled(c echo.Context) (bool, error) {
	var b struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decode(c, &b); err != nil {
		return false, err
	}
	if b.Enabled == nil {
		return false, fmt.Errorf("%w: enabled is required", errBadBody)
	}
	return *b.Enabled, nil
}

// PatchFlag handles PATCH /api/v1/admin/feature-flags/:key
func (h *Handler) PatchFlag(c echo.Context) error {
	on, err := decodeEnabled(c)
	if err != nil {
		return h.fail(c, err)
	}
	f, err := h.repo.SetFlag(c.Request().Context(), adminID(c), c.Param("key"), on)
	return respond(c, h, http.StatusOK, f, err)
}

// PutFlagOverride handles PUT /api/v1/admin/feature-flags/:key/overrides/:tenantId
func (h *Handler) PutFlagOverride(c echo.Context) error {
	tenant, err := pathID(c, "tenantId")
	if err != nil {
		return h.fail(c, err)
	}
	on, err := decodeEnabled(c)
	if err != nil {
		return h.fail(c, err)
	}
	f, err := h.repo.SetFlagOverride(c.Request().Context(), adminID(c), c.Param("key"), tenant, on)
	return respond(c, h, http.StatusOK, f, err)
}

// DeleteFlagOverride handles DELETE /api/v1/admin/feature-flags/:key/overrides/:tenantId
func (h *Handler) DeleteFlagOverride(c echo.Context) error {
	tenant, err := pathID(c, "tenantId")
	if err != nil {
		return h.fail(c, err)
	}
	return respond(c, h, http.StatusOK, nil, h.repo.DeleteFlagOverride(c.Request().Context(), adminID(c), c.Param("key"), tenant))
}
