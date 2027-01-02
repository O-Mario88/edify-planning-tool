package regional

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
)

// The reports the platform writes by itself, each for a period that is over.
// They are kept as they were written, so that a figure corrected later never
// changes a report somebody approved. The Vice President reads, comments and
// approves; nobody else sees one before that.

// Section is one part of a report.
type Section struct {
	Title   string     `json:"title"`
	Lines   []string   `json:"lines,omitempty"`
	Columns []string   `json:"columns,omitempty"`
	Rows    [][]string `json:"rows,omitempty"`
}

// Kinds are the periods, shortest first.
var Kinds = desk.Choices{{"daily", "Daily"}, {"weekly", "Weekly"}, {"monthly", "Monthly"}, {"quarterly", "Quarterly"}, {"midyear", "Mid-year"}, {"annual", "Annual"}}

// Period is a report's days.
type Period struct {
	Kind         string
	Starts, Ends time.Time
}

// Label is a period in words.
func (p Period) Label() string {
	fy := YearOf(p.Ends)
	switch p.Kind {
	case "daily":
		return p.Starts.Format("2 January 2006")
	case "monthly":
		return p.Starts.Format("January 2006")
	case "quarterly":
		return fmt.Sprintf("Quarter %d, FY%s", place(int(p.Starts.Month()))/3+1, fy)
	case "midyear":
		return "October to March, FY" + fy
	case "annual":
		return "FY" + fy
	}
	return p.Starts.Format("2 Jan") + " to " + p.Ends.Format("2 Jan 2006")
}

// Ended are the latest period of each kind that is over on a day.
func Ended(today time.Time) []Period {
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	yesterday := today.AddDate(0, 0, -1)
	sunday := today.AddDate(0, 0, -(int(today.Weekday())+6)%7-1)
	month := day(today.Year(), today.Month(), 1)
	quarter := day(today.Year(), today.Month()-time.Month((int(today.Month())-1)%3), 1)
	// The fiscal year begins on 1 October.
	year := day(today.Year(), time.October, 1)
	if today.Before(year) {
		year = year.AddDate(-1, 0, 0)
	}
	half := year.AddDate(0, 6, 0)
	if half.After(today) {
		half = half.AddDate(-1, 0, 0)
	}
	return []Period{{"daily", yesterday, yesterday}, {"weekly", sunday.AddDate(0, 0, -6), sunday}, {"monthly", month.AddDate(0, -1, 0), month.AddDate(0, 0, -1)}, {"quarterly", quarter.AddDate(0, -3, 0), quarter.AddDate(0, 0, -1)},
		{"midyear", half.AddDate(0, -6, 0), half.AddDate(0, 0, -1)}, {"annual", year.AddDate(-1, 0, 0), year.AddDate(0, 0, -1)}}
}

// happened is one country's work inside a period.
type happened struct {
	Planned, Done, Schools, Confirmed                  int
	VisitsPlanned, Visits, TrainingsPlanned, Trainings int
	Paid, People                                       int64
}

