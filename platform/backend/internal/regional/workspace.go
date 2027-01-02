package regional

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/peopledirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

// workspace is a position holder's own page: their priorities, plan, tasks
// and what they put to the RVP, above their field's headline figures.
func (v *view) workspace([]string) (*screensv1.GetPageResponse, error) {
	a, held := v.Position(v.region.ID)
	if !held {
		return nil, pagegate.ErrNotAvailable
	}
	if manages(v.Access) {
		return &screensv1.GetPageResponse{Redirect: "/dashboard"}, nil
	}
	blocks, _, err := v.person(a)
	if err != nil {
		return nil, err
	}
	field, err := v.field(a.Position.Key, a.Countries)
	if err != nil {
		return nil, err
	}
	h := v.header("My Workspace", a.Position.Title+", "+a.Scope())
	if v.may(orgstructure.Recommend) {
		h.Actions = append(h.Actions, desk.Button("Add recommendation", v.at(Root+"/recommendations/new"), true))
	}
	links := &screensv1.PageLinks{Links: []*screensv1.PageLink{{Text: "My Performance", Href: "/my-performance"}, {Text: "My Professional Development", Href: "/my-professional-development"},
		{Text: "Leave", Href: "/personal-time-off/"}, {Text: "To-Do", Href: "/todos"}}}
	own := &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: "My records", Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Links{Links: links}}}}}}
	all := []*screensv1.PageBlock{v.filters(false)}
	if field != nil {
		all = append(all, field)
	}
	return v.answer(h, append(append(all, blocks...), own)...), nil
}

// field is a position's headline figures, each opening the page behind it.
func (v *view) field(position string, countries []orgstructure.Country) (*screensv1.PageBlock, error) {
	metrics, err := v.headlines(position, countries)
	if err != nil || len(metrics) == 0 {
		return nil, err
	}
	p, _ := orgstructure.PositionOf(position)
	return strip(p.Department, metrics...), nil
}

// headlines are one field of work's figures over some countries.
func (v *view) headlines(position string, countries []orgstructure.Country) ([]*screensv1.PageMetric, error) {
	f := facts{s: v.s, ctx: v.ctx, countries: countries, fy: v.fy, today: v.today}
	p, _ := orgstructure.PositionOf(position)
	page := v.at(p.Page)
	switch position {
	case orgstructure.HRD:
		list, err := v.s.people(v.ctx, orgstructure.IDs(countries), v.fy, v.today)
		if err != nil {
			return nil, err
		}
		var t People
		for _, c := range countries {
			x := list[c.ID]
			t.Staff, t.ReviewsClosed, t.LeaveWaiting, t.Vacancies = t.Staff+x.Staff, t.ReviewsClosed+x.ReviewsClosed, t.LeaveWaiting+x.LeaveWaiting, t.Vacancies+x.Vacancies
		}
		return []*screensv1.PageMetric{metric("Staff", count(t.Staff), "", page), metric("Conversations held", percent(share(t.ReviewsClosed, t.Staff)), of(t.ReviewsClosed, t.Staff)+" staff", page),
			metric("Leave waiting", count(t.LeaveWaiting), "", page), metric("Vacancies", count(t.Vacancies), "", page)}, nil
	case orgstructure.ACD, orgstructure.CD:
		if position == orgstructure.CD {
			page = v.at(Root + "/countries")
		}
		t, err := f.programme()
		if err != nil {
			return nil, err
		}
		purse, err := v.s.money(v.ctx, orgstructure.IDs(countries), v.fy)
		if err != nil {
			return nil, err
		}
		_, _, used := sums(purse, countries)
		return []*screensv1.PageMetric{metric("Countries", count(len(countries)), "", page), metric("Work delivered", percent(share(t.Delivered, t.Planned)), of(t.Delivered, t.Planned)+" activities", page),
			metric("Overdue activities", count(t.Overdue), "", page), metric("Budget used", percent(used), "", page)}, nil
	case orgstructure.RPL:
		t, err := f.programme()
		if err != nil {
			return nil, err
		}
		return []*screensv1.PageMetric{metric("SSA coverage", percent(share(t.Assessed, t.Schools)), "Average "+decimal(t.SSA), page), metric("Visit coverage", percent(share(t.Visited, t.Schools)), of(t.Visited, t.Schools)+" schools", page),
			metric("Training coverage", percent(share(t.Trained, t.Schools)), of(t.Trained, t.Schools)+" schools", page), metric("Teachers and leaders", big(t.Attended()), "Trained, online included", page)}, nil
	case orgstructure.BTO:
		t, err := f.lending()
		if err != nil {
			return nil, err
		}
		return []*screensv1.PageMetric{metric("Loans disbursed", count(t.LoansDisbursed), "This year", page), metric("Schools financed", count(t.SchoolsImpacted), "", page),
			metric("Installments on time", percent(share(t.InstallmentsOnTime, t.InstallmentsDue)), "", page), metric("Loan use verified", percent(share(t.VerificationDone, t.VerificationDue)), "", page)}, nil
	case orgstructure.RETL:
		m, err := v.s.EdTech(v.ctx, countries, v.fy, v.today)
		if err != nil {
			return nil, err
		}
		return m.Metrics(v.at), nil
	case orgstructure.OTC:
		l, err := f.learners()
		if err != nil {
			return nil, err
		}
		page = v.at(learningDashboard)
		return []*screensv1.PageMetric{metric("Teachers registered", count(l.Registered), "This year", page), metric("Teachers onboarded", count(l.Onboarded), "", page),
			metric("Teachers completed", count(l.Completed), "", page), metric("Orientations held", count(l.Orientations), "", page)}, nil
	}
	return nil, nil
}

