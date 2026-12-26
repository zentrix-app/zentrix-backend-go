package service

import (
	"context"
	"fmt"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
)

// AdminTOTPSecretAAD binds Admin.TotpSecretEnc to its purpose (see cmd/admin-totp-secret).
var AdminTOTPSecretAAD = []byte("admin.totp_secret")

// TOTPIssuer is the name shown in authenticator apps.
const TOTPIssuer = "Zentrix"

const (
	totpReplayKeyPrefix = "totp:"
	// totpReplayTTL outlives the accepted window (current step +/- TOTPSkewSteps).
	totpReplayTTL = (2*security.TOTPSkewSteps + 2) * security.TOTPPeriod
)

// verifyAdminTOTP accepts a valid, not yet used TOTP code for the admin.
func (s *authService) verifyAdminTOTP(ctx context.Context, admin *entity.Admin, code string) error {
	adminID := logger.String("admin_id", admin.ID.String())
	if admin.TotpSecretEnc == "" {
		if s.allowMissingAdminTOTP {
			s.logger.WithContext(ctx).Warn("admin has no TOTP secret: 2FA skipped (local environment only)", adminID)
			return nil
		}
		s.logger.WithContext(ctx).Warn("admin login rejected: no TOTP secret enrolled", adminID)
		return ErrInvalidCredentials
	}
	if s.secretCipher == nil {
		s.logger.WithContext(ctx).Error("admin TOTP secret cannot be decrypted: DATA_ENCRYPTION_KEY not set", adminID)
		return ErrInvalidCredentials
	}
	plain, err := s.secretCipher.DecryptWithAAD(admin.TotpSecretEnc, AdminTOTPSecretAAD)
	if err != nil {
		s.logger.WithContext(ctx).Error("admin TOTP secret decrypt failed", adminID, logger.Error(err))
		return ErrInvalidCredentials
	}
	key, err := security.DecodeTOTPSecret(string(plain))
	if err != nil {
		s.logger.WithContext(ctx).Error("admin TOTP secret is not valid base32", adminID)
		return ErrInvalidCredentials
	}

	step, ok := security.VerifyTOTP(key, code, time.Now())
	if !ok {
		return ErrInvalidCredentials
	}
	claimed, err := s.getTokenStore().Claim(ctx, fmt.Sprintf("%s%s:%d", totpReplayKeyPrefix, admin.ID, step), totpReplayTTL)
	if err != nil {
		s.logger.WithContext(ctx).Error("admin TOTP replay check failed", adminID, logger.Error(err))
		return ErrInternal
	}
	if !claimed {
		s.logger.WithContext(ctx).Warn("admin TOTP code replay rejected", adminID)
		return ErrInvalidCredentials
	}
	return nil
}
