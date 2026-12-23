package service

import (
	"context"
	"crypto/rand"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/testutil"
	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"
)

func hashPassword(t *testing.T, password string) string {
	t.Helper()
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		t.Fatalf("failed to hash password: %v", err)
	}
	return string(h)
}

func newTestAuthService(
	userRepo *testutil.MockUserRepository,
	adminRepo *testutil.MockAdminRepository,
	tenantRepo *testutil.MockTenantRepository,
	tenantUserRepo *testutil.MockTenantUserRepository,
	keys *jwttest.Pair,
	opts ...Option,
) AuthService {
	return newTestAuthServiceWithCipher(userRepo, adminRepo, tenantRepo, tenantUserRepo, nil, keys.Signer, opts...)
}

func newTestAuthServiceWithCipher(
	userRepo *testutil.MockUserRepository,
	adminRepo *testutil.MockAdminRepository,
	tenantRepo *testutil.MockTenantRepository,
	tenantUserRepo *testutil.MockTenantUserRepository,
	cipher *security.Cipher,
	signer *security.JWTManager,
	opts ...Option,
) AuthService {
	if userRepo == nil {
		userRepo = testutil.NewMockUserRepository()
	}
	if adminRepo == nil {
		adminRepo = testutil.NewMockAdminRepository()
	}
	if tenantRepo == nil {
		tenantRepo = testutil.NewMockTenantRepository()
	}
	if tenantUserRepo == nil {
		tenantUserRepo = testutil.NewMockTenantUserRepository()
		tenantUserRepo.UserRepo = userRepo
	}
	return NewAuthService(
		userRepo,
		adminRepo,
		tenantRepo,
		tenantUserRepo,
		nil,
		cipher,
		signer,
		logger.NewZapLogger(zap.NewNop()),
		opts...,
	)
}

// totpAdmin is an admin enrolled in 2FA, with the cipher that can open its secret.
type totpAdmin struct {
	admin    *entity.Admin
	password string
	key      []byte
	cipher   *security.Cipher
}

func newTOTPAdmin(t *testing.T, status string) *totpAdmin {
	t.Helper()
	raw := make([]byte, security.KeySize)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	c, err := security.NewCipher(raw)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := security.GenerateTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	enc, err := c.EncryptWithAAD([]byte(secret), AdminTOTPSecretAAD)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := security.DecodeTOTPSecret(secret)
	password := "ValidPass123!"
	return &totpAdmin{
		admin: &entity.Admin{
			ID:            uuid.New(),
			Email:         "admin@zentrix.com",
			PasswordHash:  hashPassword(t, password),
			TotpSecretEnc: enc,
			Role:          entity.AdminRoleSuperAdmin,
			Status:        status,
		},
		password: password,
		key:      key,
		cipher:   c,
	}
}

func (a *totpAdmin) code() string {
	return security.TOTPCode(a.key, security.TOTPStep(time.Now()))
}

func (a *totpAdmin) service(t *testing.T, keys *jwttest.Pair, opts ...Option) (AuthService, *testutil.MockAdminRepository) {
	t.Helper()
	repo := testutil.NewMockAdminRepository(a.admin)
	return newTestAuthServiceWithCipher(nil, repo, nil, nil, a.cipher, keys.Signer, opts...), repo
}

func TestAdminLogin_Success(t *testing.T) {
	keys := jwttest.NewPair(t)
	a := newTOTPAdmin(t, entity.AdminStatusActive)
	svc, adminRepo := a.service(t, keys)

	res, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{
		Email:    "admin@zentrix.com",
		Password: a.password,
		TotpCode: a.code(),
	})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if !res.Status || res.AdminID != a.admin.ID || res.Role != entity.AdminRoleSuperAdmin {
		t.Fatalf("unexpected response %+v", res)
	}
	if res.AccessToken == "" || res.RefreshToken == "" {
		t.Fatal("expected access and refresh tokens to be non-empty")
	}

	caller, err := keys.Verifier.ExtractCaller(res.AccessToken)
	if err != nil {
		t.Fatalf("failed to verify access token: %v", err)
	}
	if !caller.IsAdmin || caller.AdminRole != entity.AdminRoleSuperAdmin {
		t.Fatalf("caller claims mismatch: %+v", caller)
	}

	if len(adminRepo.Rows) == 0 || adminRepo.Rows[0].LastLoginAt == nil {
		t.Fatal("expected admin LastLoginAt to be updated")
	}
}

