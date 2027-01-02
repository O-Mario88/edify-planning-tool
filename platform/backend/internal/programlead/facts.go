package programlead

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/planningmonitor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

// Every figure on these pages is counted from one reading: the countries'
// schools and the year's activities. A table by country, by Program Lead, by
// cluster or by school groups the same records, so the parts always add up
// to the whole and one definition serves every page.

// school is one school as it stands in the year read.
type school struct {
	ID, Code, Name, Kind, Country                                string
	SubRegion, SubRegionID, District, DistrictID, Cluster, Group string
	// Owner is the staff member the school belongs to, Lead the Program Lead
	// they report to: both staff records.
	Owner, OwnerName, Lead, LeadName string
	Enrollment                       int
	// Now and Before are the confirmed SSA of the year and of the year
	// before; Compares is whether both scored the same interventions.
	Now, Before                    *float64
	Scores, Scored                 map[string]float64
	Visits, VisitsDone             *int
	Trainings, TrainingsDone       *int
	DistrictActive, ClusterActive  bool
	Longitude, Latitude            *float64
	visits, done, trained, overdue int
	planned                        int
	// expects is whether the year asks a visit of the school: by its
	// country's rule or, while there is none, of all but a Champion School.
	expects bool
	// What is planned for the school: visits by staff and by partners,
	// trainings, and how much of it answers each intervention.
	byStaff, byPartner, taught int
	answers                    map[string]int
	// learned is the last training it had, seen the last visit.
	learned, seen *time.Time
	// Worked out once, when everything is read: how far the SSA moved, why
	// the school needs attention, and whether its package is on pace.
	moved  *float64
	flaws  []string
	inPace bool
}

func (s *school) settle(today time.Time, fy string, r rule, ruled bool) {
	s.expects = ruled && r.due(s.Kind) > 0 || !ruled && s.Kind != "champion"
	s.moved = s.movement()
	s.flaws = s.gapsNow(today, fy)
	s.inPace = s.onPace(today, fy)
}

// change is how far the SSA moved, for a school whose two years compare.
func (s *school) change() *float64 { return s.moved }

// gaps are why a school needs attention, in words; none when it does not.
func (s *school) gaps() []string { return s.flaws }

// unplanned is whether the year asks a visit of the school and none is
// planned.
func (s *school) unplanned() bool { return s.expects && s.visits == 0 }

// weak are the interventions its confirmed SSA scored low, lowest first.
func (s *school) weak() []string {
	out := slices.DeleteFunc(slices.Collect(maps.Keys(s.Scores)), func(k string) bool { return s.Scores[k] >= lowScore })
	slices.SortFunc(out, func(a, b string) int {
		if s.Scores[a] != s.Scores[b] {
			return cmp.Compare(s.Scores[a], s.Scores[b])
		}
		return strings.Compare(a, b)
	})
	return out
}

// compares is whether the two years' SSA scored the same interventions.
func (s *school) compares() bool {
	return s.Now != nil && s.Before != nil && len(s.Scores) > 0 && len(s.Scores) == len(s.Scored) &&
		!slices.ContainsFunc(slices.Collect(maps.Keys(s.Scores)), func(k string) bool { _, ok := s.Scored[k]; return !ok })
}

func (s *school) movement() *float64 {
	if !s.compares() {
		return nil
	}
	v := *s.Now - *s.Before
	return &v
}

// packaged is whether a core school's package is set, and complete.
func (s *school) packaged() (set, complete bool) {
	if s.Kind != "core" || s.Visits == nil || s.Trainings == nil || *s.Visits+*s.Trainings == 0 {
		return false, false
	}
	return true, *s.VisitsDone >= *s.Visits && *s.TrainingsDone >= *s.Trainings
}

// onPace is whether a core school's package is as far along as the year is:
// support due by now, of the visits and trainings agreed, has been given.
func (s *school) onPace(today time.Time, fy string) bool {
	set, _ := s.packaged()
	if !set {
		return false
	}
	starts, ends := regional.YearDays(fy)
	gone := min(1, max(0, today.Sub(starts).Hours()/ends.Sub(starts).Hours()))
	return *s.VisitsDone+*s.TrainingsDone >= int(gone*float64(*s.Visits+*s.Trainings))
}

func (s *school) gapsNow(today time.Time, fy string) []string {
	out := []string{}
	if c := s.change(); c != nil && *c < 0 {
		out = append(out, "SSA declined")
	}
	if s.Now != nil && *s.Now < lowScore {
		out = append(out, "SSA under 5")
	}
	if s.unplanned() {
		out = append(out, "No visit planned")
	}
	if s.overdue > 0 {
		out = append(out, regional.Plural(s.overdue, "activity overdue", "activities overdue"))
	}
	if set, complete := s.packaged(); s.Kind == "core" && !complete {
		if _, ends := regional.YearDays(fy); !set {
			out = append(out, "No core package")
		} else if today.After(ends.AddDate(0, -3, 0)) {
			out = append(out, "Core package incomplete")
		}
	}
	return out
}

// lowScore is the SSA under which the region's pages call a school low.
const lowScore = 5.0

