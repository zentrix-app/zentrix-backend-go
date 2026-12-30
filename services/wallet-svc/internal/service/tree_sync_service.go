package service

import (
	"context"
	"errors"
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

// SyncPending syncs every tenant with new reports. Each report also sends an event; this covers rows that got none, such as
// those a migration put back.
func (s *TreeSyncService) SyncPending(ctx context.Context) error {
	tenants, err := s.reports.TenantsWithNew(ctx)
	if err != nil {
		return fmt.Errorf("list tenants with tree reports: %w", err)
	}
	failed := make([]error, len(tenants))
	for i, id := range tenants {
		failed[i] = s.Sync(ctx, id)
	}
	return errors.Join(failed...)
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
		plan := planTree(reports, members)

		moved := plan.movedTraders()
		before, err := s.traderRates(txCtx, plan, moved, func(n *treeNode) *uuid.UUID { return n.wasParent })
		if err != nil {
			return err
		}
		if err := s.carryOut(txCtx, tenantID, plan); err != nil {
			return err
		}
		after, err := s.traderRates(txCtx, plan, moved, func(n *treeNode) *uuid.UUID { return n.ParentID })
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
	if len(plan.ended) > 0 {
		ids, at := movesOf(plan.ended)
		if err := s.deals.EndAll(ctx, tenantID, ids, at); err != nil {
			return err
		}
	}
	if len(plan.movedAgents) > 0 {
		ids, at := movesOf(plan.movedAgents)
		if err := s.deals.EndReceived(ctx, tenantID, ids, at); err != nil {
			return err
		}
	}
	if err := s.members.MoveMembers(ctx, plan.masters); err != nil {
		return err
	}
	if err := s.members.MoveMembers(ctx, plan.agents); err != nil {
		return err
	}
	if uplines, _ := movesOf(append(slices.Clone(plan.masters), plan.agents...)); len(uplines) > 0 {
		if err := s.members.RefreshPaths(ctx, uplines); err != nil {
			return err
		}
	}
	if len(plan.leavers) > 0 {
		if err := s.members.MoveMembers(ctx, append(slices.Clone(plan.leavers), plan.orphans...)); err != nil {
			return err
		}
		ids, at := movesOf(plan.leavers)
		if err := s.members.EndBranches(ctx, tenantID, ids, at); err != nil {
			return err
		}
	}
	return s.members.MoveMembers(ctx, plan.traders)
}

func movesOf(moves []entity.TreeMove) (ids []uuid.UUID, at []time.Time) {
	ids, at = make([]uuid.UUID, len(moves)), make([]time.Time, len(moves))
	for i, m := range moves {
		ids[i], at[i] = m.MemberID, m.At
	}
	return ids, at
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

// movedTraders are the F2s who had an upline and now have another one or none.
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

// traderRates is what the F2s get now under the uplines of the traders and under the F1s who change their F0.
func (s *TreeSyncService) traderRates(ctx context.Context, plan *treePlan, traders []*treeNode, agent func(*treeNode) *uuid.UUID) (map[uuid.UUID]decimal.Decimal, error) {
	f1s, _ := movesOf(plan.movedAgents)
	seen := map[uuid.UUID]bool{}
	for _, id := range f1s {
		seen[id] = true
	}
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

	for _, m := range plan.movedAgents {
		notices = append(notices, contracts.MemberNotice{
			TenantID: tenantID, TenantUserID: m.MemberID, Kind: contracts.NoticeBranchMoved,
			Title: "Tuyến đại lý đã được cập nhật",
			Message: "Tuyến đại lý của bạn đã được cập nhật theo dữ liệu của sàn. Tỷ lệ hoa hồng cũ của nhánh đã kết thúc, " +
				"tỷ lệ mới có hiệu lực khi tuyến trên đặt lại.",
		})
		change := traderChange(before[m.MemberID], after[m.MemberID])
		if change == "" {
			continue
		}
		f2s, err := s.members.FindChildren(ctx, m.MemberID)
		if err != nil {
			return err
		}
		for _, f2 := range f2s {
			notices = append(notices, contracts.MemberNotice{
				TenantID: tenantID, TenantUserID: f2.ID, Kind: contracts.NoticeRateChanged,
				Title: "Mức hoa hồng của bạn đã " + change, Message: traderChangeText(change, m.At),
			})
		}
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
