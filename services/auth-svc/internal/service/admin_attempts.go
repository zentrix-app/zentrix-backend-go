package service

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

const (
	adminMaxFailedAttempts = 5
	// adminLockoutDuration counts from the latest counted attempt; refused attempts do not extend it.
	adminLockoutDuration = 15 * time.Minute
)

func loginAttemptKey(email string) string {
	return "login:" + strings.ToLower(strings.TrimSpace(email))
}

func passwordAttemptKey(adminID uuid.UUID) string { return "password:" + adminID.String() }

// reserveAttempt counts an attempt before any credential is checked, so parallel guesses cannot exceed the limit.
// A failed attempt simply keeps its reservation; an unavailable store refuses the attempt.
func (s *authService) reserveAttempt(ctx context.Context, key string) error {
	return s.reserve(ctx, key, adminMaxFailedAttempts)
}

func (s *authService) reserve(ctx context.Context, key string, limit int) error {
	retryAfter, err := s.getTokenStore().ReserveAttempt(ctx, key, limit, adminLockoutDuration)
	if err != nil {
		s.logger.WithContext(ctx).Error("reserve admin attempt failed", logger.Error(err))
		return ErrInternal
	}
	if retryAfter > 0 {
		return &ThrottledError{RetryAfter: retryAfter}
	}
	return nil
}

// releaseAttempt gives one reservation back when the credentials were not judged wrong.
func (s *authService) releaseAttempt(ctx context.Context, key string) {
	if err := s.getTokenStore().ReleaseAttempt(context.WithoutCancel(ctx), key); err != nil {
		s.logger.WithContext(ctx).Warn("release admin attempt failed", logger.Error(err))
	}
}

func (s *authService) clearAttempts(ctx context.Context, key string) {
	if err := s.getTokenStore().ClearAttempts(context.WithoutCancel(ctx), key); err != nil {
		s.logger.WithContext(ctx).Warn("clear admin attempts failed", logger.Error(err))
	}
}
