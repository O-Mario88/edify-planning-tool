package programlead

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Reports. The figures fill themselves; the Regional Program Lead writes what
// they make of them. Sending a report keeps its figures as they are, so that
// what was approved is what can be read a year later.

const reportPage = Root + "/reports"

var reportKinds = desk.Choices{{"weekly", "Regional implementation update"}, {"monthly", "Regional program performance summary"}, {"country", "Country implementation review"}, {"quarterly", "Regional program quality and performance"},
	{"mid_year", "Strategic progress assessment"}, {"annual", "Regional impact report"}, {"visit", "Country support visit"}}

// often is how the form names each kind.
var often = desk.Choices{{"weekly", "Weekly: regional implementation update"}, {"monthly", "Monthly: regional program performance"}, {"country", "Monthly: one country's implementation"}, {"quarterly", "Quarterly: program quality and performance"},
	{"mid_year", "Mid-year: strategic progress"}, {"annual", "Annual: regional impact"}, {"visit", "Country support visit"}}

var reportStates = map[string][2]string{"draft": {"Draft", "neutral"}, "submitted": {"Submitted", "info"}, "clarify": {"Clarification asked", "warning"}, "returned": {"Returned", "warning"}, "approved": {"Approved", "success"}, "replaced": {"Earlier version", "neutral"}}

// parts are what a person writes in a report, in the order they are printed.
var parts = [][3]string{{"summary", "Summary", "The two or three things the reader should know."}, {"explanation", "What explains the figures", ""}, {"visit", "What was seen on the visit", ""},
	{"decisions", "Decisions taken", ""}, {"recommendations", "Recommendations", ""}, {"support", "Support needed", ""}}

func partsOf(kind string) [][3]string {
	return slices.DeleteFunc(slices.Clone(parts), func(p [3]string) bool { return p[0] == "visit" && kind != "visit" })
}

func reportForms() []act {
	at := "/reports/([0-9a-f-]{36})"
	return []act{
		{"/reports/new", newReport, saveReport},
		{at + "/write", writeForm, saveWriting},
		{at + "/submit", reportMove("Submit report", "The figures are kept as they are now. The reader is told.", "", "author", "draft"), submitReport},
		{at + "/clarify", reportMove("Ask for clarification", "", "What you want explained", "reader", "submitted"), moveReport("clarify", "asked")},
		{at + "/answer", reportMove("Answer", "", "Your answer", "author", "clarify"), moveReport("submitted", "answered")},
		{at + "/return", reportMove("Return for revision", "", "What has to change", "reader", "submitted", "clarify"), moveReport("returned", "returned")},
		{at + "/approve", approveForm, moveReport("approved", "approved")},
		{at + "/revise", reportMove("Write a new version", "The new version starts from what you wrote, with today's figures. This one is kept.", "", "author", "returned"), reviseReport},
	}
}

// section is one table of a report's figures, kept as it was read.
type section struct {
	Title, Note string
	Columns     []string
	Rows        [][]string
}

type report struct {
	ID, Region, Country, Kind, FY string
	Starts, Ends                  time.Time
	Version                       int
	Status                        string
	Parts                         map[string]string
	Figures                       []section
	Cutoff                        *time.Time
	Shared                        []string
	Author                        string
	Created                       time.Time
	Submitted                     *time.Time
}

func readReports(ctx ctxt, q orgstructure.Querier, where string, args ...any) ([]report, error) {
	return collect[report](ctx, q, "reading the reports", `SELECT w.id::text, w.region_id::text, COALESCE(w.country_id::text, ''), w.kind, w.fy, w.period_start, w.period_end, w.version, w.status, w.parts, w.figures, w.cutoff, w.shared_with::text[], COALESCE(u.name, ''), w.created_at, w.submitted_at
 FROM program_lead.report w LEFT JOIN "user" u ON u.id = w.created_by WHERE `+where, args...)
}

// writes is whether they write the region's reports; decides whether they
// answer this one: the Regional Vice President, or for one country's its
// Country Director.
func (r *reader) writes(w report) bool { return r.leadsRegion(w.Region) }
func (r *reader) decides(w report) bool {
	if w.Kind == "country" {
		return r.directs(w.Country)
	}
	return r.Leads(w.Region)
}

