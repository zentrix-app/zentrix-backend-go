// +build wireinject
package di

import (
	"github.com/google/wire"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/config"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/logic"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/service"
)

// Chạy: wire gen ./internal/di/...
func InitializeApp(cfg *config.Config) (*App, func(), error) {
	wire.Build(
		// --- Infrastructure ---
		// provideLogger, provideAppLogger, provideDatabase,
		// provideRedisClient, provideKafkaProducer, provideEmailConfig, provideFiberApp
		InfrastructureSet,

		// --- Repository ---
		// NewUserRepository, NewUserRoleRepository, NewUserPermissionRepository,
		// NewEmailRepository, NewRedisRepository
		RepositorySet,

		// --- Logic (EmailLogic after because AuthLogic depends on EmailService) ---
		ProvideEmailLogic, // logic.NewEmailLogic

		// --- Service ---
		ProvideEmailService, // service.NewEmailServiceWithLogic

		// Binding: AuthLogic use logic.EmailServiceInterface
		wire.Bind(new(logic.EmailServiceInterface), new(service.EmailService)),

		// --- AuthLogic
		ProvideAuthLogic,   // logic.NewAuthLogic
		ProvideAuthService, // service.NewAuthService

		// -- Workspace
		ProvideWorkspaceLogic,
		ProvideWorkspaceService,

		// -- Member
		ProvideMemberLogic,
		ProvideMemberService,

		// -- RBAC
		ProvideRBACLogic,
		ProvideRBACService,

		// -- Invitation
		ProvideInvitationLogic,
		ProvideInvitationService,

		// --- Controller ---
		// NewAuthController, NewEmailController, provideControllers
		ControllerSet,

		// --- App ---
		NewApp,
	)
	return nil, nil, nil
}
