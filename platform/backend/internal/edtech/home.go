package edtech

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/frontdoor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/todos"
)

// The Regional EdTech Lead's Home, from the whole to the parts: the
// figures, then side by side what waits for them and where they have to be,
// then what holds schools back, and the countries.

// Tasks is a person's To-Do list. The Home shows the same one, so the two can
// never disagree.
type Tasks interface {
	HomeQueue(context.Context, auth.Principal) (todos.Queue, bool, error)
}

const (
	// sideAtMost is how many lines the two lists that stand side by side name,
	// and issuesAtMost how many issues; each list's link has the rest.
	sideAtMost   = 5
	issuesAtMost = 6
	// sideBySide is the layout that sets two cards beside each other where the
	// screen is wide enough (globals.css).
	sideBySide = "home-pair"
)

// Home is /dashboard for whoever leads a region's EdTech.
func (s *Service) Home(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, error) {
	v, err := s.view(ctx, p, page{reads: (*reader).leadsIn}, "/dashboard", query)
	if err != nil {
		return nil, err
	}
	list, err := v.nations()
	if err != nil {
		return nil, err
	}
	mine, own, err := v.waiting()
	if err != nil {
		return nil, err
	}
	dates, err := v.dates(own)
	if err != nil {
		return nil, err
	}
	all := together(list)
	issues, err := v.issueLines(list, all)
	if err != nil {
		return nil, err
	}
	mine.Group, dates.Group = sideBySide, sideBySide
	h := v.header("What needs you today", v.today.Format("Monday 2 January 2006"), desk.Button("Schedule", schedulePage, true))
	out := answer(h, v.six(all), mine, dates, issues, v.countryLines(list, all))
	if out.WebPath == "" {
		out.WebPath = "/dashboard"
	}
	return out, nil
}

// need is one line of what needs the reader.
type need struct {
	what, where, href string
	// first is the one named when several share a line.
	first string
	n     int
	by    string
	day   *time.Time
	late  bool
	// of is how many schools the issue could touch, and ofWhat what they are.
	of     int64
	ofWhat string
	// spread is how many schools each country has, when several have the issue.
	spread  []*screensv1.PageFact
	actions []*screensv1.PageAction
}

// waiting is the reader's own To-Dos: those of one kind on one line, what is late
// first and then the soonest.
func (v *view) waiting() (*screensv1.PageBlock, []need, error) {
	own := []need{}
	if v.s.Tasks != nil {
		q, _, err := v.s.Tasks.HomeQueue(v.ctx, v.p)
		if err != nil {
			return nil, nil, err
		}
		for _, t := range q.Rows {
			day, dated := dueDay(t.DueLabel, v.today)
			late := t.DueTone == "danger" || dated && day.Before(v.today)
			if i := slices.IndexFunc(own, func(n need) bool { return n.what == t.Title }); i >= 0 {
				n := &own[i]
				n.n++
				n.where, n.late, n.href = strconv.Itoa(n.n)+" waiting", n.late || late, "/todos"
				if dated && (n.day == nil || day.Before(*n.day)) {
					n.day, n.by = &day, soonWords(day)
				}
				continue
			}
			// Which one it is comes before the colon, what is wrong after.
			first, _, _ := strings.Cut(cmp.Or(t.Linked, t.Description), ": ")
			n := need{what: t.Title, where: first, first: first, n: 1, by: cmp.Or(t.DueLabel, "No date"), late: late, href: cmp.Or(t.ActionURL, "/todos")}
			if dated {
				n.day, n.by = &day, soonWords(day)
			}
			own = append(own, n)
		}
	}
	slices.SortStableFunc(own, func(a, b need) int {
		return cmp.Or(-cmp.Compare(btoi(a.late), btoi(b.late)), compareDays(a.day, b.day))
	})
	rows := []*screensv1.PageRow{}
	for _, n := range own[:min(len(own), sideAtMost)] {
		by := regional.Cell(n.by)
		if n.late {
			by = regional.Badge(n.by, "danger")
		} else if n.day != nil && n.day.Before(v.today.AddDate(0, 0, 7)) {
			by = regional.Badge(n.by, "warning")
		}
		text := n.what
		if n.where != "" {
			text += ": " + n.where
		}
		row := regional.RowOf(&screensv1.PageCell{Text: text, Href: n.href, Strong: true}, by)
		rows = append(rows, row)
	}
	out := regional.Table("Your to-dos", "Nothing waits for you.", cols("What", "By"), rows)
	out.GetTable().FooterLink = &screensv1.PageLink{Text: "All to-dos", Href: "/todos"}
	return out, own, nil
}

