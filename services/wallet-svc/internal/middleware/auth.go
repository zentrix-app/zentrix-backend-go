package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	coremw "github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

// User access tokens are scoped to one tenant membership (tenant_id +
// tenant_user_id claims, see security.UserTokenClaims). The ownership checks
// below require every tenant / tenant user named in a request to be the
// caller's own, then confirm it against the database. An admin may name any
// tenant in their scope (adminaccess), and the tenant user must belong to it.
//
// Every check fails closed: a request without an authenticated caller is
// rejected, never passed through.

// AuthMiddleware validates the JWT bearer token via pkg/core/middleware.RequireAuth.
func AuthMiddleware(jwtManager *security.JWTManager) echo.MiddlewareFunc {
	return coremw.RequireAuth(jwtManager)
}

// authenticatedCaller returns the caller set by AuthMiddleware, or nil.
func authenticatedCaller(c echo.Context) *security.CallerClaims {
	caller, _ := c.Get(coremw.LocalsCaller).(*security.CallerClaims)
	return caller
}

// RequireAdmin ensures the authenticated caller is an admin operator.
func RequireAdmin() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			caller := authenticatedCaller(c)
			if caller == nil {
				return response.Unauthorized(c, "Authentication required")
			}
			if !caller.IsAdmin {
				return response.Forbidden(c, "admin access required")
			}
			return next(c)
		}
	}
}

// RequireMember refuses admins: only the member who receives the emailed code may add a payout address.
func RequireMember() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			caller := authenticatedCaller(c)
			if caller == nil {
				return response.Unauthorized(c, "Authentication required")
			}
			if caller.IsAdmin {
				return response.Forbidden(c, "only the member can do this")
			}
			return next(c)
		}
	}
}

// MemberOrSuperAdmin refuses operators on routes that act in a member's place; the admin UI does not use these.
func MemberOrSuperAdmin() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			caller := authenticatedCaller(c)
			if caller == nil {
				return response.Unauthorized(c, "Authentication required")
			}
			if caller.IsAdmin && !adminaccess.From(c).IsSuperAdmin() {
				return response.Forbidden(c, "super admin access required")
			}
			return next(c)
		}
	}
}

// ValidateTenantUserParam verifies that the caller owns the tenant user identified by route param
// (and the :tenantId param, when the route has one).
func ValidateTenantUserParam(repo repository.TenantUserRepository, paramName string) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			caller := authenticatedCaller(c)
			if caller == nil {
				return response.Unauthorized(c, "Authentication required")
			}
			if caller.IsAdmin {
				if d := checkAdminTarget(c, repo, c.Param("tenantId"), c.Param(paramName)); d != nil {
					return d.send(c)
				}
				return next(c)
			}

			if rawTenant := c.Param("tenantId"); rawTenant != "" {
				if tenantID, err := uuid.Parse(rawTenant); err != nil || tenantID != caller.TenantID {
					return response.Forbidden(c, "access denied: token is not valid for this tenant")
				}
			}

			rawID := c.Param(paramName)
			if rawID == "" {
				return response.BadRequest(c, "missing "+paramName)
			}
			tuID, err := uuid.Parse(rawID)
			if err != nil {
				return response.BadRequest(c, "invalid "+paramName)
			}

			if d := checkOwnTenantUser(c.Request().Context(), repo, caller, tuID); d != nil {
				return d.send(c)
			}
			return next(c)
		}
	}
}

