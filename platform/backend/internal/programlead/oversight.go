package programlead

import (
	"maps"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

const oversightPage = Root + "/oversight"

// oversightTabs are the program's areas on one page: each is the same
// records and the same choices, read for a different question.
var oversightTabs = [][2]string{{"priorities", "Priorities"}, {"planning", "Planning"}, {"execution", "Execution"}, {"ssa", "SSA"}, {"core", "Core schools"}, {"clusters", "Clusters"}, {"training", "Training"},
	{"partners", "Partners"}, {"departments", "Departments"}, {"finance", "Finance"}, {"impact", "Impact"}}

// alongside are the fuller pages about a tab's subject.
var alongside = map[string][]*screensv1.PageLink{
	"priorities": {{Text: "Strategic priorities", Href: "/priorities/master"}},
	"planning":   {{Text: "Country Oversight", Href: "/country-planning-oversight/"}, {Text: "Country Map", Href: "/country-map/"}},
	"execution":  {{Text: "Decision Log", Href: "/decision-log"}},
	"core":       {{Text: "Core School Oversight", Href: "/core-schools-oversight/"}},
	"clusters":   {{Text: "Cluster Oversight", Href: "/cluster-oversight/"}},
	"partners":   {{Text: "Partner Oversight", Href: "/partner-oversight/"}},
	"finance":    {{Text: "Budget", Href: "/budget"}, {Text: "Work Plan", Href: "/work-plan"}},
}

func (v *view) oversight(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) > 0 {
		return nil, pagegate.ErrNotAvailable
	}
	t, err := v.read()
	if err != nil {
		return nil, err
	}
	filters, err := v.allFilters(t)
	if err != nil {
		return nil, err
	}
	build := map[string]func(*tables) ([]*screensv1.PageBlock, error){"priorities": v.prioritiesTab, "planning": v.planningTab, "execution": v.executionTab, "ssa": v.ssaTab, "core": v.coreTab, "clusters": v.clustersTab,
		"training": v.trainingTab, "partners": v.partnersTab, "departments": v.departmentsTab, "finance": v.financeTab, "impact": v.impactTab}[v.tab]
	blocks, err := build(t)
	if err != nil {
		return nil, err
	}
	blocks = append(blocks, v.related(alongside[v.tab]...)...)
	h := v.header("Program Oversight", "How the countries plan, deliver and improve, down to each school.")
	if v.may(v.leads) {
		h.Actions = append(h.Actions, desk.Button("Recommendations", v.at(advicePage), false))
	}
	h.Actions = append(h.Actions, v.export("tab", v.tab))
	return answer(h, append(append([]*screensv1.PageBlock{filters}, blocks...), v.apart(false))...), nil
}

// byCountry are the tallies of the countries chosen, those with no record
// included.
func (v *view) byCountry(t *tables) (tally, map[string]*tally) {
	all, rows := t.tallies(v.sieve, groupings[0])
	out := map[string]*tally{}
	for _, p := range v.countries {
		out[p.ID] = &tally{Key: p.ID, Name: p.Name}
	}
	for _, x := range rows {
		if x.Key != "" {
			out[x.Key] = x
		}
	}
	return all, out
}

// countryRow starts a country's row, its name leading one step down.
func (v *view) countryRow(p place, path, next string, cells ...*screensv1.PageCell) *screensv1.PageRow {
	return regional.RowOf(append([]*screensv1.PageCell{regional.Link(p.Name, v.at(path, "country", p.Code, "by", next))}, cells...)...)
}

func num(n int) *screensv1.PageCell { return regional.Cell(regional.Count(n)) }

func dec(v *float64) *screensv1.PageCell { return regional.Cell(regional.Decimal(v)) }

// follow adds the follow-up button for whoever may raise one.
func (v *view) follow(row *screensv1.PageRow, about subject, country, issue string) *screensv1.PageRow {
	if v.leads(country) {
		desk.Act(row, v.raise("Follow up", about, issue))
	}
	return row
}

// Priorities.

// aim is one milestone of a country's approved priorities, with what was
// given out of it.
type aim struct {
	ID, Priority, Title, Unit, Method, Defined, Country string
	Target                                              *float64
	Due                                                 *time.Time
	Shared, Leads, CCEOs                                float64
	Holders                                             int
	Plans, Done, Credited, Unmatched, Unproved          int
}

// aims are the year's published priorities' milestones. A priority with no
// country is every country's.
func (v *view) aims() ([]aim, error) {
	return collect[aim](v.ctx, v.s.db, "reading the countries' priorities", `WITH here AS (SELECT al.alias, al.country_id::text AS country FROM country_registry.country_alias al WHERE al.country_id::text = ANY($2)),
 shared AS (SELECT a.milestone_id, sum(a.allocated_target) FILTER (WHERE a.parent_id IS NULL AND a.allocated_to_type <> 'country') AS shared, sum(a.allocated_target) FILTER (WHERE a.allocated_to_type = 'team') AS leads,
   sum(a.allocated_target) FILTER (WHERE a.allocated_to_type = 'employee' AND a.parent_id IS NOT NULL) AS cceos, count(*) FILTER (WHERE a.allocated_to_type <> 'country') AS holders FROM hr_milestone_allocation a WHERE a.status = 'approved' GROUP BY 1),
 work AS (SELECT a.milestone_id, count(DISTINCT x.id) FILTER (WHERE x.status <> ALL($3)) AS plans, count(DISTINCT x.id) FILTER (WHERE x.status = ANY($4)) AS done,
   count(DISTINCT x.id) FILTER (WHERE x.status <> ALL($3) AND COALESCE(NULLIF(x.focus_intervention, ''), x.purpose_intervention, '') = '') AS unmatched
   FROM hr_activity_priority_link l JOIN hr_milestone_allocation a ON a.id = l.allocation_id JOIN activity x ON x.id = l.activity_id AND x.deleted_at IS NULL GROUP BY 1),
 credit AS (SELECT r.milestone_id, count(DISTINCT c.activity_id) AS credited, count(DISTINCT c.activity_id) FILTER (WHERE x.status <> ALL($4)) AS unproved
   FROM hr_milestone_progress_credit c JOIN hr_milestone_activity_rule r ON r.id = c.rule_id JOIN activity x ON x.id = c.activity_id WHERE c.reversed_at IS NULL GROUP BY 1)
 SELECT m.id, p.title, m.title, COALESCE(m.target_unit, ''), COALESCE(m.allocation_method, ''), m.definition_status, COALESCE((SELECT country FROM here WHERE alias = p.country_id), ''), m.target_value::float8, m.due_date,
  COALESCE(s.shared, 0)::float8, COALESCE(s.leads, 0)::float8, COALESCE(s.cceos, 0)::float8, COALESCE(s.holders, 0)::int, COALESCE(w.plans, 0)::int, COALESCE(w.done, 0)::int, COALESCE(c.credited, 0)::int, COALESCE(w.unmatched, 0)::int, COALESCE(c.unproved, 0)::int
 FROM hr_priority_milestone m JOIN hr_strategic_priority p ON p.id = m.priority_id LEFT JOIN shared s ON s.milestone_id = m.id LEFT JOIN work w ON w.milestone_id = m.id LEFT JOIN credit c ON c.milestone_id = m.id
 WHERE p.fy = $1 AND p.status = 'published' AND m.active AND (p.country_id IS NULL OR p.country_id = '' OR p.country_id IN (SELECT alias FROM here)) ORDER BY p.sequence, p.title, m.source_order, m.title, m.id`,
		v.fy, idsOf(v.countries), regional.NotInPlanStatuses(), regional.DeliveredStatuses())
}