// learningDashboard is teacher online learning's own page
// (internal/teacherlearning).
const learningDashboard = "/teacher-learning/dashboard"

// cards are the seven fields the RVP's dashboard shows, in the order the
// region lists them.
var cards = []struct{ Title, Position, Page, Permission string }{
	{"Human Resources", orgstructure.HRD, "/hr", orgstructure.HumanResources},
	{"Country Operations", orgstructure.ACD, "/countries", orgstructure.Countries},
	{"Program Implementation", orgstructure.RPL, "/programs", orgstructure.Programs},
	{"Business Transformation", orgstructure.BTO, "/business-transformation", orgstructure.Business},
	{"Country Leadership", orgstructure.CD, "/direct-reports", orgstructure.DirectReports},
	{"Education Technology", orgstructure.RETL, "/edtech", orgstructure.EdTech},
	{"Teacher Online Learning", orgstructure.OTC, "", orgstructure.OnlineTraining},
}

// Overview is the region at the top of the RVP's existing dashboard: the
// headline figures and one card for each field. ok is false for a reader who
// leads no region, whose dashboard stays as it was.
func (s *Service) Overview(ctx context.Context, p auth.Principal, query url.Values) (blocks []*screensv1.PageBlock, ok bool, err error) {
	v, err := s.open(ctx, p, page{permission: orgstructure.Overview}, "/dashboard", query)
	if errors.Is(err, pagegate.ErrNotAvailable) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	result, err := s.regionResult(ctx, v.Structure, v.region.ID, v.fy, v.today)
	if err != nil {
		return nil, false, err
	}
	goals, err := readGoals(ctx, s.db, v.region.ID, v.fy)
	if err != nil {
		return nil, false, err
	}
	tasks, err := v.loads()
	if err != nil {
		return nil, false, err
	}
	open, late := 0, 0
	for _, l := range tasks {
		open += l.Open
		late += l.Overdue
	}
	purse, err := s.money(ctx, v.ids(), v.fy)
	if err != nil {
		return nil, false, err
	}
	_, _, used := sums(purse, v.countries)
	top := strip(v.region.Name, metric("Countries", count(len(v.countries)), "", v.at(Root+"/countries")),
		metric("Direct reports", count(len(result.Results)), plural(len(v.vacancies()), "position vacant", "positions vacant"), v.at(Root+"/direct-reports")),
		metric("Regional priorities", count(len(goals)), "FY"+v.fy, v.at(Root+"/priorities")),
		metric("Overall performance", percent(result.Pct), fmt.Sprintf("From %d of %d direct reports", result.Counted, len(result.Results)), v.at(Root+"/performance")),
		metric("Pending follow-ups", count(open), plural(late, "overdue", "overdue"), v.at(Root+"/tasks", "state", "open")),
		metric("Budget used", percent(used), "Paid out of what was approved", v.at(Root+"/budget")))
	blocks = []*screensv1.PageBlock{v.filters(false), top, {Kind: &screensv1.PageBlock_Section{Section: "Oversight"}}}
	for _, c := range cards {
		if !v.may(c.Permission) {
			continue
		}
		metrics, err := v.headlines(c.Position, v.countries)
		if err != nil {
			return nil, false, err
		}
		if c.Position == orgstructure.CD {
			if metrics, err = v.leadership(result); err != nil {
				return nil, false, err
			}
		}
		href := v.at(Root + c.Page)
		if c.Position == orgstructure.CD {
			href = v.at(Root+c.Page, "department", "Country Leadership")
		}
		if c.Position == orgstructure.OTC {
			href = v.at(learningDashboard)
		}
		facts := &screensv1.PageFacts{}
		for _, m := range metrics {
			facts.Facts = append(facts.Facts, &screensv1.PageFact{Label: m.Label, Value: m.Value})
		}
		blocks = append(blocks, &screensv1.PageBlock{Group: "region-cards", Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: c.Title, Subtitle: v.holders(c.Position), Items: []*screensv1.PagePanelItem{
			{Kind: &screensv1.PagePanelItem_Fields{Fields: facts}},
			{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: []*screensv1.PageLink{{Text: "View details", Href: href}}}}}}}}})
	}
	return blocks, true, nil
}