func (r *reader) readsReport(w report) bool {
	switch {
	case r.writes(w):
		return true
	case w.Status == "draft" || w.Submitted == nil:
		return false
	case r.Leads(w.Region) || w.Country != "" && r.directs(w.Country):
		return true
	}
	return w.Status == "approved" && slices.ContainsFunc(w.Shared, r.directs)
}

func (r *reader) reportName(w report) string {
	name := reportKinds.Label(w.Kind)
	if w.Country != "" {
		name = r.nameOf(w.Country) + ": " + lower1(name)
	}
	return name
}

// spanOf is the whole period a day falls in.
func spanOf(kind string, day time.Time) (from, to time.Time) {
	fy := schooldirectory.FYOfDay(day)
	starts, ends := regional.YearDays(fy)
	switch kind {
	case "weekly":
		monday := day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
		return monday, monday.AddDate(0, 0, 6)
	case "monthly", "country":
		first := time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, time.UTC)
		return first, first.AddDate(0, 1, -1)
	case "quarterly":
		from = starts
		for !from.AddDate(0, 3, 0).After(day) {
			from = from.AddDate(0, 3, 0)
		}
		return from, from.AddDate(0, 3, -1)
	case "mid_year":
		return starts, starts.AddDate(0, 6, -1)
	}
	return starts, ends
}

func newReport(c *call) (*sheet, error) {
	places := c.who.places(c.who.leads)
	if len(places) == 0 {
		return nil, closed()
	}
	kind, country := c.Query.Get("kind"), c.Query.Get("country_id")
	if country == "" && len(places) == 1 {
		country = places[0].ID
	}
	return &sheet{title: "New report", submit: "Start report", in: []in{{name: "kind", label: "Report", kind: "select", must: true, pick: often, value: kind, blank: "Choose a report"},
		{name: "country", label: "Country", kind: "select", pick: countryChoices(places), value: country, blank: "Every country", help: "For a country's own report or a visit. The others cover the whole region."},
		{name: "day", label: "A day in the period", kind: "date", must: true, past: true, value: c.Today().Format(time.DateOnly), help: "The report covers the whole week, month, quarter or half-year it falls in. For a visit, give its first day."},
		{name: "until", label: "Last day of the visit", kind: "date", past: true}}}, nil
}

func saveReport(c *call, _ *sheet) (desk.Answer, error) {
	none, kind := desk.Answer{}, c.text("kind")
	country := c.text("country")
	from, to := spanOf(kind, *c.day("day"))
	regions, err := c.region()
	if err != nil {
		return none, err
	}
	region := regions.ID
	switch kind {
	case "country", "visit":
		if country == "" {
			return none, desk.Refuse("Choose the country this report is about.")
		}
		at, _ := c.who.placeOf(country)
		region = at.Region.ID
		if kind == "visit" {
			from, to = *c.day("day"), *c.day("day")
			if d := c.day("until"); d != nil {
				to = *d
			}
			if to.Before(from) || to.After(from.AddDate(0, 0, 60)) {
				return none, desk.Refuse("The last day of the visit comes after its first, at most 60 days later.")
			}
		}
	default:
		country = ""
	}
	id, fresh, err := c.startReport(region, country, kind, from, to, c.Person.UserID)
	if err != nil {
		return none, err
	}
	if !fresh {
		return done("This report is already started.", reportPage+"/"+id), nil
	}
	return done("Report started.", reportPage+"/"+id), c.Audit("program_lead.report_started", "ProgramReport", id, map[string]any{"kind": kind, "from": from.Format(time.DateOnly)})
}