// wrong are what stands out in a milestone: how its target was shared out,
// planned and reached. elapsed is how much of the year has gone, and pct
// what the country's own contract says was achieved.
func (a aim) wrong(elapsed float64, pct *float64) []string {
	out := []string{}
	field := a.Method == "field_cascade" || a.Method == "specialist"
	add := func(on bool, text string) {
		if on {
			out = append(out, text)
		}
	}
	if a.Method == "non_scoreable" {
		return nil
	}
	add(a.Target == nil || *a.Target == 0, "No target")
	if a.Target != nil && *a.Target > 0 && field {
		add(a.Holders == 0, "Not shared out")
		add(a.Holders > 0 && a.Shared < *a.Target, plain(pointTo(*a.Target-a.Shared))+" not shared out")
		add(a.Shared > *a.Target, plain(pointTo(a.Shared-*a.Target))+" shared beyond the target")
		add(a.Holders > 0 && a.Plans == 0, "No activity planned")
	}
	add(a.Unmatched > 0, regional.Plural(a.Unmatched, "activity names", "activities name")+" no SSA area")
	add(a.Unproved > 0, regional.Plural(a.Unproved, "credit", "credits")+" without a valid completion")
	if pct != nil {
		add(*pct > 150, "Far above target: check the target")
		add(*pct < 100 && elapsed > 0.25 && *pct/elapsed < fair, "Unlikely to be reached in time")
	}
	return out
}

func pointTo(v float64) *float64 { return &v }

// plain is an amount without a decimal it does not need.
func plain(v *float64) string {
	if v != nil && *v == float64(int64(*v)) {
		return regional.Big(int64(*v))
	}
	return regional.Decimal(v)
}

func (v *view) prioritiesTab(t *tables) ([]*screensv1.PageBlock, error) {
	goals, err := v.priorities()
	if err != nil {
		return nil, err
	}
	list, err := v.aims()
	if err != nil {
		return nil, err
	}
	starts, ends := regional.YearDays(v.fy)
	elapsed := min(1, max(0, t.today.Sub(starts).Hours()/ends.Sub(starts).Hours()))
	summary, rows := []*screensv1.PageRow{}, []*screensv1.PageRow{}
	for _, p := range v.countries {
		pct, n, set, shared, plans, trouble := map[string]*float64{}, 0, 0, 0, 0, 0
		for _, x := range goals[p.ID].Rows {
			pct[x.ID] = x.Pct
		}
		for _, a := range list {
			if a.Country != "" && a.Country != p.ID {
				continue
			}
			n++
			if a.Target != nil && *a.Target > 0 {
				set++
			}
			if a.Holders > 0 {
				shared++
			}
			plans += a.Plans
			why := a.wrong(elapsed, pct[a.ID])
			state := regional.Badge("In order", "success")
			if len(why) > 0 {
				trouble++
				state = regional.Badge(why[0], "warning")
			}
			left := regional.None
			if a.Target != nil {
				left = plain(pointTo(max(0, *a.Target-a.Shared)))
			}
			row := regional.RowOf(regional.Cell(p.Name), regional.Cell(a.Title), regional.Cell(strings.TrimSpace(plain(a.Target)+" "+a.Unit)), regional.Cell(plain(&a.Shared)), regional.Cell(left), num(a.Plans), num(a.Done), shareCell(pct[a.ID]), state)
			row.Details = factsOf("Priority", a.Priority, "With Program Leads", plain(&a.Leads), "With CCEOs", plain(&a.CCEOs), "Holders", whole(a.Holders), "Due", regional.When(a.Due), "What stands out", strings.Join(why, ", ")).Facts
			issue := "priority"
			if a.Holders == 0 || a.Target == nil {
				issue = "targets"
			}
			rows = append(rows, v.follow(row, subject{Kind: "country", ID: p.ID}, p.ID, issue))
		}
		summary = append(summary, v.follow(regional.RowOf(regional.Link(p.Name, v.at(figuresPage+"/priorities", "country", p.Code)), num(n), num(set), num(shared), num(plans), shareCell(goals[p.ID].Pct), num(trouble)), subject{Kind: "country", ID: p.ID}, p.ID, "targets"))
	}
	table := regional.Table("Priorities by country", "", []*screensv1.PageColumn{regional.Col("Country"), regional.Num("Milestones"), regional.Num("With a target"), regional.Num("Shared out"), regional.Num("Activities planned"), regional.Num("Achieved"), regional.Num("To look at")}, summary)
	table.GetTable().HeaderLink = &screensv1.PageLink{Text: "Open Priorities", Href: "/priorities"}
	table.GetTable().Footnote = "The Country Director and Impact Assessment own a country's targets. From here you can ask about them, not change them."
	return []*screensv1.PageBlock{table, regional.Paged("How each target is shared out", "No published priority for this year yet.", []*screensv1.PageColumn{regional.Col("Country"), regional.Col("Milestone"), regional.Num("Target"), regional.Num("Shared out"), regional.Num("Left to share"), regional.Num("Activities"), regional.Num("Done"), regional.Num("Achieved"), regional.Col("State")}, rows, v.query, "aims_page"), v.gapBlock(t, "priorities")}, nil
}

