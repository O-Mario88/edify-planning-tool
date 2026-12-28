package teacherlearning

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// learnt is what a file, or a person, says of one teacher on one cohort. What
// it does not say is left out, and changes nothing.
type learnt struct {
	ID          string     `json:"id"`
	Percent     *int       `json:"percent"`
	Score       *float64   `json:"score"`
	Active      *time.Time `json:"active"`
	Started     *time.Time `json:"started"`
	Completed   *time.Time `json:"completed"`
	Certified   *time.Time `json:"certified"`
	Certificate string     `json:"certificate"`
}

func (x learnt) empty() bool {
	return x.Percent == nil && x.Score == nil && x.Active == nil && x.Started == nil && x.Completed == nil && x.Certified == nil && x.Certificate == ""
}

// learn keeps what was true on a day. A report older than the one already
// known adds to the history, fills in what nobody had said, and never takes
// the place of something newer. It answers how many now stand differently.
func (s *Service) learn(c *desk.Call, list []learnt, asOf time.Time, upload string) (int, error) {
	if len(list) == 0 {
		return 0, nil
	}
	body, err := json.Marshal(list)
	if err != nil {
		return 0, err
	}
	var from *string
	if upload != "" {
		from = &upload
	}
	const said = `jsonb_to_recordset($1::jsonb) AS x(id uuid, percent int, score numeric, active timestamptz, started timestamptz, completed timestamptz, certified timestamptz, certificate text)`
	const utc = ` AT TIME ZONE 'UTC')::date`
	if missing, err := c.One(`SELECT t.name FROM `+said+` JOIN teacher_learning.application a ON a.id = x.id JOIN teacher_learning.teacher t ON t.id = a.teacher_id WHERE x.certified IS NOT NULL AND x.completed IS NULL AND a.completed_on IS NULL LIMIT 1`, []any{body}, new(string)); err != nil {
		return 0, err
	} else if missing {
		return 0, desk.Refuse("A certificate needs the day the course was completed.")
	}
	if _, err := c.Exec(`INSERT INTO teacher_learning.progress (application_id, upload_id, as_of, last_active_on, percent, score, by_user_id, at) SELECT x.id, $2::uuid, $3, (x.active`+utc+`, x.percent, x.score, $4, $5 FROM `+said+` WHERE x.percent IS NOT NULL OR x.score IS NOT NULL OR x.active IS NOT NULL`, body, from, asOf, c.Person.UserID, c.Now); err != nil {
		return 0, err
	}
	type changed struct {
		ID, Teacher         string
		Newer               bool
		Completed, Certifed bool
	}
	done, err := desk.Rows[changed](c, `WITH was AS (SELECT a.id, a.completed_on, a.certified_on, $2::date >= COALESCE(a.progress_as_of, '-infinity'::date) AS newer FROM teacher_learning.application a JOIN `+said+` ON x.id = a.id)
 UPDATE teacher_learning.application a SET
  percent = CASE WHEN was.newer THEN COALESCE(x.percent, a.percent) ELSE COALESCE(a.percent, x.percent) END, score = CASE WHEN was.newer THEN COALESCE(x.score, a.score) ELSE COALESCE(a.score, x.score) END,
  last_active_on = GREATEST(a.last_active_on, (x.active`+utc+`), started_on = CASE WHEN was.newer THEN COALESCE((x.started`+utc+`, a.started_on) ELSE COALESCE(a.started_on, (x.started`+utc+`) END,
  completed_on = CASE WHEN was.newer THEN COALESCE((x.completed`+utc+`, a.completed_on) ELSE COALESCE(a.completed_on, (x.completed`+utc+`) END, completion_confirmed_by = CASE WHEN x.completed IS NOT NULL THEN COALESCE(a.completion_confirmed_by, $3) ELSE a.completion_confirmed_by END,
  certified_on = CASE WHEN was.newer THEN COALESCE((x.certified`+utc+`, a.certified_on) ELSE COALESCE(a.certified_on, (x.certified`+utc+`) END, certificate_no = CASE WHEN x.certificate <> '' AND (was.newer OR a.certificate_no = '') THEN x.certificate ELSE a.certificate_no END,
  progress_as_of = CASE WHEN x.percent IS NOT NULL OR x.active IS NOT NULL THEN GREATEST(a.progress_as_of, $2::date) ELSE a.progress_as_of END, updated_at = $4
 FROM `+said+` JOIN was ON was.id = x.id WHERE a.id = x.id
 RETURNING a.id::text, a.teacher_id::text, was.newer, was.completed_on IS NULL AND a.completed_on IS NOT NULL, was.certified_on IS NULL AND a.certified_on IS NOT NULL`, body, asOf, c.Person.UserID, c.Now)
	if err != nil {
		return 0, err
	}
	n, finished := 0, []string{}
	for _, x := range done {
		if x.Newer || x.Completed || x.Certifed {
			n++
		}
		if x.Completed {
			finished = append(finished, x.ID)
			if err := event(c, x.ID, "completed", ""); err != nil {
				return 0, err
			}
			if err := s.write(c, x.Teacher, "completed:"+x.ID, "You finished your course", "Well done on finishing your course. Tell us in one minute whether it helped: "+s.BaseURL+FeedbackPath+s.token("feedback", x.ID)); err != nil {
				return 0, err
			}
		}
		if x.Certifed {
			if err := event(c, x.ID, "certified", ""); err != nil {
				return 0, err
			}
		}
	}
	return n, s.wantLooksWhere(c, "a.id::text = ANY($1)", finished)
}

