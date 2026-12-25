package edtech

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// The Regional EdTech Lead reports to the RVP every week, month, quarter
// and year. The platform fills in the figures and the Lead writes what they
// mean; submitting keeps the figures as they stood.

// due is one report that a region owes.
type due struct {
	Period, Title string
	From, To, By  time.Time
}

func (d due) key() string { return d.Period + "/" + d.From.Format(time.DateOnly) }

// workday is the nth weekday from a day on.
func workday(from time.Time, n int) time.Time {
	for d := from; ; d = d.AddDate(0, 0, 1) {
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			if n--; n == 0 {
				return d
			}
		}
	}
}

// owed are a year's reports whose period has begun, newest first, from the
// day the region had a lead.
func owed(fy string, since, today time.Time) []due {
	first, last := regional.YearDays(fy)
	out := []due{}
	add := func(d due) {
		if !d.From.After(today) && !d.To.Before(since) {
			out = append(out, d)
		}
	}
	for m := first; m.Before(last); m = m.AddDate(0, 1, 0) {
		end := m.AddDate(0, 1, -1)
		add(due{"monthly", "Monthly report, " + m.Format("January 2006"), m, end, workday(end.AddDate(0, 0, 1), 2)})
	}
	for q := 1; q <= 4; q++ {
		a, b := regional.QuarterDays(fy, q)
		name := "Quarterly report, Q" + strconv.Itoa(q) + " FY" + fy
		if q == 2 {
			name = "Mid-year review, Q2 FY" + fy
		}
		add(due{"quarterly", name, a, b, workday(b.AddDate(0, 0, 1), 5)})
	}
	add(due{"annual", "Annual report, FY" + fy, first, last, workday(last.AddDate(0, 0, 1), 10)})
	monday := first.AddDate(0, 0, (8-int(first.Weekday()))%7)
	for ; !monday.After(last); monday = monday.AddDate(0, 0, 7) {
		friday := monday.AddDate(0, 0, 4)
		// The weeks behind the last four are in the monthly reports.
		if friday.After(today.AddDate(0, 0, -28)) {
			add(due{"weekly", "Weekly report, " + monday.Format("2 Jan") + " to " + dayWords(friday), monday, friday, friday})
		}
	}
	slices.SortStableFunc(out, func(a, b due) int { return b.By.Compare(a.By) })
	return out
}

// ledSince is the first day the region had a Regional EdTech Lead.
func (r *reader) ledSince(region string) (time.Time, bool) {
	var first time.Time
	for _, a := range r.Structure.Appointments {
		if a.RegionID == region && a.Position.Key == orgstructure.RETL && (first.IsZero() || a.StartsOn.Before(first)) {
			first = a.StartsOn
		}
	}
	return first, !first.IsZero()
}

func newReport(c *call) (*sheet, error) {
	r, err := c.itsRegion()
	if err != nil {
		return nil, err
	}
	since, ok := c.who.ledSince(r.ID)
	if !ok {
		return nil, closed()
	}
	list := owed(c.year(), since, c.Today())
	i := slices.IndexFunc(list, func(d due) bool { return d.key() == c.Query.Get("period") })
	if i < 0 {
		return nil, desk.Refuse("Choose a report from the list of those due.")
	}
	x := list[i]
	d := document{Kind: reportKind, Region: r.ID, FY: c.year(), Title: x.Title, Period: x.Period, From: &x.From, To: &x.To, Due: &x.By}
	made, err := readDocuments(c, c.Q, `d.kind = 'report' AND d.region_id = $1::uuid AND d.fy = $2 AND d.period = $3 AND d.period_start = $4`, r.ID, d.FY, d.Period, x.From)
	if err != nil {
		return nil, err
	}
	if len(made) > 0 {
		return nil, desk.Refuse("This report is already started.")
	}
	return &sheet{title: "Write the report", sub: x.Title, submit: "Save draft", about: d, in: writing(d), above: []*desk.Item{desk.Line("The figures fill themselves in. They are kept as they stand on the day you submit.")}}, nil
}

func saveReport(c *call, f *sheet) (desk.Answer, error) {
	d := f.about.(document)
	text := map[string]string{}
	for _, p := range parts[d.Kind] {
		text[p.key] = c.text(p.key)
	}
	id, err := c.makeDocument(d, text)
	return done("Draft saved.", Root+"/documents/"+id), err
}