func (s *Service) inPeriod(ctx context.Context, countries []string, p Period) (map[string]happened, error) {
	rows, err := s.db.Query(ctx, `WITH `+work+`,
 acts AS (SELECT country, count(*) AS planned, count(*) FILTER (WHERE status = ANY($3::text[])) AS done, count(DISTINCT school_id) FILTER (WHERE status = ANY($3::text[])) AS schools,
   count(*) FILTER (WHERE activity_type = ANY($8::text[])) AS visits_planned, count(*) FILTER (WHERE status = ANY($3::text[]) AND activity_type = ANY($8::text[])) AS visits,
   count(*) FILTER (WHERE activity_type = ANY($9::text[])) AS trainings_planned, count(*) FILTER (WHERE status = ANY($3::text[]) AND activity_type = ANY($9::text[])) AS trainings,
   sum(COALESCE(teachers_attended, 0) + COALESCE(leaders_attended, 0)) FILTER (WHERE status = ANY($3::text[]) AND activity_type = ANY($9::text[])) AS people FROM work WHERE status <> ALL($4::text[]) AND planned_date::date BETWEEN $5::date AND $6::date GROUP BY 1),
 seen AS (SELECT p.country, count(*) AS n FROM ssa_record r JOIN placed p ON p.id = r.school_id WHERE r.fy = $2 AND r.deleted_at IS NULL AND r.verification_status = 'confirmed' AND r.date_of_ssa::date BETWEEN $5::date AND $6::date GROUP BY 1),
 paid AS (SELECT w.country, sum(COALESCE(r.disbursed_amount, 0)) AS n FROM advance_request r JOIN work w ON w.id = r.activity_id WHERE (r.disbursed_at AT TIME ZONE $7)::date BETWEEN $5::date AND $6::date GROUP BY 1)
 SELECT c.id::text, COALESCE(a.planned, 0)::int, COALESCE(a.done, 0)::int, COALESCE(a.schools, 0)::int, COALESCE(s.n, 0)::int, COALESCE(m.n, 0)::bigint,
  COALESCE(a.visits_planned, 0)::int, COALESCE(a.visits, 0)::int, COALESCE(a.trainings_planned, 0)::int, COALESCE(a.trainings, 0)::int, COALESCE(a.people, 0)::bigint FROM country_registry.country c LEFT JOIN acts a ON a.country = c.id::text LEFT JOIN seen s ON s.country = c.id::text LEFT JOIN paid m ON m.country = c.id::text WHERE c.id::text = ANY($1::text[])`,
		countries, YearOf(p.Ends), rules.Delivered, rules.NotInPlan, p.Starts, p.Ends, zone.String(), rules.Visits, rules.Training)
	if err != nil {
		return nil, fmt.Errorf("regional: reading what happened in a period: %w", err)
	}
	out := map[string]happened{}
	var id string
	var h happened
	_, err = pgx.ForEachRow(rows, []any{&id, &h.Planned, &h.Done, &h.Schools, &h.Confirmed, &h.Paid, &h.VisitsPlanned, &h.Visits, &h.TrainingsPlanned, &h.Trainings, &h.People}, func() error { out[id] = h; return nil })
	return out, err
}