// issueLines is what holds schools back, one line for each kind of issue: how
// many schools of those it could touch, and the next step or what was asked. What nobody was asked about comes first, the most schools leading.
func (v *view) issueLines(list []nation, all *frontdoor.EdTech) (*screensv1.PageBlock, error) {
	found, err := v.exceptions(list, all)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, n := range found[:min(len(found), issuesAtMost)] {
		schools := regional.Cell(regional.None)
		if n.n > 0 {
			schools = regional.Cell(regional.Count(n.n))
			if n.of >= int64(n.n) {
				part := float64(n.n) / float64(n.of)
				schools = &screensv1.PageCell{Text: share(int64(n.n), n.of) + " " + n.ofWhat, Fraction: &part}
			}
		}
		row := regional.RowOf(&screensv1.PageCell{Text: n.what, Href: n.href, Strong: true}, schools)
		row.Details = n.spread
		desk.Act(row, n.actions...)
		rows = append(rows, row)
	}
	out := regional.Table("What holds schools back", "Nothing holds schools back.", cols("Issue", "Schools"), rows)
	out.GetTable().FooterLink = &screensv1.PageLink{Text: "All schools", Href: v.at(schoolsPage)}
	if len(found) > issuesAtMost {
		out.GetTable().FooterLink.Text = "All " + strconv.Itoa(len(found)) + " issues"
		out.GetTable().FooterLink.Href = v.at(countriesPage)
	}
	return out, nil
}

// dueDay reads the day a To-Do is due from its label, which has no year.
func dueDay(label string, today time.Time) (time.Time, bool) {
	if label == "Today" {
		return today, true
	}
	d, err := time.Parse("Jan 2", label)
	if err != nil {
		return time.Time{}, false
	}
	d = d.AddDate(today.Year(), 0, 0)
	switch {
	case d.Before(today.AddDate(0, -6, 0)):
		d = d.AddDate(1, 0, 0)
	case d.After(today.AddDate(0, 6, 0)):
		d = d.AddDate(-1, 0, 0)
	}
	return d, true
}

// soonWords is a day of the next few months, whose year goes without saying.
func soonWords(t time.Time) string { return t.Format("Mon 2 Jan") }

// compareDays puts the earlier day first and what has none last.
func compareDays(a, b *time.Time) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return a.Compare(*b)
}

// exceptions are what is wrong in the countries, one line for each issue. An
// issue somebody was asked about stays until it is put right, after those
// nobody has.
func (v *view) exceptions(list []nation, all *frontdoor.EdTech) ([]need, error) {
	open, err := readFollowed(v.ctx, v.s.db, `t.country_id::text = ANY($1) AND t.suggestion_key LIKE 'issue:%' AND x.status NOT IN ('verified', 'cancelled') ORDER BY x.due_date, x.id`, v.ids())
	if err != nil {
		return nil, err
	}
	fresh, handled := []need{}, []need{}
	for _, n := range list {
		if n.Figures == nil {
			fresh = append(fresh, need{what: "No figures received from " + n.Name, actions: []*screensv1.PageAction{desk.Button("Schedule a call", callPath(n.place, "No EdTech figures received"), false)}})
		}
	}
	for _, x := range issues {
		in := []nation{}
		sum := int64(0)
		for _, n := range list {
			if n.Figures != nil && n.Figures.Issues[x.Code] > 0 {
				in, sum = append(in, n), sum+n.Figures.Issues[x.Code]
			}
		}
		if len(in) == 0 {
			continue
		}
		row := need{what: x.Title, n: int(sum), href: v.at(schoolsPage, "issue", x.Code)}
		row.of, row.ofWhat = x.outOf(all)
		if len(in) > 1 {
			for _, n := range in {
				row.spread = append(row.spread, &screensv1.PageFact{Label: n.Name, Value: big(n.Figures.Issues[x.Code]), Href: v.at(schoolsPage, "issue", x.Code, "country", n.Code)})
			}
		}
		asked := slices.DeleteFunc(slices.Clone(open), func(f followed) bool { is, _ := f.issue(); return is.Code != x.Code })
		waits := slices.DeleteFunc(slices.Clone(in), func(n nation) bool {
			return slices.ContainsFunc(asked, func(f followed) bool { return f.Country == n.ID })
		})
		if len(waits) == 0 {
			f := asked[0]
			says := "Asked, due " + f.Due.Format("2 Jan")
			switch {
			case f.Status == "submitted":
				says = "Read the answer"
			case f.Due.Before(v.today):
				says = "Asked, late since " + f.Due.Format("2 Jan")
			}
			row.actions = []*screensv1.PageAction{desk.Button(says, asksPage+"/"+f.ID, false)}
			handled = append(handled, row)
			continue
		}
		if len(in) == 1 {
			row.actions = v.follow(x, in[0])
		} else {
			row.actions = []*screensv1.PageAction{desk.Button("See countries", v.at(countriesPage), false)}
		}
		fresh = append(fresh, row)
	}
	most := func(a, b need) int {
		// A country without figures has no number and leads.
		return cmp.Or(cmp.Compare(btoi(b.n == 0), btoi(a.n == 0)), cmp.Compare(b.n, a.n))
	}
	slices.SortStableFunc(fresh, most)
	slices.SortStableFunc(handled, most)
	return append(fresh, handled...), nil
}