// freeze is what a report holds: the region's figures on the day, and what
// was confirmed in its own period.
func (s *Service) freeze(ctx context.Context, d document, today time.Time) ([]byte, error) {
	structure, err := orgstructure.Load(ctx, s.db, today)
	if err != nil {
		return nil, err
	}
	region, ok := structure.Region(d.Region)
	if !ok || d.From == nil || d.To == nil {
		return nil, fmt.Errorf("edtech: a report without its region or period: %s", d.ID)
	}
	countries := []place{}
	for _, c := range region.Countries {
		countries = append(countries, place{c, region})
	}
	f, err := s.picture(ctx, countries, d.FY, today)
	if err != nil {
		return nil, err
	}
	counted, err := s.region.Accepted(ctx, idsOf(countries), d.FY, today)
	if err != nil {
		return nil, err
	}
	period := kept{Title: "Confirmed in the period", Columns: []string{"What"}, Rows: [][]string{}}
	for _, c := range countries {
		period.Columns = append(period.Columns, c.Name)
	}
	what := [][2]string{}
	for _, p := range regional.EdTechPriorities {
		what = append(what, [2]string{p.Code, p.Title})
	}
	for _, w := range append(what, [2]string{regional.ChecksDone, "Schools whose equipment was checked"}, [2]string{regional.ObservationsDone, "Schools whose teachers were observed"}) {
		row := []string{w[1]}
		for _, c := range countries {
			n := 0
			for _, x := range counted {
				if x.Priority == w[0] && x.Country == c.ID && !x.Day.Before(*d.From) && !x.Day.After(*d.To) {
					n++
				}
			}
			row = append(row, regional.Count(n))
		}
		period.Rows = append(period.Rows, row)
	}
	f.Tables = append([]kept{period}, f.Tables...)
	if d.Period == "quarterly" || d.Period == "annual" {
		t, err := s.kept(ctx, "Vendors", []string{"Vendor", "Solutions", "Active agreements", "Deliveries rated"}, `SELECT ARRAY[v.name, (SELECT count(*) FROM edtech.solution s WHERE s.vendor_id = v.id AND s.active)::text, (SELECT count(*) FROM edtech.agreement a WHERE a.vendor_id = v.id AND a.status = 'active')::text, (SELECT count(*) FROM edtech.rating r WHERE r.vendor_id = v.id)::text]
 FROM edtech.vendor v WHERE v.region_id = $1::uuid AND v.active ORDER BY v.name`, d.Region)
		if err != nil {
			return nil, err
		}
		f.Tables = append(f.Tables, t)
	}
	if d.Period == "annual" {
		t, err := s.kept(ctx, "Approved stories", []string{"Story", "School", "Told on"}, `SELECT ARRAY[t.title, s.name, to_char(t.told_on, 'DD Mon YYYY')] FROM edtech.story t JOIN school s ON s.id = t.school_id WHERE t.region_id = $1::uuid AND t.status = 'approved' AND t.told_on BETWEEN $2 AND $3 ORDER BY t.told_on, t.id`, d.Region, d.From, d.To)
		if err != nil {
			return nil, err
		}
		f.Tables = append(f.Tables, t)
	}
	return json.Marshal(f)
}

func (s *Service) kept(ctx context.Context, title string, columns []string, sql string, args ...any) (kept, error) {
	t := kept{Title: title, Columns: columns, Rows: [][]string{}}
	rows, err := s.db.Query(ctx, sql, args...)
	if err != nil {
		return t, fail("reading a report's figures", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[[]string])
	if err != nil {
		return t, fail("reading a report's figures", err)
	}
	t.Rows = append(t.Rows, list...)
	return t, nil
}

func (v *view) reports([]string) (*screensv1.GetPageResponse, error) {
	h := v.header("EdTech Reports", "What the Regional EdTech Lead reports to the Regional Vice President. The figures are kept as they stood when each was submitted.")
	rows := []*screensv1.PageRow{}
	for _, r := range v.regionsOf() {
		made, err := readDocuments(v.ctx, v.s.db, `d.kind = 'report' AND d.region_id = $1::uuid AND d.fy = $2 ORDER BY d.period_start DESC, d.version DESC`, r.ID, v.fy)
		if err != nil {
			return nil, err
		}
		if v.tab == "submitted" {
			for _, d := range made {
				if d.Submitted == nil || !v.sees(d) {
					continue
				}
				state, tone := d.state()
				late := regional.None
				if d.Due != nil && d.Submitted.After(d.Due.AddDate(0, 0, 1)) {
					late = "After its day"
				}
				rows = append(rows, regional.RowOf(regional.Link(d.Title, d.page()), regional.Cell(r.Name), regional.Cell(regional.When(d.Submitted)), regional.Cell(late), regional.Badge(state, tone)))
			}
			continue
		}
		since, ok := v.ledSince(r.ID)
		if !ok {
			continue
		}
		for _, x := range owed(v.fy, since, v.today) {
			i := slices.IndexFunc(made, func(d document) bool { return d.Period == x.Period && d.From != nil && d.From.Equal(x.From) })
			if i >= 0 && !made[i].open() {
				continue
			}
			state, tone := "Not started", "neutral"
			title := &screensv1.PageCell{Text: x.Title, Strong: true}
			if i >= 0 {
				state, tone = made[i].state()
				if v.sees(made[i]) {
					title.Href = made[i].page()
				}
			}
			if x.By.Before(v.today) {
				state, tone = "Overdue", "danger"
			}
			row := regional.RowOf(title, regional.Cell(r.Name), regional.Cell(dayWords(x.By)), regional.Badge(state, tone))
			if i < 0 && v.May(r.ID, orgstructure.EdTechManage) {
				desk.Act(row, desk.Menu("Write it", Root+"/reports/new?region="+r.ID+"&fy="+v.fy+"&period="+x.key()))
			}
			rows = append(rows, row)
		}
	}
	if v.tab == "submitted" {
		return answer(h, v.filters(), regional.Paged("Submitted", "No report submitted this year yet.", cols("Report", "Region", "Submitted", "On time", "State"), rows, v.query, "reports_page")), nil
	}
	return answer(h, v.filters(), regional.Paged("Due", "Nothing is due.", cols("Report", "Region", "Due", "State"), rows, v.query, "due_page")), nil
}
