package repository_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
)

// customWrappedErr is a custom error type supporting Unwrap()
type customWrappedErr struct {
	msg string
	sub error
}

func (c *customWrappedErr) Error() string { return c.msg + ": " + c.sub.Error() }
func (c *customWrappedErr) Unwrap() error { return c.sub }

// customMultiErr is a custom error type supporting multi-Unwrap () []error
type customMultiErr struct {
	errs []error
}

func (m *customMultiErr) Error() string   { return "multi error" }
func (m *customMultiErr) Unwrap() []error { return m.errs }

// TestEmpiricalChallengerM5_2_IsUniqueViolation_ExtremeCases tests boundary and adversarial cases
func TestEmpiricalChallengerM5_2_IsUniqueViolation_ExtremeCases(t *testing.T) {
	// 1. Typed nil *pgconn.PgError in various wrapped forms
	var typedNil *pgconn.PgError = nil

	// Direct typed nil
	if repository.IsUniqueViolation(typedNil) {
		t.Fatalf("expected false for direct typed nil")
	}

	// Wrapped typed nil via fmt.Errorf
	wrappedTypedNil := fmt.Errorf("wrapped: %w", typedNil)
	if repository.IsUniqueViolation(wrappedTypedNil) {
		t.Fatalf("expected false for fmt.Errorf-wrapped typed nil")
	}

	// Custom wrapped typed nil
	customWrapTypedNil := &customWrappedErr{msg: "custom", sub: typedNil}
	if repository.IsUniqueViolation(customWrapTypedNil) {
		t.Fatalf("expected false for custom wrapped typed nil")
	}

	// Joined typed nil
	joinedTypedNil := errors.Join(errors.New("generic"), typedNil)
	if repository.IsUniqueViolation(joinedTypedNil) {
		t.Fatalf("expected false for joined typed nil")
	}

	// Joined error with other generic errors and valid 23505
	valid23505 := &pgconn.PgError{Code: "23505"}
	joinedWithOther := errors.Join(errors.New("connection failed"), valid23505)
	if !repository.IsUniqueViolation(joinedWithOther) {
		t.Fatalf("expected true for joined error with valid 23505")
	}

	// Joined error where valid 23505 is first, followed by typed nil
	joinedValidThenNil := errors.Join(valid23505, typedNil)
	if !repository.IsUniqueViolation(joinedValidThenNil) {
		t.Fatalf("expected true for joined error when valid 23505 precedes typed nil")
	}

	// 2. Code variations and prefix/suffix tricks
	adversarialCodes := []string{
		" 23505", "23505 ", "23505\n", "235050", "023505", "2350", "23505_extra", "", "NULL",
	}
	for _, code := range adversarialCodes {
		err := &pgconn.PgError{Code: code}
		if repository.IsUniqueViolation(err) {
			t.Fatalf("expected false for adversarial code %q", code)
		}
	}
}