// Write makes one report's sections from the figures as they stand.
func (s *Service) Write(ctx context.Context, st *orgstructure.Structure, region orgstructure.Region, p Period) ([]Section, error) {
	fy := YearOf(p.Ends)
	v := &view{Access: st.Access(auth.Principal{}), ctx: ctx, s: s, region: region, regions: []orgstructure.Region{region}, countries: region.Countries, allowed: region.Countries, today: s.today(), fy: fy, path: Root + "/briefings", query: url.Values{}}
	ids := v.ids()
	during, err := s.inPeriod(ctx, ids, p)
	if err != nil {
		return nil, err
	}
	pulses, err := s.pulses(ctx, ids, fy, v.today)
	if err != nil {
		return nil, err
	}
	purse, err := s.money(ctx, ids, fy)
	if err != nil {
		return nil, err
	}
	purses, err := s.purses(ctx, ids, fy, v.today)
	if err != nil {
		return nil, err
	}
	result, err := s.regionResult(ctx, st, region.ID, fy, v.today)
	if err != nil {
		return nil, err
	}
	goals, err := v.goalStates()
	if err != nil {
		return nil, err
	}
	bands, err := ReadBands(ctx, s.db, region.ID)
	if err != nil {
		return nil, err
	}
	issues, err := v.issues()
	if err != nil {
		return nil, err
	}
	long := p.Kind == "quarterly" || p.Kind == "midyear" || p.Kind == "annual"
	t := together(pulses, v.countries)
	envelope := int64(0)
	for _, m := range purse {
		envelope += m.Envelope
	}
	_, _, used := sums(purse, v.countries)
	pct, due, _, measured := achieved(goals, bands)
	planned, done, grave := 0, 0, 0
	for _, h := range during {
		planned, done = planned+h.Planned, done+h.Done
	}
	for _, x := range issues {
		if x.Grave {
			grave++
		}
	}
	year := "The year so far"
	if _, end := yearDays(fy); v.today.After(end) {
		year = "FY" + fy + " as a whole"
	}
	first := of(done, planned) + " activities planned for these days are done."
	if planned == 0 {
		first = "No activity was planned for these days."
	}
	summary := []string{first,
		fmt.Sprintf(year+": %s of the work is done, and %s was due. %s schools were visited or trained.", percent(t.progress()), percent(t.expected()), of(t.Supported, t.Schools))}
	if measured > 0 {
		summary = append(summary, fmt.Sprintf("Regional priorities stand at %s, and %s was due.", percent(pct), percent(due)))
	}
	if x := t.change(); x != nil {
		summary = append(summary, fmt.Sprintf("The SSA average moved %s in the %s compared.", signed(x), plural(t.Compared, "school", "schools")))
	}
	if used != nil && envelope > 0 {
		summary = append(summary, fmt.Sprintf("%s of the approved budget is paid out.", percent(used)))
	}
	summary = append(summary, fmt.Sprintf("%s open, %s of them serious.", plural(len(issues), "warning is", "warnings are"), count(grave)))
	out := []Section{{Title: "Executive summary", Lines: summary}}

	table := Section{Title: "What was done in these days", Columns: []string{"Country", "Activities planned", "Activities achieved", "Visits planned", "Visits achieved", "Trainings planned", "Trainings achieved", "Teachers and leaders", "Schools reached", "SSAs confirmed", "Paid out"}, Lines: []string{"The percentages are of what was planned for these days."}}
	for _, c := range v.countries {
		if s.elsewhere(c) {
			table.Rows = append(table.Rows, []string{c.Name, "Kept in its own copy"})
			continue
		}
		h := during[c.ID]
		table.Rows = append(table.Rows, []string{c.Name, count(h.Planned), withPart(h.Done, h.Planned), count(h.VisitsPlanned), withPart(h.Visits, h.VisitsPlanned), count(h.TrainingsPlanned), withPart(h.Trainings, h.TrainingsPlanned), big(h.People), count(h.Schools), count(h.Confirmed), money(purse[c.ID].Currency, h.Paid)})
	}
	out = append(out, table)

	if p.Kind != "daily" {
		table = Section{Title: "Achievement against targets", Columns: []string{"Priority", "Target", "Achieved", "Of the target", "Due by now", "Rating"}}
		for _, g := range goals {
			label := "Not measured yet"
			if g.Pct != nil {
				label, _ = bands.Rate(g.Pct)
				if a := g.Against(); a != nil && p.Kind != "annual" {
					label, _ = bands.Rate(a) // against what was due, as the priorities say it
				}
			}
			table.Rows = append(table.Rows, []string{g.Title, strings.TrimSpace(amount(g.Target) + " " + g.Unit), g.actual(), percent(g.Pct), percent(g.Expected), label})
		}
		if len(goals) == 0 {
			table.Lines = []string{"No regional priority is set for the year."}
		}
		out = append(out, table)
		table = Section{Title: "Countries beside each other, " + inside(year), Columns: []string{"Country", "Planning", "Execution", "SSA change", "Priorities", "Budget used", "Status"}}
		for _, c := range v.countries {
			if s.elsewhere(c) {
				table.Rows = append(table.Rows, []string{c.Name, "Kept in its own copy"})
				continue
			}
			w := pulses[c.ID]
			cd, _ := directorResult(result, c)
			text, _, _ := state(w, cd.Against())
			table.Rows = append(table.Rows, []string{c.Name, percent(w.coverage()), percent(w.execution()), signed(w.change()), percent(cd.Pct), percent(purse[c.ID].use()), text})
		}
		out = append(out, table)
		table = Section{Title: "Finance, " + inside(year), Columns: []string{"Country", "Annual budget", "Months approved", "Paid out", "Accounted for", "Not accounted for"}, Lines: []string{"Each country in its own currency. Different currencies are never added."}}
		for _, c := range v.countries {
			if s.elsewhere(c) {
				table.Rows = append(table.Rows, []string{c.Name, "Kept in its own copy"})
				continue
			}
			m, x := purse[c.ID], purses[c.ID]
			annual := "Not approved"
			if x.Annual > 0 {
				annual = money(m.Currency, x.Annual)
			}
			table.Rows = append(table.Rows, []string{c.Name, annual, money(m.Currency, m.Envelope), money(m.Currency, m.Paid), money(m.Currency, m.Accounted), money(m.Currency, x.Owed)})
		}
		out = append(out, table)
	}

	risks := Section{Title: "Risks and problems", Columns: []string{"What", "Who answers for it", "Level"}}
	for _, x := range issues {
		risks.Rows = append(risks.Rows, []string{x.What, answers(x), map[bool]string{true: "Serious", false: "Watch"}[x.Grave]})
	}
	if len(issues) == 0 {
		risks.Lines = []string{"The figures raise no warning."}
	}
	out = append(out, risks)

	gaps, err := ReadGaps(ctx, s.db, `t.region_id::text = $1 AND (g.created_at AT TIME ZONE $4)::date <= $3::date AND (g.outcome IN ('', 'watching') OR (g.settled_at AT TIME ZONE $4)::date BETWEEN $2::date AND $3::date)`, region.ID, p.Starts, p.Ends, zone.String())
	if err != nil {
		return nil, err
	}
	actions := Section{Title: "Follow-ups and corrective actions", Columns: []string{"Problem", "When asked", "Now", "To reach", "Solved?"}}
	keys := []string{}
	for k := range gaps {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		g := gaps[k]
		what, _, _ := strings.Cut(g.Finding, ". ")
		actions.Rows = append(actions.Rows, []string{what, Figure(g.Before, g.Unit), Figure(g.Latest, g.Unit), Figure(g.Wanted, g.Unit), g.solvedCell().GetText()})
	}
	if len(keys) == 0 {
		actions.Lines = []string{"No problem is being followed up."}
	}
	out = append(out, actions)

	if long {
		areas, err := s.areaChanges(ctx, ids, fy)
		if err != nil {
			return nil, err
		}
		table = Section{Title: "School outcomes", Columns: []string{"Area", "Year before", "This year", "Change", "Schools"}, Lines: []string{fmt.Sprintf("On the %s of %s open schools with a confirmed SSA of the same areas in both years. It shows change, not its cause.", count(t.Compared), count(t.Schools))}}
		for _, a := range areas {
			table.Rows = append(table.Rows, []string{areaName(a.Area), decimal2(&a.Before), decimal2(&a.Now), signed(ptr(a.Now - a.Before)), count(a.Schools)})
		}
		out = append(out, table)
	}
	if p.Kind != "daily" && p.Kind != "weekly" {
		stories, _, err := s.stories(ctx, ids, fy, 50)
		if err != nil {
			return nil, err
		}
		told := Section{Title: "Stories of change"}
		for _, x := range stories {
			if x.On != nil && !x.On.Before(p.Starts) && x.On.Before(p.Ends.AddDate(0, 0, 1)) && len(told.Lines) < 5 {
				told.Lines = append(told.Lines, x.Title+" ("+strings.TrimPrefix(x.School+", "+x.Country, ", ")+"): "+x.Words)
			}
		}
		if len(told.Lines) == 0 {
			told.Lines = []string{"No story was accepted in this period."}
		}
		out = append(out, told)
	}
	advice, err := v.advice("")
	if err != nil {
		return nil, err
	}
	asked := Section{Title: "Recommendations from the team"}
	decide := Section{Title: "Decisions that wait for the Vice President"}
	for _, a := range advice {
		if a.At.Before(p.Ends.AddDate(0, 0, 1)) && (a.Status == "open" || !a.At.Before(p.Starts)) {
			asked.Lines = append(asked.Lines, a.AuthorName+": "+a.Title+" ("+strings.ToLower(adviceStates[a.Status][0])+")")
		}
	}
	if len(asked.Lines) == 0 {
		asked.Lines = []string{"None in this period."}
	}
	for _, c := range v.countries {
		if n := purse[c.ID].MonthsWaiting; n > 0 {
			decide.Lines = append(decide.Lines, plural(n, "monthly budget", "monthly budgets")+" of "+c.Name)
		}
		if purses[c.ID].AnnualWaiting > 0 {
			decide.Lines = append(decide.Lines, "The annual budget of "+c.Name)
		}
		if n := purses[c.ID].ReserveAsked; n > 0 {
			decide.Lines = append(decide.Lines, plural(n, "request", "requests")+" to use the reserve of "+c.Name)
		}
	}
	tasks, err := v.readTasks("t.region_id = $1::uuid AND x.status = 'submitted' ORDER BY x.due_date, x.id", region.ID)
	if err != nil {
		return nil, err
	}
	for _, k := range tasks {
		decide.Lines = append(decide.Lines, "The answer of "+k.AssigneeName+" on: "+k.Title)
	}
	if len(decide.Lines) == 0 {
		decide.Lines = []string{"None."}
	}
	return append(out, asked, decide), nil
}

