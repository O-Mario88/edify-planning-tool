package edtech

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/frontdoor"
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

// is whether a document is the report of this period.
func (d due) is(x document) bool {
	return x.Period == d.Period && x.From != nil && x.From.Equal(d.From)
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
		// A week that hands in a monthly report says it all there.
		monthly := slices.ContainsFunc(out, func(d due) bool { return d.Period == "monthly" && !d.By.Before(monday) && !d.By.After(friday) })
		if !monthly && friday.After(today.AddDate(0, 0, -28)) {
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
	nations, err := s.nations(ctx, countries, d.FY, today)
	if err != nil {
		return nil, err
	}
	all := together(nations)
	f := frozen{Day: dayWords(today)}
	for _, x := range sixOf(all, d.FY, func(string, ...string) string { return "" }) {
		f.Metrics = append(f.Metrics, [3]string{x.Label, x.Value, x.Helper})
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
		row, any := []string{w[1]}, false
		for _, c := range countries {
			if !s.region.Kept(c.Country) {
				// It sends the year's totals and not each day's.
				row = append(row, "In its own report")
				continue
			}
			n := 0
			for _, x := range counted {
				if x.Priority == w[0] && x.Country == c.ID && !x.Day.Before(*d.From) && !x.Day.After(*d.To) {
					n++
				}
			}
			row, any = append(row, regional.Count(n)), any || n > 0
		}
		// What did not happen is not listed, which keeps the report to a page.
		if any {
			period.Rows = append(period.Rows, row)
		}
	}
	if len(period.Rows) == 0 {
		row := []string{"Nothing was confirmed in this period"}
		for range countries {
			row = append(row, regional.None)
		}
		period.Rows = append(period.Rows, row)
	}
	online, err := s.reportOnline(ctx, countries, d.FY)
	if err != nil {
		return nil, err
	}
	money, err := s.reportMoney(ctx, countries, d.FY, today)
	if err != nil {
		return nil, err
	}
	asks, err := s.reportAsks(ctx, countries, *d.From, *d.To)
	if err != nil {
		return nil, err
	}
	f.Tables = []kept{period, reportPrograms(all), reportCountries(nations), money, online, asks}
	if d.Period == "quarterly" || d.Period == "annual" {
		more, err := s.picture(ctx, countries, d.FY, today)
		if err != nil {
			return nil, err
		}
		f.Tables = append(f.Tables, more.Tables...)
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
	type owing struct {
		by  time.Time
		row *screensv1.PageRow
	}
	waits := []owing{}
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
			cells := []*screensv1.PageCell{title, regional.Cell(dayWords(x.By)), regional.Badge(state, tone)}
			if len(v.regionsOf()) > 1 {
				cells = append(cells, regional.Cell(r.Name))
			}
			row := regional.RowOf(cells...)
			if i < 0 && v.May(r.ID, orgstructure.EdTechManage) {
				desk.Act(row, desk.Button("Write", Root+"/reports/new?region="+r.ID+"&fy="+v.fy+"&period="+x.key(), false))
			} else if title.Href != "" {
				desk.Act(row, &screensv1.PageAction{Key: "button", Label: "Continue", Enabled: true, Href: title.Href})
			}
			waits = append(waits, owing{x.By, row})
		}
	}
	if v.tab == "submitted" {
		return answer(h, v.filters(), regional.Paged("Submitted", "No report submitted this year yet.", cols("Report", "Region", "Submitted", "On time", "State"), rows, v.query, "reports_page")), nil
	}
	slices.SortStableFunc(waits, func(a, b owing) int { return a.by.Compare(b.by) })
	for _, w := range waits {
		rows = append(rows, w.row)
	}
	labels := []string{"Report", "Due", "State"}
	if len(v.regionsOf()) > 1 {
		labels = append(labels, "Region")
	}
	return answer(h, v.filters(), regional.Paged("Due", "Nothing is due.", cols(labels...), rows, v.query, "due_page")), nil
}

// A weekly or monthly report is one page: the six figures, what was confirmed,
// the programs, the countries, the money and what was asked. A quarter and a
// year add the plans, the vendors and the core schools behind.

