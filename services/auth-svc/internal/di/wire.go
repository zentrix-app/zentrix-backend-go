//go:build wireinject
// +build wireinject

package di

import (
	"github.com/google/wire"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/config"
)

// Chạy: go run github.com/google/wire/cmd/wire@latest gen ./internal/di/
func InitializeApp(cfg *config.Config) (*App, func(), error) {
	wire.Build(
		InfrastructureSet,
		RepositorySet,
		LogicSet,
		ServiceSet,
		ControllerSet,
		NewApp,
	)
	return nil, nil, nil
}
