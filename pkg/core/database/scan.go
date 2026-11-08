package database

import (
	"github.com/jackc/pgx/v5"
)

// CollectRows iterates through rows, scans each row using fn, and collects results into a slice.
// It automatically closes rows upon completion and verifies rows.Err().
func CollectRows[T any](rows pgx.Rows, fn pgx.RowToFunc[T]) ([]T, error) {
	return pgx.CollectRows(rows, fn)
}

// CollectOneRow scans the first row using fn and returns the result.
// It automatically closes rows. If no rows are found, returns an error where IsNotFound(err) is true.
func CollectOneRow[T any](rows pgx.Rows, fn pgx.RowToFunc[T]) (T, error) {
	return pgx.CollectOneRow(rows, fn)
}

// RowToStructByName scans row into a struct of type T matching fields by column name (case-insensitive or `db` tag).
func RowToStructByName[T any](row pgx.CollectableRow) (T, error) {
	return pgx.RowToStructByName[T](row)
}

// RowToAddrOfStructByName scans row into a pointer to struct of type *T matching fields by column name.
func RowToAddrOfStructByName[T any](row pgx.CollectableRow) (*T, error) {
	return pgx.RowToAddrOfStructByName[T](row)
}

// RowTo scans a single primitive or scalar value of type T (e.g. string, int64, uuid.UUID, decimal.Decimal).
func RowTo[T any](row pgx.CollectableRow) (T, error) {
	return pgx.RowTo[T](row)
}