// startReport is the period's report, made when there is none.
func (c *call) startReport(region, country, kind string, from, to time.Time, author string) (id string, fresh bool, err error) {
	about := region
	if country != "" {
		about = country
	}
	if _, err = c.Exec(`SELECT pg_advisory_xact_lock(hashtextextended('program_report:' || $1 || $2 || $3, 0))`, about, kind, from.Format(time.DateOnly)); err != nil {
		return "", false, err
	}
	found, err := c.One(`SELECT id::text FROM program_lead.report WHERE region_id = $1::uuid AND kind = $2 AND COALESCE(country_id, region_id) = $3::uuid AND period_start = $4 ORDER BY version DESC LIMIT 1`, []any{region, kind, about, from}, &id)
	if err != nil || found {
		return id, false, err
	}
	_, err = c.One(`INSERT INTO program_lead.report (region_id, country_id, kind, fy, period_start, period_end, created_by, created_at, updated_at) VALUES ($1::uuid, NULLIF($2, '')::uuid, $3, $4, $5, $6, $7, $8, $8) RETURNING id::text`,
		[]any{region, country, kind, schooldirectory.FYOfDay(from), from, to, author, c.Now}, &id)
	return id, true, err
}

// report is the report a form is about, for its author's or its reader's
// side.
func (c *call) report(part string, from ...string) (report, error) {
	list, err := readReports(c, c.Q, `w.id::text = $1`+c.lock("w"), c.Args[0])
	if err != nil {
		return report{}, err
	}
	if len(list) == 0 || !slices.Contains(from, list[0].Status) || part == "author" && !c.who.writes(list[0]) || part == "reader" && !c.who.decides(list[0]) {
		return report{}, closed()
	}
	return list[0], nil
}

func writeForm(c *call) (*sheet, error) {
	w, err := c.report("author", "draft")
	if err != nil {
		return nil, err
	}
	f := &sheet{title: "Write", sub: c.who.reportName(w), submit: "Save draft", about: w}
	for _, p := range partsOf(w.Kind) {
		f.in = append(f.in, in{name: p[0], label: p[1], kind: "textarea", value: w.Parts[p[0]], help: p[2], long: 6000})
	}
	return f, nil
}

func saveWriting(c *call, f *sheet) (desk.Answer, error) {
	w, said := f.about.(report), map[string]string{}
	for _, p := range partsOf(w.Kind) {
		if v := c.text(p[0]); v != "" {
			said[p[0]] = v
		}
	}
	_, err := c.Exec(`UPDATE program_lead.report SET parts = $2, updated_at = $3 WHERE id::text = $1`, w.ID, said, c.Now)
	return done("Draft saved."), err
}

func reportMove(title, line, note, part string, from ...string) func(*call) (*sheet, error) {
	return func(c *call) (*sheet, error) {
		w, err := c.report(part, from...)
		if err != nil {
			return nil, err
		}
		f := &sheet{title: title, sub: c.who.reportName(w) + ", " + spanWords(w), submit: title, about: w}
		if line != "" {
			f.above = append(f.above, desk.Line(line))
		}
		if note != "" {
			f.in = []in{{name: "note", label: note, kind: "textarea", must: true}}
		}
		return f, nil
	}
}

func approveForm(c *call) (*sheet, error) {
	title := "Approve report"
	w, err := c.report("reader", "submitted")
	if err != nil {
		return nil, err
	}
	if w.Kind == "country" {
		title = "Acknowledge report"
	}
	f := &sheet{title: title, sub: c.who.reportName(w) + ", " + spanWords(w), submit: title, about: w, in: []in{{name: "note", label: "Comment", kind: "textarea"}}}
	if w.Country == "" {
		f.in = append(f.in, in{name: "share", label: "Country Directors who may read it", kind: "checklist", pick: countryChoices(c.who.places(func(id string) bool { at, ok := c.who.placeOf(id); return ok && at.Region.ID == w.Region })), help: "It holds every country's figures. Leave them unticked to keep it between you and the Regional Program Lead."})
	}
	return f, nil
}

func (c *call) reportEvent(id, what, note string) error {
	_, err := c.Exec(`INSERT INTO program_lead.report_event (report_id, what, note, by_user_id, at) VALUES ($1::uuid, $2, $3, $4, $5)`, id, what, note, c.Person.UserID, c.Now)
	return err
}

