package regional

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

// The direct reports: each person's priorities, work, performance and tasks.

// plan is how much of a person's work plan is done: the country's activities
// for the two positions that answer for a country, and for the others their
// own activities, their regional tasks and their goals' milestones.
type plan struct{ Done, All int }

// plans are the region's holders' work plans, by user.
func (v *view) workPlans(holders []orgstructure.Appointment) (map[string]plan, error) {
	out := map[string]plan{}
	staff, users := []string{}, []string{}
	for _, a := range holders {
		users = append(users, a.UserID)
		if a.StaffID != "" {
			staff = append(staff, a.StaffID)
		}
	}
	rows, err := v.s.db.Query(v.ctx, `SELECT u.id, (count(*) FILTER (WHERE x.done))::int, count(*)::int FROM "user" u JOIN (
  SELECT sp.user_id, a.status = ANY($3::text[]) AS done FROM staff_profile sp JOIN activity a ON a.responsible_staff_id IN (sp.id, sp.user_id)
   WHERE sp.id = ANY($1) AND a.fy = $5 AND a.deleted_at IS NULL AND a.status <> ALL($4::text[]) AND `+workcount.Dated("a")+`
  UNION ALL SELECT e.assignee_id, e.status = 'verified' FROM hr_extra_assignment e JOIN org_structure.task t ON t.task_id = e.id
   WHERE t.region_id = $6::uuid AND e.fy = $5 AND e.status <> 'cancelled' AND e.assignee_id = ANY($2)
  UNION ALL SELECT s.user_id, m.done_at IS NOT NULL FROM org_structure.goal_milestone m JOIN org_structure.goal g ON g.id = m.goal_id AND g.status = 'active'
   JOIN org_structure.goal_share s ON s.goal_id = g.id AND s.status = 'active' WHERE g.region_id = $6::uuid AND g.fy = $5 AND s.user_id = ANY($2)
 ) x ON x.user_id = u.id GROUP BY u.id`, staff, users, rules.Delivered, rules.NotInPlan, v.fy, v.region.ID)
	if err != nil {
		return nil, fmt.Errorf("regional: reading the work plans: %w", err)
	}
	var id string
	var p plan
	if _, err := pgx.ForEachRow(rows, []any{&id, &p.Done, &p.All}, func() error { out[id] = p; return nil }); err != nil {
		return nil, fmt.Errorf("regional: reading the work plans: %w", err)
	}
	for _, a := range holders {
		if a.Position.Scope == orgstructure.ScopeRegion || len(a.Countries) == 0 {
			continue
		}
		list, err := v.s.programme(v.ctx, orgstructure.IDs(a.Countries), v.fy, v.today)
		if err != nil {
			return nil, err
		}
		t := total(list, a.Countries)
		out[a.UserID] = plan{t.Delivered, t.Planned}
	}
	return out, nil
}

// achievement is a person's targets alone: the weighted mean of their goals.
func achievement(r Result) *float64 {
	sum, weights := 0.0, 0.0
	for _, g := range r.Goals {
		if g.Pct != nil {
			sum += math.Min(*g.Pct, max(r.credit, 100)) * g.Weight
			weights += g.Weight
		}
	}
	if weights == 0 {
		return r.Contract
	}
	pct := sum / weights
	return &pct
}

