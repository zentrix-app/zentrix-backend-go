package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/sso"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/testutil"
	"go.uber.org/zap"
)

// --- Challenge 1: AdminLogin Boundary Conditions & Fault Injection ---

func TestEmpiricalChallenge_AdminLogin_EmptyPassword(t *testing.T) {
	keys := jwttest.NewPair(t)
	admin := &entity.Admin{
		ID:           uuid.New(),
		Email:        "admin@zentrix.com",
		PasswordHash: hashPassword(t, "SecretPass123!"),
		Role:         entity.AdminRoleSuperAdmin,
		Status:       entity.AdminStatusActive,
	}
	adminRepo := testutil.NewMockAdminRepository(admin)
	svc := newTestAuthService(nil, adminRepo, nil, nil, keys)

	_, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{
		Email:    "admin@zentrix.com",
		Password: "",
	})
	if !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("expected ErrWrongPassword for empty password, got %v", err)
	}
}

func TestEmpiricalChallenge_AdminLogin_CorruptedPasswordHashInDB(t *testing.T) {
	keys := jwttest.NewPair(t)
	admin := &entity.Admin{
		ID:           uuid.New(),
		Email:        "corrupted@zentrix.com",
		PasswordHash: "not-a-valid-bcrypt-hash",
		Role:         entity.AdminRoleSuperAdmin,
		Status:       entity.AdminStatusActive,
	}
	adminRepo := testutil.NewMockAdminRepository(admin)
	svc := newTestAuthService(nil, adminRepo, nil, nil, keys)

	_, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{
		Email:    "corrupted@zentrix.com",
		Password: "Password123!",
	})
	if !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("expected ErrWrongPassword for corrupted password hash, got %v", err)
	}
}

func TestEmpiricalChallenge_AdminLogin_EmptyPasswordHashInDB(t *testing.T) {
	keys := jwttest.NewPair(t)
	admin := &entity.Admin{
		ID:           uuid.New(),
		Email:        "emptyhash@zentrix.com",
		PasswordHash: "",
		Role:         entity.AdminRoleSuperAdmin,
		Status:       entity.AdminStatusActive,
	}
	adminRepo := testutil.NewMockAdminRepository(admin)
	svc := newTestAuthService(nil, adminRepo, nil, nil, keys)

	_, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{
		Email:    "emptyhash@zentrix.com",
		Password: "Password123!",
	})
	if !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("expected ErrWrongPassword for empty DB password hash, got %v", err)
	}
}

func TestEmpiricalChallenge_AdminLogin_NonActiveStatuses(t *testing.T) {
	keys := jwttest.NewPair(t)
	statuses := []string{
		entity.AdminStatusDisabled,
		"SUSPENDED",
		"PENDING",
		"LOCKED",
		"",
	}

	for _, st := range statuses {
		t.Run("status_"+st, func(t *testing.T) {
			admin := &entity.Admin{
				ID:           uuid.New(),
				Email:        "admin_" + st + "@zentrix.com",
				PasswordHash: hashPassword(t, "SecretPass123!"),
				Role:         entity.AdminRoleOperator,
				Status:       st,
			}
			adminRepo := testutil.NewMockAdminRepository(admin)
			// Explicitly return the non-active admin to test service defensive check
			adminRepo.FindByEmailFn = func(ctx context.Context, email string) (*entity.Admin, error) {
				return admin, nil
			}
			svc := newTestAuthService(nil, adminRepo, nil, nil, keys)

			_, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{
				Email:    admin.Email,
				Password: "SecretPass123!",
			})
			if !errors.Is(err, ErrAccountLocked) {
				t.Fatalf("status %q: expected ErrAccountLocked, got %v", st, err)
			}
		})
	}
}

func TestEmpiricalChallenge_AdminLogin_UpdateLastLoginAtFailureIgnored(t *testing.T) {
	keys := jwttest.NewPair(t)
	password := "SecretPass123!"
	admin := &entity.Admin{
		ID:           uuid.New(),
		Email:        "admin@zentrix.com",
		PasswordHash: hashPassword(t, password),
		Role:         entity.AdminRoleSuperAdmin,
		Status:       entity.AdminStatusActive,
	}
	adminRepo := testutil.NewMockAdminRepository(admin)
	adminRepo.UpdateFn = func(ctx context.Context, a *entity.Admin) error {
		return errors.New("transient db update error")
	}
	svc := newTestAuthService(nil, adminRepo, nil, nil, keys)

	res, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{
		Email:    "admin@zentrix.com",
		Password: password,
	})
	if err != nil {
		t.Fatalf("expected login to succeed even if update LastLoginAt fails, got %v", err)
	}
	if res == nil || !res.Status {
		t.Fatal("expected successful login response")
	}
}

