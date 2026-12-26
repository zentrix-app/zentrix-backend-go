package http

import (
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/api"
	"github.com/zentrix-app/zentrix-backend-go/services/compliance-svc/internal/repository"
)

const localsMember = "kyc_member"

// kycScope admits only admins who may see the tenant the profile belongs to.
func (h *Handler) kycScope(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		id, err := api.PathID(c, "tenantUserId")
		if err != nil {
			return h.fail(c, err)
		}
		tenant, err := h.repo.KYCTenant(c.Request().Context(), id)
		if err != nil {
			return h.fail(c, err)
		}
		if !adminaccess.From(c).CanAccessTenant(tenant) {
			return h.fail(c, errScope)
		}
		c.Set(localsMember, id)
		return next(c)
	}
}

func scopedMember(c echo.Context) uuid.UUID { return c.Get(localsMember).(uuid.UUID) }

func noStore(c echo.Context) { c.Response().Header().Set(echo.HeaderCacheControl, "no-store") }

// ListKYC handles GET /api/v1/admin/kyc?status&tenant_id
func (h *Handler) ListKYC(c echo.Context) error {
	f, page, err := adminFilter(c, repository.KYCPending, repository.KYCApproved, repository.KYCRejected)
	if err != nil {
		return h.fail(c, err)
	}
	list, total, err := h.repo.ListKYC(c.Request().Context(), f)
	return paged(h, c, page, f.Limit, list, total, err)
}

// GetKYC handles GET /api/v1/admin/kyc/:tenantUserId
func (h *Handler) GetKYC(c echo.Context) error {
	noStore(c)
	d, err := h.repo.ViewKYC(c.Request().Context(), adminID(c), scopedMember(c))
	return h.respond(c, http.StatusOK, d, err)
}

// GetDocument handles GET /api/v1/admin/kyc/:tenantUserId/documents/:kind
func (h *Handler) GetDocument(c echo.Context) error {
	noStore(c)
	d, err := h.repo.ViewDocument(c.Request().Context(), adminID(c), scopedMember(c), strings.ToUpper(c.Param("kind")))
	if err != nil {
		return h.fail(c, err)
	}
	// The bytes come from a member: the browser may only ever show them as this image type.
	c.Response().Header().Set(echo.HeaderXContentTypeOptions, "nosniff")
	c.Response().Header().Set(echo.HeaderContentSecurityPolicy, "default-src 'none'; sandbox")
	return c.Blob(http.StatusOK, d.Mime, d.Data)
}

// reviewBody names the submission the admin looked at: submitted_at exactly as GET returned it.
type reviewBody struct {
	SubmittedAt *time.Time `json:"submitted_at"`
	Reason      string     `json:"reason"`
}

func decodeReview(c echo.Context) (b reviewBody, err error) {
	if err = api.Decode(c, &b, maxBodyBytes); err == nil && b.SubmittedAt == nil {
		err = api.Invalid("invalid_submitted_at", "submitted_at of the reviewed submission is required")
	}
	return b, err
}

// ApproveKYC handles POST /api/v1/admin/kyc/:tenantUserId/approve
func (h *Handler) ApproveKYC(c echo.Context) error {
	b, err := decodeReview(c)
	if err != nil {
		return h.fail(c, err)
	}
	k, err := h.repo.ReviewKYC(c.Request().Context(), adminID(c), scopedMember(c), *b.SubmittedAt, "")
	return h.respond(c, http.StatusOK, k, err)
}

// RejectKYC handles POST /api/v1/admin/kyc/:tenantUserId/reject
func (h *Handler) RejectKYC(c echo.Context) error {
	b, err := decodeReview(c)
	if err != nil {
		return h.fail(c, err)
	}
	reason, err := text("reason", b.Reason, 1, maxReason)
	if err != nil {
		return h.fail(c, err)
	}
	k, err := h.repo.ReviewKYC(c.Request().Context(), adminID(c), scopedMember(c), *b.SubmittedAt, reason)
	return h.respond(c, http.StatusOK, k, err)
}