func (v *view) directReports(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) == 1 && args[0] != "" {
		return v.directReport(args[0])
	}
	if len(args) > 1 {
		return nil, pagegate.ErrNotAvailable
	}
	result, err := v.s.regionResult(v.ctx, v.Structure, v.region.ID, v.fy, v.today)
	if err != nil {
		return nil, err
	}
	tasks, err := v.loads()
	if err != nil {
		return nil, err
	}
	holders := v.Structure.Reports(v.region.ID)
	ids := []string{}
	for _, a := range holders {
		ids = append(ids, a.UserID)
	}
	seen, err := v.lastSeen(ids)
	if err != nil {
		return nil, err
	}
	plans, err := v.workPlans(holders)
	if err != nil {
		return nil, err
	}
	columns := []*screensv1.PageColumn{col("Staff member"), col("Position"), num("Performance"), num("Work plan"), num("Pending"), num("Overdue")}
	type group struct {
		title string
		rows  []*screensv1.PageRow
	}
	groups := []group{}
	put := func(title string, r *screensv1.PageRow) {
		i := slices.IndexFunc(groups, func(g group) bool { return g.title == title })
		if i < 0 {
			i, groups = len(groups), append(groups, group{title: title})
		}
		groups[i].rows = append(groups[i].rows, r)
	}
	by, department := v.query.Get("group"), v.query.Get("department")
	if by != "country" && by != "department" {
		by = ""
	}
	shown := func(a orgstructure.Appointment, d string) bool {
		if department != "" && department != d {
			return false
		}
		return v.country == "" || slices.ContainsFunc(a.Countries, func(c orgstructure.Country) bool { return c.Code == v.country })
	}
	pending, late := 0, 0
	for _, r := range result.Results {
		a := r.Holder
		l := tasks[a.UserID]
		pending += l.Open
		late += l.Overdue
		if !shown(a, a.Department) {
			continue
		}
		p := plans[a.UserID]
		position := a.Position.Title
		if a.Kind != orgstructure.Substantive {
			position += " (" + a.Kind + ")"
		}
		performance := &screensv1.PageCell{Text: percent(r.Pct), Tone: tone(r.Pct)}
		if r.Pct == nil {
			performance.Text = r.Why
		}
		priorities := len(r.Goals)
		line := row(link(a.Name, v.at(Root+"/direct-reports/"+a.UserID)), cell(position), performance, cell(percent(share(p.Done, p.All))), cell(count(l.Open)), &screensv1.PageCell{Text: count(l.Overdue), Tone: map[bool]string{true: "danger", false: ""}[l.Overdue > 0]})
		line.Details = []*screensv1.PageFact{{Label: "Scope", Value: a.Scope()}, {Label: "Priorities", Value: count(priorities)}, {Label: "Of the targets", Value: percent(achievement(r))}, {Label: "Due by today", Value: percent(r.Expected)}, {Label: "Last activity", Value: when(seen[a.UserID])}}
		desk.Act(line, &screensv1.PageAction{Key: "profile", Label: "Profile", Enabled: true, Href: v.at(Root + "/direct-reports/" + a.UserID)})
		if v.may(orgstructure.TasksAssign) && a.Working && a.UserID != v.Person.UserID {
			desk.Act(line, desk.Menu("Assign task", Root+"/tasks/assign?person="+a.UserID+"&region="+v.region.ID), desk.Menu("Follow up", Root+"/tasks/follow-up?person="+a.UserID+"&region="+v.region.ID))
		}
		where := a.Department
		if by == "country" {
			where = "Regional"
			if a.Position.Scope != orgstructure.ScopeRegion {
				where = a.Scope()
			}
		}
		if by == "" {
			where = "Direct reports"
		}
		put(where, line)
	}
	vacancies := v.vacancies()
	for _, x := range vacancies {
		if !shown(orgstructure.Appointment{Countries: x.Countries}, x.Position.Department) {
			continue
		}
		where := x.Position.Department
		if by == "country" {
			where = x.Scope
		}
		if by == "" {
			where = "Direct reports"
		}
		empty := row(&screensv1.PageCell{Text: "Vacant", Tone: "warning"}, cell(x.Position.Title), cell("Not counted"), cell(none), cell(none), cell(none))
		empty.Details = []*screensv1.PageFact{{Label: "Scope", Value: x.Scope}}
		put(where, empty)
	}
	blocks := []*screensv1.PageBlock{v.filters(true, &screensv1.PageFilter{Name: "department", Label: "Department", Value: department, Options: departments()},
		&screensv1.PageFilter{Name: "group", Label: "Group by", Value: by, Options: []*screensv1.PageFilterOption{{Label: "One list"}, {Value: "department", Label: "Department"}, {Value: "country", Label: "Country"}}}),
		strip("", metric("Direct reports", count(len(holders)), plural(len(vacancies), "position vacant", "positions vacant"), ""),
			metric("Overall performance", percent(result.Pct), fmt.Sprintf("From %d of %d direct reports", result.Counted, len(result.Results)), v.at(Root+"/performance")),
			metric("Pending tasks", count(pending), "Not yet accepted", v.at(Root+"/tasks", "state", "open")), metric("Overdue tasks", count(late), "Past the due date", v.at(Root+"/tasks", "state", "overdue")))}
	for _, g := range groups {
		blocks = append(blocks, table(g.title, "", columns, g.rows))
	}
	if len(groups) == 0 {
		blocks = append(blocks, note("No direct report matches these filters."))
	}
	h := v.header("Direct Reports", "Everyone who reports to the Regional Vice President, and where their work stands.")
	if v.may(orgstructure.TasksAssign) {
		h.Actions = append(h.Actions, desk.Button("Assign task", v.at(Root+"/tasks/assign"), true))
	}
	return v.answer(h, blocks...), nil
}

func departments() []*screensv1.PageFilterOption {
	out := []*screensv1.PageFilterOption{{Label: "Every department"}}
	for _, p := range orgstructure.ReportingPositions() {
		out = append(out, &screensv1.PageFilterOption{Value: p.Department, Label: p.Department})
	}
	return out
}

// Vacancy is a position nobody holds.
type Vacancy struct {
	Position  orgstructure.Position
	Scope     string
	Countries []orgstructure.Country
}