// leadership is the Country Directors' own card.
func (v *view) leadership(result RegionResult) ([]*screensv1.PageMetric, error) {
	n := 0
	list := []Result{}
	for _, r := range result.Results {
		if r.Holder.Position.Key == orgstructure.CD {
			n++
			list = append(list, r)
		}
	}
	pct, counted := weighted(list, func(Result) float64 { return 1 })
	return []*screensv1.PageMetric{metric("Country Directors", count(n), "", ""), metric("Average performance", percent(pct), "", ""), metric("With a result", of(counted, n), "", "")}, nil
}

func (v *view) holders(position string) string {
	names := []string{}
	for _, a := range v.Structure.Reports(v.region.ID) {
		if a.Position.Key == position {
			names = append(names, a.Name)
		}
	}
	switch len(names) {
	case 0:
		return "Vacant"
	case 1, 2:
		return strings.Join(names, ", ")
	}
	return names[0] + " and " + count(len(names)-1) + " more"
}

// Reports.

// report is a download: the tables of a page, whole.
type report struct{ Key, Title, About, Page string }

var reportList = []report{
	{"countries", "Country performance", "Program, plan and budget by country", "countries"},
	{"direct-reports", "Direct reports", "Priorities, work plan, performance and tasks of each person", "direct-reports"},
	{"performance", "Regional performance", "Each direct report's result and weight", "performance"},
	{"priorities", "Regional priorities", "Targets, balances and progress", "priorities"},
	{"work-plan", "Regional work plan", "Planned and delivered work by quarter", "work-plan"},
	{"numbers", "Regional numbers", "Visits, trainings, SSA and people reached by month, quarter or year", "numbers"},
	{"programs", "Program oversight", "Schools, SSA, training, visits and impact", "programs"},
	{"hr", "HR indicators", "Counts by country, nobody named", "hr"},
	{"business-transformation", "Business Transformation", "Loans, lenders and repayment", "business-transformation"},
	{"edtech", "Education technology", "Devices, use, training and projects", "edtech"},
	{"online-training", "Online training", "Sessions, attendance and completion", "online-training"},
	{"budget", "Budgets", "Approved, paid out and accounted for", "budget"},
	{"tasks", "Tasks and follow-ups", "What was asked and where it stands", "tasks"},
}

// opens is whether the reader may open the page a report is made from.
func (v *view) opens(key string) bool {
	p := pages[key]
	return p.permission == "" || v.may(p.permission)
}

func (v *view) reports([]string) (*screensv1.GetPageResponse, error) {
	rows := []*screensv1.PageRow{}
	for _, r := range reportList {
		if !v.opens(r.Page) {
			continue
		}
		file := v.at(Root+"/reports/export", "report", r.Key, "fy", v.fy)
		line := row(link(r.Title, v.at(Root+"/"+r.Page)), cell(r.About), &screensv1.PageCell{Text: "Excel", Href: file})
		rows = append(rows, line)
	}
	if v.opens("business-transformation") && v.leads() {
		const quarterly = "/business-transformation/quarterly-report"
		rows = append(rows, row(link("Business Transformation, by quarter", quarterly), cell("The quarter's loans, repayment and school support, with the officer's summary"), &screensv1.PageCell{Text: "Excel", Href: quarterly + "/export"}))
	}
	b := table("Reports", "No report is open to you.", []*screensv1.PageColumn{col("Report"), col("What it holds"), col("Download")}, rows)
	b.GetTable().Footnote = "A download holds what the page shows for the year and country chosen here, with every row."
	return v.answer(v.header("Reports", "The region's figures to read or download."), v.filters(true), b), nil
}

