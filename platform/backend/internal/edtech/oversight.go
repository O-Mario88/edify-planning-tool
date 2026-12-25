package edtech

import (
	"cmp"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

func (v *view) oversight([]string) (*screensv1.GetPageResponse, error) {
	h := v.header("EdTech Oversight", "What is confirmed about technology in the countries' schools, and what is missing.")
	filters := []*screensv1.PageFilter{}
	var blocks []*screensv1.PageBlock
	var err error
	switch v.tab {
	case "core":
		blocks, err = v.coreTab()
	case "schools":
		filters = append(filters, v.filter("step", "Step", "Every step", stepChoices()), v.filter("type", "Schools", "Core and client", schoolTypes))
		blocks, err = v.schoolsTab(filters[0].GetValue(), filters[1].GetValue())
	case "training":
		if len(v.leading()) > 0 || v.coordinates {
			h.Actions = append(h.Actions, desk.Button("Put content to review", Root+"/content/new", false))
		}
		blocks, err = v.trainingTab()
	case "quality":
		blocks, err = v.qualityTab()
	default:
		blocks, err = v.countriesTab()
	}
	if err != nil {
		return nil, err
	}
	h.Actions = append(h.Actions, v.download("oversight"))
	return answer(h, append([]*screensv1.PageBlock{v.filters(filters...)}, blocks...)...), nil
}

// download is the page as a workbook, with the filters it is read with.
func (v *view) download(page string) *screensv1.PageAction {
	more := []string{"tab", v.tab}
	for _, k := range []string{"step", "type", "look"} {
		if x := v.query.Get(k); x != "" {
			more = append(more, k, x)
		}
	}
	return &screensv1.PageAction{Key: "download", Label: "Download", Enabled: true, Download: true, Href: v.at(Root+"/"+page+"/export", more...)}
}

func stepChoices() desk.Choices {
	out := desk.Choices{}
	for i, n := range regional.StepNames {
		out = append(out, [2]string{strconv.Itoa(i + 1), n})
	}
	return out
}

func (v *view) journeys() ([]regional.Journey, error) {
	return v.s.region.Journeys(v.ctx, v.ids(), v.today)
}

func (v *view) countriesTab() ([]*screensv1.PageBlock, error) {
	rows := []*screensv1.PageRow{}
	for _, p := range v.countries {
		m, err := v.s.region.EdTech(v.ctx, []orgstructure.Country{p.Country}, v.fy, v.today)
		if err != nil {
			return nil, err
		}
		here := v.at(v.path, "tab", "schools", "country", p.Code)
		rows = append(rows, regional.RowOf(regional.Link(p.Name, here), regional.Cell(regional.Count(m.Open)), regional.Cell(regional.Count(m.Steps[regional.Assessed])), regional.Cell(regional.Count(m.Steps[regional.Equipped])), regional.Cell(regional.Count(m.Steps[regional.TrainedFor])),
			regional.Cell(regional.Count(m.Steps[regional.InUse])), regional.Cell(regional.Count(m.Steps[regional.Sustained])), regional.Cell(regional.Of(m.CoreUsing, m.Core)), regional.Cell(regional.Count(m.Units)), regional.Cell(regional.Percent(regional.ShareOf(m.Working, m.UnitsChecked))),
			regional.Cell(regional.Percent(regional.ShareOf(m.Applying, m.Observed))), regional.Cell(regional.Count(m.CheckDue)), regional.Cell(regional.Count(m.Faults))))
	}
	t := regional.Table("Countries", "No country to show.", cols("Country", "#Open schools", "#Assessed", "#Equipped", "#Trained", "#In use", "#Sustained", "#Core schools using it", "#Devices", "#Working", "#Teachers applying it", "#Checks due", "#Open faults"), rows)
	t.GetTable().Footnote = "A school is in use when a confirmed check of the last six months found a working device, a teacher using it and at least " + strconv.Itoa(regional.InUseHours) + " hours of use a week. Each school is counted once, at its furthest step."
	m, err := v.s.region.EdTech(v.ctx, countriesOf(v.countries), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	out := []*screensv1.PageBlock{regional.Strip("", m.Metrics(v.at)...), t}
	if v.may(func(c string) bool { return v.holds(c, orgstructure.EdTech) }) {
		out = append(out, panel("More by country", "", links(&screensv1.PageLink{Text: "Devices, training, projects and loans", Href: "/regional/edtech"})))
	}
	return out, nil
}

func (v *view) schoolRow(j regional.Journey) *screensv1.PageRow {
	step := j.Step()
	tone := "neutral"
	if step >= regional.InUse {
		tone = "success"
	} else if step > 0 {
		tone = "info"
	}
	need := regional.Cell(j.Need())
	if j.SafeUse != nil && *j.SafeUse == 0 {
		need = regional.Badge(j.Need(), "danger")
	}
	return regional.RowOf(regional.Link(j.Name, schoolPage(j.ID)), regional.Cell(j.Code), regional.Cell(v.nameOfCountry(j.Country)), regional.Cell(regional.OrNone(j.District)), regional.Cell(upperFirst(regional.OrNone(j.Type))), regional.Badge(regional.StepNames[step], tone), need,
		regional.Cell(regional.Count(j.Units)), regional.Cell(working(j)), regional.Cell(regional.When(j.CheckedOn)), regional.Cell(regional.When(j.Next)))
}

var schoolCols = []string{"School", "School ID", "Country", "District", "Type", "Step", "Needs next", "#Devices", "#Working", "Last check", "Next planned visit"}

func (v *view) coreTab() ([]*screensv1.PageBlock, error) {
	list, err := v.journeys()
	if err != nil {
		return nil, err
	}
	list = slices.DeleteFunc(slices.Clone(list), func(j regional.Journey) bool { return j.Type != "core" })
	first, _ := regional.YearDays(v.fy)
	since := func(t *time.Time) bool { return t != nil && !t.Before(first) }
	slices.SortStableFunc(list, func(a, b regional.Journey) int { return cmp.Compare(a.Step(), b.Step()) })
	rows, using, full := []*screensv1.PageRow{}, 0, 0
	yes := func(ok bool) *screensv1.PageCell {
		if ok {
			return regional.Badge("Done", "success")
		}
		return regional.Badge("Missing", "warning")
	}
	for _, j := range list {
		if j.Using {
			using++
		}
		if since(j.AssessedOn) && j.Foundations && since(j.ObservedOn) && j.Planned {
			full++
		}
		rows = append(rows, regional.RowOf(regional.Link(j.Name, schoolPage(j.ID)), regional.Cell(j.Code), regional.Cell(v.nameOfCountry(j.Country)), regional.Badge(regional.StepNames[j.Step()], ""), regional.Cell(j.Need()), yes(since(j.AssessedOn)), yes(j.Foundations), yes(since(j.ObservedOn)), yes(j.Planned),
			regional.Cell(regional.When(j.CheckedOn)), regional.Cell(regional.When(j.Next))))
	}
	return []*screensv1.PageBlock{regional.Strip("", regional.MetricOf("Core schools", regional.Count(len(list)), "Open", ""), regional.MetricOf("Using technology", regional.Of(using, len(list)), "Confirmed by a check in the last six months", ""),
		regional.MetricOf("With the whole minimum", regional.Of(full, len(list)), "Assessment, Foundations, observation and maintenance plan", "")),
		regional.Paged("Core schools, furthest from the goal first", "No core school in these countries.", cols("School", "School ID", "Country", "Step", "Needs next", "Assessed this year", "Foundations", "Observed this year", "Maintenance plan", "Last check", "Next planned visit"), rows, v.query, "core_page")}, nil
}

func (v *view) schoolsTab(step, kind string) ([]*screensv1.PageBlock, error) {
	list, err := v.journeys()
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, j := range list {
		if step != "" && strconv.Itoa(j.Step()+1) != step || kind != "" && j.Type != kind {
			continue
		}
		rows = append(rows, v.schoolRow(j))
	}
	faults, err := v.faults(`f.country_id::text = ANY($1) AND f.status <> 'closed'`, v.ids())
	if err != nil {
		return nil, err
	}
	return []*screensv1.PageBlock{regional.Paged("Schools", "No school matches.", cols(schoolCols...), rows, v.query, "schools_page"), v.faultTable("Open faults", "No open fault.", faults)}, nil
}

func (v *view) trainingTab() ([]*screensv1.PageBlock, error) {
	list, err := v.journeys()
	if err != nil {
		return nil, err
	}
	type tally struct{ trained, observed, seen, applying, due int }
	by := map[string]*tally{}
	for _, p := range v.countries {
		by[p.ID] = &tally{}
	}
	rows := []*screensv1.PageRow{}
	for _, j := range list {
		if j.TrainedOn == nil {
			continue
		}
		t := by[j.Country]
		t.trained++
		if j.ObservedOn != nil {
			t.observed++
		} else if v.today.Sub(*j.TrainedOn).Hours()/24 > 90 {
			t.due++
		}
		t.seen, t.applying = t.seen+j.Observed, t.applying+j.Applying
		rows = append(rows, regional.RowOf(regional.Link(j.Name, schoolPage(j.ID)), regional.Cell(j.Code), regional.Cell(v.nameOfCountry(j.Country)), regional.Cell(upperFirst(regional.OrNone(j.Type))), regional.Cell(regional.When(j.TrainedOn)), regional.Cell(regional.When(j.ObservedOn)), regional.Cell(applying(j))))
	}
	sums := []*screensv1.PageRow{}
	for _, p := range v.countries {
		t := by[p.ID]
		sums = append(sums, regional.RowOf(regional.Cell(p.Name), regional.Cell(regional.Count(t.trained)), regional.Cell(regional.Count(t.observed)), regional.Cell(regional.Count(t.due)), regional.Cell(regional.Percent(regional.ShareOf(t.applying, t.seen))), regional.Cell(regional.Count(t.seen))))
	}
	content, err := v.contentTable()
	if err != nil {
		return nil, err
	}
	skills, err := v.skillsTable()
	if err != nil {
		return nil, err
	}
	return []*screensv1.PageBlock{regional.Table("From training to the classroom", "", cols("Country", "#Schools trained", "#Schools observed", "#Not observed in 90 days", "#Teachers applying it", "#Teachers observed"), sums),
		skills, content, regional.Paged("Trained schools", "No school has had EdTech training.", cols("School", "School ID", "Country", "Type", "Last trained", "Last observed", "Teachers applying it"), rows, v.query, "trained_page")}, nil
}

// gap is a record that is missing something, and who puts it right.
type gap struct {
	What, Where, Country, Who, Href, More string
}

func (v *view) gaps() ([]gap, error) {
	list, err := v.journeys()
	if err != nil {
		return nil, err
	}
	first, _ := regional.YearDays(v.fy)
	out := []gap{}
	for _, j := range list {
		if j.Type == "core" && (j.AssessedOn == nil || j.AssessedOn.Before(first)) {
			out = append(out, gap{"No readiness assessment this year", j.Name, j.Country, "Project Coordinator", schoolPage(j.ID), "Core school"})
		}
		if j.Units > 0 && j.UnitsChecked < j.Units {
			out = append(out, gap{"Equipment check overdue", j.Name, j.Country, "Project Coordinator", schoolPage(j.ID), "Last check " + regional.When(j.CheckedOn)})
		}
	}
	rows, err := v.s.db.Query(v.ctx, `WITH `+regional.PlacedSchools+`
 SELECT 'Equipment without its source of money', s.name, p.country, 'Project Coordinator', '`+Root+`/schools/' || s.id, d.quantity || ' ' || replace(d.asset_type, '_', ' ') || ', ' || to_char(d.deployed_on, 'DD Mon YYYY') FROM impact_edtech_deployment d JOIN placed p ON p.id = d.school_id JOIN school s ON s.id = p.id
   WHERE d.deleted_at IS NULL AND (d.funding = '' OR d.funding = 'project' AND d.project_id IS NULL)
 UNION ALL SELECT 'Training without its attendance', COALESCE(s.name, i.display_name), COALESCE(p.country, al.country_id::text), COALESCE(NULLIF(h.name, ''), 'Whoever led it'), COALESCE('`+Root+`/schools/' || s.id, ''), i.display_name || ', ' || to_char(COALESCE(a.actual_delivery_date, a.planned_date), 'DD Mon YYYY')
   FROM activity a JOIN activity_catalogue_item i ON i.id = a.catalogue_item_id AND i.training_category = 'EdTech' LEFT JOIN placed p ON p.id = a.school_id LEFT JOIN school s ON s.id = p.id LEFT JOIN (SELECT sp.id, sp.country, u.name FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id) h ON h.id = a.responsible_staff_id
   LEFT JOIN country_registry.country_alias al ON al.alias = h.country WHERE a.deleted_at IS NULL AND a.fy = $2 AND a.status = ANY($3::text[]) AND COALESCE(a.teachers_attended, 0) = 0 AND COALESCE(p.country, al.country_id::text) = ANY($1::text[])
 UNION ALL SELECT 'Agreement past its end and still active', v.name, (SELECT x::text FROM unnest(a.countries) x WHERE x::text = ANY($1::text[]) LIMIT 1), 'Regional EdTech Lead', '`+Root+`/vendors/' || v.id, a.title || ', ended ' || to_char(a.ends_on, 'DD Mon YYYY') FROM edtech.agreement a JOIN edtech.vendor v ON v.id = a.vendor_id
   WHERE a.status = 'active' AND a.ends_on < $4::date AND a.countries && $1::text[]::uuid[]
 UNION ALL SELECT 'Two different device counts', s.name, p.country, 'Project Coordinator', '`+Root+`/schools/' || s.id, 'Bought ' || b.units || ', recorded ' || d.quantity FROM edtech.purchase b JOIN impact_edtech_deployment d ON d.id = b.deployment_id AND d.deleted_at IS NULL JOIN placed p ON p.id = b.school_id JOIN school s ON s.id = p.id WHERE b.units <> d.quantity
 UNION ALL SELECT 'Two different device counts', s.name, p.country, 'Project Coordinator', '`+Root+`/schools/' || s.id, k.units_functional || ' found working of ' || d.quantity || ' delivered' FROM impact_edtech_check k JOIN impact_edtech_deployment d ON d.id = k.deployment_id JOIN placed p ON p.id = k.school_id JOIN school s ON s.id = p.id
   WHERE k.deleted_at IS NULL AND d.deleted_at IS NULL AND k.units_functional > d.quantity
 ORDER BY 1, 2, 6`, v.ids(), v.fy, regional.DeliveredStatuses(), v.today)
	if err != nil {
		return nil, fail("reading what is missing from the records", err)
	}
	more, err := pgx.CollectRows(rows, pgx.RowToStructByPos[gap])
	if err != nil {
		return nil, fail("reading what is missing from the records", err)
	}
	return append(more, out...), nil
}

func (v *view) qualityTab() ([]*screensv1.PageBlock, error) {
	list, err := v.gaps()
	if err != nil {
		return nil, err
	}
	n, order := map[string]int{}, []string{}
	rows := []*screensv1.PageRow{}
	for _, g := range list {
		if n[g.What] == 0 {
			order = append(order, g.What)
		}
		n[g.What]++
		rows = append(rows, regional.RowOf(regional.Cell(g.What), regional.Link(g.Where, g.Href), regional.Cell(v.nameOfCountry(g.Country)), regional.Cell(g.More), regional.Cell(g.Who)))
	}
	metrics := []*regional.Metric{}
	for _, w := range order {
		metrics = append(metrics, regional.MetricOf(w, regional.Count(n[w]), "", ""))
	}
	out := []*screensv1.PageBlock{}
	if len(metrics) > 0 {
		out = append(out, regional.Strip("", metrics...))
	}
	return append(out, regional.Paged("To put right", "Nothing is missing.", cols("What", "Where", "Country", "Detail", "Who corrects it"), rows, v.query, "quality_page")), nil
}