// ValidateTenantUserBody verifies that the caller owns the tenant user identified in the JSON body
// (and the "tenant_id" field, when present).
func ValidateTenantUserBody(repo repository.TenantUserRepository, fieldName string) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			caller := authenticatedCaller(c)
			if caller == nil {
				return response.Unauthorized(c, "Authentication required")
			}
			bodyBytes, err := io.ReadAll(c.Request().Body)
			if err != nil {
				return response.BadRequest(c, "invalid request body")
			}
			c.Request().Body = io.NopCloser(bytes.NewReader(bodyBytes))

			var payload map[string]any
			if err := json.Unmarshal(bodyBytes, &payload); err != nil {
				return response.BadRequest(c, "invalid request body")
			}
			// Handlers bind with encoding/json, which matches keys case-insensitively (last wins).
			folded, ok := foldKeys(payload)
			if !ok {
				return response.BadRequest(c, "duplicate keys in request body")
			}
			if caller.IsAdmin {
				rawTenant, _ := folded[foldKey("tenant_id")].(string)
				rawID, _ := folded[foldKey(fieldName)].(string)
				if d := checkAdminTarget(c, repo, rawTenant, rawID); d != nil {
					return d.send(c)
				}
				return next(c)
			}

			if raw, exists := folded[foldKey("tenant_id")]; exists {
				if d := checkOwnTenant(caller, raw); d != nil {
					return d.send(c)
				}
			}

			raw, exists := folded[foldKey(fieldName)]
			if !exists {
				return response.BadRequest(c, fieldName+" is required")
			}
			strID, ok := raw.(string)
			if !ok || strID == "" {
				return response.BadRequest(c, "invalid "+fieldName)
			}
			tuID, err := uuid.Parse(strID)
			if err != nil {
				return response.BadRequest(c, "invalid "+fieldName+" uuid")
			}

			if d := checkOwnTenantUser(c.Request().Context(), repo, caller, tuID); d != nil {
				return d.send(c)
			}
			return next(c)
		}
	}
}

// ValidateRegisterTrader lets a regular user register only their own membership:
// tenant_id, user_id and external_uuid must all match the membership in the token.
// The handler checks an admin's tenant scope, and only a super admin may add someone who never signed in.
func ValidateRegisterTrader(repo repository.TenantUserRepository) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			caller := authenticatedCaller(c)
			if caller == nil {
				return response.Unauthorized(c, "Authentication required")
			}
			if caller.IsAdmin {
				return next(c)
			}

			bodyBytes, err := io.ReadAll(c.Request().Body)
			if err != nil {
				return response.BadRequest(c, "invalid request body")
			}
			c.Request().Body = io.NopCloser(bytes.NewReader(bodyBytes))

			var payload struct {
				TenantID     any    `json:"tenant_id"`
				UserID       uint64 `json:"user_id"`
				ExternalUUID string `json:"external_uuid"`
			}
			if err := json.Unmarshal(bodyBytes, &payload); err != nil {
				return response.BadRequest(c, "invalid request body")
			}

			if d := checkOwnTenant(caller, payload.TenantID); d != nil {
				return d.send(c)
			}
			if payload.UserID != uint64(caller.UserID) {
				return response.Forbidden(c, "cannot register trading account for another user")
			}

			tu, err := repo.FindByID(c.Request().Context(), caller.TenantUserID)
			if err != nil {
				return response.Forbidden(c, "access denied: tenant membership not found")
			}
			if tu.UserID != uint64(caller.UserID) || tu.TenantID != caller.TenantID || tu.ExternalUserUUID != payload.ExternalUUID {
				return response.Forbidden(c, "cannot register another broker identity")
			}

			return next(c)
		}
	}
}

// foldKeys re-keys payload by folded name; ok is false when two keys fold to the same name.
func foldKeys(payload map[string]any) (map[string]any, bool) {
	folded := make(map[string]any, len(payload))
	for k, v := range payload {
		fk := foldKey(k)
		if _, dup := folded[fk]; dup {
			return nil, false
		}
		folded[fk] = v
	}
	return folded, true
}

// foldKey mirrors encoding/json's field-name folding (equivalent to strings.EqualFold).
func foldKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		for {
			next := unicode.SimpleFold(r)
			if next <= r {
				r = next
				break
			}
			r = next
		}
		b.WriteRune(r)
	}
	return b.String()
}

// denial is a rejected ownership check. Helpers return it instead of writing
// the response themselves, because the response helpers return nil after
// writing and would be indistinguishable from "allowed".
type denial struct {
	status  int
	message string
}

func (d *denial) send(c echo.Context) error {
	return response.Error(c, d.status, d.message, nil)
}

var outOfScope = &denial{http.StatusForbidden, "access denied: tenant outside your scope"}

