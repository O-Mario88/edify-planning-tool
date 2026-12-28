package teacherlearning

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

var periodTabs = [][2]string{{"weekly", "Weekly"}, {"monthly", "Monthly"}, {"quarterly", "Quarterly"}, {"annual", "Annual"}}

// begins is the first day of the period a day is in, and next the first day
// of the one after. Quarters and years are the fiscal ones, from October.
func begins(period string, d time.Time) time.Time {
	switch period {
	case "weekly":
		return d.AddDate(0, 0, -(int(d.Weekday())+6)%7)
	case "monthly":
		return time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, time.UTC)
	case "quarterly":
		return time.Date(d.Year(), d.Month()-(d.Month()-1)%3, 1, 0, 0, 0, 0, time.UTC)
	}
	if d.Month() < time.October {
		return time.Date(d.Year()-1, time.October, 1, 0, 0, 0, 0, time.UTC)
	}
	return time.Date(d.Year(), time.October, 1, 0, 0, 0, 0, time.UTC)
}

func next(period string, d time.Time) time.Time {
	switch period {
	case "weekly":
		return d.AddDate(0, 0, 7)
	case "monthly":
		return d.AddDate(0, 1, 0)
	case "quarterly":
		return d.AddDate(0, 3, 0)
	}
	return d.AddDate(1, 0, 0)
}

func periodWords(period string, d time.Time) string {
	switch period {
	case "weekly":
		return "Week of " + d.Format("2 Jan 2006")
	case "monthly":
		return d.Format("January 2006")
	case "quarterly":
		return d.Format("Jan") + " to " + d.AddDate(0, 2, 0).Format("Jan 2006")
	}
	return "FY" + strconv.Itoa(d.Year()+1)
}

// Figure is a line of a report: each country's, and the region's own, which
// is not their sum where one meeting was for several.
type Figure struct {
	Label  string         `json:"label"`
	By     map[string]int `json:"by"`
	Region int            `json:"region"`
}

type report struct {
	ID                                  string
	Starts                              time.Time
	Figures                             json.RawMessage
	Achievements, Challenges, NextSteps string
	By                                  string
	At                                  time.Time
	ReadBy                              string
	ReadAt                              *time.Time
}

const reportSQL = `SELECT r.id::text, r.starts_on, r.figures, r.achievements, r.challenges, r.next_steps, COALESCE((SELECT u.name FROM "user" u WHERE u.id = r.by_user_id), ''), r.submitted_at, COALESCE((SELECT u.name FROM "user" u WHERE u.id = r.read_by), ''), r.read_at FROM teacher_learning.report r WHERE r.region_id::text = $1 AND r.period = $2 `

func (v *view) reportsPage(rest []string) (*screensv1.GetPageResponse, error) {
	if len(rest) > 0 || len(v.region) == 0 {
		return nil, gone()
	}
	region := v.region[0].Region
	first := begins(v.tab, v.s.today())
	chosen := first
	periods := desk.Choices{}
	for i, d := 0, first; i < 12; i++ {
		periods = append(periods, [2]string{d.Format(time.DateOnly), periodWords(v.tab, d)})
		if v.query.Get("start") == d.Format(time.DateOnly) {
			chosen = d
		}
		d = begins(v.tab, d.AddDate(0, 0, -1))
	}
	which := &screensv1.PageFilter{Name: "start", Label: "Period", Value: chosen.Format(time.DateOnly)}
	for _, p := range periods {
		which.Options = append(which.Options, &screensv1.PageFilterOption{Value: p[0], Label: p[1]})
	}
	sent, err := rowsOf[report](v.ctx, v.s.DB, "reading the reports", reportSQL+`ORDER BY r.starts_on DESC`, region, v.tab)
	if err != nil {
		return nil, err
	}
	var now *report
	past := []*screensv1.PageRow{}
	for i, x := range sent {
		if x.Starts.Equal(chosen) {
			now = &sent[i]
		}
		read := regional.Badge("Not read yet", "warning")
		if x.ReadAt != nil {
			read = regional.Badge("Read by "+x.ReadBy, "success")
		}
		past = append(past, regional.RowOf(regional.Link(periodWords(v.tab, x.Starts), Root+"/reports?tab="+v.tab+"&start="+x.Starts.Format(time.DateOnly)), regional.Cell(x.By), regional.Cell(regional.When(&x.At)), read))
	}
	h := v.header("Teacher Learning Reports", "The figures come from the records. The manager adds what they mean and sends it to the Regional Vice President.")
	at := Root + "/reports/" + v.tab + "/" + chosen.Format(time.DateOnly)
	_, holds := v.access.Position(region)
	list := []Figure{}
	words := (*screensv1.PageBlock)(nil)
	switch {
	case now != nil:
		if err := json.Unmarshal(now.Figures, &list); err != nil {
			return nil, fail("reading a sent report", err)
		}
		words = facts("What the manager says", "Achievements", now.Achievements, "Challenges", now.Challenges, "Next steps", now.NextSteps, "Sent", regional.When(&now.At)+" by "+now.By)
		if now.ReadAt == nil && !holds && v.access.Leads(region) {
			h.Actions = []*screensv1.PageAction{desk.Button("Mark as read", at+"/read", true)}
		}
	default:
		if list, err = v.s.figures(v.ctx, v.s.DB, v.region, chosen, next(v.tab, chosen)); err != nil {
			return nil, err
		}
		if v.runs() {
			h.Actions = []*screensv1.PageAction{desk.Button("Send to the Regional Vice President", at+"/send", true)}
		}
	}
	return answer(h, v.filters(which), figureTable(periodWords(v.tab, chosen), list, v.region), words, regional.Paged("Reports sent", "None yet.", cols("Period", "Sent by", "Sent", "Read"), past, v.query, "sent_page")), nil
}