// vacancies are the region's empty positions: a regional position with no
// holder, and a country with no Country Director. An Associate Country
// Director's post is vacant only when the region has none at all.
func (v *view) vacancies() []Vacancy {
	out := []Vacancy{}
	holders := v.Structure.Reports(v.region.ID)
	for _, p := range orgstructure.ReportingPositions() {
		if p.Scope == orgstructure.ScopeCountry {
			for _, c := range v.region.Countries {
				if !slices.ContainsFunc(holders, func(a orgstructure.Appointment) bool {
					return a.Position.Key == p.Key && slices.Contains(a.Countries, c)
				}) {
					out = append(out, Vacancy{p, c.Name, []orgstructure.Country{c}})
				}
			}
			continue
		}
		if !slices.ContainsFunc(holders, func(a orgstructure.Appointment) bool { return a.Position.Key == p.Key }) {
			scope := "Regional"
			if p.Scope == orgstructure.ScopeCountries {
				scope = "Countries not set"
			}
			out = append(out, Vacancy{p, scope, v.region.Countries})
		}
	}
	return out
}

func (v *view) reportOf(user string) (orgstructure.Appointment, bool) {
	for _, a := range v.Structure.Reports(v.region.ID) {
		if a.UserID == user {
			return a, true
		}
	}
	return orgstructure.Appointment{}, false
}

// directReport is one person's profile as the RVP reads it.
func (v *view) directReport(user string) (*screensv1.GetPageResponse, error) {
	a, ok := v.reportOf(user)
	if !ok {
		return nil, pagegate.ErrNotAvailable
	}
	blocks, r, err := v.person(a)
	if err != nil {
		return nil, err
	}
	h := &screensv1.PageHeader{Eyebrow: v.region.Name, Title: a.Name, Description: a.Position.Title + ", " + a.Scope(), BackLabel: "Direct Reports", BackHref: v.at(Root + "/direct-reports")}
	if r.Pct != nil {
		h.Badges = []*screensv1.PageBadge{{Text: percent(r.Pct), Tone: tone(r.Pct)}}
	}
	if v.may(orgstructure.TasksAssign) && a.Working {
		h.Actions = append(h.Actions, desk.Button("Follow up", Root+"/tasks/follow-up?person="+a.UserID+"&region="+v.region.ID, false), desk.Button("Assign task", Root+"/tasks/assign?person="+a.UserID+"&region="+v.region.ID, true))
	}
	if a.StaffID != "" && v.leads() {
		h.Actions = append(h.Actions, &screensv1.PageAction{Key: "conversation", Label: "Performance conversation", Enabled: true, Href: "/performance-conversation?staff=" + a.StaffID})
	}
	return v.answer(h, append([]*screensv1.PageBlock{v.filters(false)}, blocks...)...), nil
}

// person is a holder's own blocks, the same for the RVP reading their
// profile and for themselves in their workspace.
func (v *view) person(a orgstructure.Appointment) ([]*screensv1.PageBlock, Result, error) {
	goals, err := readGoals(v.ctx, v.s.db, v.region.ID, v.fy)
	if err != nil {
		return nil, Result{}, err
	}
	shares, err := readShares(v.ctx, v.s.db, v.region.ID, v.fy)
	if err != nil {
		return nil, Result{}, err
	}
	r, err := v.s.result(v.ctx, v.Structure, a, goals, shares, v.fy, v.today)
	if err != nil {
		return nil, r, err
	}
	tasks, err := v.readTasks("t.region_id = $1::uuid AND x.fy = $2 AND x.assignee_id = $3 ORDER BY x.status IN ('verified', 'cancelled'), x.due_date, x.id", v.region.ID, v.fy, a.UserID)
	if err != nil {
		return nil, r, err
	}
	open, late := 0, 0
	for _, t := range tasks {
		if t.open() {
			open++
		}
		if t.overdue(v.today) {
			late++
		}
	}
	plans, err := v.workPlans([]orgstructure.Appointment{a})
	if err != nil {
		return nil, r, err
	}
	p := plans[a.UserID]
	advice, err := v.advice(a.UserID)
	if err != nil {
		return nil, r, err
	}
	milestones, err := v.milestones(a.UserID)
	if err != nil {
		return nil, r, err
	}
	talks, err := v.conversations([]orgstructure.Appointment{a})
	if err != nil {
		return nil, r, err
	}
	reports, functional := v.nameOf(v.Structure.SupervisorOf(a)), v.nameOf(a.FunctionalID)
	facts := &screensv1.PageFacts{Facts: []*screensv1.PageFact{{Label: "Position", Value: a.Position.Title}, {Label: "Department", Value: a.Department}, {Label: "Scope", Value: a.Scope()},
		{Label: "Reports to", Value: orNone(reports)}, {Label: "Functional supervisor", Value: orNone(functional)}, {Label: "Since", Value: a.StartsOn.Format("2 Jan 2006")}, {Label: "Performance conversation", Value: talks[a.StaffID].words()}}}
	if a.EndsOn != nil {
		facts.Facts = append(facts.Facts, &screensv1.PageFact{Label: "Until", Value: a.EndsOn.Format("2 Jan 2006")})
	}
	achieved := metric("Performance", percent(r.Pct), "Targets and the approved contract", "")
	if r.Pct == nil {
		achieved.Helper = r.Why
	}
	own := v.Person.UserID == a.UserID
	held := v.heldTable(r, own)
	if a.Position.Key == orgstructure.RPL {
		held.GetTable().HeaderLink = areasLink(v.fy)
	}
	return []*screensv1.PageBlock{strip("", achieved, metric("Target achievement", percent(achievement(r)), plural(len(r.Goals), "priority", "priorities"), ""),
		metric("Work plan execution", percent(share(p.Done, p.All)), of(p.Done, p.All)+" done", ""), metric("Pending tasks", count(open), plural(late, "overdue", "overdue"), "")),
		held, milestones, v.taskTable("Tasks", "No task this year.", tasks, false, nil), v.adviceTable("Achievements, challenges and recommendations", advice, false),
		{Kind: &screensv1.PageBlock_Facts{Facts: facts}}}, r, nil
}

