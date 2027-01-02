package teacherlearning

import (
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/learnerstate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// advice is one suggestion: what was seen, what to do, whose it is and by
// when. It is worked out each time from the records, and changes none.
type advice struct {
	Subject, Name, Href, Country, Because string
	Due                                   *time.Time
}

type rule struct {
	Key, Seen, Do, Who string
	// of is what it is about: a teacher, a school or a prospective school.
	of string
	// columns and from read it, and where picks it.
	columns, from, where string
	// act is where the first step is made, with the subject's id at its end;
	// only is who can: the manager, or nobody in particular.
	act, only string
}

const (
	teacherPart = `t.id::text || ':' || a.id::text, t.name, '/teacher-learning/teachers/' || t.id::text, (SELECT c.name FROM country_registry.country c WHERE c.id = t.country_id), `
	dueIn       = `::timestamptz`
)

var rules = []rule{
	{"onboard", "Approved, but not onboarded", "Complete their TalentLMS onboarding", "Teacher Online Learning Manager", "teacher", teacherPart + `k.name || ', approved ' || to_char(a.decided_at, 'DD Mon YYYY'), a.decided_at + interval '7 days'`, from, `a.status = 'approved' AND a.onboarding IN ('awaiting', 'exported', 'created', 'existing')`, "", ""},
	{"orientation", "Missed the orientation", "Invite them to another one", "Teacher Online Learning Manager", "teacher", `t.id::text, t.name, '/teacher-learning/teachers/' || t.id::text, (SELECT c.name FROM country_registry.country c WHERE c.id = t.country_id), (SELECT 'Missed ' || max(m.title) FROM org_structure.meeting_person p JOIN org_structure.online_session m ON m.id = p.session_id WHERE p.teacher_id = t.id AND m.kind = 'orientation' AND p.outcome = 'again'), (SELECT max(m.starts_at) + interval '14 days' FROM org_structure.meeting_person p JOIN org_structure.online_session m ON m.id = p.session_id WHERE p.teacher_id = t.id AND m.kind = 'orientation' AND p.outcome = 'again')`, teacherFrom,
		`EXISTS (SELECT 1 FROM org_structure.meeting_person p JOIN org_structure.online_session m ON m.id = p.session_id WHERE p.teacher_id = t.id AND p.removed_at IS NULL AND m.kind = 'orientation' AND m.status = 'completed' AND p.outcome = 'again') AND NOT EXISTS (SELECT 1 FROM org_structure.meeting_person p JOIN org_structure.online_session m ON m.id = p.session_id WHERE p.teacher_id = t.id AND p.removed_at IS NULL AND m.kind = 'orientation' AND (p.outcome = 'done' OR m.status = 'planned' AND m.starts_at > now()))`, "/regional/meetings/plan?kind=orientation&teachers=", "manager"},
	{"account", "Cannot get into TalentLMS", "Schedule technical support", "Teacher Online Learning Manager", "teacher", teacherPart + `k.name || CASE WHEN a.onboarding IN ('correction', 'failed') THEN ': ' || COALESCE(NULLIF(a.note, ''), 'onboarding did not work') ELSE ': not activated since ' || to_char(a.onboarded_on, 'DD Mon YYYY') END, COALESCE(a.onboarded_on` + dueIn + ` + interval '14 days', a.updated_at + interval '7 days')`, from,
		`a.status = 'approved' AND a.completed_on IS NULL AND a.started_on IS NULL AND COALESCE(a.percent, 0) = 0 AND (a.onboarding IN ('correction', 'failed') OR a.onboarding IN ('enrolled', 'invited') AND a.onboarded_on < current_date - 7)`, "/regional/meetings/plan?kind=meeting&title=TalentLMS+support&teachers=", "manager"},
	{"inactive", "Stopped learning", "Follow up with them", "Teacher Online Learning Manager", "teacher", teacherPart + `k.name || ': last active ' || COALESCE(to_char(a.last_active_on, 'DD Mon YYYY'), 'never') || ', reported ' || to_char(a.progress_as_of, 'DD Mon YYYY'), a.progress_as_of` + dueIn + ` + interval '14 days'`, from, learnerstate.Of("inactive"), "/regional/meetings/plan?kind=followup&teachers=", "manager"},
	{"refresher", "A low assessment", "Recommend refresher learning", "Teacher Online Learning Manager", "teacher", teacherPart + `k.name || ': ' || a.score || ' of 100, where ' || k.pass_mark || ' needs none', a.updated_at + interval '14 days'`, from, `a.status = 'approved' AND a.score < k.pass_mark`, "/regional/meetings/plan?kind=training&title=Refresher&teachers=", "manager"},
	{"look", "Completed, but nobody has seen their teaching", "Look at their classroom on the next visit", "The school's CCEO", "teacher", teacherPart + `k.name || ' completed ' || to_char(a.completed_on, 'DD Mon YYYY') || COALESCE(', officer ' || (SELECT u.name FROM staff_profile f JOIN "user" u ON u.id = f.user_id WHERE f.id = s.account_owner_id), ', and the school has no officer'), (SELECT o.due_on` + dueIn + ` FROM teacher_learning.observation o WHERE o.application_id = a.id)`, from, `EXISTS (SELECT 1 FROM teacher_learning.observation o WHERE o.application_id = a.id AND o.state = 'wanted')`, "", ""},
	{"coach", "Struggles to use it in class", "Coach the teacher", "The school's CCEO and Program Lead", "teacher", teacherPart + `k.name || ': ' || (SELECT CASE o.rating WHEN 1 THEN 'not yet' ELSE 'beginning to' END || COALESCE('. ' || NULLIF(o.support, ''), '') FROM teacher_learning.observation o WHERE o.application_id = a.id), (SELECT o.observed_on` + dueIn + ` + interval '30 days' FROM teacher_learning.observation o WHERE o.application_id = a.id)`, from, `EXISTS (SELECT 1 FROM teacher_learning.observation o WHERE o.application_id = a.id AND o.state = 'done' AND o.rating <= 2)`, "", ""},
	{"mentor", "Teaches it well and helps others", "Consider them as a mentor", "The school's Program Lead", "teacher", teacherPart + `k.name || COALESCE(', assessment ' || a.score, ''), NULL::timestamptz`, from, `EXISTS (SELECT 1 FROM teacher_learning.observation o WHERE o.application_id = a.id AND o.state = 'done' AND o.rating = 4)`, "", ""},
	{"verify", "A school teachers named is not in Edify", "Verify the school", "Impact Assessment", "prospect", `p.id::text, p.name, '/teacher-learning/prospects/' || p.id::text, (SELECT c.name FROM country_registry.country c WHERE c.id = p.country_id), (SELECT count(DISTINCT w.teacher_id) FROM teacher_learning.teacher_school w WHERE w.prospect_id = p.id AND w.ends_on IS NULL) || ' registered there', p.created_at + interval '14 days'`, prospectFrom, `p.status IN ('identified', 'review', 'verification') AND EXISTS (SELECT 1 FROM teacher_learning.teacher_school w WHERE w.prospect_id = p.id AND w.ends_on IS NULL)`, "", ""},
	{"engage", "Several teachers of one school learn online", "Talk with the school about learning together", "The school's CCEO", "school", `s.id, s.name, '/schools/' || s.id, r.country, (SELECT count(DISTINCT a.teacher_id) FROM teacher_learning.teacher_school w JOIN teacher_learning.application a ON a.teacher_id = w.teacher_id AND ` + learnerstate.Of("registered") + ` WHERE w.school_id = s.id AND w.ends_on IS NULL) || ' teachers', NULL::timestamptz`, `school s JOIN region r ON r.id = s.region_id`, `s.closed_at IS NULL AND s.id IN (SELECT w.school_id FROM teacher_learning.teacher_school w JOIN teacher_learning.application a ON a.teacher_id = w.teacher_id AND ` + learnerstate.Of("registered") + ` WHERE w.school_id IS NOT NULL AND w.ends_on IS NULL GROUP BY w.school_id HAVING count(DISTINCT a.teacher_id) >= 3)`, "", ""},
	{"invite", "No teacher of the school learns online", "Send its teachers the registration link", "The school's CCEO", "school", `s.id, s.name, '/schools/' || s.id, r.country, COALESCE(NULLIF(s.school_type, ''), 'school') || ', ' || COALESCE(d.name, ''), NULL::timestamptz`, `school s JOIN region r ON r.id = s.region_id LEFT JOIN district d ON d.id = s.district_id`, `s.closed_at IS NULL AND NOT EXISTS (SELECT 1 FROM teacher_learning.teacher_school w JOIN teacher_learning.application a ON a.teacher_id = w.teacher_id AND ` + learnerstate.Of("registered") + ` WHERE w.school_id = s.id AND w.ends_on IS NULL)`, "", ""},
}

// ruleOf is a rule by its key.
func ruleOf(key string) rule {
	return rules[slices.IndexFunc(rules, func(r rule) bool { return r.Key == key })]
}

func (r rule) scoped(v *view, w *where) {
	switch r.of {
	case "teacher":
		v.scope(w)
	case "prospect":
		v.prospectScope(w)
	case "school":
		w.and(country.SchoolIn("s", "%[1]s::text[]"), ids(v.places))
		w.and("s.deleted_at IS NULL")
		if v.owned {
			w.and(answersFor, v.p.UserID)
		}
	}
	w.list = append(w.list, "("+r.where+")")
	subject := strings.SplitN(r.columns, ", ", 2)[0]
	w.and(`NOT EXISTS (SELECT 1 FROM teacher_learning.advice_done z WHERE z.kind = %s AND z.subject = `+subject+` AND z.at > now() - interval '90 days')`, r.Key)
}

func (v *view) recommendations() (*screensv1.GetPageResponse, error) {
	chosen := v.query.Get("kind")
	rows := []*screensv1.PageRow{}
	blocks := []*screensv1.PageBlock{}
	kinds := desk.Choices{}
	for _, r := range rules {
		kinds = append(kinds, [2]string{r.Key, r.Seen})
		w := where{}
		r.scoped(v, &w)
		if chosen == "" {
			n := 0
			if err := v.s.DB.QueryRow(v.ctx, `SELECT count(*)::int FROM `+r.from+` WHERE `+w.sql(), w.args...).Scan(&n); err != nil {
				return nil, fail("counting "+r.Key, err)
			}
			if n > 0 {
				rows = append(rows, regional.RowOf(regional.Link(r.Seen, v.at("/monitoring", "tab", "recommendations", "kind", r.Key)), regional.Cell(regional.Count(n)), regional.Cell(r.Do), regional.Cell(r.Who)))
			}
			continue
		}
		if r.Key != chosen {
			continue
		}
		list, pager, total, err := window[advice](v, "reading "+r.Key, "advice_page", r.columns, r.from, w, "6 NULLS LAST, 2, 1")
		if err != nil {
			return nil, err
		}
		lines := []*screensv1.PageRow{}
		for _, x := range list {
			lines = append(lines, v.adviceRow(r, x))
		}
		blocks = append(blocks, facts(r.Seen, "What to do", r.Do, "Whose it is", r.Who), tableOf(r.Seen, "Nothing to suggest now.", pager, total, cols("About", "Country", "Because", "By"), lines))
	}
	if chosen == "" {
		blocks = append(blocks, regional.Table("Recommendations", "Nothing to suggest now.", cols("What was seen", "#How many", "What to do", "Whose it is"), rows))
	}
	h := v.header("Recommendations", "Worked out from the records each time this page opens. Nothing is done until somebody does it.")
	return answer(h, append([]*screensv1.PageBlock{v.filters(v.filter("kind", "What was seen", "Everything", kinds))}, blocks...)...), nil
}

func (v *view) adviceRow(r rule, x advice) *screensv1.PageRow {
	about := regional.Link(x.Name, x.Href)
	if r.of == "teacher" && v.owned {
		about = regional.Link(x.Name, x.Href+"?tab=recommendations")
	}
	due := regional.Cell(day(x.Due))
	if x.Due != nil && x.Due.Before(v.now) {
		due = regional.Badge(day(x.Due), "danger")
	}
	row := regional.RowOf(about, regional.Cell(x.Country), regional.Cell(x.Because), due)
	teacher, _, _ := strings.Cut(x.Subject, ":")
	if r.act != "" && r.only == "manager" && v.runs() {
		desk.Act(row, desk.Menu(r.Do, r.act+teacher))
	}
	if v.runs() || v.owned {
		desk.Act(row, desk.Menu("Set aside", Root+"/advice/"+r.Key+"/"+x.Subject))
	}
	return row
}

// adviceOn is every suggestion about one teacher.
func (v *view) adviceOn(cond string, args ...any) (*screensv1.PageBlock, error) {
	rows := []*screensv1.PageRow{}
	for _, r := range rules {
		if r.of != "teacher" {
			continue
		}
		w := where{}
		r.scoped(v, &w)
		w.and(cond, args...)
		list, err := rowsOf[advice](v.ctx, v.s.DB, "reading "+r.Key, `SELECT `+r.columns+` FROM `+r.from+` WHERE `+w.sql(), w.args...)
		if err != nil {
			return nil, err
		}
		for _, x := range list {
			row := v.adviceRow(r, x)
			row.Cells = append([]*screensv1.PageCell{regional.Cell(r.Seen), regional.Cell(r.Do), regional.Cell(r.Who)}, row.Cells[2:]...)
			rows = append(rows, row)
		}
	}
	return regional.Table("Recommendations", "Nothing to suggest for this teacher now.", cols("What was seen", "What to do", "Whose it is", "Because", "By"), rows), nil
}

func (s *Service) adviceRoutes() []desk.Route {
	return []desk.Route{{Path: Root + `/advice/([a-z]+)/([0-9A-Za-z:_-]{1,80})`, Drawer: s.asideForm, Save: s.saveAside}}
}

func (s *Service) asideForm(*desk.Call) (*screensv1.PageDrawer, error) {
	return desk.Form("Set aside", "It comes back after 90 days if nothing changed.", "Set aside", desk.Area("note", "Why", "", true, 500, "")), nil
}

func (s *Service) saveAside(c *desk.Call) (desk.Answer, error) {
	i := slices.IndexFunc(rules, func(r rule) bool { return r.Key == c.Args[0] })
	note := cut(c.Values.Text("note"), 500)
	if i < 0 || note == "" {
		return desk.Answer{}, desk.Refuse("Say why.")
	}
	r := rules[i]
	who, err := open(c, c.Q, c.Person, c.Today())
	if err != nil {
		return desk.Answer{}, err
	}
	// It must be one the person sees, and may act on.
	v := &view{reader: who, ctx: c, s: s, now: c.Now, places: who.managed()}
	if len(v.places) == 0 {
		v.places, v.owned = who.home, slices.Contains(overSchools, who.role)
		if !v.owned || c.Person.InActingAppointment {
			return desk.Answer{}, desk.Refuse(desk.NoPage)
		}
	}
	w := where{}
	r.scoped(v, &w)
	w.and(strings.SplitN(r.columns, ", ", 2)[0]+" = %s", c.Args[1])
	if found, err := c.One(`SELECT true FROM `+r.from+` WHERE `+w.sql()+` LIMIT 1`, w.args, new(bool)); err != nil {
		return desk.Answer{}, err
	} else if !found {
		return desk.Answer{}, desk.Refuse("This suggestion is not there any more.")
	}
	if _, err := c.Exec(`INSERT INTO teacher_learning.advice_done AS z (kind, subject, note, by_user_id, at) VALUES ($1, $2, $3, $4, $5) ON CONFLICT (kind, subject) DO UPDATE SET note = EXCLUDED.note, by_user_id = EXCLUDED.by_user_id, at = EXCLUDED.at`, r.Key, c.Args[1], note, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Set aside for 90 days."}, c.Audit("teacher_learning.advice_set_aside", "TeacherAdvice", cut(c.Args[1], 64), map[string]any{"kind": r.Key, "note": note})
}
