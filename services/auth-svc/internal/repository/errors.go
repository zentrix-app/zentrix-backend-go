package repository

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrUserNotFound       = errors.New("user not found")
	ErrAdminNotFound      = errors.New("admin not found")
	ErrTenantNotFound     = errors.New("tenant not found")
	ErrTenantUserNotFound = errors.New("tenant user not found")
	ErrDuplicate          = errors.New("duplicate record")
)

// IsUniqueViolation tests whether an error is a PostgreSQL 23505 unique constraint violation.
func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr != nil && pgErr.Code == "23505"
}

func isUniqueViolation(err error) bool {
	return IsUniqueViolation(err)
}
