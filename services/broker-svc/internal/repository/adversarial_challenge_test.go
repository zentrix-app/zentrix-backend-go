package repository

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
)

// TestAdversarial_SentinelErrorWrapping empirically verifies:
// - All domain not-found sentinel errors wrap pgx.ErrNoRows.
// - errors.Unwrap recovers pgx.ErrNoRows.
func TestAdversarial_SentinelErrorWrapping(t *testing.T) {
	sentinels := []struct {
		name string
		err  error
	}{
		{"ErrTradingAccountNotFound", ErrTradingAccountNotFound},
		{"ErrBrokerClientNotFound", ErrBrokerClientNotFound},
		{"ErrBrokerStatementNotFound", ErrBrokerStatementNotFound},
		{"ErrTenantUserNotFound", ErrTenantUserNotFound},
	}

	for _, s := range sentinels {
		t.Run(s.name, func(t *testing.T) {
			if s.err == nil {
				t.Fatalf("%s is nil", s.name)
			}
			if !errors.Is(s.err, pgx.ErrNoRows) {
				t.Errorf("errors.Is(%s, pgx.ErrNoRows) must be true", s.name)
			}
			unwrapped := errors.Unwrap(s.err)
			if unwrapped == nil {
				t.Fatalf("errors.Unwrap(%s) returned nil", s.name)
			}
			if !errors.Is(unwrapped, pgx.ErrNoRows) {
				t.Errorf("errors.Unwrap(%s) = %v; want pgx.ErrNoRows", s.name, unwrapped)
			}
		})
	}
}

// TestAdversarial_SentinelNegativeIsChecks empirically verifies:
// - Domain not-found errors do NOT match unrelated errors (context.Canceled, DeadlineExceeded, io.EOF, nil).
// - Domain not-found errors do NOT match each other.
// - Domain conflict/lock errors do NOT wrap pgx.ErrNoRows or match context.Canceled.
func TestAdversarial_SentinelNegativeIsChecks(t *testing.T) {
	notFoundSentinels := []struct {
		name string
		err  error
	}{
		{"ErrTradingAccountNotFound", ErrTradingAccountNotFound},
		{"ErrBrokerClientNotFound", ErrBrokerClientNotFound},
		{"ErrBrokerStatementNotFound", ErrBrokerStatementNotFound},
		{"ErrTenantUserNotFound", ErrTenantUserNotFound},
	}

	unrelatedErrors := []struct {
		name string
		err  error
	}{
		{"context.Canceled", context.Canceled},
		{"context.DeadlineExceeded", context.DeadlineExceeded},
		{"io.EOF", io.EOF},
		{"nil", nil},
		{"custom error", errors.New("something went wrong")},
	}

	for _, s := range notFoundSentinels {
		for _, u := range unrelatedErrors {
			t.Run(fmt.Sprintf("%s vs %s", s.name, u.name), func(t *testing.T) {
				if errors.Is(s.err, u.err) {
					t.Errorf("errors.Is(%s, %s) must be false", s.name, u.name)
				}
			})
		}
	}

	// Cross-sentinel isolation
	for i, a := range notFoundSentinels {
		for j, b := range notFoundSentinels {
			if i != j {
				t.Run(fmt.Sprintf("%s vs %s", a.name, b.name), func(t *testing.T) {
					if errors.Is(a.err, b.err) {
						t.Errorf("cross-sentinel isolation violation: errors.Is(%s, %s) must be false", a.name, b.name)
					}
				})
			}
		}
	}

	// Conflict sentinels
	conflictSentinels := []struct {
		name string
		err  error
	}{
		{"ErrAccountOwnerConflict", ErrAccountOwnerConflict},
		{"ErrAccountTypeChange", ErrAccountTypeChange},
		{"ErrOptimisticLockFailed", ErrOptimisticLockFailed},
	}

	for _, c := range conflictSentinels {
		t.Run(c.name, func(t *testing.T) {
			if errors.Is(c.err, pgx.ErrNoRows) {
				t.Errorf("%s must NOT wrap pgx.ErrNoRows", c.name)
			}
			if errors.Is(c.err, context.Canceled) {
				t.Errorf("%s must NOT match context.Canceled", c.name)
			}
		})
	}
}

// TestAdversarial_DeeplyNestedWrapping verifies error unwrapping behaves consistently
// even through multiple layers of arbitrary wrapping.
func TestAdversarial_DeeplyNestedWrapping(t *testing.T) {
	sentinels := []struct {
		name string
		err  error
	}{
		{"ErrTradingAccountNotFound", ErrTradingAccountNotFound},
		{"ErrBrokerClientNotFound", ErrBrokerClientNotFound},
		{"ErrBrokerStatementNotFound", ErrBrokerStatementNotFound},
		{"ErrTenantUserNotFound", ErrTenantUserNotFound},
	}

	for _, s := range sentinels {
		t.Run(s.name, func(t *testing.T) {
			nested := s.err
			for depth := 1; depth <= 10; depth++ {
				nested = fmt.Errorf("depth %d wrapper: %w", depth, nested)
			}

			if !errors.Is(nested, s.err) {
				t.Errorf("nested wrapper lost sentinel identity: errors.Is(nested, %s) = false", s.name)
			}
			if !errors.Is(nested, pgx.ErrNoRows) {
				t.Errorf("nested wrapper lost pgx.ErrNoRows: errors.Is(nested, pgx.ErrNoRows) = false")
			}
			if errors.Is(nested, context.Canceled) {
				t.Errorf("nested wrapper falsely matched context.Canceled")
			}
		})
	}
}

