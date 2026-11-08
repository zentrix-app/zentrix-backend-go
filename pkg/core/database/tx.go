package database

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Transactor abstracts beginning a transaction. Implemented natively by *pgxpool.Pool.
type Transactor interface {
	BeginTx(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error)
}

// RunInTx executes fn inside a database transaction with default options.
// Automatically rolls back if an error or panic occurs, and commits on success.
func RunInTx(ctx context.Context, db Transactor, fn func(tx pgx.Tx) error) error {
	return RunInTxOptions(ctx, db, pgx.TxOptions{}, fn)
}

// RunInTxOptions executes fn inside a database transaction with specified options.
// It guarantees rollback on error/panic and ensures commit is verified.
func RunInTxOptions(ctx context.Context, db Transactor, opts pgx.TxOptions, fn func(tx pgx.Tx) error) (err error) {
	if db == nil {
		return errors.New("database: nil transactor")
	}

	tx, err := db.BeginTx(ctx, opts)
	if err != nil {
		return fmt.Errorf("database: begin tx: %w", err)
	}

	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback(ctx)
			panic(p) // re-throw panic after rollback
		} else if err != nil {
			_ = tx.Rollback(ctx)
		}
	}()

	if err = fn(tx); err != nil {
		return err
	}

	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("database: commit tx: %w", err)
	}

	return nil
}

// WithinTransaction executes fn inside a database transaction with context propagation.
// If an active transaction already exists in ctx (nested invocation), fn is executed within that existing transaction.
// Otherwise, it starts a new transaction via RunInTx and passes a child context containing that transaction to fn.
func WithinTransaction(ctx context.Context, db Transactor, fn func(txCtx context.Context) error) error {
	return WithinTransactionOptions(ctx, db, pgx.TxOptions{}, fn)
}

// WithinTransactionOptions executes fn inside a transaction with the specified options and context propagation.
func WithinTransactionOptions(ctx context.Context, db Transactor, opts pgx.TxOptions, fn func(txCtx context.Context) error) error {
	if tx := TxFromContext(ctx); tx != nil {
		return fn(ctx)
	}
	return RunInTxOptions(ctx, db, opts, func(tx pgx.Tx) error {
		txCtx := ContextWithTx(ctx, tx)
		return fn(txCtx)
	})
}

type txContextKey struct{}

// ContextWithTx returns a new context carrying the given DBTX.
func ContextWithTx(ctx context.Context, tx DBTX) context.Context {
	return context.WithValue(ctx, txContextKey{}, tx)
}

// TxFromContext returns the DBTX stored in ctx, or nil if none exists.
func TxFromContext(ctx context.Context) DBTX {
	if ctx == nil {
		return nil
	}
	tx, _ := ctx.Value(txContextKey{}).(DBTX)
	return tx
}

// ResolveExecutor determines the DBTX to use: explicitTx if non-nil,
// or TxFromContext(ctx) if present, or fallback.
func ResolveExecutor(ctx context.Context, fallback DBTX, explicitTx DBTX) DBTX {
	if explicitTx != nil {
		return explicitTx
	}
	if ctxTx := TxFromContext(ctx); ctxTx != nil {
		return ctxTx
	}
	return fallback
}
