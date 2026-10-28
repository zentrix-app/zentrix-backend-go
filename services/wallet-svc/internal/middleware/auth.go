package middleware

import (
	"context"
	"encoding/json"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

// User access tokens are scoped to one tenant membership (tenant_id +
// tenant_user_id claims, see security.UserTokenClaims). The ownership checks
// below require every tenant / tenant user named in a request to be the
// caller's own, then confirm it against the database. Admins bypass them.
//
// Every check fails closed: a request without an authenticated caller is
// rejected, never passed through.

// AuthMiddleware validates the JWT bearer token against JWTManager and sets identity to context.
func AuthMiddleware(jwtManager *security.JWTManager) fiber.Handler {
	return func(c *fiber.Ctx) error {
		authHeader := c.Get("Authorization")
		if authHeader == "" {
			return response.Unauthorized(c, "Authorization header required")
		}

		caller, err := jwtManager.ExtractCaller(authHeader)
		if err != nil {
			return response.Unauthorized(c, "Invalid token: "+err.Error())
		}

		c.Locals("caller", caller)
		c.Locals("is_admin", caller.IsAdmin)
		c.Locals("user_id", caller.UserID)

		ctx := middleware.WithCaller(c.UserContext(), caller)
		if !caller.IsAdmin && caller.UserID != 0 {
			ctx = middleware.WithUserID(ctx, caller.UserID)
		}
		c.SetUserContext(ctx)

		return c.Next()
	}
}

// authenticatedCaller returns the caller set by AuthMiddleware, or nil.
func authenticatedCaller(c *fiber.Ctx) *security.CallerClaims {
	caller, _ := c.Locals("caller").(*security.CallerClaims)
	return caller
}

// RequireAdmin ensures the authenticated caller is an admin operator.
func RequireAdmin() fiber.Handler {
	return func(c *fiber.Ctx) error {
		caller := authenticatedCaller(c)
		if caller == nil {
			return response.Unauthorized(c, "Authentication required")
		}
		if !caller.IsAdmin {
			return response.Forbidden(c, "admin access required")
		}
		return c.Next()
	}
}

// ValidateTenantUserParam verifies that the caller owns the tenant user identified by route param
// (and the :tenantId param, when the route has one).
func ValidateTenantUserParam(repo repository.TenantUserRepository, paramName string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		caller := authenticatedCaller(c)
		if caller == nil {
			return response.Unauthorized(c, "Authentication required")
		}
		if caller.IsAdmin {
			return c.Next()
		}

		if rawTenant := c.Params("tenantId"); rawTenant != "" {
			if tenantID, err := uuid.Parse(rawTenant); err != nil || tenantID != caller.TenantID {
				return response.Forbidden(c, "access denied: token is not valid for this tenant")
			}
		}

		rawID := c.Params(paramName)
		if rawID == "" {
			return response.BadRequest(c, "missing "+paramName)
		}
		tuID, err := uuid.Parse(rawID)
		if err != nil {
			return response.BadRequest(c, "invalid "+paramName)
		}

		if d := checkOwnTenantUser(c.UserContext(), repo, caller, tuID); d != nil {
			return d.send(c)
		}
		return c.Next()
	}
}

// ValidateTenantUserBody verifies that the caller owns the tenant user identified in the JSON body
// (and the "tenant_id" field, when present).
func ValidateTenantUserBody(repo repository.TenantUserRepository, fieldName string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		caller := authenticatedCaller(c)
		if caller == nil {
			return response.Unauthorized(c, "Authentication required")
		}
		if caller.IsAdmin {
			return c.Next()
		}

		var payload map[string]any
		if err := json.Unmarshal(c.Body(), &payload); err != nil {
			return response.BadRequest(c, "invalid request body")
		}

		if raw, exists := payload["tenant_id"]; exists {
			if d := checkOwnTenant(caller, raw); d != nil {
				return d.send(c)
			}
		}

		raw, exists := payload[fieldName]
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

		if d := checkOwnTenantUser(c.UserContext(), repo, caller, tuID); d != nil {
			return d.send(c)
		}
		return c.Next()
	}
}