// callPath schedules a meeting with a country about something.
func callPath(p place, about string) string {
	q := url.Values{"kind": {"meeting"}, "country": {p.ID}, "title": {short("Call with "+p.Name+": "+lower1(about), 120)}}
	return schedulePage + "?" + q.Encode()
}

func (v *view) countryLines(list []nation, all *frontdoor.EdTech) *screensv1.PageBlock {
	labels := []string{"Country", "#Schools reached"}
	for _, k := range programs {
		labels = append(labels, "#"+k.Short)
	}
	labels = append(labels, "#Using it", "Behind on", "Figures")
	rows := []*screensv1.PageRow{}
	line := func(name *screensv1.PageCell, x *frontdoor.EdTech, behindOn, standing string) {
		cells := []*screensv1.PageCell{name}
		if x == nil {
			for range len(programs) + 2 {
				cells = append(cells, regional.Cell(regional.None))
			}
		} else {
			cells = append(cells, regional.Cell(share(x.AssignedReached, x.Assigned)))
			for _, k := range programs {
				done := regional.None
				if n, ok := numberOf(x, k.Priority); ok {
					done = share(n.Done, n.Target)
				} else if p, runs := program(x, k.Code); runs {
					done = big(p.Completed)
				}
				cells = append(cells, regional.Cell(done))
			}
			cells = append(cells, regional.Cell(share(x.Using, x.Equipped)))
		}
		rows = append(rows, regional.RowOf(append(cells, regional.Cell(behindOn), regional.Cell(standing))...))
	}
	for _, n := range list {
		behindOn := regional.None
		if n.Figures != nil {
			behindOn = cmp.Or(join(behind(n.Figures)), "Nothing")
		}
		line(regional.Link(n.Name, v.at("/dashboard", "country", n.Code)), n.Figures, behindOn, n.Standing)
	}
	if len(list) > 1 {
		line(&screensv1.PageCell{Text: "All countries", Strong: true}, all, regional.None, regional.None)
	}
	t := regional.Table("Countries", "No country to show.", cols(labels...), rows)
	t.GetTable().FooterLink = &screensv1.PageLink{Text: "All figures by country", Href: v.at(countriesPage)}
	note := "Schools reached is of the schools CCEOs and Program Leads assigned for EdTech. Each program shows what was done of the year's target. Using it is of the schools with devices."
	if s := absent(list); s != "" {
		note += " " + s
	}
	t.GetTable().Footnote = note
	return t
}

