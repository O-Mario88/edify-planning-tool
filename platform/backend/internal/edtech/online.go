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
// (docs/migration/196-edtech-follow-up-and-online.md). Learners have no
// accounts that Edify reads: once a month the Project Coordinator says of
// each school whether online learning was in use, and its learners are the
// school's enrollment. A month nobody answered is not entered, never "no".

const (
	// idleDays without use put a school on the coordinator's list.
	idleDays = 60
	// platformRows is how many schools one form holds.
	platformRows = 40
)

// use is a school's month of online learning. Learners is its enrollment on
// the day it was entered, so a past month does not move.
type use struct {
	ID, Project, School string
	Month               time.Time
	FY                  string
	Used                bool
	Learners            int
	Status, By, Reason  string
}

const useSQL = `SELECT id::text, project_id, school_id, month::timestamptz, fy, used, learners, status, entered_by, return_reason FROM edtech.online_use WHERE `

// usesOf are the programs' months by project and school, oldest first.
func usesOf(ctx context.Context, q orgstructure.Querier, projects []string) (map[string][]use, error) {
	list, err := rowsOf[use](ctx, q, "reading the use of online learning", useSQL+`project_id = ANY($1) ORDER BY month`, projects)
	if err != nil {
		return nil, err
	}
	out := map[string][]use{}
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

// onlineSteps are how far a school has come with online learning; before the
// first of them it is at the program's own step.
var onlineSteps = []string{"", "Started", "In use", "In regular use"}

// onlineStep is worked out from the training and the last months entered.
// Regular use is two months running.
func onlineStep(m member, list []use, today time.Time) string {
	n := len(list)
	switch {
	case n >= 2 && list[n-1].Used && list[n-2].Used && list[n-2].Month.Equal(list[n-1].Month.AddDate(0, -1, 0)) && !list[n-1].Month.Before(monthOf(today).AddDate(0, -2, 0)):
		return onlineSteps[3]
	case n > 0 && list[n-1].Used:
		return onlineSteps[2]
	case n > 0 || m.Delivered || m.Verified != "":
		return onlineSteps[1]
	}
	return ""
}

// metByUse is online learning's look: the first is a month in use that Impact
// Assessment confirmed, the second a month in use once half a year is nearly
// over.
func (l *look) metByUse(list []use, today time.Time) {
	for _, f := range list {
		day := monthEnd(f.Month, today)
		if !f.Used || day.Before(l.Trained) {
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

// lastUsed is the end of the last month a school used online learning in.
func lastUsed(list []use, today time.Time) *time.Time {
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].Used {
			day := monthEnd(list[i].Month, today)
			return &day
		}
	}
	return nil
}

// idle is whether a school has gone too long without use. A school with
// nothing entered is not idle: nobody knows.
func idle(m member, list []use, today time.Time) bool {
	if len(list) == 0 || list[len(list)-1].Used {
		return false
	}
	from := lastUsed(list, today)
	if from == nil {
		from = m.VerifiedOn
	}
	if from == nil {
		from = &list[0].Month
	}
	return !from.After(today.AddDate(0, 0, -idleDays))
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
	now     map[string]use
	report  string
}

var usedOrNot = desk.Choices{{"yes", "In use"}, {"no", "Not in use"}}

func (f use) answer() string {
	switch {
	case f.ID == "":
		return ""
	case f.Used:
		return "yes"
	}
	return "no"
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

// monthForm lists every school of the program, forty at a time, with its
// enrollment and what was said of it the month before.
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
	uses, err := usesOf(c, c.Q, []string{p.Project})
	if err != nil {
		return nil, err
	}
	x := typing{program: p, month: month, members: members, now: map[string]use{}}
	if _, err := c.One(`SELECT report FROM edtech.online_month WHERE project_id = $1 AND month = $2`, []any{p.Project, month}, &x.report); err != nil {
		return nil, err
	}
	f := &sheet{title: "Online learning", sub: monthWords(month), submit: "Save the month", about: x,
		above: []*desk.Item{desk.Line("Say for each school whether online learning was in use. Its learners are counted from its enrollment. Leave a school empty when you do not know: it shows as not entered.")}}
	if whole > platformRows {
		f.sub += fmt.Sprintf(", schools %d to %d of %d", from+1, from+len(members), whole)
	}
	for _, m := range members {
		was := use{}
		for _, g := range uses[p.Project+"|"+m.School] {
			if g.Month.Before(month) {
				was = g
			} else if g.Month.Equal(month) {
				x.now[m.School] = g
			}
		}
		help := "Enrollment " + regional.Count(m.Learners)
		if was.ID != "" {
			help += ". " + was.Month.Format("January") + ": " + lower1(usedOrNot.Label(was.answer()))
		}
		f.in = append(f.in, in{name: "used_" + m.ID, label: m.Name + ", " + m.Code, kind: "select", pick: usedOrNot, blank: "Not entered", value: x.now[m.School].answer(), help: help + "."})
	}
	f.in = append(f.in, in{name: "report", label: "What shows it", kind: "file", help: map[bool]string{true: "Optional: a photo, list or report for the month. Impact Assessment reads it.", false: "One is attached already. Attach another only to replace it."}[x.report == ""]})
	return f, nil
}

func saveMonth(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(typing)
	list := []use{}
	for _, m := range x.members {
		said, before := c.text("used_"+m.ID), x.now[m.School]
		if said == "" && before.ID != "" {
			return desk.Answer{}, desk.Refuse("%s was entered already, so it can be corrected but not emptied.", m.Name)
		}
		if said == "" || said == before.answer() && before.Status != "returned" {
			continue
		}
		list = append(list, use{School: m.School, Used: said == "yes", Learners: m.Learners})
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
		if _, err := c.Exec(`INSERT INTO edtech.online_use (project_id, school_id, month, fy, used, learners, entered_by, entered_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
 ON CONFLICT (project_id, school_id, month) DO UPDATE SET used = excluded.used, learners = excluded.learners, entered_by = excluded.entered_by, entered_at = excluded.entered_at, status = 'entered', decided_by = NULL, decided_at = NULL, return_reason = ''`,
			x.program.Project, row.School, x.month, fiscal(x.month), row.Used, row.Learners, c.Person.UserID, c.Now); err != nil {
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
		if err := c.tell(office{roleIA, x.program.Country}, at.Region.ID, "online", "", "Online learning to confirm", fmt.Sprintf("%s in use for the first time this year, in %s.", regional.Plural(waiting, "school", "schools"), monthWords(x.month)), "normal"); err != nil {
			return desk.Answer{}, err
		}
	}
	return done(monthWords(x.month)+" saved: "+regional.Plural(len(list), "school", "schools")+" entered or changed.", programsPage+"?tab=olp"), c.Audit("edtech.online_month_saved", "Project", x.program.Project, map[string]any{"month": iso(&x.month), "schools": len(list), "to_confirm": waiting})
}

// firstOfYear leaves one month of a school's year with Impact Assessment: the
// first in use. Once one is confirmed the others need nothing.
// It says whether a month was newly sent.
func (c *call) firstOfYear(project, school, fy string) (int, error) {
	list, err := rowsOf[use](c, c.Q, "reading the use of online learning", useSQL+`project_id = $1 AND school_id = $2 AND fy = $3 ORDER BY month`, project, school, fy)
	if err != nil {
		return 0, err
	}
	first := ""
	if !slices.ContainsFunc(list, func(f use) bool { return f.Status == "confirmed" }) {
		if i := slices.IndexFunc(list, func(f use) bool { return f.Used && f.Status != "returned" }); i >= 0 {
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
		if _, err := c.Exec(`UPDATE edtech.online_use SET status = $2 WHERE id = $1::uuid`, f.ID, want); err != nil {
			return 0, err
		}
	}
	return sent, nil
}

// ── Confirming a month's schools ────────────────────────────────────────────

type confirming struct {
	program running
	month   time.Time
	list    []use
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
	list, err := rowsOf[use](c, c.Q, "reading the use of online learning", useSQL+`project_id = $1 AND month = $2 AND status = 'pending' AND entered_by <> $3 ORDER BY id`, p.Project, month, c.Person.UserID)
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
		if i := slices.IndexFunc(list, func(f use) bool { return f.School == m.School }); i >= 0 {
			pick = append(pick, [2]string{list[i].ID, fmt.Sprintf("%s, %s: enrollment %s", m.Name, m.Code, regional.Count(list[i].Learners))})
		}
	}
	report := ""
	if _, err := c.One(`SELECT report FROM edtech.online_month WHERE project_id = $1 AND month = $2`, []any{p.Project, month}, &report); err != nil {
		return nil, err
	}
	above := []*desk.Item{desk.Line("Tick the schools you agree used online learning that month. They count towards the year's number from then on, with their enrollment as learners. Return one you do not agree with from the workspace.")}
	if report != "" {
		above = append(above, desk.Link("Open what was attached", reportPath(p.Project, month)))
	} else {
		above = append(above, desk.Note("The Project Coordinator attached nothing for this month.", "warning"))
	}
	return &sheet{title: "Confirm online learning", sub: monthWords(month), submit: "Confirm", about: confirming{p, month, list}, above: above, in: []in{{name: "which", label: "Schools", kind: "checklist", must: true, pick: pick}}}, nil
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
		if _, err := c.Exec(`UPDATE edtech.online_use SET status = 'confirmed', decided_by = $2, decided_at = $3, return_reason = '' WHERE id = $1::uuid`, g.ID, c.Person.UserID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		n++
	}
	return done(regional.Plural(n, "school", "schools")+" confirmed.", programsPage+"?tab=olp"), c.Audit("edtech.online_confirmed", "Project", x.program.Project, map[string]any{"month": iso(&x.month), "schools": n})
}

// ── The page ────────────────────────────────────────────────────────────────

// onlineTables are online learning's own part of its program's page: the
// months, the schools that stopped using it, and every school's last answer.
func (v *view) onlineTables(list []running, members []member, step string) ([]*screensv1.PageBlock, error) {
	uses, err := usesOf(v.ctx, v.s.db, projectsOf(list))
	if err != nil {
		return nil, err
	}
	last := monthOf(v.today).AddDate(0, -1, 0)
	rows, stopped := []*screensv1.PageRow{}, []*screensv1.PageRow{}
	learners, using, known := 0, 0, 0
	for _, m := range members {
		if step != "" && strconv.Itoa(m.Step()) != step {
			continue
		}
		mine := uses[m.Project+"|"+m.School]
		name, enrolled := regional.Link(m.Name, schoolPage(m.School)), regional.Cell(regional.Count(m.Learners))
		if len(mine) == 0 {
			rows = append(rows, regional.RowOf(name, regional.Cell(m.Code), enrolled, regional.Badge("Not entered", "warning"), regional.Cell("Not entered"), regional.Cell("Not entered"), m.badge()))
			continue
		}
		f := mine[len(mine)-1]
		known++
		state, when, of := regional.Badge("Not in use", "danger"), regional.Cell("Never"), regional.Cell(monthWords(f.Month))
		if f.Used {
			using++
			learners += f.Learners
			state = regional.Badge("In use", "success")
		}
		if day := lastUsed(mine, v.today); day != nil {
			when = regional.Cell(monthWords(*day))
		}
		if f.Month.Before(last) {
			of = regional.Badge(monthWords(f.Month)+", none since", "warning")
		}
		rows = append(rows, regional.RowOf(name, regional.Cell(m.Code), enrolled, state, when, of, m.badge()))
		if idle(m, mine, v.today) {
			stopped = append(stopped, regional.RowOf(name, regional.Cell(m.Code), enrolled, when, regional.Cell(regional.OrNone(m.Officer))))
		}
	}
	out := []*screensv1.PageBlock{regional.Strip("", regional.MetricOf("Schools using it", regional.Of(using, known), "Of those entered", ""), regional.MetricOf("Learners in them", regional.Count(learners), "From school enrollment", ""),
		regional.MetricOf("Not used for "+strconv.Itoa(idleDays)+" days", regional.Count(len(stopped)), "Schools", ""))}
	months, err := v.onlineMonths(list, members, uses)
	if err != nil {
		return nil, err
	}
	if months != nil {
		out = append(out, months)
	}
	if len(stopped) > 0 {
		out = append(out, regional.Paged("Not used for "+strconv.Itoa(idleDays)+" days", "", cols("School", "School ID", "#Enrollment", "Last used", "CCEO"), stopped, v.query, "idle_page"))
	}
	t := regional.Paged("Use of online learning", "No school here for this year and these filters.", cols("School", "School ID", "#Enrollment", "Use", "Last used", "Last entered", "Step"), rows, v.query, "online_page")
	t.GetTable().Footnote = "The last month entered for each school. In regular use means in use two months running. Learners are the school's enrollment. A month nobody entered is never shown as not in use."
	return append(out, t), nil
}

// onlineMonths are the year's months so far, the newest first.
func (v *view) onlineMonths(list []running, members []member, uses map[string][]use) (*screensv1.PageBlock, error) {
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
			whole, entered, using, learners, waiting := 0, 0, 0, 0, 0
			for _, m := range members {
				if m.Project != p.Project {
					continue
				}
				whole++
				for _, f := range uses[p.Project+"|"+m.School] {
					if f.Month.Equal(month) {
						entered++
						if f.Used {
							using++
							learners += f.Learners
						}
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
			state, used, reached := regional.Badge("Not entered", "warning"), "Not entered", "Not entered"
			switch {
			case entered >= whole && whole > 0:
				state = regional.Badge("Entered", "success")
			case entered > 0:
				state = regional.Badge("Partly entered", "info")
			case !month.Before(monthOf(v.today)):
				state = regional.Badge("Not over yet", "neutral")
			}
			if entered > 0 {
				used, reached = regional.Count(using), regional.Count(learners)
			}
			row := regional.RowOf(regional.Cell(monthWords(month)), state, regional.Cell(regional.Of(entered, whole)), regional.Cell(used), regional.Cell(reached), regional.Cell(regional.Count(waiting)), report)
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
	labels := []string{"Month", "Standing", "Schools entered", "#In use", "#Learners in them", "#To confirm", "Attached"}
	if len(v.countries) > 1 {
		labels = append([]string{"Country"}, labels...)
	}
	t := regional.Table("Months of FY"+v.fy, "", cols(labels...), rows)
	t.GetTable().Footnote = "Impact Assessment confirms a school once a year, for its first month in use. From then on it counts towards the year's number."
	return t, nil
}

// onlineWaiting is what online learning asks of the coordinator.
func (s *Service) onlineWaiting(ctx context.Context, r *reader, list []running, members []member) ([]Item, error) {
	i := slices.IndexFunc(list, func(p running) bool { return p.Code == "olp" && p.Open })
	if i < 0 {
		return nil, nil
	}
	p := list[i]
	uses, err := usesOf(ctx, s.db, []string{p.Project})
	if err != nil {
		return nil, err
	}
	month := monthOf(r.today).AddDate(0, -1, 0)
	missing, stopped := 0, 0
	for _, m := range members {
		if m.Project != p.Project || m.Online == "" {
			continue // Nothing to say before it started.
		}
		mine := uses[p.Project+"|"+m.School]
		if !slices.ContainsFunc(mine, func(f use) bool { return f.Month.Equal(month) }) && (m.VerifiedOn == nil || m.VerifiedOn.Before(month.AddDate(0, 1, 0))) {
			missing++
		}
		if idle(m, mine, r.today) {
			stopped++
		}
	}
	out := []Item{}
	page := programsPage + "?tab=olp"
	if missing > 0 {
		out = append(out, Item{"eonl-" + p.Project + "-" + month.Format("200601"), "Say which schools used online learning", monthWords(month) + ", " + regional.Plural(missing, "school", "schools") + " not entered", "Open", page, nil})
	}
	if stopped > 0 {
		out = append(out, Item{"eidl-" + p.Project, "Ask why online learning stopped", regional.Plural(stopped, "school", "schools") + fmt.Sprintf(" without use for %d days", idleDays), "Open", page, nil})
	}
	return out, nil
}

// theReport is a month's report by project and month, as its link names it.
func splitReport(id string) (project, month string) {
	project, month, _ = strings.Cut(id, "_")
	return project, month + "-01"
}
