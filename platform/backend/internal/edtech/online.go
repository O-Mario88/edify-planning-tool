package edtech

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// The Online Learning Platform
// (docs/migration/196-edtech-follow-up-and-online.md). Its use is what the
// Project Coordinator reads off the platform and types once a month, for all
// schools on one form. A month nobody typed is not entered, never zero.

const (
	// activeDays is how recent a use counts as active.
	activeDays = 30
	// idleDays without an active learner put a school on the coordinator's
	// list.
	idleDays = 60
	// platformRows is how many schools one form holds.
	platformRows = 40
)

// figure is a school's month on the platform.
type figure struct {
	ID, Project, School                              string
	Month                                            time.Time
	FY                                               string
	Registered, Activated, Active, Teachers, Courses int
	LastUsed                                         *time.Time
	Status, By, Reason                               string
}

const figureSQL = `SELECT id::text, project_id, school_id, month::timestamptz, fy, registered, activated, active, teachers, courses, last_used::timestamptz, status, entered_by, return_reason FROM edtech.online_figure WHERE `

// figuresOf are the programs' months by project and school, oldest first.
func figuresOf(ctx context.Context, q orgstructure.Querier, projects []string) (map[string][]figure, error) {
	list, err := rowsOf[figure](ctx, q, "reading the online learning figures", figureSQL+`project_id = ANY($1) ORDER BY month`, projects)
	if err != nil {
		return nil, err
	}
	out := map[string][]figure{}
	for _, f := range list {
		out[f.Project+"|"+f.School] = append(out[f.Project+"|"+f.School], f)
	}
	return out, nil
}

