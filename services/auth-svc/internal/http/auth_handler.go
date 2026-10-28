package http

import (
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	_const "github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/const"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/service"
)

// AuthHandler handles HTTP endpoints for authentication.
type AuthHandler struct {
	logger      logger.Logger
	authService service.AuthService
}

// NewAuthHandler constructs an AuthHandler.
func NewAuthHandler(log logger.Logger, authService service.AuthService) *AuthHandler {
	return &AuthHandler{
		logger:      log,
		authService: authService,
	}
}

// Login godoc
// @Summary Legacy Login (User/Admin)
// @Description Deprecated login endpoint. Admins will be authenticated; normal users must use SSO.
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body dto.LoginRequest true "Login Credentials"
// @Success 200 {object} response.ResponseModel "Login success"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Router /auth/login [post]
func (h *AuthHandler) Login(ctx *fiber.Ctx) error {
	var req dto.LoginRequest
	if err := ctx.BodyParser(&req); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	req.Email = strings.TrimSpace(strings.ToLower(req.Email))
	if req.Email == "" || req.Password == "" {
		return response.BadRequest(ctx, "email and password are required")
	}

	req.IPAddress = middleware.GetIPAddress(ctx)
	req.UserAgent = middleware.GetUserAgent(ctx)

	result, err := h.authService.Login(ctx.UserContext(), &req)
	if err != nil {
		h.logger.Warn("login failed", logger.Error(err), logger.String("email", req.Email))
		return mapAuthError(ctx, err)
	}

	return response.Success(ctx, fiber.StatusOK, _const.CodeSuccess.Message(), result)
}

// AdminLogin godoc
// @Summary Internal Admin Login with 2FA
// @Description Authenticates system administrators and operators.
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body dto.AdminLoginRequest true "Admin Credentials"
// @Success 200 {object} response.ResponseModel "Admin login success"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Router /auth/admin/login [post]
func (h *AuthHandler) AdminLogin(ctx *fiber.Ctx) error {
	var req dto.AdminLoginRequest
	if err := ctx.BodyParser(&req); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	req.Email = strings.TrimSpace(strings.ToLower(req.Email))
	if req.Email == "" || req.Password == "" {
		return response.BadRequest(ctx, "email and password are required")
	}

	req.IPAddress = middleware.GetIPAddress(ctx)
	req.UserAgent = middleware.GetUserAgent(ctx)

	result, err := h.authService.AdminLogin(ctx.UserContext(), &req)
	if err != nil {
		h.logger.Warn("admin login failed", logger.Error(err), logger.String("email", req.Email))
		return mapAuthError(ctx, err)
	}

	return response.Success(ctx, fiber.StatusOK, _const.CodeSuccess.Message(), result)
}

// SSOAuthorize godoc
// @Summary Start Broker SSO / OIDC Login
// @Description Returns the broker authorization URL (Authorization Code + PKCE) and an encrypted login ticket. Redirect the browser to authorization_url and keep login_ticket until the callback.
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body dto.SSOAuthorizeRequest true "Tenant and frontend callback URL"
// @Success 200 {object} response.ResponseModel "Authorization URL created"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /auth/sso/authorize [post]
func (h *AuthHandler) SSOAuthorize(ctx *fiber.Ctx) error {
	var req dto.SSOAuthorizeRequest
	if err := ctx.BodyParser(&req); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	req.TenantCode = strings.TrimSpace(req.TenantCode)
	req.RedirectURI = strings.TrimSpace(req.RedirectURI)
	if req.TenantCode == "" || req.RedirectURI == "" {
		return response.BadRequest(ctx, "tenant_code and redirect_uri are required")
	}

	result, err := h.authService.SSOAuthorize(ctx.UserContext(), &req)
	if err != nil {
		return mapAuthError(ctx, err)
	}

	return response.Success(ctx, fiber.StatusOK, _const.CodeSuccess.Message(), result)
}