// TestEmpiricalChallengerM5_2_MockRowScanner_ErrorBubbling verifies that all scanner error types bubble
func TestEmpiricalChallengerM5_2_MockRowScanner_ErrorBubbling(t *testing.T) {
	ctx := context.Background()

	sentinelErr1 := errors.New("underlying driver error: dead connection")
	sentinelErr2 := errors.New("underlying driver error: syntax error")
	sentinelErr3 := errors.New("underlying driver error: memory allocation failed")

	testCases := []struct {
		name string
		err  error
	}{
		{"DeadConnection", sentinelErr1},
		{"SyntaxError", sentinelErr2},
		{"OutOfMemory", sentinelErr3},
		{"WrappedDriverErr", fmt.Errorf("wrap: %w", sentinelErr1)},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			mockDB := &mockDBTX{
				queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
					return &mockRow{err: tc.err}
				},
				execFn: func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
					return pgconn.CommandTag{}, tc.err
				},
			}

			// 1. UserRepository
			userRepo := repository.NewUserRepository(mockDB)
			_, err := userRepo.FindByEmail(ctx, "test@example.com")
			if !errors.Is(err, tc.err) {
				t.Fatalf("userRepo.FindByEmail failed to bubble %v, got %v", tc.err, err)
			}
			_, err = userRepo.FindByID(ctx, 1)
			if !errors.Is(err, tc.err) {
				t.Fatalf("userRepo.FindByID failed to bubble %v, got %v", tc.err, err)
			}
			_, err = userRepo.FindByEmailAnyStatus(ctx, "test@example.com")
			if !errors.Is(err, tc.err) {
				t.Fatalf("userRepo.FindByEmailAnyStatus failed to bubble %v, got %v", tc.err, err)
			}
			_, err = userRepo.FindByIDAnyStatus(ctx, 1)
			if !errors.Is(err, tc.err) {
				t.Fatalf("userRepo.FindByIDAnyStatus failed to bubble %v, got %v", tc.err, err)
			}
			err = userRepo.Create(ctx, &entity.User{Email: "create@example.com"})
			if !errors.Is(err, tc.err) {
				t.Fatalf("userRepo.Create failed to bubble %v, got %v", tc.err, err)
			}
			err = userRepo.Update(ctx, &entity.User{ID: 1})
			if !errors.Is(err, tc.err) {
				t.Fatalf("userRepo.Update failed to bubble %v, got %v", tc.err, err)
			}

			// 2. AdminRepository
			adminRepo := repository.NewAdminRepository(mockDB)
			_, err = adminRepo.FindByEmail(ctx, "admin@example.com")
			if !errors.Is(err, tc.err) {
				t.Fatalf("adminRepo.FindByEmail failed to bubble %v, got %v", tc.err, err)
			}
			_, err = adminRepo.FindByID(ctx, uuid.New())
			if !errors.Is(err, tc.err) {
				t.Fatalf("adminRepo.FindByID failed to bubble %v, got %v", tc.err, err)
			}
			err = adminRepo.Create(ctx, &entity.Admin{Email: "admin@example.com"})
			if !errors.Is(err, tc.err) {
				t.Fatalf("adminRepo.Create failed to bubble %v, got %v", tc.err, err)
			}
			err = adminRepo.Update(ctx, &entity.Admin{ID: uuid.New()})
			if !errors.Is(err, tc.err) {
				t.Fatalf("adminRepo.Update failed to bubble %v, got %v", tc.err, err)
			}

			// 3. TenantRepository
			tenantRepo := repository.NewTenantRepository(mockDB)
			_, err = tenantRepo.FindByCode(ctx, "TENANT")
			if !errors.Is(err, tc.err) {
				t.Fatalf("tenantRepo.FindByCode failed to bubble %v, got %v", tc.err, err)
			}
			_, err = tenantRepo.FindByID(ctx, uuid.New())
			if !errors.Is(err, tc.err) {
				t.Fatalf("tenantRepo.FindByID failed to bubble %v, got %v", tc.err, err)
			}
			err = tenantRepo.Create(ctx, &entity.Tenant{Code: "TENANT"})
			if !errors.Is(err, tc.err) {
				t.Fatalf("tenantRepo.Create failed to bubble %v, got %v", tc.err, err)
			}
			err = tenantRepo.Update(ctx, &entity.Tenant{ID: uuid.New()})
			if !errors.Is(err, tc.err) {
				t.Fatalf("tenantRepo.Update failed to bubble %v, got %v", tc.err, err)
			}

			// 4. TenantUserRepository
			tuRepo := repository.NewTenantUserRepository(mockDB)
			_, err = tuRepo.FindByID(ctx, uuid.New())
			if !errors.Is(err, tc.err) {
				t.Fatalf("tuRepo.FindByID failed to bubble %v, got %v", tc.err, err)
			}
			_, err = tuRepo.FindByExternalUUID(ctx, uuid.New(), "ext")
			if !errors.Is(err, tc.err) {
				t.Fatalf("tuRepo.FindByExternalUUID failed to bubble %v, got %v", tc.err, err)
			}
			_, err = tuRepo.FindByUserID(ctx, uuid.New(), 1)
			if !errors.Is(err, tc.err) {
				t.Fatalf("tuRepo.FindByUserID failed to bubble %v, got %v", tc.err, err)
			}
			err = tuRepo.Create(ctx, &entity.TenantUser{TenantID: uuid.New()})
			if !errors.Is(err, tc.err) {
				t.Fatalf("tuRepo.Create failed to bubble %v, got %v", tc.err, err)
			}
			err = tuRepo.Update(ctx, &entity.TenantUser{ID: uuid.New()})
			if !errors.Is(err, tc.err) {
				t.Fatalf("tuRepo.Update failed to bubble %v, got %v", tc.err, err)
			}
		})
	}
}

