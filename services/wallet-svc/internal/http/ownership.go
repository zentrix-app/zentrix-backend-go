package http

import (
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	coremw "github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

// denyForeignBody writes 401/403 and returns true when a non-admin's bound body IDs are not their own.
func denyForeignBody(c echo.Context, tenantID, tenantUserID uuid.UUID) (denied bool, err error) {
	caller, _ := c.Get(coremw.LocalsCaller).(*security.CallerClaims)
	switch {
	case caller == nil:
		return true, response.Unauthorized(c, "Authentication required")
	case caller.IsAdmin:
		return false, nil
	case tenantID != caller.TenantID:
		return true, response.Forbidden(c, "access denied: token is not valid for this tenant")
	case tenantUserID != caller.TenantUserID:
		return true, response.Forbidden(c, "access denied: you do not own this tenant account")
	}
	return false, nil
}