func submitReport(c *call, f *sheet) (desk.Answer, error) {
	w, none := f.about.(report), desk.Answer{}
	if w.Parts["summary"] == "" {
		return none, desk.Refuse("Write the summary first.")
	}
	figures, err := c.s.sections(c, c.who, w)
	if err != nil {
		return none, err
	}
	raw, err := json.Marshal(figures)
	if err != nil {
		return none, err
	}
	if _, err := c.Exec(`UPDATE program_lead.report SET status = 'submitted', figures = $2, cutoff = $3, submitted_at = $3, updated_at = $3 WHERE id::text = $1`, w.ID, raw, c.Now); err != nil {
		return none, err
	}
	if err := c.reportEvent(w.ID, "submitted", ""); err != nil {
		return none, err
	}
	c.says("report", w.ID, "Report for you: "+c.who.reportName(w), spanWords(w)+". "+w.Parts["summary"], "normal", c.reportReaders(w)...)
	return done("Report submitted.", reportPage+"/"+w.ID), c.Audit("program_lead.report_submitted", "ProgramReport", w.ID, map[string]any{"kind": w.Kind, "version": w.Version})
}

func (c *call) reportReaders(w report) []string {
	if w.Kind == "country" {
		return usersOf(c.who.holdersOf(w.Region, w.Country, orgstructure.CD))
	}
	vp, _ := c.who.Structure.VicePresident(w.Region)
	out := []string{vp.UserID}
	if w.Country != "" {
		out = append(out, usersOf(c.who.holdersOf(w.Region, w.Country, orgstructure.CD))...)
	}
	return out
}

func moveReport(to, what string) func(*call, *sheet) (desk.Answer, error) {
	return func(c *call, f *sheet) (desk.Answer, error) {
		w, none := f.about.(report), desk.Answer{}
		shared := c.Values.List("share")
		if to != "approved" || shared == nil {
			shared = []string{}
		}
		if _, err := c.Exec(`UPDATE program_lead.report SET status = $2::varchar, updated_at = $3::timestamptz, decided_by = CASE WHEN $2::varchar IN ('approved', 'returned') THEN $4::varchar END, decided_at = CASE WHEN $2::varchar IN ('approved', 'returned') THEN $3::timestamptz END, shared_with = $5::text[]::uuid[] WHERE id::text = $1`, w.ID, to, c.Now, c.Person.UserID, shared); err != nil {
			return none, err
		}
		if err := c.reportEvent(w.ID, what, c.text("note")); err != nil {
			return none, err
		}
		name := c.who.reportName(w)
		if what == "answered" {
			c.says("report", w.ID, "Clarification answered: "+name, c.text("note"), "normal", c.reportReaders(w)...)
		} else {
			title := map[string]string{"asked": "Clarification asked: ", "returned": "Report returned: ", "approved": "Report approved: "}[what]
			c.says("report", w.ID, title+name, c.text("note"), "normal", usersOf(c.who.holdersOf(w.Region, "", orgstructure.RPL))...)
			for _, id := range shared {
				c.says("report", w.ID, "Regional report: "+name, spanWords(w), "normal", usersOf(c.who.holdersOf(w.Region, id, orgstructure.CD))...)
			}
		}
		return done("Saved."), c.Audit("program_lead.report_"+what, "ProgramReport", w.ID, map[string]any{"shared_with": shared})
	}
}

func reviseReport(c *call, f *sheet) (desk.Answer, error) {
	w, none := f.about.(report), desk.Answer{}
	if _, err := c.Exec(`UPDATE program_lead.report SET status = 'replaced', updated_at = $2 WHERE id::text = $1`, w.ID, c.Now); err != nil {
		return none, err
	}
	var id string
	if _, err := c.One(`INSERT INTO program_lead.report (region_id, country_id, kind, fy, period_start, period_end, version, parts, created_by, created_at, updated_at) SELECT region_id, country_id, kind, fy, period_start, period_end, version + 1, parts, $2, $3, $3 FROM program_lead.report WHERE id::text = $1 RETURNING id::text`,
		[]any{w.ID, c.Person.UserID, c.Now}, &id); err != nil {
		return none, err
	}
	return done("New version started.", reportPage+"/"+id), nil
}

func spanWords(w report) string {
	if w.Starts.Equal(w.Ends) {
		return dayWords(w.Starts)
	}
	return dayWords(w.Starts) + " to " + dayWords(w.Ends)
}