// FeedbackPath is where a teacher says what they thought of a course.
const FeedbackPath = "/learn/feedback/"

// token opens one page of one registration: its id, and a signature nobody
// can make without the key.
func (s *Service) token(purpose, application string) string {
	short := orgstructure.ShortID(application)
	return short + "." + s.sign(purpose, short)
}

func (s *Service) sign(purpose, short string) string {
	mac := hmac.New(sha256.New, s.Key)
	mac.Write([]byte("edify-teacher-" + purpose + "/v1/" + short))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:18])
}

func (s *Service) applicationOf(purpose, token string) (string, bool) {
	short, signed, ok := strings.Cut(token, ".")
	if !ok || !hmac.Equal([]byte(signed), []byte(s.sign(purpose, short))) {
		return "", false
	}
	id := orgstructure.LongID(short)
	return id, len(id) == 36
}

// wantLooks asks for a look at the teaching of a school's teachers who
// completed a course.
func (s *Service) wantLooks(c *desk.Call, school string) error {
	return s.wantLooksWhere(c, "s.id = $1", school)
}

// visitDay is a planned activity's day.
var visitDay = `COALESCE(act.planned_date, (act.scheduled_date AT TIME ZONE '` + homecountry.ZoneName + `')::date)`

// wantLooksWhere asks the officer of each school to look at how a teacher
// teaches once they completed a course. It is done on the next visit planned
// there, or on one made within six weeks: this plans no visit, books no cost
// and counts toward nobody's targets.
func (s *Service) wantLooksWhere(c *desk.Call, where string, arg any) error {
	type asked struct{ Officer, School, Teacher string }
	list, err := desk.Rows[asked](c, `WITH made AS (INSERT INTO teacher_learning.observation AS o (application_id, teacher_id, country_id, school_id, officer_id, due_on, activity_id, created_at, updated_at)
 SELECT a.id, a.teacher_id, a.country_id, s.id, f.user_id, COALESCE(v.day, $2::date + 42), v.id, $3, $3
 FROM teacher_learning.application a JOIN teacher_learning.teacher_school w ON w.teacher_id = a.teacher_id AND w.ends_on IS NULL JOIN school s ON s.id = w.school_id AND s.deleted_at IS NULL LEFT JOIN staff_profile f ON f.id = s.account_owner_id
 LEFT JOIN LATERAL (SELECT act.id, `+visitDay+` AS day FROM activity act WHERE act.school_id = s.id AND act.deleted_at IS NULL AND act.activity_type = ANY($4) AND act.status = ANY($5) AND `+visitDay+` BETWEEN $2::date AND $2::date + 90 ORDER BY 2, 1 LIMIT 1) v ON true
 WHERE a.status = 'approved' AND a.completed_on IS NOT NULL AND `+where+`
 ON CONFLICT (application_id) DO UPDATE SET school_id = EXCLUDED.school_id, officer_id = EXCLUDED.officer_id, due_on = EXCLUDED.due_on, activity_id = EXCLUDED.activity_id, state = 'wanted', updated_at = EXCLUDED.updated_at WHERE o.state = 'dropped'
 RETURNING o.officer_id, o.school_id, o.teacher_id)
 SELECT made.officer_id, s.name, t.name FROM made JOIN school s ON s.id = made.school_id JOIN teacher_learning.teacher t ON t.id = made.teacher_id WHERE made.officer_id IS NOT NULL ORDER BY 1, 2, 3`, arg, c.Today(), c.Now, regional.VisitTypes(), regional.NotStartedStatuses())
	if err != nil {
		return err
	}
	for i := 0; i < len(list); {
		j, names := i, []string{}
		for ; j < len(list) && list[j].Officer == list[i].Officer; j++ {
			names = append(names, list[j].Teacher+" at "+list[j].School)
		}
		c.Tells(desk.Notice{Event: "teacher_learning.look_wanted", Category: "schedule", Priority: "normal", Title: "Look at " + regional.Plural(len(names), "teacher's", "teachers'") + " teaching on your next visit", Body: cut(shortList(names)+". They finished an online course.", 500), Kind: "teacher_look", ID: list[i].Officer, Sender: c.Person.UserID}, list[i].Officer)
		i = j
	}
	return nil
}
