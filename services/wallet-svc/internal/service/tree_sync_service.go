package service

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

// TreeSyncService makes the tree follow what the broker reported. Trades closed before a change keep paying the tree they
// closed in, and a trade that was split is never split again.
type TreeSyncService struct {
	txManager repository.TransactionManager
	members   repository.TenantUserRepository
	reports   *repository.BrokerTreeRepository
	deals     repository.AgreementRepository
	notifier  *Notifier
}

func NewTreeSyncService(
	txManager repository.TransactionManager,
	members repository.TenantUserRepository,
	reports *repository.BrokerTreeRepository,
	deals repository.AgreementRepository,
	notifier *Notifier,
) *TreeSyncService {
	return &TreeSyncService{txManager: txManager, members: members, reports: reports, deals: deals, notifier: notifier}
}

// SyncNew runs Sync only when the broker reported something new, so it is cheap enough to call before every trade.
func (s *TreeSyncService) SyncNew(ctx context.Context, tenantID uuid.UUID) error {
	found, err := s.reports.HasNew(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("look for tree reports: %w", err)
	}
	if !found {
		return nil
	}
	return s.Sync(ctx, tenantID)
}

// Sync applies every pending report it can. One that cannot be applied yet keeps the member's position, says why, and is
// tried again.
func (s *TreeSyncService) Sync(ctx context.Context, tenantID uuid.UUID) error {
	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := s.members.LockTree(txCtx, tenantID); err != nil {
			return err
		}
		reports, err := s.reports.LockReports(txCtx, tenantID)
		if err != nil || !slices.ContainsFunc(reports, func(r entity.TreeReport) bool { return r.Pending }) {
			return err
		}
		members, err := s.loadMembers(txCtx, tenantID, reports)
		if err != nil {
			return err
		}
		f0Since, err := s.reports.LastF0Change(txCtx, tenantID)
		if err != nil {
			return err
		}
		plan := planTree(reports, members, f0Since)

		moved := plan.movedTraders()
		before, err := s.traderRates(txCtx, moved, func(n *treeNode) *uuid.UUID { return n.wasParent })
		if err != nil {
			return err
		}
		if err := s.carryOut(txCtx, tenantID, plan); err != nil {
			return err
		}
		after, err := s.traderRates(txCtx, moved, func(n *treeNode) *uuid.UUID { return n.ParentID })
		if err != nil {
			return err
		}
		if err := s.saveProblems(txCtx, tenantID, reports, plan.problems); err != nil {
			return err
		}
		return s.notify(txCtx, tenantID, plan, moved, before, after)
	})
	if err != nil {
		return fmt.Errorf("sync broker tree of tenant %s: %w", tenantID, err)
	}
	return nil
}

// loadMembers creates the reported clients who have no membership yet and returns everybody the plan needs.
func (s *TreeSyncService) loadMembers(ctx context.Context, tenantID uuid.UUID, reports []entity.TreeReport) ([]entity.TreeMember, error) {
	ids, names := make([]string, len(reports)), make([]string, len(reports))
	var leaving []string
	named := make([]string, 0, 2*len(reports))
	for i, r := range reports {
		ids[i], names[i] = r.ClientID, r.Name
		if r.Tier != entity.RoleF1 {
			leaving = append(leaving, r.ClientID)
		}
		named = append(named, r.ClientID)
		if r.ParentClientID != "" {
			named = append(named, r.ParentClientID)
		}
	}
	if err := s.reports.CreateMembers(ctx, tenantID, ids, names); err != nil {
		return nil, err
	}
	slices.Sort(named)
	return s.reports.Members(ctx, tenantID, slices.Compact(named), leaving)
}

func (s *TreeSyncService) carryOut(ctx context.Context, tenantID uuid.UUID, plan *treePlan) error {
	if err := s.leave(ctx, tenantID, plan.before); err != nil {
		return err
	}
	if c := plan.f0; c != nil {
		if c.old != nil { // one F0 per tenant: the old one steps down first
			if err := s.members.MoveMembers(ctx, []entity.TreeMove{{MemberID: c.old.ID, Role: entity.RoleF2, At: c.at}}); err != nil {
				return err
			}
		}
		if err := s.members.MoveMembers(ctx, []entity.TreeMove{{MemberID: c.new.ID, Role: entity.RoleF0, At: c.at}}); err != nil {
			return err
		}
		if c.old != nil {
			if err := s.members.AdoptBranches(ctx, tenantID, c.old.ID, c.new.ID, c.at); err != nil {
				return err
			}
			if err := s.deals.TransferR1(ctx, tenantID, c.old.ID, c.new.ID, c.at); err != nil {
				return err
			}
		}
	}
	if err := s.leave(ctx, tenantID, plan.after); err != nil {
		return err
	}
	if err := s.members.MoveMembers(ctx, plan.agents); err != nil {
		return err
	}
	return s.members.MoveMembers(ctx, plan.traders)
}

