// Package useraccess checks on every request that a user token still belongs to an active member.
package useraccess

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

const statusActive = "ACTIVE"

var (
	// ErrNoMembership means no membership matches the token's user, tenant and tenant_user_id.
	ErrNoMembership = errors.New("no such membership")
	// ErrSuspended means the user, the membership or the tenant is not ACTIVE.
	ErrSuspended = errors.New("account is not active")
	// ErrRevoked means the token was issued before the tenant's sessions were revoked.
	ErrRevoked = errors.New("session was revoked")
)

// Check reads the member's live state; it does not look at the referral link, so an unlinked member passes.
func Check(ctx context.Context, db database.DBTX, caller *security.CallerClaims) error {
	var member, user, tenant string
	var revokedAt *time.Time
	err := db.QueryRow(ctx, `
		SELECT tu.status, u.status, t.status, t.sessions_revoked_at
		FROM tenant_users tu JOIN users u ON u.id = tu.user_id JOIN tenants t ON t.id = tu.tenant_id
		WHERE tu.id = $1 AND tu.tenant_id = $2 AND tu.user_id = $3`,
		caller.TenantUserID, caller.TenantID, int64(caller.UserID)).Scan(&member, &user, &tenant, &revokedAt)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrNoMembership
	case err != nil:
		return fmt.Errorf("load member access: %w", err)
	case member != statusActive || user != statusActive || tenant != statusActive:
		return ErrSuspended
	case adminaccess.TokenRevoked(caller.IssuedAt, revokedAt):
		return ErrRevoked
	}
	return nil
}

// Middleware refuses user tokens that Check refuses and passes admin tokens through; mount it after RequireAuth.
// 401 means log in again, 403 means the account, membership or tenant is suspended.
func Middleware(db database.DBTX) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			caller, _ := c.Get(middleware.LocalsCaller).(*security.CallerClaims)
			if caller == nil {
				return response.Unauthorized(c, "Authentication required")
			}
			if caller.IsAdmin {
				return next(c)
			}
			err := Check(c.Request().Context(), db, caller)
			switch {
			case err == nil:
				return next(c)
			case errors.Is(err, ErrNoMembership):
				return response.Unauthorized(c, "Invalid token")
			case errors.Is(err, ErrRevoked):
				return response.Unauthorized(c, "session was revoked, log in again")
			case errors.Is(err, ErrSuspended):
				return response.Forbidden(c, "Account is locked")
			}
			return response.InternalError(c, "load member access failed", err)
		}
	}
}

// Callers checks admins with adminaccess.Middleware and users with Middleware, for routes open to both.
func Callers(db database.DBTX) echo.MiddlewareFunc {
	admins, users := adminaccess.Middleware(db), Middleware(db)
	return func(next echo.HandlerFunc) echo.HandlerFunc { return admins(users(next)) }
}