// Planning.

func (v *view) planningTab(t *tables) ([]*screensv1.PageBlock, error) {
	all, of := v.byCountry(t)
	rows, demand := []*screensv1.PageRow{}, []*screensv1.PageRow{}
	for _, p := range v.countries {
		x := of[p.ID]
		staff, err := v.people(v.ctx, p.ID, roleLead, roleCCEO)
		if err != nil {
			return nil, err
		}
		leads := 0
		for _, s := range staff {
			if s.Role == roleLead {
				leads++
			}
		}
		clusters, meeting := 0, map[string]bool{}
		for _, g := range t.clusters {
			if g.Country == p.ID {
				clusters++
			}
		}
		for _, a := range t.work {
			if a.Country == p.ID && a.Cluster != "" && a.inPlan && a.Kind == "cluster_meeting" {
				meeting[a.Cluster] = true
			}
		}
		trained, cores, coresDone := 0, 0, 0
		r, ruled := t.rules[p.ID]
		for _, s := range t.schools {
			if s.Country != p.ID || !v.sieve.admits(s) {
				continue
			}
			if s.taught+s.trained > 0 {
				trained++
			}
			if s.Kind == "core" && ruled {
				cores += r.CoreStaff + r.CorePartner
				coresDone += min(s.byStaff, r.CoreStaff) + min(s.byPartner, r.CorePartner)
			}
		}
		capacity, due, partnerDue := regional.Cell("No rule set"), regional.Cell("No rule set"), regional.Cell("No rule set")
		var used *float64
		if ruled {
			able := (len(staff)-leads)*r.CCEO + leads*r.Lead
			capacity, due, partnerDue = num(able), num(x.Demand), num(x.Core*r.CorePartner)
			used = regional.ShareOf(x.StaffVisits, able)
		}
		row := regional.RowOf(regional.Link(p.Name, v.at(figuresPage+"/planning", "country", p.Code, "by", "lead")), capacity, num(x.StaffVisits), shareCell(used), partnerDue, num(x.PartnerVisits), due, num(x.Covered), shareCell(x.coverage()))
		if ruled {
			row.Details = factsOf("Visits a CCEO makes in a year", whole(r.CCEO), "Visits a Program Lead makes in a year", whole(r.Lead), "CCEOs and Program Leads", whole(len(staff)-leads)+" and "+whole(leads),
				"Each core school", whole(r.CoreStaff)+" by staff, "+whole(r.CorePartner)+" by partners", "Each client school", whole(r.Client)).Facts
		}
		if !ruled && (v.directs(p.ID) || v.Admin) {
			desk.Act(row, desk.Button("Set the rule", Root+"/planning-rule/"+p.ID+"?fy="+v.fy, false))
		} else {
			v.follow(row, subject{Kind: "country", ID: p.ID}, p.ID, "planning")
		}
		rows = append(rows, row)
		demand = append(demand, v.countryRow(p, figuresPage+"/planning", "lead", num(x.Schools), regional.Cell(regional.Of(trained, x.Schools)), regional.Cell(regional.Of(x.Clustered, x.Schools)), regional.Cell(regional.Of(len(meeting), clusters)), regional.Cell(regional.Of(coresDone, cores)), num(x.NoVisit)))
	}
	visits := regional.Table("Visits planned", "No country here yet.", []*screensv1.PageColumn{regional.Col("Country"), regional.Num("Staff can make"), regional.Num("Staff planned"), regional.Num("Used"), regional.Num("Partners owe"), regional.Num("Partners planned"), regional.Num("Schools are due"), regional.Num("Covered"), regional.Num("Coverage")}, rows)
	visits.GetTable().Footnote = "What staff can make and what the schools are due are two separate figures. Each country has its own rule; a country without one is not measured by another's."
	return []*screensv1.PageBlock{regional.Strip("",
		regional.MetricOf("Coverage of visits due", regional.Percent(all.coverage()), regional.Of(all.Covered, all.Demand)+" visits", v.at(figuresPage+"/planning")),
		regional.MetricOf("Schools with a visit planned", regional.Of(all.WithVisit, all.WithVisit+all.NoVisit), "", v.at(Root+"/gaps/no-visit")),
		regional.MetricOf("Partner activities", regional.Count(all.ByPartner), "Handed to partners this year", v.at(oversightPage, "tab", "partners")),
		regional.MetricOf("Without a day", regional.Count(all.Undated), "Planned activities with no day yet", "")),
		visits, regional.Table("Training, clusters and core schools", "", []*screensv1.PageColumn{regional.Col("Country"), regional.Num("Schools"), regional.Num("With training"), regional.Num("In a cluster"), regional.Num("Clusters with a meeting"), regional.Num("Core visits planned"), regional.Num("No visit planned")}, demand),
		v.gapBlock(t, "planning")}, nil
}

// Execution.

// stages are an activity's states in the order work goes through them; only
// those that hold something are shown.
var stages = []struct {
	label  string
	states []string
}{{"Not planned", []string{"not_planned"}}, {"Waiting for the school's owner", []string{"awaiting_owner_approval"}}, {"Planned", []string{"planned"}}, {"With a partner, no day yet", []string{"assigned_to_partner"}}, {"Scheduled", []string{"scheduled", "partner_scheduled", "rescheduled"}},
	{"In progress", []string{"in_progress", "completion_started"}}, {"Evidence submitted", []string{"evidence_uploaded", "evidence_accepted", "submitted_to_pl"}}, {"Returned for correction", []string{"returned", "returned_by_pl", "returned_by_ia"}},
	{"Salesforce ID to come", []string{"salesforce_id_required"}}, {"Waiting for verification", []string{"awaiting_ia_verification"}}, {"Completed", []string{"completed"}}, {"Verified", []string{"ia_verified"}}, {"Accounted for", []string{"accountant_confirmed"}},
	{"Closed", []string{"closed"}}, {"Cancelled, deferred or rejected", []string{"cancelled", "deferred", "rejected"}}}

