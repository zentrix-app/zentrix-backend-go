package _const

import "net/http"

type customCode struct {
	code       int
	message    string
	detail     interface{}
	httpStatus int
}

func (c customCode) Code() int {
	return c.code
}

func (c customCode) Message() string {
	return c.message
}

func (c customCode) HttpStatus() int {
	return c.httpStatus
}

var (
	CodeSuccess          = customCode{code: 200, message: "Success", httpStatus: http.StatusOK}
	CodeUnauthorized     = customCode{code: 401, message: "Unauthorized", httpStatus: http.StatusUnauthorized}
	CodeWrongPassword    = customCode{code: 301, message: "Wrong password", httpStatus: http.StatusBadRequest}
	CodeUserNotFound     = customCode{code: 302, message: "User not found", httpStatus: http.StatusBadRequest}
	CodeUserNotActivated = customCode{code: 303, message: "User is not activated", httpStatus: http.StatusForbidden}
	CodeLockingAccount   = customCode{code: 304, message: "Account is locked", httpStatus: http.StatusForbidden}
	CodeDBError          = customCode{code: 500, message: "Database cannot execute", httpStatus: http.StatusInternalServerError}
	CodeInternalError    = customCode{code: 501, message: "Internal server error", httpStatus: http.StatusInternalServerError}

	CodeSSOTenantNotFound     = customCode{code: 310, message: "Broker not found or SSO not enabled", httpStatus: http.StatusBadRequest}
	CodeSSORedirectNotAllowed = customCode{code: 311, message: "redirect_uri is not allowed", httpStatus: http.StatusBadRequest}
	CodeSSOFailed             = customCode{code: 312, message: "SSO login failed, please try again", httpStatus: http.StatusUnauthorized}
	CodeSSOEmailRequired      = customCode{code: 313, message: "Broker did not provide an email address", httpStatus: http.StatusForbidden}
	CodeSSOEmailNotVerified   = customCode{code: 314, message: "Email is not verified by the broker", httpStatus: http.StatusForbidden}
	CodeSSOConflict           = customCode{code: 315, message: "Account is already linked to another broker identity", httpStatus: http.StatusConflict}
	CodeSSOProviderError      = customCode{code: 316, message: "Broker SSO is unavailable", httpStatus: http.StatusBadGateway}
)