func TestEmpiricalChallenge_AdminLogin_FaultInjection_UnexpectedDBError(t *testing.T) {
	keys := jwttest.NewPair(t)
	adminRepo := testutil.NewMockAdminRepository()
	adminRepo.FindByEmailFn = func(ctx context.Context, email string) (*entity.Admin, error) {
		return nil, errors.New("connection pool exhausted")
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

// --- Challenge 2: Login (Legacy / Router Method) Boundary Conditions ---

func TestEmpiricalChallenge_Login_AdminWrongPassword_NoUserRecord(t *testing.T) {
	keys := jwttest.NewPair(t)
	admin := &entity.Admin{
		ID:           uuid.New(),
		Email:        "admin@zentrix.com",
		PasswordHash: hashPassword(t, "CorrectPassword!"),
		Role:         entity.AdminRoleSuperAdmin,
		Status:       entity.AdminStatusActive,
	}
	adminRepo := testutil.NewMockAdminRepository(admin)
	userRepo := testutil.NewMockUserRepository() // no user
	svc := newTestAuthService(userRepo, adminRepo, nil, nil, keys)

	_, err := svc.Login(context.Background(), &dto.LoginRequest{
		Email:    "admin@zentrix.com",
		Password: "WrongPassword!",
	})
	// In Login(): AdminLogin fails with ErrWrongPassword, then userRepo.FindByEmail returns ErrUserNotFound.
	// Login() returns ErrUserNotFound.
	if !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound when admin enters wrong password and no user exists, got %v", err)
	}
}

func TestEmpiricalChallenge_Login_AdminWrongPassword_UserRecordExists(t *testing.T) {
	keys := jwttest.NewPair(t)
	admin := &entity.Admin{
		ID:           uuid.New(),
		Email:        "dual@zentrix.com",
		PasswordHash: hashPassword(t, "AdminPass123!"),
		Role:         entity.AdminRoleSuperAdmin,
		Status:       entity.AdminStatusActive,
	}
	user := &entity.User{
		ID:     10,
		Email:  "dual@zentrix.com",
		Status: entity.UserStatusActive,
	}
	adminRepo := testutil.NewMockAdminRepository(admin)
	userRepo := testutil.NewMockUserRepository(user)
	svc := newTestAuthService(userRepo, adminRepo, nil, nil, keys)

	// Case 1: correct admin password -> logs in as admin
	res, err := svc.Login(context.Background(), &dto.LoginRequest{
		Email:    "dual@zentrix.com",
		Password: "AdminPass123!",
	})
	if err != nil {
		t.Fatalf("expected success with correct admin password, got %v", err)
	}
	if res == nil || res.AccessToken == "" {
		t.Fatal("expected valid access token for admin")
	}

	// Case 2: wrong admin password -> falls through to check userRepo, returns SSO notice
	_, err = svc.Login(context.Background(), &dto.LoginRequest{
		Email:    "dual@zentrix.com",
		Password: "WrongPassword!",
	})
	if err == nil {
		t.Fatal("expected error with wrong admin password")
	}
	expectedMsg := "users must authenticate via broker SSO per user-spec.md Section 2 (users do not have passwords)"
	if !strings.Contains(err.Error(), expectedMsg) {
		t.Fatalf("expected error containing %q, got %q", expectedMsg, err.Error())
	}
}

func TestEmpiricalChallenge_Login_LockedUserRejection(t *testing.T) {
	keys := jwttest.NewPair(t)
	user := &entity.User{
		ID:     11,
		Email:  "locked_user@zentrix.com",
		Status: entity.UserStatusLocked,
	}
	// userRepo.FindByEmail only returns ACTIVE users; locked user returns ErrUserNotFound
	userRepo := testutil.NewMockUserRepository(user)
	adminRepo := testutil.NewMockAdminRepository()
	svc := newTestAuthService(userRepo, adminRepo, nil, nil, keys)

	_, err := svc.Login(context.Background(), &dto.LoginRequest{
		Email:    "locked_user@zentrix.com",
		Password: "anypassword",
	})
	if !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound for locked user login, got %v", err)
	}
}

