package model

type PermissionListRequest struct {
	Limit     int    `query:"limit"`
	Offset    int    `query:"offset"`
	IPAddress string `json:"-"`
	UserAgent string `json:"-"`
}

type RoleListRequest struct {
	Limit     int    `query:"limit"`
	Offset    int    `query:"offset"`
	IPAddress string `json:"-"`
	UserAgent string `json:"-"`
}

type RoleResponse struct {
	ID   uint   `json:"id"`
	Name string `json:"name"`
}

type PermissionResponse struct {
	ID   uint   `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
}

type PermissionListResponse struct {
	Items      []PermissionResponse `json:"items"`
	Pagination Pagination           `json:"pagination"`
}

type RoleListResponse struct {
	Items      []RoleResponse `json:"items"`
	Pagination Pagination     `json:"pagination"`
}

type UpdateRolePermissionsRequest struct {
	RoleID        uint   `json:"-"`
	PermissionIDs []uint `json:"permission_ids"`
	IPAddress     string `json:"-"`
	UserAgent     string `json:"-"`
}
