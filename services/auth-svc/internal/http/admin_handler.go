package http

import (
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	coremw "github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/service"
)

// AdminHandler serves tenant onboarding and admin team management.
type AdminHandler struct {
	ops *service.AdminOps
	db  database.DBTX
}

func NewAdminHandler(ops *service.AdminOps, db database.DBTX) *AdminHandler {
	return &AdminHandler{ops: ops, db: db}
}

func (h *AdminHandler) mount(auth *echo.Group, jwtManager *security.JWTManager) {
	g := auth.Group("/admin", coremw.RequireAdminToken(jwtManager), adminaccess.Middleware(h.db))
	g.GET("/me", h.Me)
	g.POST("/me/password", h.ChangePassword)
	g.GET("/tenants/:id/connection", h.GetConnection)

	super := adminaccess.RequireSuperAdmin()
	g.POST("/tenants", h.CreateTenant, super)
	g.PATCH("/tenants/:id", h.UpdateTenant, super)
	g.POST("/tenants/:id/sso/check", h.CheckSSO, super)
	g.PUT("/tenants/:id/connection", h.UpdateConnection, super)
	g.POST("/tenants/:id/connection/webhook-secret", h.RotateWebhookSecret, super)
	g.GET("/admins", h.ListAdmins, super)
	g.POST("/admins", h.CreateAdmin, super)
	g.PATCH("/admins/:id", h.UpdateAdmin, super)
	g.POST("/admins/:id/reset-credentials", h.ResetCredentials, super)
}

func adminOpsError(c echo.Context, err error) error {
	var ae *service.AdminError
	if !errors.As(err, &ae) {
		return mapAuthError(c, err)
	}
	status := map[service.AdminErrorKind]int{
		service.KindInvalid:     http.StatusBadRequest,
		service.KindForbidden:   http.StatusForbidden,
		service.KindNotFound:    http.StatusNotFound,
		service.KindConflict:    http.StatusConflict,
		service.KindRule:        http.StatusUnprocessableEntity,
		service.KindUnavailable: http.StatusServiceUnavailable,
	}[ae.Kind]
	return response.Error(c, status, ae.Message, ae)
}

func respond[T any](c echo.Context, status int, data T, err error) error {
	if err != nil {
		return adminOpsError(c, err)
	}
	return response.Success(c, status, service.SuccessMessage, data)
}

// respondSecret marks one-time secrets as not cacheable.
func respondSecret[T any](c echo.Context, status int, data T, err error) error {
	c.Response().Header().Set(echo.HeaderCacheControl, "no-store")
	return respond(c, status, data, err)
}

func actorID(c echo.Context) uuid.UUID { return adminaccess.From(c).AdminID }

// bindID reads the :id path parameter and, when req is not nil, the JSON body; ok is false once a 400 was sent.
func bindID(c echo.Context, req any) (id uuid.UUID, ok bool, err error) {
	id, err = uuid.Parse(c.Param("id"))
	if err != nil {
		return id, false, response.BadRequest(c, "invalid id")
	}
	if req != nil {
		if err := c.Bind(req); err != nil {
			return id, false, response.BadRequest(c, "invalid request body")
		}
	}
	return id, true, nil
}

// Me godoc
// @Summary Current admin
// @Tags Admin
// @Produce json
// @Security BearerAuth
// @Success 200 {object} response.ResponseModel{data=dto.CurrentAdminResponse}
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel "Not an admin token"
// @Router /auth/admin/me [get]
func (h *AdminHandler) Me(c echo.Context) error {
	res, err := h.ops.Me(c.Request().Context(), adminaccess.From(c))
	return respond(c, http.StatusOK, res, err)
}

// ChangePassword godoc
// @Summary Change own password
// @Description Needs the current password and an unused TOTP code (401 when wrong). Every session of the caller ends, so log in again.
// @Tags Admin
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.ChangePasswordRequest true "Passwords and TOTP code"
// @Success 200 {object} response.ResponseModel
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel "Not an admin token"
// @Failure 422 {object} response.ResponseModel "New password is too short, too long or unchanged"
// @Failure 429 {object} response.ResponseModel "Too many failed attempts, see Retry-After"
// @Router /auth/admin/me/password [post]
func (h *AdminHandler) ChangePassword(c echo.Context) error {
	var req dto.ChangePasswordRequest
	if err := c.Bind(&req); err != nil {
		return response.BadRequest(c, "invalid request body")
	}
	return respond[any](c, http.StatusOK, nil, h.ops.ChangePassword(c.Request().Context(), actorID(c), &req))
}