func (v *view) executionTab(t *tables) ([]*screensv1.PageBlock, error) {
	all, of := v.byCountry(t)
	rows := []*screensv1.PageRow{}
	for _, p := range v.countries {
		x := of[p.ID]
		row := v.countryRow(p, figuresPage+"/execution", "lead", num(x.Expected), num(x.Scheduled), num(x.Due), num(x.DueDone), num(x.Verified), num(x.Overdue), shareCell(x.punctual()), shareCell(x.completion()))
		rows = append(rows, v.follow(row, subject{Kind: "country", ID: p.ID}, p.ID, "execution"))
	}
	table := regional.Table("Execution by country", "No country here yet.", []*screensv1.PageColumn{regional.Col("Country"), regional.Num("Expected"), regional.Num("Scheduled"), regional.Num("Due"), regional.Num("Completed"), regional.Num("Verified"), regional.Num("Overdue"), regional.Num("On time"), regional.Num("Completion")}, rows)
	table.GetTable().Footnote = "Completion is what was done of what was due by today. On time is read against the day planned; work still ahead is never overdue."
	counts := map[string]int{}
	for _, a := range t.work {
		if v.sieve.takes(t, a) {
			counts[a.Status]++
		}
	}
	stageRows := []*screensv1.PageRow{}
	for _, s := range stages {
		n := 0
		for _, k := range s.states {
			n += counts[k]
		}
		if n > 0 {
			stageRows = append(stageRows, regional.RowOf(regional.Cell(s.label), num(n)))
		}
	}
	return []*screensv1.PageBlock{regional.Strip("", regional.MetricOf("Completion", regional.Percent(all.completion()), regional.Of(all.DueDone, all.Due)+" due", v.at(figuresPage+"/execution")), regional.MetricOf("On time", regional.Percent(all.punctual()), regional.Of(all.OnTime, all.Due)+" due", ""),
		regional.MetricOf("Verified", regional.Percent(all.verification()), regional.Of(all.Verified, all.Owed)+" that need it", v.at(Root+"/gaps/unverified")), regional.MetricOf("Overdue", regional.Count(all.Overdue), "Past their day and not done", v.at(Root+"/gaps/overdue"))),
		table, regional.Table("Where the work stands", "No activity this year.", []*screensv1.PageColumn{regional.Col("Stage"), regional.Num("Activities")}, stageRows), v.gapBlock(t, "execution"), v.workTable(t, func(a *activity) bool { return a.inPlan && v.sieve.takes(t, a) })}, nil
}

// SSA.

func (v *view) ssaTab(t *tables) ([]*screensv1.PageBlock, error) {
	_, of := v.byCountry(t)
	rows := []*screensv1.PageRow{}
	for _, p := range v.countries {
		x := of[p.ID]
		row := v.countryRow(p, figuresPage+"/ssa", "district", num(x.Schools), num(x.Assessed), dec(x.earlier()), dec(x.later()), changeCell(x.change()), num(x.Improved), num(x.Declined))
		rows = append(rows, v.follow(row, subject{Kind: "country", ID: p.ID}, p.ID, "ssa"))
	}
	table := regional.Table("SSA by country", "No country here yet.", []*screensv1.PageColumn{regional.Col("Country"), regional.Num("Eligible schools"), regional.Num("Assessed"), regional.Num("Previous SSA"), regional.Num("Current SSA"), regional.Num("Change"), regional.Num("Improving"), regional.Num("Declining")}, rows)
	table.GetTable().Footnote = "Previous, current and change are of the same schools: those with a confirmed SSA in both years on the same interventions."
	return []*screensv1.PageBlock{table, v.interventions(t), v.gapBlock(t, "ssa")}, nil
}

// Core schools.

func (v *view) coreTab(t *tables) ([]*screensv1.PageBlock, error) {
	all, _ := v.byCountry(t)
	moves, err := v.s.region.Movements(v.ctx, idsOf(v.countries))
	if err != nil {
		return nil, err
	}
	exams, err := v.exams()
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, s := range t.schools {
		if s.Kind != "core" || !v.sieve.admits(s) {
			continue
		}
		visits, trainings, pack := regional.None, regional.None, regional.Badge("Not set", "warning")
		if set, complete := s.packaged(); set {
			visits, trainings = regional.Of(*s.VisitsDone, *s.Visits), regional.Of(*s.TrainingsDone, *s.Trainings)
			switch {
			case complete:
				pack = regional.Badge("Complete", "success")
			case s.onPace(t.today, t.fy):
				pack = regional.Badge("On pace", "success")
			default:
				pack = regional.Badge("Behind", "danger")
			}
		}
		grew := regional.None
		if m := moves[s.ID]; m.Before != nil && m.Now != nil {
			grew = signedWhole(*m.Now - *m.Before)
		}
		advice, issue := s.advice(t)
		row := regional.RowOf(regional.Link(s.Name, recordPage("school", s.ID)), regional.Cell(regional.OrNone(s.Code)), regional.Cell(v.nameOf(s.Country)), regional.Cell(regional.OrNone(s.OwnerName)), changeCell(s.change()), regional.Cell(visits), regional.Cell(trainings), pack, regional.Cell(regional.OrNone(exams[s.ID])), regional.Cell(grew), regional.Cell(advice))
		rows = append(rows, v.follow(row, subject{Kind: "school", ID: s.ID}, s.Country, issue))
	}
	list := regional.Paged("Core schools", "No core school for these choices.", []*screensv1.PageColumn{regional.Col("School"), regional.Col("School ID"), regional.Col("Country"), regional.Col("CCEO"), regional.Num("SSA change"), regional.Num("Visits"), regional.Num("Training"), regional.Col("Package"), regional.Col("Exam trend"), regional.Num("Enrollment"), regional.Col("Recommendation")}, rows, v.query, "core_page")
	list.GetTable().Footnote = "A recommendation asks for a review. It never changes a school's category: the existing verification and approval do."
	return []*screensv1.PageBlock{regional.Strip("", regional.MetricOf("Core schools", regional.Count(all.Core), "", v.at(figuresPage+"/core")), regional.MetricOf("Packages complete", regional.Of(all.CoreComplete, all.CoreSet), "Of the packages set", ""), regional.MetricOf("On pace", regional.Of(all.OnPace, all.Core), "As far along as the year", ""),
		regional.MetricOf("Champion schools", regional.Count(all.Champion), "", "/champion-schools")), v.gapBlock(t, "core"), list}, nil
}

