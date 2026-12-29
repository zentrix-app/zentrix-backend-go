package service

import (
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

// treePlan is what a set of broker reports changes, in the order the changes must be made.
type treePlan struct {
	// before and after hold the F1s who stop being one before the F0 changes and after it.
	before, after leavers
	f0            *f0Change
	agents        []entity.TreeMove
	traders       []entity.TreeMove
	// problems has an entry per report, empty for an applied one.
	problems map[string]string
	nodes    []*treeNode
}

type leavers struct {
	agents []entity.TreeMove
	// orphans are their F2s, who have no agent until the broker names one.
	orphans []entity.TreeMove
}

type f0Change struct {
	old *treeNode // nil for the tenant's first F0
	new *treeNode
	at  time.Time
}

// treeNode is a member while the plan moves him.
type treeNode struct {
	entity.TreeMember
	parent *treeNode
	// was is where he stood before the sync.
	wasRole   string
	wasParent *uuid.UUID
}

func (n *treeNode) hasPlace() bool { return n.Role != entity.RoleF2 || n.parent != nil }

func (n *treeNode) place(role string, parent *treeNode, at time.Time) entity.TreeMove {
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
	f0      *treeNode
	// f0Since is when the F0 took over from another one, nil for a first F0, who counts from the beginning.
	f0Since *time.Time
	plan    *treePlan
}

// planTree decides what the reports change. Every reported client is among the members, as are the F0, all F1s, and the
// F2s of the F1s who are reported as something else.
func planTree(reports []entity.TreeReport, members []entity.TreeMember, f0Since *time.Time) *treePlan {
	p := &treePlanner{
		reports: reports, report: make(map[string]*entity.TreeReport, len(reports)),
		client: make(map[string]*treeNode, len(members)), nodes: make([]*treeNode, len(members)),
		f0Since: f0Since, plan: &treePlan{problems: make(map[string]string, len(reports))},
	}
	byID := make(map[uuid.UUID]*treeNode, len(members))
	for i, m := range members {
		n := &treeNode{TreeMember: m, wasRole: m.Role, wasParent: m.ParentID}
		p.nodes[i], p.client[m.ClientID], byID[m.ID] = n, n, n
		if m.Role == entity.RoleF0 {
			p.f0 = n
		}
	}
	for _, n := range p.nodes {
		if n.ParentID != nil {
			n.parent = byID[*n.ParentID]
		}
	}
	for i := range reports {
		p.report[reports[i].ClientID] = &reports[i]
	}
	p.plan.nodes = p.nodes

	current := p.f0
	next := p.nextF0()
	p.f0 = next
	p.check()
	p.moveUplines(current, next)
	p.placeReported()
	return p.plan
}

// f0Correction is the pending report that says the current F0 is something else, nil without one.
func (p *treePlanner) f0Correction() *entity.TreeReport {
	if p.f0 == nil {
		return nil
	}
	if own := p.report[p.f0.ClientID]; own != nil && own.Tier != entity.RoleF0 {
		return own
	}
	return nil
}

// f0Claim is when the broker last named the client of an F0 report as the F0. It is nil for a claim that counts no more: it
// was applied, and another client took the place since. Such a claim counts again once the broker takes that client's place
// back and names this one, as his upline or by repeating the report.
func (p *treePlanner) f0Claim(r *entity.TreeReport) *time.Time {
	at := r.ReportedAt
	if own := p.f0Correction(); own != nil {
		if own.ParentClientID == r.ClientID && own.ReportedAt.After(at) {
			at = own.ReportedAt
		}
		if !at.Before(own.ReportedAt) {
			return &at
		}
	}
	if r.Pending {
		return &at
	}
	return nil
}

// nextF0 returns the client whose F0 claim is the newest, or the current F0 when nobody's is. Claims of the same age are
// never decided here: a wrong F0 would be paid with everybody's money.
func (p *treePlanner) nextF0() *treeNode {
	next := p.f0
	var newest *time.Time
	if next != nil && next.Tier != nil && *next.Tier == entity.RoleF0 {
		newest = next.ReportedAt
	}
	tie := false
	for i := range p.reports {
		r := &p.reports[i]
		n := p.client[r.ClientID]
		if r.Tier != entity.RoleF0 || n == p.f0 {
			continue
		}
		claim := p.f0Claim(r)
		switch {
		case claim == nil:
		case newest == nil || claim.After(*newest):
			next, newest, tie = n, claim, false
		case claim.Equal(*newest):
			tie = true
		}
	}
	if tie {
		next = p.f0
	}
	for i := range p.reports {
		r := &p.reports[i]
		if r.Tier != entity.RoleF0 {
			continue
		}
		n := p.client[r.ClientID]
		problem := ""
		// An outdated claim of someone without a place, like a former F0's, changes nothing and needs nobody's attention.
		if r.Pending && n != next && n != p.f0 && (n.hasPlace() || tie && p.f0Claim(r).Equal(*newest)) {
			problem = contracts.TreeProblemAnotherF0
		}
		p.plan.problems[r.ClientID] = problem
	}
	return next
}

// check finds the reports that cannot be applied with p.f0 as the F0.
func (p *treePlanner) check() {
	for _, tier := range []string{entity.RoleF1, entity.RoleF2} { // an F2 depends on what his F1's report became
		for i := range p.reports {
			if r := &p.reports[i]; r.Tier == tier {
				p.plan.problems[r.ClientID] = p.problem(r)
			}
		}
	}
}

func (p *treePlanner) problem(r *entity.TreeReport) string {
	if p.f0 != nil && p.f0.ClientID == r.ClientID {
		return contracts.TreeProblemNoF0 // he stays until the broker names the next one
	}
	if r.ParentClientID == "" {
		return ""
	}
	if p.f0 == nil {
		return contracts.TreeProblemNoF0
	}
	if r.ParentClientID == p.f0.ClientID { // an F2 right below the F0 has no agent
		return ""
	}
	parent := p.client[r.ParentClientID]
	if r.Tier == entity.RoleF2 && p.staysF1(parent) {
		return ""
	}
	if parent == nil || parent.Role == entity.RoleF2 && parent.Tier == nil {
		return contracts.TreeProblemParentUnknown
	}
	if r.Tier == entity.RoleF1 {
		return contracts.TreeProblemParentNotF0
	}
	return contracts.TreeProblemParentNotF1
}

// staysF1 reports whether the member is an F1 once the plan is carried out.
func (p *treePlanner) staysF1(n *treeNode) bool {
	if n == nil || n == p.f0 {
		return false
	}
	r := p.report[n.ClientID]
	if r == nil || r.Tier == entity.RoleF0 {
		return n.Role == entity.RoleF1
	}
	return r.Tier == entity.RoleF1 && (n.Role == entity.RoleF1 || p.plan.problems[n.ClientID] == "")
}

// moveUplines ends the F1s who are none any more and changes the F0, in order of time: a demoted F1 belonged to whoever
// was F0 until then.
func (p *treePlanner) moveUplines(old, next *treeNode) {
	var change *f0Change
	if next != old {
		r := p.report[next.ClientID]
		since := r.Since
		if !r.Pending { // he had the place before; the correction tells from when the other one is something else
			since = p.report[old.ClientID].Since
		}
		change = &f0Change{old: old, new: next, at: next.startsAt(since, nil)}
		if old != nil {
			change.at = wholeSecond(latest(change.at, old.Start))
		}
	}

	below := map[*treeNode][]*treeNode{}
	for _, n := range p.nodes {
		if n.Role == entity.RoleF2 && n.parent != nil {
			below[n.parent] = append(below[n.parent], n)
		}
	}
	leave := func(to *leavers, f1 *treeNode, at time.Time) {
		to.agents = append(to.agents, f1.place(entity.RoleF2, nil, at))
		for _, f2 := range below[f1] {
			if f2.parent != f1 { // he became the F0 meanwhile
				continue
			}
			start := latest(at, f2.Start) // he may have joined after the date the broker reports now
			to.orphans = append(to.orphans, f2.place(entity.RoleF2, nil, at))
			f2.Start = &start
		}
	}
	type leaving struct {
		f1 *treeNode
		at time.Time
	}
	var later []leaving
	for i := range p.reports {
		r := &p.reports[i]
		f1 := p.client[r.ClientID]
		if r.Tier != entity.RoleF2 || f1.Role != entity.RoleF1 || p.plan.problems[r.ClientID] != "" {
			continue
		}
		if at := f1.startsAt(r.Since, nil); change != nil && at.After(change.at) {
			later = append(later, leaving{f1, at})
		} else {
			leave(&p.plan.before, f1, at)
		}
	}
	if change != nil {
		if next.Role == entity.RoleF1 {
			leave(&p.plan.before, next, change.at)
		}
		p.changeF0(change)
	}
	for _, l := range later {
		leave(&p.plan.after, l.f1, l.at)
	}
}

func (p *treePlanner) changeF0(c *f0Change) {
	p.plan.f0 = c
	if c.old != nil {
		c.old.place(entity.RoleF2, nil, c.at)
		p.f0Since = &c.at
		for _, n := range p.nodes {
			if n.Role == entity.RoleF1 && n.parent == c.old { // adopted; he became an F1 when he did
				start := latest(c.at, n.Start)
				n.parent, n.ParentID, n.Start = c.new, &c.new.ID, &start
			}
		}
	}
	c.new.place(entity.RoleF0, nil, c.at)
}

// placeReported gives everyone else the position the broker reported.
func (p *treePlanner) placeReported() {
	for _, tier := range []string{entity.RoleF1, entity.RoleF2} {
		for i := range p.reports {
			r := &p.reports[i]
			if r.Tier != tier || p.plan.problems[r.ClientID] != "" {
				continue
			}
			n := p.client[r.ClientID]
			if tier == entity.RoleF1 {
				if n.Role != entity.RoleF1 {
					p.plan.agents = append(p.plan.agents, n.place(entity.RoleF1, p.f0, n.startsAt(r.Since, p.f0Since)))
				}
				continue
			}
			var agent *treeNode
			var agentSince *time.Time
			if r.ParentClientID != "" && r.ParentClientID != p.f0.ClientID {
				agent = p.client[r.ParentClientID]
				agentSince = agent.LinkedAt
			}
			if n.parent != agent {
				p.plan.traders = append(p.plan.traders, n.place(entity.RoleF2, agent, n.startsAt(r.Since, agentSince)))
			}
		}
	}
}
