package regional

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
)

// Online is one country's online training in a year: sessions held, and the
// schools and people who came. Work the existing activities recorded as
// delivered online is counted beside it, never added to it.
type Online struct {
	Planned, Held, Cancelled            int
	Invited, Schools                    int
	Teachers, Leaders, Completed        int
	FollowUps, FollowUpsLate, Evaluated int
	Evaluation                          *float64
	Recorded, RecordedTeachers          int
}

func (s *Service) online(ctx context.Context, countries []string, fy string) (map[string]Online, error) {
	return cached(ctx, s, "online/"+fy+"/"+strings.Join(countries, ","), func(ctx context.Context) (map[string]Online, error) {
		out := map[string]Online{}
		rows, err := s.db.Query(ctx, `WITH `+work+`,
 held AS (SELECT x.*, s.status FROM org_structure.online_session_school x JOIN org_structure.online_session s ON s.id = x.session_id WHERE `+orgstructure.LearningMeetings+` AND s.fy = $2 AND s.status <> 'cancelled'),
 came AS (SELECT country_id::text AS country, count(DISTINCT school_id) AS invited,
   count(DISTINCT school_id) FILTER (WHERE status = 'completed' AND COALESCE(teachers_attended, 0) + COALESCE(leaders_attended, 0) > 0) AS schools,
   COALESCE(sum(teachers_attended) FILTER (WHERE status = 'completed'), 0) AS teachers, COALESCE(sum(leaders_attended) FILTER (WHERE status = 'completed'), 0) AS leaders,
   COALESCE(sum(completed) FILTER (WHERE status = 'completed'), 0) AS completed, avg(evaluation) FILTER (WHERE status = 'completed') AS evaluation, count(evaluation) FILTER (WHERE status = 'completed') AS evaluated,
   count(*) FILTER (WHERE follow_up <> '' AND follow_up_done_at IS NULL) AS follow_ups,
   count(*) FILTER (WHERE follow_up <> '' AND follow_up_done_at IS NULL AND follow_up_due < current_date) AS late FROM held GROUP BY 1),
 ran AS (SELECT c.country_id::text AS country, count(*) FILTER (WHERE s.status = 'planned') AS planned, count(*) FILTER (WHERE s.status = 'completed') AS held,
   count(*) FILTER (WHERE s.status = 'cancelled') AS cancelled FROM org_structure.online_session s JOIN org_structure.online_session_country c ON c.session_id = s.id WHERE `+orgstructure.LearningMeetings+` AND s.fy = $2 GROUP BY 1),
 recorded AS (SELECT w.country, count(*) AS n, COALESCE(sum(w.teachers_attended), 0) AS teachers FROM work w LEFT JOIN activity_catalogue_item i ON i.id = w.catalogue_item_id
   WHERE w.status = ANY($3::text[]) AND COALESCE(NULLIF(w.delivery_method_snapshot, ''), i.delivery_method) = 'online' GROUP BY w.country)
 SELECT c.id::text, COALESCE(r.planned, 0), COALESCE(r.held, 0), COALESCE(r.cancelled, 0), COALESCE(k.invited, 0), COALESCE(k.schools, 0), COALESCE(k.teachers, 0)::int,
  COALESCE(k.leaders, 0)::int, COALESCE(k.completed, 0)::int, COALESCE(k.follow_ups, 0), COALESCE(k.late, 0), COALESCE(k.evaluated, 0), k.evaluation::float8,
  COALESCE(a.n, 0), COALESCE(a.teachers, 0)::int
 FROM country_registry.country c LEFT JOIN came k ON k.country = c.id::text LEFT JOIN ran r ON r.country = c.id::text LEFT JOIN recorded a ON a.country = c.id::text
 WHERE c.id::text = ANY($1::text[])`, countries, fy, rules.Delivered)
		if err != nil {
			return nil, fmt.Errorf("regional: reading the online training: %w", err)
		}
		var id string
		var o Online
		_, err = pgx.ForEachRow(rows, []any{&id, &o.Planned, &o.Held, &o.Cancelled, &o.Invited, &o.Schools, &o.Teachers, &o.Leaders, &o.Completed, &o.FollowUps,
			&o.FollowUpsLate, &o.Evaluated, &o.Evaluation, &o.Recorded, &o.RecordedTeachers}, func() error {
			out[id] = o
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("regional: reading the online training: %w", err)
		}
		return out, nil
	})
}

// Session is one online session.
type Session struct {
	ID, RegionID, FY, Title, Course, Facilitator, Link, Intervention, Status, Outcome string
	Starts                                                                            time.Time
	Minutes                                                                           int
	Countries                                                                         []string
	CountryIDs                                                                        []string
	Schools, Attended, People, Completed                                              int
}

const sessionSQL = `SELECT s.id::text, s.region_id::text, s.fy, s.title, COALESCE(i.display_name, ''), s.facilitator, s.join_link, s.ssa_intervention, s.status, s.outcome, s.starts_at, s.minutes,
  ARRAY(SELECT c.name FROM org_structure.online_session_country x JOIN country_registry.country c ON c.id = x.country_id WHERE x.session_id = s.id ORDER BY c.name)::text[],
  ARRAY(SELECT x.country_id::text FROM org_structure.online_session_country x WHERE x.session_id = s.id),
  (SELECT count(*) FROM org_structure.online_session_school x WHERE x.session_id = s.id),
  (SELECT count(*) FROM org_structure.online_session_school x WHERE x.session_id = s.id AND COALESCE(x.teachers_attended, 0) + COALESCE(x.leaders_attended, 0) > 0),
  (SELECT COALESCE(sum(COALESCE(x.teachers_attended, 0) + COALESCE(x.leaders_attended, 0)), 0)::int FROM org_structure.online_session_school x WHERE x.session_id = s.id),
  (SELECT COALESCE(sum(x.completed), 0)::int FROM org_structure.online_session_school x WHERE x.session_id = s.id)
 FROM org_structure.online_session s LEFT JOIN activity_catalogue_item i ON i.id = s.catalogue_item_id WHERE `

var sessionStates = map[string][2]string{"planned": {"Planned", "info"}, "completed": {"Held", "success"}, "cancelled": {"Cancelled", "neutral"}}

func (v *view) sessions(where string, args ...any) ([]Session, error) {
	rows, err := v.s.db.Query(v.ctx, sessionSQL+where, args...)
	if err != nil {
		return nil, fmt.Errorf("regional: reading the online sessions: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Session])
}

func (v *view) onlineTraining(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) == 2 && args[0] == "sessions" {
		return v.session(args[1])
	}
	if len(args) > 0 {
		return nil, pagegate.ErrNotAvailable
	}
	list, err := v.s.online(v.ctx, v.ids(), v.fy)
	if err != nil {
		return nil, err
	}
	var held, planned, late int
	if err := v.s.db.QueryRow(v.ctx, `SELECT count(*) FILTER (WHERE s.status = 'completed'), count(*) FILTER (WHERE s.status = 'planned') FROM org_structure.online_session s
 WHERE `+orgstructure.LearningMeetings+` AND s.region_id = $1::uuid AND s.fy = $2 AND EXISTS (SELECT 1 FROM org_structure.online_session_country c WHERE c.session_id = s.id AND c.country_id::text = ANY($3))`,
		v.region.ID, v.fy, v.ids()).Scan(&held, &planned); err != nil {
		return nil, fmt.Errorf("regional: counting the online sessions: %w", err)
	}
	rows := []*screensv1.PageRow{}
	var t Online
	for _, c := range v.countries {
		o := list[c.ID]
		t.Invited += o.Invited
		t.Schools += o.Schools
		t.Teachers += o.Teachers
		t.Leaders += o.Leaders
		t.Completed += o.Completed
		t.FollowUps += o.FollowUps
		t.Recorded += o.Recorded
		late += o.FollowUpsLate
		rows = append(rows, row(link(c.Name, v.at(v.path, "country", c.Code)), cell(count(o.Held)), cell(of(o.Schools, o.Invited)), cell(count(o.Teachers)), cell(count(o.Leaders)),
			cell(percent(share(o.Completed, o.Teachers+o.Leaders))), cell(decimal(o.Evaluation)), cell(count(o.FollowUps)), cell(count(o.Recorded))))
	}
	sessions, err := v.sessions(orgstructure.LearningMeetings+` AND s.region_id = $1::uuid AND s.fy = $2 AND EXISTS (SELECT 1 FROM org_structure.online_session_country c WHERE c.session_id = s.id
  AND c.country_id::text = ANY($3)) ORDER BY s.status <> 'planned', CASE WHEN s.status = 'planned' THEN s.starts_at END, s.starts_at DESC, s.id`, v.region.ID, v.fy, v.ids())
	if err != nil {
		return nil, err
	}
	meetings := []*screensv1.PageRow{}
	for _, x := range sessions {
		s := sessionStates[x.Status]
		meetings = append(meetings, row(link(x.Title, Root+"/online-training/sessions/"+x.ID), cell(x.Course), cell(x.Starts.In(zone).Format("2 Jan 2006 15:04")),
			cell(strings.Join(x.Countries, ", ")), cell(of(x.Attended, x.Schools)), cell(count(x.People)), badge(s[0], s[1])))
	}
	h := v.header("Online Training", "Sessions, who attended and completed, and what is still owed to each school.")
	if v.may(orgstructure.OnlineManage) {
		h.Actions = append(h.Actions, desk.Button("Schedule session", Root+"/meetings/plan?kind=training", true))
	}
	courses, err := v.courses()
	if err != nil {
		return nil, err
	}
	return v.answer(h, v.filters(true), strip("",
		metric("Sessions held", count(held), plural(planned, "session planned", "sessions planned"), ""),
		metric("Schools reached", count(t.Schools), "Of "+count(t.Invited)+" invited", ""),
		metric("Participants", count(t.Teachers+t.Leaders), count(t.Teachers)+" teachers, "+count(t.Leaders)+" leaders", ""),
		metric("Completion", percent(share(t.Completed, t.Teachers+t.Leaders)), "Of those who attended", ""),
		metric("Follow-ups owed", count(t.FollowUps), plural(late, "overdue", "overdue"), "")),
		paged("Sessions", "No online session this year.", []*screensv1.PageColumn{col("Session"), col("Course"), col("When (" + homecountry.ClockName() + ")"), col("Countries"), num("Schools attended"), num("Participants"), col("State")}, meetings, v.query, "sessions_page"),
		table("By country", "No country in this region yet.", []*screensv1.PageColumn{col("Country"), num("Sessions held"), num("Schools attended"), num("Teachers"), num("Leaders"), num("Completion"), num("Evaluation (1–5)"), num("Follow-ups"), num("Online activities on plans")}, rows),
		courses), nil
}

// courses is the training catalogue the sessions choose from: the existing
// activity catalogue's courses.
func (v *view) courses() (*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, `SELECT i.display_name, i.training_category, i.ssa_indicator_label, i.target_audience, i.delivery_method = 'online',
  (SELECT count(*) FROM org_structure.online_session s WHERE s.catalogue_item_id = i.id AND s.region_id = $1::uuid AND s.fy = $2 AND s.status = 'completed')
 FROM activity_catalogue_item i WHERE i.status = 'active' AND (i.is_training_course OR i.delivery_method = 'online') ORDER BY 6 DESC, i.display_name, i.id`, v.region.ID, v.fy)
	if err != nil {
		return nil, fmt.Errorf("regional: reading the training catalogue: %w", err)
	}
	var name, category, indicator, audience string
	var online bool
	var held int
	out := []*screensv1.PageRow{}
	if _, err := pgx.ForEachRow(rows, []any{&name, &category, &indicator, &audience, &online, &held}, func() error {
		out = append(out, row(cell(name), cell(orNone(category)), cell(orNone(indicator)), cell(orNone(audience)), cell(count(held))))
		return nil
	}); err != nil {
		return nil, fmt.Errorf("regional: reading the training catalogue: %w", err)
	}
	return paged("Training catalogue", "No training course is active in the catalogue.", []*screensv1.PageColumn{col("Course"), col("Category"), col("SSA indicator"), col("Audience"), num("Sessions held")}, out, v.query, "courses_page"), nil
}

func (v *view) session(id string) (*screensv1.GetPageResponse, error) {
	list, err := v.sessions(`s.id::text = $1 AND s.region_id = $2::uuid`, id, v.region.ID)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || !overlaps(list[0].CountryIDs, orgstructure.IDs(v.allowed)) {
		return nil, pagegate.ErrNotAvailable
	}
	x := list[0]
	s := sessionStates[x.Status]
	h := &screensv1.PageHeader{Eyebrow: v.region.Name, Title: x.Title, Description: x.Course, BackLabel: "Online Training", BackHref: v.at(Root + "/online-training"),
		Badges: []*screensv1.PageBadge{{Text: s[0], Tone: s[1]}}}
	manages := v.may(orgstructure.OnlineManage)
	base := Root + "/online-training/sessions/" + x.ID
	if manages && x.Status == "planned" {
		h.Actions = append(h.Actions, desk.Button("Invite schools", base+"/invite", false), desk.Button("Cancel session", base+"/cancel", false), desk.Button("Mark as held", base+"/complete", true))
	}
	rows, err := v.s.db.Query(v.ctx, `SELECT x.school_id, s.name, c.name, x.teachers_attended, x.leaders_attended, x.completed, x.evaluation::float8, x.follow_up, x.follow_up_due, x.follow_up_done_at
 FROM org_structure.online_session_school x JOIN school s ON s.id = x.school_id JOIN country_registry.country c ON c.id = x.country_id
 WHERE x.session_id = $1::uuid AND x.country_id::text = ANY($2) ORDER BY c.name, s.name, s.id`, x.ID, orgstructure.IDs(v.allowed))
	if err != nil {
		return nil, fmt.Errorf("regional: reading a session's schools: %w", err)
	}
	var school, name, in, follow string
	var teachers, leaders, completed *int
	var evaluation *float64
	var due, done *time.Time
	out := []*screensv1.PageRow{}
	number := func(n *int) string {
		if n == nil {
			return none
		}
		return count(*n)
	}
	if _, err := pgx.ForEachRow(rows, []any{&school, &name, &in, &teachers, &leaders, &completed, &evaluation, &follow, &due, &done}, func() error {
		owed := badge("None", "neutral")
		if follow != "" {
			owed = badge("Due "+when(due), "warning")
			if done != nil {
				owed = badge("Done", "success")
			}
		}
		r := row(link(name, "/schools/"+school), cell(in), cell(number(teachers)), cell(number(leaders)), cell(number(completed)), cell(decimal(evaluation)), owed)
		if manages && x.Status != "cancelled" {
			desk.Act(r, desk.Menu("Record attendance", Root+"/online-training/attendance/"+x.ID+"/"+school))
			if follow != "" && done == nil {
				desk.Act(r, desk.Menu("Follow-up done", Root+"/online-training/followed-up/"+x.ID+"/"+school))
			}
		}
		if follow != "" {
			r.Details = []*screensv1.PageFact{{Label: "Follow-up", Value: follow}}
		}
		out = append(out, r)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("regional: reading a session's schools: %w", err)
	}
	facts := []*screensv1.PageFact{{Label: "Starts", Value: x.Starts.In(zone).Format("Monday 2 January 2006, 15:04") + " (" + homecountry.ClockName() + ")"}, {Label: "Length", Value: fmt.Sprintf("%d minutes", x.Minutes)},
		{Label: "Countries", Value: strings.Join(x.Countries, ", ")}, {Label: "Facilitator", Value: orNone(x.Facilitator)}, {Label: "SSA area", Value: orNone(x.Intervention)}}
	if strings.HasPrefix(x.Link, "https://") {
		facts = append(facts, &screensv1.PageFact{Label: "Join link", Value: "Open the meeting", Href: x.Link})
	}
	if x.Outcome != "" {
		facts = append(facts, &screensv1.PageFact{Label: "Outcome", Value: x.Outcome})
	}
	return v.answer(h, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Facts{Facts: &screensv1.PageFacts{Facts: facts}}},
		strip("", metric("Schools invited", count(x.Schools), "", ""), metric("Schools attended", count(x.Attended), percent(share(x.Attended, x.Schools))+" of those invited", ""),
			metric("Participants", count(x.People), "", ""), metric("Completed", count(x.Completed), percent(share(x.Completed, x.People))+" of participants", "")),
		paged("Schools", "No school is invited yet.", []*screensv1.PageColumn{col("School"), col("Country"), num("Teachers"), num("Leaders"), num("Completed"), num("Evaluation"), col("Follow-up")}, out, v.query, "schools_page")), nil
}

func overlaps(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if x == y {
				return true
			}
		}
	}
	return false
}
