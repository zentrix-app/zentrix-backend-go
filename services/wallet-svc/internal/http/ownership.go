package http

import (
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	coremw "github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

// denyForeignBody writes 401/403 and returns true when the bound body IDs are not the caller's own or in an admin's scope.
func denyForeignBody(c echo.Context, tenantID, tenantUserID uuid.UUID) (denied bool, err error) {
	caller, _ := c.Get(coremw.LocalsCaller).(*security.CallerClaims)
	switch {
	case caller == nil:
		return true, response.Unauthorized(c, "Authentication required")
	case caller.IsAdmin:
		return denyOutOfScope(c, tenantID)
	case tenantID != caller.TenantID:
		return true, response.Forbidden(c, "access denied: token is not valid for this tenant")
	case tenantUserID != caller.TenantUserID:
		return true, response.Forbidden(c, "access denied: you do not own this tenant account")
	}
	return false, nil
}

// memberIDs is the membership a member's token was issued for; admins have none.
func memberIDs(c echo.Context) (tenantID, tenantUserID uuid.UUID, ok bool) {
	caller, _ := c.Get(coremw.LocalsCaller).(*security.CallerClaims)
	if caller == nil || caller.IsAdmin || caller.TenantID == uuid.Nil || caller.TenantUserID == uuid.Nil {
		return uuid.Nil, uuid.Nil, false
	}
	return caller.TenantID, caller.TenantUserID, true
}

func isAdminCaller(c echo.Context) bool {
	caller, _ := c.Get(coremw.LocalsCaller).(*security.CallerClaims)
	return caller != nil && caller.IsAdmin
}
