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

// ListAuditLogs godoc
// @Summary List admin actions
// @Description Newest first. Only SUPER_ADMIN sees entries tied to no tenant.
// @Tags Operations
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Param category query string false "Category, any case" Enums(WITHDRAWAL, WALLET, STATEMENT, TENANT, CONNECTION, TEAM, BILLING, FLAG, EMAIL, SETTLEMENT, MEMBER, PARTNER, KYC, SUPPORT)
// @Param admin_id query string false "Admin UUID" Format(uuid)
// @Param from query string false "Start, RFC 3339 or YYYY-MM-DD (midnight in Vietnam)"
// @Param to query string false "End (exclusive), same formats"
// @Param page query int false "Page" default(1) minimum(1)
// @Param page_size query int false "Rows per page; clamped to the range" default(50) minimum(1) maximum(500)
// @Success 200 {object} response.ResponsePaginationModel{data=[]repository.AuditLog}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, a TENANT account, or the tenant is outside your scope"
// @Router /admin/audit-logs [get]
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

// ListPlans godoc
// @Summary List plans
// @Description Cheapest first, without archived plans. A TENANT account sees public plans and the ones it subscribes to.
// @Tags Billing
// @Produce json
// @Security BearerAuth
// @Success 200 {object} response.ResponseModel{data=[]repository.Plan}
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Admin access required"
// @Router /admin/plans [get]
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

// CreatePlan godoc
// @Summary Create a plan (SUPER_ADMIN)
// @Description tier (STARTER, GROWTH or ENTERPRISE), name and monthly_price_usd are required. limits accepts members, trades, payouts and operators; null means unlimited.
// @Tags Billing
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body planBody true "Plan"
// @Success 201 {object} response.ResponseModel{data=repository.Plan}
// @Failure 400 {object} response.ResponseModel "Bad request body"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 422 {object} response.ResponseModel "A field breaks a rule"
// @Router /admin/plans [post]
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

// UpdatePlan godoc
// @Summary Update a plan (SUPER_ADMIN)
// @Description An absent field keeps its value; limits is replaced as a whole. A new price applies to subscribers from their next period, a new revenue share to trades closed from now on.
// @Tags Billing
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Plan UUID" Format(uuid)
// @Param request body planBody true "Fields to change"
// @Success 200 {object} response.ResponseModel{data=repository.Plan}
// @Failure 400 {object} response.ResponseModel "Invalid id or request body"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "Plan not found or archived"
// @Failure 422 {object} response.ResponseModel "A field breaks a rule"
// @Router /admin/plans/{id} [patch]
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

// DeletePlan godoc
// @Summary Archive a plan (SUPER_ADMIN)
// @Tags Billing
// @Produce json
// @Security BearerAuth
// @Param id path string true "Plan UUID" Format(uuid)
// @Success 200 {object} response.ResponseModel
// @Failure 400 {object} response.ResponseModel "Invalid id"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "Plan not found or archived"
// @Failure 409 {object} response.ResponseModel "A tenant still uses the plan"
// @Router /admin/plans/{id} [delete]
func (h *Handler) DeletePlan(c echo.Context) error {
	id, err := pathID(c, "id")
	if err != nil {
		return h.fail(c, err)
	}
	return respond(c, h, http.StatusOK, nil, h.repo.ArchivePlan(c.Request().Context(), adminID(c), id))
}

// ListSubscriptions godoc
// @Summary List subscriptions
// @Description One row per tenant: the live subscription, or the last one when canceled. status is TRIALING, ACTIVE, PAST_DUE (an invoice is overdue) or CANCELED.
// @Tags Billing
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Success 200 {object} response.ResponseModel{data=[]repository.Subscription}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Router /admin/subscriptions [get]
func (h *Handler) ListSubscriptions(c echo.Context) error {
	f, _, err := h.filter(c)
	if err != nil {
		return h.fail(c, err)
	}
	list, err := h.repo.ListSubscriptions(c.Request().Context(), f.Scope(), h.clock())
	return respond(c, h, http.StatusOK, list, err)
}

