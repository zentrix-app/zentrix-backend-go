package auth

import (
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/util"
)

type AuthController struct {
	// Add any dependencies you need here, e.g., services, repositories, etc.
	logger util.Logger
}

func NewAuthController(logger util.Logger) AuthControllerInterface {
	// Add any dependencies you need here, e.g., services, repositories, etc.
	return &AuthController{
		logger: logger,
	}
}