// activity is one activity of the year.
type activity struct {
	ID, Kind, Status, Country, School, Cluster    string
	Staff, StaffName, Lead, LeadName              string
	Partner, PartnerName                          string
	Project, Course, Intervention, Title, Program string
	// Day is the day it is planned for, First the day first planned, On the
	// day it was done.
	Day, First, On            *time.Time
	Month                     int
	Quarter                   string
	Teachers, Leaders         int
	Requires, Costed, Linked  bool
	trains, visits, delivered bool
	// counts is a dated visit that the school's plan counts, as Country
	// Planning Oversight counts it.
	counts                         bool
	inPlan, verified, waits, asked bool
}

// deadline is the last day it can be done on time.
func (a *activity) due(today time.Time) bool {
	return a.inPlan && a.Day != nil && !a.Day.After(today)
}

func (a *activity) late(today time.Time) bool {
	return a.waits && a.Day != nil && a.Day.Before(today)
}

func (a *activity) onTime() bool {
	return a.delivered && a.Day != nil && (a.On == nil || !a.On.After(*a.Day))
}

// tables are the reading: schools by id and the year's activities, those in
// a cluster with the schools that came.
type tables struct {
	fy       string
	today    time.Time
	at       time.Time
	schools  []*school
	byID     map[string]*school
	work     []*activity
	clusters map[string]*group
	came     map[string][]string
	// rules are what each country expects of a year; a country with none is
	// not measured against another's.
	rules map[string]rule
	// holidays are the public holidays, by day. planned and spent are what
	// each activity is costed at and what was accounted for.
	holidays       map[string]string
	planned, spent map[string]int64
	// What the pages already counted from this reading, for the next reader.
	counting sync.Mutex
	counted  map[string]counted
	gapsSeen map[string]int
	choices  map[string]desk.Choices
}

type counted struct {
	all  tally
	rows []*tally
}

// group is a cluster.
type group struct {
	ID, Name, Country, SubRegion, District, DistrictID, SubRegionID, Lead, Owner string
	Leader                                                                       string
	Schools                                                                      int
	Last                                                                         *time.Time
	Meetings                                                                     []meeting
}

type meeting struct {
	ID            string
	On            time.Time
	Invited, Came int
}

// kept is how long a reading serves: figures are never older than this.
const kept = 30 * time.Second

type memo struct {
	sync.Mutex
	list map[string]*slot
}

type slot struct {
	sync.Mutex
	value *tables
	// renewing is whether a newer reading is on its way.
	renewing bool
}

// forget drops the readings, after a save that changes what they count.
func (s *Service) forget() {
	s.memo.Lock()
	s.memo.list = nil
	s.memo.Unlock()
}

// facts reads the countries' schools and a year's work, once for everyone
// who asks within the time it is kept. It stays in this process: it holds
// schools' names, and is worked out again faster than it is fetched.
func (s *Service) facts(ctx context.Context, countries []string, fy string) (*tables, error) {
	countries = slices.Sorted(slices.Values(countries))
	key := fy + "/" + strings.Join(countries, ",")
	s.memo.Lock()
	if s.memo.list == nil || len(s.memo.list) > 60 {
		s.memo.list = map[string]*slot{}
	}
	x := s.memo.list[key]
	if x == nil {
		x = &slot{}
		s.memo.list[key] = x
	}
	s.memo.Unlock()
	x.Lock()
	defer x.Unlock()
	if x.value != nil && x.value.today.Equal(s.region.Today()) {
		age := s.now().Sub(x.value.at)
		if age < kept && age > kept/2 && !x.renewing {
			// Someone is reading: the next reading is made before this one
			// is too old, so that nobody waits for it.
			x.renewing = true
			go s.renew(context.WithoutCancel(ctx), x, countries, fy)
		}
		if age < kept {
			return x.value, nil
		}
	}
	v, err := s.read(ctx, countries, fy)
	if err != nil {
		return nil, err
	}
	x.value = v
	return v, nil
}

func (s *Service) renew(ctx context.Context, x *slot, countries []string, fy string) {
	ctx, stop := context.WithTimeout(ctx, kept)
	defer stop()
	v, err := s.read(ctx, countries, fy)
	x.Lock()
	defer x.Unlock()
	x.renewing = false
	if err == nil && x.value != nil && x.value.at.Before(v.at) {
		x.value = v // Else the next reader reads, and is told what is wrong.
	}
}