// sections are a report's figures as they stand now.
func (s *Service) sections(ctx ctxt, r *reader, w report) ([]section, error) {
	places := []place{}
	for _, g := range r.Structure.Regions {
		for _, k := range g.Countries {
			if at, ok := r.placeOf(k.ID); ok && g.ID == w.Region && (w.Country == "" || w.Country == k.ID) {
				places = append(places, at)
			}
		}
	}
	from, to := w.Starts, w.Ends
	if today := s.region.Today(); to.After(today) {
		to = today // A running period is reported as far as it has gone.
	}
	ids := idsOf(places)
	out := []section{}
	t, err := s.facts(ctx, ids, w.FY)
	if err != nil {
		return nil, err
	}
	afar, err := s.others(ctx, places, w.FY)
	if err != nil {
		return nil, err
	}
	places = s.here(places)
	if len(places)+len(afar) > 1 {
		x := section{Title: "Countries compared", Note: "Visits and trainings are of the period; the others are of the year so far.", Columns: []string{"Country", "Schools", "Visits due covered", "Visits made", "Trainings held", "Core schools on pace", "SSA improved", "Need attention"}}
		_, by := t.tallies(&sieve{From: &from, To: &to}, groupings[0])
		for _, p := range places {
			i := slices.IndexFunc(by, func(k *tally) bool { return k.Key == p.ID })
			if i < 0 {
				x.Rows = append(x.Rows, []string{p.Name, "No records yet", "", "", "", "", "", ""})
				continue
			}
			k := by[i]
			x.Rows = append(x.Rows, []string{p.Name, regional.Count(k.Schools), regional.Percent(k.coverage()), regional.Of(k.VisitsDone, k.Visits), regional.Of(k.TrainingsDone, k.Trainings), regional.Of(k.OnPace, k.Core), regional.Of(k.Improved, k.Compared), regional.Count(k.Attention)})
		}
		for _, k := range afar {
			if k.tally == nil {
				x.Rows = append(x.Rows, []string{k.at.Name, k.missed, "", "", "", "", "", ""})
				continue
			}
			n := k.tally
			x.Rows = append(x.Rows, []string{k.at.Name, regional.Count(n.Schools), regional.Percent(n.coverage()), regional.Of(n.VisitsDone, n.Visits) + " this year", regional.Of(n.TrainingsDone, n.Trainings) + " this year", regional.Of(n.OnPace, n.Core), regional.Of(n.Improved, n.Compared), regional.Count(n.Attention)})
		}
		if len(afar) > 0 {
			said := []string{}
			for _, k := range afar {
				said = append(said, k.at.Name+": "+lower1(k.state(s.now())))
			}
			x.Note += " Countries with their own copy of Edify send their year's totals. " + strings.Join(said, ". ") + "."
		}
		out = append(out, x)
	}
	for _, p := range places {
		k, err := s.pack(ctx, r, p, w.FY, from, to)
		if err != nil {
			return nil, err
		}
		// The period and the year so far are two tables, so that a month is
		// never read against a whole year's target.
		columns, idle := []string{"Area", "Target", "Actual", "Variance", "Trend"}, []string{}
		period := section{Title: p.Name + ": this period", Columns: columns, Note: "Planned for " + spanWords(w) + " against done."}
		x := section{Title: p.Name + ": the year so far", Columns: columns}
		for _, a := range k.Areas {
			into := &period
			if a.Year {
				into = &x
			}
			if a.empty() {
				idle = append(idle, lower1(a.Label))
				continue
			}
			into.Rows = append(into.Rows, []string{a.Label, a.Target, a.Actual, a.Variance, a.Trend})
		}
		if len(idle) > 0 {
			period.Note += " Nothing was planned or recorded for " + strings.Join(idle, ", ") + "."
		}
		more := []string{}
		for _, n := range k.Notes {
			more = append(more, n[0]+": "+n[1])
		}
		x.Note = strings.Join(more, ". ") + "."
		out = append(out, period, x)
	}
	add := func(title, none, sql string, columns []string, args ...any) error {
		rows, err := s.db.Query(ctx, sql, args...)
		if err != nil {
			return fail("reading a report's figures", err)
		}
		defer rows.Close()
		x := section{Title: title, Columns: columns, Note: none}
		for rows.Next() {
			line := make([]string, len(columns))
			into := make([]any, len(columns))
			for i := range line {
				into[i] = &line[i]
			}
			if err := rows.Scan(into...); err != nil {
				return fail("reading a report's figures", err)
			}
			x.Rows = append(x.Rows, line)
		}
		if len(x.Rows) > 0 {
			x.Note = ""
		}
		out = append(out, x)
		return rows.Err()
	}
	name := `(SELECT k.name FROM country_registry.country k WHERE k.id = %s)`
	of := func(column string) string { return strings.Replace(name, "%s", column, 1) }
	// A report on several countries may be read in each of them, so what is
	// about one member of staff stays out of it.
	quiet := func(column string) string {
		if w.Country != "" {
			return ""
		}
		return ` AND ` + column + ` <> 'staff'`
	}
	if err := add("Quality seen", "Nothing was observed in this period.", `SELECT `+of("o.country_id")+`, o.about_name, o.category, to_char(o.observed_on, 'FMDD Mon YYYY'), COALESCE(to_char(o.score, 'FM0.0'), 'Unassessed'), o.gaps FROM program_lead.observation o WHERE o.country_id::text = ANY($1) AND o.observed_on BETWEEN $2 AND $3`+quiet("o.about_kind")+` ORDER BY 1, o.observed_on, o.id LIMIT 200`,
		[]string{"Country", "What was observed", "Kind", "Day", "Score", "What needs work"}, ids, from, to); err != nil {
		return nil, err
	}
	for _, row := range out[len(out)-1].Rows {
		row[2] = qualities.Label(row[2])
	}
	if err := add("Corrective actions still open", "None is open.", `SELECT `+of("f.country_id")+`, x.title, f.about_name, COALESCE(u.name, ''), to_char(x.due_date, 'FMDD Mon YYYY'), CASE WHEN x.status = 'submitted' THEN 'Answered' WHEN x.due_date < $2 THEN 'Overdue' ELSE 'Open' END
 FROM program_lead.follow_up f JOIN hr_extra_assignment x ON x.id = f.task_id LEFT JOIN "user" u ON u.id = x.assignee_id WHERE f.root_id IS NULL AND f.country_id::text = ANY($1) AND x.status NOT IN ('verified', 'cancelled')`+quiet("f.about_kind")+` ORDER BY 1, x.due_date, x.id LIMIT 200`, []string{"Country", "Action", "About", "Who answers", "Due", "State"}, ids, s.region.Today()); err != nil {
		return nil, err
	}
	if err := add("Country reviews held", "No review was held in this period.", `SELECT `+of("w.country_id")+`, initcap(replace(w.rhythm, '_', '-')), to_char(w.held_on, 'FMDD Mon YYYY'), w.decisions FROM program_lead.review w WHERE w.status IN ('completed', 'closed') AND w.country_id::text = ANY($1) AND w.held_on BETWEEN $2 AND $3 ORDER BY w.held_on, w.id`,
		[]string{"Country", "Review", "Day", "What was decided"}, ids, from, to); err != nil {
		return nil, err
	}
	if err := add("Stories of change", "None was sent in this period.", `SELECT `+of("al.country_id")+`, m.title, m.status FROM mscs_story m JOIN staff_profile sp ON sp.user_id = m.user_id JOIN country_registry.country_alias al ON al.alias = sp.country WHERE al.country_id::text = ANY($1) AND m.created_at >= $2::date AND m.created_at < $3::date + 1 ORDER BY 1, 2 LIMIT 100`,
		[]string{"Country", "Story", "State"}, ids, from, to); err != nil {
		return nil, err
	}
	for _, row := range out[len(out)-1].Rows {
		row[2] = words1(row[2])
	}
	return out, add("Risks and recommendations", "The platform recommends nothing at present.", `SELECT `+of("a.country_id")+`, a.about_name, a.problem, a.action, initcap(a.priority) FROM program_lead.recommendation a WHERE a.status = 'open' AND a.country_id::text = ANY($1)`+quiet("a.about_kind")+` ORDER BY 1, array_position(ARRAY['high', 'medium', 'low'], a.priority::text), a.id LIMIT 60`,
		[]string{"Country", "About", "Problem", "Recommended", "Priority"}, ids)
}

