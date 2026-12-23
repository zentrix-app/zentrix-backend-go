package http

import (
	"context"
	"mime"
	"net/http"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	coremw "github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

const localsAdminGuard = "wallet_admin_guard"

// AdminGuard checks what an admin may do and records what they did.
type AdminGuard struct {
	Access echo.MiddlewareFunc // useraccess.Callers: admins and members
	Tx     repository.TransactionManager
	Audit  service.AuditFunc
}

func (g AdminGuard) attach(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		c.Set(localsAdminGuard, g)
		return next(c)
	}
}

// requireJSON refuses what an HTML form can post from another site; a JSON content type needs a CORS preflight.
func requireJSON(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		mediaType, _, err := mime.ParseMediaType(c.Request().Header.Get(echo.HeaderContentType))
		if err != nil || mediaType != echo.MIMEApplicationJSON {
			return response.Error(c, http.StatusUnsupportedMediaType, "Content-Type must be application/json", nil)
		}
		return next(c)
	}
}

// denyOutOfScope writes 401/403 and returns true when an admin may not touch the tenant; other callers pass.
func denyOutOfScope(c echo.Context, tenantID uuid.UUID) (denied bool, err error) {
	caller, _ := c.Get(coremw.LocalsCaller).(*security.CallerClaims)
	if caller == nil {
		return true, response.Unauthorized(c, "Authentication required")
	}
	if caller.IsAdmin && !adminaccess.From(c).CanAccessTenant(tenantID) {
		return true, response.Forbidden(c, "access denied: tenant outside your scope")
	}
	return false, nil
}

// withAudit runs fn; for an admin caller, fn and its audit entry commit in one transaction.
func withAudit(c echo.Context, fn func(ctx context.Context) (adminaccess.Entry, error)) error {
	ctx := c.Request().Context()
	caller, _ := c.Get(coremw.LocalsCaller).(*security.CallerClaims)
	if caller == nil || !caller.IsAdmin {
		_, err := fn(ctx)
		return err
	}
	guard, ok := c.Get(localsAdminGuard).(AdminGuard)
	adminID, hasID := reviewerID(c)
	if !ok || !hasID || guard.Tx == nil || guard.Audit == nil {
		return service.ErrAuditUnavailable
	}
	return guard.Tx.WithinTransaction(ctx, func(txCtx context.Context) error {
		entry, err := fn(txCtx)
		if err != nil {
			return err
		}
		entry.AdminID = adminID
		return guard.Audit(txCtx, entry)
	})
}