// leave ends the R1 and R2 of F1s who are none any more and frees their F2s.
func (s *TreeSyncService) leave(ctx context.Context, tenantID uuid.UUID, l leavers) error {
	if len(l.agents) == 0 {
		return nil
	}
	ids, at := make([]uuid.UUID, len(l.agents)), make([]time.Time, len(l.agents))
	for i, m := range l.agents {
		ids[i], at[i] = m.MemberID, m.At
	}
	if err := s.deals.EndAll(ctx, tenantID, ids, at); err != nil {
		return err
	}
	if err := s.members.MoveMembers(ctx, append(l.agents, l.orphans...)); err != nil {
		return err
	}
	return s.members.EndBranches(ctx, tenantID, ids, at)
}

func (s *TreeSyncService) saveProblems(ctx context.Context, tenantID uuid.UUID, reports []entity.TreeReport, problems map[string]string) error {
	var ids, changed []string
	for _, r := range reports {
		problem := problems[r.ClientID]
		if r.Pending != (problem != "") || r.Problem != problem {
			ids, changed = append(ids, r.ClientID), append(changed, problem)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return s.reports.SaveProblems(ctx, tenantID, ids, changed)
}

// movedTraders are the F2s who had an agent and now have another one or none.
func (p *treePlan) movedTraders() []*treeNode {
	var moved []*treeNode
	for _, n := range p.nodes {
		if n.wasRole == entity.RoleF2 && n.Role == entity.RoleF2 && n.wasParent != nil && !sameMember(n.wasParent, n.ParentID) {
			moved = append(moved, n)
		}
	}
	return moved
}

func sameMember(a, b *uuid.UUID) bool { return a == b || a != nil && b != nil && *a == *b }

func (s *TreeSyncService) traderRates(ctx context.Context, traders []*treeNode, agent func(*treeNode) *uuid.UUID) (map[uuid.UUID]decimal.Decimal, error) {
	var f1s []uuid.UUID
	seen := map[uuid.UUID]bool{}
	for _, n := range traders {
		if id := agent(n); id != nil && !seen[*id] {
			seen[*id] = true
			f1s = append(f1s, *id)
		}
	}
	if len(f1s) == 0 {
		return nil, nil
	}
	return s.deals.TraderRates(ctx, f1s)
}

// notify tells an F2 that his branch changed, an upline how many members he got, and the broker who was linked. Nobody
// learns who anybody's upline is.
func (s *TreeSyncService) notify(ctx context.Context, tenantID uuid.UUID, plan *treePlan, moved []*treeNode, before, after map[uuid.UUID]decimal.Decimal) error {
	notices := make([]contracts.MemberNotice, 0, len(moved))
	for _, n := range moved {
		notice := contracts.MemberNotice{
			TenantID: tenantID, TenantUserID: n.ID, Kind: contracts.NoticeBranchMoved,
			Title:   "Tuyến đại lý đã được cập nhật",
			Message: "Tuyến đại lý của bạn đã được cập nhật theo dữ liệu của sàn.",
		}
		rate := decimal.Zero
		if n.ParentID != nil {
			rate = after[*n.ParentID]
		}
		if change := traderChange(before[*n.wasParent], rate); change != "" {
			notice.Message += " " + traderChangeText(change, *n.Start)
		}
		notices = append(notices, notice)
	}

	joined := map[uuid.UUID]int{}
	var uplines []uuid.UUID
	var linked []contracts.PartnerEvent
	for _, n := range plan.nodes {
		if n.ParentID == nil || sameMember(n.wasParent, n.ParentID) {
			continue
		}
		if joined[*n.ParentID]++; joined[*n.ParentID] == 1 {
			uplines = append(uplines, *n.ParentID)
		}
		if n.wasParent == nil {
			linked = append(linked, contracts.PartnerEvent{
				Type: contracts.PartnerMemberLinked, TenantID: tenantID,
				Data: map[string]any{"member_id": n.ID, "role": n.Role, "linked_at": n.LinkedAt},
			})
		}
	}
	for _, id := range uplines {
		notices = append(notices, contracts.MemberNotice{
			TenantID: tenantID, TenantUserID: id, Kind: contracts.NoticeMemberLinked,
			Title:   "Có thành viên mới trong nhánh của bạn",
			Message: fmt.Sprintf("%d thành viên vừa vào nhánh của bạn.", joined[id]),
		})
	}
	if err := s.notifier.Members(ctx, notices); err != nil {
		return err
	}
	return s.notifier.Partners(ctx, linked)
}
