package model

import "time"

type RegisterRequest struct {
	Email     string `json:"email" validate:"required,email"`
	Username  string `json:"username" validate:"required,min=3,max=50"`
	Password  string `json:"password" validate:"required,min=6"`
	FirstName string `json:"first_name" validate:"required"`
	LastName  string `json:"last_name" validate:"required"`
	Phone     string `json:"phone"`
	// IPAddress and UserAgent will be extracted from context via middleware
	IPAddress string `json:"-"`
	UserAgent string `json:"-"`
}

// Login Struct
type LoginRequest struct {
	Email    string `json:"email" validate:"required,email"`
	Password string `json:"password" validate:"required"`
	// IPAddress and UserAgent will be extracted from context via middleware
	IPAddress string `json:"-"`
	UserAgent string `json:"-"`
}

type LoginResponse struct {
	Status       bool   `json:"status"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
}

type UpdateProfileRequest struct {
	FirstName string `json:"first_name" validate:"required"`
	LastName  string `json:"last_name" validate:"required"`
	Phone     string `json:"phone"`
	AvatarURL string `json:"avatar_url"`
	// IPAddress and UserAgent will be extracted from context via middleware
	IPAddress string `json:"-"`
	UserAgent string `json:"-"`
}

type ChangePasswordRequest struct {
	OldPassword string `json:"old_password" validate:"required"`
	NewPassword string `json:"new_password" validate:"required,min=6"`
	// IPAddress and UserAgent will be extracted from context via middleware
	IPAddress string `json:"-"`
	UserAgent string `json:"-"`
}

type ResetPasswordRequest struct {
	Token           string `json:"token" validate:"required"`
	NewPassword     string `json:"new_password" validate:"required,min=6"`
	ConfirmPassword string `json:"confirm_password" validate:"required"`
	// IPAddress and UserAgent will be extracted from context via middleware
	IPAddress string `json:"-"`
	UserAgent string `json:"-"`
}

type VerifyEmailRequest struct {
	Token     string `json:"token" validate:"required"`
	IPAddress string `json:"-"`
	UserAgent string `json:"-"`
}

type UpdateProfileResponse struct {
	Status bool `json:"status"`
}

type GetProfileResponse struct {
	ID        uint   `json:"id"`
	Email     string `json:"email"`
	Username  string `json:"username"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Phone     string `json:"phone"`
	AvatarURL string `json:"avatar_url"`
	IsActive  bool   `json:"is_active"`
}

// Logout struct
type LogoutRequest struct {
	UserID     uint          `json:"user_id"`
	Expiration time.Duration `json:"exp"`
	// IPAddress and UserAgent will be extracted from context via middleware
	IPAddress string `json:"-"`
	UserAgent string `json:"-"`
}

type LogoutResponse struct { // Trả về thông tin kết quả sau khi đăng xuất
	Status  bool   `json:"status"`
	Message string `json:"message"`
}

type UserResponse struct {
	ID       uint   `json:"id"`
	Email    string `json:"email"`
	Username string `json:"username"`
}
