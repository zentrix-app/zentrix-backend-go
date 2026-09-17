package auth

import (
	"github.com/gofiber/fiber/v2"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/service"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/util"
)

// AuthControllerInterface defines HTTP handlers for auth endpoints.
type AuthControllerInterface interface {
	Login(ctx *fiber.Ctx) error
	GetProfile(ctx *fiber.Ctx) error
}

type AuthController struct {
	logger      util.Logger
	authService service.AuthServiceInterface
}

// NewAuthController constructs AuthControllerInterface.
func NewAuthController(logger util.Logger, authService service.AuthServiceInterface) AuthControllerInterface {
	return &AuthController{
		logger:      logger,
		authService: authService,
	}
}