// TestAdversarial_ScanHelpers_NilScanner verifies that all scan helpers
// return a descriptive error and do NOT panic when provided a nil scanner.
func TestAdversarial_ScanHelpers_NilScanner(t *testing.T) {
	t.Run("scanTradingAccount(nil)", func(t *testing.T) {
		acc, err := scanTradingAccount(nil)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if acc != nil {
			t.Fatalf("expected nil account, got %+v", acc)
		}
		if err.Error() != "rowScanner cannot be nil" {
			t.Errorf("unexpected error text: %q", err.Error())
		}
	})

	t.Run("scanBrokerClient(nil)", func(t *testing.T) {
		client, err := scanBrokerClient(nil)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if client != nil {
			t.Fatalf("expected nil client, got %+v", client)
		}
		if err.Error() != "rowScanner cannot be nil" {
			t.Errorf("unexpected error text: %q", err.Error())
		}
	})

	t.Run("scanBrokerStatement(nil)", func(t *testing.T) {
		stmt, err := scanBrokerStatement(nil)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if stmt != nil {
			t.Fatalf("expected nil statement, got %+v", stmt)
		}
		if err.Error() != "rowScanner cannot be nil" {
			t.Errorf("unexpected error text: %q", err.Error())
		}
	})

	t.Run("scanPartnerView(nil)", func(t *testing.T) {
		partner, err := scanPartnerView(nil)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if partner != nil {
			t.Fatalf("expected nil partner, got %+v", partner)
		}
		if err.Error() != "rowScanner cannot be nil" {
			t.Errorf("unexpected error text: %q", err.Error())
		}
	})

	t.Run("scanTenantUser(nil)", func(t *testing.T) {
		user, err := scanTenantUser(nil)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if user != nil {
			t.Fatalf("expected nil user, got %+v", user)
		}
		if err.Error() != "rowScanner cannot be nil" {
			t.Errorf("unexpected error text: %q", err.Error())
		}
	})
}

// TestAdversarial_ScanHelpers_PropagateWrappedDriverErrors verifies that driver errors
// other than pgx.ErrNoRows are passed through transparently without being transformed
// into sentinel not-found errors.
func TestAdversarial_ScanHelpers_PropagateWrappedDriverErrors(t *testing.T) {
	rootDriverErr := errors.New("pgx: connection reset by peer")
	wrappedDriverErr := fmt.Errorf("driver transport failure: %w", rootDriverErr)

	failingScanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			return wrappedDriverErr
		},
	}

	t.Run("scanTradingAccount", func(t *testing.T) {
		acc, err := scanTradingAccount(failingScanner)
		if acc != nil {
			t.Errorf("expected nil account, got %+v", acc)
		}
		if !errors.Is(err, rootDriverErr) {
			t.Errorf("expected error to preserve root driver error: %v", err)
		}
		if !errors.Is(err, wrappedDriverErr) {
			t.Errorf("expected error to preserve wrapped driver error: %v", err)
		}
		if errors.Is(err, ErrTradingAccountNotFound) || errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("driver error must not be mapped to not found sentinel")
		}
	})

	t.Run("scanBrokerClient", func(t *testing.T) {
		client, err := scanBrokerClient(failingScanner)
		if client != nil {
			t.Errorf("expected nil client, got %+v", client)
		}
		if !errors.Is(err, rootDriverErr) {
			t.Errorf("expected error to preserve root driver error: %v", err)
		}
		if !errors.Is(err, wrappedDriverErr) {
			t.Errorf("expected error to preserve wrapped driver error: %v", err)
		}
		if errors.Is(err, ErrBrokerClientNotFound) || errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("driver error must not be mapped to not found sentinel")
		}
	})

	t.Run("scanBrokerStatement", func(t *testing.T) {
		stmt, err := scanBrokerStatement(failingScanner)
		if stmt != nil {
			t.Errorf("expected nil stmt, got %+v", stmt)
		}
		if !errors.Is(err, rootDriverErr) {
			t.Errorf("expected error to preserve root driver error: %v", err)
		}
		if !errors.Is(err, wrappedDriverErr) {
			t.Errorf("expected error to preserve wrapped driver error: %v", err)
		}
		if errors.Is(err, ErrBrokerStatementNotFound) || errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("driver error must not be mapped to not found sentinel")
		}
	})

	t.Run("scanPartnerView", func(t *testing.T) {
		partner, err := scanPartnerView(failingScanner)
		if partner != nil {
			t.Errorf("expected nil partner, got %+v", partner)
		}
		if !errors.Is(err, rootDriverErr) {
			t.Errorf("expected error to preserve root driver error: %v", err)
		}
		if !errors.Is(err, wrappedDriverErr) {
			t.Errorf("expected error to preserve wrapped driver error: %v", err)
		}
		if errors.Is(err, ErrBrokerClientNotFound) || errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("driver error must not be mapped to not found sentinel")
		}
	})

	t.Run("scanTenantUser", func(t *testing.T) {
		user, err := scanTenantUser(failingScanner)
		if user != nil {
			t.Errorf("expected nil user, got %+v", user)
		}
		if !errors.Is(err, rootDriverErr) {
			t.Errorf("expected error to preserve root driver error: %v", err)
		}
		if !errors.Is(err, wrappedDriverErr) {
			t.Errorf("expected error to preserve wrapped driver error: %v", err)
		}
		if errors.Is(err, ErrTenantUserNotFound) || errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("driver error must not be mapped to not found sentinel")
		}
	})
}