// SSOLogin godoc
// @Summary Complete Broker SSO / OIDC Login
// @Description Exchanges the authorization code returned by the broker. The user is identified from the verified id_token only.
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body dto.SSOLoginRequest true "Code, state and login ticket from the SSO redirect"
// @Success 200 {object} response.ResponseModel "SSO login success"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 401 {object} response.ResponseModel "SSO verification failed"
// @Router /auth/sso/callback [post]
func (h *AuthHandler) SSOLogin(ctx *fiber.Ctx) error {
	var req dto.SSOLoginRequest
	if err := ctx.BodyParser(&req); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	req.TenantCode = strings.TrimSpace(req.TenantCode)
	if req.TenantCode == "" || req.Code == "" || req.State == "" || req.LoginTicket == "" {
		return response.BadRequest(ctx, "tenant_code, code, state and login_ticket are required")
	}

	result, err := h.authService.SSOLogin(ctx.UserContext(), &req)
	if err != nil {
		return mapAuthError(ctx, err)
	}

	return response.Success(ctx, fiber.StatusOK, _const.CodeSuccess.Message(), result)
}

// RefreshToken godoc
// @Summary Refresh Access Token
// @Description Exchanges a user or admin refresh token for a new token pair. Account, membership and tenant status and the F0/F1/F2 role are re-read from the database.
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body dto.RefreshTokenRequest true "Refresh token"
// @Success 200 {object} response.ResponseModel "New token pair"
// @Failure 401 {object} response.ResponseModel "Invalid or expired refresh token"
// @Failure 403 {object} response.ResponseModel "Account locked"
// @Router /auth/token/refresh [post]
func (h *AuthHandler) RefreshToken(ctx *fiber.Ctx) error {
	var req dto.RefreshTokenRequest
	if err := ctx.BodyParser(&req); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	req.RefreshToken = strings.TrimSpace(req.RefreshToken)
	if req.RefreshToken == "" {
		return response.BadRequest(ctx, "refresh_token is required")
	}

	result, err := h.authService.RefreshToken(ctx.UserContext(), &req)
	if err != nil {
		return mapAuthError(ctx, err)
	}

	return response.Success(ctx, fiber.StatusOK, _const.CodeSuccess.Message(), result)
}

// GetProfile godoc
// @Summary Get Current Authenticated User Profile
// @Description Retrieves profile information of the authenticated user from JWT token.
// @Tags Auth
// @Produce json
// @Security BearerAuth
// @Success 200 {object} response.ResponseModel "Profile retrieved"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Router /auth/me [get]
func (h *AuthHandler) GetProfile(ctx *fiber.Ctx) error {
	userID, ok := middleware.GetUserID(ctx.UserContext())
	if !ok {
		if id, exists := ctx.Locals("userID").(uint); exists {
			userID = id
			ok = true
		}
	}
	if !ok || userID == 0 {
		return response.Unauthorized(ctx, _const.CodeUnauthorized.Message())
	}

	profile, err := h.authService.GetProfile(ctx.UserContext(), userID)
	if err != nil {
		h.logger.Warn("get profile failed", logger.Error(err), logger.UserID(strconv.FormatUint(uint64(userID), 10)))
		return mapAuthError(ctx, err)
	}

	return response.Success(ctx, fiber.StatusOK, _const.CodeSuccess.Message(), profile)
}

func mapAuthError(ctx *fiber.Ctx, err error) error {
	msg := err.Error()
	switch msg {
	case _const.CodeWrongPassword.Message(),
		_const.CodeUserNotFound.Message():
		return response.Unauthorized(ctx, msg)
	case _const.CodeUserNotActivated.Message(),
		_const.CodeLockingAccount.Message(),
		_const.CodeSSOEmailRequired.Message(),
		_const.CodeSSOEmailNotVerified.Message():
		return response.Error(ctx, fiber.StatusForbidden, msg, err)
	case _const.CodeSSOFailed.Message(),
		_const.CodeUnauthorized.Message():
		return response.Unauthorized(ctx, msg)
	case _const.CodeSSOConflict.Message():
		return response.Error(ctx, fiber.StatusConflict, msg, err)
	case _const.CodeSSOProviderError.Message():
		return response.Error(ctx, fiber.StatusBadGateway, msg, err)
	case _const.CodeDBError.Message(),
		_const.CodeInternalError.Message():
		return response.InternalError(ctx, msg, err)
	default:
		return response.Error(ctx, fiber.StatusBadRequest, msg, err)
	}
}
