package regional

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
)

// A country's own profile: one tab for each question, and a way down from the
// country to a Program Lead, an officer and a school. It is for reading; what
// is asked goes to the Country Director.

// profileTabs are its tabs, each with the permission its figures need.
var profileTabs = []struct{ key, label, permission string }{{"overview", "Overview", orgstructure.Countries}, {"priorities", "Priorities", orgstructure.Priorities}, {"work", "Planning and Execution", orgstructure.WorkPlan},
	{"schools", "Schools and SSA", orgstructure.Countries}, {"people", "People", orgstructure.HumanResources}, {"projects", "Projects", orgstructure.Programs}, {"partners", "Partners", orgstructure.Programs},
	{"finance", "Finance", orgstructure.Budget}, {"impact", "Impact", orgstructure.Countries}, {"followups", "Follow-ups", orgstructure.DirectReports}}

func (v *view) countryPage(code string, rest []string) (*screensv1.GetPageResponse, error) {
	i := slices.IndexFunc(v.allowed, func(c orgstructure.Country) bool { return c.Code == code })
	if i < 0 {
		return nil, pagegate.ErrNotAvailable
	}
	c := v.allowed[i]
	v.countries, v.country = []orgstructure.Country{c}, ""
	base := Root + "/countries/" + strings.ToLower(c.Code)
	if v.s.elsewhere(c) {
		if len(rest) > 0 {
			return nil, pagegate.ErrNotAvailable
		}
		return v.answer(&screensv1.PageHeader{Eyebrow: v.region.Name, Title: c.Name, Description: c.Name + ownWords, BackLabel: "Countries", BackHref: v.at(Root + "/countries")}, nil), nil
	}
	switch q := v.query; {
	case len(rest) > 0:
		return nil, pagegate.ErrNotAvailable
	case q.Get("lead") != "":
		return v.leadPage(c, base, q.Get("lead"))
	case q.Get("officer") != "":
		return v.officerPage(c, base, q.Get("officer"))
	case q.Get("school") != "":
		return v.schoolPage(c, base, q.Get("school"))
	}
	tab := "overview"
	links := &screensv1.PageLinkTabs{Label: c.Name, Scrolls: true}
	for _, t := range profileTabs {
		if !v.may(t.permission) {
			continue
		}
		if v.query.Get("tab") == t.key {
			tab = t.key
		}
		links.Tabs = append(links.Tabs, &screensv1.PageLinkTab{Label: t.label, Href: v.at(base, "tab", t.key)})
	}
	n := 0
	for _, t := range profileTabs {
		if v.may(t.permission) {
			links.Tabs[n].Active = t.key == tab
			n++
		}
	}
	var blocks []*screensv1.PageBlock
	var err error
	switch tab {
	case "priorities":
		blocks, err = v.one(v.countryPriorities(c))
	case "work":
		blocks, err = v.countryWork(c, base)
	case "schools":
		blocks, err = v.countrySchools(c, base)
	case "people":
		blocks, err = v.countryPeople(c, base)
	case "projects":
		blocks, err = v.one(v.countryProjects(c))
	case "partners":
		blocks, err = v.one(v.countryPartners(c))
	case "finance":
		blocks, err = v.countryFinance()
	case "impact":
		blocks, err = v.impactBlocks()
	case "followups":
		blocks, err = v.countryFollowUps(c)
	default:
		blocks, err = v.countryOverview(c, base)
	}
	if err != nil {
		return nil, err
	}
	h := &screensv1.PageHeader{Eyebrow: v.region.Name, Title: c.Name, Description: "Country Director: " + v.directorOf(c), BackLabel: "Countries", BackHref: v.at(Root + "/countries")}
	if v.may(orgstructure.Recommend) {
		h.Actions = append(h.Actions, desk.Button("Add recommendation", Root+"/recommendations/new?country="+c.Code, true))
	}
	if a := v.holder(orgstructure.CD, c); a.UserID != "" && v.may(orgstructure.TasksAssign) {
		h.Actions = append(h.Actions, desk.Button("Follow up", v.raise(Issue{Country: c, Owner: a}, "follow"), true), desk.Button("Request explanation", v.raise(Issue{Country: c, Owner: a}, "explain"), false),
			desk.Button("Assign task", Root+"/tasks/assign?person="+a.UserID+"&region="+v.region.ID, false))
	}
	return v.answer(h, append([]*screensv1.PageBlock{{Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: links}}, v.filters(false)}, blocks...)...), nil
}

