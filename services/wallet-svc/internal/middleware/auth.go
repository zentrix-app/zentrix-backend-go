package middleware

import (
	"encoding/json"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

// AuthMiddleware validates the JWT bearer token against JWTManager and sets identity to context.
func AuthMiddleware(jwtManager *security.JWTManager) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if jwtManager == nil {
			return c.Next()
		}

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

// RequireAdmin ensures the authenticated caller is an admin operator.
func RequireAdmin() fiber.Handler {
	return func(c *fiber.Ctx) error {
		caller, ok := c.Locals("caller").(*security.CallerClaims)
		if !ok || caller == nil {
			if c.Get("Authorization") != "" {
				return response.Unauthorized(c, "Authentication required")
			}
			return c.Next()
		}
		if !caller.IsAdmin {
			return response.Forbidden(c, "admin access required")
		}
		return c.Next()
	}
}

// ValidateTenantUserParam verifies that the caller owns the tenant user identified by route param.
// If caller is an admin, the check is bypassed.
func ValidateTenantUserParam(repo repository.TenantUserRepository, paramName string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		caller, ok := c.Locals("caller").(*security.CallerClaims)
		if !ok || caller == nil {
			return c.Next()
		}
		if caller.IsAdmin {
			return c.Next()
		}

		rawID := c.Params(paramName)
		if rawID == "" {
			return response.BadRequest(c, "missing "+paramName)
		}

		tuID, err := uuid.Parse(rawID)
		if err != nil {
			return response.BadRequest(c, "invalid "+paramName)
		}

		tu, err := repo.FindByID(c.UserContext(), tuID)
		if err != nil {
			return response.NotFound(c, "tenant user not found")
		}

		if tu.UserID != uint64(caller.UserID) {
			return response.Forbidden(c, "access denied: you do not own this tenant account")
		}

		return c.Next()
	}
}

// ValidateTenantUserBody verifies that the caller owns the tenant user identified in the JSON body.
// If caller is an admin, the check is bypassed.
func ValidateTenantUserBody(repo repository.TenantUserRepository, fieldName string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		caller, ok := c.Locals("caller").(*security.CallerClaims)
		if !ok || caller == nil {
			return c.Next()
		}
		if caller.IsAdmin {
			return c.Next()
		}

		var payload map[string]any
		if err := json.Unmarshal(c.Body(), &payload); err != nil {
			return response.BadRequest(c, "invalid request body")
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

		tu, err := repo.FindByID(c.UserContext(), tuID)
		if err != nil {
			return response.NotFound(c, "tenant user not found")
		}

		if tu.UserID != uint64(caller.UserID) {
			return response.Forbidden(c, "access denied: you do not own this tenant account")
		}

		return c.Next()
	}
}

// ValidateRegisterTrader ensures a regular user cannot register a trader account for a different UserID.
func ValidateRegisterTrader() fiber.Handler {
	return func(c *fiber.Ctx) error {
		caller, ok := c.Locals("caller").(*security.CallerClaims)
		if !ok || caller == nil {
			return c.Next()
		}
		if caller.IsAdmin {
			return c.Next()
		}

		var payload struct {
			UserID uint64 `json:"user_id"`
		}
		if err := json.Unmarshal(c.Body(), &payload); err != nil {
			return response.BadRequest(c, "invalid request body")
		}

		if payload.UserID != 0 && payload.UserID != uint64(caller.UserID) {
			return response.Forbidden(c, "cannot register trading account for another user")
		}

		return c.Next()
	}
}
