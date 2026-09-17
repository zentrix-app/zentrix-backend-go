package util

import (
	"regexp"
	"strings"

	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/domain/entity"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/model"
)

func ConvertWorkspaceSlug(name string) string {
	// "example name" -> "example-name"
	// 1. Lowercase
	name = strings.ToLower(name)
	// 2. Replace one or more spaces with a single hyphen
	re := regexp.MustCompile(`\s+`)
	name = re.ReplaceAllString(name, "-")
	return name
}

func ToWorkspaceResponse(w *entity.Workspace) model.WorkspaceResponse {
	if w == nil {
		return model.WorkspaceResponse{}
	}

	return model.WorkspaceResponse{
		WorkspaceID: w.ID,
		Slug:        w.Slug,
		Name:        w.Name,
		CreatedAt:   w.CreatedAt,
	}
}

func ToWorkspaceResponses(workspaces []entity.Workspace) []model.WorkspaceResponse {
	responses := make([]model.WorkspaceResponse, len(workspaces))

	for i, w := range workspaces {
		responses[i] = ToWorkspaceResponse(&w)
	}

	return responses
}

func ToMemberResponse(m *entity.Member) model.MemberResponse {
	if m == nil {
		return model.MemberResponse{}
	}

	return model.MemberResponse{
		UserID: m.UserID,
		RoleID: m.RoleID,
		JoinAt: m.CreatedAt,
	}
}

func ToMemberResponses(members []entity.Member) []model.MemberResponse {
	responses := make([]model.MemberResponse, len(members))

	for i, m := range members {
		responses[i] = ToMemberResponse(&m)
	}

	return responses
}

func ToPermissionResponse(p *entity.Permission) model.PermissionResponse {
	if p == nil {
		return model.PermissionResponse{}
	}

	return model.PermissionResponse{
		ID:   p.ID,
		Name: p.Name,
		Code: p.Code,
	}
}

func ToPermissionResponses(permissions []entity.Permission) []model.PermissionResponse {
	responses := make([]model.PermissionResponse, len(permissions))

	for i, p := range permissions {
		responses[i] = ToPermissionResponse(&p)
	}

	return responses
}

func ToRoleResponse(r *entity.Role) model.RoleResponse {
	if r == nil {
		return model.RoleResponse{}
	}

	return model.RoleResponse{
		ID:   r.ID,
		Name: r.Name,
	}
}

func ToRoleResponses(roles []entity.Role) []model.RoleResponse {
	responses := make([]model.RoleResponse, len(roles))

	for i, r := range roles {
		responses[i] = ToRoleResponse(&r)
	}

	return responses
}
