package model

// ResponseModel represents the standard API response structure
type ResponseModel struct {
	StatusCode int         `json:"status_code"`
	Message    string      `json:"message"`
	Error      *string     `json:"error,omitempty"`
	Data       interface{} `json:"data,omitempty"`
}

type ResponsePaginationModel struct {
	StatusCode int         `json:"status_code"`
	Message    string      `json:"message"`
	Error      *string     `json:"error,omitempty"`
	Pagination Pagination  `json:"pagination"`
	Data       interface{} `json:"data,omitempty"`
}

type Pagination struct {
	Limit  int   `json:"limit"`
	Offset int   `json:"offset"`
	Total  int64 `json:"total"`
}

type AccessTokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
}

type RefreshTokenRequest struct {
	RefreshToken string `json:"refresh_token" validate:"required"`
}