// dates are the next days the reader has to be somewhere or hand something in.
func (v *view) dates(mine []need) (*screensv1.PageBlock, error) {
	type date struct {
		What, Kind, Href string
		At               time.Time
		Timed            bool
	}
	list, err := rowsOf[date](v.ctx, v.s.db, "reading the next dates", `SELECT s.title, 'Meeting or visit', '`+regional.Root+`/meetings/' || s.id, s.starts_at, true FROM org_structure.online_session s WHERE s.status = 'planned' AND s.starts_at >= $2 AND s.origin = ''
  AND (s.owner_user_id = $1 OR EXISTS (SELECT 1 FROM org_structure.meeting_person m WHERE m.session_id = s.id AND m.user_id = $1))
 UNION ALL SELECT 'EdTech review, ' || c.name, 'Country review', '`+Root+`/reviews/' || r.id, r.meeting_on::timestamptz, false FROM edtech.review r JOIN unnest($3::text[], $4::text[]) c(id, name) ON c.id = r.country_id::text WHERE r.status = 'planned' AND r.meeting_on >= $5::date
 UNION ALL SELECT m.title, 'Milestone', '`+Root+`/strategy?tab=milestones', m.due_on::timestamptz, false FROM edtech.milestone m WHERE m.owner_user_id = $1 AND m.done_at IS NULL AND m.due_on >= $5::date
 UNION ALL SELECT x.title, 'Answer to a follow-up', '`+asksPage+`/' || x.id, x.due_date::timestamptz, false FROM hr_extra_assignment x JOIN edtech.task t ON t.assignment_id = x.id WHERE x.assigner_id = $1 AND x.status IN ('assigned', 'acknowledged', 'in_progress', 'returned') AND x.due_date >= $5::date
 ORDER BY 4 LIMIT 20`, v.p.UserID, v.now, v.ids(), namesIn(v.countries), v.today)
	if err != nil {
		return nil, err
	}
	for _, g := range v.leading() {
		since, ok := v.ledSince(g.ID)
		if !ok {
			continue
		}
		made, err := readDocuments(v.ctx, v.s.db, `d.kind = 'report' AND d.region_id = $1::uuid AND d.fy = $2 AND d.status NOT IN ('draft', 'returned')`, g.ID, fiscal(v.today))
		if err != nil {
			return nil, err
		}
		for _, x := range owed(fiscal(v.today), since, v.today) {
			if !x.By.Before(v.today) && !slices.ContainsFunc(made, x.is) {
				list = append(list, date{x.Title, "Report due", Root + "/reports", x.By, false})
			}
		}
	}
	// Only the next three months, and not what the to-dos beside it already name.
	list = slices.DeleteFunc(list, func(d date) bool {
		return d.At.After(v.today.AddDate(0, 3, 0)) || slices.ContainsFunc(mine, func(n need) bool { return n.n == 1 && n.first == d.What })
	})
	slices.SortStableFunc(list, func(a, b date) int { return a.At.Compare(b.At) })
	rows := []*screensv1.PageRow{}
	for _, d := range list[:min(len(list), sideAtMost)] {
		day := soonWords(d.At)
		if d.Timed {
			day = d.At.In(homecountry.Zone()).Format("2 Jan, 15:04")
		}
		rows = append(rows, regional.RowOf(regional.Link(d.What, d.Href), regional.Cell(day)))
	}
	t := regional.Table("Your next dates", "Nothing is planned. Use Schedule to plan a visit or a meeting.", cols("What", "When"), rows)
	t.GetTable().FooterLink = &screensv1.PageLink{Text: "Calendar", Href: "/calendar"}
	return t, nil
}

func namesIn(list []place) []string {
	out := make([]string, len(list))
	for i, p := range list {
		out[i] = p.Name
	}
	return out
}

// results and quality are the region's outcomes and what is missing from its
// records, each a page of its own.
func (v *view) resultsPage(args []string) (*screensv1.GetPageResponse, error) {
	return v.alone(args, "Results", "Reach, access, capacity, use and what stayed.", v.resultsTab)
}

func (v *view) qualityPage(args []string) (*screensv1.GetPageResponse, error) {
	return v.alone(args, "Data Quality", "Records that are missing something, and who puts them right.", v.qualityTab)
}

func (v *view) alone(args []string, title, about string, build func() ([]*screensv1.PageBlock, error)) (*screensv1.GetPageResponse, error) {
	if len(args) > 0 {
		return nil, pagegate.ErrNotAvailable
	}
	blocks, err := build()
	if err != nil {
		return nil, err
	}
	return answer(v.header(title, about), append([]*screensv1.PageBlock{v.filters()}, append(blocks, v.apart())...)...), nil
}

// leadsAlone is whether someone's regional work is EdTech and nothing else.
func leadsAlone(a *orgstructure.Access) bool {
	return len(a.Held) > 0 && !slices.ContainsFunc(a.Held, func(x orgstructure.Appointment) bool { return x.Position.Key != orgstructure.RETL })
}

// LeadsAlone is whether a person has the Regional EdTech Lead's own menu and
// Home: that is their role, and their one regional position.
func (s *Service) LeadsAlone(ctx context.Context, p auth.Principal) (bool, error) {
	if p.InActingAppointment || p.ActiveRole != roleLead {
		return false, nil
	}
	r, err := open(ctx, s.db, p, s.region.Today())
	if err != nil {
		return false, err
	}
	return leadsAlone(r.Access), nil
}

const roleLead = "RegionalEducationTechnologyLead"