func monthOf(day time.Time) time.Time {
	return time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// end is the last day of a month, today at most.
func monthEnd(month, today time.Time) time.Time {
	if last := month.AddDate(0, 1, -1); last.Before(today) {
		return last
	}
	return today
}

func monthWords(month time.Time) string { return month.Format("January 2006") }

// onlineSteps are how far a school has come on the platform; before the
// first of them it is at the program's own step.
var onlineSteps = []string{"", "Started", "Accounts active", "In regular use"}

// onlineStep is worked out from the training and the last months entered.
// Regular use is two months running with active learners.
func onlineStep(m member, list []figure, today time.Time) string {
	n := len(list)
	switch {
	case n >= 2 && list[n-1].Active > 0 && list[n-2].Active > 0 && list[n-2].Month.Equal(list[n-1].Month.AddDate(0, -1, 0)) && !list[n-1].Month.Before(monthOf(today).AddDate(0, -2, 0)):
		return onlineSteps[3]
	case slices.ContainsFunc(list, func(f figure) bool { return f.Activated > 0 }):
		return onlineSteps[2]
	case m.Delivered || m.Verified != "" || slices.ContainsFunc(list, func(f figure) bool { return f.Registered > 0 }):
		return onlineSteps[1]
	}
	return ""
}

// metByFigures is the platform's look: the first is a month with active
// learners that Impact Assessment confirmed, the second a month with active
// learners once half a year is nearly over.
func (l *look) metByFigures(list []figure, today time.Time) {
	for _, f := range list {
		day := monthEnd(f.Month, today)
		if f.Active == 0 || day.Before(l.Trained) {
			continue
		}
		if l.Round == 2 {
			if !day.Before(l.Due.AddDate(0, 0, -dueSoon)) {
				l.State, l.DoneOn = lookDone, &day
				return
			}
			continue
		}
		switch f.Status {
		case "confirmed":
			l.State, l.DoneOn = lookDone, &day
			return
		case "pending":
			l.State, l.DoneOn = lookWaiting, &day
		}
	}
}

// idleSince is the day a school was last used, when that is too long ago.
// A school with nothing entered is not idle: nobody knows.
func idleSince(m member, list []figure, today time.Time) (*time.Time, bool) {
	if len(list) == 0 {
		return nil, false
	}
	last := list[len(list)-1]
	if last.Active > 0 && last.LastUsed != nil && last.LastUsed.After(today.AddDate(0, 0, -idleDays)) {
		return nil, false
	}
	var since *time.Time
	for _, f := range list {
		if f.Active > 0 && f.LastUsed != nil {
			since = f.LastUsed
		}
	}
	from := since
	if from == nil {
		from = m.VerifiedOn
		if from == nil {
			from = &list[0].Month
		}
	}
	return since, !from.After(today.AddDate(0, 0, -idleDays))
}

func onlinePath(what, project, month string) string {
	q := url.Values{"project": {project}}
	if month != "" {
		q.Set("month", month)
	}
	return programsPage + "/online/" + what + "?" + q.Encode()
}

func onlineForms() []act {
	return []act{
		{"/programs/online/month", monthForm, saveMonth},
		{"/programs/online/confirm", confirmMonthForm, saveConfirmMonth},
	}
}

// ── Typing a month ──────────────────────────────────────────────────────────

type typing struct {
	program running
	month   time.Time
	members []member
	now     map[string]figure
	report  string
}

var figureFields = []struct{ name, label string }{{"registered", "Registered"}, {"activated", "Activated"}, {"active", "Active learners"}, {"teachers", "Teachers active"}, {"courses", "Courses completed"}, {"last", "Last used"}}

func (f figure) of(name string) string {
	switch name {
	case "registered":
		return strconv.Itoa(f.Registered)
	case "activated":
		return strconv.Itoa(f.Activated)
	case "active":
		return strconv.Itoa(f.Active)
	case "teachers":
		return strconv.Itoa(f.Teachers)
	case "courses":
		return strconv.Itoa(f.Courses)
	}
	return iso(f.LastUsed)
}

// theMonth is the program and the month a form is about: the one asked for,
// or the last whole month.
func (c *call) theMonth(may func(country string) bool) (running, time.Time, error) {
	month := monthOf(c.Today()).AddDate(0, -1, 0)
	if asked := c.Query.Get("month"); asked != "" {
		day, err := time.Parse("2006-01", asked)
		if err != nil || day.After(c.Today()) || day.Before(monthOf(c.Today()).AddDate(-1, 0, 0)) {
			return running{}, month, desk.Refuse("Choose a month of the last twelve.")
		}
		month = day
	}
	home := c.who.home.ID
	if home == "" || !may(home) {
		return running{}, month, closed()
	}
	list, err := readPrograms(c, c.Q, []string{home})
	if err != nil {
		return running{}, month, err
	}
	i := slices.IndexFunc(list, func(p running) bool { return p.Code == "olp" })
	if i < 0 {
		return running{}, month, desk.Refuse("The %s is not set up yet.", kindOf("olp").Title)
	}
	return list[i], month, nil
}

// onPlatform are the members a month can be typed for: those who joined by
// then.
func (c *call) onPlatform(p running) ([]member, error) {
	members, err := membersOf(c, c.Q, []string{p.Project}, "")
	if err != nil {
		return nil, err
	}
	return members, nil
}

// monthForm lists every school of the program, forty at a time, with last
// month's figures beside each box.
func monthForm(c *call) (*sheet, error) {
	p, month, err := c.theMonth(c.who.plans)
	if err != nil {
		return nil, err
	}
	if c.saving {
		if err := c.hold([]string{p.Project}); err != nil {
			return nil, err
		}
	}
	members, err := c.onPlatform(p)
	if err != nil {
		return nil, err
	}
	if len(members) == 0 {
		return nil, desk.Refuse("No school is in the %s yet.", kindOf("olp").Title)
	}
	from, _ := strconv.Atoi(c.Query.Get("from"))
	if from < 0 || from >= len(members) {
		from = 0
	}
	whole := len(members)
	members = members[from:min(from+platformRows, whole)]
	figures, err := figuresOf(c, c.Q, []string{p.Project})
	if err != nil {
		return nil, err
	}
	x := typing{program: p, month: month, members: members, now: map[string]figure{}}
	if _, err := c.One(`SELECT report FROM edtech.online_month WHERE project_id = $1 AND month = $2`, []any{p.Project, month}, &x.report); err != nil {
		return nil, err
	}
	f := &sheet{title: "Online learning figures", sub: monthWords(month), submit: "Save the month", about: x,
		above: []*desk.Item{desk.Line(fmt.Sprintf("Read these off the platform. Active means used in the last %d days. Leave a school empty when you do not know: it shows as not entered.", activeDays))}}
	if whole > platformRows {
		f.sub += fmt.Sprintf(", schools %d to %d of %d", from+1, from+len(members), whole)
	}
	f.in = append(f.in, in{name: "report", label: "The platform's report or a screenshot", kind: "file", must: x.report == "", help: map[bool]string{true: "One for the month. Impact Assessment reads it.", false: "One is attached already. Attach another only to replace it."}[x.report == ""]})
	for _, m := range members {
		was, now := figure{}, figure{}
		for _, g := range figures[p.Project+"|"+m.School] {
			if g.Month.Before(month) {
				was = g
			} else if g.Month.Equal(month) {
				now = g
			}
		}
		x.now[m.School] = now
		row := fmt.Sprintf("%s (%s learners)", m.Name, regional.Count(m.Learners))
		for _, k := range figureFields {
			i := in{name: k.name + "_" + m.ID, label: k.label, row: row, most: 100000}
			i.kind = "number"
			if k.name == "last" {
				i.kind, i.past = "date", true
			}
			if now.ID != "" {
				i.value = now.of(k.name)
			}
			if was.ID != "" {
				i.help = was.Month.Format("Jan") + ": " + map[bool]string{true: "never", false: was.of(k.name)}[was.of(k.name) == ""]
				if k.name == "last" && was.LastUsed != nil {
					i.help = was.Month.Format("Jan") + ": " + was.LastUsed.Format("2 Jan")
				}
			}
			f.in = append(f.in, i)
		}
	}
	return f, nil
}

// typed reads one school's row: nothing when all of it is empty.
func (c *call) typed(m member, month time.Time) (*figure, error) {
	given, missing := 0, ""
	for _, k := range figureFields[:5] {
		if c.text(k.name+"_"+m.ID) == "" {
			missing = lower1(k.label)
		} else {
			given++
		}
	}
	last := c.day("last_" + m.ID)
	if given == 0 && last == nil {
		return nil, nil
	}
	if missing != "" {
		return nil, desk.Refuse("%s: fill in every number, or leave the school empty. Missing: %s.", m.Name, missing)
	}
	n := func(name string) int { return int(c.whole(name + "_" + m.ID)) }
	f := &figure{School: m.School, Registered: n("registered"), Activated: n("activated"), Active: n("active"), Teachers: n("teachers"), Courses: n("courses"), LastUsed: last}
	switch {
	case f.Activated > f.Registered:
		return nil, desk.Refuse("%s: %d accounts activated, but only %d registered. Check the two numbers.", m.Name, f.Activated, f.Registered)
	case f.Active > f.Activated:
		return nil, desk.Refuse("%s: %d active learners, but only %d activated. Check the two numbers.", m.Name, f.Active, f.Activated)
	case f.Active > 0 && last == nil:
		return nil, desk.Refuse("%s: it has active learners, so say when it was last used.", m.Name)
	case f.Active > 0 && last.Before(monthEnd(month, c.Today()).AddDate(0, 0, -activeDays)):
		return nil, desk.Refuse("%s: last used on %s, which is more than %d days before the end of the month, so no learner was active. Check the day or the number.", m.Name, dayWords(*last), activeDays)
	}
	return f, nil
}

func (f figure) same(g figure) bool {
	return f.Registered == g.Registered && f.Activated == g.Activated && f.Active == g.Active && f.Teachers == g.Teachers && f.Courses == g.Courses && iso(f.LastUsed) == iso(g.LastUsed)
}

func saveMonth(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(typing)
	list := []*figure{}
	over := []string{}
	for _, m := range x.members {
		row, err := c.typed(m, x.month)
		if err != nil {
			return desk.Answer{}, err
		}
		before := x.now[m.School]
		if row == nil && before.ID != "" {
			return desk.Answer{}, desk.Refuse("%s: its figures were entered already, so they can be corrected but not emptied.", m.Name)
		}
		if row == nil {
			continue
		}
		if row.Registered > m.Learners && m.Learners > 0 {
			over = append(over, m.Name)
		}
		if before.ID != "" && before.same(*row) && before.Status != "returned" {
			continue
		}
		list = append(list, row)
	}
	report, name, err := c.keep("report")
	if err != nil {
		return desk.Answer{}, err
	}
	if len(list) == 0 && report == "" {
		return desk.Answer{}, desk.Refuse("Fill in at least one school.")
	}
	if _, err := c.Exec(`INSERT INTO edtech.online_month (project_id, month, report, report_name, entered_by, entered_at) VALUES ($1, $2, $3, $4, $5, $6)
 ON CONFLICT (project_id, month) DO UPDATE SET report = COALESCE(NULLIF(excluded.report, ''), online_month.report), report_name = COALESCE(NULLIF(excluded.report_name, ''), online_month.report_name), entered_by = excluded.entered_by, entered_at = excluded.entered_at`,
		x.program.Project, x.month, report, name, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	waiting := 0
	for _, row := range list {
		if _, err := c.Exec(`INSERT INTO edtech.online_figure (project_id, school_id, month, fy, registered, activated, active, teachers, courses, last_used, entered_by, entered_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
 ON CONFLICT (project_id, school_id, month) DO UPDATE SET registered = excluded.registered, activated = excluded.activated, active = excluded.active, teachers = excluded.teachers, courses = excluded.courses, last_used = excluded.last_used, entered_by = excluded.entered_by, entered_at = excluded.entered_at, status = 'entered', decided_by = NULL, decided_at = NULL, return_reason = ''`,
			x.program.Project, row.School, x.month, fiscal(x.month), row.Registered, row.Activated, row.Active, row.Teachers, row.Courses, row.LastUsed, c.Person.UserID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		n, err := c.firstOfYear(x.program.Project, row.School, fiscal(x.month))
		if err != nil {
			return desk.Answer{}, err
		}
		waiting += n
	}
	if waiting > 0 {
		at, _ := c.who.placeOf(x.program.Country)
		if err := c.tell(office{roleIA, x.program.Country}, at.Region.ID, "online", "", "Online learning to confirm", fmt.Sprintf("%s with active learners for the first time this year, from the figures of %s.", regional.Plural(waiting, "school", "schools"), monthWords(x.month)), "normal"); err != nil {
			return desk.Answer{}, err
		}
	}
	words := monthWords(x.month) + " saved: " + regional.Plural(len(list), "school", "schools") + " entered or changed."
	if len(over) > 0 {
		words += " More learners registered than enrolled at " + someOf(over) + ". Check them."
	}
	return done(words, programsPage+"?tab=olp"), c.Audit("edtech.online_month_saved", "Project", x.program.Project, map[string]any{"month": iso(&x.month), "schools": len(list), "to_confirm": waiting})
}

// firstOfYear leaves one month of a school's year with Impact Assessment: the
// first with active learners. Once one is confirmed the others need nothing.
// It says whether a month was newly sent.
func (c *call) firstOfYear(project, school, fy string) (int, error) {
	list, err := rowsOf[figure](c, c.Q, "reading the online learning figures", figureSQL+`project_id = $1 AND school_id = $2 AND fy = $3 ORDER BY month`, project, school, fy)
	if err != nil {
		return 0, err
	}
	first := ""
	if !slices.ContainsFunc(list, func(f figure) bool { return f.Status == "confirmed" }) {
		if i := slices.IndexFunc(list, func(f figure) bool { return f.Active > 0 && f.Status != "returned" }); i >= 0 {
			first = list[i].ID
		}
	}
	sent := 0
	for _, f := range list {
		want := f.Status
		switch {
		case f.ID == first:
			want = "pending"
		case f.Status == "pending":
			want = "entered"
		}
		if want == f.Status {
			continue
		}
		if want == "pending" {
			sent++
		}
		if _, err := c.Exec(`UPDATE edtech.online_figure SET status = $2 WHERE id = $1::uuid`, f.ID, want); err != nil {
			return 0, err
		}
	}
	return sent, nil
}

// ── Confirming a month's schools ────────────────────────────────────────────

type confirming struct {
	program running
	month   time.Time
	list    []figure
}

func confirmMonthForm(c *call) (*sheet, error) {
	p, month, err := c.theMonth(func(country string) bool { return c.who.is(country, roleIA) })
	if err != nil {
		return nil, err
	}
	if c.saving {
		if err := c.hold([]string{p.Project}); err != nil {
			return nil, err
		}
	}
	list, err := rowsOf[figure](c, c.Q, "reading the online learning figures", figureSQL+`project_id = $1 AND month = $2 AND status = 'pending' AND entered_by <> $3 ORDER BY id`, p.Project, month, c.Person.UserID)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, desk.Refuse("No school of %s waits for you.", monthWords(month))
	}
	members, err := membersOf(c, c.Q, []string{p.Project}, "")
	if err != nil {
		return nil, err
	}
	pick := desk.Choices{}
	for _, m := range members {
		if i := slices.IndexFunc(list, func(f figure) bool { return f.School == m.School }); i >= 0 {
			pick = append(pick, [2]string{list[i].ID, fmt.Sprintf("%s: %d of %d learners active, last used %s", m.Name, list[i].Active, list[i].Registered, regional.When(list[i].LastUsed))})
		}
	}
	return &sheet{title: "Confirm online learning", sub: monthWords(month), submit: "Confirm", about: confirming{p, month, list}, above: []*desk.Item{desk.Line("Tick the schools whose figures agree with the platform's report. They count towards the year's number from then on. Return one that does not agree from the workspace."),
		desk.Link("Open the platform's report", reportPath(p.Project, month))}, in: []in{{name: "which", label: "Schools", kind: "checklist", must: true, pick: pick}}}, nil
}

func reportPath(project string, month time.Time) string {
	return Root + "/files/online/" + project + "_" + month.Format("2006-01")
}

func saveConfirmMonth(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(confirming)
	n := 0
	for _, g := range x.list {
		if !slices.Contains(c.Values.List("which"), g.ID) {
			continue
		}
		if _, err := c.Exec(`UPDATE edtech.online_figure SET status = 'confirmed', decided_by = $2, decided_at = $3, return_reason = '' WHERE id = $1::uuid`, g.ID, c.Person.UserID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		n++
	}
	return done(regional.Plural(n, "school", "schools")+" confirmed.", programsPage+"?tab=olp"), c.Audit("edtech.online_confirmed", "Project", x.program.Project, map[string]any{"month": iso(&x.month), "schools": n})
}

// ── The page ────────────────────────────────────────────────────────────────

// onlineTables are the platform's own part of its program's page: every
// school's last figures, the months, and the schools nobody uses it at.
func (v *view) onlineTables(list []running, members []member, step string) ([]*screensv1.PageBlock, error) {
	figures, err := figuresOf(v.ctx, v.s.db, projectsOf(list))
	if err != nil {
		return nil, err
	}
	last := monthOf(v.today).AddDate(0, -1, 0)
	rows, idle := []*screensv1.PageRow{}, []*screensv1.PageRow{}
	learners, teachers, using, known := 0, 0, 0, 0
	for _, m := range members {
		if step != "" && strconv.Itoa(m.Step()) != step {
			continue
		}
		mine := figures[m.Project+"|"+m.School]
		name := regional.Link(m.Name, schoolPage(m.School))
		cells := []*screensv1.PageCell{name, regional.Cell(m.Code), regional.Cell(regional.Count(m.Learners))}
		if len(mine) == 0 {
			for range 6 {
				cells = append(cells, regional.Cell("Not entered"))
			}
			rows = append(rows, regional.RowOf(append(cells, regional.Cell("Not entered"), m.badge())...))
			continue
		}
		f := mine[len(mine)-1]
		known++
		learners, teachers = learners+f.Active, teachers+f.Teachers
		if f.Active > 0 {
			using++
		}
		registered := regional.Cell(regional.Count(f.Registered))
		if f.Registered > m.Learners && m.Learners > 0 {
			registered = regional.Badge(regional.Count(f.Registered)+", more than enrolled", "warning")
		}
		when := regional.Cell(monthWords(f.Month))
		if f.Month.Before(last) {
			when = regional.Badge(monthWords(f.Month)+", none since", "warning")
		}
		rows = append(rows, regional.RowOf(append(cells, registered, regional.Cell(regional.Count(f.Activated)), regional.Cell(regional.Count(f.Active)), regional.Cell(regional.Count(f.Teachers)), regional.Cell(regional.Count(f.Courses)), regional.Cell(regional.When(f.LastUsed)), when, m.badge())...))
		if since, yes := idleSince(m, mine, v.today); yes {
			words := "Never"
			if since != nil {
				words = dayWords(*since)
			}
			idle = append(idle, regional.RowOf(name, regional.Cell(m.Code), regional.Cell(words), regional.Cell(regional.Count(f.Registered)), regional.Cell(regional.OrNone(m.Officer))))
		}
	}
	out := []*screensv1.PageBlock{regional.Strip("", regional.MetricOf("Schools with active learners", regional.Of(using, known), "Of those entered", ""), regional.MetricOf("Active learners", regional.Count(learners), "At the last figures", ""),
		regional.MetricOf("Active teachers", regional.Count(teachers), "At the last figures", ""), regional.MetricOf("Not used for "+strconv.Itoa(idleDays)+" days", regional.Count(len(idle)), "Schools", ""))}
	months, err := v.onlineMonths(list, members, figures)
	if err != nil {
		return nil, err
	}
	if months != nil {
		out = append(out, months)
	}
	if len(idle) > 0 {
		t := regional.Paged("No active learner for "+strconv.Itoa(idleDays)+" days", "", cols("School", "School ID", "Last active", "#Registered", "CCEO"), idle, v.query, "idle_page")
		out = append(out, t)
	}
	t := regional.Paged("Use of the platform", "No school here for this year and these filters.", cols("School", "School ID", "#Enrollment", "#Registered", "#Activated", "#Active learners", "#Teachers active", "#Courses completed", "Last used", "Figures of", "Step"), rows, v.query, "online_page")
	t.GetTable().Footnote = fmt.Sprintf("The last figures entered for each school. Active means used in the last %d days. In regular use means active learners in two months running. A month nobody entered is never shown as zero.", activeDays)
	return append(out, t), nil
}

// onlineMonths are the year's months so far, the newest first.
func (v *view) onlineMonths(list []running, members []member, figures map[string][]figure) (*screensv1.PageBlock, error) {
	first, last := regional.YearDays(v.fy)
	if last.After(v.today) {
		last = v.today
	}
	type kept struct {
		Project, Report, Name string
		Month                 time.Time
	}
	held, err := rowsOf[kept](v.ctx, v.s.db, "reading the months of online learning", `SELECT project_id, report, report_name, month::timestamptz FROM edtech.online_month WHERE project_id = ANY($1)`, projectsOf(list))
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for month := monthOf(last); !month.Before(first); month = month.AddDate(0, -1, 0) {
		for _, p := range list {
			if !v.watches(p.Country) {
				continue
			}
			whole, entered, active, waiting := 0, 0, 0, 0
			for _, m := range members {
				if m.Project != p.Project {
					continue
				}
				whole++
				for _, f := range figures[p.Project+"|"+m.School] {
					if f.Month.Equal(month) {
						entered++
						active += f.Active
						if f.Status == "pending" && f.By != v.p.UserID {
							waiting++
						}
					}
				}
			}
			report := regional.Cell("None")
			i := slices.IndexFunc(held, func(k kept) bool { return k.Project == p.Project && k.Month.Equal(month) })
			if i >= 0 && held[i].Report != "" {
				report = regional.Link(held[i].Name, reportPath(p.Project, month))
			}
			state, learners := regional.Badge("Not entered", "warning"), "Not entered"
			switch {
			case entered >= whole && whole > 0:
				state = regional.Badge("Entered", "success")
			case entered > 0:
				state = regional.Badge("Partly entered", "info")
			case !month.Before(monthOf(v.today)):
				state = regional.Badge("Not over yet", "neutral")
			}
			if entered > 0 {
				learners = regional.Count(active)
			}
			row := regional.RowOf(regional.Cell(monthWords(month)), state, regional.Cell(regional.Of(entered, whole)), regional.Cell(learners), regional.Cell(regional.Count(waiting)), report)
			if len(v.countries) > 1 {
				row.Cells = append([]*screensv1.PageCell{regional.Cell(v.nameOfCountry(p.Country))}, row.Cells...)
			}
			if v.plans(p.Country) && whole > 0 && !month.Before(monthOf(v.today).AddDate(-1, 0, 0)) {
				for from := 0; from < whole; from += platformRows {
					label := "Enter or correct"
					href := onlinePath("month", p.Project, month.Format("2006-01"))
					if whole > platformRows {
						label += fmt.Sprintf(", schools %d to %d", from+1, min(from+platformRows, whole))
						href += "&from=" + strconv.Itoa(from)
					}
					desk.Act(row, desk.Menu(label, href))
				}
			}
			if waiting > 0 && v.is(p.Country, roleIA) {
				desk.Act(row, desk.Menu("Confirm schools", onlinePath("confirm", p.Project, month.Format("2006-01"))))
			}
			rows = append(rows, row)
		}
	}
	if len(rows) == 0 {
		return nil, nil
	}
	labels := []string{"Month", "Figures", "Schools entered", "#Active learners", "#Waiting for Impact Assessment", "Report"}
	if len(v.countries) > 1 {
		labels = append([]string{"Country"}, labels...)
	}
	t := regional.Table("Months of FY"+v.fy, "", cols(labels...), rows)
	t.GetTable().Footnote = "Impact Assessment confirms a school once a year, for its first month with active learners. From then on it counts towards the year's number."
	return t, nil
}

// onlineWaiting is what the platform asks of the coordinator.
func (s *Service) onlineWaiting(ctx context.Context, r *reader, list []running, members []member) ([]Item, error) {
	i := slices.IndexFunc(list, func(p running) bool { return p.Code == "olp" && p.Open })
	if i < 0 {
		return nil, nil
	}
	p := list[i]
	figures, err := figuresOf(ctx, s.db, []string{p.Project})
	if err != nil {
		return nil, err
	}
	month := monthOf(r.today).AddDate(0, -1, 0)
	missing, idle := 0, 0
	for _, m := range members {
		if m.Project != p.Project || m.Online == "" {
			continue // Nothing to read off the platform before it started.
		}
		mine := figures[p.Project+"|"+m.School]
		if !slices.ContainsFunc(mine, func(f figure) bool { return f.Month.Equal(month) }) && (m.VerifiedOn == nil || m.VerifiedOn.Before(month.AddDate(0, 1, 0))) {
			missing++
		}
		if _, yes := idleSince(m, mine, r.today); yes {
			idle++
		}
	}
	out := []Item{}
	page := programsPage + "?tab=olp"
	if missing > 0 {
		out = append(out, Item{"eonl-" + p.Project + "-" + month.Format("200601"), "Enter the online learning figures", monthWords(month) + ", " + regional.Plural(missing, "school", "schools") + " not entered", "Open", page, nil})
	}
	if idle > 0 {
		out = append(out, Item{"eidl-" + p.Project, "Ask why nobody uses the platform", regional.Plural(idle, "school", "schools") + fmt.Sprintf(" with no active learner for %d days", idleDays), "Open", page, nil})
	}
	return out, nil
}

// theReport is a month's report by project and month, as its link names it.
func splitReport(id string) (project, month string) {
	project, month, _ = strings.Cut(id, "_")
	return project, month + "-01"
}