func signedWhole(n int) string {
	if n > 0 {
		return "+" + regional.Count(n)
	}
	if n < 0 {
		return "-" + regional.Count(-n)
	}
	return "0"
}

// advice is what the records suggest for a core school, for a person to
// decide on.
func (s *school) advice(t *tables) (text, issue string) {
	set, complete := s.packaged()
	c := s.change()
	switch {
	case c != nil && *c <= -1:
		return "Review why its SSA fell", "ssa"
	case s.Now != nil && *s.Now < lowScore:
		return "Intensive support", "ssa"
	case !set:
		return "Set its package", "package"
	case complete && s.Now != nil && *s.Now >= 8 && (c == nil || *c >= 0):
		return "Review for Champion", "champion"
	case complete && s.Now == nil:
		return "Confirm this year's SSA", "data"
	case complete:
		return "Verify its progress", "attention"
	case !s.onPace(t.today, t.fy):
		return "Complete the missing visits or trainings", "package"
	}
	return "Continue", "attention"
}

// exams is each school's national examination score between its last two
// verified years.
func (v *view) exams() (map[string]string, error) {
	type result struct {
		School, FY string
		Score      *float64
	}
	list, err := collect[result](v.ctx, v.s.db, "reading the examination results", `SELECT school_id, fy, (sum(mean_score / NULLIF(max_score, 0) * learners_tested) * 100 / NULLIF(sum(learners_tested) FILTER (WHERE mean_score IS NOT NULL AND max_score > 0), 0))::float8
 FROM impact_learning_result WHERE assessment_type = 'national_exam' AND deleted_at IS NULL AND verification_status = 'confirmed' AND fy <= $1 GROUP BY 1, 2 ORDER BY 1, 2 DESC`, v.fy)
	if err != nil {
		return nil, err
	}
	at := map[string][]float64{}
	for _, x := range list {
		if x.Score != nil && len(at[x.School]) < 2 {
			at[x.School] = append(at[x.School], *x.Score)
		}
	}
	out := map[string]string{}
	for id, x := range at {
		out[id] = regional.Percent(&x[0])
		if len(x) == 2 {
			d := x[0] - x[1]
			out[id] += " (" + signed(&d) + ")"
		}
	}
	return out, nil
}

// Clusters.

func (v *view) clustersTab(t *tables) ([]*screensv1.PageBlock, error) {
	by := groupingOf("cluster")
	all, list := t.tallies(v.sieve, by)
	of := map[string]*tally{}
	for _, x := range list {
		of[x.Key] = x
	}
	groups := slices.SortedFunc(maps.Values(t.clusters), func(a, b *group) int { return strings.Compare(a.Name+a.ID, b.Name+b.ID) })
	rows, met := []*screensv1.PageRow{}, 0
	for _, g := range groups {
		x := of[g.ID]
		if x == nil {
			continue
		}
		came, state := regional.None, regional.Badge("Meeting", "success")
		last := g.lastOf(1)
		if len(last) > 0 {
			met++
			came = regional.Of(last[0].Came, max(last[0].Invited, last[0].Came))
			if s := last[0].share(); s != nil && *s < fewCame {
				state = regional.Badge("Few come", "warning")
			}
		}
		if g.Last == nil {
			state = regional.Badge("No meeting", "danger")
		} else if t.today.Sub(*g.Last) > quiet {
			state = regional.Badge("Quiet", "warning")
		}
		row := regional.RowOf(regional.Link(g.Name, recordPage("cluster", g.ID)), regional.Cell(v.nameOf(g.Country)), regional.Cell(regional.OrNone(g.District)), num(g.Schools), regional.Cell(regional.Of(x.MeetingsDone, x.Meetings)), regional.Cell(regional.When(g.Last)), regional.Cell(came), num(x.Trained), dec(x.average()), changeCell(x.change()), state)
		row.Details = factsOf("Leader", g.Leader, "Core schools", whole(x.Core), "Champion schools", whole(x.Champion), "Teachers who attended trainings", regional.Count(x.Teachers), "School leaders who attended", regional.Count(x.Leaders), "Schools needing attention", regional.Count(x.Attention)).Facts
		issue := "attendance"
		if state.Text == "Meeting" && x.change() != nil && *x.change() > 0 {
			issue = "peer"
		}
		rows = append(rows, v.follow(row, subject{Kind: "cluster", ID: g.ID}, g.Country, issue))
	}
	return []*screensv1.PageBlock{regional.Strip("", regional.MetricOf("Clusters", regional.Count(len(rows)), regional.Count(met)+" met this year", ""), regional.MetricOf("Schools in a cluster", regional.Of(all.Clustered, all.Schools), "", v.at(Root+"/gaps/no-cluster")), regional.MetricOf("Meetings held", regional.Of(all.MeetingsDone, all.Meetings), "Of those planned", "")),
		v.gapBlock(t, "clusters"), regional.Paged("Clusters", "No cluster for these choices.", []*screensv1.PageColumn{regional.Col("Cluster"), regional.Col("Country"), regional.Col("District"), regional.Num("Schools"), regional.Num("Meetings held"), regional.Col("Last met"), regional.Num("Came last time"), regional.Num("Schools trained"), regional.Num("SSA"), regional.Num("SSA change"), regional.Col("State")}, rows, v.query, "clusters_page")}, nil
}

// Training.

