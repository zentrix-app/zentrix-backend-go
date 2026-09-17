package _const

const (
	EMAIL int = 1
	PHONE int = 2

	TIME_OTP_REGISTER int = 1
	TIME_2FA_REGISTER int = 2
)

const (
	ActivityLogsRegister         = "register"
	ActivityLogsVerifyEmail      = "email_verified"
	ActivityLogsLogin            = "login"
	ActivityUpdateProfile        = "update_profile"
	ActivityChangePassword       = "change_password"
	ActivityRequestPasswordReset = "password_reset_request"
	ActivityResetPassword        = "password_reset"
	ActivityLogout               = "logout"
)

const (
	ActivityLogsCreateWorkspace    = "create_workspace"
	ActivityLogsUpdateWorkspace    = "update_workspace"
	ActivityLogsGetAllWorkspaces   = "get_all_workspaces"
	ActivityLogsGetWorkspaceDetail = "get_workspace_detail"
	ActivityLogsDeleteWorkspace    = "delete_workspace"
)

const (
	ActivityLogsAddMember       = "add_member"
	ActivityLogsGetAllMembers   = "get_all_members"
	ActivityLogsKickMember      = "kick_member"
	ActivityLogsLeaveWorkspace  = "leave_workspace"
	ActivityLogsGetMemberDetail = "get_member_detail"
	ActivityLogsUpdateMember    = "update_member"
)

const (
	ActivityLogsCreateInvitation    = "create_invitation"
	ActivityLogsGetInvitationDetail = "get_invitation_detail"
	ActivityLogsAcceptInvitation    = "accept_invitation"
)

const (
	ActivityLogsGetAllRoles       = "get_all_roles"
	ActivityLogsGetAllPermissions = "get_all_permissions"
	ActivityLogsUpdateRole        = "update_role"
)

const (
	ResourceUser       = "user"
	ResourceWorkspace  = "workspace"
	ResourceMember     = "member"
	ResourceInvitation = "invitation"
	ResourceRBAC       = "rbac"
)

// LeftType indicates how the member left the workspace
const (
	LeftTypeKicked    = 1
	LeftTypeUserLeave = 2
	LeftTypeDeleted   = 3
)

// workspace key
const (
	WorkspacePath = "workspaces"
	WorkspaceID   = "workspaceID"
)

// member key
const (
	MemberPath = "members"
	MemberID   = "memberID"
)

// invitation key
const (
	InvitationPath  = "invitations"
	InvitationToken = "invitationToken"
	AcceptPath      = "accept"
)

// role and permission key
const (
	RBACPath       = "rbac"
	RolePath       = "roles"
	RoleID         = "roleID"
	PermissionPath = "permissions"
)

// public path
const (
	PublicPath = "/api/v1/public/auth"
)
