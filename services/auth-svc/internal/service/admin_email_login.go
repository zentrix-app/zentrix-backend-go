package service

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
)

const (
	loginCodeTTL = 10 * time.Minute
	// loginCodeDigits keeps guessing hopeless even for someone who keeps requesting new codes.
	loginCodeDigits = 8
	// loginCodeMaxSends is per address and lockout window; it also caps the emails an admin can be flooded with.
	loginCodeMaxSends = 5
	loginCodeTime     = "15:04, 02/01/2006"
)

var (
	loginCodeAAD  = []byte("admin-login-code:v1")
	loginCodeZone = time.FixedZone("ICT", 7*60*60)
)

// SendEmail hands an email over for delivery.
type SendEmail func(ctx context.Context, event contracts.NotificationEvent) error

// WithAdminEmailLogin makes emails (lower case) the only admins and replaces passwords with an emailed code; an empty list changes nothing.
func WithAdminEmailLogin(emails []string, send SendEmail) Option {
	return func(s *authService) { s.loginEmails, s.sendEmail = emails, send }
}

func (s *authService) AdminLoginMethod() dto.AdminLoginMethod {
	if len(s.loginEmails) > 0 {
		return dto.AdminLoginEmailCode
	}
	return dto.AdminLoginPassword
}

func (s *authService) mayBeAdmin(email string) bool {
	return len(s.loginEmails) == 0 || slices.Contains(s.loginEmails, strings.ToLower(strings.TrimSpace(email)))
}

