package teamtargets

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/allocations"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/mytargets"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pydecimal"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/targets"
)

// What the page does when no other application keeps it: the team's Projects
// and milestones as tables of their own, and the notices and catch-up plans
// opening the page brings up to date.

// assignedBlocks are Supervised-Team Project Priorities and Supervised-Team
// Milestone Allocations, for a team that holds either.
func (d *data) assignedBlocks(ctx context.Context, db schooldirectory.Querier) ([]*screensv1.PageBlock, error) {
	projects := &screensv1.PageTable{Title: "Supervised-Team Project Priorities",
		Subtitle:     "Projects assigned by IA, the Country Director, or Admin. Manager personal Project work remains on My Targets.",
		Columns:      columns("Team member", "Project priority", "Interventions", "Schools", "Activities", "Completed", "Planning state"),
		EmptyMessage: "No Projects assigned to this team scope"}
	steps := &screensv1.PageTable{Title: "Supervised-Team Milestone Allocations",
		Subtitle:     "Manager personal targets remain on My Targets. This table contains only the selected supervised team’s approved allocations and canonical actuals.",
		Columns:      columns("Team member", "Source milestone", "Allocated target", "Actual", "Progress", "Risk", "Linked Activities", "Activity or data source"),
		EmptyMessage: "No approved supervised-team milestone allocations"}
	for _, r := range d.t.rows {
		if r.member.StaffID == "" {
			continue
		}
		held, err := mytargets.ProjectsOf(ctx, db, r.member.UserID, r.member.StaffID, d.fy)
		if err != nil {
			return nil, err
		}
		for _, p := range held {
			projects.Rows = append(projects.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: r.member.Name, Strong: true},
				{Text: p.Name + " (" + p.Role + ")", Href: p.PlanningURL}, {Text: orDash(p.Interventions)}, {Text: strconv.Itoa(p.Schools) + " (" + p.Breakdown + ")"},
				{Text: strconv.Itoa(p.Activities)}, {Text: strconv.Itoa(p.Completed)}, {Text: p.Status}}})
		}
		milestones, err := allocations.Personal(ctx, db, r.member.StaffID, d.fy, d.month)
		if err != nil {
			return nil, err
		}
		for _, m := range milestones {
			progress := "0%"
			if m.Progress != nil {
				progress = allocations.Repr(*m.Progress) + "%"
			}
			steps.Rows = append(steps.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: r.member.Name, Strong: true},
				{Text: m.Title + " (" + m.Priority + ")"}, {Text: figure(m.FYPlan)}, {Text: figure(m.FYActual)}, {Text: progress}, {Text: m.Class.Label},
				{Text: strconv.Itoa(m.Linked)}, {Text: m.DataSource}}})
		}
	}
	return []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Table{Table: projects}}, {Kind: &screensv1.PageBlock_Table{Table: steps}}}, nil
}

func columns(labels ...string) []*screensv1.PageColumn {
	out := make([]*screensv1.PageColumn, len(labels))
	for i, l := range labels {
		out[i] = &screensv1.PageColumn{Label: l}
	}
	return out
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// figure is a quantity without its empty decimals.
func figure(v pydecimal.Decimal) string {
	if whole := v.Quantize(0); whole.Cmp(v) == 0 {
		return whole.String()
	}
	return v.String()
}

// Risk is a team member off pace this month (_notify_risk).
type Risk struct {
	UserID, Name, Status, Body string
	// Told is whether the Lead already has the notice of this risk level.
	Told bool
}

// Due is what opening the page brings up to date.
type Due struct {
	Risks []Risk
	// Recovered are members back on pace who still hold a live risk notice.
	Recovered []string
	// Plans are the catch-up plans whose recovery work moved on, and the
	// status each now has.
	Plans map[string]string
}

// Outstanding reads what opening the page for these choices should bring up
// to date.
func Outstanding(ctx context.Context, db schooldirectory.Querier, p auth.Principal, raw map[string]string, now time.Time) (Due, error) {
	due := Due{Plans: map[string]string{}}
	today, operational := periodAt(now)
	d, err := read(ctx, db, p, readQuery(raw), today, operational)
	if err != nil {
		return due, err
	}
	if d.current {
		if err := d.outstandingRisks(ctx, db, p.UserID, &due); err != nil {
			return due, err
		}
	}
	plans, err := runningPlans(ctx, db, p.UserID, d.fy)
	if err != nil {
		return due, err
	}
	for _, plan := range plans {
		if len(plan.ids) == 0 {
			continue
		}
		next, err := planStatus(ctx, db, plan.ids)
		if err != nil {
			return due, err
		}
		if next != "" && next != plan.status {
			due.Plans[plan.id] = next
		}
	}
	return due, nil
}

func (d *data) outstandingRisks(ctx context.Context, db schooldirectory.Querier, lead string, due *Due) error {
	atRisk := map[string]bool{}
	for _, r := range d.t.where("High Risk", "Critical") {
		atRisk[r.member.UserID] = true
		told, err := riskTold(ctx, db, lead, r)
		if err != nil {
			return err
		}
		pct := 0
		if r.MonthPct != nil {
			pct = *r.MonthPct
		}
		due.Risks = append(due.Risks, Risk{UserID: r.member.UserID, Name: r.member.Name, Status: r.Status, Told: told,
			Body: fmt.Sprintf("%s is at %d%% against an expected pace of %d%% for %s.", r.member.Name, pct, r.Pace, targets.MonthLabel(d.fy, d.month))})
	}
	for _, r := range d.t.rows {
		if atRisk[r.member.UserID] {
			continue
		}
		stale, err := riskStale(ctx, db, []string{r.member.UserID})
		if err != nil {
			return err
		}
		if stale {
			due.Recovered = append(due.Recovered, r.member.UserID)
		}
	}
	return nil
}

// periodAt is today in Kampala and the year it falls in.
func periodAt(now time.Time) (time.Time, string) {
	l := now.In(kampala)
	fy := l.Year()
	if l.Month() >= time.October {
		fy++
	}
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC), strconv.Itoa(fy)
}

// runningPlan is a decided catch-up plan and the activities it made.
type runningPlan struct {
	id, status string
	ids        []string
}

func runningPlans(ctx context.Context, db schooldirectory.Querier, lead, fy string) ([]runningPlan, error) {
	rows, err := db.Query(ctx, `SELECT id, status, COALESCE(created_activity_ids, '[]'::jsonb) FROM target_catchup_plan
		WHERE pl_user_id = $1 AND fy = $2 AND status IN ('approved', 'scheduled', 'in_progress')`, lead, fy)
	if err != nil {
		return nil, fmt.Errorf("teamtargets: the catch-up plans: %w", err)
	}
	defer rows.Close()
	out := []runningPlan{}
	for rows.Next() {
		var p runningPlan
		var raw []byte
		if err := rows.Scan(&p.id, &p.status, &raw); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(raw, &p.ids)
		out = append(out, p)
	}
	return out, rows.Err()
}

// Team are the members the reader supervises.
func Team(ctx context.Context, db schooldirectory.Querier, p auth.Principal, now time.Time) ([]Member, error) {
	today, _ := periodAt(now)
	scope, err := schooldirectory.ResolveScope(ctx, db, p, today)
	if err != nil {
		return nil, err
	}
	return supervisedUsers(ctx, db, p, scope)
}

// PlanStatusLabel is a catch-up plan's status in words.
func PlanStatusLabel(status string) string {
	if label := rules.CatchUpStatuses[status]; label != "" {
		return label
	}
	return status
}
