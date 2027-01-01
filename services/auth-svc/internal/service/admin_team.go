package service

import (
	"context"
	"crypto/rand"
	"errors"
	"net/mail"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
)

const (
	maxAdminName     = 120
	maxAdminEmail    = 255
	minAdminPassword = 12
	// maxAdminPassword is bcrypt's input limit in bytes.
	maxAdminPassword = 72
)

type adminAudit struct {
	Email      string      `json:"email"`
	Name       string      `json:"name"`
	Role       string      `json:"role"`
	Status     string      `json:"status"`
	AllTenants bool        `json:"all_tenants"`
	TenantIDs  []uuid.UUID `json:"tenant_ids"`
}

func auditAdmin(a *dto.AdminAccount) adminAudit {
	return adminAudit{Email: a.Email, Name: a.Name, Role: a.Role, Status: a.Status, AllTenants: a.AllTenants, TenantIDs: a.TenantIDs}
}

func validRole(role string) error {
	switch role {
	case entity.AdminRoleSuperAdmin, entity.AdminRoleOperator, entity.AdminRoleTenant:
		return nil
	}
	return adminErr(KindInvalid, "role must be SUPER_ADMIN, OPERATOR or TENANT")
}

// validScope keeps a broker's own account on named tenants.
func validScope(a *dto.AdminAccount) error {
	if a.Role == entity.AdminRoleTenant && (a.AllTenants || len(a.TenantIDs) == 0) {
		return adminErr(KindRule, "a TENANT account needs all_tenants false and at least one tenant in tenant_ids")
	}
	return nil
}

// Me returns the caller's profile with the scope that is effective right now.
func (s *AdminOps) Me(ctx context.Context, access *adminaccess.Access) (*dto.CurrentAdminResponse, error) {
	a, err := s.repo.FindAdmin(ctx, access.AdminID)
	if err != nil {
		return nil, s.fail(ctx, "find admin", err)
	}
	return &dto.CurrentAdminResponse{LoginMethod: s.auth.AdminLoginMethod(), ID: a.ID, Email: a.Email, Name: a.Name, Role: a.Role,
		AllTenants: access.SeesAllTenants(), TenantIDs: a.TenantIDs}, nil
}

func (s *AdminOps) ListAdmins(ctx context.Context) ([]dto.AdminAccount, error) {
	list, err := s.repo.ListAdmins(ctx)
	if err != nil {
		return nil, s.fail(ctx, "list admins", err)
	}
	return list, nil
}

// validEmail accepts a bare address without a display name.
func validEmail(v string) bool {
	addr, err := mail.ParseAddress(v)
	return err == nil && addr.Address == v && len(v) <= maxAdminEmail && !hasControl(v)
}

type adminCredentials struct {
	password, passwordHash, totpEnc, totpURI string
}

func (s *AdminOps) newCredentials(email string) (*adminCredentials, error) {
	secret, err := security.GenerateTOTPSecret()
	if err != nil {
		return nil, err
	}
	c := &adminCredentials{password: rand.Text(), totpURI: security.TOTPProvisioningURI(TOTPIssuer, email, secret)}
	if c.totpEnc, err = s.encrypt(secret, string(AdminTOTPSecretAAD)); err != nil {
		return nil, err
	}
	c.passwordHash, err = security.HashPassword(c.password)
	return c, err
}

// lockTeam locks the target and all active super admins, then re-checks that the actor is still one of them.
func (s *AdminOps) lockTeam(ctx context.Context, actor, target uuid.UUID) error {
	supers, err := s.repo.LockTeam(ctx, target)
	if err != nil {
		return err
	}
	if !slices.Contains(supers, actor) {
		return adminErr(KindForbidden, "super admin access required")
	}
	return nil
}

func (s *AdminOps) setScopes(ctx context.Context, a *dto.AdminAccount) error {
	err := s.repo.ReplaceScopes(ctx, a.ID, a.TenantIDs)
	if errors.Is(err, repository.ErrTenantNotFound) {
		return adminErr(KindRule, "tenant_ids contains an unknown tenant")
	}
	return err
}