func (v *view) nameOf(user string) string {
	if user == "" {
		return ""
	}
	for _, a := range v.Structure.Appointments {
		if a.UserID == user {
			return a.Name
		}
	}
	var name string
	_ = v.s.db.QueryRow(v.ctx, `SELECT name FROM "user" WHERE id = $1`, user).Scan(&name)
	return name
}

// heldTable is a person's priorities with their targets.
func (v *view) heldTable(r Result, own bool) *screensv1.PageBlock {
	rows := []*screensv1.PageRow{}
	for _, g := range r.Goals {
		rate := g.Measured.Rate
		line := row(link(g.Goal.Title, v.at(Root+"/priorities/"+g.Goal.ID)), cell(measureWords(g.Goal, g.Measured)), cell(figure(&g.Share.Target, g.Unit)), cell(amount(g.Q1)+" / "+amount(g.Q2)+" / "+amount(g.Q3)+" / "+amount(g.Q4)),
			cell(figure(ptr(math.Round(g.Share.expected(rate, v.fy, v.today)*100)/100), g.Unit)), cell(figure(g.Actual, g.Unit)), &screensv1.PageCell{Text: percent(g.Pct), Tone: v.pace(g)}, cell(g.Due.Format("2 Jan 2006")))
		if rate {
			line.Cells[3].Text = "Same all year"
		}
		if own && g.Measured.Key == Manual {
			desk.Act(line, desk.Button("Report progress", Root+"/priorities/"+g.Share.ID+"/report", false))
		}
		if g.Waiting > 0 {
			line.Details = []*screensv1.PageFact{{Label: "Waiting for the RVP to accept", Value: amount(g.Waiting) + " " + g.Unit}}
		}
		rows = append(rows, line)
	}
	return table("Priorities and targets", "No regional priority assigned this year.", []*screensv1.PageColumn{col("Priority"), col("Measured by"), num("Annual target"), num("Q1 / Q2 / Q3 / Q4"), num("Expected by now"), num("Achieved"), num("Progress"), col("Due")}, rows)
}

func ptr[T any](v T) *T { return &v }

func measureWords(g Goal, m measure) string {
	if m.Key == Manual || m.Key == "" {
		return "Reported by the holder"
	}
	return m.Label
}

// pace colors progress against what is due by today, not the whole year.
func (v *view) pace(h Held) string {
	due := h.Share.expected(h.Measured.Rate, v.fy, v.today)
	if h.Actual == nil {
		return "neutral"
	}
	if due <= 0 {
		return "success"
	}
	pct := *h.Actual / due * 100
	return tone(&pct)
}

// milestones are the goals' milestones: one person's, or the region's.
func (v *view) milestones(user string) (*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, `SELECT g.id::text, m.title, g.title, m.due_on, m.done_at,
  COALESCE((SELECT string_agg(u.name, ', ' ORDER BY u.name) FROM org_structure.goal_share s JOIN "user" u ON u.id = s.user_id WHERE s.goal_id = g.id AND s.status = 'active'), '')
 FROM org_structure.goal_milestone m JOIN org_structure.goal g ON g.id = m.goal_id AND g.status = 'active' WHERE g.region_id = $1::uuid AND g.fy = $2
  AND ($3 = '' OR EXISTS (SELECT 1 FROM org_structure.goal_share s WHERE s.goal_id = g.id AND s.status = 'active' AND s.user_id = $3)) ORDER BY m.due_on, m.title, m.id`, v.region.ID, v.fy, user)
	if err != nil {
		return nil, fmt.Errorf("regional: reading the milestones: %w", err)
	}
	var goal, title, of, who string
	var due time.Time
	var done *time.Time
	out := []*screensv1.PageRow{}
	if _, err := pgx.ForEachRow(rows, []any{&goal, &title, &of, &due, &done, &who}, func() error {
		state := badge("Planned", "info")
		if done != nil {
			state = badge("Done "+when(done), "success")
		} else if due.Before(v.today) {
			state = badge("Overdue", "danger")
		}
		out = append(out, row(link(title, v.at(Root+"/priorities/"+goal)), cell(of), cell(orNone(who)), cell(due.Format("2 Jan 2006")), state))
		return nil
	}); err != nil {
		return nil, fmt.Errorf("regional: reading the milestones: %w", err)
	}
	return paged("Milestones", "No milestone set.", []*screensv1.PageColumn{col("Milestone"), col("Priority"), col("Held by"), col("Due"), col("State")}, out, v.query, "milestones_page"), nil
}

