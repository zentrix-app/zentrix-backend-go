package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/netguard"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
)

// AdminErrorKind selects the HTTP status of an AdminError.
type AdminErrorKind int

const (
	KindInvalid AdminErrorKind = iota
	KindForbidden
	KindNotFound
	KindConflict
	KindRule
	KindUnavailable
)

// AdminError is a client-safe failure of an admin operation.
type AdminError struct {
	Kind    AdminErrorKind
	Message string
}

func (e *AdminError) Error() string { return e.Message }

func adminErr(kind AdminErrorKind, format string, args ...any) error {
	return &AdminError{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

var (
	errTenantMissing = &AdminError{Kind: KindNotFound, Message: "tenant not found"}
	errAdminMissing  = &AdminError{Kind: KindNotFound, Message: "admin not found"}
	errNothingToDo   = &AdminError{Kind: KindInvalid, Message: "no field to update"}
	errNotListed     = &AdminError{Kind: KindRule, Message: "this email is not in the server's admin list (ADMIN_LOGIN_EMAILS)"}
	errNoCipher      = &AdminError{Kind: KindUnavailable, Message: "DATA_ENCRYPTION_KEY is not configured, secrets cannot be stored"}
)

// AdminOps implements tenant onboarding and admin team management.
type AdminOps struct {
	auth         *authService
	pool         *pgxpool.Pool
	repo         *repository.AdminOpsRepository
	allowPrivate bool
	resolver     netguard.Resolver
}

// NewAdminOps shares auth's cipher, token store and login limiter; allowPrivateHosts is for local/development only.
func NewAdminOps(auth AuthService, pool *pgxpool.Pool, allowPrivateHosts bool) (*AdminOps, error) {
	a, ok := auth.(*authService)
	if !ok {
		return nil, errors.New("admin ops need the service built by NewAuthService")
	}
	return &AdminOps{
		auth:         a,
		pool:         pool,
		repo:         repository.NewAdminOpsRepository(pool),
		allowPrivate: allowPrivateHosts,
		resolver:     net.DefaultResolver,
	}, nil
}

func (s *AdminOps) record(ctx context.Context, e adminaccess.Entry) error {
	return adminaccess.Record(ctx, s.pool, e)
}

func (s *AdminOps) encrypt(plain, aad string) (string, error) {
	if s.auth.secretCipher == nil {
		return "", errNoCipher
	}
	return s.auth.secretCipher.EncryptWithAAD([]byte(plain), []byte(aad))
}

// fail keeps client-safe errors and logs everything else as a database failure.
func (s *AdminOps) fail(ctx context.Context, op string, err error) error {
	var ae *AdminError
	if err == nil || errors.As(err, &ae) {
		return err
	}
	switch {
	case errors.Is(err, repository.ErrAdminNotFound):
		return errAdminMissing
	case errors.Is(err, repository.ErrTenantNotFound):
		return errTenantMissing
	case errors.Is(err, ErrInvalidCredentials), errors.Is(err, ErrInternal):
		return err
	}
	s.auth.logger.WithContext(ctx).Error(op+" failed", logger.Error(err))
	return ErrDBError
}

// checkURL validates an admin-supplied URL the server will later fetch.
func (s *AdminOps) checkURL(ctx context.Context, field, raw string, maxLen int) error {
	if len(raw) > maxLen {
		return adminErr(KindInvalid, "%s must be at most %d characters", field, maxLen)
	}
	if hasControl(raw) {
		return adminErr(KindInvalid, "%s contains invalid characters", field)
	}
	if err := netguard.CheckPublicURL(ctx, s.resolver, raw, s.allowPrivate); err != nil {
		return adminErr(KindRule, "%s %s", field, err)
	}
	return nil
}

func hasControl(v string) bool { return strings.ContainsFunc(v, unicode.IsControl) }

// cleanText trims v and checks its length in characters.
func cleanText(field, v string, minLen, maxLen int) (string, error) {
	v = strings.TrimSpace(v)
	if n := utf8.RuneCountInString(v); n < minLen || n > maxLen {
		return "", adminErr(KindInvalid, "%s must be %d to %d characters", field, minLen, maxLen)
	}
	if hasControl(v) {
		return "", adminErr(KindInvalid, "%s contains invalid characters", field)
	}
	return v, nil
}

func tenantRef(id uuid.UUID) *uuid.UUID { return &id }
