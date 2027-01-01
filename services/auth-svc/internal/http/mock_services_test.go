package http

import (
	"context"
	"io"
	"net/http/httptest"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/service"
)

var _ service.AuthService = (*mockAuthService)(nil)

type mockAuthService struct {
	adminLoginFn   func(ctx context.Context, req *dto.AdminLoginRequest) (*dto.AdminLoginResponse, error)
	ssoAuthorizeFn func(ctx context.Context, req *dto.SSOAuthorizeRequest) (*dto.SSOAuthorizeResponse, error)
	ssoLoginFn     func(ctx context.Context, req *dto.SSOLoginRequest) (*dto.SSOLoginResponse, error)
	refreshTokenFn func(ctx context.Context, req *dto.RefreshTokenRequest) (*dto.RefreshTokenResponse, error)
	logoutFn       func(ctx context.Context, req *dto.LogoutRequest) error
	loginFn        func(ctx context.Context, req *dto.LoginRequest) (*dto.LoginResponse, error)
	getProfileFn   func(ctx context.Context, userID uint) (*dto.GetProfileResponse, error)
}

func (m *mockAuthService) AdminLoginMethod() dto.AdminLoginMethod { return dto.AdminLoginEmailCode }

func (m *mockAuthService) RequestAdminLoginCode(context.Context, *dto.AdminLoginCodeRequest) (*dto.AdminLoginCodeResponse, error) {
	return &dto.AdminLoginCodeResponse{}, nil
}

func (m *mockAuthService) VerifyAdminLoginCode(context.Context, *dto.AdminLoginVerifyRequest) (*dto.AdminLoginResponse, error) {
	return nil, service.ErrLoginCodeEnded
}

func (m *mockAuthService) AdminLogin(ctx context.Context, req *dto.AdminLoginRequest) (*dto.AdminLoginResponse, error) {
	if m.adminLoginFn != nil {
		return m.adminLoginFn(ctx, req)
	}
	return &dto.AdminLoginResponse{
		Status:       true,
		AdminID:      uuid.New(),
		Role:         "OPERATOR",
		AccessToken:  "mock-admin-access-token",
		RefreshToken: "mock-admin-refresh-token",
	}, nil
}

func (m *mockAuthService) SSOAuthorize(ctx context.Context, req *dto.SSOAuthorizeRequest) (*dto.SSOAuthorizeResponse, error) {
	if m.ssoAuthorizeFn != nil {
		return m.ssoAuthorizeFn(ctx, req)
	}
	return &dto.SSOAuthorizeResponse{
		AuthorizationURL: "https://broker.example.com/oauth/authorize?client_id=123",
		LoginTicket:      "mock-login-ticket",
	}, nil
}

func (m *mockAuthService) SSOLogin(ctx context.Context, req *dto.SSOLoginRequest) (*dto.SSOLoginResponse, error) {
	if m.ssoLoginFn != nil {
		return m.ssoLoginFn(ctx, req)
	}
	return &dto.SSOLoginResponse{
		Status:       true,
		UserID:       101,
		Email:        "trader@example.com",
		TenantID:     uuid.New(),
		TenantUserID: uuid.New(),
		AccessToken:  "mock-user-access-token",
		RefreshToken: "mock-user-refresh-token",
	}, nil
}

func (m *mockAuthService) RefreshToken(ctx context.Context, req *dto.RefreshTokenRequest) (*dto.RefreshTokenResponse, error) {
	if m.refreshTokenFn != nil {
		return m.refreshTokenFn(ctx, req)
	}
	return &dto.RefreshTokenResponse{
		Status:       true,
		AccessToken:  "new-access-token",
		RefreshToken: "new-refresh-token",
	}, nil
}

func (m *mockAuthService) Logout(ctx context.Context, req *dto.LogoutRequest) error {
	if m.logoutFn != nil {
		return m.logoutFn(ctx, req)
	}
	return nil
}

func (m *mockAuthService) Login(ctx context.Context, req *dto.LoginRequest) (*dto.LoginResponse, error) {
	if m.loginFn != nil {
		return m.loginFn(ctx, req)
	}
	return &dto.LoginResponse{
		Status:       true,
		AccessToken:  "legacy-access-token",
		RefreshToken: "legacy-refresh-token",
	}, nil
}

func (m *mockAuthService) GetProfile(ctx context.Context, userID uint, tenantUserID ...*uuid.UUID) (*dto.GetProfileResponse, error) {
	if m.getProfileFn != nil {
		return m.getProfileFn(ctx, userID)
	}
	return &dto.GetProfileResponse{
		ID:            uint64(userID),
		Email:         "trader@example.com",
		Name:          "Trader One",
		EmailVerified: true,
		Status:        "ACTIVE",
	}, nil
}

func newTestLogger() logger.Logger {
	return logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{Level: "error", Stdout: false}))
}

func newTestContext(method, path string, body io.Reader) (echo.Context, *httptest.ResponseRecorder) {
	e := echo.New()
	req := httptest.NewRequest(method, path, body)
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	return c, rec
}
