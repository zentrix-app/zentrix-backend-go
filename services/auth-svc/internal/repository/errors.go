package repository

import "errors"

var (
	ErrUserNotFound       = errors.New("user not found")
	ErrAdminNotFound      = errors.New("admin not found")
	ErrTenantNotFound     = errors.New("tenant not found")
	ErrTenantUserNotFound = errors.New("tenant user not found")
	// ErrTenantChanged means the tenant's status or SSO settings changed during a login or refresh.
	ErrTenantChanged = errors.New("tenant changed")
	// ErrDuplicate is returned when a concurrent first login created the same row.
	ErrDuplicate = errors.New("duplicate record")
)