// CreateTenant godoc
// @Summary Create a tenant (SUPER_ADMIN)
// @Description The tenant starts SUSPENDED.
// @Tags Admin
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.CreateTenantRequest true "Tenant"
// @Success 201 {object} response.ResponseModel{data=dto.TenantResponse}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 409 {object} response.ResponseModel "Code already exists"
// @Failure 422 {object} response.ResponseModel
// @Failure 503 {object} response.ResponseModel "DATA_ENCRYPTION_KEY is not set, secrets cannot be stored"
// @Router /auth/admin/tenants [post]
func (h *AdminHandler) CreateTenant(c echo.Context) error {
	var req dto.CreateTenantRequest
	if err := c.Bind(&req); err != nil {
		return response.BadRequest(c, "invalid request body")
	}
	res, err := h.ops.CreateTenant(c.Request().Context(), actorID(c), &req)
	return respond(c, http.StatusCreated, res, err)
}

// UpdateTenant godoc
// @Summary Update a tenant (SUPER_ADMIN)
// @Description Only the fields present change. ACTIVE needs sso_issuer and sso_client_id. A new sso_issuer needs sso_client_secret when one is stored.
// @Tags Admin
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Tenant ID"
// @Param request body dto.UpdateTenantRequest true "Changes"
// @Success 200 {object} response.ResponseModel{data=dto.TenantResponse}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Failure 409 {object} response.ResponseModel "sso_issuer cannot change while the tenant has members"
// @Failure 422 {object} response.ResponseModel
// @Failure 503 {object} response.ResponseModel "DATA_ENCRYPTION_KEY is not set, secrets cannot be stored"
// @Router /auth/admin/tenants/{id} [patch]
func (h *AdminHandler) UpdateTenant(c echo.Context) error {
	var req dto.UpdateTenantRequest
	id, ok, err := bindID(c, &req)
	if !ok {
		return err
	}
	res, err := h.ops.UpdateTenant(c.Request().Context(), actorID(c), id, &req)
	return respond(c, http.StatusOK, res, err)
}

// GetConnection godoc
// @Summary Broker connection of a tenant
// @Description Secrets are never returned. Only a SUPER_ADMIN sees the full statement URL and sso.redirect_shared_with; others get the URL without credentials, query and fragment, and an empty list.
// @Tags Admin
// @Produce json
// @Security BearerAuth
// @Param id path string true "Tenant ID"
// @Success 200 {object} response.ResponseModel{data=dto.TenantConnectionResponse}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Router /auth/admin/tenants/{id}/connection [get]
func (h *AdminHandler) GetConnection(c echo.Context) error {
	id, ok, err := bindID(c, nil)
	if !ok {
		return err
	}
	access := adminaccess.From(c)
	if !access.CanAccessTenant(id) {
		return response.Forbidden(c, "no access to this tenant")
	}
	res, err := h.ops.GetConnection(c.Request().Context(), id, access.IsSuperAdmin())
	return respond(c, http.StatusOK, res, err)
}

// CheckSSO godoc
// @Summary Test the saved SSO settings of a tenant (SUPER_ADMIN)
// @Description Reads the issuer's discovery document, then sends a made-up code to its token endpoint to see whether the client id and secret are refused. Nobody is signed in and nothing is saved. It cannot tell whether the broker registered the callback.
// @Description OK: the client was accepted. UNREACHABLE: no answer. BAD_DISCOVERY: no valid discovery document for this exact issuer. CLIENT_REJECTED: wrong client id or secret. CLIENT_UNVERIFIED: discovery works, the token endpoint gave no clear answer.
// @Tags Admin
// @Produce json
// @Security BearerAuth
// @Param id path string true "Tenant ID"
// @Success 200 {object} response.ResponseModel{data=dto.SSOCheckResponse}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Failure 422 {object} response.ResponseModel "Issuer or client id is not saved yet"
// @Router /auth/admin/tenants/{id}/sso/check [post]
func (h *AdminHandler) CheckSSO(c echo.Context) error {
	id, ok, err := bindID(c, nil)
	if !ok {
		return err
	}
	res, err := h.ops.CheckSSO(c.Request().Context(), id)
	return respond(c, http.StatusOK, res, err)
}

// UpdateConnection godoc
// @Summary Update the statement source of a tenant (SUPER_ADMIN)
// @Description Only the fields present change; an empty string clears the value. A new statement_url origin needs statement_token when one is stored; clearing the URL clears the token.
// @Tags Admin
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Tenant ID"
// @Param request body dto.UpdateConnectionRequest true "Changes"
// @Success 200 {object} response.ResponseModel{data=dto.TenantConnectionResponse}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Failure 422 {object} response.ResponseModel
// @Failure 503 {object} response.ResponseModel "DATA_ENCRYPTION_KEY is not set, secrets cannot be stored"
// @Router /auth/admin/tenants/{id}/connection [put]
func (h *AdminHandler) UpdateConnection(c echo.Context) error {
	var req dto.UpdateConnectionRequest
	id, ok, err := bindID(c, &req)
	if !ok {
		return err
	}
	res, err := h.ops.UpdateConnection(c.Request().Context(), actorID(c), id, &req)
	return respond(c, http.StatusOK, res, err)
}

