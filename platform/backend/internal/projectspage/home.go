package projectspage

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

// Concern is one thing on the Project Coordinator's queue. Priority is 0 for
// what is urgent, then 1, 2 and 3.
type Concern struct {
	Title, Project, Issue, Detail, Tone, Action, URL string
	Priority                                         int
	Due                                              *time.Time
}

// Home is the portfolio as the coordinator's dashboard reads it.
type Home struct {
	Projects, Active, InPlan, Evidence int
	Budget                             string
	// Queue is every readiness gap, overdue piece of work, partner follow-up
	// and review of the year, most urgent first.
	Queue []Concern
	// Next, Today, Watch and Portfolio are the cards under it.
	Next, Today, Watch, Portfolio *screensv1.PageBlock
}

const (
	workRead      = 200
	agendaShown   = 6
	watchShown    = 4
	projectsShown = 4
)

// work is one activity as the queue judges it.
type work struct {
	id, project, status, evidence, delivery, purpose, kind string
	school                                                 *string
	planned                                                *time.Time
}

// HomeOf reads the projects p manages or works on (every project for a
// country role) for the operating year.
func HomeOf(ctx context.Context, db schooldirectory.Querier, p auth.Principal, now time.Time) (Home, error) {
	scope, err := schooldirectory.ResolveScope(ctx, db, p, now)
	if err != nil {
		return Home{}, err
	}
	d, err := read(ctx, db, scope, filters{fy: schooldirectory.OperationalFY(now)})
	if err != nil {
		return Home{}, err
	}
	local := now.In(zone)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	list, err := d.readWork(ctx, db)
	if err != nil {
		return Home{}, err
	}
	h := Home{Projects: len(d.projects), Budget: ugx(d.budget())}
	active := map[string]bool{}
	for _, a := range d.acts {
		if a.inPlan() {
			active[a.projectID] = true
			h.InPlan++
		}
		if a.evidenceDue() {
			h.Evidence++
		}
	}
	h.Active = len(active)
	h.Queue = d.concerns(list, today)
	portfolio := d.portfolio(now)
	h.Next, h.Today = d.next(), d.agenda(list, today, h.InPlan)
	h.Watch, h.Portfolio = d.watch(portfolio), assigned(portfolio, h.Active)
	return h, nil
}

