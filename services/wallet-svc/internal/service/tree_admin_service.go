package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

var (
	ErrInvalidBranchMove    = errors.New("both sides must be different F1s of this tenant")
	ErrMemberIsF0           = errors.New("the tenant's F0 cannot be suspended, replace the F0 first")
	ErrMemberStateUnchanged = errors.New("member is already in this state")
)

type ReplaceF0Command struct {
	TenantID     uuid.UUID
	NewUserID    uint64
	ExternalUUID string // only needed for someone who never signed in to this broker
	ReferralCode string // empty takes over the old F0's code
	Reason       string
	AdminID      uuid.UUID
}

// TreeAdminService changes a finished tree. Trades closed before a change keep paying the tree they closed in.
type TreeAdminService interface {
	// MoveBranch puts every F2 of one F1 under another and returns how many moved.
	MoveBranch(ctx context.Context, tenantID, fromF1, toF1 uuid.UUID, reason string, adminID uuid.UUID) (int, error)
	// ReplaceF0 hands the whole tree and its R1 deals to a new F0; the old one stays as an unlinked F2 with his balance.
	ReplaceF0(ctx context.Context, cmd ReplaceF0Command) (newF0, oldF0 *entity.TenantUser, err error)
	// SetMemberActive suspends or activates a member. A suspended one cannot sign in or withdraw but still earns commission.
	SetMemberActive(ctx context.Context, tenantID, tenantUserID uuid.UUID, active bool, reason string, adminID uuid.UUID) (*entity.TenantUser, error)
}

func (s *treeService) MoveBranch(ctx context.Context, tenantID, fromF1, toF1 uuid.UUID, reason string, adminID uuid.UUID) (int, error) {
	reason, err := cleanReason(reason)
	if err != nil {
		return 0, err
	}
	if fromF1 == toF1 {
		return 0, ErrInvalidBranchMove
	}
	moved := 0
	err = s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := s.tenantUserRepo.LockTree(txCtx, tenantID); err != nil {
			return err
		}
		if _, err := s.findF1(txCtx, tenantID, fromF1); err != nil {
			return err
		}
		to, err := s.findF1(txCtx, tenantID, toF1)
		if err != nil {
			return err
		}
		f2s, err := s.tenantUserRepo.FindChildren(txCtx, fromF1)
		if err != nil || len(f2s) == 0 {
			return err
		}
		ids := make([]uuid.UUID, len(f2s))
		for i, f2 := range f2s {
			ids[i] = f2.ID
		}
		// Brokers report whole seconds, so the move starts at the next one: every trade of the current second, paid already
		// or not, stays with the old F1, and what the new F1 may see starts exactly where his share does.
		at := time.Now().UTC().Truncate(time.Second).Add(time.Second)
		if err := s.tenantUserRepo.RecordHistory(txCtx, ids, at, reason, adminID); err != nil {
			return err
		}
		if err := s.tenantUserRepo.MoveChildren(txCtx, ids, to, at); err != nil {
			return err
		}
		moved = len(ids)
		return s.notifyBranchMoved(txCtx, to, ids)
	})
	if err != nil {
		return 0, err
	}
	return moved, nil
}

func (s *treeService) findF1(ctx context.Context, tenantID, id uuid.UUID) (*entity.TenantUser, error) {
	f1, err := s.tenantUserRepo.FindByID(ctx, id)
	if errors.Is(err, repository.ErrTenantUserNotFound) {
		return nil, ErrInvalidBranchMove
	}
	if err != nil {
		return nil, err
	}
	if f1.TenantID != tenantID || f1.Role != entity.RoleF1 {
		return nil, ErrInvalidBranchMove
	}
	return f1, nil
}

func (s *treeService) notifyBranchMoved(ctx context.Context, to *entity.TenantUser, f2s []uuid.UUID) error {
	notice := contracts.MemberNotice{
		TenantID: to.TenantID, Kind: contracts.NoticeBranchMoved,
		Title:   "Tuyến giới thiệu đã được cập nhật",
		Message: "Tuyến giới thiệu của bạn đã được cập nhật.",
	}
	notices := make([]contracts.MemberNotice, 0, len(f2s)+1)
	for _, id := range f2s {
		notice.TenantUserID = id
		notices = append(notices, notice)
	}
	notice.TenantUserID = to.ID
	notice.Message = fmt.Sprintf("%d thành viên vừa được chuyển vào nhánh của bạn. Bạn nhận hoa hồng từ các lệnh họ đóng từ bây giờ.", len(f2s))
	return s.notifier.Members(ctx, append(notices, notice))
}

func (s *treeService) ReplaceF0(ctx context.Context, cmd ReplaceF0Command) (newF0, oldF0 *entity.TenantUser, err error) {
	reason, err := cleanReason(cmd.Reason)
	if err != nil {
		return nil, nil, err
	}
	if cmd.TenantID == uuid.Nil || cmd.NewUserID == 0 {
		return nil, nil, ErrF0InputRequired
	}
	code := strings.ToUpper(strings.TrimSpace(cmd.ReferralCode))

	err = s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := s.tenantUserRepo.LockTree(txCtx, cmd.TenantID); err != nil {
			return err
		}
		old, err := s.tenantUserRepo.FindF0ByTenant(txCtx, cmd.TenantID)
		if errors.Is(err, repository.ErrTenantUserNotFound) {
			return ErrF0NotFound
		}
		if err != nil {
			return err
		}
		candidate, isNew, err := s.f0Candidate(txCtx, cmd.TenantID, cmd.NewUserID, strings.TrimSpace(cmd.ExternalUUID), true)
		if err != nil {
			return err
		}
		if code == "" {
			if old.ReferralCode == nil {
				return ErrF0InputRequired
			}
			code = *old.ReferralCode
		}

		// The new F0 gets a row too: trades he closed as an unlinked trader still belong to the old F0.
		ids := []uuid.UUID{old.ID, candidate.ID}
		f1s, err := s.tenantUserRepo.FindChildren(txCtx, old.ID)
		if err != nil {
			return err
		}
		for _, f1 := range f1s {
			ids = append(ids, f1.ID)
		}
		now := time.Now().UTC()
		if err := s.tenantUserRepo.RecordHistory(txCtx, ids, now, reason, cmd.AdminID); err != nil {
			return err
		}
		// One F0 per tenant and one owner per code: the old F0 steps down before the new one is saved.
		if err := s.tenantUserRepo.DemoteF0(txCtx, old.ID, now); err != nil {
			return err
		}
		if err := s.installF0(txCtx, candidate, isNew, code); err != nil {
			return err
		}
		if err := s.tenantUserRepo.AdoptBranches(txCtx, cmd.TenantID, old.ID, candidate.ID, now); err != nil {
			return err
		}
		if err := s.agreementRepo.TransferR1(txCtx, cmd.TenantID, old.ID, candidate.ID, now); err != nil {
			return err
		}
		newF0, oldF0 = candidate, old
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return newF0, oldF0, nil
}

func (s *treeService) SetMemberActive(ctx context.Context, tenantID, tenantUserID uuid.UUID, active bool, reason string, adminID uuid.UUID) (*entity.TenantUser, error) {
	reason, err := cleanReason(reason)
	if err != nil {
		return nil, err
	}
	var member *entity.TenantUser
	err = s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		// Under the tree lock nobody is made F0 while being suspended.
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