func (v *view) one(b *screensv1.PageBlock, err error) ([]*screensv1.PageBlock, error) {
	return []*screensv1.PageBlock{b}, err
}

func (v *view) countryOverview(c orgstructure.Country, base string) ([]*screensv1.PageBlock, error) {
	pulses, err := v.s.pulses(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	purse, err := v.s.money(v.ctx, v.ids(), v.fy)
	if err != nil {
		return nil, err
	}
	result, err := v.s.regionResult(v.ctx, v.Structure, v.region.ID, v.fy, v.today)
	if err != nil {
		return nil, err
	}
	w, m := pulses[c.ID], purse[c.ID]
	cd, _ := directorResult(result, c)
	text, _, why := state(w, cd.Against())
	due := percent(cd.Expected) + " was due by today"
	if cd.Pct == nil {
		due = orNone(cd.Why)
	}
	blocks := []*screensv1.PageBlock{strip("", metric("Status", text, strings.Join(why, ", "), ""), metric("Schools supported", of(w.Supported, w.Schools), percent(share(w.Supported, w.Schools))+" visited or trained", v.at(base, "tab", "schools")),
		metric("Priorities achieved", percent(cd.Pct), due, v.at(base, "tab", "priorities")), metric("Implementation progress", percent(w.progress()), percent(w.expected())+" was due by today", v.at(base, "tab", "work")),
		metric("SSA change", signed(w.change()), plural(w.Compared, "school compared", "schools compared"), v.at(base, "tab", "impact")), metric("Budget used", percent(m.use()), "Of what was approved", v.at(base, "tab", "finance")))}
	if v.may(orgstructure.DirectReports) {
		list, err := v.issues()
		if err != nil {
			return nil, err
		}
		here := []Issue{}
		for _, x := range list {
			if x.Country.ID == c.ID {
				here = append(here, x)
			}
		}
		blocks = append(blocks, v.issueTable("What needs attention here", "The figures show no problem here today.", here))
	}
	chart, err := v.monthChart()
	if err != nil {
		return nil, err
	}
	return append(blocks, chart), nil
}

// Hand is one member of a country's field staff and how their work goes.
type Hand struct {
	Staff, Name, Role, Lead, LeadName                     string
	Schools, Supported, Planned, Due, DueDone, Late, Team int
}

// hands are a country's Program Leads and officers. Older work names its
// person by account and not by staff record, so both are read. A school counts for who
// holds it, and work for who is responsible for it.
func (s *Service) hands(ctx context.Context, countries []string, fy string, today time.Time) ([]Hand, error) {
	return cached(ctx, s, "hands/"+fy+"/"+strings.Join(countries, ","), func(ctx context.Context) ([]Hand, error) {
		rows, err := s.db.Query(ctx, `WITH `+work+`,
 done AS (SELECT DISTINCT school_id FROM work WHERE school_id IS NOT NULL AND status = ANY($3::text[]) AND activity_type = ANY($6::text[])),
 held AS (SELECT s.account_owner_id AS staff, count(*) AS schools, count(d.school_id) AS supported FROM placed p JOIN school s ON s.id = p.id LEFT JOIN done d ON d.school_id = p.id WHERE NOT p.closed GROUP BY 1),
 acts AS (SELECT COALESCE(byid.id, byuser.id) AS staff, count(*) AS planned, count(*) FILTER (WHERE planned_date <= $5::date) AS due, count(*) FILTER (WHERE planned_date <= $5::date AND status = ANY($3::text[])) AS due_done, count(*) FILTER (WHERE planned_date < $5::date AND status = ANY($7::text[])) AS late
   FROM work LEFT JOIN staff_profile byid ON byid.id = responsible_staff_id LEFT JOIN staff_profile byuser ON byuser.user_id = responsible_staff_id AND byuser.deleted_at IS NULL WHERE status <> ALL($4::text[]) GROUP BY 1),
 boss AS (SELECT DISTINCT ON (a.supervisee_id) a.supervisee_id, a.supervisor_id, bu.name FROM staff_supervisor_assignment a JOIN staff_profile bp ON bp.id = a.supervisor_id JOIN "user" bu ON bu.id = bp.user_id AND bu.active_role = 'Program Lead' ORDER BY a.supervisee_id, a.created_at DESC, a.id)
 SELECT sp.id, u.name, u.active_role, COALESCE(b.supervisor_id, ''), COALESCE(b.name, ''), COALESCE(h.schools, 0)::int, COALESCE(h.supported, 0)::int, COALESCE(a.planned, 0)::int, COALESCE(a.due, 0)::int, COALESCE(a.due_done, 0)::int, COALESCE(a.late, 0)::int,
  (SELECT count(*) FROM boss x WHERE x.supervisor_id = sp.id)::int
 FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id AND u.is_active AND u.deleted_at IS NULL AND u.active_role IN ('Program Lead', 'CCEO') JOIN country_registry.country_alias al ON al.alias = sp.country AND al.country_id::text = ANY($1::text[])
 LEFT JOIN held h ON h.staff = sp.id LEFT JOIN acts a ON a.staff = sp.id LEFT JOIN boss b ON b.supervisee_id = sp.id AND u.active_role = 'CCEO' WHERE sp.deleted_at IS NULL ORDER BY u.name, sp.id`,
			countries, fy, rules.Delivered, rules.NotInPlan, today, append(slices.Clone(rules.Visits), rules.Training...), rules.NotStarted)
		if err != nil {
			return nil, fmt.Errorf("regional: reading the field staff: %w", err)
		}
		return pgx.CollectRows(rows, pgx.RowToStructByPos[Hand])
	})
}

const leadRole = "Program Lead"

func handRow(x Hand, href string, second string) *screensv1.PageRow {
	done := share(x.DueDone, x.Due)
	late := cell(count(x.Late))
	if x.Late > 0 {
		late.Tone = "danger"
	}
	return row(link(x.Name, href), cell(second), cell(count(x.Schools)), cell(percent(share(x.Supported, x.Schools))), cell(count(x.Planned)), &screensv1.PageCell{Text: percent(done), Tone: tone(done)}, late)
}

func handColumns(second *screensv1.PageColumn) []*screensv1.PageColumn {
	return []*screensv1.PageColumn{col("Name"), second, num("Schools held"), num("Schools supported"), num("Activities planned"), num("Done of what was due"), num("Overdue")}
}

// handTables are the Program Leads, each with their team's work added, and
// the officers nobody leads.
func (v *view) handTables(c orgstructure.Country, base string) ([]*screensv1.PageBlock, error) {
	list, err := v.s.hands(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	leads, loose := []*screensv1.PageRow{}, []*screensv1.PageRow{}
	for _, x := range list {
		if x.Role != leadRole {
			if x.Lead == "" {
				loose = append(loose, handRow(x, v.at(base, "officer", x.Staff), "No Program Lead"))
			}
			continue
		}
		for _, y := range list {
			if y.Lead == x.Staff {
				x.Schools, x.Supported, x.Planned, x.Due, x.DueDone, x.Late = x.Schools+y.Schools, x.Supported+y.Supported, x.Planned+y.Planned, x.Due+y.Due, x.DueDone+y.DueDone, x.Late+y.Late
			}
		}
		leads = append(leads, handRow(x, v.at(base, "lead", x.Staff), count(x.Team)))
	}
	b := table("Program Leads and their teams", "No Program Lead here.", handColumns(num("Officers")), leads)
	b.GetTable().Footnote = "Their own work and their officers' together. Open one to see each officer."
	out := []*screensv1.PageBlock{b}
	if len(loose) > 0 {
		out = append(out, paged("Officers without a Program Lead", "", handColumns(col("Led by")), loose, v.query, "loose_page"))
	}
	return out, nil
}

func (v *view) countryWork(c orgstructure.Country, base string) ([]*screensv1.PageBlock, error) {
	pulses, err := v.s.pulses(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	list, err := v.s.programme(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	chart, err := v.monthChart()
	if err != nil {
		return nil, err
	}
	hands, err := v.handTables(c, base)
	if err != nil {
		return nil, err
	}
	w, p := pulses[c.ID], list[c.ID]
	return append([]*screensv1.PageBlock{strip("", metric("Schools on the plan", of(w.Covered, w.Schools), percent(w.coverage()), ""), metric("Work done", of(w.Done, w.Planned), percent(w.progress())+" of the year's plan", ""),
		metric("Done of what was due", percent(w.execution()), of(w.DueDone, w.Due), ""), metric("Overdue", count(p.Overdue), "Planned day passed, not started", ""), metric("Verified", of(w.Verified, w.Done), "By Impact Assessment", "")), chart}, hands...), nil
}

// SchoolLine is one school in a list: its scores and what support it had.
type SchoolLine struct {
	ID, Code, Name, Kind, Cluster, Holder string
	Before, Now                           *float64
	Visits, Trainings, Next               int
}

// schoolLines are schools of a country, those that fell most first, then the
// lowest. holder narrows them to one officer's.
func (v *view) schoolLines(holder string) ([]SchoolLine, error) {
	return cached(v.ctx, v.s, "schools/"+v.fy+"/"+strings.Join(v.ids(), ",")+"/"+holder, func(ctx context.Context) ([]SchoolLine, error) {
		rows, err := v.s.db.Query(ctx, `WITH `+work+`,
 mine AS MATERIALIZED (SELECT p.id, p.school_type FROM placed p JOIN school s ON s.id = p.id WHERE NOT p.closed AND ($7 = '' OR s.account_owner_id = $7)),
 score AS (SELECT DISTINCT ON (r.school_id, r.fy) r.school_id, r.fy, r.average_score FROM ssa_record r JOIN mine m ON m.id = r.school_id WHERE r.fy = ANY(ARRAY[$2::text, $3::text]) AND r.deleted_at IS NULL AND r.verification_status = 'confirmed' ORDER BY r.school_id, r.fy, r.date_of_ssa DESC, r.id),
 acts AS (SELECT school_id, count(*) FILTER (WHERE status = ANY($4::text[]) AND activity_type = ANY($5::text[])) AS visits, count(*) FILTER (WHERE status = ANY($4::text[]) AND activity_type = ANY($6::text[])) AS trainings, count(*) FILTER (WHERE status <> ALL($4::text[] || $8::text[])) AS next FROM work WHERE school_id IS NOT NULL GROUP BY 1)
 SELECT m.id, s.school_id, s.name, COALESCE(m.school_type, ''), COALESCE(cl.name, ''), COALESCE(u.name, ''), b.average_score::float8, n.average_score::float8, COALESCE(a.visits, 0)::int, COALESCE(a.trainings, 0)::int, COALESCE(a.next, 0)::int
 FROM mine m JOIN school s ON s.id = m.id LEFT JOIN cluster cl ON cl.id = s.cluster_id LEFT JOIN staff_profile h ON h.id = s.account_owner_id LEFT JOIN "user" u ON u.id = h.user_id
 LEFT JOIN score b ON b.school_id = m.id AND b.fy = $3 LEFT JOIN score n ON n.school_id = m.id AND n.fy = $2 LEFT JOIN acts a ON a.school_id = m.id
 ORDER BY (n.average_score - b.average_score) NULLS LAST, COALESCE(n.average_score, b.average_score) NULLS LAST, s.name, m.id`,
			v.ids(), v.fy, yearBefore(v.fy), rules.Delivered, rules.Visits, rules.Training, holder, rules.NotInPlan)
		if err != nil {
			return nil, fmt.Errorf("regional: reading the schools: %w", err)
		}
		return pgx.CollectRows(rows, pgx.RowToStructByPos[SchoolLine])
	})
}

func (v *view) schoolTable(title, base string, list []SchoolLine) *screensv1.PageBlock {
	b := pagedBy(title, "No open school here.", []*screensv1.PageColumn{col("School"), col("Kind"), col("Cluster"), num("SSA FY" + yearBefore(v.fy)), num("SSA FY" + v.fy), num("Change"), num("Visits"), num("Trainings"), num("Still planned")}, len(list), func(i int) *screensv1.PageRow {
		x := list[i]
		var move *float64
		if x.Before != nil && x.Now != nil {
			move = ptr(*x.Now - *x.Before)
		}
		return row(link(x.Name, v.at(base, "school", x.Code)), cell(desk.Upper1(orNone(x.Kind))), cell(orNone(x.Cluster)), cell(decimal2(x.Before)), cell(decimal2(x.Now)), changed(move), cell(count(x.Visits)), cell(count(x.Trainings)), cell(count(x.Next)))
	}, v.query, "schools_page")
	b.GetTable().Footnote = "Those that fell most come first, then the lowest scores. Support is this year's."
	return b
}

func (v *view) countrySchools(c orgstructure.Country, base string) ([]*screensv1.PageBlock, error) {
	list, err := v.s.programme(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	areas, err := v.ssaByIntervention()
	if err != nil {
		return nil, err
	}
	schools, err := v.schoolLines("")
	if err != nil {
		return nil, err
	}
	clusters := map[string]*[5]int{}
	names := []string{}
	for _, x := range schools {
		if x.Cluster == "" {
			continue
		}
		k := clusters[x.Cluster]
		if k == nil {
			k = &[5]int{}
			clusters[x.Cluster] = k
			names = append(names, x.Cluster)
		}
		k[0]++
		if x.Visits+x.Trainings > 0 {
			k[1]++
		}
		if x.Before != nil && x.Now != nil {
			k[2]++
			if *x.Now > *x.Before {
				k[3]++
			}
		}
	}
	slices.Sort(names)
	rows := []*screensv1.PageRow{}
	for _, n := range names {
		k := clusters[n]
		rows = append(rows, row(cell(n), cell(count(k[0])), cell(percent(share(k[1], k[0]))), cell(count(k[2])), cell(percent(share(k[3], k[2])))))
	}
	p := list[c.ID]
	return []*screensv1.PageBlock{strip("", metric("Schools", count(p.Schools), fmt.Sprintf("%s core, %s client, %s champion", count(p.Core), count(p.Client), count(p.Champion)), ""), metric("SSA coverage", percent(share(p.Assessed, p.Schools)), "Average "+decimal(p.SSA)+". "+plural(p.Schools-p.Assessed, "school has", "schools have")+" no confirmed SSA this year", ""),
		metric("Schools under 5", count(p.LowSSA), "Average of the latest SSA", ""), metric("Visited", percent(share(p.Visited, p.Schools)), of(p.Visited, p.Schools), ""), metric("Trained", percent(share(p.Trained, p.Schools)), of(p.Trained, p.Schools), "")),
		v.schoolTable("Schools", base, schools), areas, paged("Clusters", "No cluster here.", []*screensv1.PageColumn{col("Cluster"), num("Schools"), num("Schools supported"), num("Schools compared"), num("Improving")}, rows, v.query, "clusters_page")}, nil
}

func (v *view) countryPeople(c orgstructure.Country, base string) ([]*screensv1.PageBlock, error) {
	list, err := v.s.people(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	hands, err := v.handTables(c, base)
	if err != nil {
		return nil, err
	}
	p := list[c.ID]
	return append([]*screensv1.PageBlock{strip("", metric("Staff", count(p.Staff), plural(p.OnLeave, "on leave today", "on leave today"), ""), metric("Vacancies", count(p.Vacancies), "Open or being approved", ""), metric("Heavy workload", count(p.Overloaded), "10 or more overdue activities", ""),
		metric("Agreements started", percent(share(p.Reviews, p.Staff)), of(p.Reviews, p.Staff), ""), metric("Conversations held", percent(share(p.ReviewsClosed, p.Staff)), of(p.ReviewsClosed, p.Staff), ""), metric("Joining and leaving", count(p.Onboarding)+" and "+count(p.Leaving), "", ""))}, hands...), nil
}

func (v *view) countryProjects(c orgstructure.Country) (*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, `WITH `+work+` SELECT p.id, p.name, COALESCE(p.status, ''), count(DISTINCT w.school_id)::int, count(*)::int, count(*) FILTER (WHERE w.planned_date <= $5::date)::int, count(*) FILTER (WHERE w.planned_date <= $5::date AND w.status = ANY($3::text[]))::int
 FROM work w JOIN project p ON p.id = w.project_id AND p.deleted_at IS NULL WHERE w.status <> ALL($4::text[]) AND w.country = ANY($1::text[]) GROUP BY p.id, p.name, p.status ORDER BY p.name, p.id`, v.ids(), v.fy, rules.Delivered, rules.NotInPlan, v.today)
	if err != nil {
		return nil, fmt.Errorf("regional: reading a country's projects: %w", err)
	}
	var id, name, status string
	var schools, planned, due, done int
	out := []*screensv1.PageRow{}
	if _, err := pgx.ForEachRow(rows, []any{&id, &name, &status, &schools, &planned, &due, &done}, func() error {
		out = append(out, row(cell(name), cell(desk.Upper1(orNone(strings.ReplaceAll(status, "_", " ")))), cell(count(schools)), cell(count(planned)), &screensv1.PageCell{Text: percent(share(done, due)), Tone: tone(share(done, due))}))
		return nil
	}); err != nil {
		return nil, fmt.Errorf("regional: reading a country's projects: %w", err)
	}
	return paged("Special projects with work this year", "No special project has work in "+c.Name+" this year.", []*screensv1.PageColumn{col("Project"), col("State"), num("Schools"), num("Activities planned"), num("Done of what was due")}, out, v.query, "projects_page"), nil
}

func (v *view) countryPartners(c orgstructure.Country) (*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, `WITH `+work+`, given AS (SELECT w.*, a.assigned_partner_id AS partner FROM work w JOIN activity a ON a.id = w.id WHERE a.delivery_type = 'partner' AND w.status <> ALL($4::text[]) AND w.country = ANY($1::text[]))
 SELECT COALESCE(p.id, ''), COALESCE(p.name, 'No partner named'), count(DISTINCT g.school_id)::int, count(*)::int, count(*) FILTER (WHERE g.planned_date <= $5::date)::int, count(*) FILTER (WHERE g.planned_date <= $5::date AND g.status = ANY($3::text[]))::int, count(*) FILTER (WHERE g.status = ANY($6::text[]))::int
 FROM given g LEFT JOIN partner p ON p.id = g.partner GROUP BY 1, 2 ORDER BY 2, 1`, v.ids(), v.fy, rules.Delivered, rules.NotInPlan, v.today, rules.Verified)
	if err != nil {
		return nil, fmt.Errorf("regional: reading a country's partners: %w", err)
	}
	var id, name string
	var schools, planned, due, done, checked int
	out := []*screensv1.PageRow{}
	if _, err := pgx.ForEachRow(rows, []any{&id, &name, &schools, &planned, &due, &done, &checked}, func() error {
		first := cell(name)
		if id != "" {
			first = link(name, "/partners/"+id)
		}
		out = append(out, row(first, cell(count(schools)), cell(count(planned)), cell(of(done, due)), &screensv1.PageCell{Text: percent(share(done, due)), Tone: tone(share(done, due))}, cell(count(checked))))
		return nil
	}); err != nil {
		return nil, fmt.Errorf("regional: reading a country's partners: %w", err)
	}
	return paged("Partners at work this year", "No partner was given work in "+c.Name+" this year.", []*screensv1.PageColumn{col("Partner"), num("Schools"), num("Activities given"), num("Delivered of what was due"), num("Share"), num("Verified")}, out, v.query, "partners_page"), nil
}

// countryFinance is the Finance page for the country alone, without its
// filters.
func (v *view) countryFinance() ([]*screensv1.PageBlock, error) {
	page, err := v.budget(nil)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(page.Blocks, func(b *screensv1.PageBlock) bool { return b.GetFilters() != nil }), nil
}

func (v *view) countryFollowUps(c orgstructure.Country) ([]*screensv1.PageBlock, error) {
	cd := v.holder(orgstructure.CD, c)
	list, err := v.readTasks(`t.region_id = $1::uuid AND x.fy = $2 AND (EXISTS (SELECT 1 FROM org_structure.task_country tc WHERE tc.task_id = x.id AND tc.country_id::text = $3) OR x.assignee_id = $4 AND NOT EXISTS (SELECT 1 FROM org_structure.task_country tc WHERE tc.task_id = x.id))
 ORDER BY x.status IN ('verified', 'cancelled'), x.due_date, x.created_at, x.id`, v.region.ID, v.fy, c.ID, cd.UserID)
	if err != nil {
		return nil, err
	}
	gaps, err := v.gapsOf(list)
	if err != nil {
		return nil, err
	}
	b := v.taskTable("What was asked of "+c.Name, "Nothing was asked this year.", list, true, gaps)
	b.GetTable().Footnote = "Everything goes to the Country Director, who answers for the country's staff."
	return []*screensv1.PageBlock{b}, nil
}

func (v *view) handOf(staff, role string) (Hand, []Hand, error) {
	list, err := v.s.hands(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return Hand{}, nil, err
	}
	for _, x := range list {
		if x.Staff == staff && x.Role == role {
			return x, list, nil
		}
	}
	return Hand{}, nil, pagegate.ErrNotAvailable
}

func (v *view) leadPage(c orgstructure.Country, base, staff string) (*screensv1.GetPageResponse, error) {
	lead, list, err := v.handOf(staff, leadRole)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	t := lead
	for _, x := range list {
		if x.Lead == staff {
			rows = append(rows, handRow(x, v.at(base, "officer", x.Staff), "Officer"))
			t.Schools, t.Supported, t.Planned, t.Due, t.DueDone, t.Late = t.Schools+x.Schools, t.Supported+x.Supported, t.Planned+x.Planned, t.Due+x.Due, t.DueDone+x.DueDone, t.Late+x.Late
		}
	}
	h := &screensv1.PageHeader{Eyebrow: c.Name, Title: lead.Name, Description: "Program Lead. Reports to " + v.directorOf(c) + ", who answers for this team.", BackLabel: c.Name, BackHref: v.at(base, "tab", "work")}
	return v.answer(h, strip("The team together", metric("Officers", count(lead.Team), "", ""), metric("Schools supported", of(t.Supported, t.Schools), percent(share(t.Supported, t.Schools)), ""), metric("Done of what was due", percent(share(t.DueDone, t.Due)), of(t.DueDone, t.Due), ""), metric("Overdue", count(t.Late), "", "")),
		paged("Officers", "No officer reports to this Program Lead.", handColumns(col("Role")), rows, v.query, "officers_page")), nil
}

func (v *view) officerPage(c orgstructure.Country, base, staff string) (*screensv1.GetPageResponse, error) {
	x, _, err := v.handOf(staff, "CCEO")
	if err != nil {
		return nil, err
	}
	schools, err := v.schoolLines(staff)
	if err != nil {
		return nil, err
	}
	h := &screensv1.PageHeader{Eyebrow: c.Name, Title: x.Name, Description: "Officer, led by " + orNone(x.LeadName), BackLabel: c.Name, BackHref: v.at(base, "tab", "work")}
	if x.Lead != "" {
		h.BackLabel, h.BackHref = x.LeadName, v.at(base, "lead", x.Lead)
	}
	return v.answer(h, strip("", metric("Schools supported", of(x.Supported, x.Schools), percent(share(x.Supported, x.Schools)), ""), metric("Activities planned", count(x.Planned), "This year", ""), metric("Done of what was due", percent(share(x.DueDone, x.Due)), of(x.DueDone, x.Due), ""),
		metric("Overdue", count(x.Late), "", "")), v.schoolTable("Schools held", base, schools)), nil
}

// schoolPage is one school's outcomes, for reading.
func (v *view) schoolPage(c orgstructure.Country, base, code string) (*screensv1.GetPageResponse, error) {
	list, err := v.schoolLines("")
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(list, func(x SchoolLine) bool { return x.Code == code })
	if i < 0 {
		return nil, pagegate.ErrNotAvailable
	}
	x := list[i]
	rows, err := v.s.db.Query(v.ctx, `WITH r AS (SELECT DISTINCT ON (fy) id, fy, average_score, date_of_ssa FROM ssa_record WHERE school_id = $1 AND deleted_at IS NULL AND verification_status = 'confirmed' AND fy <= $2 ORDER BY fy DESC, date_of_ssa DESC, id LIMIT 3)
 SELECT x.intervention, r.fy, x.score::float8 FROM r JOIN ssa_score x ON x.ssa_record_id = r.id WHERE x.score IS NOT NULL ORDER BY 1, 2`, x.ID, v.fy)
	if err != nil {
		return nil, fmt.Errorf("regional: reading a school's scores: %w", err)
	}
	scores, years, areas := map[string]map[string]float64{}, []string{}, []string{}
	var area, year string
	var score float64
	if _, err := pgx.ForEachRow(rows, []any{&area, &year, &score}, func() error {
		if scores[area] == nil {
			scores[area] = map[string]float64{}
			areas = append(areas, area)
		}
		if !slices.Contains(years, year) {
			years = append(years, year)
		}
		scores[area][year] = score
		return nil
	}); err != nil {
		return nil, fmt.Errorf("regional: reading a school's scores: %w", err)
	}
	slices.Sort(years)
	columns := []*screensv1.PageColumn{col("Area")}
	for _, y := range years {
		columns = append(columns, num("FY"+y))
	}
	columns = append(columns, num("Change"))
	table1 := []*screensv1.PageRow{}
	for _, a := range areas {
		r := row(cell(areaName(a)))
		for _, y := range years {
			if n, ok := scores[a][y]; ok {
				r.Cells = append(r.Cells, cell(decimal2(&n)))
			} else {
				r.Cells = append(r.Cells, cell(none))
			}
		}
		var move *float64
		if len(years) > 1 {
			was, a1 := scores[a][years[len(years)-2]]
			is, a2 := scores[a][years[len(years)-1]]
			if a1 && a2 {
				move = ptr(is - was)
			}
		}
		table1 = append(table1, func() *screensv1.PageRow { r.Cells = append(r.Cells, changed(move)); return r }())
	}
	acts, err := v.s.db.Query(v.ctx, `SELECT COALESCE(i.display_name, a.activity_type), a.planned_date, a.status, COALESCE(u.name, p.name, '') FROM activity a LEFT JOIN activity_catalogue_item i ON i.id = a.catalogue_item_id LEFT JOIN staff_profile sp ON sp.id = a.responsible_staff_id LEFT JOIN "user" u ON u.id = COALESCE(sp.user_id, a.responsible_staff_id) LEFT JOIN partner p ON p.id = a.assigned_partner_id
 WHERE a.school_id = $1 AND a.fy = $2 AND a.deleted_at IS NULL AND a.status <> ALL($3::text[]) ORDER BY a.planned_date DESC NULLS LAST, a.id LIMIT 100`, x.ID, v.fy, rules.NotInPlan)
	if err != nil {
		return nil, fmt.Errorf("regional: reading a school's support: %w", err)
	}
	var what, status, who string
	var on *time.Time
	support := []*screensv1.PageRow{}
	if _, err := pgx.ForEachRow(acts, []any{&what, &on, &status, &who}, func() error {
		word, tint := "Planned", "neutral"
		switch {
		case slices.Contains(rules.Delivered, status):
			word, tint = "Done", "success"
		case on != nil && on.Before(v.today):
			word, tint = "Overdue", "danger"
		}
		support = append(support, row(cell(desk.Upper1(strings.ReplaceAll(what, "_", " "))), cell(when(on)), cell(orNone(who)), badge(word, tint)))
		return nil
	}); err != nil {
		return nil, fmt.Errorf("regional: reading a school's support: %w", err)
	}
	h := &screensv1.PageHeader{Eyebrow: c.Name, Title: x.Name, Description: strings.Join(slices.DeleteFunc([]string{x.Code, desk.Upper1(x.Kind) + " school", x.Cluster}, func(s string) bool { return strings.TrimSpace(s) == "" || s == " school" }), ", "), BackLabel: "Schools", BackHref: v.at(base, "tab", "schools")}
	var move *float64
	if x.Before != nil && x.Now != nil {
		move = ptr(*x.Now - *x.Before)
	}
	return v.answer(h, strip("", metric("SSA FY"+v.fy, decimal2(x.Now), "Average of the latest confirmed SSA", ""), metric("Change in a year", signed(move), "", ""), metric("Visits", count(x.Visits), "Done this year", ""), metric("Trainings", count(x.Trainings), "Done this year", ""), metric("Held by", orNone(x.Holder), "", "")),
		table("SSA by area", "No confirmed SSA yet.", columns, table1), table("Support this year", "Nothing is planned here this year.", []*screensv1.PageColumn{col("Activity"), col("Planned day"), col("By"), col("State")}, support)), nil
}
