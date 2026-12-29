package regional

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/allocations"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/frontdoor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loans/ledger"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolevidence"
)

// The oversight pages: one per field of work, each by country.

var monthNames = []string{"Oct", "Nov", "Dec", "Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep"}

// place is a calendar month's place in the fiscal year, October first.
func place(month int) int { return (month + 2) % 12 }

// Countries.

func (v *view) countryPages(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) == 1 && args[0] != "" {
		return v.countryPage(strings.ToUpper(args[0]))
	}
	if len(args) > 1 {
		return nil, pagegate.ErrNotAvailable
	}
	list, err := v.s.programme(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	purse, err := v.s.money(v.ctx, v.ids(), v.fy)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, c := range v.countries {
		if v.s.elsewhere(c) {
			rows = append(rows, blank(link(c.Name, v.at(Root+"/countries/"+strings.ToLower(c.Code))), 10))
			continue
		}
		p := list[c.ID]
		done := share(p.Delivered, p.Planned)
		rows = append(rows, row(link(c.Name, v.at(Root+"/countries/"+strings.ToLower(c.Code))), cell(v.directorOf(c)), cell(count(p.Schools)), cell(percent(share(p.Assessed, p.Schools))), cell(decimal(p.SSA)),
			cell(percent(share(p.Visited, p.Schools))), cell(percent(share(p.Trained, p.Schools))), &screensv1.PageCell{Text: percent(done), Tone: tone(done)}, cell(count(p.Overdue)), cell(percent(purse[c.ID].use()))))
	}
	t := total(list, v.countries)
	h := v.header("Countries", "Each country's programme, plan and budget this year.")
	if v.may(orgstructure.Recommend) {
		h.Actions = append(h.Actions, desk.Button("Add recommendation", v.at(Root+"/recommendations/new"), true))
	}
	return v.answer(h, v.filters(true), strip("",
		metric("Countries", count(len(v.countries)), "", ""), metric("Schools", count(t.Schools), plural(t.Core, "core school", "core schools"), ""),
		metric("Work delivered", percent(share(t.Delivered, t.Planned)), of(t.Delivered, t.Planned)+" activities", ""),
		metric("Overdue activities", count(t.Overdue), "Planned day passed, not started", ""),
		metric("SSA coverage", percent(share(t.Assessed, t.Schools)), "Average "+decimal(t.SSA), "")),
		table("Country performance", "No country in this region yet.", []*screensv1.PageColumn{col("Country"), col("Country Director"), num("Schools"), num("SSA coverage"), num("SSA average"), num("Visit coverage"),
			num("Training coverage"), num("Work delivered"), num("Overdue"), num("Budget used")}, rows)), nil
}

func (v *view) directorOf(c orgstructure.Country) string {
	names := []string{}
	for _, a := range v.Structure.Reports(v.region.ID) {
		if a.Position.Key == orgstructure.CD && slices.Contains(a.Countries, c) {
			names = append(names, a.Name)
		}
	}
	if len(names) == 0 {
		return "Vacant"
	}
	return strings.Join(names, ", ")
}