// TestAdversarial_ScanHelpers_WrappedErrNoRowsMapping verifies that wrapped pgx.ErrNoRows
// at any level is accurately recognized and mapped to the appropriate domain sentinel error.
func TestAdversarial_ScanHelpers_WrappedErrNoRowsMapping(t *testing.T) {
	deeplyWrappedNoRows := fmt.Errorf("level3: %w", fmt.Errorf("level2: %w", fmt.Errorf("level1: %w", pgx.ErrNoRows)))

	noRowsScanner := &mockRowScanner{
		scanFn: func(dest ...any) error {
			return deeplyWrappedNoRows
		},
	}

	t.Run("scanTradingAccount", func(t *testing.T) {
		acc, err := scanTradingAccount(noRowsScanner)
		if acc != nil {
			t.Errorf("expected nil account, got %+v", acc)
		}
		if !errors.Is(err, ErrTradingAccountNotFound) {
			t.Errorf("expected ErrTradingAccountNotFound, got %v", err)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("expected errors.Is(err, pgx.ErrNoRows) = true, got false")
		}
	})

	t.Run("scanBrokerClient", func(t *testing.T) {
		client, err := scanBrokerClient(noRowsScanner)
		if client != nil {
			t.Errorf("expected nil client, got %+v", client)
		}
		if !errors.Is(err, ErrBrokerClientNotFound) {
			t.Errorf("expected ErrBrokerClientNotFound, got %v", err)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("expected errors.Is(err, pgx.ErrNoRows) = true, got false")
		}
	})

	t.Run("scanBrokerStatement", func(t *testing.T) {
		stmt, err := scanBrokerStatement(noRowsScanner)
		if stmt != nil {
			t.Errorf("expected nil stmt, got %+v", stmt)
		}
		if !errors.Is(err, ErrBrokerStatementNotFound) {
			t.Errorf("expected ErrBrokerStatementNotFound, got %v", err)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("expected errors.Is(err, pgx.ErrNoRows) = true, got false")
		}
	})

	t.Run("scanPartnerView", func(t *testing.T) {
		partner, err := scanPartnerView(noRowsScanner)
		if partner != nil {
			t.Errorf("expected nil partner, got %+v", partner)
		}
		if !errors.Is(err, ErrBrokerClientNotFound) {
			t.Errorf("expected ErrBrokerClientNotFound, got %v", err)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("expected errors.Is(err, pgx.ErrNoRows) = true, got false")
		}
	})

	t.Run("scanTenantUser", func(t *testing.T) {
		user, err := scanTenantUser(noRowsScanner)
		if user != nil {
			t.Errorf("expected nil user, got %+v", user)
		}
		if !errors.Is(err, ErrTenantUserNotFound) {
			t.Errorf("expected ErrTenantUserNotFound, got %v", err)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("expected errors.Is(err, pgx.ErrNoRows) = true, got false")
		}
	})
}

// TestAdversarial_ConcurrentErrorMatching verifies that domain error matching is
// completely race-free under high concurrency.
func TestAdversarial_ConcurrentErrorMatching(t *testing.T) {
	const goroutines = 50
	const iterations = 200

	var wg sync.WaitGroup
	wg.Add(goroutines)

	for g := 0; g < goroutines; g++ {
		go func(id int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				wrapped := fmt.Errorf("g%d-i%d: %w", id, i, ErrTradingAccountNotFound)
				if !errors.Is(wrapped, ErrTradingAccountNotFound) {
					t.Errorf("concurrent check failed for ErrTradingAccountNotFound")
				}
				if !errors.Is(wrapped, pgx.ErrNoRows) {
					t.Errorf("concurrent check failed for pgx.ErrNoRows")
				}
				if errors.Is(wrapped, context.Canceled) {
					t.Errorf("concurrent check falsely matched context.Canceled")
				}
				if errors.Is(wrapped, ErrBrokerClientNotFound) {
					t.Errorf("concurrent check falsely matched ErrBrokerClientNotFound")
				}
			}
		}(g)
	}

	wg.Wait()
}
