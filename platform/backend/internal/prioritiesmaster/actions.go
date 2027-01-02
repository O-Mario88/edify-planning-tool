package prioritiesmaster

import (
	"context"
	"fmt"
	"net/url"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/targets"
)

// The page's own controls (internal/targetdesk saves them), drawn only when
// no other application keeps the page.

// controls are what the reader may do to the year's plan.
type controls struct {
	role  string
	state map[string]milestoneState
}

type milestoneState struct {
	status string
	// undefined: the milestone still needs its measure defined.
	undefined, active bool
}

func readControls(ctx context.Context, db schooldirectory.Querier, role, fy string) (*controls, error) {
	rows, err := db.Query(ctx, `SELECT m.id, m.definition_status, m.requires_definition, m.active FROM hr_priority_milestone m
 JOIN hr_strategic_priority p ON p.id = m.priority_id WHERE p.fy = $1`, fy)
	if err != nil {
		return nil, fmt.Errorf("prioritiesmaster: reading the milestones' states: %w", err)
	}
	defer rows.Close()
	c := &controls{role: role, state: map[string]milestoneState{}}
	for rows.Next() {
		var id string
		var s milestoneState
		if err := rows.Scan(&id, &s.status, &s.undefined, &s.active); err != nil {
			return nil, fmt.Errorf("prioritiesmaster: reading a milestone's state: %w", err)
		}
		c.state[id] = s
	}
	return c, rows.Err()
}

func (c *controls) may(right string) bool { return rbac.Grants(c.role, right) }

// milestone are one milestone's buttons.
func (c *controls) milestone(id string) []*screensv1.PageAction {
	base, s := StrategicPath+"/milestones/"+url.PathEscape(id)+"/", c.state[id]
	out := []*screensv1.PageAction{}
	if s.undefined && c.may("milestones.define") {
		out = append(out, desk.Button("Define metric", base+"define", true))
	}
	if s.status == "defined" && c.may("strategicPriorities.approve") {
		out = append(out, desk.Button("Approve definition", base+"approve", true))
	}
	if s.active && c.may("milestones.allocate") && c.may("strategicPriorities.allocate") {
		out = append(out, desk.Button("Allocate", base+"allocate", false))
	}
	if c.may("strategicPriorities.edit") {
		out = append(out, desk.Menu("Edit targets", base+"edit"), desk.Menu("Remove milestone", base+"remove"))
	}
	return out
}

// group are a priority's own.
func (c *controls) group(id string) []*screensv1.PageAction {
	if !c.may("strategicPriorities.edit") {
		return nil
	}
	return []*screensv1.PageAction{desk.Menu("Remove priority", StrategicPath+"/priorities/"+url.PathEscape(id)+"/remove")}
}

// agreement is where the country's priorities stand with the Regional Vice
// President.
func agreement(a *targets.Agreement) []*screensv1.PageBlock {
	if a == nil {
		return nil
	}
	state, tone := "Waiting for the Regional Vice President's answer. The Country Director publishes them once they are agreed", "warning"
	on := func() string { return a.On.In(homecountry.Zone()).Format("2 Jan 2006") }
	switch {
	case a.Agreed():
		state, tone = "Agreed by "+a.By+" on "+on(), "success"
	case a.Published:
		return nil // published before the Vice President was asked
	case a.Open == 1:
		state = "1 figure is still to be confirmed by the Country Director"
	case a.Open > 1:
		state = fmt.Sprintf("%d figures are still to be confirmed by the Country Director", a.Open)
	case a.Action != "":
		state = a.By + " asked for changes on " + on()
	}
	return []*screensv1.PageBlock{pagedraw.Card("Agreement on "+homecountry.Name+"'s priorities", "Country Director and Regional Vice President", pagedraw.Text(state, tone))}
}

// answers is the Vice President's own button, while an answer is wanted.
func answers(a *targets.Agreement, role, fy string) []*screensv1.PageAction {
	if a == nil || role != "RegionalVicePresident" || a.Open > 0 || a.Published || a.Agreed() {
		return nil
	}
	return []*screensv1.PageAction{desk.Button("Review "+homecountry.Name+"'s priorities", StrategicPath+"/agree/"+url.PathEscape(fy), true)}
}

// cycle is the draft cycle's approval.
func (c *controls) cycle(id, status string) []*screensv1.PageAction {
	if id == "" || status != "draft" || !c.may("strategicPriorities.approve") {
		return nil
	}
	return []*screensv1.PageAction{desk.Button("Approve FY cycle", StrategicPath+"/cycles/"+url.PathEscape(id)+"/approve", true)}
}