// whole marks a query whose tables are not cut into pages. No address
// carries it: a control character is never in a page's own links.
const wholeTables = "\x00whole"

// Export is /regional/reports/export: the tables of a page as a workbook,
// built by the page itself, so a file never holds what the page would not
// show this reader.
func (s *Service) Export(ctx context.Context, p auth.Principal, query url.Values) (string, []byte, bool, error) {
	i := slices.IndexFunc(reportList, func(r report) bool { return r.Key == query.Get("report") })
	if i < 0 {
		return "", nil, true, pagegate.ErrNotAvailable
	}
	r := reportList[i]
	v, err := s.open(ctx, p, pages["reports"], Root+"/reports", query)
	if err != nil {
		return "", nil, true, err
	}
	if !v.opens(r.Page) {
		return "", nil, true, pagegate.ErrNotAvailable
	}
	q := url.Values{wholeTables: {"1"}}
	for _, k := range []string{"fy", "region", "country"} {
		if x := query.Get(k); x != "" {
			q.Set(k, x)
		}
	}
	page, _, err := s.Build(ctx, p, Root+"/"+r.Page, q)
	if err != nil {
		return "", nil, true, err
	}
	sheets, used := []workbook.Sheet{}, map[string]bool{}
	for _, b := range page.Blocks {
		if t := b.GetTable(); t != nil && len(t.Columns) > 0 {
			sheets = append(sheets, sheetOf(t, used))
		}
	}
	if len(sheets) == 0 {
		return "", nil, true, pagegate.ErrNotAvailable
	}
	var buf bytes.Buffer
	if err := workbook.WriteIn(ctx, &buf, sheets); err != nil {
		return "", nil, true, fmt.Errorf("regional: writing the workbook: %w", err)
	}
	return fmt.Sprintf("regional-%s-fy%s.xlsx", r.Key, v.fy), buf.Bytes(), true, nil
}

