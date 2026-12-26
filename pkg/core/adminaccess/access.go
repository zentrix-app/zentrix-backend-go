// Package adminaccess loads an admin's live role and tenant scope and records admin actions.
package adminaccess

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

const (
	RoleSuperAdmin = "SUPER_ADMIN"
	RoleOperator   = "OPERATOR"
	// RoleTenant is a broker's own account: read-only, limited to its tenants, refused on every route not in tenantRoutes.
	RoleTenant   = "TENANT"
	statusActive = "ACTIVE"
	localsAccess = "admin_access"
)

// ErrInactive means the admin no longer exists or was disabled after the token was issued.
var ErrInactive = errors.New("admin is not active")

// Access is what an admin may do right now, read from the database rather than the token.
type Access struct {
	AdminID    uuid.UUID
	Role       string
	AllTenants bool
	TenantIDs  []uuid.UUID
	// SessionsRevokedAt is nil until a credential reset, password change or disable.
	SessionsRevokedAt *time.Time
}

func (a *Access) IsSuperAdmin() bool { return a != nil && a.Role == RoleSuperAdmin }

func (a *Access) IsTenant() bool { return a != nil && a.Role == RoleTenant }

// SeesAllTenants is true for super admins and operators granted every tenant.
func (a *Access) SeesAllTenants() bool {
	return a != nil && !a.IsTenant() && (a.IsSuperAdmin() || a.AllTenants)
}

func (a *Access) CanAccessTenant(id uuid.UUID) bool {
	return a != nil && (a.SeesAllTenants() || slices.Contains(a.TenantIDs, id))
}

// TokenRevoked reports whether a token issued at iat predates the admin's last session cut-off.
func (a *Access) TokenRevoked(iat time.Time) bool {
	return a == nil || TokenRevoked(iat, a.SessionsRevokedAt)
}

// TokenRevoked refuses a missing iat, and the whole cut-off second because iat has no finer precision.
func TokenRevoked(iat time.Time, revokedAt *time.Time) bool {
	return iat.IsZero() || (revokedAt != nil && iat.Unix() <= revokedAt.Unix())
}

// TenantFilter returns nil when every tenant is visible, otherwise a non-nil (maybe empty) allow list.
func (a *Access) TenantFilter() []uuid.UUID {
	if a.SeesAllTenants() {
		return nil
	}
	if a == nil || a.TenantIDs == nil {
		return []uuid.UUID{}
	}
	return a.TenantIDs
}

// Load reads the admin's current role, status, scope and session cut-off; callers must also check TokenRevoked.
func Load(ctx context.Context, db database.DBTX, adminID uuid.UUID) (*Access, error) {
	a := &Access{AdminID: adminID}
	var status string
	err := db.QueryRow(ctx, `
		SELECT a.role, a.status, a.all_tenants, a.sessions_revoked_at,
		       COALESCE(array_agg(s.tenant_id) FILTER (WHERE s.tenant_id IS NOT NULL), '{}')
		FROM admins a LEFT JOIN admin_tenant_scopes s ON s.admin_id = a.id
		WHERE a.id = $1 GROUP BY a.id`, adminID).Scan(&a.Role, &status, &a.AllTenants, &a.SessionsRevokedAt, &a.TenantIDs)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInactive
	}
	if err != nil {
		return nil, fmt.Errorf("load admin access: %w", err)
	}
	if status != statusActive {
		return nil, ErrInactive
	}
	return a, nil
}

// Middleware attaches Access for admin callers and passes other callers through; mount it after RequireAuth.
func Middleware(db database.DBTX) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			caller, _ := c.Get(middleware.LocalsCaller).(*security.CallerClaims)
			if caller == nil {
				return response.Unauthorized(c, "Authentication required")
			}
			if !caller.IsAdmin {
				return next(c)
			}
			id, err := uuid.Parse(caller.AdminID)
			if err != nil {
				return response.Unauthorized(c, "Invalid token")
			}
			access, err := Load(c.Request().Context(), db, id)
			if errors.Is(err, ErrInactive) {
				return response.Unauthorized(c, "admin is not active")
			}
			if err != nil {
				return response.InternalError(c, "load admin access failed", err)
			}
			if access.TokenRevoked(caller.IssuedAt) {
				return response.Unauthorized(c, "session was revoked, log in again")
			}
			if !access.MayCall(c.Request().Method, c.Path()) {
				return response.Forbidden(c, "this account may not use this feature")
			}
			Set(c, access)
			return next(c)
		}
	}
}

// Set stores Access on the request; exported for handler tests.
func Set(c echo.Context, a *Access) { c.Set(localsAccess, a) }

// From returns the caller's Access, or nil when the caller is not a loaded admin.
func From(c echo.Context) *Access {
	a, _ := c.Get(localsAccess).(*Access)
	return a
}

// RequireSuperAdmin rejects everyone except an active SUPER_ADMIN; it fails closed without Middleware.
func RequireSuperAdmin() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if !From(c).IsSuperAdmin() {
				return response.Forbidden(c, "super admin access required")
			}
			return next(c)
		}
	}
}
