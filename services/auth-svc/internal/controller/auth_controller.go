package controller

import (
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/gofiber/fiber/v2"
	_const "github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/const"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
)

// AuthController handles HTTP endpoints for authentication.
type AuthController struct {
	logger      logger.Logger
	authService service.AuthService
}

// NewAuthController constructs an AuthController.
func NewAuthController(log logger.Logger, authService service.AuthService) *AuthController {
	return &AuthController{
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
func (c *AuthController) Login(ctx *fiber.Ctx) error {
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

	result, err := c.authService.Login(ctx.UserContext(), &req)
	if err != nil {
		c.logger.Warn("login failed", logger.Error(err), logger.String("email", req.Email))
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
func (c *AuthController) AdminLogin(ctx *fiber.Ctx) error {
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

	result, err := c.authService.AdminLogin(ctx.UserContext(), &req)
	if err != nil {
		c.logger.Warn("admin login failed", logger.Error(err), logger.String("email", req.Email))
		return mapAuthError(ctx, err)
	}

	return response.Success(ctx, fiber.StatusOK, _const.CodeSuccess.Message(), result)
}

// SSOLogin godoc
// @Summary Broker SSO / OIDC Login
// @Description Authenticates or provisions traders and IBs via Broker SSO callback.
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body dto.SSOLoginRequest true "SSO Callback Payload"
// @Success 200 {object} response.ResponseModel "SSO login success"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /auth/sso/callback [post]
func (c *AuthController) SSOLogin(ctx *fiber.Ctx) error {
	var req dto.SSOLoginRequest
	if err := ctx.BodyParser(&req); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	req.Email = strings.TrimSpace(strings.ToLower(req.Email))
	if req.Email == "" || req.TenantID == uuid.Nil || req.ExternalUserUUID == "" {
		return response.BadRequest(ctx, "tenant_id, external_user_uuid and email are required")
	}

	result, err := c.authService.SSOLogin(ctx.UserContext(), &req)
	if err != nil {
		c.logger.Warn("sso login failed", logger.Error(err), logger.String("email", req.Email))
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
func (c *AuthController) GetProfile(ctx *fiber.Ctx) error {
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

	profile, err := c.authService.GetProfile(ctx.UserContext(), userID)
	if err != nil {
		c.logger.Warn("get profile failed", logger.Error(err), logger.UserID(strconv.FormatUint(uint64(userID), 10)))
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
		_const.CodeLockingAccount.Message():
		return response.Error(ctx, fiber.StatusForbidden, msg, err)
	case _const.CodeDBError.Message(),
		_const.CodeInternalError.Message():
		return response.InternalError(ctx, msg, err)
	default:
		return response.Error(ctx, fiber.StatusBadRequest, msg, err)
	}
}