// actual is a priority's achievement in its own unit.
func (g GoalState) actual() string {
	if g.Actual == nil {
		return none
	}
	return amount(*g.Actual)
}

// Briefing is one kept report.
type Briefing struct {
	ID, RegionID string
	Period
	FY, Comment, Status string
	Made                time.Time
	Approved            *time.Time
	Approver            string
	Sections            []Section
}

func (b Briefing) title() string { return Kinds.Label(b.Kind) + " report: " + b.Label() }

const briefingSQL = `SELECT b.id::text, b.region_id::text, b.kind, b.starts_on, b.ends_on, b.fy, b.comment, b.status, b.made_at, b.approved_at, COALESCE(u.name, ''), b.sections FROM org_structure.briefing b LEFT JOIN "user" u ON u.id = b.approved_by WHERE `

// ReadBriefings are kept reports.
func ReadBriefings(ctx context.Context, q orgstructure.Querier, where string, args ...any) ([]Briefing, error) {
	rows, err := q.Query(ctx, briefingSQL+where, args...)
	if err != nil {
		return nil, fmt.Errorf("regional: reading the reports: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Briefing, error) {
		var b Briefing
		var sections []byte
		if err := r.Scan(&b.ID, &b.RegionID, &b.Kind, &b.Starts, &b.Ends, &b.FY, &b.Comment, &b.Status, &b.Made, &b.Approved, &b.Approver, &sections); err != nil {
			return b, err
		}
		return b, json.Unmarshal(sections, &b.Sections)
	})
	if err != nil {
		return nil, fmt.Errorf("regional: reading the reports: %w", err)
	}
	return out, nil
}