// RotateWebhookSecret godoc
// @Summary Generate a new webhook secret (SUPER_ADMIN)
// @Description The secret is returned only once and replaces the old one at once.
// @Tags Admin
// @Produce json
// @Security BearerAuth
// @Param id path string true "Tenant ID"
// @Success 200 {object} response.ResponseModel{data=dto.WebhookSecretResponse}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Failure 503 {object} response.ResponseModel "DATA_ENCRYPTION_KEY is not set, secrets cannot be stored"
// @Router /auth/admin/tenants/{id}/connection/webhook-secret [post]
func (h *AdminHandler) RotateWebhookSecret(c echo.Context) error {
	id, ok, err := bindID(c, nil)
	if !ok {
		return err
	}
	res, err := h.ops.RotateWebhookSecret(c.Request().Context(), actorID(c), id)
	return respondSecret(c, http.StatusOK, res, err)
}

// ListAdmins godoc
// @Summary List admins (SUPER_ADMIN)
// @Tags Admin
// @Produce json
// @Security BearerAuth
// @Success 200 {object} response.ResponseModel{data=[]dto.AdminAccount}
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Router /auth/admin/admins [get]
func (h *AdminHandler) ListAdmins(c echo.Context) error {
	res, err := h.ops.ListAdmins(c.Request().Context())
	return respond(c, http.StatusOK, res, err)
}

// CreateAdmin godoc
// @Summary Create an admin (SUPER_ADMIN)
// @Description A TENANT account (a broker's own read-only login) needs all_tenants false and at least one tenant. temporary_password and totp_uri are returned only once.
// @Tags Admin
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.CreateAdminRequest true "Admin"
// @Success 201 {object} response.ResponseModel{data=dto.AdminCredentialsResponse}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 409 {object} response.ResponseModel "Email already used by an admin"
// @Failure 422 {object} response.ResponseModel "Invalid tenant scope"
// @Failure 503 {object} response.ResponseModel "DATA_ENCRYPTION_KEY is not set, secrets cannot be stored"
// @Router /auth/admin/admins [post]
func (h *AdminHandler) CreateAdmin(c echo.Context) error {
	var req dto.CreateAdminRequest
	if err := c.Bind(&req); err != nil {
		return response.BadRequest(c, "invalid request body")
	}
	res, err := h.ops.CreateAdmin(c.Request().Context(), actorID(c), &req)
	return respondSecret(c, http.StatusCreated, res, err)
}

// UpdateAdmin godoc
// @Summary Update an admin (SUPER_ADMIN)
// @Description Only the fields present change. Disabling ends the admin's sessions.
// @Tags Admin
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Admin ID"
// @Param request body dto.UpdateAdminRequest true "Changes"
// @Success 200 {object} response.ResponseModel{data=dto.AdminAccount}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Failure 422 {object} response.ResponseModel "Invalid tenant scope, or demoting or disabling yourself"
// @Router /auth/admin/admins/{id} [patch]
func (h *AdminHandler) UpdateAdmin(c echo.Context) error {
	var req dto.UpdateAdminRequest
	id, ok, err := bindID(c, &req)
	if !ok {
		return err
	}
	res, err := h.ops.UpdateAdmin(c.Request().Context(), actorID(c), id, &req)
	return respond(c, http.StatusOK, res, err)
}

// ResetCredentials godoc
// @Summary Reset an admin's password and TOTP (SUPER_ADMIN)
// @Description Returned only once; every session of that admin ends.
// @Tags Admin
// @Produce json
// @Security BearerAuth
// @Param id path string true "Admin ID"
// @Success 200 {object} response.ResponseModel{data=dto.AdminCredentialsResponse}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Failure 422 {object} response.ResponseModel "Own account"
// @Failure 503 {object} response.ResponseModel "DATA_ENCRYPTION_KEY is not set, secrets cannot be stored"
// @Router /auth/admin/admins/{id}/reset-credentials [post]
func (h *AdminHandler) ResetCredentials(c echo.Context) error {
	id, ok, err := bindID(c, nil)
	if !ok {
		return err
	}
	res, err := h.ops.ResetCredentials(c.Request().Context(), actorID(c), id)
	return respondSecret(c, http.StatusOK, res, err)
}