// ValidateRegisterTrader lets a regular user register only their own membership:
// tenant_id, user_id and external_uuid must all match the membership in the token.
// Admins may register any trader (e.g. before the trader's first login).
func ValidateRegisterTrader(repo repository.TenantUserRepository) fiber.Handler {
	return func(c *fiber.Ctx) error {
		caller := authenticatedCaller(c)
		if caller == nil {
			return response.Unauthorized(c, "Authentication required")
		}
		if caller.IsAdmin {
			return c.Next()
		}

		var payload struct {
			TenantID     any    `json:"tenant_id"`
			UserID       uint64 `json:"user_id"`
			ExternalUUID string `json:"external_uuid"`
		}
		if err := json.Unmarshal(c.Body(), &payload); err != nil {
			return response.BadRequest(c, "invalid request body")
		}

		if d := checkOwnTenant(caller, payload.TenantID); d != nil {
			return d.send(c)
		}
		if payload.UserID != uint64(caller.UserID) {
			return response.Forbidden(c, "cannot register trading account for another user")
		}

		// The broker identity (external_uuid) comes from the verified SSO login,
		// so it must be the one already stored for the caller's membership.
		tu, err := repo.FindByID(c.UserContext(), caller.TenantUserID)
		if err != nil {
			return response.Forbidden(c, "access denied: tenant membership not found")
		}
		if tu.UserID != uint64(caller.UserID) || tu.TenantID != caller.TenantID || tu.ExternalUserUUID != payload.ExternalUUID {
			return response.Forbidden(c, "cannot register another broker identity")
		}

		return c.Next()
	}
}

// denial is a rejected ownership check. Helpers return it instead of writing
// the response themselves, because the response helpers return nil after
// writing and would be indistinguishable from "allowed".
type denial struct {
	status  int
	message string
}

func (d *denial) send(c *fiber.Ctx) error {
	return response.Error(c, d.status, d.message, nil)
}

func checkOwnTenant(caller *security.CallerClaims, raw any) *denial {
	s, _ := raw.(string)
	tenantID, err := uuid.Parse(s)
	if err != nil || tenantID != caller.TenantID {
		return &denial{fiber.StatusForbidden, "access denied: token is not valid for this tenant"}
	}
	return nil
}

// checkOwnTenantUser requires tuID to be the caller's membership and confirms it in the database.
func checkOwnTenantUser(ctx context.Context, repo repository.TenantUserRepository, caller *security.CallerClaims, tuID uuid.UUID) *denial {
	if tuID != caller.TenantUserID {
		return &denial{fiber.StatusForbidden, "access denied: you do not own this tenant account"}
	}
	tu, err := repo.FindByID(ctx, tuID)
	if err != nil {
		return &denial{fiber.StatusNotFound, "tenant user not found"}
	}
	if tu.UserID != uint64(caller.UserID) || tu.TenantID != caller.TenantID {
		return &denial{fiber.StatusForbidden, "access denied: you do not own this tenant account"}
	}
	return nil
}

// ValidateAgreementViewer limits who may read a current agreement:
//   - R1 (/:tenantId/:f0Id/:f1Id): only the two parties, the F0 and that F1.
//   - R2 (/:tenantId/:f1Id):       the F1 that set it and the F1's own F0.
//
// F2s and unrelated users are refused ("giấu tuyến trên"). Admins bypass.
func ValidateAgreementViewer(repo repository.TenantUserRepository) fiber.Handler {
	return func(c *fiber.Ctx) error {
		caller := authenticatedCaller(c)
		if caller == nil {
			return response.Unauthorized(c, "Authentication required")
		}
		if caller.IsAdmin {
			return c.Next()
		}

		denied := &denial{fiber.StatusForbidden, "access denied: not a party to this agreement"}
		tenantID, err := uuid.Parse(c.Params("tenantId"))
		if err != nil || tenantID != caller.TenantID {
			return denied.send(c)
		}
		f1ID, err := uuid.Parse(c.Params("f1Id"))
		if err != nil {
			return response.BadRequest(c, "invalid f1Id")
		}
		f1, err := repo.FindByID(c.UserContext(), f1ID)
		if err != nil || f1.TenantID != tenantID || f1.Role != entity.RoleF1 || f1.ParentTenantUserID == nil {
			return denied.send(c)
		}
		isF1 := caller.TenantUserID == f1.ID
		isUplineF0 := caller.TenantUserID == *f1.ParentTenantUserID

		if rawF0 := c.Params("f0Id"); rawF0 != "" {
			// R1: the pair in the URL must be a real F0 -> F1 link.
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
		// Confirm the caller's own membership still matches the token.
		if d := checkOwnTenantUser(c.UserContext(), repo, caller, caller.TenantUserID); d != nil {
			return d.send(c)
		}
		return c.Next()
	}
}
