//go:build wireinject
// +build wireinject

package di

import (
	"github.com/google/wire"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/config"
)

// Chạy: go run github.com/google/wire/cmd/wire@latest gen ./internal/di/
func InitializeApp(cfg *config.Config) (*App, func(), error) {
	wire.Build(
		InfrastructureSet,
		RepositorySet,
		ServiceSet,
		ControllerSet,
		NewApp,
	)
	return nil, nil, nil
}