// --- Challenge 3: GetProfile Boundary Conditions & Fault Injection ---

func TestEmpiricalChallenge_GetProfile_InactiveUser(t *testing.T) {
	keys := jwttest.NewPair(t)
	user := &entity.User{
		ID:     55,
		Email:  "locked@zentrix.com",
		Status: entity.UserStatusLocked,
	}
	userRepo := testutil.NewMockUserRepository(user)
	svc := newTestAuthService(userRepo, nil, nil, nil, keys)

	_, err := svc.GetProfile(context.Background(), 55)
	if !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound for non-active user profile, got %v", err)
	}
}

func TestEmpiricalChallenge_GetProfile_ZeroID(t *testing.T) {
	keys := jwttest.NewPair(t)
	userRepo := testutil.NewMockUserRepository()
	svc := newTestAuthService(userRepo, nil, nil, nil, keys)

	_, err := svc.GetProfile(context.Background(), 0)
	if !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound for ID 0, got %v", err)
	}
}

// --- Challenge 4: RefreshToken Fault Injection & Token Failures ---

func TestEmpiricalChallenge_RefreshToken_User_DBFaults(t *testing.T) {
	faults := []struct {
		name      string
		configure func(f *refreshFixture)
		wantErr   error
	}{
		{
			name: "userRepo FindByIDAnyStatus fails with unexpected error",
			configure: func(f *refreshFixture) {
				f.userRepo.FindByIDAnyStatusFn = func(ctx context.Context, id uint64) (*entity.User, error) {
					return nil, errors.New("db disk failure")
				}
			},
			wantErr: ErrDBError,
		},
		{
			name: "tenantUserRepo FindByID fails with unexpected error",
			configure: func(f *refreshFixture) {
				f.tenantUserRepo.FindByIDFn = func(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error) {
					return nil, errors.New("db network error")
				}
			},
			wantErr: ErrDBError,
		},
		{
			name: "tenantRepo FindByID fails with unexpected error",
			configure: func(f *refreshFixture) {
				f.tenantRepo.FindByIDFn = func(ctx context.Context, id uuid.UUID) (*entity.Tenant, error) {
					return nil, errors.New("db timeout")
				}
			},
			wantErr: ErrDBError,
		},
		{
			name: "membership tenant ID mismatch with token claim",
			configure: func(f *refreshFixture) {
				f.membership.TenantID = uuid.New() // mismatch
				_ = f.tenantUserRepo.Update(context.Background(), f.membership)
			},
			wantErr: ErrUnauthorized,
		},
	}

	for _, fc := range faults {
		t.Run(fc.name, func(t *testing.T) {
			f := newRefreshFixture(t)
			tok := f.userRefresh(t)
			fc.configure(f)
			_, err := f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: tok})
			if !errors.Is(err, fc.wantErr) {
				t.Fatalf("expected error %v, got %v", fc.wantErr, err)
			}
		})
	}
}

func TestEmpiricalChallenge_RefreshToken_Admin_DBFaults(t *testing.T) {
	f := newRefreshFixture(t)
	refresh, _ := f.keys.Signer.GenerateAdminRefreshToken(f.admin.ID.String(), entity.AdminRoleOperator)
	f.adminRepo.FindByIDFn = func(ctx context.Context, id uuid.UUID) (*entity.Admin, error) {
		return nil, errors.New("admin db unreachable")
	}

	_, err := f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: refresh})
	if !errors.Is(err, ErrDBError) {
		t.Fatalf("expected ErrDBError, got %v", err)
	}
}

func TestEmpiricalChallenge_RefreshToken_SigningFailure_User(t *testing.T) {
	f := newRefreshFixture(t)
	tok := f.userRefresh(t)
	// Replace jwtManager with Verifier (cannot sign new tokens)
	f.svc.jwtManager = f.keys.Verifier

	_, err := f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: tok})
	if !errors.Is(err, ErrInternal) {
		t.Fatalf("expected ErrInternal when signer fails, got %v", err)
	}
}

