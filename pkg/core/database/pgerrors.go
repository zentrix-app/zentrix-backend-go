package database

import (
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Standard PostgreSQL Error Codes (SQLSTATE 5-character string).
const (
	CodeUniqueViolation      = "23505"
	CodeForeignKeyViolation  = "23503"
	CodeNotNullViolation     = "23502"
	CodeCheckViolation       = "23514"
	CodeDeadlockDetected     = "40P01"
	CodeSerializationFailure = "40001"
	CodeConnectionFailure    = "08006"
	CodeLockNotAvailable     = "55P03"
)

// IsNotFound reports whether err represents a row not found error.
func IsNotFound(err error) bool {
	return errors.Is(err, pgx.ErrNoRows)
}

// IsUniqueViolation reports whether err is a PostgreSQL unique constraint violation (code 23505).
func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == CodeUniqueViolation
}

// IsForeignKeyViolation reports whether err is a PostgreSQL foreign key constraint violation (code 23503).
func IsForeignKeyViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == CodeForeignKeyViolation
}

// IsNotNullViolation reports whether err is a PostgreSQL NOT NULL violation (code 23502).
func IsNotNullViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == CodeNotNullViolation
}

// IsCheckViolation reports whether err is a PostgreSQL CHECK constraint violation (code 23514).
func IsCheckViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == CodeCheckViolation
}

// IsDeadlock reports whether err is a PostgreSQL deadlock detected error (code 40P01).
func IsDeadlock(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == CodeDeadlockDetected
}

// IsSerializationFailure reports whether err is a PostgreSQL serialization failure (code 40001).
// High-concurrency financial operations should retry when this occurs.
func IsSerializationFailure(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == CodeSerializationFailure
}

// IsRetryable reports whether err is a transient transaction failure (serialization failure or deadlock)
// that can be safely retried.
func IsRetryable(err error) bool {
	return IsSerializationFailure(err) || IsDeadlock(err)
}

// AsPgError extracts *pgconn.PgError from err if present.
func AsPgError(err error) (*pgconn.PgError, bool) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr, true
	}
	return nil, false
}

// PgErrorCode returns the 5-character SQLSTATE code if err is a PgError, or an empty string.
func PgErrorCode(err error) string {
	if pgErr, ok := AsPgError(err); ok {
		return pgErr.Code
	}
	return ""
}