const schoolSQL = `WITH ` + regional.PlacedSchools + `,
 leads AS (SELECT DISTINCT ON (a.supervisee_id) a.supervisee_id, sp.id, u.name FROM staff_supervisor_assignment a JOIN staff_profile sp ON sp.id = a.supervisor_id AND sp.deleted_at IS NULL
   JOIN "user" u ON u.id = sp.user_id AND u.active_role = '` + roleLead + `' ORDER BY a.supervisee_id, a.id)
 SELECT p.id, COALESCE(s.school_id, ''), s.name, COALESCE(p.school_type, ''), p.country, COALESCE(sr.name, ''), COALESCE(sr.id, ''), COALESCE(d.name, ''), COALESCE(d.id, ''), COALESCE(c.id, ''), COALESCE(c.name, ''),
  COALESCE(o.id, ''), COALESCE(ou.name, ''), COALESCE(CASE WHEN ou.active_role = '` + roleLead + `' THEN o.id ELSE l.id END, ''), COALESCE(CASE WHEN ou.active_role = '` + roleLead + `' THEN ou.name ELSE l.name END, ''),
  p.enrollment, k.visits_target, k.visits_completed, k.trainings_target, k.trainings_completed, s.longitude, s.latitude
 FROM placed p JOIN school s ON s.id = p.id LEFT JOIN district d ON d.id = s.district_id LEFT JOIN sub_region sr ON sr.id = COALESCE(s.sub_region_id, d.sub_region_id)
 LEFT JOIN cluster c ON c.id = s.cluster_id AND c.deleted_at IS NULL LEFT JOIN staff_profile o ON o.id = s.account_owner_id AND o.deleted_at IS NULL LEFT JOIN "user" ou ON ou.id = o.user_id
 LEFT JOIN leads l ON l.supervisee_id = o.id LEFT JOIN core_plan k ON k.school_id = p.id AND k.fy = $2
 WHERE NOT p.closed ORDER BY s.name, p.id`

// scoreSQL is the last confirmed SSA of each school in two years, with its
// scores. It is read by itself: joined to the schools, PostgreSQL takes a
// country for a handful of schools and looks each one up in turn.
const scoreSQL = `SELECT r.school_id, r.fy, r.average_score, jsonb_object_agg(x.intervention, x.score) FILTER (WHERE x.score IS NOT NULL)
 FROM (SELECT DISTINCT ON (school_id, fy) id, school_id, fy, average_score FROM ssa_record WHERE fy = ANY($1) AND deleted_at IS NULL AND verification_status = 'confirmed' ORDER BY school_id, fy, date_of_ssa DESC, id) r
 LEFT JOIN ssa_score x ON x.ssa_record_id = r.id GROUP BY r.id, r.school_id, r.fy, r.average_score`

// holders lists each member of staff under both ids their work is recorded
// by: a staff profile's, and an account's from older entries
// (apps.core.scoping.owner_ids).
const holders = `holders AS MATERIALIZED (SELECT id AS key, id FROM staff_profile UNION ALL SELECT user_id, id FROM staff_profile WHERE deleted_at IS NULL AND user_id IS NOT NULL)`

// An activity belongs to its school's country, else to its cluster's
// region's, else to the country of whoever is responsible.
var workSQL = `WITH ` + regional.PlacedSchools + `, ` + holders + `,
 leads AS (SELECT DISTINCT ON (a.supervisee_id) a.supervisee_id, sp.id, u.name FROM staff_supervisor_assignment a JOIN staff_profile sp ON sp.id = a.supervisor_id AND sp.deleted_at IS NULL
   JOIN "user" u ON u.id = sp.user_id AND u.active_role = '` + roleLead + `' ORDER BY a.supervisee_id, a.id),
 moved AS (SELECT DISTINCT ON (m.activity_id) m.activity_id, m.from_day FROM activity_schedule_change m WHERE m.from_day IS NOT NULL ORDER BY m.activity_id, m.changed_at)
 SELECT * FROM (SELECT a.id, a.activity_type, ` + workcount.Status("a") + `, COALESCE(p.country, CASE WHEN a.school_id IS NULL THEN CASE WHEN a.cluster_id IS NULL THEN ha.country_id ELSE ca.country_id END::text END, '') AS country,
  COALESCE(a.school_id, ''), COALESCE(a.cluster_id, ''), COALESCE(h.id, ''), COALESCE(hu.name, ''), COALESCE(CASE WHEN hu.active_role = '` + roleLead + `' THEN h.id ELSE l.id END, ''), COALESCE(CASE WHEN hu.active_role = '` + roleLead + `' THEN hu.name ELSE l.name END, ''),
  COALESCE(a.assigned_partner_id, ''), COALESCE(pt.name, ''), COALESCE(a.project_id, ''), COALESCE(a.catalogue_item_id, ''), COALESCE(NULLIF(a.focus_intervention, ''), a.purpose_intervention, ''), COALESCE(a.activity_name_snapshot, ''),
  COALESCE(i.programme_category, ''), COALESCE(a.planned_date_before_completion, a.planned_date), COALESCE(mv.from_day, a.planned_date_before_completion, a.planned_date), a.actual_delivery_date,
  COALESCE(EXTRACT(month FROM COALESCE(a.planned_date_before_completion, a.planned_date))::int, a.month, 0), COALESCE(a.quarter, ''), COALESCE(a.teachers_attended, 0), COALESCE(a.leaders_attended, 0),
  COALESCE(i.ia_verification_required, true), NOT COALESCE(a.cost_missing, false), EXISTS (SELECT 1 FROM hr_activity_priority_link x WHERE x.activity_id = a.id), %s
 FROM activity a LEFT JOIN placed p ON p.id = a.school_id
 LEFT JOIN cluster cl ON cl.id = a.cluster_id LEFT JOIN district d ON d.id = cl.district_id
 LEFT JOIN region r ON r.id = COALESCE(cl.region_id, d.region_id) LEFT JOIN country_registry.country_alias ca ON ca.alias = btrim(r.country)
 LEFT JOIN holders hk ON hk.key = COALESCE(a.responsible_staff_id, a.monitored_by_staff_id) LEFT JOIN staff_profile h ON h.id = hk.id LEFT JOIN "user" hu ON hu.id = h.user_id LEFT JOIN leads l ON l.supervisee_id = h.id
 LEFT JOIN country_registry.country_alias ha ON ha.alias = h.country LEFT JOIN partner pt ON pt.id = a.assigned_partner_id LEFT JOIN activity_catalogue_item i ON i.id = a.catalogue_item_id
 LEFT JOIN moved mv ON mv.activity_id = a.id
 WHERE a.fy = $2 AND a.deleted_at IS NULL) w WHERE w.country = ANY($1::text[]) ORDER BY 18 NULLS LAST, 1`