func normalizeIDs(ids []uuid.UUID) []uuid.UUID {
	out := append([]uuid.UUID{}, ids...)
	slices.SortFunc(out, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	return slices.Compact(out)
}

func (s *AdminOps) CreateAdmin(ctx context.Context, actor uuid.UUID, req *dto.CreateAdminRequest) (*dto.AdminCredentialsResponse, error) {
	a := &dto.AdminAccount{ID: uuid.New(), Role: req.Role, Status: entity.AdminStatusActive, AllTenants: req.AllTenants,
		TenantIDs: normalizeIDs(req.TenantIDs), TwoFactorEnabled: true}
	a.Email = strings.ToLower(strings.TrimSpace(req.Email))
	if !validEmail(a.Email) {
		return nil, adminErr(KindInvalid, "email is not valid")
	}
	if !s.auth.mayBeAdmin(a.Email) {
		return nil, errNotListed
	}
	var err error
	if a.Name, err = cleanText("name", req.Name, 1, maxAdminName); err != nil {
		return nil, err
	}
	if err := validRole(a.Role); err != nil {
		return nil, err
	}
	if err := validScope(a); err != nil {
		return nil, err
	}
	if a.AllTenants {
		a.TenantIDs = []uuid.UUID{}
	}
	cred, err := s.newCredentials(a.Email)
	if err != nil {
		return nil, s.fail(ctx, "generate admin credentials", err)
	}

	err = s.repo.InTx(ctx, func(ctx context.Context) error {
		if err := s.lockTeam(ctx, actor, actor); err != nil {
			return err
		}
		if err := s.repo.CreateAdmin(ctx, a, cred.passwordHash, cred.totpEnc); err != nil {
			if errors.Is(err, repository.ErrDuplicate) {
				return adminErr(KindConflict, "an admin with this email already exists")
			}
			return err
		}
		if err := s.setScopes(ctx, a); err != nil {
			return err
		}
		return s.record(ctx, adminaccess.Entry{AdminID: actor, Action: "admin.create", Category: adminaccess.CategoryTeam,
			TargetType: "ADMIN", TargetID: a.ID.String(), NewValue: auditAdmin(a)})
	})
	if err != nil {
		return nil, s.fail(ctx, "create admin", err)
	}
	return &dto.AdminCredentialsResponse{Admin: *a, TemporaryPassword: cred.password, TotpURI: cred.totpURI}, nil
}

func (s *AdminOps) UpdateAdmin(ctx context.Context, actor, id uuid.UUID, req *dto.UpdateAdminRequest) (*dto.AdminAccount, error) {
	if *req == (dto.UpdateAdminRequest{}) {
		return nil, errNothingToDo
	}
	var name string
	var err error
	if req.Name != nil {
		if name, err = cleanText("name", *req.Name, 1, maxAdminName); err != nil {
			return nil, err
		}
	}
	if req.Role != nil {
		if err := validRole(*req.Role); err != nil {
			return nil, err
		}
	}
	if req.Status != nil && *req.Status != entity.AdminStatusActive && *req.Status != entity.AdminStatusDisabled {
		return nil, adminErr(KindInvalid, "status must be ACTIVE or DISABLED")
	}

	var a *dto.AdminAccount
	err = s.repo.InTx(ctx, func(ctx context.Context) error {
		if err := s.lockTeam(ctx, actor, id); err != nil {
			return err
		}
		var err error
		if a, err = s.repo.FindAdmin(ctx, id); err != nil {
			return err
		}
		if req.Status != nil && *req.Status == entity.AdminStatusActive && !s.auth.mayBeAdmin(a.Email) {
			return errNotListed
		}
		before := auditAdmin(a)
		if req.Name != nil {
			a.Name = name
		}
		if req.Role != nil {
			a.Role = *req.Role
		}
		if req.Status != nil {
			a.Status = *req.Status
		}
		if req.AllTenants != nil {
			a.AllTenants = *req.AllTenants
		}
		if req.TenantIDs != nil {
			a.TenantIDs = normalizeIDs(*req.TenantIDs)
		}
		if a.AllTenants {
			if req.AllTenants == nil && len(a.TenantIDs) > 0 && req.TenantIDs != nil {
				return adminErr(KindRule, "set all_tenants to false to limit this admin to tenant_ids")
			}
			a.TenantIDs = []uuid.UUID{}
		}
		if err := validScope(a); err != nil {
			return err
		}

		// The actor is a locked, active SUPER_ADMIN, so refusing self-demotion always leaves at least one.
		if id == actor && (a.Role != entity.AdminRoleSuperAdmin || a.Status != entity.AdminStatusActive) {
			return adminErr(KindRule, "you cannot demote or disable yourself")
		}
		if err := s.repo.UpdateAdmin(ctx, a); err != nil {
			return err
		}
		if err := s.setScopes(ctx, a); err != nil {
			return err
		}
		if err := s.record(ctx, adminaccess.Entry{AdminID: actor, Action: "admin.update", Category: adminaccess.CategoryTeam,
			TargetType: "ADMIN", TargetID: id.String(), OldValue: before, NewValue: auditAdmin(a)}); err != nil {
			return err
		}
		if a.Status == entity.AdminStatusDisabled {
			return s.repo.RevokeSessions(ctx, id, time.Now())
		}
		return nil
	})
	if err != nil {
		return nil, s.fail(ctx, "update admin", err)
	}
	return a, nil
}

// ResetCredentials issues a new password and TOTP secret and ends the admin's sessions.
func (s *AdminOps) ResetCredentials(ctx context.Context, actor, id uuid.UUID) (*dto.AdminCredentialsResponse, error) {
	if actor == id {
		// Otherwise a stolen access token could replace its owner's credentials.
		return nil, adminErr(KindRule, "use /auth/admin/me/password to change your own password")
	}
	target, err := s.repo.FindAdmin(ctx, id)
	if err != nil {
		return nil, s.fail(ctx, "find admin", err)
	}
	cred, err := s.newCredentials(target.Email)
	if err != nil {
		return nil, s.fail(ctx, "generate admin credentials", err)
	}
	err = s.repo.InTx(ctx, func(ctx context.Context) error {
		if err := s.lockTeam(ctx, actor, id); err != nil {
			return err
		}
		if err := s.repo.SetCredentials(ctx, id, cred.passwordHash, cred.totpEnc); err != nil {
			return err
		}
		if target, err = s.repo.FindAdmin(ctx, id); err != nil {
			return err
		}
		if err := s.record(ctx, adminaccess.Entry{AdminID: actor, Action: "admin.credentials.reset", Category: adminaccess.CategoryTeam,
			TargetType: "ADMIN", TargetID: id.String()}); err != nil {
			return err
		}
		return s.repo.RevokeSessions(ctx, id, time.Now())
	})
	if err != nil {
		return nil, s.fail(ctx, "reset admin credentials", err)
	}
	s.auth.clearAttempts(ctx, loginAttemptKey(target.Email))
	return &dto.AdminCredentialsResponse{Admin: *target, TemporaryPassword: cred.password, TotpURI: cred.totpURI}, nil
}

// ChangePassword needs the current password and a fresh TOTP code, and ends all of the admin's sessions.
func (s *AdminOps) ChangePassword(ctx context.Context, actor uuid.UUID, req *dto.ChangePasswordRequest) error {
	if req.CurrentPassword == "" || req.NewPassword == "" {
		return adminErr(KindInvalid, "current_password and new_password are required")
	}
	if utf8.RuneCountInString(req.NewPassword) < minAdminPassword || len(req.NewPassword) > maxAdminPassword {
		return adminErr(KindRule, "new_password must be %d characters to %d bytes", minAdminPassword, maxAdminPassword)
	}
	if req.NewPassword == req.CurrentPassword {
		return adminErr(KindRule, "new_password must differ from the current password")
	}

	key := passwordAttemptKey(actor)
	if err := s.auth.reserveAttempt(ctx, key); err != nil {
		return err
	}
	admin, err := s.auth.adminRepo.FindByID(ctx, actor)
	if err != nil {
		s.auth.releaseAttempt(ctx, key)
		return s.fail(ctx, "find admin", err)
	}
	if !security.CheckPassword(req.CurrentPassword, admin.PasswordHash) {
		return ErrInvalidCredentials
	}
	if err := s.auth.verifyAdminTOTP(ctx, admin, req.TotpCode); err != nil {
		if !errors.Is(err, ErrInvalidCredentials) {
			s.auth.releaseAttempt(ctx, key)
		}
		return err
	}
	s.auth.clearAttempts(ctx, key)

	hash, err := security.HashPassword(req.NewPassword)
	if err != nil {
		return ErrInternal
	}
	return s.fail(ctx, "change admin password", s.repo.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.ChangePassword(ctx, actor, admin.PasswordHash, hash); err != nil {
			if errors.Is(err, repository.ErrAdminNotFound) {
				return ErrInvalidCredentials
			}
			return err
		}
		if err := s.record(ctx, adminaccess.Entry{AdminID: actor, Action: "admin.password.change", Category: adminaccess.CategoryTeam,
			TargetType: "ADMIN", TargetID: actor.String()}); err != nil {
			return err
		}
		return s.repo.RevokeSessions(ctx, actor, time.Now())
	}))
}
