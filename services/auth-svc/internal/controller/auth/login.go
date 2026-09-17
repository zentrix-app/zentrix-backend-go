package auth

import (
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v2"
	_const "github.com/khuongphamduyme-commits/go-core/auth-svc/internal/const"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/middleware"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/model"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/util"
)

// Login handles POST /api/v1/auth/login
func (c *AuthController) Login(ctx *fiber.Ctx) error {
	var req model.LoginRequest
	if err := ctx.BodyParser(&req); err != nil {
		return util.ValidationErrorResponse(ctx, "invalid request body")
	}

	req.Email = strings.TrimSpace(strings.ToLower(req.Email))
	if req.Email == "" || req.Password == "" {
		return util.ValidationErrorResponse(ctx, "email and password are required")
	}

	req.IPAddress = middleware.GetIPAddress(ctx)
	req.UserAgent = middleware.GetUserAgent(ctx)

	result, err := c.authService.Login(ctx.UserContext(), &req)
	if err != nil {
		c.logger.Warn("login failed", util.Error(err), util.String("email", req.Email))
		return mapAuthError(ctx, err)
	}

	return util.SuccessResponse(ctx, fiber.StatusOK, _const.CodeSuccess.Message(), result)
}

// GetProfile handles GET /api/v1/auth/me (requires AuthMiddleware).
func (c *AuthController) GetProfile(ctx *fiber.Ctx) error {
	userID, ok := util.GetUserID(ctx.UserContext())
	if !ok {
		if id, exists := ctx.Locals("userID").(uint); exists {
			userID = id
			ok = true
		}
	}
	if !ok || userID == 0 {
		return util.UnauthorizedResponse(ctx, _const.CodeUnauthorized.Message())
	}

	profile, err := c.authService.GetProfile(ctx.UserContext(), userID)
	if err != nil {
		c.logger.Warn("get profile failed", util.Error(err), util.UserID(strconv.FormatUint(uint64(userID), 10)))
		return mapAuthError(ctx, err)
	}

	return util.SuccessResponse(ctx, fiber.StatusOK, _const.CodeSuccess.Message(), profile)
}

func mapAuthError(ctx *fiber.Ctx, err error) error {
	msg := err.Error()
	switch msg {
	case _const.CodeWrongPassword.Message(),
		_const.CodeUserNotFound.Message():
		return util.UnauthorizedResponse(ctx, msg)
	case _const.CodeUserNotActivated.Message(),
		_const.CodeLockingAccount.Message():
		return util.ErrorResponse(ctx, fiber.StatusForbidden, msg, err)
	case _const.CodeDBError.Message(),
		_const.CodeInternalError.Message():
		return util.InternalErrorResponse(ctx, msg, err)
	default:
		return util.ErrorResponse(ctx, fiber.StatusBadRequest, msg, err)
	}
}