func TestEmpiricalChallenge_RefreshToken_SigningFailure_Admin(t *testing.T) {
	f := newRefreshFixture(t)
	refresh, _ := f.keys.Signer.GenerateAdminRefreshToken(f.admin.ID.String(), entity.AdminRoleOperator)
	// Replace jwtManager with Verifier (cannot sign new tokens)
	f.svc.jwtManager = f.keys.Verifier

	_, err := f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{RefreshToken: refresh})
	if !errors.Is(err, ErrInternal) {
		t.Fatalf("expected ErrInternal when signer fails on admin refresh, got %v", err)
	}
}

// --- Challenge 5: SSO / resolveSSOUser Fault Injection ---

func TestEmpiricalChallenge_SSO_ResolveUser_DBFaults(t *testing.T) {
	t.Run("tenantUserRepo FindByExternalUUID unexpected DB error", func(t *testing.T) {
		userRepo := testutil.NewMockUserRepository()
		tenantRepo := testutil.NewMockTenantRepository()
		tenantUserRepo := testutil.NewMockTenantUserRepository()
		tenantUserRepo.FindByExternalUUIDFn = func(ctx context.Context, tid uuid.UUID, sub string) (*entity.TenantUser, error) {
			return nil, errors.New("unexpected db error")
		}
		svc := newTestService(userRepo, tenantRepo, tenantUserRepo)

		_, _, err := svc.resolveSSOUser(context.Background(), exness,
			&sso.Identity{Subject: "exn-sub", Email: "user@test.com", EmailVerified: true}, true)
		if !errors.Is(err, ErrDBError) {
			t.Fatalf("expected ErrDBError, got %v", err)
		}
	})

	t.Run("userRepo FindByIDAnyStatus unexpected DB error for known membership", func(t *testing.T) {
		userRepo := testutil.NewMockUserRepository()
		userRepo.FindByIDAnyStatusFn = func(ctx context.Context, id uint64) (*entity.User, error) {
			return nil, errors.New("db error")
		}
		tu := &entity.TenantUser{
			ID:               uuid.New(),
			TenantID:         exness,
			ExternalUserUUID: "sub-known",
			UserID:           99,
			Role:             entity.RoleF2,
			Status:           entity.TenantUserStatusActive,
		}
		tenantUserRepo := testutil.NewMockTenantUserRepository(tu)
		svc := newTestService(userRepo, testutil.NewMockTenantRepository(), tenantUserRepo)

		_, _, err := svc.resolveSSOUser(context.Background(), exness,
			&sso.Identity{Subject: "sub-known", Email: "user@test.com", EmailVerified: true}, true)
		if !errors.Is(err, ErrDBError) {
			t.Fatalf("expected ErrDBError, got %v", err)
		}
	})

	t.Run("userRepo FindByEmailAnyStatus unexpected DB error on first login", func(t *testing.T) {
		userRepo := testutil.NewMockUserRepository()
		userRepo.FindByEmailAnyStatusFn = func(ctx context.Context, email string) (*entity.User, error) {
			return nil, errors.New("db error on email lookup")
		}
		tenantUserRepo := testutil.NewMockTenantUserRepository()
		svc := newTestService(userRepo, testutil.NewMockTenantRepository(), tenantUserRepo)

		_, _, err := svc.resolveSSOUser(context.Background(), exness,
			&sso.Identity{Subject: "sub-new", Email: "new@test.com", EmailVerified: true}, true)
		if !errors.Is(err, ErrDBError) {
			t.Fatalf("expected ErrDBError, got %v", err)
		}
	})

	t.Run("tenantUserRepo CreateMembership unexpected DB error", func(t *testing.T) {
		userRepo := testutil.NewMockUserRepository()
		tenantUserRepo := testutil.NewMockTenantUserRepository()
		tenantUserRepo.CreateMembershipFn = func(ctx context.Context, u *entity.User, tu *entity.TenantUser) error {
			return errors.New("fatal transaction failure")
		}
		svc := newTestService(userRepo, testutil.NewMockTenantRepository(), tenantUserRepo)

		_, _, err := svc.resolveSSOUser(context.Background(), exness,
			&sso.Identity{Subject: "sub-new", Email: "new@test.com", EmailVerified: true}, true)
		if !errors.Is(err, ErrDBError) {
			t.Fatalf("expected ErrDBError, got %v", err)
		}
	})
}

// --- Challenge 6: loadSSOTenant Cipher & Configuration Boundary Tests ---