// loginCodeTicket travels encrypted as the request_id, so no code is stored on the server.
type loginCodeTicket struct {
	ID        uuid.UUID `json:"id"`
	AdminID   uuid.UUID `json:"admin"` // uuid.Nil when the address is no admin
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"exp"`
}

func newLoginCode() (string, error) {
	limit := new(big.Int).Exp(big.NewInt(10), big.NewInt(loginCodeDigits), nil)
	n, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%0*d", loginCodeDigits, n), nil
}

// RequestAdminLoginCode emails a code to a listed, active admin and answers every other address the same way.
func (s *authService) RequestAdminLoginCode(ctx context.Context, req *dto.AdminLoginCodeRequest) (*dto.AdminLoginCodeResponse, error) {
	if s.AdminLoginMethod() != dto.AdminLoginEmailCode {
		return nil, ErrEmailLoginOff
	}
	log := s.logger.WithContext(ctx)
	if s.secretCipher == nil {
		log.Error("admin code login needs DATA_ENCRYPTION_KEY")
		return nil, ErrInternal
	}
	if err := s.reserve(ctx, "code-send:"+strings.ToLower(strings.TrimSpace(req.Email)), loginCodeMaxSends); err != nil {
		return nil, err
	}

	code, err := newLoginCode()
	if err != nil {
		return nil, ErrInternal
	}
	now := time.Now()
	ticket := loginCodeTicket{ID: uuid.New(), Code: code, ExpiresAt: now.Add(loginCodeTTL).UTC().Truncate(time.Second)}
	admin, err := s.adminRepo.FindByEmail(ctx, req.Email)
	switch {
	case errors.Is(err, repository.ErrAdminNotFound):
	case err != nil:
		log.Error("find admin by email failed", logger.Error(err))
		return nil, ErrDBError
	case s.mayBeAdmin(admin.Email):
		ticket.AdminID = admin.ID
	}

	plain, err := json.Marshal(ticket)
	if err != nil {
		return nil, ErrInternal
	}
	requestID, err := s.secretCipher.EncryptWithAAD(plain, loginCodeAAD)
	if err != nil {
		return nil, ErrInternal
	}
	if ticket.AdminID != uuid.Nil {
		if err := s.sendEmail(ctx, loginCodeEmail(admin.Email, req.IPAddress, ticket, now)); err != nil {
			log.Error("queue admin login code failed", logger.Error(err))
			return nil, ErrInternal
		}
		log.Info("admin login code sent", logger.String("admin_id", admin.ID.String()))
	}
	return &dto.AdminLoginCodeResponse{RequestID: requestID, ExpiresIn: int(loginCodeTTL / time.Second)}, nil
}

func loginCodeEmail(recipient, ip string, t loginCodeTicket, now time.Time) contracts.NotificationEvent {
	return contracts.NotificationEvent{
		ID:        uuid.NewString(),
		Channel:   contracts.ChannelEmail,
		Template:  contracts.TemplateLoginCode,
		Recipient: recipient,
		Data: map[string]any{
			"code":         t.Code,
			"email":        recipient,
			"ip":           ip,
			"requested_at": now.In(loginCodeZone).Format(loginCodeTime),
			"expires_at":   t.ExpiresAt.In(loginCodeZone).Format(loginCodeTime),
		},
		CreatedAt: now.UTC().Format(time.RFC3339),
	}
}

// VerifyAdminLoginCode starts a session for the admin the code was sent to.
func (s *authService) VerifyAdminLoginCode(ctx context.Context, req *dto.AdminLoginVerifyRequest) (*dto.AdminLoginResponse, error) {
	if s.AdminLoginMethod() != dto.AdminLoginEmailCode {
		return nil, ErrEmailLoginOff
	}
	if s.secretCipher == nil {
		return nil, ErrInternal
	}
	var ticket loginCodeTicket
	plain, err := s.secretCipher.DecryptWithAAD(req.RequestID, loginCodeAAD)
	if err != nil || json.Unmarshal(plain, &ticket) != nil || !time.Now().Before(ticket.ExpiresAt) {
		s.incLogin("admin", "failed")
		return nil, ErrLoginCodeEnded
	}

	// Counted per code, so a stranger's wrong guesses never lock the admin out.
	if err := s.reserve(ctx, "code:"+ticket.ID.String(), adminMaxFailedAttempts); err != nil {
		if _, throttled := errors.AsType[*ThrottledError](err); throttled {
			s.incLogin("admin", "throttled")
			return nil, ErrLoginCodeEnded
		}
		return nil, err
	}
	match := subtle.ConstantTimeCompare([]byte(strings.TrimSpace(req.Code)), []byte(ticket.Code)) == 1
	if !match || ticket.AdminID == uuid.Nil {
		s.incLogin("admin", "failed")
		return nil, ErrLoginCodeWrong
	}
	first, err := s.getTokenStore().Claim(ctx, "admin-login-code:"+ticket.ID.String(), loginCodeTTL+time.Minute)
	if err != nil {
		s.logger.WithContext(ctx).Error("claim admin login code failed", logger.Error(err))
		return nil, ErrInternal
	}
	if !first {
		s.incLogin("admin", "failed")
		return nil, ErrLoginCodeEnded
	}

	admin, err := s.adminRepo.FindByID(ctx, ticket.AdminID)
	if errors.Is(err, repository.ErrAdminNotFound) || (err == nil && !s.mayBeAdmin(admin.Email)) {
		s.incLogin("admin", "failed")
		return nil, ErrLoginCodeEnded
	}
	if err != nil {
		s.logger.WithContext(ctx).Error("find admin failed", logger.Error(err))
		return nil, ErrDBError
	}
	return s.startAdminSession(ctx, admin)
}

// SyncLoginEmails applies ADMIN_LOGIN_EMAILS to the admins table; without the list it does nothing.
func (s *AdminOps) SyncLoginEmails(ctx context.Context) error {
	if s.auth.AdminLoginMethod() != dto.AdminLoginEmailCode {
		return nil
	}
	if s.auth.secretCipher == nil {
		return errors.New("ADMIN_LOGIN_EMAILS needs DATA_ENCRYPTION_KEY")
	}
	created, disabled, err := s.repo.SyncAdmins(ctx, s.auth.loginEmails)
	if err != nil {
		return fmt.Errorf("apply ADMIN_LOGIN_EMAILS: %w", err)
	}
	s.auth.logger.Info("admins sign in with an emailed code", logger.Int("listed", len(s.auth.loginEmails)),
		logger.Int("created", int(created)), logger.Int("disabled", int(disabled)))
	return nil
}