func (v *view) countryPage(code string) (*screensv1.GetPageResponse, error) {
	i := slices.IndexFunc(v.allowed, func(c orgstructure.Country) bool { return c.Code == code })
	if i < 0 {
		return nil, pagegate.ErrNotAvailable
	}
	c := v.allowed[i]
	v.countries, v.country = []orgstructure.Country{c}, ""
	if v.s.elsewhere(c) {
		return v.answer(&screensv1.PageHeader{Eyebrow: v.region.Name, Title: c.Name, Description: c.Name + ownWords, BackLabel: "Countries", BackHref: v.at(Root + "/countries")}, nil), nil
	}
	list, err := v.s.programme(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	purse, err := v.s.money(v.ctx, v.ids(), v.fy)
	if err != nil {
		return nil, err
	}
	p, m := list[c.ID], purse[c.ID]
	months, err := v.monthChart()
	if err != nil {
		return nil, err
	}
	priorities, err := v.countryPriorities(c)
	if err != nil {
		return nil, err
	}
	risks := []*screensv1.PageRow{}
	risk := func(what, detail string, found bool, tone string) {
		if found {
			risks = append(risks, row(cell(what), cell(detail), badge(map[string]string{"danger": "High", "warning": "Watch"}[tone], tone)))
		}
	}
	risk("Overdue work", plural(p.Overdue, "activity's planned day has passed", "activities' planned days have passed"), p.Overdue > 0, map[bool]string{true: "danger", false: "warning"}[p.Overdue*10 > p.Planned])
	risk("Low SSA scores", plural(p.LowSSA, "school averages under 5", "schools average under 5"), p.LowSSA > 0, "warning")
	risk("SSA not confirmed", plural(p.Schools-p.Assessed, "school has no confirmed SSA this year", "schools have no confirmed SSA this year"), p.Schools > p.Assessed, "warning")
	risk("Budget waiting", plural(m.MonthsWaiting, "monthly budget waits for the RVP", "monthly budgets wait for the RVP"), m.MonthsWaiting > 0, "warning")
	risk("No Country Director", "The position is vacant", v.directorOf(c) == "Vacant", "danger")
	h := &screensv1.PageHeader{Eyebrow: v.region.Name, Title: c.Name, Description: "Country Director: " + v.directorOf(c), BackLabel: "Countries", BackHref: v.at(Root + "/countries")}
	if v.may(orgstructure.Recommend) {
		h.Actions = append(h.Actions, desk.Button("Add recommendation", Root+"/recommendations/new?country="+c.Code, true))
	}
	if v.may(orgstructure.TasksAssign) {
		for _, a := range v.Structure.Reports(v.region.ID) {
			if a.Position.Key == orgstructure.CD && slices.Contains(a.Countries, c) {
				h.Actions = append(h.Actions, desk.Button("Assign task", Root+"/tasks/assign?person="+a.UserID, false))
				break
			}
		}
	}
	return v.answer(h, v.filters(false), strip("Programme",
		metric("Schools", count(p.Schools), fmt.Sprintf("%s core, %s client, %s champion", count(p.Core), count(p.Client), count(p.Champion)), ""),
		metric("SSA coverage", percent(share(p.Assessed, p.Schools)), "Average "+decimal(p.SSA), ""),
		metric("Visit coverage", percent(share(p.Visited, p.Schools)), of(p.Visited, p.Schools)+" schools", ""),
		metric("Training coverage", percent(share(p.Trained, p.Schools)), of(p.Trained, p.Schools)+" schools", ""),
		metric("Staff", count(p.Staff), "", "")),
		strip("Work plan and budget",
			metric("Planned", count(p.Planned), "Activities this year", ""), metric("Delivered", count(p.Delivered), percent(share(p.Delivered, p.Planned)), ""),
			metric("Verified", count(p.Verified), "By Impact Assessment", ""), metric("Approved budget", money(m.Currency, m.Envelope), plural(m.MonthsApproved, "month approved", "months approved"), ""),
			metric("Budget used", percent(m.use()), money(m.Currency, m.Paid)+" paid out", "")),
		months, priorities,
		table("Operational risks", "Nothing flagged.", []*screensv1.PageColumn{col("Risk"), col("Detail"), col("Level")}, risks)), nil
}

// countryPriorities is the country's approved priorities and their progress,
// as its Country Director's own page adds them up.
func (v *view) countryPriorities(c orgstructure.Country) (*screensv1.PageBlock, error) {
	rows := []*screensv1.PageRow{}
	for _, a := range v.Structure.Reports(v.region.ID) {
		if a.Position.Key != orgstructure.CD || a.StaffID == "" || !slices.Contains(a.Countries, c) {
			continue
		}
		contract, err := v.s.contract(v.ctx, a, v.fy, v.today)
		if err != nil {
			return nil, err
		}
		for _, r := range contract.Rows {
			target, _ := r.Target.Float64()
			actual, _ := r.Actual.Float64()
			rows = append(rows, row(&screensv1.PageCell{Text: r.Title, Strong: true}, cell(r.Priority), cell(strings.TrimSpace(amount(target)+" "+r.Unit)), cell(amount(actual)), &screensv1.PageCell{Text: percent(r.Pct), Tone: tone(r.Pct)}))
		}
		break
	}
	return paged("Country priorities", "No approved country priority this year.", []*screensv1.PageColumn{col("Milestone"), col("Priority"), num("Target"), num("Achieved"), num("Progress")}, rows, v.query, "priorities_page"), nil
}

// Work plan.

func (v *view) monthChart() (*screensv1.PageBlock, error) {
	list, err := v.s.months(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	planned, delivered := make([]float64, 12), make([]float64, 12)
	for _, m := range list {
		planned[place(m.Month)] += float64(m.Planned)
		delivered[place(m.Month)] += float64(m.Delivered)
	}
	return bars("Work by month", "Activities planned for the month, and how many of them are delivered.", monthNames, series("Planned", planned), series("Delivered", delivered)), nil
}

func (v *view) workPlan([]string) (*screensv1.GetPageResponse, error) {
	list, err := v.s.programme(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	months, err := v.s.months(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	chart, err := v.monthChart()
	if err != nil {
		return nil, err
	}
	quarter := map[string][4][2]int{}
	for _, m := range months {
		q := quarter[m.Country]
		q[place(m.Month)/3][0] += m.Planned
		q[place(m.Month)/3][1] += m.Delivered
		quarter[m.Country] = q
	}
	rows := []*screensv1.PageRow{}
	for _, c := range v.countries {
		if v.s.elsewhere(c) {
			rows = append(rows, blank(link(c.Name, v.at(Root+"/countries/"+strings.ToLower(c.Code))), 8))
			continue
		}
		p := list[c.ID]
		r := row(link(c.Name, v.at(Root+"/countries/"+strings.ToLower(c.Code))))
		for _, q := range quarter[c.ID] {
			r.Cells = append(r.Cells, cell(of(q[1], q[0])))
		}
		done := share(p.Delivered, p.Planned)
		r.Cells = append(r.Cells, cell(of(p.Delivered, p.Planned)), &screensv1.PageCell{Text: percent(done), Tone: tone(done)}, cell(count(p.Overdue)))
		rows = append(rows, r)
	}
	t := total(list, v.countries)
	milestones, err := v.milestones("")
	if err != nil {
		return nil, err
	}
	tasks, err := v.readTasks("t.region_id = $1::uuid AND x.fy = $2 AND x.status NOT IN ('verified', 'cancelled') AND ($3 OR x.assignee_id = $4) ORDER BY x.due_date, x.id", v.region.ID, v.fy, v.leads(), v.Person.UserID)
	if err != nil {
		return nil, err
	}
	return v.answer(v.header("Regional Work Plan", "What the countries planned, what they delivered and what the region still owes."), v.filters(true), strip("",
		metric("Planned", count(t.Planned), "Activities this year", ""), metric("Delivered", count(t.Delivered), percent(share(t.Delivered, t.Planned)), ""),
		metric("Verified", count(t.Verified), "By Impact Assessment", ""), metric("Overdue", count(t.Overdue), "Planned day passed, not started", "")),
		chart,
		table("By country and quarter", "No country in this region yet.", []*screensv1.PageColumn{col("Country"), num("Q1 Oct–Dec"), num("Q2 Jan–Mar"), num("Q3 Apr–Jun"), num("Q4 Jul–Sep"), num("Year"), num("Delivered"), num("Overdue")}, rows),
		milestones, v.taskTable("Open regional tasks", "No open task.", tasks, v.leads())), nil
}

// Program oversight.

func (v *view) programs([]string) (*screensv1.GetPageResponse, error) {
	list, err := v.s.programme(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	main, core, reach := []*screensv1.PageRow{}, []*screensv1.PageRow{}, []*screensv1.PageRow{}
	names, visited, trained, assessed := []string{}, []float64{}, []float64{}, []float64{}
	or0 := func(p *float64) float64 {
		if p == nil {
			return 0
		}
		return float64(int(*p*10+0.5)) / 10
	}
	for _, c := range v.countries {
		p := list[c.ID]
		here := v.at(Root+"/programs", "country", c.Code)
		if v.s.elsewhere(c) {
			main, core, reach = append(main, blank(link(c.Name, here), 10)), append(core, blank(link(c.Name, here), 7)), append(reach, blank(link(c.Name, here), 7))
			continue
		}
		main = append(main, row(link(c.Name, here), cell(count(p.Schools)), cell(count(p.Clusters)), cell(percent(share(p.Assessed, p.Schools))), cell(decimal(p.SSA)), cell(count(p.LowSSA)),
			cell(percent(share(p.Visited, p.Schools))), cell(percent(share(p.Trained, p.Schools))), cell(of(p.Delivered, p.Planned)), cell(count(p.Overdue))))
		core = append(core, row(link(c.Name, here), cell(count(p.Core)), cell(percent(share(p.CoreAssessed, p.Core))), cell(percent(share(p.CoreVisited, p.Core))), cell(percent(share(p.CoreTrained, p.Core))),
			cell(count(p.Champion)), cell(count(p.Client))))
		reach = append(reach, row(link(c.Name, here), cell(count(p.Trainings)), cell(big(p.Teachers)), cell(big(p.Leaders)), cell(big(p.Students)), cell(count(p.Projects)), cell(of(p.ProjectDelivered, p.ProjectActivities))))
		names = append(names, c.Name)
		visited, trained, assessed = append(visited, or0(share(p.Visited, p.Schools))), append(trained, or0(share(p.Trained, p.Schools))), append(assessed, or0(share(p.Assessed, p.Schools)))
	}
	t := total(list, v.countries)
	leads, err := v.leadsTable()
	if err != nil {
		return nil, err
	}
	interventions, err := v.ssaByIntervention()
	if err != nil {
		return nil, err
	}
	h := v.header("Program Oversight", "Schools, SSA, training, visits, projects and impact across the countries.")
	v.advises(h)
	return v.answer(h, v.filters(true), strip("",
		metric("Schools", count(t.Schools), plural(t.Clusters, "cluster", "clusters"), ""), metric("SSA coverage", percent(share(t.Assessed, t.Schools)), "Average "+decimal(t.SSA), ""),
		metric("Visit coverage", percent(share(t.Visited, t.Schools)), of(t.Visited, t.Schools)+" schools", ""), metric("Training coverage", percent(share(t.Trained, t.Schools)), of(t.Trained, t.Schools)+" schools", ""),
		metric("Teachers and leaders", big(t.Teachers+t.Leaders), "Attendances at delivered trainings", ""), metric("Students in schools served", big(t.Students), "Enrolment of visited or trained schools", "")),
		bars("Coverage by country (%)", "Share of open schools reached this year.", names, series("SSA", assessed), series("Visits", visited), series("Training", trained)),
		table("Country program performance", "No country in this region yet.", []*screensv1.PageColumn{col("Country"), num("Schools"), num("Clusters"), num("SSA coverage"), num("SSA average"), num("SSA under 5"), num("Visits"), num("Training"), num("Activities delivered"), num("Overdue")}, main),
		table("Core and champion schools", "", []*screensv1.PageColumn{col("Country"), num("Core schools"), num("Core with SSA"), num("Core visited"), num("Core trained"), num("Champion schools"), num("Client schools")}, core),
		table("People reached and Special Projects", "", []*screensv1.PageColumn{col("Country"), num("Trainings held"), num("Teachers"), num("Leaders"), num("Students"), num("Projects"), num("Project activities")}, reach),
		interventions, leads), nil
}

// advises offers a recommendation to whoever may make one here.
func (v *view) advises(h *screensv1.PageHeader) {
	if v.may(orgstructure.Recommend) {
		h.Actions = append(h.Actions, desk.Button("Add recommendation", v.at(Root+"/recommendations/new"), true))
	}
}

func (v *view) ssaByIntervention() (*screensv1.PageBlock, error) {
	type line struct {
		Name            string
		Average         float64
		Schools, Below5 int
	}
	list, err := cached(v.ctx, v.s, "ssa/"+v.fy+"/"+strings.Join(v.ids(), ","), func(ctx context.Context) ([]line, error) {
		v := v.under(ctx)
		rows, err := v.s.db.Query(v.ctx, `WITH `+placed+`, latest AS (SELECT DISTINCT ON (r.school_id) r.id FROM ssa_record r JOIN placed p ON p.id = r.school_id
   WHERE r.fy = $2 AND r.deleted_at IS NULL AND r.verification_status = 'confirmed' ORDER BY r.school_id, r.date_of_ssa DESC, r.id)
 SELECT x.intervention, avg(x.score)::float8, count(*), count(*) FILTER (WHERE x.score < 5) FROM ssa_score x JOIN latest l ON l.id = x.ssa_record_id GROUP BY 1 ORDER BY 2, 1`, v.ids(), v.fy)
		if err != nil {
			return nil, fmt.Errorf("regional: reading the SSA areas: %w", err)
		}
		return pgx.CollectRows(rows, pgx.RowToStructByPos[line])
	})
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		rows = append(rows, row(cell(desk.Upper1(strings.ReplaceAll(x.Name, "_", " "))), cell(decimal(&x.Average)), cell(count(x.Schools)), cell(count(x.Below5))))
	}
	return table("SSA by area, weakest first", "No confirmed SSA this year.", []*screensv1.PageColumn{col("Area"), num("Average"), num("Schools"), num("Schools under 5")}, rows), nil
}

// under is the page read under ctx: what a kept figure reads is noted there.
func (v *view) under(ctx context.Context) *view {
	out := *v
	out.ctx = ctx
	return &out
}

// keptRows are a table's rows for the page's countries and year, kept as the
// figures are; each page draws its own copy.
func (v *view) keptRows(key string, read func(*view) ([]*screensv1.PageRow, error)) ([]*screensv1.PageRow, error) {
	list, err := cached(v.ctx, v.s, "rows/"+key+"/"+v.fy+"/"+strings.Join(v.ids(), ","), func(ctx context.Context) ([]*screensv1.PageRow, error) {
		return read(v.under(ctx))
	})
	if err != nil {
		return nil, err
	}
	out := make([]*screensv1.PageRow, len(list))
	for i, r := range list {
		out[i] = proto.CloneOf(r)
	}
	return out, nil
}

// leadsTable is the countries' Program Leads: the Regional Program Lead's
// functional oversight, not their line management.
func (v *view) leadsTable() (*screensv1.PageBlock, error) {
	out, err := v.keptRows("leads", func(v *view) ([]*screensv1.PageRow, error) {
		rows, err := v.s.db.Query(v.ctx, `SELECT u.name, c.name, count(DISTINCT ssa.supervisee_id), count(DISTINCT s.id)
	 FROM "user" u JOIN staff_profile sp ON sp.user_id = u.id AND sp.deleted_at IS NULL JOIN country_registry.country_alias al ON al.alias = sp.country JOIN country_registry.country c ON c.id = al.country_id
	 LEFT JOIN staff_supervisor_assignment ssa ON ssa.supervisor_id = sp.id LEFT JOIN school s ON s.account_owner_id IN (ssa.supervisee_id, sp.id) AND s.deleted_at IS NULL
	 WHERE u.active_role = 'Program Lead' AND u.is_active AND u.deleted_at IS NULL AND al.country_id::text = ANY($1) GROUP BY u.id, u.name, c.name ORDER BY c.name, u.name, u.id`, v.ids())
		if err != nil {
			return nil, fmt.Errorf("regional: reading the Program Leads: %w", err)
		}
		var name, in string
		var team, schools int
		out := []*screensv1.PageRow{}
		if _, err := pgx.ForEachRow(rows, []any{&name, &in, &team, &schools}, func() error {
			out = append(out, row(cell(name), cell(in), cell(count(team)), cell(count(schools))))
			return nil
		}); err != nil {
			return nil, fmt.Errorf("regional: reading the Program Leads: %w", err)
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	b := paged("Program Leads (functional oversight)", "No Program Lead in these countries.", []*screensv1.PageColumn{col("Program Lead"), col("Country"), num("Team"), num("Schools held")}, out, v.query, "leads_page")
	b.GetTable().Footnote = "Program Leads report to their Country Director. Their program work is followed here."
	return b, nil
}

// HR oversight.

func (v *view) humanResources([]string) (*screensv1.GetPageResponse, error) {
	list, err := v.s.people(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	var t People
	rows, second := []*screensv1.PageRow{}, []*screensv1.PageRow{}
	for _, c := range v.countries {
		p := list[c.ID]
		t.Staff += p.Staff
		t.OnLeave += p.OnLeave
		t.LeaveWaiting += p.LeaveWaiting
		t.Vacancies += p.Vacancies
		t.Reviews += p.Reviews
		t.ReviewsClosed += p.ReviewsClosed
		t.Plans += p.Plans
		t.Overloaded += p.Overloaded
		here := v.at(Root+"/hr", "country", c.Code)
		rows = append(rows, row(link(c.Name, here), cell(count(p.Staff)), cell(percent(share(p.Reviews, p.Staff))), cell(percent(share(p.ReviewsClosed, p.Staff))), cell(count(p.OnLeave)), cell(count(p.LeaveWaiting)), cell(count(p.Overloaded)), cell(of(p.LearningDone, p.Learning))))
		second = append(second, row(link(c.Name, here), cell(count(p.Vacancies)), cell(count(p.Onboarding)), cell(count(p.Leaving)), cell(count(p.Plans)), cell(count(p.Cases))))
	}
	h := v.header("HR Oversight", "HR indicators compared across the countries. These are counts; staff records stay with the pages that protect them.")
	v.advises(h)
	blocks := []*screensv1.PageBlock{v.filters(true), strip("",
		metric("Staff", count(t.Staff), plural(t.OnLeave, "on leave today", "on leave today"), ""),
		metric("Agreements started", percent(share(t.Reviews, t.Staff)), "Staff with a performance record this year", ""),
		metric("Conversations held", percent(share(t.ReviewsClosed, t.Staff)), of(t.ReviewsClosed, t.Staff)+" staff assessed", ""),
		metric("Leave waiting", count(t.LeaveWaiting), "Requests not yet decided", ""), metric("Vacancies", count(t.Vacancies), "Open or being approved", ""),
		metric("Heavy workload", count(t.Overloaded), "Staff with 10 or more overdue activities", "")),
		table("People and performance", "No country in this region yet.", []*screensv1.PageColumn{col("Country"), num("Staff"), num("Agreements started"), num("Conversations held"), num("On leave"), num("Leave waiting"), num("Heavy workload"), num("Courses completed")}, rows),
		table("Hiring, leaving and support", "", []*screensv1.PageColumn{col("Country"), num("Vacancies"), num("Joining"), num("Leaving"), num("Improvement plans"), num("Open staff cases")}, second)}
	if v.may(orgstructure.HRSensitive) {
		b, err := v.plans()
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, b)
	}
	// The HR Director's own tools are the existing HR pages.
	if v.Person.ActiveRole == "HumanResources" {
		tools := &screensv1.PageLinks{}
		for _, l := range [][2]string{{"HR Today", "/hr-today"}, {"Staff Directory", "/staff"}, {"Performance Cycle", "/hr/performance-cycle"}, {"Performance Reviews", "/performance-reviews"},
			{"Professional Development", "/cpd-learning"}, {"Workforce Planning", "/workforce-planning"}, {"Leave Approvals", "/leave/approvals"}, {"Leave Tracker", "/leave/tracker"},
			{"Recovery Plans", "/recovery-plans"}, {"Onboarding", "/onboarding"}, {"Offboarding", "/offboarding"}, {"Policies", "/policies"}, {"Staff Pulse Surveys", "/pulse-surveys"}, {"People Analytics", "/hr-analytics"}} {
			tools.Links = append(tools.Links, &screensv1.PageLink{Text: l[0], Href: l[1]})
		}
		blocks = append(blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: "HR tools", Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Links{Links: tools}}}}}})
	}
	return v.answer(h, blocks...), nil
}

// plans names the staff on an open improvement plan, only for whoever was
// given the sensitive HR permission.
func (v *view) plans() (*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, `SELECT u.name, c.name, COALESCE(p.plan_type, ''), p.status, p.start_date::text, p.end_date::text FROM hr_pip_plan p JOIN staff_profile sp ON sp.id = p.staff_id
 JOIN "user" u ON u.id = sp.user_id JOIN country_registry.country_alias al ON al.alias = sp.country JOIN country_registry.country c ON c.id = al.country_id
 WHERE al.country_id::text = ANY($1) AND p.status IN ('active', 'progress_review', 'extended') ORDER BY p.end_date, u.name, p.id`, v.ids())
	if err != nil {
		return nil, fmt.Errorf("regional: reading the improvement plans: %w", err)
	}
	out := []*screensv1.PageRow{}
	var name, in, kind, status string
	var from, to *string
	if _, err := pgx.ForEachRow(rows, []any{&name, &in, &kind, &status, &from, &to}, func() error {
		day := func(s *string) string {
			if s == nil {
				return none
			}
			return *s
		}
		out = append(out, row(cell(name), cell(in), cell(desk.Upper1(kind)), cell(desk.Upper1(strings.ReplaceAll(status, "_", " "))), cell(day(from)), cell(day(to))))
		return nil
	}); err != nil {
		return nil, fmt.Errorf("regional: reading the improvement plans: %w", err)
	}
	return paged("Open improvement plans", "None open.", []*screensv1.PageColumn{col("Staff"), col("Country"), col("Kind"), col("State"), col("From"), col("To")}, out, v.query, "plans_page"), nil
}

// Business Transformation.

func (v *view) business([]string) (*screensv1.GetPageResponse, error) {
	list, err := v.s.lending(v.ctx, v.ids(), v.fy, v.s.now())
	if err != nil {
		return nil, err
	}
	purse, err := v.s.money(v.ctx, v.ids(), v.fy)
	if err != nil {
		return nil, err
	}
	t, err := facts{s: v.s, ctx: v.ctx, countries: v.countries, fy: v.fy, today: v.today}.lending()
	if err != nil {
		return nil, err
	}
	var abroad map[string]Abroad
	if v.s.LoansAbroad != nil && slices.ContainsFunc(v.countries, v.s.elsewhere) {
		if abroad, err = v.s.LoansAbroad(v.ctx); err != nil {
			return nil, err
		}
	}
	rows, second, absent := []*screensv1.PageRow{}, []*screensv1.PageRow{}, []string{}
	for _, c := range v.countries {
		l, cur := list[c.ID], purse[c.ID].Currency
		here := v.at(v.path, "country", c.Code)
		if v.s.elsewhere(c) {
			// Its records are in its own copy: what it sent stands here, and
			// a country that sent nothing is named, never drawn as zero.
			x, said := abroad[c.Code], ""
			if said = x.Standing; said == "" {
				said = ownCopy
			}
			if x.Lending == nil || x.Lending.Year.FY != v.fy {
				if x.Lending != nil {
					said = "No figures sent for FY" + v.fy
				}
				absent = append(absent, c.Name+" ("+strings.ToLower(said[:1])+said[1:]+")")
				first, other := []*screensv1.PageCell{link(c.Name, here)}, []*screensv1.PageCell{link(c.Name, here)}
				for range 7 {
					first = append(first, cell("—"))
				}
				for range 6 {
					other = append(other, cell("—"))
				}
				rows, second = append(rows, row(first...)), append(second, row(other...))
				continue
			}
			l, cur = l.of(x.Lending), x.Currency
			t.add(l)
		}
		rows = append(rows, row(link(c.Name, here), cell(count(l.Loans)), cell(count(l.LoansDisbursed)), cell(money(cur, l.ValueDisbursed.Whole())), cell(money(cur, l.Outstanding.Whole())),
			cell(percent(ratio(int64(l.PAR30), int64(l.Outstanding)))), cell(percent(ratio(int64(l.AmountCollected), int64(l.AmountDue)))), cell(count(l.Defaulted))))
		second = append(second, row(link(c.Name, here), cell(count(l.SchoolsImpacted)), cell(count(l.StudentsReached)), cell(count(l.EdtechLoans)), cell(of(l.VerificationDone, l.VerificationDue)), cell(count(l.UnverifiedUse)), cell(count(l.PositiveImpact))))
	}
	lenders, err := v.lenders()
	if err != nil {
		return nil, err
	}
	training, err := v.financialTraining()
	if err != nil {
		return nil, err
	}
	h := v.header("Business Transformation", "School loans, lenders, repayment and the financial training behind them. Payments are approved and paid by the finance roles only.")
	v.advises(h)
	var left *screensv1.PageBlock
	if len(absent) > 0 {
		left = note("Not in these totals: " + strings.Join(absent, ", ") + ".")
	}
	return v.answer(h, v.filters(true), left, strip("",
		metric("Loans disbursed", count(t.LoansDisbursed), plural(t.Loans, "loan on record", "loans on record"), ""), metric("Schools financed", count(t.SchoolsImpacted), "This year", ""),
		metric("Installments on time", percent(share(t.InstallmentsOnTime, t.InstallmentsDue)), of(t.InstallmentsOnTime, t.InstallmentsDue)+" due", ""),
		metric("Loan use verified", percent(share(t.VerificationDone, t.VerificationDue)), of(t.VerificationDone, t.VerificationDue)+" checks due", ""),
		metric("EdTech loans", count(t.EdtechLoans), "Disbursed this year", ""), metric("Students reached", count(t.StudentsReached), "In financed schools", "")),
		table("Loan portfolio by country", "No country in this region yet.", []*screensv1.PageColumn{col("Country"), num("Loans"), num("Disbursed this year"), num("Value disbursed"), num("Outstanding"), num("Over 30 days late"), num("Collected of due this year"), num("Defaulted")}, rows),
		table("Use and impact", "", []*screensv1.PageColumn{col("Country"), num("Schools financed"), num("Students reached"), num("EdTech loans"), num("Use verified"), num("Waiting for Impact Assessment"), num("Positive impact")}, second),
		lenders, training), nil
}

// of are the figures a country kept elsewhere sent for the year.
func (Lending) of(x *frontdoor.Lending) Lending {
	y := x.Year
	l := Lending{Loans: int(x.Loans), Active: int(x.Active), Defaulted: int(x.Defaulted), UnverifiedUse: int(x.ToValidate)}
	l.LoansDisbursed, l.SchoolsImpacted, l.EdtechLoans, l.StudentsReached = int(y.Loans), int(y.Schools), int(y.EdTech), int(y.Students)
	l.ValueDisbursed, l.Outstanding, l.PAR30 = ledger.Shillings(y.Value), ledger.Shillings(y.Left), ledger.Shillings(y.LongLate)
	l.AmountDue, l.AmountCollected = ledger.Shillings(y.Due), ledger.Shillings(y.Collected)
	l.InstallmentsDue, l.InstallmentsOnTime, l.VerificationDue, l.VerificationDone, l.PositiveImpact = int(y.Installments), int(y.OnTime), int(y.UseDue), int(y.UseVerified), int(y.Positive)
	return l
}

// add puts a country's counts into the region's. Its money stays its own.
func (t *Lending) add(l Lending) {
	t.Loans, t.LoansDisbursed, t.SchoolsImpacted, t.EdtechLoans, t.StudentsReached = t.Loans+l.Loans, t.LoansDisbursed+l.LoansDisbursed, t.SchoolsImpacted+l.SchoolsImpacted, t.EdtechLoans+l.EdtechLoans, t.StudentsReached+l.StudentsReached
	t.VerificationDue, t.VerificationDone, t.InstallmentsDue, t.InstallmentsOnTime = t.VerificationDue+l.VerificationDue, t.VerificationDone+l.VerificationDone, t.InstallmentsDue+l.InstallmentsDue, t.InstallmentsOnTime+l.InstallmentsOnTime
}

func ratio(n, d int64) *float64 {
	if d <= 0 {
		return nil
	}
	x := float64(n) / float64(d) * 100
	return &x
}

func (v *view) lenders() (*screensv1.PageBlock, error) {
	out, err := v.keptRows("lenders", func(v *view) ([]*screensv1.PageRow, error) {
		rows, err := v.s.db.Query(v.ctx, `WITH `+placed+` SELECT m.name, COALESCE(c.name, m.country_code), m.active, m.data_sharing_agreement_active, count(l.id), count(l.id) FILTER (WHERE l.status IN ('active', 'disbursed'))
	 FROM bt_mfi_organization m LEFT JOIN country_registry.country c ON c.code = m.country_code
	 LEFT JOIN bt_mfi_loan l ON l.mfi_id = m.id AND l.deleted_at IS NULL AND l.school_id IN (SELECT id FROM placed)
	 WHERE m.deleted_at IS NULL AND c.id::text = ANY($1::text[]) GROUP BY m.id, m.name, c.name ORDER BY count(l.id) DESC, m.name, m.id`, v.ids())
		if err != nil {
			return nil, fmt.Errorf("regional: reading the lenders: %w", err)
		}
		var name, in string
		var active, shares bool
		var loans, open int
		out := []*screensv1.PageRow{}
		if _, err := pgx.ForEachRow(rows, []any{&name, &in, &active, &shares, &loans, &open}, func() error {
			state := badge("Active", "success")
			if !active {
				state = badge("Inactive", "neutral")
			}
			out = append(out, row(cell(name), cell(in), cell(count(loans)), cell(count(open)), cell(map[bool]string{true: "Yes", false: "No"}[shares]), state))
			return nil
		}); err != nil {
			return nil, fmt.Errorf("regional: reading the lenders: %w", err)
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	return paged("Lending partners", "No lending partner in these countries.", []*screensv1.PageColumn{col("Lender"), col("Country"), num("Loans"), num("Open loans"), col("Shares data"), col("State")}, out, v.query, "lenders_page"), nil
}

// financialTraining is the year's financial-management and accountants'
// trainings, by the catalogue's own category.
func (v *view) financialTraining() (*screensv1.PageBlock, error) {
	out, err := v.keptRows("finance-training", func(v *view) ([]*screensv1.PageRow, error) {
		rows, err := v.s.db.Query(v.ctx, `WITH `+work+` SELECT i.display_name, count(*), count(*) FILTER (WHERE w.status = ANY($3::text[])), count(DISTINCT w.school_id) FILTER (WHERE w.status = ANY($3::text[])),
	  COALESCE(sum(COALESCE(w.teachers_attended, 0) + COALESCE(w.leaders_attended, 0)) FILTER (WHERE w.status = ANY($3::text[])), 0)::int
	 FROM work w JOIN activity_catalogue_item i ON i.id = w.catalogue_item_id WHERE w.country = ANY($1::text[]) AND w.status <> ALL($4::text[])
	   AND (i.programme_category ILIKE 'Business Transformation%' OR i.ssa_indicator_label ILIKE '%financ%' OR i.display_name ILIKE '%financial%' OR i.display_name ILIKE '%account%')
	 GROUP BY i.id, i.display_name ORDER BY i.display_name, i.id`, v.ids(), v.fy, rules.Delivered, rules.NotInPlan)
		if err != nil {
			return nil, fmt.Errorf("regional: reading the financial training: %w", err)
		}
		var name string
		var planned, held, schools, people int
		out := []*screensv1.PageRow{}
		if _, err := pgx.ForEachRow(rows, []any{&name, &planned, &held, &schools, &people}, func() error {
			out = append(out, row(cell(name), cell(count(planned)), cell(count(held)), cell(count(schools)), cell(count(people))))
			return nil
		}); err != nil {
			return nil, fmt.Errorf("regional: reading the financial training: %w", err)
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	return table("Financial management training", "None planned this year.", []*screensv1.PageColumn{col("Activity"), num("Planned"), num("Delivered"), num("Schools"), num("Participants")}, out), nil
}

// Education technology.

func (v *view) edtech([]string) (*screensv1.GetPageResponse, error) {
	list, err := v.s.technology(v.ctx, v.ids(), v.fy)
	if err != nil {
		return nil, err
	}
	schools, err := v.s.programme(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	loans, err := v.s.lending(v.ctx, v.ids(), v.fy, v.s.now())
	if err != nil {
		return nil, err
	}
	_, there, err := v.s.apart(v.ctx, v.countries, v.fy)
	if err != nil {
		return nil, err
	}
	left, err := v.s.Missing(v.ctx, v.countries, v.fy)
	if err != nil {
		return nil, err
	}
	rows, second := []*screensv1.PageRow{}, []*screensv1.PageRow{}
	open := 0
	for _, c := range v.countries {
		t := list[c.ID]
		here := v.at(v.path, "country", c.Code)
		if i := slices.IndexFunc(there, func(x Apart) bool { return x.Country.ID == c.ID }); i >= 0 {
			// What its copy does not send is not zero, and neither is a
			// country that sent nothing.
			blank := func(n int) (out []*screensv1.PageCell) {
				for range n {
					out = append(out, cell("—"))
				}
				return out
			}
			x := there[i].EdTech
			if x == nil {
				rows, second = append(rows, row(append([]*screensv1.PageCell{link(c.Name, here)}, blank(9)...)...)), append(second, row(append([]*screensv1.PageCell{link(c.Name, here)}, blank(7)...)...))
				continue
			}
			t = sentTechnology(x)
			open += int(x.Open)
			rows = append(rows, row(link(c.Name, here), cell(of(t.Schools, int(x.Open))), cell(count(t.Units)), cell(worksOf(t)), cell(count(t.Due)), cell("—"), cell(count(t.Using)), cell(count(t.Learners)), cell("—"), cell("—")))
			second = append(second, row(link(c.Name, here), cell("—"), cell("—"), cell(count(t.Attendances)), cell("—"), cell("—"), cell(count(int(x.Loans))), cell("—")))
			continue
		}
		open += schools[c.ID].Schools
		rows = append(rows, row(link(c.Name, here), cell(of(t.Schools, schools[c.ID].Schools)), cell(count(t.Units)), cell(worksOf(t)), cell(count(t.Due)), cell(count(t.Teachers)), cell(count(t.Using)), cell(count(t.Learners)), cell(decimal(t.Hours)), cell(count(t.Waiting))))
		second = append(second, row(link(c.Name, here), cell(count(t.Trainings)), cell(count(len(t.Sessions))), cell(count(t.Attendances)), cell(count(t.Projects)), cell(count(t.Delivered)), cell(count(loans[c.ID].EdtechLoans)), cell(count(t.Financed))))
	}
	t, err := facts{s: v.s, ctx: v.ctx, countries: v.countries, fy: v.fy, today: v.today}.technology()
	if err != nil {
		return nil, err
	}
	first, last := yearDays(v.fy)
	devices, err := v.keptRows("devices", func(v *view) ([]*screensv1.PageRow, error) {
		kit, err := v.s.db.Query(v.ctx, `WITH `+placed+`, `+Gear("gear", inPlaced, "current_date", false)+`
 SELECT g.kind, count(*), sum(g.units)::int, sum(p.enrollment)::int, count(*) FILTER (WHERE g.equipped BETWEEN $2::date AND $3::date) FROM gear g JOIN placed p ON p.id = g.school_id GROUP BY 1 ORDER BY g.kind IN `+DevicesSQL+` DESC, 3 DESC, 1`, v.ids(), first, last)
		if err != nil {
			return nil, fmt.Errorf("regional: reading the out: %w", err)
		}
		var kind string
		var at, units, learners, fresh int
		out := []*screensv1.PageRow{}
		if _, err := pgx.ForEachRow(kit, []any{&kind, &at, &units, &learners, &fresh}, func() error {
			counted := "Device"
			if !Device(kind) {
				counted = "Listed apart"
			}
			out = append(out, row(cell(desk.Choices(schoolevidence.AssetChoices()).Label(kind)), cell(counted), cell(count(at)), cell(count(units)), cell(count(learners)), cell(count(fresh))))
			return nil
		}); err != nil {
			return nil, fmt.Errorf("regional: reading the out: %w", err)
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	courses, err := v.edtechCourses()
	if err != nil {
		return nil, err
	}
	h := v.header("Education Technology", "Confirmed technology in schools, how it is used, and the training, projects and loans behind it.")
	v.advises(h)
	var words *screensv1.PageBlock
	if left != "" {
		words = note(left)
	}
	return v.answer(h, v.filters(true), words, strip("",
		metric("Schools with technology", count(t.Schools), percent(share(t.Schools, open))+" of open schools", ""), metric("Devices", count(t.Units), worksOf(t)+" working, of "+count(t.UnitsChecked)+" checked in the last six months", ""),
		metric("Teachers using it", count(t.Teachers), "At checks of the last six months", ""), metric("Learners in schools using it", count(t.Learners), "Enrollment of the "+plural(t.Using, "school", "schools")+" using devices "+strconv.Itoa(InUseHours)+" hours a week or more", ""),
		metric("Teacher attendances", count(t.Attendances), plural(t.Trainings, "EdTech training held", "EdTech trainings held")+", "+count(len(t.Sessions))+" online", ""), metric("Checks due", count(t.Due), "Schools with devices not checked in six months. "+plural(t.Waiting, "record waits", "records wait")+" to be confirmed", "")),
		table("Readiness and use by country", "No country in this region yet.", []*screensv1.PageColumn{col("Country"), num("Schools with technology"), num("Devices"), num("Working"), num("Checks due"), num("Teachers using"), num("Schools using it"), num("Learners in those schools"), num("Hours a week"), num("To confirm")}, rows),
		table("Equipment by kind", "No confirmed technology yet.", []*screensv1.PageColumn{col("Kind"), col("Counted as"), num("Schools"), num("Units"), num("Enrollment"), num("Schools new this year")}, devices),
		table("Training, projects and financing", "", []*screensv1.PageColumn{col("Country"), num("Trainings held"), num("Of them online"), num("Teacher attendances"), num("EdTech projects"), num("Project activities delivered"), num("EdTech loans"), num("Loans with devices confirmed")}, second),
		courses), nil
}

// sentTechnology is what another country's copy sent, as this page counts it.
func sentTechnology(x *frontdoor.EdTech) Technology {
	return Technology{Schools: int(x.Equipped), Units: int(x.Units), UnitsChecked: int(x.UnitsChecked), Working: int(x.UnitsWorking), Due: int(x.CheckDue), Using: int(x.Using), Learners: int(x.UsingLearners), Attendances: int(x.Attendances)}
}

// worksOf is the share of the devices checked in the last six months that
// worked; devices nobody checked are in neither figure.
func worksOf(t Technology) string {
	if t.UnitsChecked == 0 {
		return "Not checked"
	}
	return percent(share(t.Working, t.UnitsChecked))
}

// edtechCourses is the year's EdTech Foundation, Integration and
// Employability work, by the catalogue's own items.
func (v *view) edtechCourses() (*screensv1.PageBlock, error) {
	out, err := v.keptRows("edtech-courses", func(v *view) ([]*screensv1.PageRow, error) {
		rows, err := v.s.db.Query(v.ctx, `WITH `+work+` SELECT i.display_name, count(w.id) FILTER (WHERE w.status <> ALL($4::text[])), count(w.id) FILTER (WHERE w.status = ANY($3::text[])),
	  count(DISTINCT w.school_id) FILTER (WHERE w.status = ANY($3::text[])), COALESCE(sum(w.teachers_attended) FILTER (WHERE w.status = ANY($3::text[])), 0)::int
	 FROM activity_catalogue_item i LEFT JOIN work w ON w.catalogue_item_id = i.id AND w.country = ANY($1::text[]) WHERE i.training_category = 'EdTech' AND i.status = 'active'
	 GROUP BY i.id, i.display_name ORDER BY i.display_name, i.id`, v.ids(), v.fy, rules.Delivered, rules.NotInPlan)
		if err != nil {
			return nil, fmt.Errorf("regional: reading the EdTech courses: %w", err)
		}
		var name string
		var planned, held, at, teachers int
		out := []*screensv1.PageRow{}
		if _, err := pgx.ForEachRow(rows, []any{&name, &planned, &held, &at, &teachers}, func() error {
			out = append(out, row(cell(name), cell(count(planned)), cell(count(held)), cell(count(at)), cell(count(teachers))))
			return nil
		}); err != nil {
			return nil, fmt.Errorf("regional: reading the EdTech courses: %w", err)
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	return table("EdTech programmes", "No EdTech course is active in the catalogue.", []*screensv1.PageColumn{col("Programme"), num("Planned"), num("Delivered"), num("Schools"), num("Teacher attendances")}, out), nil
}

// Budget.

func (v *view) budget([]string) (*screensv1.GetPageResponse, error) {
	list, err := v.s.money(v.ctx, v.ids(), v.fy)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	waiting := 0
	for _, c := range v.countries {
		m := list[c.ID]
		waiting += m.MonthsWaiting
		rows = append(rows, row(link(c.Name, v.at(v.path, "country", c.Code)), cell(money(m.Currency, m.Envelope)), cell(money(m.Currency, m.Waiting)), cell(money(m.Currency, m.Requested)), cell(money(m.Currency, m.Paid)), cell(money(m.Currency, m.Accounted)), cell(percent(m.use()))))
	}
	envelope, paid, used := sums(list, v.countries)
	h := v.header("Budget Oversight", "Each country's approved budget and what was paid out of it, in its own currency.")
	if v.leads() {
		h.Actions = append(h.Actions, &screensv1.PageAction{Key: "budget", Label: "Approve budgets", Enabled: true, Primary: waiting > 0, Href: "/dashboard"})
	}
	own, err := v.spending()
	if err != nil {
		return nil, err
	}
	blocks := append([]*screensv1.PageBlock{v.filters(true)}, own...)
	return v.answer(h, append(blocks, strip("", metric("Approved budget", envelope, "FY"+v.fy, ""), metric("Paid out", paid, "Advances disbursed", ""), metric("Budget used", percent(used), "Mean of the countries' own shares when currencies differ", ""),
		metric("Waiting for approval", count(waiting), "Monthly budgets with the RVP", "")),
		table("Budgets by country", "No country in this region yet.", []*screensv1.PageColumn{col("Country"), num("Approved"), num("Waiting"), num("Requested"), num("Paid out"), num("Accounted for"), num("Used")}, rows))...), nil
}

// spending is what waits for the Regional Vice President of the regional
// positions' own money; nothing for anyone else.
func (v *view) spending() ([]*screensv1.PageBlock, error) {
	if !v.leads() {
		return nil, nil
	}
	list, err := orgstructure.SpendingWaiting(v.ctx, v.s.db, v.Access)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		kind := "Fund request"
		if x.Accounts {
			kind = "Accounts"
		}
		r := row(cell(x.Name), cell(kind), cell(orNone(x.What)), cell(x.Day.In(zone).Format("2 Jan 2006")), cell(money(homecountry.Currency, x.Amount)))
		desk.Act(r, desk.Button("Approve", x.Path()+"/approve", true), desk.Button("Return", x.Path()+"/return", false))
		rows = append(rows, r)
	}
	return []*screensv1.PageBlock{table("Regional staff's money, waiting for you", "", []*screensv1.PageColumn{col("From"), col("What"), col("For"), col("Week or day sent"), num("Amount")}, rows)}, nil
}

// sums adds budgets up only where every country keeps the same currency;
// otherwise the amounts stay apart and only the shares are averaged.
func sums(list map[string]Money, countries []orgstructure.Country) (envelope, paid string, used *float64) {
	var e, p, r int64
	currency, same := "", true
	shares, n := 0.0, 0
	for _, c := range countries {
		m := list[c.ID]
		if u := m.use(); u != nil {
			shares += *u
			n++
		}
		if m.Envelope == 0 && m.Paid == 0 && m.Requested == 0 {
			continue
		}
		if currency != "" && currency != m.Currency {
			same = false
		}
		currency = m.Currency
		e, p, r = e+m.Envelope, p+m.Paid, r+m.Requested
	}
	if !same {
		if n > 0 {
			u := shares / float64(n)
			used = &u
		}
		return "By country", "By country", used
	}
	return money(currency, e), money(currency, p), Money{Envelope: e, Paid: p, Requested: r}.use()
}

// contract is a person's existing approved contract for a year.
func (s *Service) contract(ctx context.Context, a orgstructure.Appointment, fy string, today time.Time) (allocations.Contract, error) {
	p := auth.Principal{Account: auth.Account{UserID: a.UserID, StaffProfileID: a.StaffID, ActiveRole: a.Position.Role, Roles: []string{a.Position.Role}}}
	c, err := allocations.Read(ctx, s.db, p, fy, s.now(), today)
	if err != nil {
		return c, fmt.Errorf("regional: reading %s's contract: %w", a.Position.Key, err)
	}
	return c, nil
}