func (v *view) trainingTab(t *tables) ([]*screensv1.PageBlock, error) {
	all, of := v.byCountry(t)
	rows := []*screensv1.PageRow{}
	for _, p := range v.countries {
		x := of[p.ID]
		row := v.countryRow(p, figuresPage+"/execution", "lead", num(x.Trainings), num(x.TrainingsDone), regional.Cell(regional.Of(x.Trained, x.Schools)), num(x.Teachers), num(x.Leaders))
		rows = append(rows, v.follow(row, subject{Kind: "country", ID: p.ID}, p.ID, "training"))
	}
	type course struct {
		name                             string
		planned, held, teachers, leaders int
		schools                          map[string]bool
	}
	at := map[string]*course{}
	for _, a := range t.work {
		if !a.trains || !a.inPlan || !v.sieve.takes(t, a) {
			continue
		}
		c := at[a.called()]
		if c == nil {
			c = &course{name: a.called(), schools: map[string]bool{}}
			at[c.name] = c
		}
		c.planned++
		if a.delivered {
			c.held++
			c.teachers += a.Teachers
			c.leaders += a.Leaders
			if a.School != "" {
				c.schools[a.School] = true
			}
			for _, id := range t.came[a.ID] {
				c.schools[id] = true
			}
		}
	}
	courses := []*screensv1.PageRow{}
	for _, k := range slices.Sorted(maps.Keys(at)) {
		c := at[k]
		courses = append(courses, regional.RowOf(regional.Cell(c.name), num(c.planned), num(c.held), num(len(c.schools)), num(c.teachers), num(c.leaders)))
	}
	table := regional.Table("Training by country", "", []*screensv1.PageColumn{regional.Col("Country"), regional.Num("Planned"), regional.Num("Held"), regional.Num("Schools reached"), regional.Num("Teachers attended"), regional.Num("Leaders attended")}, rows)
	table.GetTable().Footnote = "Attended counts places: a teacher at two trainings is counted twice. Teachers are recorded by number, not by name, so how many different teachers came is not known."
	return []*screensv1.PageBlock{regional.Strip("", regional.MetricOf("Trainings held", regional.Of(all.TrainingsDone, all.Trainings), "Of those planned", ""), regional.MetricOf("Schools reached", regional.Of(all.Trained, all.Schools), "Each school once", v.at(Root+"/gaps/no-training")), regional.MetricOf("Teachers attended", regional.Count(all.Teachers), "Places, not people", ""), regional.MetricOf("Leaders attended", regional.Count(all.Leaders), "Places, not people", "")),
		table, regional.Paged("By training", "No training in the plan.", []*screensv1.PageColumn{regional.Col("Training"), regional.Num("Planned"), regional.Num("Held"), regional.Num("Schools"), regional.Num("Teachers"), regional.Num("Leaders")}, courses, v.query, "courses_page"), v.gapBlock(t, "training")}, nil
}

// Partners.

func (v *view) partnersTab(t *tables) ([]*screensv1.PageBlock, error) {
	type key struct{ partner, country string }
	type sums struct {
		name                                                        string
		assigned, waiting, scheduled, done, verified, late, sent, n int
		schools                                                     map[string]bool
	}
	at := map[key]*sums{}
	get := func(k key, name string) *sums {
		if at[k] == nil {
			at[k] = &sums{name: name, schools: map[string]bool{}}
		}
		return at[k]
	}
	for _, a := range t.work {
		if a.Partner == "" || !a.inPlan || !v.sieve.takes(t, a) {
			continue
		}
		x := get(key{a.Partner, a.Country}, a.PartnerName)
		x.n++
		for _, y := range []struct {
			n  *int
			on bool
		}{{&x.scheduled, a.Day != nil && a.Status != "assigned_to_partner" && a.Status != "planned"}, {&x.done, a.delivered}, {&x.verified, a.verified}, {&x.late, a.late(t.today)}, {&x.sent, slices.Contains([]string{"returned", "returned_by_pl", "returned_by_ia"}, a.Status)}} {
			if y.on {
				*y.n++
			}
		}
	}
	type handed struct{ Partner, Name, School, Status, Country string }
	starts, ends := regional.YearDays(v.fy)
	list, err := collect[handed](v.ctx, v.s.db, "reading what partners were given", `SELECT a.partner_id, p.name, COALESCE(a.school_id, ''), a.status, COALESCE((SELECT ca.country_id::text FROM cluster c LEFT JOIN district d ON d.id = c.district_id JOIN region r ON r.id = COALESCE(c.region_id, d.region_id) JOIN country_registry.country_alias ca ON ca.alias = btrim(r.country) WHERE c.id = a.cluster_id), '')
 FROM partner_assignment a JOIN partner p ON p.id = a.partner_id AND p.deleted_at IS NULL LEFT JOIN activity x ON x.id = a.scheduled_activity_id WHERE COALESCE(x.fy, CASE WHEN a.created_at::date BETWEEN $2 AND $3 THEN $1::text END) = $1`, v.fy, starts, ends)
	if err != nil {
		return nil, err
	}
	returned := map[key]int{}
	for _, h := range list {
		country := h.Country
		s := t.byID[h.School]
		if s != nil {
			country = s.Country
			if !v.sieve.admits(s) {
				continue
			}
		}
		if v.sieve.Partner != "" && v.sieve.Partner != h.Partner || !slices.ContainsFunc(v.countries, func(p place) bool { return p.ID == country }) {
			continue
		}
		k := key{h.Partner, country}
		if strings.HasPrefix(h.Status, "returned") {
			returned[k]++
			continue
		}
		x := get(k, h.Name)
		x.assigned++
		if h.Status == "pending_scheduling" {
			x.waiting++
		}
		if h.School != "" {
			x.schools[h.School] = true
		}
	}
	quality, err := v.partnerQuality()
	if err != nil {
		return nil, err
	}
	keys := slices.SortedFunc(maps.Keys(at), func(a, b key) int {
		return strings.Compare(at[a].name+a.country+a.partner, at[b].name+b.country+b.partner)
	})
	rows := []*screensv1.PageRow{}
	for _, k := range keys {
		x := at[k]
		// Work planned without a hand-over on record is still the partner's.
		at, _ := v.placeOf(k.country)
		row := regional.RowOf(regional.Link(x.name, partnerPage(k.partner, at)), regional.Cell(v.nameOf(k.country)), num(max(x.assigned, x.n)), num(x.scheduled), num(x.done), num(x.verified), num(x.late), dec(quality[k.partner+"@"+k.country]))
		row.Details = factsOf("Schools handed over", whole(len(x.schools)), "Waiting for the partner's day", whole(x.waiting), "Handed back by the partner", whole(returned[k]), "Sent back for correction", whole(x.sent)).Facts
		rows = append(rows, v.follow(row, subject{Kind: "partner", ID: k.partner + "@" + k.country}, k.country, "partner"))
	}
	b := regional.Paged("Partners", "No partner work for these choices.", []*screensv1.PageColumn{regional.Col("Partner"), regional.Col("Country"), regional.Num("Assigned"), regional.Num("Scheduled"), regional.Num("Completed"), regional.Num("Verified"), regional.Num("Overdue"), regional.Num("Quality")}, rows, v.query, "partners_page")
	b.GetTable().Footnote = "Each column is its own step: assigned is not scheduled, scheduled is not done, done is not verified, and none of them is payment. What was handed back is not counted. Quality is the average of the observations made, from 1 to 5."
	return []*screensv1.PageBlock{b, regional.Table("What needs attention", "Nothing stands out for these choices.", []*screensv1.PageColumn{regional.Col("Issue"), regional.Col("How many")}, v.partnerGaps(t))}, nil
}

