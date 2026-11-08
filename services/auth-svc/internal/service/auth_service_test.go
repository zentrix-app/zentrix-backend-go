package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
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
	signer := keys.Signer
	return NewAuthService(
		userRepo,
		adminRepo,
		tenantRepo,
		tenantUserRepo,
		nil,
		nil,
		signer,
		logger.NewZapLogger(zap.NewNop()),
	)
}

func TestAdminLogin_Success(t *testing.T) {
	keys := jwttest.NewPair(t)
	password := "ValidPass123!"
	admin := &entity.Admin{
		ID:           uuid.New(),
		Email:        "admin@zentrix.com",
		PasswordHash: hashPassword(t, password),
		Role:         entity.AdminRoleSuperAdmin,
		Status:       entity.AdminStatusActive,
	}
	adminRepo := testutil.NewMockAdminRepository(admin)
	svc := newTestAuthService(nil, adminRepo, nil, nil, keys)

	res, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{
		Email:    "admin@zentrix.com",
		Password: password,
	})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if res == nil {
		t.Fatal("expected non-nil response")
	}
	if !res.Status {
		t.Fatalf("expected res.Status to be true, got %v", res.Status)
	}
	if res.AdminID != admin.ID {
		t.Fatalf("expected admin ID %s, got %s", admin.ID, res.AdminID)
	}
	if res.Role != entity.AdminRoleSuperAdmin {
		t.Fatalf("expected role %s, got %s", entity.AdminRoleSuperAdmin, res.Role)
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

	// Verify last login timestamp was updated in repository
	if len(adminRepo.Rows) == 0 || adminRepo.Rows[0].LastLoginAt == nil {
		t.Fatal("expected admin LastLoginAt to be updated")
	}
}

func TestAdminLogin_NotFound(t *testing.T) {
	keys := jwttest.NewPair(t)
	adminRepo := testutil.NewMockAdminRepository()
	svc := newTestAuthService(nil, adminRepo, nil, nil, keys)

	_, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{
		Email:    "nonexistent@zentrix.com",
		Password: "password",
	})
	if !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound, got %v", err)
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
	password := "SecretPass123!"
	admin := &entity.Admin{
		ID:           uuid.New(),
		Email:        "locked@zentrix.com",
		PasswordHash: hashPassword(t, password),
		Role:         entity.AdminRoleOperator,
		Status:       entity.AdminStatusDisabled,
	}
	adminRepo := testutil.NewMockAdminRepository(admin)
	adminRepo.FindByEmailFn = func(ctx context.Context, email string) (*entity.Admin, error) {
		return admin, nil
	}
	svc := newTestAuthService(nil, adminRepo, nil, nil, keys)

	_, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{
		Email:    "locked@zentrix.com",
		Password: password,
	})
	if !errors.Is(err, ErrAccountLocked) {
		t.Fatalf("expected ErrAccountLocked, got %v", err)
	}
}

func TestAdminLogin_WrongPassword(t *testing.T) {
	keys := jwttest.NewPair(t)
	admin := &entity.Admin{
		ID:           uuid.New(),
		Email:        "admin@zentrix.com",
		PasswordHash: hashPassword(t, "CorrectPassword123!"),
		Role:         entity.AdminRoleOperator,
		Status:       entity.AdminStatusActive,
	}
	adminRepo := testutil.NewMockAdminRepository(admin)
	svc := newTestAuthService(nil, adminRepo, nil, nil, keys)

	_, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{
		Email:    "admin@zentrix.com",
		Password: "WrongPassword!",
	})
	if !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("expected ErrWrongPassword, got %v", err)
	}
}

func TestAdminLogin_JWTFailure(t *testing.T) {
	keys := jwttest.NewPair(t)
	password := "CorrectPassword123!"
	admin := &entity.Admin{
		ID:           uuid.New(),
		Email:        "admin@zentrix.com",
		PasswordHash: hashPassword(t, password),
		Role:         entity.AdminRoleOperator,
		Status:       entity.AdminStatusActive,
	}
	adminRepo := testutil.NewMockAdminRepository(admin)
	// Pass Verifier as JWTManager: it lacks private key so signing returns ErrCannotSign
	svc := NewAuthService(
		testutil.NewMockUserRepository(),
		adminRepo,
		testutil.NewMockTenantRepository(),
		testutil.NewMockTenantUserRepository(),
		nil,
		nil,
		keys.Verifier,
		logger.NewZapLogger(zap.NewNop()),
	)

	_, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{
		Email:    "admin@zentrix.com",
		Password: password,
	})
	if !errors.Is(err, ErrInternal) {
		t.Fatalf("expected ErrInternal, got %v", err)
	}
}

func TestLogin_AsAdmin(t *testing.T) {
	keys := jwttest.NewPair(t)
	password := "AdminPassword123!"
	admin := &entity.Admin{
		ID:           uuid.New(),
		Email:        "admin@zentrix.com",
		PasswordHash: hashPassword(t, password),
		Role:         entity.AdminRoleSuperAdmin,
		Status:       entity.AdminStatusActive,
	}
	adminRepo := testutil.NewMockAdminRepository(admin)
	svc := newTestAuthService(nil, adminRepo, nil, nil, keys)

	res, err := svc.Login(context.Background(), &dto.LoginRequest{
		Email:    "admin@zentrix.com",
		Password: password,
	})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if res == nil {
		t.Fatal("expected non-nil response")
	}
	if !res.Status {
		t.Fatalf("expected res.Status to be true, got %v", res.Status)
	}
	if res.AccessToken == "" || res.RefreshToken == "" {
		t.Fatal("expected access and refresh tokens to be non-empty")
	}
}

func TestLogin_AsUser_Rejection(t *testing.T) {
	keys := jwttest.NewPair(t)
	user := &entity.User{
		ID:     1,
		Email:  "trader@zentrix.com",
		Status: entity.UserStatusActive,
	}
	userRepo := testutil.NewMockUserRepository(user)
	adminRepo := testutil.NewMockAdminRepository()
	svc := newTestAuthService(userRepo, adminRepo, nil, nil, keys)

	_, err := svc.Login(context.Background(), &dto.LoginRequest{
		Email:    "trader@zentrix.com",
		Password: "anypassword",
	})
	if err == nil {
		t.Fatal("expected user password login to be rejected")
	}
	expectedMsg := "users must authenticate via broker SSO per user-spec.md Section 2 (users do not have passwords)"
	if !strings.Contains(err.Error(), expectedMsg) {
		t.Fatalf("expected error message to contain %q, got %q", expectedMsg, err.Error())
	}
}

func TestLogin_NotFound(t *testing.T) {
	keys := jwttest.NewPair(t)
	svc := newTestAuthService(nil, nil, nil, nil, keys)

	_, err := svc.Login(context.Background(), &dto.LoginRequest{
		Email:    "ghost@zentrix.com",
		Password: "anypassword",
	})
	if !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound, got %v", err)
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
	svc := newTestAuthService(userRepo, nil, nil, nil, keys)

	res, err := svc.GetProfile(context.Background(), 42)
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
	if res.Name != "Profile User" {
		t.Fatalf("expected name Profile User, got %s", res.Name)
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
