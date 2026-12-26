package repository

import (
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
)

// rowScanner abstracts pgx.Row and pgx.Rows for single-row scanning functions.
type rowScanner interface {
	Scan(dest ...any) error
}

func scanUser(s rowScanner) (*entity.User, error) {
	var user entity.User
	if err := s.Scan(
		&user.ID,
		&user.Name,
		&user.Email,
		&user.EmailVerified,
		&user.Status,
		&user.LastLoginAt,
		&user.CreatedAt,
		&user.UpdatedAt,
	); err != nil {
		return nil, err
	}
	return &user, nil
}

func scanAdmin(s rowScanner) (*entity.Admin, error) {
	var admin entity.Admin
	if err := s.Scan(
		&admin.ID,
		&admin.Email,
		&admin.PasswordHash,
		&admin.TotpSecretEnc,
		&admin.Role,
		&admin.Status,
		&admin.LastLoginAt,
		&admin.CreatedAt,
		&admin.UpdatedAt,
		&admin.SessionsRevokedAt,
	); err != nil {
		return nil, err
	}
	return &admin, nil
}

func scanTenant(s rowScanner) (*entity.Tenant, error) {
	var tenant entity.Tenant
	if err := s.Scan(
		&tenant.ID,
		&tenant.Code,
		&tenant.Name,
		&tenant.Status,
		&tenant.SsoIssuer,
		&tenant.SsoClientID,
		&tenant.SsoClientSecretEnc,
		&tenant.CreatedAt,
		&tenant.UpdatedAt,
		&tenant.SessionsRevokedAt,
		&tenant.BillingEmail,
	); err != nil {
		return nil, err
	}
	return &tenant, nil
}

func scanTenantUser(s rowScanner) (*entity.TenantUser, error) {
	var tu entity.TenantUser
	if err := s.Scan(
		&tu.ID,
		&tu.TenantID,
		&tu.UserID,
		&tu.ExternalUserUUID,
		&tu.Role,
		&tu.TreePath,
		&tu.Status,
		&tu.CreatedAt,
		&tu.UpdatedAt,
		&tu.ContactEmail,
	); err != nil {
		return nil, err
	}
	return &tu, nil
}