func (v *view) partnerGaps(t *tables) []*screensv1.PageRow {
	out := []*screensv1.PageRow{}
	g, _ := gapOf("partner-waiting")
	if n := len(g.find(v, t)); n > 0 {
		out = append(out, regional.RowOf(regional.Link(g.label, v.at(Root+"/gaps/"+g.key)), num(n)))
	}
	return out
}

// partnerQuality is the average score of the year's observations of each
// partner's work, by partner and country.
func (v *view) partnerQuality() (map[string]*float64, error) {
	type one struct {
		Key   string
		Score *float64
	}
	list, err := collect[one](v.ctx, v.s.db, "reading what was observed of partners", `SELECT partner_id || '@' || country_id::text, avg(score)::float8 FROM program_lead.observation WHERE partner_id IS NOT NULL AND score IS NOT NULL AND fy = $1 GROUP BY 1`, v.fy)
	out := map[string]*float64{}
	for _, x := range list {
		out[x.Key] = x.Score
	}
	return out, err
}

// Departments: what the departments' own pages hold, side by side. Teacher
// online learning is not among them: it is the Teacher Online Learning
// Manager's alone (the owner's decision, 2026-12-28).

func (v *view) departmentsTab(*tables) ([]*screensv1.PageBlock, error) {
	ids := idsOf(v.countries)
	program, err := v.s.region.ProgrammeByCountry(v.ctx, ids, v.fy)
	if err != nil {
		return nil, err
	}
	loans, err := v.s.region.LendingByCountry(v.ctx, ids, v.fy)
	if err != nil {
		return nil, err
	}
	tech, err := v.s.region.TechnologyByCountry(v.ctx, ids, v.fy)
	if err != nil {
		return nil, err
	}
	bt, et, sp := []*screensv1.PageRow{}, []*screensv1.PageRow{}, []*screensv1.PageRow{}
	for _, p := range v.countries {
		l, x, g := loans[p.ID], tech[p.ID], program[p.ID]
		about := subject{Kind: "country", ID: p.ID}
		bt = append(bt, v.follow(regional.RowOf(regional.Cell(p.Name), num(l.LoansDisbursed), num(l.SchoolsImpacted), num(l.EdtechLoans), regional.Cell(regional.Of(l.VerificationDone, l.VerificationDue)), num(l.StudentsReached)), about, p.ID, "finance"))
		et = append(et, v.follow(regional.RowOf(regional.Cell(p.Name), regional.Cell(regional.Of(x.Schools, g.Schools)), num(x.Units), regional.Cell(regional.Of(x.Working, x.UnitsChecked)), num(x.Attendances), num(x.Projects)), about, p.ID, "edtech"))
		sp = append(sp, v.follow(regional.RowOf(regional.Cell(p.Name), num(g.Projects), num(g.ProjectActivities), num(g.ProjectDelivered), shareCell(regional.ShareOf(g.ProjectDelivered, g.ProjectActivities))), about, p.ID, "execution"))
	}
	table := func(title, page string, rows []*screensv1.PageRow, columns ...*screensv1.PageColumn) *screensv1.PageBlock {
		b := regional.Table(title, "", append([]*screensv1.PageColumn{regional.Col("Country")}, columns...), rows)
		b.GetTable().HeaderLink = &screensv1.PageLink{Text: "Open the department", Href: page}
		return b
	}
	n := regional.Num
	return append([]*screensv1.PageBlock{table("Business Transformation", regional.Root+"/business-transformation?fy="+v.fy, bt, n("Loans paid out"), n("Schools financed"), n("EdTech loans"), n("Use verified"), n("Students in those schools")),
		table("Education Technology", regional.Root+"/edtech?fy="+v.fy, et, n("Schools with technology"), n("Devices"), n("Working of those checked"), n("Teacher attendances"), n("Projects")),
		table("Special Projects", "/special-projects", sp, n("Projects"), n("Activities planned"), n("Delivered"), n("Share"))},
		v.related(&screensv1.PageLink{Text: "EdTech Oversight", Href: "/edtech/oversight"}, &screensv1.PageLink{Text: "EdTech Workspace", Href: "/edtech/workspace"}, &screensv1.PageLink{Text: "EdTech Strategy and Plans", Href: "/edtech/strategy"}, &screensv1.PageLink{Text: "EdTech Programs", Href: "/edtech/programs"},
			&screensv1.PageLink{Text: "EdTech Partners", Href: "/edtech/partners"}, &screensv1.PageLink{Text: "EdTech Reviews and Tasks", Href: "/edtech/reviews"}, &screensv1.PageLink{Text: "Program implementation", Href: regional.Root + "/programs"})...), nil
}

// Finance.

