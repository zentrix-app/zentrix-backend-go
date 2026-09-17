package util

import "github.com/gofiber/fiber/v2"

func GetPathParamID(c *fiber.Ctx, key string) (int, error) {
	id, err := c.ParamsInt(key)
	if err != nil || id <= 0 {
		return 0, ValidationErrorResponse(c, "invalid workspace/member id")
	}
	return id, nil
}

func GetPathParamToken(c *fiber.Ctx, key string) (string, error) {
	token := c.Params(key)
	if token == "" {
		return "", ValidationErrorResponse(c, "invalid token")
	}
	return token, nil
}
