package logic

import (
	"context"
	"errors"

	_const "github.com/khuongphamduyme-commits/go-core/auth-svc/internal/const"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/domain/repository"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/model"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/util"
	"golang.org/x/crypto/bcrypt"
)

type authLogic struct {
	userRepo repository.UserRepository
	logger   util.Logger
}

// NewAuthLogic constructs AuthLogicInterface.
func NewAuthLogic(userRepo repository.UserRepository, logger util.Logger) AuthLogicInterface {
	return &authLogic{
		userRepo: userRepo,
		logger:   logger,
	}
}

func (l *authLogic) Login(ctx context.Context, req *model.LoginRequest) (*model.LoginResponse, error) {
	user, err := l.userRepo.FindByEmail(ctx, req.Email)
	if err != nil {
		if errors.Is(err, repository.ErrUserNotFound) {
			return nil, errors.New(_const.CodeUserNotFound.Message())
		}
		l.logger.Error("find user by email failed", util.Error(err))
		return nil, errors.New(_const.CodeDBError.Message())
	}

	if !user.IsActive {
		return nil, errors.New(_const.CodeLockingAccount.Message())
	}
	if !user.IsVerified {
		return nil, errors.New(_const.CodeUserNotActivated.Message())
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.Password)); err != nil {
		return nil, errors.New(_const.CodeWrongPassword.Message())
	}

	accessToken, err := util.GenerateAccessToken(user.ID)
	if err != nil {
		l.logger.Error("generate access token failed", util.Error(err))
		return nil, errors.New(_const.CodeInternalError.Message())
	}
	refreshToken, err := util.GenerateRefreshToken(user.ID)
	if err != nil {
		l.logger.Error("generate refresh token failed", util.Error(err))
		return nil, errors.New(_const.CodeInternalError.Message())
	}

	return &model.LoginResponse{
		Status:       true,
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
	}, nil
}

func (l *authLogic) GetProfile(ctx context.Context, userID uint) (*model.GetProfileResponse, error) {
	user, err := l.userRepo.FindByID(ctx, userID)
	if err != nil {
		if errors.Is(err, repository.ErrUserNotFound) {
			return nil, errors.New(_const.CodeUserNotFound.Message())
		}
		l.logger.Error("find user by id failed", util.Error(err))
		return nil, errors.New(_const.CodeDBError.Message())
	}

	return &model.GetProfileResponse{
		ID:        user.ID,
		Email:     user.Email,
		Username:  user.Username,
		FirstName: user.FirstName,
		LastName:  user.LastName,
		Phone:     user.Phone,
		AvatarURL: user.AvatarURL,
		IsActive:  user.IsActive,
	}, nil
}