const clusterSQL = `WITH ` + holders + ` SELECT c.id, c.name, ca.country_id::text, COALESCE(sr.name, ''), COALESCE(sr.id, ''), COALESCE(d.name, ''), COALESCE(d.id, ''), COALESCE(hk.id, ''), COALESCE(c.cluster_leader_name, '')
 FROM cluster c LEFT JOIN holders hk ON hk.key = c.responsible_staff_id LEFT JOIN district d ON d.id = c.district_id LEFT JOIN sub_region sr ON sr.id = d.sub_region_id JOIN region r ON r.id = COALESCE(c.region_id, d.region_id)
 JOIN country_registry.country_alias ca ON ca.alias = btrim(r.country) WHERE c.deleted_at IS NULL AND ca.country_id::text = ANY($1::text[]) ORDER BY c.name, c.id`

func (s *Service) read(ctx context.Context, countries []string, fy string) (*tables, error) {
	n, _ := strconv.Atoi(fy)
	t := &tables{fy: fy, today: s.region.Today(), at: s.now(), byID: map[string]*school{}, clusters: map[string]*group{}, came: map[string][]string{}, rules: map[string]rule{}}
	rows, err := s.db.Query(ctx, schoolSQL, countries, fy)
	if err != nil {
		return nil, fail("reading the schools", err)
	}
	var x school
	into := []any{&x.ID, &x.Code, &x.Name, &x.Kind, &x.Country, &x.SubRegion, &x.SubRegionID, &x.District, &x.DistrictID, &x.Cluster, &x.Group, &x.Owner, &x.OwnerName, &x.Lead, &x.LeadName,
		&x.Enrollment, &x.Visits, &x.VisitsDone, &x.Trainings, &x.TrainingsDone, &x.Longitude, &x.Latitude}
	if _, err := pgx.ForEachRow(rows, into, func() error {
		c := x
		t.schools = append(t.schools, &c)
		t.byID[c.ID] = &c
		return nil
	}); err != nil {
		return nil, fail("reading the schools", err)
	}
	if rows, err = s.db.Query(ctx, scoreSQL, []string{fy, strconv.Itoa(n - 1)}); err != nil {
		return nil, fail("reading the schools' SSA", err)
	}
	var of, year string
	var average *float64
	var scores map[string]float64
	if _, err := pgx.ForEachRow(rows, []any{&of, &year, &average, &scores}, func() error {
		if c := t.byID[of]; c != nil && year == fy {
			c.Now, c.Scores = average, scores
		} else if c != nil {
			c.Before, c.Scored = average, scores
		}
		average, scores = nil, nil
		return nil
	}); err != nil {
		return nil, fail("reading the schools' SSA", err)
	}
	if rows, err = s.db.Query(ctx, clusterSQL, countries); err != nil {
		return nil, fail("reading the clusters", err)
	}
	var g group
	if _, err := pgx.ForEachRow(rows, []any{&g.ID, &g.Name, &g.Country, &g.SubRegion, &g.SubRegionID, &g.District, &g.DistrictID, &g.Owner, &g.Leader}, func() error {
		c := g
		t.clusters[c.ID] = &c
		return nil
	}); err != nil {
		return nil, fail("reading the clusters", err)
	}
	for _, x := range t.schools {
		if c := t.clusters[x.Cluster]; c != nil {
			c.Schools++
			if c.Lead == "" {
				c.Lead = x.Lead
			}
		}
	}
	if t.rules, err = readRules(ctx, s.db, countries, fy); err != nil {
		return nil, err
	}
	if err := s.readWork(ctx, t, countries); err != nil {
		return nil, err
	}
	for _, x := range t.schools {
		r, ruled := t.rules[x.Country]
		x.settle(t.today, fy, r, ruled)
	}
	return t, nil
}

