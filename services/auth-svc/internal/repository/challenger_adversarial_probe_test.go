package repository_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
)

// =============================================================================
// Challenger Adversarial Probe 1: Edge Cases in mockDBTX & Error Propagation
// =============================================================================

func TestAdversarial_Challenger_MockDBTX_EdgeCases(t *testing.T) {
	ctx := context.Background()

	t.Run("BeginTx Failure (Connection Pool Exhausted) Surfaces Unmasked Without Rollback Or Duplicate Translation", func(t *testing.T) {
		errPoolExhausted := errors.New("pgx: connection pool exhausted")
		dbtx := &mockDBTX{
			beginTxFn: func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
				return nil, errPoolExhausted
			},
		}

		tuRepo := repository.NewTenantUserRepository(dbtx)
		newUser := &entity.User{Email: "pool@zentrix.com"}
		membership := &entity.TenantUser{TenantID: uuid.New(), ExternalUserUUID: "pool-sub"}

		err := tuRepo.CreateMembership(ctx, newUser, membership)
		if err == nil {
			t.Fatal("expected error from BeginTx failure, got nil")
		}
		if !errors.Is(err, errPoolExhausted) {
			t.Fatalf("expected wrapped errPoolExhausted, got %v", err)
		}
		if errors.Is(err, repository.ErrDuplicate) {
			t.Fatal("BeginTx failure must not be translated to ErrDuplicate")
		}
		if dbtx.beginTxCalls.Load() != 1 {
			t.Fatalf("expected exactly 1 beginTx call, got %d", dbtx.beginTxCalls.Load())
		}
	})

	t.Run("mockTx Commit Failure with PG 23505 (Deferred Unique Constraint) Correctly Maps to ErrDuplicate", func(t *testing.T) {
		mockTxInstance := &mockTx{
			commitErr: newPg23505Error("Key (email)=(deferred@zentrix.com) already exists deferred"),
		}
		mockTxInstance.dbtx = &mockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &mockRow{
					scanFn: func(dest ...any) error {
						return nil
					},
				}
			},
		}

		dbtx := &mockDBTX{
			beginTxFn: func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
				return mockTxInstance, nil
			},
		}

		tuRepo := repository.NewTenantUserRepository(dbtx)
		newUser := &entity.User{Email: "deferred@zentrix.com"}
		membership := &entity.TenantUser{TenantID: uuid.New(), ExternalUserUUID: "deferred-sub"}

		err := tuRepo.CreateMembership(ctx, newUser, membership)
		if !errors.Is(err, repository.ErrDuplicate) {
			t.Fatalf("expected ErrDuplicate on deferred 23505 commit failure, got %v", err)
		}
		if mockTxInstance.commitCalls.Load() != 1 {
			t.Fatalf("expected exactly 1 commit attempt, got %d", mockTxInstance.commitCalls.Load())
		}
		if mockTxInstance.rollbackCalls.Load() != 1 {
			t.Fatalf("expected rollback on commit failure, got %d", mockTxInstance.rollbackCalls.Load())
		}
	})

	t.Run("Query Failure in WithinTransaction Rolls Back and Propagates Error Without Misclassification", func(t *testing.T) {
		queryErr := errors.New("deadlock detected while executing insert user")
		mockTxInstance := &mockTx{}
		mockTxInstance.dbtx = &mockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &mockRow{
					scanFn: func(dest ...any) error {
						return queryErr
					},
				}
			},
		}

		dbtx := &mockDBTX{
			beginTxFn: func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
				return mockTxInstance, nil
			},
		}

		tuRepo := repository.NewTenantUserRepository(dbtx)
		newUser := &entity.User{Email: "deadlock@zentrix.com"}
		membership := &entity.TenantUser{TenantID: uuid.New(), ExternalUserUUID: "deadlock-sub"}

		err := tuRepo.CreateMembership(ctx, newUser, membership)
		if !errors.Is(err, queryErr) {
			t.Fatalf("expected queryErr unmasked, got %v", err)
		}
		if mockTxInstance.rollbackCalls.Load() != 1 {
			t.Fatalf("expected rollback on query failure, got %d", mockTxInstance.rollbackCalls.Load())
		}
		if mockTxInstance.commitCalls.Load() != 0 {
			t.Fatalf("expected 0 commits, got %d", mockTxInstance.commitCalls.Load())
		}
	})

	t.Run("Second Query Failure (TenantUser insert) Still Rolls Back Safely", func(t *testing.T) {
		membershipErr := errors.New("foreign key constraint violation on tenant_id")
		var queryCount atomic.Int64
		mockTxInstance := &mockTx{}
		mockTxInstance.dbtx = &mockDBTX{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				c := queryCount.Add(1)
				if c == 1 {
					// First query (users) succeeds
					return &mockRow{
						scanFn: func(dest ...any) error {
							return nil
						},
					}
				}
				// Second query (tenant_users) fails
				return &mockRow{
					scanFn: func(dest ...any) error {
						return membershipErr
					},
				}
			},
		}

		dbtx := &mockDBTX{
			beginTxFn: func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
				return mockTxInstance, nil
			},
		}

		tuRepo := repository.NewTenantUserRepository(dbtx)
		newUser := &entity.User{Email: "fk_err@zentrix.com"}
		membership := &entity.TenantUser{TenantID: uuid.New(), ExternalUserUUID: "fk-sub"}

		err := tuRepo.CreateMembership(ctx, newUser, membership)
		if !errors.Is(err, membershipErr) {
			t.Fatalf("expected membershipErr, got %v", err)
		}
		if mockTxInstance.rollbackCalls.Load() != 1 {
			t.Fatalf("expected rollback on foreign key failure, got %d", mockTxInstance.rollbackCalls.Load())
		}
		if mockTxInstance.commitCalls.Load() != 0 {
			t.Fatalf("expected 0 commits, got %d", mockTxInstance.commitCalls.Load())
		}
	})

	t.Run("CreateMembership With Pre-Canceled Context Aborts Promptly", func(t *testing.T) {
		cancCtx, cancel := context.WithCancel(ctx)
		cancel() // Cancel before invocation

		dbtx := &mockDBTX{
			beginTxFn: func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return &mockTx{dbtx: &mockDBTX{}}, nil
			},
		}

		tuRepo := repository.NewTenantUserRepository(dbtx)
		newUser := &entity.User{Email: "canceled@zentrix.com"}
		membership := &entity.TenantUser{TenantID: uuid.New(), ExternalUserUUID: "canc-sub"}

		err := tuRepo.CreateMembership(cancCtx, newUser, membership)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})
}