func figureTable(title string, list []Figure, places []place) *screensv1.PageBlock {
	heads := []string{"Figure"}
	for _, p := range places {
		heads = append(heads, "#"+p.Name)
	}
	rows := []*screensv1.PageRow{}
	for _, f := range list {
		cells := []*screensv1.PageCell{regional.Cell(f.Label)}
		for _, p := range places {
			cells = append(cells, regional.Cell(regional.Count(f.By[p.Code])))
		}
		rows = append(rows, regional.RowOf(append(cells, regional.Cell(regional.Count(f.Region)))...))
	}
	return regional.Table(title, "", cols(append(heads, "#Region")...), rows)
}

// figures are what happened in a period, each by the day it happened.
func (s *Service) figures(ctx context.Context, q orgstructure.Querier, places []place, start, end time.Time) ([]Figure, error) {
	from := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, homecountry.Zone())
	until := time.Date(end.Year(), end.Month(), end.Day(), 0, 0, 0, 0, homecountry.Zone())
	code := map[string]string{}
	for _, p := range places {
		code[p.ID] = p.Code
	}
	out := []Figure{}
	// a figure's rows are a country and a number; once counts what is one
	// thing for the region however many countries share it.
	for _, x := range []struct{ label, sql, once string }{
		{"Teachers registered", `SELECT a.country_id::text, count(DISTINCT a.teacher_id)::int FROM teacher_learning.application a WHERE a.created_at >= $2 AND a.created_at < $3 AND a.status NOT IN ('declined', 'withdrawn') AND a.country_id::text = ANY($1) GROUP BY 1`, ""},
		{"Registrations approved", `SELECT a.country_id::text, count(*)::int FROM teacher_learning.application a WHERE a.status = 'approved' AND a.decided_at >= $2 AND a.decided_at < $3 AND a.country_id::text = ANY($1) GROUP BY 1`, ""},
		{"Teachers onboarded", `SELECT a.country_id::text, count(DISTINCT a.teacher_id)::int FROM teacher_learning.application a WHERE a.onboarded_on >= ($2::timestamptz AT TIME ZONE '` + homecountry.ZoneName + `')::date AND a.onboarded_on < ($3::timestamptz AT TIME ZONE '` + homecountry.ZoneName + `')::date AND a.country_id::text = ANY($1) GROUP BY 1`, ""},
		{"Courses completed", `SELECT a.country_id::text, count(*)::int FROM teacher_learning.application a WHERE a.completed_on >= ($2::timestamptz AT TIME ZONE '` + homecountry.ZoneName + `')::date AND a.completed_on < ($3::timestamptz AT TIME ZONE '` + homecountry.ZoneName + `')::date AND a.country_id::text = ANY($1) GROUP BY 1`, ""},
		{"Certificates given", `SELECT a.country_id::text, count(*)::int FROM teacher_learning.application a WHERE a.certified_on >= ($2::timestamptz AT TIME ZONE '` + homecountry.ZoneName + `')::date AND a.certified_on < ($3::timestamptz AT TIME ZONE '` + homecountry.ZoneName + `')::date AND a.country_id::text = ANY($1) GROUP BY 1`, ""},
		{"New prospective schools", `SELECT p.country_id::text, count(*)::int FROM teacher_learning.prospect p WHERE p.created_at >= $2 AND p.created_at < $3 AND p.country_id::text = ANY($1) GROUP BY 1`, ""},
		{"Prospective schools that joined Edify", `SELECT p.country_id::text, count(DISTINCT p.id)::int FROM teacher_learning.prospect p JOIN teacher_learning.prospect_event e ON e.prospect_id = p.id AND e.status = 'linked' WHERE p.status = 'linked' AND e.at >= $2 AND e.at < $3 AND p.country_id::text = ANY($1) GROUP BY 1`, ""},
		{"Orientations held", `SELECT k.country_id::text, count(*)::int FROM org_structure.online_session s JOIN org_structure.online_session_country k ON k.session_id = s.id WHERE ` + orgstructure.LearningMeetings + ` AND s.status = 'completed' AND s.kind = 'orientation' AND s.starts_at >= $2 AND s.starts_at < $3 AND k.country_id::text = ANY($1) GROUP BY 1`,
			`SELECT count(DISTINCT s.id)::int FROM org_structure.online_session s JOIN org_structure.online_session_country k ON k.session_id = s.id WHERE ` + orgstructure.LearningMeetings + ` AND s.status = 'completed' AND s.kind = 'orientation' AND s.starts_at >= $2 AND s.starts_at < $3 AND k.country_id::text = ANY($1)`},
		{"Other meetings held", `SELECT k.country_id::text, count(*)::int FROM org_structure.online_session s JOIN org_structure.online_session_country k ON k.session_id = s.id WHERE ` + orgstructure.LearningMeetings + ` AND s.status = 'completed' AND s.kind <> 'orientation' AND s.starts_at >= $2 AND s.starts_at < $3 AND k.country_id::text = ANY($1) GROUP BY 1`,
			`SELECT count(DISTINCT s.id)::int FROM org_structure.online_session s JOIN org_structure.online_session_country k ON k.session_id = s.id WHERE ` + orgstructure.LearningMeetings + ` AND s.status = 'completed' AND s.kind <> 'orientation' AND s.starts_at >= $2 AND s.starts_at < $3 AND k.country_id::text = ANY($1)`},
		{"Attendance at them", `SELECT x.country_id, sum(x.n)::int FROM (SELECT p.country_id::text, count(*)::int FROM org_structure.meeting_person p JOIN org_structure.online_session s ON s.id = p.session_id WHERE ` + orgstructure.LearningMeetings + ` AND s.status = 'completed' AND p.attendance IN ('present', 'partial') AND p.removed_at IS NULL AND s.starts_at >= $2 AND s.starts_at < $3 AND p.country_id::text = ANY($1) GROUP BY 1
   UNION ALL SELECT k.country_id::text, COALESCE((k.counts->>'came')::int, 0) FROM org_structure.online_session s JOIN org_structure.online_session_country k ON k.session_id = s.id WHERE ` + orgstructure.LearningMeetings + ` AND s.status = 'completed' AND k.delivery <> 'here' AND s.starts_at >= $2 AND s.starts_at < $3 AND k.country_id::text = ANY($1)) x(country_id, n) GROUP BY 1`, ""},
		{"Classrooms seen", `SELECT o.country_id::text, count(*)::int FROM teacher_learning.observation o WHERE o.state = 'done' AND o.observed_on >= ($2::timestamptz AT TIME ZONE '` + homecountry.ZoneName + `')::date AND o.observed_on < ($3::timestamptz AT TIME ZONE '` + homecountry.ZoneName + `')::date AND o.country_id::text = ANY($1) GROUP BY 1`, ""},
		{"Teachers who gave feedback", `SELECT a.country_id::text, count(*)::int FROM teacher_learning.feedback g JOIN teacher_learning.application a ON a.id = g.application_id WHERE g.at >= $2 AND g.at < $3 AND a.country_id::text = ANY($1) GROUP BY 1`, ""},
	} {
		type line struct {
			Country string
			N       int
		}
		list, err := rowsOf[line](ctx, q, "counting "+x.label, x.sql, ids(places), from, until)
		if err != nil {
			return nil, err
		}
		f := Figure{Label: x.label, By: map[string]int{}}
		for _, y := range list {
			f.By[code[y.Country]] = y.N
			f.Region += y.N
		}
		if x.once != "" {
			if err := q.QueryRow(ctx, x.once, ids(places), from, until).Scan(&f.Region); err != nil {
				return nil, fail("counting "+x.label, err)
			}
		}
		out = append(out, f)
	}
	return out, nil
}