func (s *Service) readWork(ctx context.Context, t *tables, countries []string) error {
	counted, args, err := planningmonitor.PlannedVisit(ctx, s.db, countries, t.fy)
	if err != nil {
		return fail("reading the activities", err)
	}
	rows, err := s.db.Query(ctx, fmt.Sprintf(workSQL, counted), args...)
	if err != nil {
		return fail("reading the activities", err)
	}
	var a activity
	into := []any{&a.ID, &a.Kind, &a.Status, &a.Country, &a.School, &a.Cluster, &a.Staff, &a.StaffName, &a.Lead, &a.LeadName, &a.Partner, &a.PartnerName, &a.Project, &a.Course, &a.Intervention, &a.Title, &a.Program,
		&a.Day, &a.First, &a.On, &a.Month, &a.Quarter, &a.Teachers, &a.Leaders, &a.Requires, &a.Costed, &a.Linked, &a.counts}
	has := func(list []string, v string) bool { return slices.Contains(list, v) }
	meetings := []string{}
	if _, err := pgx.ForEachRow(rows, into, func() error {
		c := a
		c.trains, c.visits = has(regional.TrainingTypes(), c.Kind), has(regional.VisitTypes(), c.Kind)
		c.delivered, c.inPlan = has(regional.DeliveredStatuses(), c.Status), !has(regional.NotInPlanStatuses(), c.Status)
		c.verified, c.waits = has(regional.VerifiedStatuses(), c.Status), has(regional.NotStartedStatuses(), c.Status)
		if x := t.byID[c.School]; x != nil && c.Lead == "" {
			c.Lead = x.Lead
		}
		t.work = append(t.work, &c)
		if c.Cluster != "" && c.delivered {
			meetings = append(meetings, c.ID)
		}
		return nil
	}); err != nil {
		return fail("reading the activities", err)
	}
	if err := s.readMoney(ctx, t); err != nil {
		return err
	}
	invited, seen := map[string]int{}, map[string]int{}
	if len(meetings) > 0 {
		rows, err := s.db.Query(ctx, `SELECT activity_id, school_id, invited, attended FROM cluster_activity_attendance WHERE activity_id = ANY($1)`, meetings)
		if err != nil {
			return fail("reading who came", err)
		}
		var id, schoolID string
		var asked, came bool
		if _, err := pgx.ForEachRow(rows, []any{&id, &schoolID, &asked, &came}, func() error {
			if asked {
				invited[id]++
			}
			if came {
				seen[id]++
				t.came[id] = append(t.came[id], schoolID)
			}
			return nil
		}); err != nil {
			return fail("reading who came", err)
		}
	}
	of := map[string][]*school{}
	for _, x := range t.schools {
		if x.Cluster != "" {
			of[x.Cluster] = append(of[x.Cluster], x)
		}
	}
	for _, a := range t.work {
		if x := t.byID[a.School]; x != nil {
			x.take(a, t.today)
		} else if a.inPlan && a.trains {
			for _, x := range of[a.Cluster] { // A cluster's training is planned for its schools.
				x.taught++
			}
		}
		if a.delivered && a.trains {
			for _, id := range t.came[a.ID] {
				if x := t.byID[id]; x != nil && id != a.School {
					x.trained++
				}
			}
		}
		if g := t.clusters[a.Cluster]; g != nil && a.delivered && a.Day != nil && strings.HasPrefix(a.Kind, "cluster_") {
			on := *a.Day
			if a.On != nil {
				on = *a.On
			}
			g.Meetings = append(g.Meetings, meeting{ID: a.ID, On: on, Invited: invited[a.ID], Came: seen[a.ID]})
			if g.Last == nil || g.Last.Before(on) {
				g.Last = &on
			}
		}
	}
	return nil
}

// readMoney reads the holidays and what each activity costs.
func (s *Service) readMoney(ctx context.Context, t *tables) error {
	t.holidays, t.planned, t.spent = map[string]string{}, map[string]int64{}, map[string]int64{}
	starts, ends := regional.YearDays(t.fy)
	rows, err := s.db.Query(ctx, `SELECT date, name FROM public_holiday WHERE date BETWEEN $1 AND $2`, starts, ends)
	if err != nil {
		return fail("reading the public holidays", err)
	}
	var on time.Time
	var id string
	var n int64
	if _, err := pgx.ForEachRow(rows, []any{&on, &id}, func() error { t.holidays[on.Format(time.DateOnly)] = id; return nil }); err != nil {
		return fail("reading the public holidays", err)
	}
	for _, x := range []struct {
		sql string
		in  map[string]int64
	}{{`SELECT c.activity_id, sum(c.amount)::bigint FROM activity_schedule_cost_line c JOIN activity a ON a.id = c.activity_id WHERE a.fy = $1 AND a.deleted_at IS NULL GROUP BY 1`, t.planned},
		{`SELECT r.activity_id, sum(r.accounted_amount)::bigint FROM advance_request r JOIN activity a ON a.id = r.activity_id WHERE a.fy = $1 AND a.deleted_at IS NULL AND r.accounted_amount IS NOT NULL GROUP BY 1`, t.spent}} {
		if rows, err = s.db.Query(ctx, x.sql, t.fy); err != nil {
			return fail("reading what the work costs", err)
		}
		if _, err := pgx.ForEachRow(rows, []any{&id, &n}, func() error { x.in[id] = n; return nil }); err != nil {
			return fail("reading what the work costs", err)
		}
	}
	return nil
}