// checkAdminTarget requires the tenant in the admin's scope and the tenant user to belong to that tenant.
func checkAdminTarget(c echo.Context, repo repository.TenantUserRepository, rawTenant, rawTenantUser string) *denial {
	tenantID, err := uuid.Parse(rawTenant)
	if err != nil {
		return &denial{http.StatusBadRequest, "invalid tenant id"}
	}
	tenantUserID, err := uuid.Parse(rawTenantUser)
	if err != nil {
		return &denial{http.StatusBadRequest, "invalid tenant user id"}
	}
	if !adminaccess.From(c).CanAccessTenant(tenantID) {
		return outOfScope
	}
	tu, err := repo.FindByID(c.Request().Context(), tenantUserID)
	if err != nil && !errors.Is(err, repository.ErrTenantUserNotFound) {
		return &denial{http.StatusInternalServerError, "load tenant user failed"}
	}
	if err != nil || tu.TenantID != tenantID {
		return &denial{http.StatusNotFound, "tenant user not found"}
	}
	return nil
}

func checkOwnTenant(caller *security.CallerClaims, raw any) *denial {
	s, _ := raw.(string)
	tenantID, err := uuid.Parse(s)
	if err != nil || tenantID != caller.TenantID {
		return &denial{http.StatusForbidden, "access denied: token is not valid for this tenant"}
	}
	return nil
}

// checkOwnTenantUser requires tuID to be the caller's membership and confirms it in the database.
func checkOwnTenantUser(ctx context.Context, repo repository.TenantUserRepository, caller *security.CallerClaims, tuID uuid.UUID) *denial {
	if tuID != caller.TenantUserID {
		return &denial{http.StatusForbidden, "access denied: you do not own this tenant account"}
	}
	tu, err := repo.FindByID(ctx, tuID)
	if err != nil {
		return &denial{http.StatusNotFound, "tenant user not found"}
	}
	if tu.UserID != uint64(caller.UserID) || tu.TenantID != caller.TenantID {
		return &denial{http.StatusForbidden, "access denied: you do not own this tenant account"}
	}
	return nil
}

// ValidateAgreementViewer limits who may read a current agreement:
//   - R1 (/:tenantId/:f0Id/:f1Id): only the two parties, the F0 and that F1.
//   - R2 (/:tenantId/:f1Id):       the F1 that set it and the F1's own F0.
//
// F2s and unrelated users are refused ("giấu tuyến trên"). Admins need the tenant in their scope.
func ValidateAgreementViewer(repo repository.TenantUserRepository) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			caller := authenticatedCaller(c)
			if caller == nil {
				return response.Unauthorized(c, "Authentication required")
			}
			if caller.IsAdmin {
				tenantID, err := uuid.Parse(c.Param("tenantId"))
				if err != nil {
					return response.BadRequest(c, "invalid tenantId")
				}
				if !adminaccess.From(c).CanAccessTenant(tenantID) {
					return outOfScope.send(c)
				}
				return next(c)
			}

			denied := &denial{http.StatusForbidden, "access denied: not a party to this agreement"}
			tenantID, err := uuid.Parse(c.Param("tenantId"))
			if err != nil || tenantID != caller.TenantID {
				return denied.send(c)
			}
			f1ID, err := uuid.Parse(c.Param("f1Id"))
			if err != nil {
				return response.BadRequest(c, "invalid f1Id")
			}
			f1, err := repo.FindByID(c.Request().Context(), f1ID)
			if err != nil || f1.TenantID != tenantID || f1.Role != entity.RoleF1 || f1.ParentTenantUserID == nil {
				return denied.send(c)
			}
			isF1 := caller.TenantUserID == f1.ID
			isUplineF0 := caller.TenantUserID == *f1.ParentTenantUserID

			if rawF0 := c.Param("f0Id"); rawF0 != "" {
				f0ID, err := uuid.Parse(rawF0)
				if err != nil {
					return response.BadRequest(c, "invalid f0Id")
				}
				if *f1.ParentTenantUserID != f0ID {
					return denied.send(c)
				}
			}

			if !isF1 && !isUplineF0 {
				return denied.send(c)
			}
			if d := checkOwnTenantUser(c.Request().Context(), repo, caller, caller.TenantUserID); d != nil {
				return d.send(c)
			}
			return next(c)
		}
	}
}