func TestAdminLogin_TOTPRejections(t *testing.T) {
	cases := []struct {
		name  string
		code  func(a *totpAdmin) string
		setup func(a *totpAdmin)
		want  error
	}{
		{"missing code", func(*totpAdmin) string { return "" }, nil, ErrInvalidCredentials},
		{"wrong code", func(a *totpAdmin) string {
			return security.TOTPCode(a.key, security.TOTPStep(time.Now())+5)
		}, nil, ErrInvalidCredentials},
		{"tampered secret", (*totpAdmin).code, func(a *totpAdmin) { a.admin.TotpSecretEnc += "x" }, ErrInvalidCredentials},
		{"no cipher configured", (*totpAdmin).code, func(a *totpAdmin) { a.cipher = nil }, ErrInvalidCredentials},
		{"secret not enrolled outside local env", (*totpAdmin).code, func(a *totpAdmin) { a.admin.TotpSecretEnc = "" }, ErrInvalidCredentials},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			keys := jwttest.NewPair(t)
			a := newTOTPAdmin(t, entity.AdminStatusActive)
			if tc.setup != nil {
				tc.setup(a)
			}
			svc, _ := a.service(t, keys)
			res, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{
				Email: a.admin.Email, Password: a.password, TotpCode: tc.code(a),
			})
			if !errors.Is(err, tc.want) || res != nil {
				t.Fatalf("got %+v, %v; want %v", res, err, tc.want)
			}
		})
	}
}

func TestAdminLogin_TOTPReplayRejected(t *testing.T) {
	keys := jwttest.NewPair(t)
	a := newTOTPAdmin(t, entity.AdminStatusActive)
	svc, _ := a.service(t, keys)
	req := &dto.AdminLoginRequest{Email: a.admin.Email, Password: a.password, TotpCode: a.code()}

	if _, err := svc.AdminLogin(context.Background(), req); err != nil {
		t.Fatalf("first login: %v", err)
	}
	if _, err := svc.AdminLogin(context.Background(), req); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("replayed code: got %v, want ErrInvalidCredentials", err)
	}
}

func TestAdminLogin_MissingSecretAllowedOnlyLocally(t *testing.T) {
	keys := jwttest.NewPair(t)
	a := newTOTPAdmin(t, entity.AdminStatusActive)
	a.admin.TotpSecretEnc = ""
	svc, _ := a.service(t, keys, WithAllowMissingAdminTOTP(true))

	if _, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{Email: a.admin.Email, Password: a.password}); err != nil {
		t.Fatalf("local login without enrolled secret: %v", err)
	}

	// An enrolled admin still needs a code, even locally.
	b := newTOTPAdmin(t, entity.AdminStatusActive)
	svcB, _ := b.service(t, keys, WithAllowMissingAdminTOTP(true))
	if _, err := svcB.AdminLogin(context.Background(), &dto.AdminLoginRequest{Email: b.admin.Email, Password: b.password}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("enrolled admin without code: got %v", err)
	}
}

func TestAdminLogin_UniformCredentialErrors(t *testing.T) {
	keys := jwttest.NewPair(t)
	a := newTOTPAdmin(t, entity.AdminStatusActive)
	svc, _ := a.service(t, keys)

	_, unknown := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{Email: "nonexistent@zentrix.com", Password: "password"})
	_, wrongPass := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{Email: a.admin.Email, Password: "WrongPassword!", TotpCode: a.code()})
	_, wrongCode := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{Email: a.admin.Email, Password: a.password, TotpCode: "000000x"})
	for name, err := range map[string]error{"unknown email": unknown, "wrong password": wrongPass, "wrong code": wrongCode} {
		if !errors.Is(err, ErrInvalidCredentials) || err.Error() != ErrInvalidCredentials.Error() {
			t.Errorf("%s: got %v, want ErrInvalidCredentials", name, err)
		}
	}
}

func TestAdminLogin_DBError(t *testing.T) {
	keys := jwttest.NewPair(t)
	adminRepo := testutil.NewMockAdminRepository()
	adminRepo.FindByEmailFn = func(ctx context.Context, email string) (*entity.Admin, error) {
		return nil, errors.New("db disconnect")
	}
	svc := newTestAuthService(nil, adminRepo, nil, nil, keys)

	_, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{
		Email:    "admin@zentrix.com",
		Password: "password",
	})
	if !errors.Is(err, ErrDBError) {
		t.Fatalf("expected ErrDBError, got %v", err)
	}
}

func TestAdminLogin_AccountLocked(t *testing.T) {
	keys := jwttest.NewPair(t)
	a := newTOTPAdmin(t, entity.AdminStatusDisabled)
	svc, adminRepo := a.service(t, keys)
	adminRepo.FindByEmailFn = func(ctx context.Context, email string) (*entity.Admin, error) {
		return a.admin, nil
	}

	_, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{
		Email: a.admin.Email, Password: a.password, TotpCode: a.code(),
	})
	if !errors.Is(err, ErrAccountLocked) {
		t.Fatalf("expected ErrAccountLocked, got %v", err)
	}

	// Without valid credentials the locked state is not revealed.
	_, err = svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{Email: a.admin.Email, Password: "nope"})
	if !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}
}

