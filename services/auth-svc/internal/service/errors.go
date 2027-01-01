package service

import (
	"errors"
	"fmt"
	"time"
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
	ErrPasswordLoginOff      = errors.New("Password sign-in is off: request an emailed code")
	ErrEmailLoginOff         = errors.New("Sign-in by emailed code is not enabled")
	ErrLoginCodeWrong        = errors.New("The code is wrong")
	ErrLoginCodeEnded        = errors.New("The code expired, was used, or was mistyped too often: request a new one")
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
	ErrSSORedirectShared     = errors.New("Broker sign-in is disabled: another active broker uses the same callback address")
)

// ThrottledError refuses an attempt after too many failures; it looks the same for unknown accounts.
type ThrottledError struct{ RetryAfter time.Duration }

// Seconds is the Retry-After value, rounded up.
func (e *ThrottledError) Seconds() int { return max(1, int((e.RetryAfter+time.Second-1)/time.Second)) }

func (e *ThrottledError) Error() string {
	return fmt.Sprintf("Too many failed attempts, try again in %d minute(s)", (e.Seconds()+59)/60)
}