func (s *Service) reportRoutes() []desk.Route {
	r := Root + `/reports/(weekly|monthly|quarterly|annual)/(\d{4}-\d{2}-\d{2})`
	return []desk.Route{{Path: r + "/send", Drawer: s.sendForm, Save: s.saveSend}, {Path: r + "/read", Drawer: desk.Confirm("Mark as read", "", "The manager sees that you read it.", "Mark as read"), Save: s.saveRead}}
}

func (s *Service) sendForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	if _, _, err := s.runner(c); err != nil {
		return nil, err
	}
	start, ok := desk.ISODay(c.Args[1])
	if !ok {
		return nil, desk.Refuse("Choose the period again.")
	}
	return desk.Form("Send the report", periodWords(c.Args[0], start), "Send", desk.Area("achievements", "Achievements", "", true, 4000, ""), desk.Area("challenges", "Challenges", "", false, 4000, ""), desk.Area("next", "Next steps", "", true, 4000, ""),
		desk.Note("The figures are kept as they stand now, so the report does not change later.", "info")), nil
}

func (s *Service) saveSend(c *desk.Call) (desk.Answer, error) {
	r, m, err := s.runner(c)
	if err != nil {
		return desk.Answer{}, err
	}
	period := c.Args[0]
	start, ok := desk.ISODay(c.Args[1])
	if !ok || !begins(period, start).Equal(start) || start.After(c.Today()) {
		return desk.Answer{}, desk.Refuse("Choose the period again.")
	}
	v := c.Values
	if v.Text("achievements") == "" || v.Text("next") == "" {
		return desk.Answer{}, desk.Refuse("Say what was achieved, and what comes next.")
	}
	region := m[0].Region
	end := next(period, start)
	list, err := s.figures(c, c.Q, r.region, start, end)
	if err != nil {
		return desk.Answer{}, err
	}
	body, err := json.Marshal(list)
	if err != nil {
		return desk.Answer{}, err
	}
	var id string
	made, err := c.One(`INSERT INTO teacher_learning.report (region_id, period, starts_on, ends_on, figures, achievements, challenges, next_steps, by_user_id, submitted_at) VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10) ON CONFLICT (region_id, period, starts_on) DO NOTHING RETURNING id::text`,
		[]any{region, period, start, end.AddDate(0, 0, -1), body, cut(v.Text("achievements"), 4000), cut(v.Text("challenges"), 4000), cut(v.Text("next"), 4000), c.Person.UserID, c.Now}, &id)
	if err != nil {
		return desk.Answer{}, err
	}
	if !made {
		return desk.Answer{}, desk.Refuse("This report was sent already.")
	}
	leaders, err := desk.Column[string](c, `SELECT DISTINCT user_id FROM org_structure.appointment WHERE region_id::text = $1 AND position_key = $2 AND starts_on <= $3 AND (ends_on IS NULL OR ends_on >= $3)`, region, orgstructure.RVP, c.Today())
	if err != nil {
		return desk.Answer{}, err
	}
	c.Tells(desk.Notice{Event: "teacher_learning.report_sent", Category: "schedule", Priority: "normal", Title: "Teacher online learning report", Body: periodWords(period, start), Kind: "teacher_report", ID: period + ":" + start.Format(time.DateOnly), Sender: c.Person.UserID}, leaders...)
	return desk.Answer{Message: "Sent to the Regional Vice President."}, c.Audit("teacher_learning.report_sent", "TeacherReport", id, map[string]any{"period": period, "start": start.Format(time.DateOnly)})
}

func (s *Service) saveRead(c *desk.Call) (desk.Answer, error) {
	r, err := open(c, c.Q, c.Person, c.Today())
	if err != nil {
		return desk.Answer{}, err
	}
	for _, p := range r.region {
		if !r.access.Leads(p.Region) {
			continue
		}
		var id string
		if done, err := c.One(`UPDATE teacher_learning.report SET read_by = $4, read_at = $5 WHERE region_id::text = $1 AND period = $2 AND starts_on = $3::date AND read_at IS NULL AND by_user_id <> $4 RETURNING id::text`, []any{p.Region, c.Args[0], c.Args[1], c.Person.UserID, c.Now}, &id); err != nil {
			return desk.Answer{}, err
		} else if done {
			return desk.Answer{Message: "Marked as read."}, c.Audit("teacher_learning.report_read", "TeacherReport", id, nil)
		}
	}
	return desk.Answer{}, desk.Refuse("There is no unread report of yours here.")
}