func reportPrograms(all *frontdoor.EdTech) kept {
	t := kept{Title: "Training programs this year", Columns: []string{"Program", "Target", "Submitted", "Accepted", "Assigned", "Scheduled", "Completed", "Followed up", "Using it"}, Rows: [][]string{}}
	for _, k := range programs {
		target := "Not set"
		if n, ok := numberOf(all, k.Priority); ok {
			target = big(n.Target)
		}
		row := []string{k.Title, target}
		p, runs := program(all, k.Code)
		for _, n := range []int64{p.Submitted, p.Accepted, p.Assigned, p.Scheduled, p.Completed, p.Followed, p.Using} {
			if !runs {
				row = append(row, regional.None)
				continue
			}
			row = append(row, big(n))
		}
		t.Rows = append(t.Rows, row)
	}
	return t
}

func reportCountries(list []nation) kept {
	t := kept{Title: "Countries", Columns: []string{"Country", "Assigned schools reached", "Using it, of those with devices", "Core with the full minimum", "Behind on", "Figures"}, Rows: [][]string{}}
	for _, n := range list {
		x := n.Figures
		if x == nil {
			t.Rows = append(t.Rows, []string{n.Name, regional.None, regional.None, regional.None, regional.None, n.Standing})
			continue
		}
		t.Rows = append(t.Rows, []string{n.Name, share(x.AssignedReached, x.Assigned), share(x.Using, x.Equipped), share(x.CoreFull, x.CoreAssigned), cmp.Or(join(behind(x)), "Nothing"), n.Standing})
	}
	return t
}

// reportMoney is the year's technology money, each country in its own.
func (s *Service) reportMoney(ctx context.Context, countries []place, fy string, today time.Time) (kept, error) {
	t := kept{Title: "Technology paid for this year", Columns: []string{"Country", "EdTech loans", "Lent", "Own money and other sources", "Lent in all years"}, Rows: [][]string{}}
	list, err := s.paidFor(ctx, countries, fy, today)
	for _, x := range list {
		t.Rows = append(t.Rows, []string{x.Country, regional.Count(x.Loans), regional.MoneyOf(x.Currency, x.Lent), regional.MoneyOf(x.Currency, x.Own), regional.MoneyOf(x.Currency, x.LentEver)})
	}
	return t, err
}

// reportOnline is the year's online learning of teachers, in totals: the rest
// is the Teacher Online Learning Manager's.
func (s *Service) reportOnline(ctx context.Context, countries []place, fy string) (kept, error) {
	t := kept{Title: "Teacher online learning this year", Columns: []string{"Country", "Sessions held", "Teachers", "Completed"}, Rows: [][]string{}}
	by, err := s.region.OnlineByCountry(ctx, idsOf(countries), fy)
	if err != nil {
		return t, err
	}
	for _, p := range countries {
		x, ok := by[p.ID]
		if !ok && !s.region.Kept(p.Country) {
			t.Rows = append(t.Rows, []string{p.Name, regional.None, regional.None, regional.None})
			continue
		}
		t.Rows = append(t.Rows, []string{p.Name, regional.Count(x.Held), regional.Count(x.Teachers), regional.Count(x.Completed)})
	}
	return t, nil
}

// reportAsks is what was asked of the countries in the period and answered.
func (s *Service) reportAsks(ctx context.Context, countries []place, from, to time.Time) (kept, error) {
	t := kept{Title: "Follow-ups in the period", Columns: []string{"Country", "Sent", "Settled", "Still open"}, Rows: [][]string{}}
	type sums struct {
		Country             string
		Sent, Settled, Open int
	}
	list, err := rowsOf[sums](ctx, s.db, "counting the follow-ups", `SELECT t.country_id::text, count(*) FILTER (WHERE x.created_at::date BETWEEN $2 AND $3)::int, count(*) FILTER (WHERE x.status = 'verified' AND x.verified_at::date BETWEEN $2 AND $3)::int, count(*) FILTER (WHERE x.status NOT IN ('verified', 'cancelled'))::int
 FROM edtech.task t JOIN hr_extra_assignment x ON x.id = t.assignment_id WHERE t.country_id::text = ANY($1) GROUP BY 1`, idsOf(countries), from, to)
	if err != nil {
		return t, err
	}
	for _, p := range countries {
		if i := slices.IndexFunc(list, func(x sums) bool { return x.Country == p.ID }); i >= 0 {
			t.Rows = append(t.Rows, []string{p.Name, regional.Count(list[i].Sent), regional.Count(list[i].Settled), regional.Count(list[i].Open)})
		}
	}
	return t, nil
}