// The pages.

func (v *view) reports(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) == 1 {
		return v.reported(args[0])
	}
	if len(args) > 1 {
		return nil, pagegate.ErrNotAvailable
	}
	kind := v.query.Get("report")
	list, err := readReports(v.ctx, v.s.db, `w.fy = $1 AND w.region_id::text = ANY($2) AND w.status <> 'replaced' AND ($3 = '' OR w.kind = $3) ORDER BY w.period_end DESC, w.kind, w.id`, v.fy, regionIDs(v.regionsOf()), kind)
	if err != nil {
		return nil, err
	}
	h := v.header("Reports", "The figures fill themselves. What they mean, what was decided and what is needed is written by the Regional Program Lead.")
	if v.may(v.leads) {
		h.Actions = append(h.Actions, desk.Button("New report", reportPage+"/new", true))
	}
	rows, waiting := []*screensv1.PageRow{}, 0
	for _, w := range list {
		if !v.readsReport(w) || v.country != "" && w.Country != v.countries[0].ID {
			continue
		}
		if w.Status == "submitted" || w.Status == "clarify" {
			waiting++
		}
		state := reportStates[w.Status]
		rows = append(rows, regional.RowOf(regional.Link(v.reportName(w), reportPage+"/"+w.ID), regional.Cell(spanWords(w)), num(w.Version), regional.Cell(w.Author), regional.Cell(regional.When(w.Submitted)), regional.Badge(state[0], state[1])))
	}
	blocks := []*screensv1.PageBlock{v.filters(pick("report", "Report", "Every report", kind, reportKinds)),
		regional.Strip("", regional.MetricOf("Reports", regional.Count(len(rows)), "FY"+v.fy, ""), regional.MetricOf("Waiting for an answer", regional.Count(waiting), "Submitted, not yet approved", "")),
		regional.Paged("Reports", "No report yet this year.", []*screensv1.PageColumn{regional.Col("Report"), regional.Col("Period"), regional.Num("Version"), regional.Col("Written by"), regional.Col("Submitted"), regional.Col("Status")}, rows, v.query, "reports_page")}
	return answer(h, append(blocks, v.related(&screensv1.PageLink{Text: "Regional Reports", Href: regional.Root + "/reports"}, &screensv1.PageLink{Text: "CCE Reports", Href: "/cce-leadership/reports"})...)...), nil
}

