package service

import (
	"errors"
)

const (
	// SuccessMessage is returned on successful operations.
	SuccessMessage = "Success"
)

// Sentinel domain errors for auth-svc.
var (
	ErrBadRequest            = errors.New("Bad request")
	ErrUnauthorized          = errors.New("Unauthorized")
	ErrInvalidCredentials    = errors.New("Invalid credentials")
	ErrLegacyLoginDisabled   = errors.New("Password login is disabled: admins use /auth/admin/login, users use broker SSO")
	ErrUserNotFound          = errors.New("User not found")
	ErrUserNotActivated      = errors.New("User is not activated")
	ErrAccountLocked         = errors.New("Account is locked")
	ErrDBError               = errors.New("Database cannot execute")
	ErrInternal              = errors.New("Internal server error")
	ErrSSOTenantNotFound     = errors.New("Broker not found or SSO not enabled")
	ErrSSORedirectNotAllowed = errors.New("redirect_uri is not allowed")
	ErrSSOFailed             = errors.New("SSO login failed, please try again")
	ErrSSOEmailRequired      = errors.New("Broker did not provide an email address")
	ErrSSOEmailNotVerified   = errors.New("Email is not verified by the broker")
	ErrSSOConflict           = errors.New("Account is already linked to another broker identity")
	ErrSSOProviderError      = errors.New("Broker SSO is unavailable")
)