func (s *school) take(a *activity, today time.Time) {
	if a.inPlan {
		s.planned++
		if a.counts {
			s.visits++
			if a.Partner != "" {
				s.byPartner++
			} else {
				s.byStaff++
			}
		}
		if a.trains {
			s.taught++
		}
		if a.Intervention != "" {
			if s.answers == nil {
				s.answers = map[string]int{}
			}
			s.answers[a.Intervention]++
		}
	}
	on := a.On
	if on == nil {
		on = a.Day
	}
	later := func(at **time.Time) {
		if on != nil && (*at == nil || (*at).Before(*on)) {
			*at = on
		}
	}
	if a.delivered && a.visits {
		s.done++
		later(&s.seen)
	}
	if a.delivered && a.trains {
		s.trained++
		later(&s.learned)
	}
	if a.late(today) {
		s.overdue++
	}
}

// sieve is what a reader chose to look at. Empty is everything.
type sieve struct {
	Quarter, Country, SubRegion, District, Lead, Owner, Cluster, Kind string
	Department, Intervention, Priority, Course, Project, Partner      string
	Month                                                             int
	From, To                                                          *time.Time
	// linked are the activities that count toward the priority chosen, and
	// departments the staff of the department chosen.
	linked, staff map[string]bool
}

// key names the choices, the same for the same choices.
func (f *sieve) key() string {
	day := func(d *time.Time) string {
		if d == nil {
			return ""
		}
		return d.Format(time.DateOnly)
	}
	return strings.Join([]string{f.Quarter, f.Country, f.SubRegion, f.District, f.Lead, f.Owner, f.Cluster, f.Kind, f.Department, f.Intervention, f.Priority, f.Course, f.Project, f.Partner, strconv.Itoa(f.Month), day(f.From), day(f.To)}, "\x00")
}

// ofWork is whether a choice narrows the activities to some of a school's.
func (f *sieve) ofWork() bool {
	return f.Quarter+f.Department+f.Priority+f.Course+f.Project+f.Partner != "" || f.Month > 0 || f.From != nil || f.To != nil
}

func (f *sieve) admits(s *school) bool {
	is := func(want, got string) bool { return want == "" || want == got }
	if !is(f.Country, s.Country) || !is(f.SubRegion, s.SubRegionID) || !is(f.District, s.DistrictID) || !is(f.Lead, s.Lead) || !is(f.Owner, s.Owner) || !is(f.Cluster, s.Cluster) || !is(f.Kind, s.Kind) {
		return false
	}
	if f.Intervention != "" {
		_, ok := s.Scores[f.Intervention]
		return ok || s.Now == nil
	}
	return true
}

func (f *sieve) takes(t *tables, a *activity) bool {
	is := func(want, got string) bool { return want == "" || want == got }
	if !is(f.Country, a.Country) || !is(f.Quarter, a.Quarter) || !is(f.Course, a.Course) || !is(f.Project, a.Project) || !is(f.Partner, a.Partner) || f.Month > 0 && f.Month != a.Month {
		return false
	}
	if f.From != nil && (a.Day == nil || a.Day.Before(*f.From)) || f.To != nil && (a.Day == nil || a.Day.After(*f.To)) {
		return false
	}
	if f.Priority != "" && !f.linked[a.ID] || f.Department != "" && !f.staff[a.Staff] || f.Intervention != "" && a.Intervention != f.Intervention {
		return false
	}
	if x := t.byID[a.School]; x != nil {
		return is(f.SubRegion, x.SubRegionID) && is(f.District, x.DistrictID) && is(f.Lead, x.Lead) && (is(f.Owner, x.Owner) || a.Staff == f.Owner) && is(f.Cluster, x.Cluster) && is(f.Kind, x.Kind)
	}
	if g := t.clusters[a.Cluster]; g != nil {
		return is(f.SubRegion, g.SubRegionID) && is(f.District, g.DistrictID) && is(f.Lead, a.Lead) && is(f.Owner, a.Staff) && is(f.Cluster, g.ID) && f.Kind == ""
	}
	return f.SubRegion+f.District+f.Cluster+f.Kind == "" && is(f.Lead, a.Lead) && is(f.Owner, a.Staff)
}

// tally is what a group of schools and activities comes to.
type tally struct {
	Key, Name                                               string
	Schools, Core, Client, Champion                         int
	Visited, WithVisit, NoVisit, Trained, Clustered         int
	Assessed, Compared, Improved, Declined                  int
	CoreSet, CoreComplete, CoreSchools                      int
	Attention                                               int
	Expected, Scheduled, Due, Done, OnTime, Verified, Owed  int
	DueDone, Overdue, Moved, Unlinked, Uncosted, Undated    int
	Visits, VisitsDone, Trainings, TrainingsDone            int
	Meetings, MeetingsDone, ByStaff, ByPartner, PartnerDone int
	Teachers, Leaders                                       int
	sum, before, now                                        float64
	// Demand is the visits the schools are due in the year by their
	// country's rule, Covered those planned toward it (no school counts for
	// more than it is due), Unruled the schools whose country has no rule.
	Demand, Covered, Unruled int
	// OnPace are core schools whose package is as far along as the year.
	OnPace                     int
	StaffVisits, PartnerVisits int
}

