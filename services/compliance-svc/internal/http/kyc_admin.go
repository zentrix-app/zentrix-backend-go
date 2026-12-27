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

// ListKYC godoc
// @Summary List KYC profiles
// @Description PENDING profiles first, the longest wait on top, then the newest others. Only the admin's tenants; no identity values.
// @Tags KYC
// @Produce json
// @Security BearerAuth
// @Param status query string false "Status" Enums(PENDING, APPROVED, REJECTED)
// @Param tenant_id query string false "Only this tenant UUID"
// @Param page query int false "Page (default 1)"
// @Param page_size query int false "Page size (default 50, max 200)"
// @Success 200 {object} response.ResponsePaginationModel{data=[]repository.KYCRow}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Router /admin/kyc [get]
func (h *Handler) ListKYC(c echo.Context) error {
	f, page, err := adminFilter(c, repository.KYCPending, repository.KYCApproved, repository.KYCRejected)
	if err != nil {
		return h.fail(c, err)
	}
	list, total, err := h.repo.ListKYC(c.Request().Context(), f)
	return paged(h, c, page, f.Limit, list, total, err)
}

// GetKYC godoc
// @Summary View a KYC profile
// @Description Returns the decrypted identity values and the kinds of the stored images. Every view is written to the audit log.
// @Tags KYC
// @Produce json
// @Security BearerAuth
// @Param tenantUserId path string true "Tenant user UUID"
// @Success 200 {object} response.ResponseModel{data=repository.KYCDetail}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Failure 503 {object} response.ResponseModel "encryption_not_configured"
// @Router /admin/kyc/{tenantUserId} [get]
func (h *Handler) GetKYC(c echo.Context) error {
	noStore(c)
	d, err := h.repo.ViewKYC(c.Request().Context(), adminID(c), scopedMember(c))
	return h.respond(c, http.StatusOK, d, err)
}

// GetDocument godoc
// @Summary View a KYC image
// @Description Returns the image itself, as uploaded; refusals are JSON. Every view is written to the audit log.
// @Tags KYC
// @Produce image/jpeg,image/png,json
// @Security BearerAuth
// @Param tenantUserId path string true "Tenant user UUID"
// @Param kind path string true "Image kind" Enums(ID_FRONT, ID_BACK, SELFIE)
// @Success 200 {file} file "JPEG or PNG image"
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Failure 503 {object} response.ResponseModel "encryption_not_configured"
// @Router /admin/kyc/{tenantUserId}/documents/{kind} [get]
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

// ApproveKYC godoc
// @Summary Approve a KYC profile
// @Description submitted_at must be exactly the value the profile was read with; reason is ignored. The member is notified.
// @Tags KYC
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param tenantUserId path string true "Tenant user UUID"
// @Param request body reviewBody true "The reviewed submission"
// @Success 200 {object} response.ResponseModel{data=repository.KYCRow}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Failure 409 {object} response.ResponseModel "kyc_state_changed: not PENDING, or submitted again since"
// @Failure 422 {object} response.ResponseModel "invalid_submitted_at"
// @Router /admin/kyc/{tenantUserId}/approve [post]
func (h *Handler) ApproveKYC(c echo.Context) error {
	b, err := decodeReview(c)
	if err != nil {
		return h.fail(c, err)
	}
	k, err := h.repo.ReviewKYC(c.Request().Context(), adminID(c), scopedMember(c), *b.SubmittedAt, "")
	return h.respond(c, http.StatusOK, k, err)
}

// RejectKYC godoc
// @Summary Reject a KYC profile
// @Description submitted_at must be exactly the value the profile was read with; reason has 1 to 500 characters and is shown to the member, who is notified and may submit again.
// @Tags KYC
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param tenantUserId path string true "Tenant user UUID"
// @Param request body reviewBody true "The reviewed submission and the reason"
// @Success 200 {object} response.ResponseModel{data=repository.KYCRow}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Failure 409 {object} response.ResponseModel "kyc_state_changed: not PENDING, or submitted again since"
// @Failure 422 {object} response.ResponseModel "invalid_submitted_at or invalid_reason"
// @Router /admin/kyc/{tenantUserId}/reject [post]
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