// talk is where a person's performance conversations stand this year.
type talk struct {
	Review, Stage string
	Signed        int
}

func (t talk) words() string {
	if t.Review == "" {
		return "Not started"
	}
	s := desk.Upper1(strings.ReplaceAll(t.Stage, "_", " "))
	if t.Signed > 0 {
		s += ", " + plural(t.Signed, "conversation signed", "conversations signed")
	}
	return s
}

func (v *view) conversations(holders []orgstructure.Appointment) (map[string]talk, error) {
	staff := []string{}
	for _, a := range holders {
		if a.StaffID != "" {
			staff = append(staff, a.StaffID)
		}
	}
	rows, err := v.s.db.Query(v.ctx, `SELECT DISTINCT ON (r.staff_id) r.staff_id, r.id, r.stage, (SELECT count(*) FROM hr_performance_snapshot s WHERE s.review_id = r.id AND s.signed_off_at IS NOT NULL)
 FROM hr_performance_review r WHERE r.staff_id = ANY($1) AND r.fy = $2 ORDER BY r.staff_id, r.created_at DESC, r.id`, staff, v.fy)
	if err != nil {
		return nil, fmt.Errorf("regional: reading the conversations: %w", err)
	}
	out := map[string]talk{}
	var who string
	var t talk
	_, err = pgx.ForEachRow(rows, []any{&who, &t.Review, &t.Stage, &t.Signed}, func() error { out[who] = t; return nil })
	return out, err
}

// Performance.

func (v *view) performancePage([]string) (*screensv1.GetPageResponse, error) {
	result, err := v.s.regionResult(v.ctx, v.Structure, v.region.ID, v.fy, v.today)
	if err != nil {
		return nil, err
	}
	talks, err := v.conversations(v.Structure.Reports(v.region.ID))
	if err != nil {
		return nil, err
	}
	bands, err := ReadBands(v.ctx, v.s.db, v.region.ID)
	if err != nil {
		return nil, err
	}
	rows, names, values := []*screensv1.PageRow{}, []string{}, []float64{}
	held := 0
	for _, r := range result.Results {
		a := r.Holder
		performance, rating := &screensv1.PageCell{Text: percent(r.Pct), Strong: true}, badge(bands.Rate(r.Against()))
		if r.Pct == nil {
			performance = cell(r.Why)
		} else {
			names, values = append(names, a.Name), append(values, math.Round(*r.Pct*10)/10)
		}
		t := talks[a.StaffID]
		if t.Signed > 0 {
			held++
		}
		conversation := cell(t.words())
		if v.leads() && a.StaffID != "" {
			conversation = &screensv1.PageCell{Text: t.words(), Href: "/performance-conversation?staff=" + a.StaffID}
		}
		rows = append(rows, row(link(a.Name, v.at(Root+"/direct-reports/"+a.UserID)), cell(a.Position.Title), performance, cell(percent(r.Expected)), rating, conversation))
		rows[len(rows)-1].Details = []*screensv1.PageFact{{Label: "Scope", Value: a.Scope()}, {Label: "Regional targets", Value: percent(achievement(Result{Goals: r.Goals}))}, {Label: "Approved contract", Value: percent(r.Contract)}, {Label: "Weight in the region", Value: amount(v.Structure.Weight(v.region.ID, a.Position.Key))}}
	}
	list := table("Direct reports", "Nobody reports to the Regional Vice President yet.", []*screensv1.PageColumn{col("Staff member"), col("Position"), num("Performance"), num("Due by today"), col("Rating"), col("Conversation")}, rows)
	list.GetTable().Footnote = "The regional figure is each person's performance times their weight, divided by the weights of those with a result. Vacant positions and people without approved priorities are left out, never counted as zero. Country staff are counted once, inside their Country Director's result. " + bands.Words()
	var chart *screensv1.PageBlock
	if len(names) > 0 {
		chart = bars("Performance by direct report (%)", "Achievement of approved targets this year.", names, series("Performance", values))
	}
	h := v.header("Regional Performance", "How far the region is with its approved priorities this year.")
	if v.may(orgstructure.PrioritiesSet) {
		h.Actions = append(h.Actions, desk.Button("Rating bands", v.at(Root+"/performance/ratings"), false))
	}
	return v.answer(h, v.filters(false), strip("",
		metric("Regional performance", percent(result.Pct), "Weighted mean of the direct reports", ""), metric("Counted", fmt.Sprintf("%d of %d", result.Counted, len(result.Results)), "Direct reports with a result", v.at(Root+"/direct-reports")),
		metric("Vacant positions", count(len(v.vacancies())), "Not counted", ""), metric("Conversations signed", fmt.Sprintf("%d of %d", held, len(result.Results)), "At least one this year", "")), chart, list), nil
}