func sheetOf(t *screensv1.PageTable, used map[string]bool) workbook.Sheet {
	title := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`[]:*?/\`, r) {
			return ' '
		}
		return r
	}, t.Title)
	if len([]rune(title)) > 28 {
		title = strings.TrimSpace(string([]rune(title)[:28]))
	}
	name := title
	for n := 2; used[strings.ToLower(name)]; n++ {
		name = fmt.Sprintf("%s %d", title, n)
	}
	used[strings.ToLower(name)] = true
	s := workbook.Sheet{Title: name}
	columns := t.Columns
	if n := len(columns); n > 0 && columns[n-1].Label == actionsColumn {
		columns = columns[:n-1]
	}
	heads := []string{}
	for _, g := range t.Groups {
		for range g.Span {
			heads = append(heads, g.Label)
		}
	}
	for i, c := range columns {
		// A sheet has one line of headings, so it says "Trainings: Planned".
		if i < len(heads) && heads[i] != "" {
			s.Headers = append(s.Headers, heads[i]+": "+c.Label)
			continue
		}
		s.Headers = append(s.Headers, c.Label)
	}
	for _, r := range t.Rows {
		line := []workbook.Cell{}
		for i, c := range r.Cells[:min(len(r.Cells), len(columns))] {
			var n int64
			if columns[i].Numeric {
				if plain := strings.ReplaceAll(c.Text, ",", ""); plain != "" && strings.Trim(plain, "0123456789") == "" {
					if _, err := fmt.Sscan(plain, &n); err == nil {
						line = append(line, workbook.Int(n))
						continue
					}
				}
			}
			line = append(line, workbook.Text(c.Text))
		}
		s.Rows = append(s.Rows, line)
	}
	return s
}

// Organization structure.

func (v *view) structure(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) > 0 {
		return nil, pagegate.ErrNotAvailable
	}
	admin := v.may(orgstructure.StructureManage) || v.Admin && len(v.regions) == 0
	h := v.header("Organization Structure", "The region's positions, who holds them, who they report to and what they may see.")
	if admin {
		h.Actions = append(h.Actions, desk.Button("Add region", Root+"/structure/region", false))
		if v.region.ID != "" {
			at := "?region=" + v.region.ID
			h.Actions = append(h.Actions, desk.Button("Set countries", Root+"/structure/countries"+at, false), desk.Button("Lend authority", Root+"/structure/delegate"+at, false),
				desk.Button("Appoint", Root+"/structure/appoint"+at, true))
		}
	}
	if v.region.ID == "" {
		return &screensv1.GetPageResponse{Header: h, Blocks: []*screensv1.PageBlock{note("No region yet. Add one, set its countries, then appoint its Regional Vice President and their direct reports.")}}, nil
	}
	rvp := []orgstructure.Appointment{}
	for _, a := range v.Structure.Appointments {
		if a.RegionID == v.region.ID && a.Position.Key == orgstructure.RVP {
			rvp = append(rvp, a)
		}
	}
	positions := []*screensv1.PageRow{}
	acting, notWorking := 0, 0
	for _, a := range append(rvp, v.Structure.Reports(v.region.ID)...) {
		state := badge("Active", "success")
		switch {
		case !a.Working:
			state, notWorking = badge("Role missing", "danger"), notWorking+1
		case a.Kind != orgstructure.Substantive:
			state, acting = badge(desk.Upper1(a.Kind)+" until "+a.EndsOn.Format("2 Jan 2006"), "warning"), acting+1
		}
		r := row(&screensv1.PageCell{Text: a.Name, Strong: true}, cell(a.Position.Title), cell(a.Scope()), cell(orNone(v.nameOf(v.Structure.SupervisorOf(a)))), cell(a.StartsOn.Format("2 Jan 2006")), state)
		if a.Position.Key == orgstructure.RVP {
			r.Cells[3].Text = none
		}
		r.Details = []*screensv1.PageFact{{Label: "Department", Value: a.Department}, {Label: "Functional supervisor", Value: orNone(v.nameOf(a.FunctionalID))}}
		if admin && a.ID != "" {
			desk.Act(r, desk.Menu("Permissions", Root+"/structure/"+a.ID+"/permissions"), desk.Menu("End appointment", Root+"/structure/"+a.ID+"/end"))
		}
		if len(a.Elsewhere) > 0 {
			also := []string{}
			for _, id := range a.Elsewhere {
				if other, ok := v.Structure.Region(id); ok {
					also = append(also, other.Name)
				}
			}
			r.Details = append(r.Details, &screensv1.PageFact{Label: "Also reads", Value: strings.Join(also, ", ")})
		}
		if a.ID == "" {
			r.Details = append(r.Details, &screensv1.PageFact{Label: "Appointment", Value: "Holds the country by their Country Director account"})
		}
		positions = append(positions, r)
	}
	empty := v.vacancies()
	if _, ok := v.Structure.VicePresident(v.region.ID); !ok {
		p, _ := orgstructure.PositionOf(orgstructure.RVP)
		empty = append([]Vacancy{{Position: p, Scope: "Regional"}}, empty...)
	}
	vacant := []*screensv1.PageRow{}
	for _, x := range empty {
		r := row(&screensv1.PageCell{Text: x.Position.Title, Strong: true}, cell(x.Position.Department), cell(x.Scope))
		if admin {
			q := url.Values{"region": {v.region.ID}, "position": {x.Position.Key}}
			desk.Act(r, desk.Button("Appoint", Root+"/structure/appoint?"+q.Encode(), false))
		}
		vacant = append(vacant, r)
	}
	teams, err := v.teams()
	if err != nil {
		return nil, err
	}
	blocks := []*screensv1.PageBlock{}
	if len(v.regions) > 1 {
		blocks = append(blocks, v.filters(false))
	}
	names := []string{}
	for _, c := range v.region.Countries {
		names = append(names, c.Name)
	}
	countries := strings.Join(names, ", ")
	if countries == "" {
		countries = "Set the region's countries"
	}
	blocks = append(blocks, strip("", metric("Countries", count(len(names)), countries, ""), metric("Positions held", count(len(positions)), plural(acting, "acting or temporary", "acting or temporary"), ""),
		metric("Vacant", count(len(vacant)), "", ""), metric("Role missing", count(notWorking), "Appointed without the account role", "")),
		table("Regional hierarchy", "Nobody is appointed yet.", []*screensv1.PageColumn{col("Holder"), col("Position"), col("Scope"), col("Reports to"), col("Since"), col("State")}, positions),
		table("Vacant positions", "No vacancy.", []*screensv1.PageColumn{col("Position"), col("Department"), col("Scope")}, vacant), teams, v.lent(admin))
	if admin {
		blocks = append(blocks, v.grants())
	}
	history, err := v.history()
	if err != nil {
		return nil, err
	}
	return v.answer(h, append(blocks, history)...), nil
}

// teams are the countries' own people by role, from their existing accounts.
func (v *view) teams() (*screensv1.PageBlock, error) {
	// The region's own officers are in its hierarchy, not in a country's team.
	regional := []string{}
	for _, a := range v.Structure.Appointments {
		if a.RegionID == v.region.ID && a.Position.Key != orgstructure.CD {
			regional = append(regional, a.UserID)
		}
	}
	rows, err := v.s.db.Query(v.ctx, `SELECT c.name, COALESCE(u.active_role, ''), count(*) FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id AND u.is_active AND u.deleted_at IS NULL
 JOIN country_registry.country_alias al ON al.alias = sp.country JOIN country_registry.country c ON c.id = al.country_id WHERE sp.deleted_at IS NULL AND c.id::text = ANY($1) AND NOT sp.user_id = ANY($2)
 GROUP BY c.name, u.active_role ORDER BY c.name, 3 DESC, 2`, orgstructure.IDs(v.region.Countries), regional)
	if err != nil {
		return nil, fmt.Errorf("regional: reading the country teams: %w", err)
	}
	var in, role string
	var n int
	out := []*screensv1.PageRow{}
	if _, err := pgx.ForEachRow(rows, []any{&in, &role, &n}, func() error {
		out = append(out, row(cell(in), cell(peopledirectory.RoleLabel(role)), cell(count(n))))
		return nil
	}); err != nil {
		return nil, fmt.Errorf("regional: reading the country teams: %w", err)
	}
	return paged("Country teams", "No staff in these countries yet.", []*screensv1.PageColumn{col("Country"), col("Role"), num("Staff")}, out, v.query, "teams_page"), nil
}

func (v *view) lent(admin bool) *screensv1.PageBlock {
	rows := []*screensv1.PageRow{}
	for _, d := range v.Structure.Delegations {
		if d.RegionID != v.region.ID {
			continue
		}
		labels := []string{}
		for _, p := range orgstructure.Permissions {
			if slices.Contains(d.Permissions, p.Key) {
				labels = append(labels, p.Label)
			}
		}
		r := row(cell(v.nameOf(d.From)), cell(v.nameOf(d.To)), cell(strings.Join(labels, ", ")), cell(d.StartsOn.Format("2 Jan 2006")), cell(d.EndsOn.Format("2 Jan 2006")))
		if admin {
			desk.Act(r, desk.Button("End now", Root+"/structure/"+d.ID+"/revoke", false))
		}
		rows = append(rows, r)
	}
	return table("Authority lent for a while", "None in force.", []*screensv1.PageColumn{col("From"), col("To"), col("What"), col("Starts"), col("Ends")}, rows)
}

func (v *view) grants() *screensv1.PageBlock {
	rows := []*screensv1.PageRow{}
	for _, p := range orgstructure.Positions {
		labels := []string{}
		for _, x := range orgstructure.Permissions {
			if v.Structure.Grants(p.Key, x.Key) {
				labels = append(labels, x.Label)
			}
		}
		weight := cell(none)
		if p.Key != orgstructure.RVP {
			weight = cell(amount(v.Structure.Weight(v.region.ID, p.Key)))
		}
		r := row(&screensv1.PageCell{Text: p.Title, Strong: true}, cell(of(len(labels), len(orgstructure.Permissions))), weight)
		r.Details = []*screensv1.PageFact{{Label: "May", Value: strings.Join(labels, ", ")}}
		desk.Act(r, desk.Menu("Change permissions", Root+"/structure/"+p.Key+"/position"))
		if p.Key != orgstructure.RVP {
			desk.Act(r, desk.Menu("Change weight", Root+"/structure/"+p.Key+"/weight?region="+v.region.ID))
		}
		rows = append(rows, r)
	}
	return table("What each position may see and do", "", []*screensv1.PageColumn{col("Position"), num("Permissions"), num("Performance weight")}, rows)
}

// history keeps every appointment of the region, ended ones included.
func (v *view) history() (*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, `SELECT COALESCE(u.name, ''), a.position_key, a.kind, to_char(a.starts_on, 'FMDD Mon YYYY'), COALESCE(to_char(LEAST(a.ends_on, a.ended_at::date), 'FMDD Mon YYYY'), ''), COALESCE(b.name, ''), a.reason, a.end_reason
 FROM org_structure.appointment a LEFT JOIN "user" u ON u.id = a.user_id LEFT JOIN "user" b ON b.id = a.created_by WHERE a.region_id = $1::uuid ORDER BY a.starts_on DESC, a.created_at DESC, a.id`, v.region.ID)
	if err != nil {
		return nil, fmt.Errorf("regional: reading the appointments' history: %w", err)
	}
	var who, key, kind, from, to, by, why, end string
	out := []*screensv1.PageRow{}
	if _, err := pgx.ForEachRow(rows, []any{&who, &key, &kind, &from, &to, &by, &why, &end}, func() error {
		p, _ := orgstructure.PositionOf(key)
		out = append(out, row(cell(who), cell(p.Title), cell(desk.Upper1(kind)), cell(from), cell(orNone(to)), cell(by), cell(orNone(strings.TrimSpace(why+" "+end)))))
		return nil
	}); err != nil {
		return nil, fmt.Errorf("regional: reading the appointments' history: %w", err)
	}
	return paged("Reporting history", "No appointment yet.", []*screensv1.PageColumn{col("Person"), col("Position"), col("Kind"), col("From"), col("To"), col("Appointed by"), col("Reason")}, out, v.query, "history_page"), nil
}

// FileNamespace is where the region's files are kept.
const FileNamespace = "regional-files"

var filePath = regexp.MustCompile(`^/regional/tasks/([0-9a-zA-Z_-]{1,30})/files/([0-9a-f-]{36})/?$`)

// files reads kept files.
type files interface {
	Get(ctx context.Context, namespace, name string) ([]byte, error)
}

// Files is the route of the region's downloads: the reports' workbooks and a
// task's files.
func (s *Service) Files(store files) func(string) (func(context.Context, auth.Principal, url.Values) (string, []byte, bool, error), bool) {
	return func(target string) (func(context.Context, auth.Principal, url.Values) (string, []byte, bool, error), bool) {
		if strings.TrimSuffix(target, "/") == Root+"/reports/export" {
			return s.Export, true
		}
		m := filePath.FindStringSubmatch(target)
		if m == nil || store == nil {
			return nil, false
		}
		return func(ctx context.Context, p auth.Principal, _ url.Values) (string, []byte, bool, error) {
			name, stored, err := s.taskFile(ctx, p, m[1], m[2])
			if err != nil {
				return "", nil, true, err
			}
			body, err := store.Get(ctx, FileNamespace, stored)
			if err != nil {
				return "", nil, true, fmt.Errorf("regional: reading a task's file: %w", err)
			}
			return name, body, true, nil
		}, true
	}
}

// taskFile is one of a task's files: the reader must be between the two it
// concerns, or lead its region.
func (s *Service) taskFile(ctx context.Context, p auth.Principal, task, file string) (name, stored string, err error) {
	access, err := orgstructure.Resolve(ctx, s.db, p, s.today())
	if err != nil {
		return "", "", err
	}
	v := &view{Access: access, ctx: ctx, s: s, today: s.today(), fy: schooldirectory.OperationalFY(s.now())}
	list, err := v.readTasks("x.id = $1", task)
	if err != nil {
		return "", "", err
	}
	if len(list) == 0 || !v.concerns(list[0]) {
		return "", "", pagegate.ErrNotAvailable
	}
	err = s.db.QueryRow(ctx, `SELECT file_name, stored_name FROM org_structure.task_file WHERE id::text = $1 AND task_id = $2`, file, task).Scan(&name, &stored)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", pagegate.ErrNotAvailable
	}
	return name, stored, err
}
