package service

import (
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

// treePlan is what a set of broker reports changes. The moves are carried out in the order of the fields: uplines before
// those who stand under them.
type treePlan struct {
	// ended are the members who stop being an F1, with the time: their deals end.
	ended []entity.TreeMove
	// movedAgents are the F1s who go to another F0: only the deal with the old one ends.
	movedAgents []entity.TreeMove
	masters     []entity.TreeMove
	agents      []entity.TreeMove
	// leavers become F2s; orphans are the F2s they leave behind, who have no upline until the broker names one.
	leavers, orphans []entity.TreeMove
	traders          []entity.TreeMove
	// problems has an entry per report, empty for an applied one.
	problems map[string]string
	nodes    []*treeNode
}

// treeNode is a member while the plan moves him.
type treeNode struct {
	entity.TreeMember
	parent *treeNode
	// was is where he stood before the sync.
	wasRole   string
	wasParent *uuid.UUID
}

func (n *treeNode) place(role string, parent *treeNode, at time.Time) entity.TreeMove {
	if role == entity.RoleF1 && n.Role != entity.RoleF1 {
		n.AgentSince = &at
	}
	n.Role, n.parent, n.ParentID, n.LinkedAt, n.Start = role, parent, nil, &at, &at
	if parent != nil {
		n.ParentID = &parent.ID
	} else if role == entity.RoleF2 {
		n.LinkedAt = nil
	}
	return entity.TreeMove{MemberID: n.ID, Role: role, ParentID: n.ParentID, At: at}
}

// startsAt is when a reported position begins: never before the current one began nor before the upline had his.
// Brokers report whole seconds. Every position starts on one, so that each trade belongs to exactly one side of it; a first
// position includes the second it was reported for.
func (n *treeNode) startsAt(since time.Time, upline *time.Time) time.Time {
	if n.Start == nil {
		since = since.Truncate(time.Second)
	}
	return wholeSecond(latest(since, n.Start, upline))
}

func latest(at time.Time, others ...*time.Time) time.Time {
	for _, o := range others {
		if o != nil && o.After(at) {
			at = *o
		}
	}
	return at
}

func wholeSecond(at time.Time) time.Time {
	if whole := at.Truncate(time.Second); whole.Before(at) {
		return whole.Add(time.Second)
	}
	return at
}

type treePlanner struct {
	reports []entity.TreeReport
	report  map[string]*entity.TreeReport
	client  map[string]*treeNode
	nodes   []*treeNode
	below   map[*treeNode][]*treeNode
	// stays holds the F0s and F1s whose report to become something else cannot be applied.
	stays map[*treeNode]bool
	plan  *treePlan
}

// planTree decides what the reports change. A tenant has any number of F0s, each with a tree of his own. Every reported
// client is among the members, as are all F0s and F1s, and the F2s of those who are reported as something else.
func planTree(reports []entity.TreeReport, members []entity.TreeMember) *treePlan {
	p := &treePlanner{
		reports: reports, report: make(map[string]*entity.TreeReport, len(reports)),
		client: make(map[string]*treeNode, len(members)), nodes: make([]*treeNode, len(members)),
		below: map[*treeNode][]*treeNode{}, stays: map[*treeNode]bool{},
		plan: &treePlan{problems: make(map[string]string, len(reports))},
	}
	byID := make(map[uuid.UUID]*treeNode, len(members))
	for i, m := range members {
		n := &treeNode{TreeMember: m, wasRole: m.Role, wasParent: m.ParentID}
		p.nodes[i], p.client[m.ClientID], byID[m.ID] = n, n, n
	}
	for _, n := range p.nodes {
		if n.ParentID != nil {
			if n.parent = byID[*n.ParentID]; n.parent != nil {
				p.below[n.parent] = append(p.below[n.parent], n)
			}
		}
	}
	for i := range reports {
		p.report[reports[i].ClientID] = &reports[i]
	}
	p.plan.nodes = p.nodes

	p.settle()
	p.placeMasters()
	p.placeAgents()
	p.placeTraders()
	return p.plan
}

// settle finds the reports that cannot be applied. An upline who has to stay what he is can only add to the uplines, so the
// loop ends.
func (p *treePlanner) settle() {
	for changed := true; changed; {
		changed = false
		for i := range p.reports {
			r := &p.reports[i]
			n := p.client[r.ClientID]
			if p.stays[n] {
				continue
			}
			problem := p.problem(r, n)
			p.plan.problems[r.ClientID] = problem
			if problem != "" && n.Role != entity.RoleF2 && n.Role != r.Tier {
				p.stays[n], changed = true, true
			}
		}
	}
}

func (p *treePlanner) problem(r *entity.TreeReport, n *treeNode) string {
	if r.Tier == entity.RoleF0 {
		return ""
	}
	if n.Role == entity.RoleF0 && p.keepsAgents(n) {
		return contracts.TreeProblemHasAgents
	}
	if r.Tier == entity.RoleF2 && r.ParentClientID == "" {
		return ""
	}
	parent := p.client[r.ParentClientID]
	role := ""
	if parent != nil {
		role = p.becomes(parent)
	}
	switch {
	case role == entity.RoleF0 || role == entity.RoleF1 && r.Tier == entity.RoleF2:
		return ""
	case parent == nil || parent.Role == entity.RoleF2 && parent.Tier == nil:
		return contracts.TreeProblemParentUnknown
	case r.Tier == entity.RoleF1:
		return contracts.TreeProblemParentNotF0
	}
	return contracts.TreeProblemParentNotF1
}

// becomes is the role a member has once the plan is carried out.
func (p *treePlanner) becomes(n *treeNode) string {
	r := p.report[n.ClientID]
	if r == nil || p.stays[n] {
		return n.Role
	}
	if r.Tier == entity.RoleF1 && n.Role == entity.RoleF2 && !p.becomesF0(r.ParentClientID) {
		return n.Role // a new F1 counts only when his own F0 is one
	}
	return r.Tier
}

// keepsAgents reports whether an F0 still has an F1 after the plan. His F1s need another F0 first: nobody else may get the
// F0's part of their trades by guess.
func (p *treePlanner) keepsAgents(f0 *treeNode) bool {
	for _, f1 := range p.below[f0] {
		if f1.Role != entity.RoleF1 {
			continue
		}
		r := p.report[f1.ClientID]
		if r == nil || p.stays[f1] || r.Tier == entity.RoleF1 && (r.ParentClientID == f0.ClientID || !p.becomesF0(r.ParentClientID)) {
			return true
		}
	}
	return false
}

func (p *treePlanner) becomesF0(clientID string) bool {
	n := p.client[clientID]
	if n == nil {
		return false
	}
	if r := p.report[clientID]; r != nil && !p.stays[n] {
		return r.Tier == entity.RoleF0
	}
	return n.Role == entity.RoleF0
}

// applied calls fn for every report of a tier that can be carried out.
func (p *treePlanner) applied(tier string, fn func(r *entity.TreeReport, n *treeNode)) {
	for i := range p.reports {
		if r := &p.reports[i]; r.Tier == tier && p.plan.problems[r.ClientID] == "" {
			fn(r, p.client[r.ClientID])
		}
	}
}

func (p *treePlanner) placeMasters() {
	p.applied(entity.RoleF0, func(r *entity.TreeReport, n *treeNode) {
		if n.Role == entity.RoleF0 {
			return
		}
		wasF1 := n.Role == entity.RoleF1
		move := n.place(entity.RoleF0, nil, n.startsAt(r.Since, nil))
		p.plan.masters = append(p.plan.masters, move)
		if wasF1 { // the F2s below him stay: they trade directly under the F0 now
			p.plan.ended = append(p.plan.ended, move)
		}
	})
}

func (p *treePlanner) placeAgents() {
	place := func(r *entity.TreeReport, n *treeNode) {
		f0 := p.client[r.ParentClientID]
		if n.Role == entity.RoleF1 && n.parent == f0 {
			return
		}
		moved := n.Role == entity.RoleF1
		since := r.Since
		if n.Role == entity.RoleF0 {
			since = p.lastAgentLeft(n, since)
		}
		move := n.place(entity.RoleF1, f0, n.startsAt(since, f0.Start))
		p.plan.agents = append(p.plan.agents, move)
		if moved {
			p.plan.movedAgents = append(p.plan.movedAgents, move)
		}
	}
	// F1s first: an F0 who steps down does it after the last of them left.
	p.applied(entity.RoleF1, func(r *entity.TreeReport, n *treeNode) {
		if n.Role != entity.RoleF0 {
			place(r, n)
		}
	})
	p.applied(entity.RoleF1, func(r *entity.TreeReport, n *treeNode) {
		if n.Role == entity.RoleF0 && n.wasRole == entity.RoleF0 {
			place(r, n)
		}
	})
}

// lastAgentLeft is the earliest time from since on at which an F0 has no F1 any more.
func (p *treePlanner) lastAgentLeft(f0 *treeNode, since time.Time) time.Time {
	since = latest(since, f0.LastAgentLeft)
	for _, n := range p.below[f0] {
		if n.wasRole != entity.RoleF1 {
			continue
		}
		since = latest(since, n.Start)
		if r := p.report[n.ClientID]; r != nil && !p.stays[n] && r.Tier == entity.RoleF2 { // he leaves in this plan, after the F0
			leaves := n.startsAt(r.Since, nil)
			since = latest(since, &leaves)
		}
	}
	return since
}

func (p *treePlanner) placeTraders() {
	// Uplines who become F2s leave their F2s behind, before anyone of them gets his next place. F1s go first: an F0 who
	// steps down does it after the last of them left.
	leave := func(r *entity.TreeReport, n *treeNode) {
		since := r.Since
		if n.Role == entity.RoleF0 {
			since = p.lastAgentLeft(n, since)
		}
		move := n.place(entity.RoleF2, nil, n.startsAt(since, nil))
		p.plan.leavers, p.plan.ended = append(p.plan.leavers, move), append(p.plan.ended, move)
		for _, f2 := range p.below[n] {
			if f2.parent != n || f2.Role != entity.RoleF2 { // he became an upline himself meanwhile
				continue
			}
			start := latest(move.At, f2.Start) // he may have joined after the date the broker reports now
			p.plan.orphans = append(p.plan.orphans, f2.place(entity.RoleF2, nil, move.At))
			f2.Start = &start
		}
	}
	for _, role := range []string{entity.RoleF1, entity.RoleF0} {
		p.applied(entity.RoleF2, func(r *entity.TreeReport, n *treeNode) {
			if n.Role == role && n.wasRole == role {
				leave(r, n)
			}
		})
	}
	p.applied(entity.RoleF2, func(r *entity.TreeReport, n *treeNode) {
		var upline *treeNode
		var uplineSince *time.Time
		if r.ParentClientID != "" {
			upline = p.client[r.ParentClientID]
			if uplineSince = upline.Start; upline.Role == entity.RoleF1 {
				uplineSince = upline.AgentSince
			}
		}
		if n.parent != upline {
			p.plan.traders = append(p.plan.traders, n.place(entity.RoleF2, upline, n.startsAt(r.Since, uplineSince)))
		}
	})
}