// Priorities.

func (v *view) priorities(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) == 1 && args[0] != "" {
		return v.goal(args[0])
	}
	if len(args) > 1 {
		return nil, pagegate.ErrNotAvailable
	}
	goals, err := v.goalStates()
	if err != nil {
		return nil, err
	}
	bands, err := ReadBands(v.ctx, v.s.db, v.region.ID)
	if err != nil {
		return nil, err
	}
	all := v.may(orgstructure.Priorities)
	if !all {
		goals = slices.DeleteFunc(goals, func(g GoalState) bool {
			return !slices.ContainsFunc(g.Holders, func(x Share) bool { return x.UserID == v.Person.UserID })
		})
	}
	rows, unassigned := []*screensv1.PageRow{}, 0
	for _, g := range goals {
		left := g.Target - g.Given
		if g.Measured.Rate && len(g.Holders) == 0 || !g.Measured.Rate && left > 0 {
			unassigned++
		}
		balance := figure(&left, g.Unit)
		if g.Measured.Rate {
			balance = "Shared level"
		}
		label, tone := bands.Rate(g.Against())
		if g.Pct != nil && *g.Pct < 100 && g.Due.Before(v.today) {
			label, tone = "Overdue", "danger"
		}
		how, sort := g.known()
		r := row(link(g.Title, v.at(Root+"/priorities/"+g.ID)), cell(figure(&g.Target, g.Unit)), cell(figure(g.Actual, g.Unit)), &screensv1.PageCell{Text: percent(g.Pct), Strong: true}, cell(percent(g.Expected)), badge(label, tone), badge(how, sort))
		r.Details = []*screensv1.PageFact{{Label: "Strategic priority", Value: orNone(g.Priority)}, {Label: "Measured by", Value: measureWords(g.Goal, g.Measured)}, {Label: "Holders", Value: count(len(g.Holders))},
			{Label: "Not assigned", Value: balance}, {Label: "Due", Value: g.Due.Format("2 Jan 2006")}, {Label: "Year's end at this pace", Value: percent(g.Forecast(v.today))}}
		rows = append(rows, r)
	}
	pct, due, on, measured := achieved(goals, bands)
	strategic, err := v.strategic()
	if err != nil {
		return nil, err
	}
	milestones, err := v.milestones(map[bool]string{true: "", false: v.Person.UserID}[all])
	if err != nil {
		return nil, err
	}
	h := v.header("Regional Priorities", "What the region set out to reach this year, who holds each target and how far it is.")
	if v.may(orgstructure.PrioritiesSet) {
		h.Actions = append(h.Actions, desk.Button("Add priority", v.at(Root+"/priorities/new"), true), desk.Button("Rating bands", v.at(Root+"/performance/ratings"), false))
	}
	list := paged("Priorities", "No regional priority set this year.", []*screensv1.PageColumn{col("Priority"), num("Target"), num("Achieved"), num("Of the target"), num("Due by today"), col("Rating"), col("How it is known")}, rows, v.query, "goals_page")
	list.GetTable().Footnote = bands.Words()
	return v.answer(h, v.filters(false), strip("", metric("Achieved so far", percent(pct), "Of the year's targets", ""), metric("Due by today", percent(due), "Of the year's targets", ""),
		metric("On course", fmt.Sprintf("%d of %d", on, measured), "Of those measured", ""), metric("Still to assign", count(unassigned), "Priorities with a balance", "")),
		list, milestones, strategic), nil
}

// strategic is the year's published strategic priorities, which the existing
// country distribution carries and a regional priority may belong to.
func (v *view) strategic() (*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, `SELECT title, level, COALESCE(expected_result, ''), COALESCE(target_guidance, '') FROM hr_strategic_priority
 WHERE fy = $1 AND status = 'published' AND level IN ('global', 'regional') ORDER BY level, sequence, title, id`, v.fy)
	if err != nil {
		return nil, fmt.Errorf("regional: reading the strategic priorities: %w", err)
	}
	var title, level, expected, guidance string
	out := []*screensv1.PageRow{}
	if _, err := pgx.ForEachRow(rows, []any{&title, &level, &expected, &guidance}, func() error {
		out = append(out, row(&screensv1.PageCell{Text: title, Strong: true}, cell(desk.Upper1(level)), cell(orNone(expected)), cell(orNone(guidance))))
		return nil
	}); err != nil {
		return nil, fmt.Errorf("regional: reading the strategic priorities: %w", err)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return paged("Published strategic priorities", "", []*screensv1.PageColumn{col("Priority"), col("Level"), col("Expected result"), col("Target guidance")}, out, v.query, "strategic_page"), nil
}