// subscriptionBody replaces every term of a tenant's subscription.
type subscriptionBody struct {
	PlanID         uuid.UUID        `json:"plan_id"`
	Cycle          string           `json:"cycle"`
	CustomPriceUSD *decimal.Decimal `json:"custom_price_usd"`
	TrialEndsAt    *string          `json:"trial_ends_at"`
}

// PutSubscription godoc
// @Summary Set a tenant's subscription (SUPER_ADMIN)
// @Description Replaces all terms. cycle is MONTHLY or YEARLY. Without custom_price_usd the plan's price applies; without trial_ends_at (RFC 3339 or YYYY-MM-DD) there is no trial. A period already charged is kept and the new price starts with the next one.
// @Tags Billing
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID" Format(uuid)
// @Param request body subscriptionBody true "Subscription terms"
// @Success 200 {object} response.ResponseModel{data=repository.Subscription}
// @Failure 400 {object} response.ResponseModel "Invalid tenant id, request body or trial_ends_at"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "Tenant not found"
// @Failure 422 {object} response.ResponseModel "Unknown or archived plan, bad cycle or price, or a trial that is not allowed"
// @Router /admin/subscriptions/{tenantId} [put]
func (h *Handler) PutSubscription(c echo.Context) error {
	tenant, err := pathID(c, "tenantId")
	if err != nil {
		return h.fail(c, err)
	}
	var b subscriptionBody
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

// DeleteSubscription godoc
// @Summary Cancel a tenant's subscription (SUPER_ADMIN)
// @Description Ends it now; the running period is not refunded.
// @Tags Billing
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID" Format(uuid)
// @Success 200 {object} response.ResponseModel
// @Failure 400 {object} response.ResponseModel "Invalid tenant id"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "The tenant has no live subscription"
// @Router /admin/subscriptions/{tenantId} [delete]
func (h *Handler) DeleteSubscription(c echo.Context) error {
	tenant, err := pathID(c, "tenantId")
	if err != nil {
		return h.fail(c, err)
	}
	return respond(c, h, http.StatusOK, nil, h.repo.CancelSubscription(c.Request().Context(), adminID(c), tenant, h.clock))
}

// ListUsage godoc
// @Summary Monthly usage against plan limits
// @Description One row per tenant. operators is today's count, whatever the month.
// @Tags Billing
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Param month query string false "YYYY-MM in Vietnam time, not in the future; default this month"
// @Success 200 {object} response.ResponseModel{data=[]repository.Usage}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Router /admin/usage [get]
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

// BillingOverview godoc
// @Summary Monthly recurring revenue and revenue share (SUPER_ADMIN)
// @Description Oldest month first; the last one is the running month.
// @Tags Billing
// @Produce json
// @Security BearerAuth
// @Param months query int false "Number of months; clamped to the range" default(12) minimum(1) maximum(36)
// @Success 200 {object} response.ResponseModel{data=repository.BillingOverview}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Router /admin/billing/overview [get]
func (h *Handler) BillingOverview(c echo.Context) error {
	months, err := intParam(c, "months", defaultMRRMonths, 1, maxMRRMonths)
	if err != nil {
		return h.fail(c, err)
	}
	o, err := h.repo.BillingOverview(c.Request().Context(), months, h.clock())
	return respond(c, h, http.StatusOK, o, err)
}

// ListInvoices godoc
// @Summary List invoices
// @Description Newest month first. OVERDUE is a SENT invoice past due_at. A TENANT account sees only invoices that were sent, with recorded_by null.
// @Tags Billing
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Tenant UUID" Format(uuid)
// @Param status query string false "Status, any case" Enums(DRAFT, SENT, OVERDUE, PAID, VOID)
// @Param page query int false "Page" default(1) minimum(1)
// @Param page_size query int false "Rows per page; clamped to the range" default(50) minimum(1) maximum(500)
// @Success 200 {object} response.ResponsePaginationModel{data=[]repository.Invoice}
// @Failure 400 {object} response.ResponseModel "Invalid parameter"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Router /admin/invoices [get]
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

// GetInvoice godoc
// @Summary Get an invoice
// @Description revenue_share_check compares the billed revenue share with today's transactions; a TENANT account does not get it.
// @Tags Billing
// @Produce json
// @Security BearerAuth
// @Param id path string true "Invoice UUID" Format(uuid)
// @Success 200 {object} response.ResponseModel{data=repository.Invoice}
// @Failure 400 {object} response.ResponseModel "Invalid id"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or the tenant is outside your scope"
// @Failure 404 {object} response.ResponseModel "Invoice not found, or not sent yet for a TENANT account"
// @Router /admin/invoices/{id} [get]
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

// generateInvoicesBody names the billing month as YYYY-MM.
type generateInvoicesBody struct {
	Month string `json:"month"`
}

// GenerateInvoices godoc
// @Summary Draft a month's invoices (SUPER_ADMIN)
// @Description One DRAFT per tenant that had a paid subscription in the month (YYYY-MM, Vietnam time). Running it again adds nothing: existing counts tenants already billed, skipped lists tenants with nothing to charge.
// @Tags Billing
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body generateInvoicesBody true "Billing month"
// @Success 200 {object} response.ResponseModel{data=repository.GenerateResult}
// @Failure 400 {object} response.ResponseModel "Bad request body or month"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 422 {object} response.ResponseModel "The month has not ended"
// @Router /admin/invoices/generate [post]
func (h *Handler) GenerateInvoices(c echo.Context) error {
	var b generateInvoicesBody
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

// SendInvoice godoc
// @Summary Send a draft invoice (SUPER_ADMIN)
// @Description The invoice becomes SENT and is due in 14 days. It is emailed to the tenant's billing_email; emailed is false when there is none.
// @Tags Billing
// @Produce json
// @Security BearerAuth
// @Param id path string true "Invoice UUID" Format(uuid)
// @Success 200 {object} response.ResponseModel{data=repository.SentInvoice}
// @Failure 400 {object} response.ResponseModel "Invalid id"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "Invoice not found"
// @Failure 409 {object} response.ResponseModel "The invoice is not a DRAFT"
// @Router /admin/invoices/{id}/send [post]
func (h *Handler) SendInvoice(c echo.Context) error {
	id, err := pathID(c, "id")
	if err != nil {
		return h.fail(c, err)
	}
	v, err := h.repo.SendInvoice(c.Request().Context(), adminID(c), id, h.clock)
	return respond(c, h, http.StatusOK, v, err)
}

// VoidInvoice godoc
// @Summary Void an invoice (SUPER_ADMIN)
// @Description Frees the month, so it can be generated again.
// @Tags Billing
// @Produce json
// @Security BearerAuth
// @Param id path string true "Invoice UUID" Format(uuid)
// @Success 200 {object} response.ResponseModel{data=repository.Invoice}
// @Failure 400 {object} response.ResponseModel "Invalid id"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "Invoice not found"
// @Failure 409 {object} response.ResponseModel "The invoice is PAID or VOID, or has a payment"
// @Router /admin/invoices/{id}/void [post]
func (h *Handler) VoidInvoice(c echo.Context) error {
	id, err := pathID(c, "id")
	if err != nil {
		return h.fail(c, err)
	}
	v, err := h.repo.VoidInvoice(c.Request().Context(), adminID(c), id, h.clock)
	return respond(c, h, http.StatusOK, v, err)
}

// invoicePaymentBody is money received for an invoice.
type invoicePaymentBody struct {
	AmountUSD decimal.Decimal `json:"amount_usd"`
	Method    string          `json:"method"`
	Reference string          `json:"reference"`
	Note      *string         `json:"note"`
	PaidAt    string          `json:"paid_at"`
}

// AddPayment godoc
// @Summary Record an invoice payment (SUPER_ADMIN)
// @Description method is CARD or BANK_TRANSFER; paid_at is RFC 3339 or YYYY-MM-DD. The invoice becomes PAID once nothing is outstanding.
// @Tags Billing
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Invoice UUID" Format(uuid)
// @Param request body invoicePaymentBody true "Payment"
// @Success 201 {object} response.ResponseModel{data=repository.Invoice}
// @Failure 400 {object} response.ResponseModel "Invalid id, request body or paid_at"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "Invoice not found"
// @Failure 409 {object} response.ResponseModel "The invoice is not SENT or OVERDUE, or the reference is already recorded on it"
// @Failure 422 {object} response.ResponseModel "A field breaks a rule, or the amount exceeds what is outstanding"
// @Router /admin/invoices/{id}/payments [post]
func (h *Handler) AddPayment(c echo.Context) error {
	id, err := pathID(c, "id")
	if err != nil {
		return h.fail(c, err)
	}
	var b invoicePaymentBody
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

// ListFlags godoc
// @Summary List feature flags
// @Description overrides holds only the tenants in the caller's scope.
// @Tags Feature Flags
// @Produce json
// @Security BearerAuth
// @Success 200 {object} response.ResponseModel{data=[]repository.FeatureFlag}
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Not an admin, or a TENANT account"
// @Router /admin/feature-flags [get]
func (h *Handler) ListFlags(c echo.Context) error {
	list, err := h.repo.ListFlags(c.Request().Context(), adminaccess.From(c).TenantFilter())
	return respond(c, h, http.StatusOK, list, err)
}

// enabledBody switches a flag; enabled is required.
type enabledBody struct {
	Enabled *bool `json:"enabled"`
}

func decodeEnabled(c echo.Context) (bool, error) {
	var b enabledBody
	if err := decode(c, &b); err != nil {
		return false, err
	}
	if b.Enabled == nil {
		return false, fmt.Errorf("%w: enabled is required", errBadBody)
	}
	return *b.Enabled, nil
}

// PatchFlag godoc
// @Summary Switch a feature flag for everyone (SUPER_ADMIN)
// @Description A flag that is off here is off for every tenant, whatever its override says.
// @Tags Feature Flags
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param key path string true "Flag key"
// @Param request body enabledBody true "New value"
// @Success 200 {object} response.ResponseModel{data=repository.FeatureFlag}
// @Failure 400 {object} response.ResponseModel "Bad request body, or enabled is missing"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "Flag not found"
// @Router /admin/feature-flags/{key} [patch]
func (h *Handler) PatchFlag(c echo.Context) error {
	on, err := decodeEnabled(c)
	if err != nil {
		return h.fail(c, err)
	}
	f, err := h.repo.SetFlag(c.Request().Context(), adminID(c), c.Param("key"), on)
	return respond(c, h, http.StatusOK, f, err)
}

// PutFlagOverride godoc
// @Summary Set a tenant's feature flag override (SUPER_ADMIN)
// @Description The override counts only while the flag is on for everyone.
// @Tags Feature Flags
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param key path string true "Flag key"
// @Param tenantId path string true "Tenant UUID" Format(uuid)
// @Param request body enabledBody true "Value for this tenant"
// @Success 200 {object} response.ResponseModel{data=repository.FeatureFlag}
// @Failure 400 {object} response.ResponseModel "Invalid tenant id or request body, or enabled is missing"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "Flag or tenant not found"
// @Router /admin/feature-flags/{key}/overrides/{tenantId} [put]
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

// DeleteFlagOverride godoc
// @Summary Remove a tenant's feature flag override (SUPER_ADMIN)
// @Description The tenant then follows the global value. Also succeeds when there is no override.
// @Tags Feature Flags
// @Produce json
// @Security BearerAuth
// @Param key path string true "Flag key"
// @Param tenantId path string true "Tenant UUID" Format(uuid)
// @Success 200 {object} response.ResponseModel
// @Failure 400 {object} response.ResponseModel "Invalid tenant id"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "Flag or tenant not found"
// @Router /admin/feature-flags/{key}/overrides/{tenantId} [delete]
func (h *Handler) DeleteFlagOverride(c echo.Context) error {
	tenant, err := pathID(c, "tenantId")
	if err != nil {
		return h.fail(c, err)
	}
	return respond(c, h, http.StatusOK, nil, h.repo.DeleteFlagOverride(c.Request().Context(), adminID(c), c.Param("key"), tenant))
}