func TestEmpiricalChallenge_LoadSSOTenant_CipherBoundaries(t *testing.T) {
	t.Run("tenant not found maps to ErrSSOTenantNotFound", func(t *testing.T) {
		tenantRepo := testutil.NewMockTenantRepository()
		svc := &authService{
			tenantRepo: tenantRepo,
			logger:     logger.NewZapLogger(zap.NewNop()),
		}
		_, _, err := svc.loadSSOTenant(context.Background(), "nonexistent")
		if !errors.Is(err, ErrSSOTenantNotFound) {
			t.Fatalf("expected ErrSSOTenantNotFound, got %v", err)
		}
	})

	t.Run("tenant DB error maps to ErrDBError", func(t *testing.T) {
		tenantRepo := testutil.NewMockTenantRepository()
		tenantRepo.FindByCodeFn = func(ctx context.Context, code string) (*entity.Tenant, error) {
			return nil, errors.New("tenant db unreachable")
		}
		svc := &authService{
			tenantRepo: tenantRepo,
			logger:     logger.NewZapLogger(zap.NewNop()),
		}
		_, _, err := svc.loadSSOTenant(context.Background(), "exness")
		if !errors.Is(err, ErrDBError) {
			t.Fatalf("expected ErrDBError, got %v", err)
		}
	})

	t.Run("inactive tenant maps to ErrSSOTenantNotFound", func(t *testing.T) {
		tenant := &entity.Tenant{
			ID:          exness,
			Code:        "exness",
			Status:      entity.TenantStatusSuspended,
			SsoIssuer:   "https://broker.com",
			SsoClientID: "client123",
		}
		tenantRepo := testutil.NewMockTenantRepository(tenant)
		svc := &authService{
			tenantRepo: tenantRepo,
			logger:     logger.NewZapLogger(zap.NewNop()),
		}
		_, _, err := svc.loadSSOTenant(context.Background(), "exness")
		if !errors.Is(err, ErrSSOTenantNotFound) {
			t.Fatalf("expected ErrSSOTenantNotFound for inactive tenant, got %v", err)
		}
	})

	t.Run("missing cipher with encrypted secret returns ErrInternal", func(t *testing.T) {
		tenant := &entity.Tenant{
			ID:                 exness,
			Code:               "exness",
			Status:             entity.TenantStatusActive,
			SsoIssuer:          "https://broker.com",
			SsoClientID:        "client123",
			SsoClientSecretEnc: "v1:dummyEncryptedSecret",
		}
		tenantRepo := testutil.NewMockTenantRepository(tenant)
		svc := &authService{
			tenantRepo:   tenantRepo,
			secretCipher: nil, // cipher missing!
			logger:       logger.NewZapLogger(zap.NewNop()),
		}
		_, _, err := svc.loadSSOTenant(context.Background(), "exness")
		if !errors.Is(err, ErrInternal) {
			t.Fatalf("expected ErrInternal when secretCipher is nil, got %v", err)
		}
	})

	t.Run("corrupted ciphertext returns ErrInternal", func(t *testing.T) {
		key := make([]byte, 32)
		for i := range key {
			key[i] = byte(i)
		}
		cipher, err := security.NewCipher(key)
		if err != nil {
			t.Fatal(err)
		}
		tenant := &entity.Tenant{
			ID:                 exness,
			Code:               "exness",
			Status:             entity.TenantStatusActive,
			SsoIssuer:          "https://broker.com",
			SsoClientID:        "client123",
			SsoClientSecretEnc: "v1:corrupted-ciphertext-content",
		}
		tenantRepo := testutil.NewMockTenantRepository(tenant)
		svc := &authService{
			tenantRepo:   tenantRepo,
			secretCipher: cipher,
			logger:       logger.NewZapLogger(zap.NewNop()),
		}
		_, _, err = svc.loadSSOTenant(context.Background(), "exness")
		if !errors.Is(err, ErrInternal) {
			t.Fatalf("expected ErrInternal on ciphertext decryption failure, got %v", err)
		}
	})

	t.Run("valid encrypted secret decrypts cleanly", func(t *testing.T) {
		key := make([]byte, 32)
		for i := range key {
			key[i] = byte(i)
		}
		c, err := security.NewCipher(key)
		if err != nil {
			t.Fatal(err)
		}
		secretPlain := "superSecret123"
		enc, err := c.EncryptWithAAD([]byte(secretPlain), sso.ClientSecretAAD)
		if err != nil {
			t.Fatal(err)
		}
		tenant := &entity.Tenant{
			ID:                 exness,
			Code:               "exness",
			Status:             entity.TenantStatusActive,
			SsoIssuer:          "https://broker.com",
			SsoClientID:        "client123",
			SsoClientSecretEnc: enc,
		}
		tenantRepo := testutil.NewMockTenantRepository(tenant)
		svc := &authService{
			tenantRepo:   tenantRepo,
			secretCipher: c,
			logger:       logger.NewZapLogger(zap.NewNop()),
		}
		_, ssoT, err := svc.loadSSOTenant(context.Background(), "exness")
		if err != nil {
			t.Fatalf("expected clean decryption, got %v", err)
		}
		if ssoT.ClientSecret != secretPlain {
			t.Fatalf("expected client secret %q, got %q", secretPlain, ssoT.ClientSecret)
		}
	})
}

