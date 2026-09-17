package auth

import (
	"log"

	"github.com/gofiber/fiber/v2"
	// "github.com/khuongphamduyme-commits/go-core/auth-svc/internal/model"
)

func (c *AuthController) Login(ctx *fiber.Ctx) error {
	log.Println("Login endpoint called")
	// req := model.LoginRequest{}
	// if err := ctx.BodyParser(&req); err != nil {
	// 	// c.l
	// 	return nil;
	// }
	c.logger.Info("Login endpoint called")
	return ctx.JSON(fiber.Map{
		"message": "Login successful",
	})
}