// opened is a report with its figures, kept or live, for whoever may read it.
func (s *Service) opened(ctx ctxt, r *reader, id string) (report, error) {
	list, err := readReports(ctx, s.db, `w.id::text = $1`, id)
	if err != nil {
		return report{}, err
	}
	if len(list) == 0 || !r.readsReport(list[0]) {
		return report{}, pagegate.ErrNotAvailable
	}
	w := list[0]
	if w.Figures == nil {
		w.Figures, err = s.sections(ctx, r, w)
	}
	return w, err
}

func (w report) foot() string {
	if w.Cutoff == nil {
		return "Draft with live figures. They are kept when the report is submitted."
	}
	return "Figures as they were on " + w.Cutoff.In(zone).Format("2 Jan 2006, 15:04") + ". Version " + strconv.Itoa(w.Version) + "."
}

func (v *view) reported(id string) (*screensv1.GetPageResponse, error) {
	w, err := v.s.opened(v.ctx, v.reader, id)
	if err != nil {
		return nil, err
	}
	state := reportStates[w.Status]
	at := reportPage + "/" + w.ID
	h := &screensv1.PageHeader{Eyebrow: "Report", Title: v.reportName(w), Description: spanWords(w) + ". " + w.foot(), BackLabel: "Reports", BackHref: reportPage, Badges: []*screensv1.PageBadge{{Text: state[0], Tone: state[1]}}}
	do := func(on bool, label, action string, primary bool) {
		if on {
			h.Actions = append(h.Actions, desk.Button(label, at+"/"+action, primary))
		}
	}
	mine, theirs := v.writes(w), v.decides(w)
	do(mine && w.Status == "draft", "Write", "write", w.Parts["summary"] == "")
	do(mine && w.Status == "draft", "Submit", "submit", w.Parts["summary"] != "")
	do(mine && w.Status == "clarify", "Answer", "answer", true)
	do(mine && w.Status == "returned", "Write a new version", "revise", true)
	do(theirs && w.Status == "submitted", map[bool]string{true: "Acknowledge", false: "Approve"}[w.Kind == "country"], "approve", true)
	do(theirs && w.Status == "submitted", "Ask for clarification", "clarify", false)
	do(theirs && (w.Status == "submitted" || w.Status == "clarify"), "Return", "return", false)
	for _, f := range [][2]string{{"PDF", "pdf"}, {"Excel", "xlsx"}, {"Word", "docx"}} {
		h.Actions = append(h.Actions, &screensv1.PageAction{Key: "button", Label: f[0], Enabled: true, Download: true, Href: at + "/report." + f[1]})
	}
	blocks := []*screensv1.PageBlock{}
	written := []*screensv1.PagePanelItem{}
	for _, p := range partsOf(w.Kind) {
		written = append(written, said(p[1], w.Parts[p[0]])...)
	}
	if len(written) == 0 {
		written = append(written, words("Nothing written yet."))
	}
	blocks = append(blocks, panel("Commentary", "", written...))
	for _, x := range w.Figures {
		rows, columns := []*screensv1.PageRow{}, []*screensv1.PageColumn{}
		for _, c := range x.Columns {
			columns = append(columns, regional.Col(c))
		}
		for _, line := range x.Rows {
			row := &screensv1.PageRow{}
			for _, c := range line {
				row.Cells = append(row.Cells, regional.Cell(c))
			}
			rows = append(rows, row)
		}
		b := regional.Table(x.Title, x.Note, columns, rows)
		if len(rows) > 0 {
			b.GetTable().Footnote = x.Note
		}
		blocks = append(blocks, b)
	}
	type event struct {
		What, Note, Who string
		At              time.Time
	}
	events, err := collect[event](v.ctx, v.s.db, "reading a report's history", `SELECT e.what, e.note, COALESCE(u.name, ''), e.at FROM program_lead.report_event e LEFT JOIN "user" u ON u.id = e.by_user_id WHERE e.report_id::text = $1 ORDER BY e.at, e.id`, id)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, e := range events {
		rows = append(rows, regional.RowOf(regional.Cell(dayWords(e.At.In(zone))), regional.Cell(e.Who), regional.Cell(map[string]string{"submitted": "Submitted", "asked": "Asked for clarification", "answered": "Answered", "returned": "Returned", "approved": "Approved"}[e.What]), regional.Cell(regional.OrNone(e.Note))))
	}
	if len(rows) > 0 {
		blocks = append(blocks, regional.Table("History", "", []*screensv1.PageColumn{regional.Col("Date"), regional.Col("Who"), regional.Col("What"), regional.Col("Comment")}, rows))
	}
	about := w.Region
	if w.Country != "" {
		about = w.Country
	}
	others, err := readReports(v.ctx, v.s.db, `w.region_id::text = $1 AND w.kind = $2 AND COALESCE(w.country_id, w.region_id)::text = $3 AND w.period_start = $4 AND w.id::text <> $5 ORDER BY w.version DESC`, w.Region, w.Kind, about, w.Starts, w.ID)
	if err != nil {
		return nil, err
	}
	rows = nil
	for _, o := range others {
		if v.readsReport(o) {
			rows = append(rows, regional.RowOf(regional.Link("Version "+strconv.Itoa(o.Version), reportPage+"/"+o.ID), regional.Cell(regional.When(o.Submitted)), regional.Badge(reportStates[o.Status][0], reportStates[o.Status][1])))
		}
	}
	if len(rows) > 0 {
		blocks = append(blocks, regional.Table("Other versions", "", []*screensv1.PageColumn{regional.Col("Version"), regional.Col("Submitted"), regional.Col("Status")}, rows))
	}
	return answer(h, blocks...), nil
}