// TestEmpiricalChallengerM5_2_HighConcurrency_1000Goroutines runs 1000 concurrent goroutines to prove deadlock absence
func TestEmpiricalChallengerM5_2_HighConcurrency_1000Goroutines(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	const numGoroutines = 1000

	dbtx := &mockDBTX{
		queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
			return &mockRow{
				scanFn: func(dest ...any) error {
					now := time.Now().UTC()
					for _, d := range dest {
						switch v := d.(type) {
						case *uint64:
							*v = 999
						case *uuid.UUID:
							*v = uuid.New()
						case *string:
							*v = "conc-test"
						case *bool:
							*v = true
						case *time.Time:
							*v = now
						case **time.Time:
							*v = &now
						}
					}
					return nil
				},
			}
		},
		execFn: func(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("UPDATE 1"), nil
		},
		beginTxFn: func(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error) {
			return &mockTx{
				dbtx: &mockDBTX{
					queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
						return &mockRow{
							scanFn: func(dest ...any) error {
								now := time.Now().UTC()
								for _, d := range dest {
									switch v := d.(type) {
									case *uint64:
										*v = 888
									case *time.Time:
										*v = now
									}
								}
								return nil
							},
						}
					},
				},
			}, nil
		},
	}

	userRepo := repository.NewUserRepository(dbtx)
	adminRepo := repository.NewAdminRepository(dbtx)
	tenantRepo := repository.NewTenantRepository(dbtx)
	tuRepo := repository.NewTenantUserRepository(dbtx)

	var wg sync.WaitGroup
	startBarrier := make(chan struct{})
	var errCount atomic.Int64
	var completedCount atomic.Int64

	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			<-startBarrier

			// User Repo ops
			if _, err := userRepo.FindByEmail(ctx, fmt.Sprintf("u%d@test.com", id)); err != nil {
				errCount.Add(1)
			}
			if err := userRepo.Create(ctx, &entity.User{Name: "U", Email: fmt.Sprintf("u%d@test.com", id)}); err != nil {
				errCount.Add(1)
			}

			// Admin Repo ops
			if _, err := adminRepo.FindByEmail(ctx, fmt.Sprintf("a%d@test.com", id)); err != nil {
				errCount.Add(1)
			}
			if err := adminRepo.Create(ctx, &entity.Admin{Email: fmt.Sprintf("a%d@test.com", id)}); err != nil {
				errCount.Add(1)
			}

			// Tenant Repo ops
			tID := uuid.New()
			if _, err := tenantRepo.FindByCode(ctx, fmt.Sprintf("t%d", id)); err != nil {
				errCount.Add(1)
			}
			if err := tenantRepo.Create(ctx, &entity.Tenant{ID: tID, Code: fmt.Sprintf("t%d", id)}); err != nil {
				errCount.Add(1)
			}

			// TenantUser Repo ops
			if err := tuRepo.CreateMembership(ctx, &entity.User{Email: fmt.Sprintf("m%d@test.com", id)}, &entity.TenantUser{TenantID: tID}); err != nil {
				errCount.Add(1)
			}

			completedCount.Add(1)
		}(i)
	}

	close(startBarrier)
	wg.Wait()

	if completedCount.Load() != numGoroutines {
		t.Fatalf("expected %d completed goroutines, got %d", numGoroutines, completedCount.Load())
	}
	if errCount.Load() != 0 {
		t.Fatalf("expected 0 errors across 1000 goroutines, got %d", errCount.Load())
	}
}