func (d *dashboard) readWork(ctx context.Context, db schooldirectory.Querier) ([]work, error) {
	rows, err := db.Query(ctx, `SELECT a.id, a.project_id, a.status, COALESCE(a.evidence_status, ''), COALESCE(a.delivery_type, ''),
  COALESCE(a.activity_purpose_text, ''), COALESCE(a.activity_type, ''), s.name, a.planned_date
  FROM activity a LEFT JOIN school s ON s.id = a.school_id WHERE a.deleted_at IS NULL AND a.project_id = ANY($1) AND (a.fy = $2 OR a.fiscal_year = $2)
   AND NOT (`+workcount.Completed("a")+`) AND a.status <> ALL('{cancelled,rejected,deferred,not_planned}') ORDER BY a.planned_date NULLS LAST, a.created_at, a.id LIMIT $3`,
		d.projectIDs(), d.fy, workRead)
	if err != nil {
		return nil, dbErr("the projects' work", err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (work, error) {
		var w work
		return w, row.Scan(&w.id, &w.project, &w.status, &w.evidence, &w.delivery, &w.purpose, &w.kind, &w.school, &w.planned)
	})
	if err != nil {
		return nil, dbErr("the projects' work", err)
	}
	return list, nil
}

func (d *dashboard) projectNames() map[string]string {
	names := map[string]string{}
	for _, p := range d.projects {
		names[p.id] = p.name
	}
	return names
}

func (w work) title() string {
	if w.school != nil && *w.school != "" {
		return *w.school
	}
	return "Project activity"
}

// judge is what a piece of work asks of the coordinator, false for nothing.
func (w work) judge(today time.Time) (Concern, bool) {
	c := Concern{Title: w.title(), Action: "Review activity", URL: "/my-plan/" + w.id, Due: w.planned, Tone: "danger"}
	switch {
	case in([]string{"returned", "returned_by_pl", "returned_by_ia"}, w.status):
		c.Issue, c.Detail = "Returned for correction", "Review the return reason and correct the activity."
	case w.planned != nil && w.planned.Before(today) && in([]string{"scheduled", "rescheduled", "in_progress"}, w.status):
		c.Issue, c.Detail = "Overdue activity", "The planned date has passed without completion."
	case in([]string{"returned", "rejected"}, w.evidence):
		c.Issue, c.Detail = "Evidence needs correction", "Update the evidence requested by the reviewer."
	case in([]string{"completed", "evidence_uploaded"}, w.status) && w.evidence != "accepted":
		c.Issue, c.Detail = "Evidence needs attention", "Delivery is recorded, but the evidence workflow is incomplete."
		c.Tone, c.Priority = "warning", 1
	case w.delivery == "partner" && w.status == "assigned_to_partner":
		c.Issue, c.Detail = "Partner confirmation pending", "Follow up with the assigned partner on delivery readiness."
		c.Tone, c.Priority = "warning", 1
	case w.status == "awaiting_ia_verification":
		c.Issue, c.Detail = "IA review pending", "The activity is waiting for verification."
		c.Tone, c.Priority = "info", 2
	default:
		return c, false
	}
	return c, true
}

func (d *dashboard) concerns(list []work, today time.Time) []Concern {
	names, budget := d.projectNames(), d.budgetBy()
	out := []Concern{}
	for _, p := range d.projects {
		if over := budget[p.id] - p.ceiling; p.ceiling > 0 && over > 0 {
			out = append(out, Concern{Title: p.name, Project: p.name, Issue: "Budget variance", Tone: "danger", Action: "Review budget",
				Detail: "Planned cost is " + ugx(over) + " over the project ceiling.", URL: "/projects/" + p.id + "#budget-execution"})
		}
	}
	for _, w := range list {
		if c, asks := w.judge(today); asks {
			c.Project = names[w.project]
			out = append(out, c)
		}
	}
	for _, q := range d.queue() {
		if q.state == "In My Plan" || q.state == "Scheduled" {
			continue
		}
		c := Concern{Title: q.school, Project: names[q.project], Issue: q.state, Detail: "Move this school to its next project-planning step.",
			Tone: "info", Action: q.action, URL: q.href, Priority: 2}
		if q.state == "SSA Required" {
			c.Priority, c.Tone = 1, "warning"
		}
		out = append(out, c)
	}
	slices.SortStableFunc(out, func(a, b Concern) int {
		if a.Priority != b.Priority {
			return a.Priority - b.Priority
		}
		day := func(c Concern) time.Time {
			if c.Due == nil {
				return today
			}
			return *c.Due
		}
		if n := day(a).Compare(day(b)); n != 0 {
			return n
		}
		if n := strings.Compare(strings.ToLower(a.Project), strings.ToLower(b.Project)); n != 0 {
			return n
		}
		return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
	})
	return out
}

func meter(label, value string, percent int) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Meter{Meter: &screensv1.PageMeter{Label: label, Value: value,
		Fraction: min(float64(percent)/100, 1)}}}
}

// next is the first project's next step.
func (d *dashboard) next() *screensv1.PageBlock {
	if len(d.projects) == 0 {
		return panel("Next milestone", "", text("Assigned projects will appear here."))
	}
	p := d.projects[0]
	c := d.countsBy()[p.id]
	done := percent(int64(c.closed), int64(c.total))
	status, _ := statusBand(done, c.total)
	noSSA := map[string]bool{}
	for _, a := range d.assignments {
		if s, ok := d.live[a.schoolID]; ok && a.projectID == p.id && s.ssa == "not_done" {
			noSSA[a.schoolID] = true
		}
	}
	step := "All project schools have a current SSA. Schedule support activities."
	if n := len(noSSA); n > 0 {
		step = "Schedule SSA visits for " + plural(n, "school") + " without a current assessment."
	}
	return panel("Next milestone", p.name, text(step), meter(fmt.Sprintf("%d%% complete", done), status, done),
		links(link("Go to Planning", "/projects/planning?"+url.Values{"project": {p.id}}.Encode())))
}