// average is the mean SSA of the schools assessed this year; earlier and
// later are those of the schools whose two years compare.
func (t *tally) average() *float64 { return mean(t.sum, t.Assessed) }
func (t *tally) earlier() *float64 { return mean(t.before, t.Compared) }
func (t *tally) later() *float64   { return mean(t.now, t.Compared) }
func (t *tally) change() *float64  { return mean(t.now-t.before, t.Compared) }

func mean(sum float64, n int) *float64 {
	if n == 0 {
		return nil
	}
	v := sum / float64(n)
	return &v
}

// completion is what was done of what fell due.
func (t *tally) completion() *float64   { return regional.ShareOf(t.DueDone, t.Due) }
func (t *tally) punctual() *float64     { return regional.ShareOf(t.OnTime, t.Due) }
func (t *tally) verification() *float64 { return regional.ShareOf(t.Verified, t.Owed) }

func (t *tally) coverage() *float64 { return regional.ShareOf(t.Covered, t.Demand) }

func (t *tally) add(s *school, in *tables) {
	t.Schools++
	if r, ok := in.rules[s.Country]; ok {
		n := r.due(s.Kind)
		t.Demand += n
		t.Covered += r.covers(s)
	} else {
		t.Unruled++
	}
	if s.inPace {
		t.OnPace++
	}
	switch s.Kind {
	case "core":
		t.Core++
	case "client":
		t.Client++
	case "champion":
		t.Champion++
	}
	set, complete := s.packaged()
	for _, x := range []struct {
		n  *int
		on bool
	}{{&t.WithVisit, s.expects && s.visits > 0}, {&t.NoVisit, s.unplanned()}, {&t.Visited, s.done > 0}, {&t.Trained, s.trained > 0}, {&t.Clustered, s.Cluster != ""}, {&t.CoreSet, set}, {&t.CoreComplete, complete}, {&t.Attention, len(s.gaps()) > 0}} {
		if x.on {
			*x.n++
		}
	}
	if s.Now != nil {
		t.Assessed++
		t.sum += *s.Now
	}
	if c := s.change(); c != nil {
		t.Compared++
		t.now += *s.Now
		t.before += *s.Before
		if *c > 0 {
			t.Improved++
		} else if *c < 0 {
			t.Declined++
		}
	}
}

func (t *tally) count(a *activity, today time.Time) {
	if !a.inPlan {
		return
	}
	for _, x := range []struct {
		n  *int
		on bool
	}{{&t.Expected, true}, {&t.Scheduled, a.Day != nil && a.Status != "planned"}, {&t.Undated, a.Day == nil}, {&t.Due, a.due(today)}, {&t.Done, a.delivered}, {&t.DueDone, a.delivered && a.due(today)}, {&t.OnTime, a.due(today) && a.onTime()},
		{&t.Owed, a.delivered && a.Requires}, {&t.Verified, a.verified && a.Requires}, {&t.Overdue, a.late(today)}, {&t.Moved, a.First != nil && a.Day != nil && !a.First.Equal(*a.Day)},
		{&t.Unlinked, !a.Linked}, {&t.Uncosted, !a.Costed}, {&t.Visits, a.visits}, {&t.VisitsDone, a.visits && a.delivered}, {&t.Trainings, a.trains}, {&t.TrainingsDone, a.trains && a.delivered},
		{&t.Meetings, a.Kind == "cluster_meeting"}, {&t.MeetingsDone, a.Kind == "cluster_meeting" && a.delivered}, {&t.ByPartner, a.Partner != ""}, {&t.ByStaff, a.Partner == ""}, {&t.PartnerDone, a.Partner != "" && a.delivered},
		{&t.StaffVisits, a.visits && a.Partner == ""}, {&t.PartnerVisits, a.visits && a.Partner != ""}} {
		if x.on {
			*x.n++
		}
	}
	if a.trains && a.delivered {
		t.Teachers += a.Teachers
		t.Leaders += a.Leaders
	}
}

// keyed is a table's rows: what it is by, and a school's and an activity's
// place in it.
type keyed struct {
	key, label, one string
	ofSchool        func(*tables, *school) (id, name string)
	ofWork          func(*tables, *activity) (id, name string)
}

const nobody = "Not recorded"