func (v *view) goal(id string) (*screensv1.GetPageResponse, error) {
	rows, err := v.s.db.Query(v.ctx, goalSQL+`g.id::text = $1 AND g.region_id = $2::uuid`, id, v.region.ID)
	if err != nil {
		return nil, fmt.Errorf("regional: reading a priority: %w", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Goal])
	if err != nil {
		return nil, fmt.Errorf("regional: reading a priority: %w", err)
	}
	if len(list) == 0 {
		return nil, pagegate.ErrNotAvailable
	}
	g := list[0]
	v.fy = g.FY
	shares, err := readShares(v.ctx, v.s.db, v.region.ID, g.FY)
	if err != nil {
		return nil, err
	}
	shares = slices.DeleteFunc(shares, func(x Share) bool { return x.GoalID != g.ID })
	all := slices.Clone(shares)
	mine := slices.ContainsFunc(shares, func(x Share) bool { return x.UserID == v.Person.UserID })
	if !mine && !v.may(orgstructure.Priorities) {
		return nil, pagegate.ErrNotAvailable
	}
	// A holder without the region's priorities reads their own share only.
	if !v.may(orgstructure.Priorities) {
		shares = slices.DeleteFunc(shares, func(x Share) bool { return x.UserID != v.Person.UserID })
	}
	m, _ := measureOf(g.Measure)
	sets := v.may(orgstructure.PrioritiesSet) && g.Status == "active"
	given, reported := 0.0, 0.0
	holders, months := []*screensv1.PageRow{}, []*screensv1.PageRow{}
	for _, x := range shares {
		given += x.Target
		reported += x.Reported
		a, holding := v.reportOf(x.UserID)
		p, _ := orgstructure.PositionOf(x.Position)
		name, scope := v.nameOf(x.UserID), "No longer in the position"
		st := Standing{}
		if holding && a.Position.Key == x.Position {
			scope = a.Scope()
			if st, err = v.s.stand(v.ctx, m, Credited(v.Structure, v.region.ID, g.Measure, all, x), x.Reported, x.Target, g.FY, v.today); err != nil {
				return nil, err
			}
		}
		line := row(&screensv1.PageCell{Text: name, Strong: true}, cell(p.Title), cell(scope), cell(figure(&x.Target, g.Unit)), cell(amount(x.Q1)), cell(amount(x.Q2)), cell(amount(x.Q3)), cell(amount(x.Q4)), cell(figure(st.Actual, g.Unit)), &screensv1.PageCell{Text: percent(st.Pct), Tone: tone(st.Pct)})
		if m.Rate {
			for i := 4; i < 8; i++ {
				line.Cells[i].Text = figure(&g.Target, g.Unit)
			}
		} else {
			mo := row(&screensv1.PageCell{Text: name, Strong: true})
			for _, n := range x.monthly(whole01(x)) {
				mo.Cells = append(mo.Cells, cell(amount(n)))
			}
			months = append(months, mo)
		}
		if sets {
			if Changeable(x) {
				desk.Act(line, desk.Menu("Change target", Root+"/priorities/"+x.ID+"/share"))
			}
			desk.Act(line, desk.Menu("Withdraw target", Root+"/priorities/"+x.ID+"/unassign"))
		}
		if x.UserID == v.Person.UserID && m.Key == Manual {
			desk.Act(line, desk.Button("Report progress", Root+"/priorities/"+x.ID+"/report", true))
		}
		holders = append(holders, line)
	}
	left := g.Target - given
	balance := figure(&left, g.Unit)
	if m.Rate {
		balance = "Shared level"
	}
	h := &screensv1.PageHeader{Eyebrow: v.region.Name, Title: g.Title, Description: g.Description, BackLabel: "Regional Priorities", BackHref: v.at(Root + "/priorities")}
	if g.Status != "active" {
		h.Badges = []*screensv1.PageBadge{{Text: "Withdrawn", Tone: "neutral"}}
	}
	if sets {
		h.Actions = append(h.Actions, desk.Button("Add milestone", Root+"/priorities/"+g.ID+"/milestone", false), desk.Button("Withdraw", Root+"/priorities/"+g.ID+"/withdraw", false))
		if m.Rate || left > 0 {
			h.Actions = append(h.Actions, desk.Button("Assign target", Root+"/priorities/"+g.ID+"/assign", true))
		}
	}
	var whole Standing
	if v.may(orgstructure.Priorities) {
		if whole, err = v.s.stand(v.ctx, m, v.region.Countries, reported, g.Target, g.FY, v.today); err != nil {
			return nil, err
		}
	}
	milestones, err := v.goalMilestones(g.ID, sets || mine)
	if err != nil {
		return nil, err
	}
	progress, err := v.progress(g, shares)
	if err != nil {
		return nil, err
	}
	columns := []*screensv1.PageColumn{col("Holder")}
	for _, n := range monthNames {
		columns = append(columns, num(n))
	}
	var monthly *screensv1.PageBlock
	if len(months) > 0 {
		monthly = table("Monthly targets", "", columns, months)
	}
	counted := map[bool]string{true: "A level every holder keeps", false: "Divided between the holders"}[m.Rate]
	return v.answer(h, strip("", metric("Target", figure(&g.Target, g.Unit), "FY"+g.FY+", due "+g.Due.Format("2 Jan 2006"), ""), metric("Not assigned", balance, counted, ""),
		metric("Achieved", figure(whole.Actual, g.Unit), measureWords(g, m), ""), metric("Progress", percent(whole.Pct), "Of the annual target. "+dueWords(g, m, v.today), "")),
		table("Who holds it", "Nobody holds this priority yet.", []*screensv1.PageColumn{col("Holder"), col("Position"), col("Scope"), num("Annual target"), num("Q1"), num("Q2"), num("Q3"), num("Q4"), num("Achieved"), num("Progress")}, holders),
		monthly, milestones, progress), nil
}

