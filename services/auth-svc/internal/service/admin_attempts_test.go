package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
)

func TestAdminLogin_ParallelGuessesCannotPassTheLimit(t *testing.T) {
	keys, a := jwttest.NewPair(t), newTOTPAdmin(t, entity.AdminStatusActive)
	for name, email := range map[string]string{"known": a.admin.Email, "unknown": "nobody@zentrix.com"} {
		t.Run(name, func(t *testing.T) {
			svc, repo := a.service(t, keys)
			var checked, refused, other atomic.Int32
			repo.FindByEmailFn = func(_ context.Context, got string) (*entity.Admin, error) {
				checked.Add(1)
				if got != a.admin.Email {
					return nil, repository.ErrAdminNotFound
				}
				return a.admin, nil
			}
			start := make(chan struct{})
			var wg sync.WaitGroup
			for range 300 {
				wg.Go(func() {
					<-start
					_, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{Email: email, Password: "guess"})
					var throttled *ThrottledError
					switch {
					case errors.As(err, &throttled):
						refused.Add(1)
					case !errors.Is(err, ErrInvalidCredentials):
						other.Add(1)
					}
				})
			}
			close(start)
			wg.Wait()
			if checked.Load() != adminMaxFailedAttempts || refused.Load() != 300-adminMaxFailedAttempts || other.Load() != 0 {
				t.Fatalf("checked %d, refused %d, other %d", checked.Load(), refused.Load(), other.Load())
			}
		})
	}
}

func TestAdminLogin_OnlyWrongCredentialsAreCounted(t *testing.T) {
	keys, a := jwttest.NewPair(t), newTOTPAdmin(t, entity.AdminStatusActive)
	svc, repo := a.service(t, keys)
	ctx := context.Background()
	login := func(email, password string) error {
		_, err := svc.AdminLogin(ctx, &dto.AdminLoginRequest{Email: email, Password: password, TotpCode: a.code()})
		return err
	}
	repo.FindByEmailFn = func(context.Context, string) (*entity.Admin, error) { return nil, errors.New("db down") }
	for range adminMaxFailedAttempts + 1 {
		wantErr(t, login(a.admin.Email, a.password), ErrDBError)
	}
	repo.FindByEmailFn = nil
	for range adminMaxFailedAttempts - 1 {
		wantErr(t, login(" ADMIN@zentrix.com", "wrong"), ErrInvalidCredentials)
	}
	if err := login(a.admin.Email, a.password); err != nil {
		t.Fatalf("fifth attempt with the right password: %v", err)
	}
	// Success cleared the counter.
	wantErr(t, login(a.admin.Email, "wrong"), ErrInvalidCredentials)
}

func TestAdminLogin_StoreDownFailsClosed(t *testing.T) {
	keys, a := jwttest.NewPair(t), newTOTPAdmin(t, entity.AdminStatusActive)
	down := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1, DialerRetries: 1, DialTimeout: 100 * time.Millisecond})
	defer func() { _ = down.Close() }()
	svc, repo := a.service(t, keys, WithTokenStore(NewTokenStore(down, logger.NewNopLogger())))
	repo.FindByEmailFn = func(context.Context, string) (*entity.Admin, error) {
		t.Error("credentials checked without a counted attempt")
		return a.admin, nil
	}
	_, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{Email: a.admin.Email, Password: a.password, TotpCode: a.code()})
	wantErr(t, err, ErrInternal)
}

func TestInMemoryAttempts(t *testing.T) { checkAttempts(t, NewInMemoryTokenStore()) }

// checkAttempts covers the counter contract of every store.
func checkAttempts(t *testing.T, a TokenStore) {
	t.Helper()
	ctx, key := context.Background(), "k"+time.Now().String()
	reserve := func(s TokenStore, window time.Duration) time.Duration {
		t.Helper()
		wait, err := s.ReserveAttempt(ctx, key, 2, window)
		if err != nil {
			t.Fatal(err)
		}
		return wait
	}
	if err := a.ReleaseAttempt(ctx, key); err != nil {
		t.Fatal(err)
	}
	if reserve(a, time.Minute) != 0 || reserve(a, time.Minute) != 0 {
		t.Fatal("attempts below the limit refused")
	}
	if w := reserve(a, time.Hour); w <= 0 || w > time.Minute {
		t.Fatalf("wait = %v; a refused attempt must not extend the lock", w)
	}
	if err := a.ReleaseAttempt(ctx, key); err != nil {
		t.Fatal(err)
	}
	if reserve(a, 80*time.Millisecond) != 0 || reserve(a, time.Minute) == 0 {
		t.Fatal("a release must free exactly one attempt")
	}
	time.Sleep(120 * time.Millisecond)
	if reserve(a, time.Minute) != 0 {
		t.Fatal("the lock must expire")
	}
	reserve(a, time.Minute)
	if err := a.ClearAttempts(ctx, key); err != nil {
		t.Fatal(err)
	}
	if reserve(a, time.Minute) != 0 {
		t.Fatal("clear must forget every attempt")
	}
}