// groupings are the ways every table can be read, each leading to the next.
var groupings = []keyed{
	{"country", "Country", "country", func(_ *tables, s *school) (string, string) { return s.Country, "" }, func(_ *tables, a *activity) (string, string) { return a.Country, "" }},
	{"sub_region", "Sub-region", "sub-region", func(_ *tables, s *school) (string, string) { return s.SubRegionID, s.SubRegion }, viaSchool(func(s *school) (string, string) { return s.SubRegionID, s.SubRegion }, func(g *group) (string, string) { return g.SubRegionID, g.SubRegion })},
	{"district", "District", "district", func(_ *tables, s *school) (string, string) { return s.DistrictID, s.District }, viaSchool(func(s *school) (string, string) { return s.DistrictID, s.District }, func(g *group) (string, string) { return g.DistrictID, g.District })},
	{"cluster", "Cluster", "cluster", func(_ *tables, s *school) (string, string) { return s.Cluster, s.Group }, viaSchool(func(s *school) (string, string) { return s.Cluster, s.Group }, func(g *group) (string, string) { return g.ID, g.Name })},
	{"lead", "Program Lead", "Program Lead", func(_ *tables, s *school) (string, string) { return s.Lead, s.LeadName }, func(t *tables, a *activity) (string, string) {
		if s := t.byID[a.School]; s != nil {
			return s.Lead, s.LeadName
		}
		return a.Lead, a.LeadName
	}},
	{"owner", "CCEO", "CCEO", func(_ *tables, s *school) (string, string) { return s.Owner, s.OwnerName }, func(t *tables, a *activity) (string, string) {
		if s := t.byID[a.School]; s != nil {
			return s.Owner, s.OwnerName
		}
		return a.Staff, a.StaffName
	}},
	{"partner", "Partner", "partner", nil, func(_ *tables, a *activity) (string, string) { return a.Partner, a.PartnerName }},
	{"school", "School", "school", func(_ *tables, s *school) (string, string) { return s.ID, s.Name }, func(t *tables, a *activity) (string, string) {
		if s := t.byID[a.School]; s != nil {
			return s.ID, s.Name
		}
		return "", ""
	}},
}

func viaSchool(ofSchool func(*school) (string, string), ofCluster func(*group) (string, string)) func(*tables, *activity) (string, string) {
	return func(t *tables, a *activity) (string, string) {
		if s := t.byID[a.School]; s != nil {
			return ofSchool(s)
		}
		if g := t.clusters[a.Cluster]; g != nil {
			return ofCluster(g)
		}
		return "", ""
	}
}

func groupingOf(key string) keyed {
	for _, g := range groupings {
		if g.key == key {
			return g
		}
	}
	return groupings[0]
}

// most is how many different countings of one reading are kept.
const most = 300

// tallies counts what the sieve lets through, by the grouping: the whole
// first, then each group by name. The rows are shared: they are not to be
// changed.
func (t *tables) tallies(f *sieve, by keyed) (tally, []*tally) {
	key := f.key() + "/" + by.key
	t.counting.Lock()
	x, ok := t.counted[key]
	t.counting.Unlock()
	if !ok {
		x.all, x.rows = t.tally(f, by)
		t.counting.Lock()
		if t.counted == nil {
			t.counted = map[string]counted{}
		}
		if len(t.counted) < most {
			t.counted[key] = x
		}
		t.counting.Unlock()
	}
	return x.all, slices.Clone(x.rows)
}

func (t *tables) tally(f *sieve, by keyed) (tally, []*tally) {
	all, at, out := tally{}, map[string]*tally{}, []*tally{}
	of := func(id, name string) *tally {
		x := at[id]
		if x == nil {
			x = &tally{Key: id, Name: name}
			if id == "" {
				x.Name = nobody
			}
			at[id] = x
			out = append(out, x)
		}
		if x.Name == "" {
			x.Name = name
		}
		return x
	}
	for _, s := range t.schools {
		if !f.admits(s) {
			continue
		}
		all.add(s, t)
		if by.ofSchool != nil {
			of(by.ofSchool(t, s)).add(s, t)
		}
	}
	for _, a := range t.work {
		if !f.takes(t, a) {
			continue
		}
		all.count(a, t.today)
		id, name := by.ofWork(t, a)
		if by.key == "partner" && id == "" || by.key == "school" && id == "" {
			continue // Staff work, and a cluster's meeting, are nobody's row here.
		}
		of(id, name).count(a, t.today)
	}
	slices.SortStableFunc(out, func(a, b *tally) int {
		if (a.Key == "") != (b.Key == "") {
			return map[bool]int{true: 1, false: -1}[a.Key == ""]
		}
		return strings.Compare(a.Name, b.Name)
	})
	return all, out
}

// chosen reads the sieve from an address.
func chosen(q url.Values) *sieve {
	f := &sieve{Quarter: q.Get("quarter"), SubRegion: q.Get("sub_region"), District: q.Get("district"), Lead: q.Get("lead"), Owner: q.Get("owner"), Cluster: q.Get("cluster"), Kind: q.Get("kind"),
		Department: q.Get("department"), Intervention: q.Get("intervention"), Priority: q.Get("priority"), Course: q.Get("course"), Project: q.Get("project"), Partner: q.Get("partner")}
	if n, err := strconv.Atoi(q.Get("month")); err == nil && n >= 1 && n <= 12 {
		f.Month = n
	}
	day := func(name string) *time.Time {
		if d, err := time.Parse(time.DateOnly, q.Get(name)); err == nil {
			return &d
		}
		return nil
	}
	f.From, f.To = day("from"), day("to")
	if w := day("week"); w != nil {
		end := w.AddDate(0, 0, 6)
		f.From, f.To = w, &end
	}
	return f
}