func (v *view) financeTab(t *tables) ([]*screensv1.PageBlock, error) {
	list, err := v.s.region.MoneyByCountry(v.ctx, idsOf(v.countries), v.fy)
	if err != nil {
		return nil, err
	}
	rows, costs := []*screensv1.PageRow{}, []*screensv1.PageRow{}
	for _, p := range v.countries {
		m := list[p.ID]
		var planned, spent, visitsSpent, trainSpent int64
		visits, teachers, reached := 0, 0, map[string]bool{}
		for _, a := range t.work {
			if a.Country != p.ID {
				continue
			}
			if a.inPlan {
				planned += t.planned[a.ID]
			}
			spent += t.spent[a.ID]
			if a.delivered {
				if a.School != "" {
					reached[a.School] = true
				}
				for _, id := range t.came[a.ID] {
					reached[id] = true
				}
			}
			switch {
			case a.visits && a.delivered:
				visits++
				visitsSpent += t.spent[a.ID]
			case a.trains && a.delivered:
				teachers += a.Teachers
				trainSpent += t.spent[a.ID]
			}
		}
		used := regional.None
		if m.Envelope > 0 {
			u := float64(m.Accounted) / float64(m.Envelope) * 100
			used = regional.Percent(&u)
		}
		rows = append(rows, v.follow(regional.RowOf(regional.Cell(p.Name), regional.Cell(regional.MoneyOf(m.Currency, m.Envelope)), regional.Cell(regional.MoneyOf(m.Currency, planned)), regional.Cell(regional.MoneyOf(m.Currency, m.Requested)), regional.Cell(regional.MoneyOf(m.Currency, m.Paid)), regional.Cell(regional.MoneyOf(m.Currency, m.Accounted)), regional.Cell(used)), subject{Kind: "country", ID: p.ID}, p.ID, "execution"))
		each := func(total int64, n int) *screensv1.PageCell {
			if n == 0 || total == 0 {
				return regional.Cell(regional.None)
			}
			return regional.Cell(regional.MoneyOf(m.Currency, total/int64(n)))
		}
		costs = append(costs, regional.RowOf(regional.Cell(p.Name), num(len(reached)), each(spent, len(reached)), num(visits), each(visitsSpent, visits), num(teachers), each(trainSpent, teachers)))
	}
	budget := regional.Table("Program money", "", []*screensv1.PageColumn{regional.Col("Country"), regional.Num("Approved budget"), regional.Num("Planned work"), regional.Num("Requested"), regional.Num("Paid out"), regional.Num("Accounted for"), regional.Num("Budget used")}, rows)
	budget.GetTable().HeaderLink = &screensv1.PageLink{Text: "Open Budget Oversight", Href: regional.Root + "/budget?fy=" + v.fy}
	budget.GetTable().Footnote = "Each country is in its own currency. They are not added together: no exchange rate has been approved for it. Budget used is what was accounted for, of the approved budget."
	cost := regional.Table("What the work costs", "", []*screensv1.PageColumn{regional.Col("Country"), regional.Num("Schools reached"), regional.Num("Per school"), regional.Num("Visits done"), regional.Num("Per visit"), regional.Num("Teacher places"), regional.Num("Per place")}, costs)
	cost.GetTable().Footnote = "From money accounted for. Teachers are recorded by number, so the cost is per place at a training, not per person."
	return []*screensv1.PageBlock{budget, cost}, nil
}

// Impact.

func (v *view) impactTab(t *tables) ([]*screensv1.PageBlock, error) {
	_, of := v.byCountry(t)
	ids := idsOf(v.countries)
	program, err := v.s.region.ProgrammeByCountry(v.ctx, ids, v.fy)
	if err != nil {
		return nil, err
	}
	moves, err := v.s.region.Movements(v.ctx, ids)
	if err != nil {
		return nil, err
	}
	type told struct {
		Country string
		In, Ok  int
	}
	list, err := collect[told](v.ctx, v.s.db, "reading the stories of change", `SELECT al.country_id::text, count(*)::int, (count(*) FILTER (WHERE m.status = 'approved'))::int FROM mscs_story m LEFT JOIN "user" u ON u.id = m.user_id LEFT JOIN staff_profile sp ON sp.user_id = u.id AND sp.deleted_at IS NULL
 JOIN country_registry.country_alias al ON al.alias = COALESCE(NULLIF(m.country, ''), sp.country) WHERE al.country_id::text = ANY($1) AND m.story_date BETWEEN $2 AND $3 GROUP BY 1`, ids, first(regional.YearDays(v.fy)), second(regional.YearDays(v.fy)))
	if err != nil {
		return nil, err
	}
	stories := map[string]told{}
	for _, x := range list {
		stories[x.Country] = x
	}
	schools, people := []*screensv1.PageRow{}, []*screensv1.PageRow{}
	for _, p := range v.countries {
		x := of[p.ID]
		grew, known, financial, compared := 0, 0, 0, 0
		for _, s := range t.schools {
			if s.Country != p.ID || !v.sieve.admits(s) {
				continue
			}
			if m := moves[s.ID]; m.Before != nil && m.Now != nil {
				known++
				if *m.Now > *m.Before {
					grew++
				}
			}
			if a, ok := s.Scores["financial_health"]; ok && s.compares() {
				compared++
				if a > s.Scored["financial_health"] {
					financial++
				}
			}
		}
		schools = append(schools, v.countryRow(p, figuresPage+"/ssa", "district", regional.Cell(regional.Of(x.Improved, x.Compared)), regional.Cell(regional.Of(x.CoreComplete, x.CoreSet)), regional.Cell(regional.Of(financial, compared)), regional.Cell(regional.Of(grew, known)), num(x.Champion)))
		people = append(people, regional.RowOf(regional.Cell(p.Name), num(x.Teachers), num(x.Leaders), regional.Cell(regional.Big(program[p.ID].Students)), regional.Cell(regional.Of(stories[p.ID].Ok, stories[p.ID].In))))
	}
	a := regional.Table("What changed in schools", "", []*screensv1.PageColumn{regional.Col("Country"), regional.Num("SSA improved"), regional.Num("Core packages complete"), regional.Num("Financial health improved"), regional.Num("Enrollment grew"), regional.Num("Champion schools")}, schools)
	a.GetTable().Footnote = "Each school is counted once, and only against schools that can be compared."
	b := regional.Table("People reached", "", []*screensv1.PageColumn{regional.Col("Country"), regional.Num("Teacher places"), regional.Num("Leader places"), regional.Num("Students who could benefit"), regional.Num("Stories approved")}, people)
	b.GetTable().Footnote = "Places are attendances, not different people. Students who could benefit is the enrollment of the schools visited or trained: it is not a count of students who took part."
	b.GetTable().HeaderLink = &screensv1.PageLink{Text: "Stories of change", Href: "/mscs"}
	return []*screensv1.PageBlock{a, b, v.interventions(t)}, nil
}

func first[A, B any](a A, _ B) A  { return a }
func second[A, B any](_ A, b B) B { return b }
