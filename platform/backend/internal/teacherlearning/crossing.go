package teacherlearning

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/meetings"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/parcels"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Where each country keeps its own copy of Edify, a cohort for several is
// made once, in one of them. The others are sent the cohort and its course,
// register their own teachers for it by a link of their own, and send back
// how many there are. Each copy also sends its year's totals. No teacher is
// ever named to another country.

// theirs is the refusal of a change to another country's cohort.
func (h cohort) theirs() error {
	if h.Origin == "" {
		return nil
	}
	return desk.Refuse("This cohort was made in another country's copy of Edify, and is changed there.")
}

// ownCohort is one the caller runs and this copy made.
func (s *Service) ownCohort(c *desk.Call, id string) (cohort, []place, error) {
	h, m, err := s.oneCohort(c, id)
	if err == nil {
		err = h.theirs()
	}
	return h, m, err
}

// away is whether a country keeps its own copy, which this one is not.
func (s *Service) away(p place) bool {
	return s.Meetings != nil && s.Meetings.Joined && p.Code != homecountry.Code
}

func parcel(kind, id, to string, body any) (parcels.Parcel, error) {
	raw, err := json.Marshal(body)
	return parcels.Parcel{Kind: kind, ID: id, To: to, Body: raw}, err
}

// Outgoing is what this copy has for the others: its cohorts for them, its
// counts of theirs, and its totals for each of the countries open now.
func (s *Service) Outgoing(c *desk.Call, open []string) ([]parcels.Parcel, error) {
	out := []parcels.Parcel{}
	add := func(kind, id, to string, body any) error {
		p, err := parcel(kind, id, to, body)
		out = append(out, p)
		return err
	}
	type line struct {
		ID, To, Code, Name, Course, CourseName, Focus string
		Areas                                         []string
		Pass, Revision, Capacity, Seats, PerSchool    int
		Opens, Closes, Starts, Ends                   time.Time
		Waitlist, Unlisted, Dropped                   bool
		Status                                        string
		Countries                                     []string
	}
	mine, err := desk.Rows[line](c, `SELECT h.id::text, k.code, h.code, h.name, u.code, u.name, u.focus, u.interventions, u.pass_mark, h.revision, h.capacity, x.seats, h.per_school, h.opens_on, h.closes_on, h.starts_on, h.ends_on, h.waitlist, h.unlisted, x.dropped, h.status,
  ARRAY(SELECT z.code FROM teacher_learning.cohort_country y JOIN country_registry.country z ON z.id = y.country_id WHERE y.cohort_id = h.id AND NOT y.dropped ORDER BY z.code)::text[]
 FROM teacher_learning.cohort h JOIN teacher_learning.course u ON u.id = h.course_id JOIN teacher_learning.cohort_country x ON x.cohort_id = h.id AND x.delivery <> 'here' JOIN country_registry.country k ON k.id = x.country_id
 WHERE h.origin = '' AND (h.status <> 'archived' OR h.updated_at > $1) ORDER BY h.created_at, h.id, k.code`, c.Now.AddDate(0, 0, -60))
	if err != nil {
		return nil, err
	}
	iso := func(t time.Time) string { return t.Format(time.DateOnly) }
	for _, x := range mine {
		if err := add(parcels.OfCohort, x.ID, x.To, parcels.Cohort{ID: x.ID, Revision: x.Revision, Code: x.Code, Name: x.Name, Course: x.Course, CourseName: x.CourseName, Focus: x.Focus, Interventions: x.Areas, PassMark: x.Pass, Opens: iso(x.Opens), Closes: iso(x.Closes), Starts: iso(x.Starts), Ends: iso(x.Ends),
			Seats: x.Seats, PerSchool: x.PerSchool, Waitlist: x.Waitlist, Unlisted: x.Unlisted, Status: x.Status, Countries: x.Countries, Dropped: x.Dropped}); err != nil {
			return nil, err
		}
	}
	type tallied struct {
		ID, Origin, Link string
		parcels.Learning
		Waiting, Schools, Prospects int
	}
	theirs, err := desk.Rows[tallied](c, `SELECT h.id::text, h.origin, COALESCE((SELECT l.code FROM teacher_learning.link l WHERE l.cohort_id = h.id AND l.revoked_at IS NULL AND h.status = 'open' ORDER BY l.created_at DESC LIMIT 1), ''), `+funnelSQL+`, (count(*) FILTER (WHERE a.status = 'waitlisted'))::int,
  (count(DISTINCT w.school_id) FILTER (WHERE a.status NOT IN ('declined', 'withdrawn')))::int, (count(DISTINCT w.prospect_id) FILTER (WHERE w.school_id IS NULL AND a.status NOT IN ('declined', 'withdrawn')))::int
 FROM teacher_learning.cohort h LEFT JOIN teacher_learning.application a ON a.cohort_id = h.id LEFT JOIN teacher_learning.teacher_school w ON w.teacher_id = a.teacher_id AND w.ends_on IS NULL WHERE h.origin <> '' GROUP BY h.id ORDER BY h.id`)
	if err != nil {
		return nil, err
	}
	for _, x := range theirs {
		link := ""
		if x.Link != "" {
			link = s.BaseURL + RegisterPath + x.Link
		}
		if err := add(parcels.OfCohortCounts, x.ID, x.Origin, parcels.CohortCounts{Learning: x.Learning, Waiting: x.Waiting, Schools: x.Schools, Prospects: x.Prospects, Link: link}); err != nil {
			return nil, err
		}
	}
	others := slices.DeleteFunc(slices.Clone(open), func(code string) bool { return code == homecountry.Code })
	if len(others) == 0 {
		return out, nil
	}
	var home place
	if found, err := c.One(`SELECT id::text, code, name FROM country_registry.country WHERE code = $1`, []any{homecountry.Code}, &home.ID, &home.Code, &home.Name); err != nil || !found {
		return out, err
	}
	// The year now, and the one before it, whose teachers still finish.
	now, _ := strconv.Atoi(schooldirectory.OperationalFY(c.Now))
	for _, fy := range []string{strconv.Itoa(now), strconv.Itoa(now - 1)} {
		x, err := s.learning(c, home, fy)
		if err != nil {
			return nil, err
		}
		for _, to := range others {
			if err := add(parcels.OfLearning, "FY"+fy, to, x); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// learning is one country's year, as its own dashboard counts it.
func (s *Service) learning(c *desk.Call, in place, fy string) (parcels.CountryLearning, error) {
	v := &view{reader: &reader{}, ctx: c, s: s, now: c.Now, fy: fy, places: []place{in}}
	t, err := v.totals(v.yearly())
	if err != nil {
		return parcels.CountryLearning{}, err
	}
	by, err := v.funnelBy("k.code", v.yearly())
	if err != nil {
		return parcels.CountryLearning{}, err
	}
	out := parcels.CountryLearning{Learning: parcels.Learning{Registered: t.Registered, Approved: t.Approved, Onboarded: t.Onboarded, Started: t.Started, Completed: t.Completed, Certified: t.Certified},
		Active: t.Active, Unknown: t.Unknown, Schools: t.Schools, Prospects: t.Prospects, Learners: t.Learners, Courses: map[string]parcels.Learning{}}
	for code, f := range by {
		out.Courses[code] = parcels.Learning(f)
	}
	return out, nil
}

// Reached notes how far each country's copy has got with the cohorts sent to
// it.
func (s *Service) Reached(c *desk.Call, list []parcels.Receipt) error {
	for _, r := range list {
		if _, err := c.Exec(`UPDATE teacher_learning.cohort_country x SET delivery = $3::text, problem = $4::text, sent_revision = CASE WHEN $3::text = 'sent' THEN h.revision ELSE x.sent_revision END
 FROM teacher_learning.cohort h, country_registry.country k WHERE h.id = x.cohort_id AND k.id = x.country_id AND h.id::text = $1 AND h.origin = '' AND k.code = $2 AND x.delivery <> 'here' AND (x.delivery <> $3::text OR x.problem <> $4::text OR $3::text = 'sent' AND x.sent_revision <> h.revision)`,
			r.ID, r.To, map[bool]string{true: "sent", false: "waiting"}[r.Taken], cut(r.Problem, 300)); err != nil {
			return err
		}
	}
	return nil
}

// Counted keeps what another country's copy counted for a cohort of this
// one's.
func (s *Service) Counted(c *desk.Call, from, id string, n parcels.CohortCounts) error {
	if n.Link != "" && !strings.HasPrefix(n.Link, "https://") && !strings.HasPrefix(n.Link, "http://") {
		return desk.Refuse("The registration link could not be read.")
	}
	raw, err := json.Marshal(n)
	if err != nil {
		return err
	}
	done, err := c.Exec(`UPDATE teacher_learning.cohort_country x SET counts = $3, counted_at = $4 FROM teacher_learning.cohort h, country_registry.country k WHERE h.id = x.cohort_id AND k.id = x.country_id AND h.id::text = $1 AND h.origin = '' AND k.code = $2 AND x.delivery <> 'here'`, id, from, raw, c.Now)
	if err == nil && done == 0 {
		return desk.Refuse("This cohort is not one of ours for that country.")
	}
	return err
}

// Yearly keeps another country's totals. A copy that does not follow that
// country has no use for them.
func (s *Service) Yearly(c *desk.Call, from, id string, x parcels.CountryLearning) error {
	fy, ok := strings.CutPrefix(id, "FY")
	if _, err := strconv.Atoi(fy); !ok || err != nil {
		return desk.Refuse("The year could not be read.")
	}
	raw, err := json.Marshal(x)
	if err != nil {
		return err
	}
	_, err = c.Exec(`INSERT INTO teacher_learning.country_total (country_id, fy, figures, at) SELECT k.id, $2, $3, $4 FROM country_registry.country k WHERE k.code = $1 AND k.code <> $5 ON CONFLICT (country_id, fy) DO UPDATE SET figures = EXCLUDED.figures, at = EXCLUDED.at`, from, fy, raw, c.Now, homecountry.Code)
	return err
}

// Receive takes a cohort another country's copy made for this one too, or a
// change to it. The same one twice changes nothing.
func (s *Service) Receive(c *desk.Call, from string, x parcels.Cohort) error {
	days := [4]time.Time{}
	for i, t := range []string{x.Opens, x.Closes, x.Starts, x.Ends} {
		d, ok := desk.ISODay(t)
		if !ok {
			return desk.Refuse("This cohort could not be read here.")
		}
		days[i] = d
	}
	if _, known := cohortStates[x.Status]; !known || x.Name == "" || codeOf(x.Course) != x.Course {
		return desk.Refuse("This cohort could not be read here.")
	}
	region, home, err := meetings.RegionWith(c, from)
	if err != nil {
		return err
	}
	var origin, was string
	var revision int
	found, err := c.One(`SELECT origin, status, revision FROM teacher_learning.cohort WHERE id::text = $1 OR code = $2 ORDER BY id::text = $1 DESC LIMIT 1 FOR UPDATE`, []any{x.ID, x.Code}, &origin, &was, &revision)
	if err != nil {
		return err
	}
	switch {
	case found && origin != from:
		return desk.Refuse("Another country made this cohort.")
	case found && revision > x.Revision, !found && x.Dropped:
		return nil
	case x.Dropped:
		n := 0
		if _, err := c.One(`SELECT count(*)::int FROM teacher_learning.application WHERE cohort_id::text = $1`, []any{x.ID}, &n); err != nil {
			return err
		}
		if n > 0 {
			return desk.Refuse("%s registered in %s already, so it stays.", regional.Plural(n, "teacher has", "teachers have"), homecountry.Name)
		}
	}
	// The same course may be set up here already; then the cohort is of that.
	if _, err := c.Exec(`INSERT INTO teacher_learning.course (code, name, focus, interventions, pass_mark, origin, created_by, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, '', $7, $7)
 ON CONFLICT (code) DO UPDATE SET name = EXCLUDED.name, focus = EXCLUDED.focus, pass_mark = EXCLUDED.pass_mark, updated_at = EXCLUDED.updated_at WHERE course.origin = EXCLUDED.origin`, x.Course, cut(x.CourseName, 255), cut(x.Focus, 300), append([]string{}, x.Interventions...), x.PassMark, from, c.Now); err != nil {
		return err
	}
	if _, err := c.Exec(`INSERT INTO teacher_learning.cohort (id, code, course_id, name, region_id, opens_on, closes_on, starts_on, ends_on, capacity, per_school, waitlist, unlisted, status, origin, revision, created_by, created_at, updated_at)
 SELECT $1::uuid, $2, k.id, $4, $5::uuid, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, '', $17, $17 FROM teacher_learning.course k WHERE k.code = $3
 ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name, opens_on = EXCLUDED.opens_on, closes_on = EXCLUDED.closes_on, starts_on = EXCLUDED.starts_on, ends_on = EXCLUDED.ends_on, capacity = EXCLUDED.capacity, per_school = EXCLUDED.per_school, waitlist = EXCLUDED.waitlist, unlisted = EXCLUDED.unlisted, status = EXCLUDED.status, revision = EXCLUDED.revision, updated_at = EXCLUDED.updated_at`,
		x.ID, x.Code, x.Course, cut(x.Name, 160), region, days[0], days[1], days[2], days[3], x.Seats, x.PerSchool, x.Waitlist, x.Unlisted, x.Status, from, x.Revision, c.Now); err != nil {
		return err
	}
	if _, err := c.Exec(`INSERT INTO teacher_learning.cohort_country (cohort_id, country_id, dropped) VALUES ($1::uuid, $2::uuid, $3) ON CONFLICT (cohort_id, country_id) DO UPDATE SET dropped = EXCLUDED.dropped`, x.ID, home, x.Dropped); err != nil {
		return err
	}
	if x.Status == "open" && was != "open" {
		if err := s.ensureLink(c, x.ID); err != nil {
			return err
		}
	}
	if !found {
		if err := s.tellCoordinators(c, x.ID, x.Name, []string{home}); err != nil {
			return err
		}
	}
	return c.AuditRow(desk.Row{Action: "teacher_learning.cohort_received", Kind: "TeacherCohort", ID: x.ID, System: true, Payload: map[string]any{"from": from, "revision": x.Revision, "status": x.Status}})
}

// far are the places that keep their own copy.
func (v *view) far() []string {
	out := []string{}
	for _, p := range v.places {
		if v.s.away(p) {
			out = append(out, p.ID)
		}
	}
	return out
}

// distant is one country's part of a cohort, as its own copy counted it.
type distant struct {
	Cohort, Course, Country, Delivery, Problem string
	parcels.CohortCounts
}

// distantCohorts are what other copies counted for this copy's cohorts.
func (v *view) distantCohorts() ([]distant, error) {
	far := v.far()
	if len(far) == 0 {
		return nil, nil
	}
	list, err := rowsOf[struct {
		Cohort, Course, Country, Delivery, Problem string
		Counts                                     []byte
	}](v.ctx, v.s.DB, "reading what other countries counted", `SELECT x.cohort_id::text, h.course_id::text, x.country_id::text, x.delivery, x.problem, x.counts FROM teacher_learning.cohort_country x JOIN teacher_learning.cohort h ON h.id = x.cohort_id WHERE x.delivery <> 'here' AND NOT x.dropped AND x.country_id::text = ANY($1)`, far)
	if err != nil {
		return nil, err
	}
	out := make([]distant, 0, len(list))
	for _, x := range list {
		d := distant{Cohort: x.Cohort, Course: x.Course, Country: x.Country, Delivery: x.Delivery, Problem: x.Problem}
		if err := json.Unmarshal(x.Counts, &d.CohortCounts); err != nil {
			return nil, fail("reading what other countries counted", err)
		}
		out = append(out, d)
	}
	return out, nil
}

// distantYears are the year's totals of the countries that keep their own
// copy, by country.
func (v *view) distantYears() (map[string]parcels.CountryLearning, error) {
	far := v.far()
	if len(far) == 0 {
		return nil, nil
	}
	list, err := rowsOf[struct {
		Country string
		Figures []byte
	}](v.ctx, v.s.DB, "reading other countries' totals", `SELECT country_id::text, figures FROM teacher_learning.country_total WHERE fy = $1 AND country_id::text = ANY($2)`, v.fy, far)
	if err != nil {
		return nil, err
	}
	out := map[string]parcels.CountryLearning{}
	for _, x := range list {
		var y parcels.CountryLearning
		if err := json.Unmarshal(x.Figures, &y); err != nil {
			return nil, fail("reading other countries' totals", err)
		}
		out[x.Country] = y
	}
	return out, nil
}

// add puts another country's totals beside this copy's.
func (t *Totals) add(x parcels.CountryLearning) {
	t.Registered, t.Approved, t.Onboarded, t.Started, t.Completed, t.Certified = t.Registered+x.Registered, t.Approved+x.Approved, t.Onboarded+x.Onboarded, t.Started+x.Started, t.Completed+x.Completed, t.Certified+x.Certified
	t.Active, t.Unknown, t.Schools, t.Prospects, t.Learners = t.Active+x.Active, t.Unknown+x.Unknown, t.Schools+x.Schools, t.Prospects+x.Prospects, t.Learners+x.Learners
}

// unheard says which countries' figures come from their own copies, and
// which of those have sent none yet: a missing country is never read as
// nothing done.
func (v *view) unheard(years map[string]parcels.CountryLearning) string {
	heard, silent := []string{}, []string{}
	for _, p := range v.places {
		if !v.s.away(p) {
			continue
		}
		if _, ok := years[p.ID]; ok {
			heard = append(heard, p.Name)
		} else {
			silent = append(silent, p.Name)
		}
	}
	words := []string{}
	if len(heard) > 0 {
		words = append(words, "The totals of "+strings.Join(heard, ", ")+" come from their own copies of Edify.")
	}
	if len(silent) > 0 {
		words = append(words, strings.Join(silent, ", ")+" sent no totals for this year yet, so they are not counted.")
	}
	return strings.Join(words, " ")
}