func TestAdminLogin_JWTFailure(t *testing.T) {
	keys := jwttest.NewPair(t)
	a := newTOTPAdmin(t, entity.AdminStatusActive)
	// Verifier lacks the private key, so signing returns ErrCannotSign.
	svc := newTestAuthServiceWithCipher(nil, testutil.NewMockAdminRepository(a.admin), nil, nil, a.cipher, keys.Verifier)

	_, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{
		Email: a.admin.Email, Password: a.password, TotpCode: a.code(),
	})
	if !errors.Is(err, ErrInternal) {
		t.Fatalf("expected ErrInternal, got %v", err)
	}
}

func TestLogin_LegacyNeverIssuesTokens(t *testing.T) {
	keys := jwttest.NewPair(t)
	admin := &entity.Admin{
		ID:           uuid.New(),
		Email:        "admin@zentrix.com",
		PasswordHash: hashPassword(t, "AdminPassword123!"),
		Role:         entity.AdminRoleSuperAdmin,
		Status:       entity.AdminStatusActive,
	}
	user := &entity.User{ID: 1, Email: "trader@zentrix.com", Status: entity.UserStatusActive}
	svc := newTestAuthService(testutil.NewMockUserRepository(user), testutil.NewMockAdminRepository(admin), nil, nil, keys,
		WithAllowMissingAdminTOTP(true))

	for _, req := range []*dto.LoginRequest{
		{Email: "admin@zentrix.com", Password: "AdminPassword123!"},
		{Email: "trader@zentrix.com", Password: "anypassword"},
		{Email: "ghost@zentrix.com", Password: "anypassword"},
	} {
		res, err := svc.Login(context.Background(), req)
		if !errors.Is(err, ErrLegacyLoginDisabled) || res != nil {
			t.Errorf("%s: got %+v, %v; want ErrLegacyLoginDisabled", req.Email, res, err)
		}
	}
}

func TestGetProfile_Success(t *testing.T) {
	keys := jwttest.NewPair(t)
	user := &entity.User{
		ID:            42,
		Email:         "user42@zentrix.com",
		Name:          "Profile User",
		EmailVerified: true,
		Status:        entity.UserStatusActive,
	}
	userRepo := testutil.NewMockUserRepository(user)
	member := &entity.TenantUser{ID: uuid.New(), TenantID: exness, UserID: 42, DisplayName: "Name At Exness"}
	svc := newTestAuthService(userRepo, nil, nil, testutil.NewMockTenantUserRepository(member), keys)

	if res, err := svc.GetProfile(context.Background(), 42); err != nil || res.Name != "" {
		t.Fatalf("shared name returned without a membership: %+v, %v", res, err)
	}
	res, err := svc.GetProfile(context.Background(), 42, &member.ID)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if res == nil {
		t.Fatal("expected non-nil response")
	}
	if res.ID != 42 {
		t.Fatalf("expected ID 42, got %d", res.ID)
	}
	if res.Email != "user42@zentrix.com" {
		t.Fatalf("expected email user42@zentrix.com, got %s", res.Email)
	}
	if res.Name != "Name At Exness" {
		t.Fatalf("expected the membership's name, got %s", res.Name)
	}
	if !res.EmailVerified {
		t.Fatal("expected EmailVerified to be true")
	}
	if res.Status != entity.UserStatusActive {
		t.Fatalf("expected status %s, got %s", entity.UserStatusActive, res.Status)
	}
}

func TestGetProfile_UserNotFound(t *testing.T) {
	keys := jwttest.NewPair(t)
	userRepo := testutil.NewMockUserRepository()
	svc := newTestAuthService(userRepo, nil, nil, nil, keys)

	_, err := svc.GetProfile(context.Background(), 9999)
	if !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound, got %v", err)
	}
}

func TestGetProfile_DBError(t *testing.T) {
	keys := jwttest.NewPair(t)
	userRepo := testutil.NewMockUserRepository()
	userRepo.FindByIDFn = func(ctx context.Context, id uint64) (*entity.User, error) {
		return nil, errors.New("db disconnect")
	}
	svc := newTestAuthService(userRepo, nil, nil, nil, keys)

	_, err := svc.GetProfile(context.Background(), 42)
	if !errors.Is(err, ErrDBError) {
		t.Fatalf("expected ErrDBError, got %v", err)
	}
}

func TestAdminLogin_BruteForceThrottling(t *testing.T) {
	keys := jwttest.NewPair(t)
	a := newTOTPAdmin(t, entity.AdminStatusActive)
	svc, _ := a.service(t, keys)

	for i := 0; i < adminMaxFailedAttempts; i++ {
		_, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{
			Email: a.admin.Email, Password: "WrongPassword!", TotpCode: a.code(),
		})
		if !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("attempt %d: got %v, want ErrInvalidCredentials", i+1, err)
		}
	}

	// Even valid credentials must now be blocked until lockout expires.
	_, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{
		Email: a.admin.Email, Password: a.password, TotpCode: a.code(),
	})
	var throttled *ThrottledError
	if !errors.As(err, &throttled) || throttled.RetryAfter <= 0 || throttled.RetryAfter > adminLockoutDuration {
		t.Fatalf("throttled attempt: got %v, want ThrottledError", err)
	}
}