// Mine is whether a reader may open a report: its region's leader always, and
// whoever an approved one was sent to.
func (s *Service) mayRead(ctx context.Context, v *view, b Briefing) (bool, error) {
	if v.Leads(b.RegionID) {
		return true, nil
	}
	if b.Status != "approved" {
		return false, nil
	}
	var sent bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM org_structure.briefing_reader WHERE briefing_id::text = $1 AND user_id = $2)`, b.ID, v.Person.UserID).Scan(&sent)
	return sent, err
}

func (v *view) briefings(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) == 1 && args[0] != "" {
		return v.briefing(args[0])
	}
	if len(args) > 1 {
		return nil, pagegate.ErrNotAvailable
	}
	where, params := `b.region_id::text = $1`, []any{v.region.ID}
	about := "Written by the platform when a period ends. Read, comment and approve; only then is one sent."
	if !v.leads() {
		where += ` AND b.status = 'approved' AND EXISTS (SELECT 1 FROM org_structure.briefing_reader r WHERE r.briefing_id = b.id AND r.user_id = $2)`
		params, about = append(params, v.Person.UserID), "The region's reports that were sent to you."
	}
	list, err := ReadBriefings(v.ctx, v.s.db, where+` ORDER BY b.ends_on DESC, b.starts_on DESC, b.kind LIMIT 400`, params...)
	if err != nil {
		return nil, err
	}
	kind, waiting := v.query.Get("kind"), 0
	rows := []*screensv1.PageRow{}
	for _, b := range list {
		if b.Status == "review" {
			waiting++
		}
		if Kinds.Has(kind) && b.Kind != kind || b.Kind == "daily" && kind == "" {
			continue
		}
		text, tone := "To review", "warning"
		if b.Status == "approved" {
			text, tone = "Approved and sent", "success"
		}
		rows = append(rows, row(link(b.title(), v.at(Root+"/briefings/"+b.ID)), cell(when(&b.Ends)), cell(when(&b.Made)), cell(orNone(b.Approver)), badge(text, tone)))
	}
	f := &screensv1.PageFilter{Name: "kind", Label: "Kind", Value: kind, Options: []*screensv1.PageFilterOption{{Label: "Every kind but daily"}}}
	for _, k := range Kinds {
		f.Options = append(f.Options, &screensv1.PageFilterOption{Value: k[0], Label: k[1]})
	}
	h := v.header("Reports", about)
	return v.answer(h, v.filters(false, f), paged("Reports", "None yet. The first is written when a period ends.", []*screensv1.PageColumn{col("Report"), col("Period ends"), col("Written"), col("Approved by"), col("State")}, rows, v.query, "briefings_page")), nil
}

func (v *view) briefing(id string) (*screensv1.GetPageResponse, error) {
	list, err := ReadBriefings(v.ctx, v.s.db, `b.id::text = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, pagegate.ErrNotAvailable
	}
	b := list[0]
	if ok, err := v.s.mayRead(v.ctx, v, b); err != nil {
		return nil, err
	} else if !ok {
		return nil, pagegate.ErrNotAvailable
	}
	region, _ := v.Structure.Region(b.RegionID)
	h := &screensv1.PageHeader{Eyebrow: region.Name, Title: b.title(), Description: "Written on " + when(&b.Made) + ", with the figures as they stood that day.", BackLabel: "Reports", BackHref: v.at(Root + "/briefings")}
	at := Root + "/briefings/" + b.ID
	if b.Status == "approved" {
		h.Badges = []*screensv1.PageBadge{{Text: "Approved", Tone: "success"}}
		h.Description += " Approved by " + b.Approver + " on " + when(b.Approved) + "."
	} else {
		h.Badges = []*screensv1.PageBadge{{Text: "To review", Tone: "warning"}}
		h.Actions = []*screensv1.PageAction{desk.Button("Approve and send", at+"/approve", true), desk.Button("Comment", at+"/comment", false), desk.Button("Read the figures again", at+"/refresh", false)}
	}
	blocks := []*screensv1.PageBlock{}
	if b.Comment != "" {
		blocks = append(blocks, words("The Vice President's comment", []string{b.Comment}))
	}
	for _, s := range b.Sections {
		if len(s.Columns) == 0 {
			blocks = append(blocks, words(s.Title, s.Lines))
			continue
		}
		cols, rows := []*screensv1.PageColumn{}, []*screensv1.PageRow{}
		for i, c := range s.Columns {
			figures := i > 0
			for _, r := range s.Rows {
				figures = figures && (i >= len(r) || numeric(r[i]))
			}
			if figures {
				cols = append(cols, num(c))
			} else {
				cols = append(cols, col(c))
			}
		}
		for _, r := range s.Rows {
			line := row()
			for i := range s.Columns {
				if i < len(r) {
					line.Cells = append(line.Cells, cell(r[i]))
				} else {
					line.Cells = append(line.Cells, cell(none))
				}
			}
			rows = append(rows, line)
		}
		t := table(s.Title, strings.Join(s.Lines, " "), cols, rows)
		if len(rows) > 0 {
			t.GetTable().Footnote = strings.Join(s.Lines, " ")
		}
		blocks = append(blocks, t)
	}
	return v.answer(h, blocks...), nil
}

// numeric is whether a written figure lines up with others under it.
func numeric(s string) bool {
	if s == none {
		return true
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return true
	}
	_, err := strconv.ParseFloat(strings.NewReplacer(",", "", "%", "", "+", "", "(", "", ")", "").Replace(fields[len(fields)-1]), 64)
	return err == nil
}

func words(title string, lines []string) *screensv1.PageBlock {
	items := []*screensv1.PagePanelItem{}
	for _, l := range lines {
		items = append(items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Text{Text: l}})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: title, Items: items}}}
}

// errNoRegion is a region that ended while its report was read.
var errNoRegion = errors.New("regional: this region is not there now")

// Rewrite is a report's sections on today's figures.
func (s *Service) Rewrite(ctx context.Context, b Briefing) ([]Section, error) {
	st, err := orgstructure.Load(ctx, s.db, s.today())
	if err != nil {
		return nil, err
	}
	r, ok := st.Region(b.RegionID)
	if !ok {
		return nil, errNoRegion
	}
	return s.Write(ctx, st, r, b.Period)
}

// inside is a phrase after a comma: "the year so far", but "FY2026" whole.
func inside(s string) string {
	if strings.HasPrefix(s, "FY") {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}