// dueWords is how much of a priority should be done by today.
func dueWords(g Goal, m measure, today time.Time) string {
	each := g.Target / 4
	if g.Target <= 0 {
		return ""
	}
	return percent(ptr((Share{Q1: each, Q2: each, Q3: each, Q4: each, Target: g.Target}).expected(m.Rate, g.FY, today)/g.Target*100)) + " was due by today"
}

// whole01 is whether a share counts whole things.
func whole01(x Share) bool {
	for _, n := range []float64{x.Q1, x.Q2, x.Q3, x.Q4} {
		if n != math.Trunc(n) {
			return false
		}
	}
	return true
}

func (v *view) goalMilestones(goal string, may bool) (*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, `SELECT m.id::text, m.title, m.due_on, m.done_at FROM org_structure.goal_milestone m WHERE m.goal_id = $1::uuid ORDER BY m.due_on, m.title, m.id`, goal)
	if err != nil {
		return nil, fmt.Errorf("regional: reading a priority's milestones: %w", err)
	}
	var id, title string
	var due time.Time
	var done *time.Time
	out := []*screensv1.PageRow{}
	if _, err := pgx.ForEachRow(rows, []any{&id, &title, &due, &done}, func() error {
		state := badge("Planned", "info")
		if done != nil {
			state = badge("Done "+when(done), "success")
		} else if due.Before(v.today) {
			state = badge("Overdue", "danger")
		}
		r := row(&screensv1.PageCell{Text: title, Strong: true}, cell(due.Format("2 Jan 2006")), state)
		if may && done == nil {
			desk.Act(r, desk.Button("Mark done", Root+"/priorities/"+id+"/milestone-done", false))
		}
		out = append(out, r)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("regional: reading a priority's milestones: %w", err)
	}
	return table("Milestones", "No milestone set.", []*screensv1.PageColumn{col("Milestone"), col("Due"), col("State")}, out), nil
}

// progress is what holders reported on a goal nothing else counts.
func (v *view) progress(g Goal, shares []Share) (*screensv1.PageBlock, error) {
	if g.Measure != Manual {
		return nil, nil
	}
	ids := []string{}
	for _, x := range shares {
		ids = append(ids, x.ID)
	}
	rows, err := v.s.db.Query(v.ctx, `SELECT p.id::text, COALESCE(u.name, ''), p.achieved_on, p.amount::float8, p.evidence, p.status, p.review_note FROM org_structure.goal_progress p
 LEFT JOIN "user" u ON u.id = p.by_user_id WHERE p.share_id::text = ANY($1) ORDER BY p.status <> 'submitted', p.achieved_on DESC, p.id`, ids)
	if err != nil {
		return nil, fmt.Errorf("regional: reading the reported progress: %w", err)
	}
	states := map[string][2]string{"submitted": {"Waiting for the RVP", "warning"}, "accepted": {"Accepted", "success"}, "returned": {"Returned", "danger"}}
	var id, who, evidence, status, reply string
	var on time.Time
	var n float64
	out := []*screensv1.PageRow{}
	if _, err := pgx.ForEachRow(rows, []any{&id, &who, &on, &n, &evidence, &status, &reply}, func() error {
		r := row(cell(on.Format("2 Jan 2006")), cell(who), cell(figure(&n, g.Unit)), cell(evidence), badge(states[status][0], states[status][1]))
		if reply != "" {
			r.Details = []*screensv1.PageFact{{Label: "Answer", Value: reply}}
		}
		if status == "submitted" && v.leads() {
			desk.Act(r, desk.Button("Review", Root+"/priorities/"+id+"/review", false))
		}
		out = append(out, r)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("regional: reading the reported progress: %w", err)
	}
	return paged("Reported progress", "Nothing reported yet.", []*screensv1.PageColumn{col("Date"), col("By"), num("Amount"), col("Evidence"), col("State")}, out, v.query, "progress_page"), nil
}