func dataRow(label, meta, value, tone string) *screensv1.PageDataRow {
	return &screensv1.PageDataRow{Label: label, Meta: meta, Value: value, Tone: tone}
}

func (d *dashboard) agenda(list []work, today time.Time, inPlan int) *screensv1.PageBlock {
	names := d.projectNames()
	ls := []*screensv1.PageLink{}
	for _, w := range list {
		if w.planned == nil || !w.planned.Equal(today) || len(ls) == agendaShown {
			continue
		}
		purpose := w.purpose
		if purpose == "" {
			purpose = myplan.TypeLabel(w.kind)
		}
		ls = append(ls, &screensv1.PageLink{Text: w.title(), Caption: names[w.project] + " · " + purpose, Href: "/my-plan/" + w.id})
	}
	subtitle := fmt.Sprintf("%d activities in the current plan", inPlan)
	if inPlan == 1 {
		subtitle = "1 activity in the current plan"
	}
	card := panel("Today", subtitle)
	if len(ls) == 0 {
		card.GetPanel().Items = append(card.GetPanel().Items, text("No project activities are scheduled for today."))
	} else {
		card.GetPanel().Items = append(card.GetPanel().Items, links(ls...))
	}
	card.GetPanel().Items = append(card.GetPanel().Items, links(link("Open plan", "/projects/my-plan?period=week")))
	return card
}

// watch is the projects behind plan or planned over their ceiling.
func (d *dashboard) watch(portfolio []portfolioRow) *screensv1.PageBlock {
	budget := d.budgetBy()
	ls := []*screensv1.PageLink{}
	for i, r := range portfolio {
		over := budget[r.id] - d.projects[i].ceiling
		reason, to := "", "/projects/planning?"+url.Values{"project": {r.id}}.Encode()
		switch {
		case d.projects[i].ceiling > 0 && over > 0:
			reason, to = "Planned cost is "+ugx(over)+" over the ceiling.", "/projects/"+r.id+"#budget-execution"
		case r.status == "Behind":
			reason = "Delivery is behind the current project plan."
		case r.status == "At Risk":
			reason = "Delivery needs a coordinator review."
		default:
			continue
		}
		if len(ls) < watchShown {
			ls = append(ls, &screensv1.PageLink{Text: r.name, Caption: fmt.Sprintf("%s %d%% complete", reason, r.completion), Href: to})
		}
	}
	if len(ls) == 0 {
		return panel("Projects to watch", "", text("No active projects are currently behind plan."))
	}
	return panel("Projects to watch", "", links(ls...))
}

func assigned(portfolio []portfolioRow, active int) *screensv1.PageBlock {
	card := panel("Your projects", fmt.Sprintf("%d active of %d", active, len(portfolio)))
	if len(portfolio) == 0 {
		card.GetPanel().Items = append(card.GetPanel().Items, text("No projects are assigned to you."))
		return card
	}
	rows := []*screensv1.PageDataRow{}
	for _, r := range portfolio[:min(len(portfolio), projectsShown)] {
		meta := plural(r.schools, "school")
		if r.partner != "—" {
			meta += " · " + r.partner
		}
		rows = append(rows, dataRow(r.name, meta, r.status, r.tone))
	}
	card.GetPanel().Items = append(card.GetPanel().Items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Rows{Rows: &screensv1.PageDataRows{Rows: rows}}},
		links(link("View all", "/projects")))
	return card
}