// --- Challenge 7: Concurrency & Race Condition Stress Tests ---

func TestEmpiricalChallenge_AdminLogin_ConcurrentAccess_WithRaceDetector(t *testing.T) {
	keys := jwttest.NewPair(t)
	password := "ConcurrentPass123!"
	admin := &entity.Admin{
		ID:           uuid.New(),
		Email:        "concurrent_admin@zentrix.com",
		PasswordHash: hashPassword(t, password),
		Role:         entity.AdminRoleSuperAdmin,
		Status:       entity.AdminStatusActive,
	}
	adminRepo := testutil.NewMockAdminRepository(admin)
	svc := newTestAuthService(nil, adminRepo, nil, nil, keys)

	const concurrency = 25
	errCh := make(chan error, concurrency)

	for i := 0; i < concurrency; i++ {
		go func() {
			res, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{
				Email:    "concurrent_admin@zentrix.com",
				Password: password,
			})
			if err != nil {
				errCh <- err
				return
			}
			if res == nil || res.AccessToken == "" {
				errCh <- errors.New("empty token returned")
				return
			}
			errCh <- nil
		}()
	}

	for i := 0; i < concurrency; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("concurrent AdminLogin failed: %v", err)
		}
	}
}

func TestEmpiricalChallenge_RefreshToken_ConcurrentAccess_WithRaceDetector(t *testing.T) {
	f := newRefreshFixture(t)
	tok := f.userRefresh(t)

	const concurrency = 25
	errCh := make(chan error, concurrency)

	for i := 0; i < concurrency; i++ {
		go func() {
			res, err := f.svc.RefreshToken(context.Background(), &dto.RefreshTokenRequest{
				RefreshToken: tok,
			})
			if err != nil {
				errCh <- err
				return
			}
			if res == nil || res.AccessToken == "" || res.RefreshToken == "" {
				errCh <- errors.New("empty tokens returned")
				return
			}
			errCh <- nil
		}()
	}

	for i := 0; i < concurrency; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("concurrent RefreshToken failed: %v", err)
		}
	}
}

// --- Challenge 8: Non-ASCII & Unicode Boundary Inputs ---

func TestEmpiricalChallenge_UnicodeAndMalformedInputs(t *testing.T) {
	keys := jwttest.NewPair(t)
	password := "MậtKhẩuBảoMật!@#123"
	admin := &entity.Admin{
		ID:           uuid.New(),
		Email:        "nguyễn.văn.a@zentrix.com",
		PasswordHash: hashPassword(t, password),
		Role:         entity.AdminRoleSuperAdmin,
		Status:       entity.AdminStatusActive,
	}
	adminRepo := testutil.NewMockAdminRepository(admin)
	svc := newTestAuthService(nil, adminRepo, nil, nil, keys)

	// Unicode password check
	res, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{
		Email:    "nguyễn.văn.a@zentrix.com",
		Password: password,
	})
	if err != nil {
		t.Fatalf("expected successful login with unicode password, got %v", err)
	}
	if res == nil || res.AccessToken == "" {
		t.Fatal("expected valid access token")
	}

	// Email case sensitivity test (should match case-insensitively)
	res2, err := svc.AdminLogin(context.Background(), &dto.AdminLoginRequest{
		Email:    "NGUYỄN.VĂN.A@ZENTRIX.COM",
		Password: password,
	})
	if err != nil {
		t.Fatalf("expected case-insensitive email match, got %v", err)
	}
	if res2 == nil || res2.AccessToken == "" {
		t.Fatal("expected valid access token")
	}
}
