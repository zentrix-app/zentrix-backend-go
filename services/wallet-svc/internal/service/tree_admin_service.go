package service

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

var (
	ErrMemberIsF0           = errors.New("the tenant's F0 cannot be suspended")
	ErrMemberStateUnchanged = errors.New("member is already in this state")
)

// TreeAdminService is what an admin may do to a member of the tree; the tree itself only follows the broker.
type TreeAdminService interface {
	// SetMemberActive suspends or activates a member. A suspended one cannot sign in or withdraw but still earns commission.
	SetMemberActive(ctx context.Context, tenantID, tenantUserID uuid.UUID, active bool, reason string, adminID uuid.UUID) (*entity.TenantUser, error)
}

func (s *treeService) SetMemberActive(ctx context.Context, tenantID, tenantUserID uuid.UUID, active bool, reason string, adminID uuid.UUID) (*entity.TenantUser, error) {
	reason, err := cleanReason(reason)
	if err != nil {
		return nil, err
	}
	var member *entity.TenantUser
	err = s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		// Under the tree lock nobody becomes F0 while being suspended.
		if err := s.tenantUserRepo.LockTree(txCtx, tenantID); err != nil {
			return err
		}
		m, err := s.GetMembership(txCtx, tenantID, tenantUserID)
		if err != nil {
			return err
		}
		if m.Role == entity.RoleF0 && !active {
			return ErrMemberIsF0
		}
		if active == (m.Status == entity.MemberStatusActive) {
			return ErrMemberStateUnchanged
		}
		notice := contracts.MemberNotice{
			TenantID: tenantID, TenantUserID: m.ID, Kind: contracts.NoticeMemberReactivated,
			Title:   "Tài khoản đã được mở lại",
			Message: "Bạn có thể đăng nhập và rút tiền như bình thường.",
		}
		m.Status = entity.MemberStatusActive
		if !active {
			m.Status = entity.MemberStatusSuspended
			notice.Kind = contracts.NoticeMemberSuspended
			notice.Title = "Tài khoản đã bị tạm khóa"
			notice.Message = "Bạn tạm thời không đăng nhập và rút tiền được. Hoa hồng vẫn được ghi nhận. Vui lòng liên hệ hỗ trợ để biết thêm."
		}
		m.UpdatedAt = time.Now().UTC()
		if err := s.tenantUserRepo.SetStatus(txCtx, m.ID, m.Status, reason, adminID, m.UpdatedAt); err != nil {
			return err
		}
		member = m
		return s.notifier.Member(txCtx, notice)
	})
	if err != nil {
		return nil, err
	}
	return member, nil
}
