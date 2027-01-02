package regional

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/countryctx"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/readcache"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

//go:embed rules.json
var rulesJSON []byte

// rules are which activities count as what, exported from the existing
// application by `manage.py export_regional_rules`.
var rules = func() (r struct {
	Approved   []string `json:"approved_budget_statuses"`
	Delivered  []string `json:"delivered_statuses"`
	CalledOff  []string `json:"called_off_statuses"`
	Meetings   []string `json:"meeting_types"`
	NotInPlan  []string `json:"not_in_plan_statuses"`
	NotStarted []string `json:"not_started_statuses"`
	Training   []string `json:"training_types"`
	Verified   []string `json:"verified_statuses"`
	Visits     []string `json:"visit_types"`
}) {
	if err := json.Unmarshal(rulesJSON, &r); err != nil || len(r.Delivered) == 0 || len(r.Training) == 0 || len(r.Visits) == 0 || len(r.Verified) == 0 {
		panic(fmt.Sprintf("regional: the embedded rules are unreadable: %v", err))
	}
	return r
}()

// placed is every live school with the country it belongs to, decided as
// country.SchoolIn decides it for one: the registry's row, else its region's
// country, else, with no region, its holder's. $1 are the countries read.
const placed = `placed AS MATERIALIZED (
 SELECT s.id, s.school_type, COALESCE(s.enrollment, 0) AS enrollment, s.cluster_id, COALESCE(s.operational_status, '') = 'closed' OR s.closed_at IS NOT NULL AS closed,
   COALESCE(sc.country_id, CASE WHEN s.region_id IS NOT NULL THEN ra.country_id ELSE ha.country_id END)::text AS country
 FROM school s
 LEFT JOIN country_registry.school_country sc ON sc.school_id = s.id AND sc.effective_from <= current_date AND (sc.effective_until IS NULL OR sc.effective_until > current_date)
 LEFT JOIN region r ON r.id = s.region_id LEFT JOIN country_registry.country_alias ra ON ra.alias = r.country
 LEFT JOIN staff_profile h ON h.id = s.account_owner_id AND h.deleted_at IS NULL LEFT JOIN country_registry.country_alias ha ON ha.alias = h.country
 WHERE s.deleted_at IS NULL
   AND COALESCE(sc.country_id, CASE WHEN s.region_id IS NOT NULL THEN ra.country_id ELSE ha.country_id END)::text = ANY($1::text[]))`

// PlacedSchools is placed, for the saves that choose schools by country.
const PlacedSchools = placed

// work is the year's activities in those countries: by the school, else the
// cluster's region, else the responsible person's country. $2 is the year.
// Work with no date is not planned yet, whatever its state says
// (workcount.Planned), so it reads as not planned. The person may be named by
// their staff record or by their account.
var work = placed + `, work AS MATERIALIZED (
 SELECT a.id, ` + workcount.Status("a") + ` AS status, a.activity_type, a.school_id, a.cluster_id, a.teachers_attended, a.leaders_attended, a.planned_date, a.project_id,
   a.responsible_staff_id, a.catalogue_item_id, a.delivery_method_snapshot, a.month, a.fy,
   COALESCE(p.country, CASE WHEN a.school_id IS NULL THEN CASE WHEN a.cluster_id IS NULL THEN ha.country_id ELSE ca.country_id END::text END) AS country
 FROM activity a LEFT JOIN placed p ON p.id = a.school_id
 LEFT JOIN cluster cl ON cl.id = a.cluster_id LEFT JOIN district d ON d.id = cl.district_id
 LEFT JOIN region r ON r.id = COALESCE(cl.region_id, d.region_id) LEFT JOIN country_registry.country_alias ca ON ca.alias = btrim(r.country)
 LEFT JOIN LATERAL (SELECT sp.country FROM staff_profile sp WHERE a.school_id IS NULL AND a.cluster_id IS NULL AND a.responsible_staff_id IN (sp.id, sp.user_id)
   ORDER BY sp.id = a.responsible_staff_id DESC, sp.deleted_at IS NULL DESC, sp.id LIMIT 1) h ON true
 LEFT JOIN country_registry.country_alias ha ON ha.alias = h.country
 WHERE a.fy = $2 AND a.deleted_at IS NULL)`

// Programme is one country's programme in a year.
type Programme struct {
	Schools, Core, Client, Champion, Clusters, Staff int
	Assessed, Visited, Trained                       int
	Planned, Delivered, Verified, Overdue            int
	Trainings, Visits                                int
	Teachers, Leaders, Students                      int64
	// OnPlansOnline are the teachers and leaders among those above whose
	// training was delivered online; Online are those of the online sessions,
	// which are on no plan. A session a plan also records as online, for the
	// same school and day, counts once: on the plan.
	OnPlansOnline, OnlineTeachers, OnlineLeaders   int64
	SSA                                            *float64
	CoreAssessed, CoreVisited, CoreTrained, LowSSA int
	ProjectActivities, ProjectDelivered, Projects  int
}

// Share is n of total as a percentage; nil when there is nothing to divide by.
func share(n, total int) *float64 {
	if total <= 0 {
		return nil
	}
	v := float64(n) / float64(total) * 100
	return &v
}

func (s *Service) programme(ctx context.Context, countries []string, fy string, today time.Time) (map[string]Programme, error) {
	return cached(ctx, s, "programme/"+fy+"/"+strings.Join(countries, ","), func(ctx context.Context) (map[string]Programme, error) {
		out := map[string]Programme{}
		rows, err := s.db.Query(ctx, `WITH `+work+`,
 done AS MATERIALIZED (SELECT DISTINCT school_id, activity_type = ANY($5::text[]) AS trains, activity_type = ANY($6::text[]) AS visits FROM work
   WHERE school_id IS NOT NULL AND status = ANY($3::text[])
  UNION SELECT DISTINCT t.school_id, true, false FROM work w JOIN cluster_activity_attendance t ON t.activity_id = w.id AND t.attended
   WHERE w.status = ANY($3::text[]) AND w.activity_type = ANY($5::text[])),
 reached AS MATERIALIZED (SELECT school_id, bool_or(trains) AS trained, bool_or(visits) AS visited FROM done GROUP BY school_id),
 scored AS MATERIALIZED (SELECT DISTINCT ON (r.school_id) r.school_id, r.average_score FROM ssa_record r JOIN placed p ON p.id = r.school_id
   WHERE r.fy = $2 AND r.deleted_at IS NULL AND r.verification_status = 'confirmed' ORDER BY r.school_id, r.date_of_ssa DESC, r.id),
 schools AS (SELECT p.country, count(*) FILTER (WHERE NOT p.closed) AS schools, count(*) FILTER (WHERE p.school_type = 'core' AND NOT p.closed) AS core,
   count(*) FILTER (WHERE p.school_type = 'client' AND NOT p.closed) AS client, count(*) FILTER (WHERE p.school_type = 'champion' AND NOT p.closed) AS champion,
   count(DISTINCT p.cluster_id) FILTER (WHERE NOT p.closed) AS clusters, count(sc.school_id) FILTER (WHERE NOT p.closed) AS assessed, avg(sc.average_score) FILTER (WHERE NOT p.closed) AS ssa,
   count(*) FILTER (WHERE re.visited AND NOT p.closed) AS visited, count(*) FILTER (WHERE re.trained AND NOT p.closed) AS trained,
   COALESCE(sum(p.enrollment) FILTER (WHERE re.school_id IS NOT NULL AND NOT p.closed), 0) AS students,
   count(*) FILTER (WHERE p.school_type = 'core' AND sc.school_id IS NOT NULL AND NOT p.closed) AS core_assessed,
   count(*) FILTER (WHERE p.school_type = 'core' AND re.visited AND NOT p.closed) AS core_visited,
   count(*) FILTER (WHERE p.school_type = 'core' AND re.trained AND NOT p.closed) AS core_trained,
   count(*) FILTER (WHERE sc.average_score < 5 AND NOT p.closed) AS low
  FROM placed p LEFT JOIN reached re ON re.school_id = p.id LEFT JOIN scored sc ON sc.school_id = p.id GROUP BY p.country),
 acts AS (SELECT w.country, count(*) FILTER (WHERE w.status <> ALL($4::text[])) AS planned, count(*) FILTER (WHERE w.status = ANY($3::text[])) AS delivered,
   count(*) FILTER (WHERE w.status = ANY($7::text[])) AS verified,
   count(*) FILTER (WHERE w.status = ANY($8::text[]) AND w.planned_date < $9::date) AS overdue,
   count(*) FILTER (WHERE w.status = ANY($3::text[]) AND w.activity_type = ANY($5::text[])) AS trainings,
   count(*) FILTER (WHERE w.status = ANY($3::text[]) AND w.activity_type = ANY($6::text[])) AS visits,
   COALESCE(sum(w.teachers_attended) FILTER (WHERE w.status = ANY($3::text[]) AND w.activity_type = ANY($5::text[])), 0) AS teachers,
   COALESCE(sum(w.leaders_attended) FILTER (WHERE w.status = ANY($3::text[]) AND w.activity_type = ANY($5::text[])), 0) AS leaders,
   count(*) FILTER (WHERE w.project_id IS NOT NULL AND w.status <> ALL($4::text[])) AS project_activities,
   count(*) FILTER (WHERE w.project_id IS NOT NULL AND w.status = ANY($3::text[])) AS project_delivered, count(DISTINCT w.project_id) AS projects
  FROM work w WHERE w.country = ANY($1::text[]) GROUP BY w.country),
 remote AS MATERIALIZED (SELECT w.country, w.school_id, w.planned_date::date AS day, COALESCE(w.teachers_attended, 0) + COALESCE(w.leaders_attended, 0) AS people
   FROM work w LEFT JOIN activity_catalogue_item i ON i.id = w.catalogue_item_id
  WHERE w.status = ANY($3::text[]) AND w.activity_type = ANY($5::text[]) AND COALESCE(NULLIF(w.delivery_method_snapshot, ''), i.delivery_method) = 'online'),
 sessions AS (SELECT x.country_id::text AS country, COALESCE(sum(x.teachers_attended), 0) AS teachers, COALESCE(sum(x.leaders_attended), 0) AS leaders
   FROM org_structure.online_session_school x JOIN org_structure.online_session s ON s.id = x.session_id
  WHERE `+orgstructure.LearningMeetings+` AND s.fy = $2 AND s.status = 'completed'
    AND NOT EXISTS (SELECT 1 FROM remote r WHERE r.school_id = x.school_id AND r.day = (s.starts_at AT TIME ZONE $10)::date) GROUP BY 1)
 SELECT c.id::text, COALESCE(s.schools, 0), COALESCE(s.core, 0), COALESCE(s.client, 0), COALESCE(s.champion, 0), COALESCE(s.clusters, 0),
  (SELECT count(*) FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id AND u.is_active AND u.deleted_at IS NULL
     JOIN country_registry.country_alias al ON al.alias = sp.country WHERE sp.deleted_at IS NULL AND al.country_id = c.id),
  COALESCE(s.assessed, 0), COALESCE(s.visited, 0), COALESCE(s.trained, 0), COALESCE(a.planned, 0), COALESCE(a.delivered, 0), COALESCE(a.verified, 0),
  COALESCE(a.overdue, 0), COALESCE(a.trainings, 0), COALESCE(a.visits, 0), COALESCE(a.teachers, 0)::bigint, COALESCE(a.leaders, 0)::bigint,
  COALESCE(s.students, 0)::bigint, s.ssa::float8, COALESCE(s.core_assessed, 0), COALESCE(s.core_visited, 0), COALESCE(s.core_trained, 0), COALESCE(s.low, 0),
  COALESCE(a.project_activities, 0), COALESCE(a.project_delivered, 0), COALESCE(a.projects, 0),
  COALESCE((SELECT sum(r.people) FROM remote r WHERE r.country = c.id::text), 0)::bigint, COALESCE(o.teachers, 0)::bigint, COALESCE(o.leaders, 0)::bigint
 FROM country_registry.country c LEFT JOIN schools s ON s.country = c.id::text LEFT JOIN acts a ON a.country = c.id::text LEFT JOIN sessions o ON o.country = c.id::text WHERE c.id::text = ANY($1::text[])`,
			countries, fy, rules.Delivered, rules.NotInPlan, rules.Training, rules.Visits, rules.Verified, rules.NotStarted, today, homecountry.ZoneName)
		if err != nil {
			return nil, fmt.Errorf("regional: reading the programme: %w", err)
		}
		var id string
		var p Programme
		_, err = pgx.ForEachRow(rows, []any{&id, &p.Schools, &p.Core, &p.Client, &p.Champion, &p.Clusters, &p.Staff, &p.Assessed, &p.Visited, &p.Trained,
			&p.Planned, &p.Delivered, &p.Verified, &p.Overdue, &p.Trainings, &p.Visits, &p.Teachers, &p.Leaders, &p.Students, &p.SSA, &p.CoreAssessed,
			&p.CoreVisited, &p.CoreTrained, &p.LowSSA, &p.ProjectActivities, &p.ProjectDelivered, &p.Projects,
			&p.OnPlansOnline, &p.OnlineTeachers, &p.OnlineLeaders}, func() error {
			out[id] = p
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("regional: reading the programme: %w", err)
		}
		return out, nil
	})
}

// Attended is every attendance at a training, whichever way it was held.
func (p Programme) Attended() int64 {
	return p.Teachers + p.Leaders + p.OnlineTeachers + p.OnlineLeaders
}

// total adds countries' programmes up. Countries share no school, so the
// sums count nobody twice; the SSA average is weighted by schools assessed.
func total(list map[string]Programme, countries []orgstructure.Country) Programme {
	var t Programme
	sum, n := 0.0, 0
	for _, c := range countries {
		p := list[c.ID]
		t.Schools += p.Schools
		t.Core += p.Core
		t.Client += p.Client
		t.Champion += p.Champion
		t.Clusters += p.Clusters
		t.Staff += p.Staff
		t.Assessed += p.Assessed
		t.Visited += p.Visited
		t.Trained += p.Trained
		t.Planned += p.Planned
		t.Delivered += p.Delivered
		t.Verified += p.Verified
		t.Overdue += p.Overdue
		t.Trainings += p.Trainings
		t.Visits += p.Visits
		t.Teachers += p.Teachers
		t.Leaders += p.Leaders
		t.OnPlansOnline += p.OnPlansOnline
		t.OnlineTeachers += p.OnlineTeachers
		t.OnlineLeaders += p.OnlineLeaders
		t.Students += p.Students
		t.CoreAssessed += p.CoreAssessed
		t.CoreVisited += p.CoreVisited
		t.CoreTrained += p.CoreTrained
		t.LowSSA += p.LowSSA
		t.ProjectActivities += p.ProjectActivities
		t.ProjectDelivered += p.ProjectDelivered
		t.Projects += p.Projects
		if p.SSA != nil {
			sum += *p.SSA * float64(p.Assessed)
			n += p.Assessed
		}
	}
	if n > 0 {
		v := sum / float64(n)
		t.SSA = &v
	}
	return t
}

// Month is one country's work in one month of the year.
type Month struct {
	Country                     string
	Month                       int
	Planned, Delivered, Overdue int
}

func (s *Service) months(ctx context.Context, countries []string, fy string, today time.Time) ([]Month, error) {
	return cached(ctx, s, "months/"+fy+"/"+strings.Join(countries, ","), func(ctx context.Context) ([]Month, error) {
		rows, err := s.db.Query(ctx, `WITH `+work+` SELECT w.country, COALESCE(EXTRACT(month FROM w.planned_date)::int, w.month), count(*) FILTER (WHERE w.status <> ALL($4::text[])),
  count(*) FILTER (WHERE w.status = ANY($3::text[])), count(*) FILTER (WHERE w.status = ANY($5::text[]) AND w.planned_date < $6::date)
 FROM work w WHERE w.country = ANY($1::text[]) AND COALESCE(EXTRACT(month FROM w.planned_date)::int, w.month) BETWEEN 1 AND 12 GROUP BY 1, 2`,
			countries, fy, rules.Delivered, rules.NotInPlan, rules.NotStarted, today)
		if err != nil {
			return nil, fmt.Errorf("regional: reading the year's months: %w", err)
		}
		return pgx.CollectRows(rows, pgx.RowToStructByPos[Month])
	})
}

// Money is one country's budget in a year, in its own currency.
type Money struct {
	Currency                                      string
	Envelope, Waiting, Requested, Paid, Accounted int64
	MonthsApproved, MonthsWaiting                 int
}

// base is what use is measured against.
func (m Money) base() int64 {
	if m.Envelope == 0 {
		return m.Requested
	}
	return m.Envelope
}

const approvedWords = "Paid out of what was approved"

// outOf says what use is measured against, as the figure's note.
func outOf(list map[string]Money, countries []orgstructure.Country) string {
	approved, asked := false, false
	for _, c := range countries {
		m := list[c.ID]
		approved = approved || m.Envelope > 0
		asked = asked || (m.Envelope == 0 && m.Requested > 0)
	}
	switch {
	case !asked:
		return approvedWords
	case approved:
		return "Paid out of what was approved, or requested where no budget is approved yet"
	}
	return "Paid out of what was requested. No budget is approved yet"
}

// use is what was paid out of the approved envelope, or of the advances
// asked for while no envelope is approved (the Country Director's own
// budget use).
func (m Money) use() *float64 {
	base := m.base()
	if base <= 0 {
		return nil
	}
	v := float64(m.Paid) / float64(base) * 100
	return &v
}

func (s *Service) money(ctx context.Context, countries []string, fy string) (map[string]Money, error) {
	return cached(ctx, s, "money/"+fy+"/"+strings.Join(countries, ","), func(ctx context.Context) (map[string]Money, error) {
		out := map[string]Money{}
		rows, err := s.db.Query(ctx, `WITH `+work+`,
 paid AS (SELECT w.country, sum(ar.amount) AS requested, sum(ar.disbursed_amount) AS paid, sum(ar.accounted_amount) AS accounted
   FROM advance_request ar JOIN work w ON w.id = ar.activity_id WHERE `+workcount.Asked("ar")+` GROUP BY w.country)
 SELECT c.id::text, COALESCE((SELECT v.currency_code FROM country_registry.country_config_version v WHERE v.country_id = c.id AND v.effective_from <= current_date
     ORDER BY v.effective_from DESC, v.version DESC LIMIT 1), ''),
  COALESCE(sum(b.total_amount) FILTER (WHERE b.status = ANY($3::text[])), 0)::bigint, COALESCE(sum(b.total_amount) FILTER (WHERE b.status = 'submitted_to_rvp'), 0)::bigint,
  COALESCE(max(p.requested), 0)::bigint, COALESCE(max(p.paid), 0)::bigint, COALESCE(max(p.accounted), 0)::bigint,
  count(*) FILTER (WHERE b.status = ANY($3::text[])), count(*) FILTER (WHERE b.status = 'submitted_to_rvp')
 FROM country_registry.country c LEFT JOIN country_registry.country_alias al ON al.country_id = c.id
 LEFT JOIN monthly_work_plan_budget b ON b.fy = $2 AND b.country_id = al.alias LEFT JOIN paid p ON p.country = c.id::text
 WHERE c.id::text = ANY($1::text[]) GROUP BY c.id`, countries, fy, rules.Approved)
		if err != nil {
			return nil, fmt.Errorf("regional: reading the budgets: %w", err)
		}
		var id string
		var m Money
		_, err = pgx.ForEachRow(rows, []any{&id, &m.Currency, &m.Envelope, &m.Waiting, &m.Requested, &m.Paid, &m.Accounted, &m.MonthsApproved, &m.MonthsWaiting}, func() error {
			out[id] = m
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("regional: reading the budgets: %w", err)
		}
		return out, nil
	})
}

// People is one country's HR indicators: counts only, nobody named.
type People struct {
	Staff, OnLeave, LeaveWaiting, Vacancies, Onboarding, Leaving, Plans, Cases int
	Reviews, ReviewsClosed, Learning, LearningDone, Overloaded                 int
}

func (s *Service) people(ctx context.Context, countries []string, fy string, today time.Time) (map[string]People, error) {
	return cached(ctx, s, "people/"+fy+"/"+strings.Join(countries, ","), func(ctx context.Context) (map[string]People, error) {
		out := map[string]People{}
		// A leave's days are kept as text, so they compare as text.
		rows, err := s.db.Query(ctx, `WITH staff AS MATERIALIZED (SELECT sp.id, sp.user_id, al.country_id::text AS country FROM staff_profile sp
   JOIN "user" u ON u.id = sp.user_id AND u.is_active AND u.deleted_at IS NULL JOIN country_registry.country_alias al ON al.alias = sp.country
   WHERE sp.deleted_at IS NULL AND al.country_id::text = ANY($1::text[]))
 SELECT c.id::text, (SELECT count(*) FROM staff s WHERE s.country = c.id::text),
  (SELECT count(DISTINCT l.staff_id) FROM leave l JOIN staff s ON s.id = l.staff_id WHERE s.country = c.id::text AND l.status = 'approved' AND l.start_date <= $3 AND l.end_date >= $3),
  (SELECT count(*) FROM leave l JOIN staff s ON s.id = l.staff_id WHERE s.country = c.id::text AND l.status = 'pending'),
  (SELECT count(*) FROM hr_vacancy v JOIN country_registry.country_alias al ON al.alias = v.country WHERE al.country_id = c.id AND v.status IN ('pending_approval', 'approved', 'open')),
  (SELECT count(*) FROM hr_onboarding_plan o JOIN staff s ON s.id = o.staff_id WHERE s.country = c.id::text AND o.status <> 'closed'),
  (SELECT count(*) FROM hr_offboarding o JOIN staff_profile sp ON sp.id = o.staff_id JOIN country_registry.country_alias al ON al.alias = sp.country
     WHERE al.country_id = c.id AND NOT o.clearance_completed),
  (SELECT count(*) FROM hr_pip_plan p JOIN staff s ON s.id = p.staff_id WHERE s.country = c.id::text AND p.status IN ('active', 'progress_review', 'extended')),
  (SELECT count(*) FROM hr_relations_case r JOIN staff s ON s.id = r.subject_staff_id WHERE s.country = c.id::text AND r.status NOT IN ('resolved', 'closed')),
  (SELECT count(DISTINCT r.staff_id) FROM hr_performance_review r JOIN staff s ON s.id = r.staff_id WHERE s.country = c.id::text AND r.fy = $2),
  (SELECT count(DISTINCT r.staff_id) FROM hr_performance_review r JOIN staff s ON s.id = r.staff_id WHERE s.country = c.id::text AND r.fy = $2 AND r.manager_assessed_at IS NOT NULL),
  (SELECT count(*) FROM pd_request p JOIN staff s ON s.id = p.staff_id WHERE s.country = c.id::text AND p.fy = $2 AND p.submitted_at IS NOT NULL),
  (SELECT count(*) FROM pd_request p JOIN staff s ON s.id = p.staff_id WHERE s.country = c.id::text AND p.fy = $2 AND p.marked_complete_at IS NOT NULL),
  (SELECT count(*) FROM (SELECT s.id FROM activity a JOIN staff s ON a.responsible_staff_id IN (s.id, s.user_id) WHERE s.country = c.id::text AND a.fy = $2
     AND a.deleted_at IS NULL AND a.status = ANY($4::text[]) AND a.planned_date < $5::date GROUP BY 1 HAVING count(*) >= 10) late)
 FROM country_registry.country c WHERE c.id::text = ANY($1::text[])`, countries, fy, today.Format(time.DateOnly), rules.NotStarted, today)
		if err != nil {
			return nil, fmt.Errorf("regional: reading the HR indicators: %w", err)
		}
		var id string
		var p People
		_, err = pgx.ForEachRow(rows, []any{&id, &p.Staff, &p.OnLeave, &p.LeaveWaiting, &p.Vacancies, &p.Onboarding, &p.Leaving, &p.Plans, &p.Cases,
			&p.Reviews, &p.ReviewsClosed, &p.Learning, &p.LearningDone, &p.Overloaded}, func() error {
			out[id] = p
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("regional: reading the HR indicators: %w", err)
		}
		return out, nil
	})
}

// Lending is one country's loans in a year: the existing portfolio figures
// (btportfolio.MetricsOf) over the country's own loans.
type Lending struct {
	btportfolio.Metrics
	Loans, Processing, Active, Repaid, Defaulted, UnverifiedUse int
}

func (s *Service) lending(ctx context.Context, countries []string, fy string, now time.Time) (map[string]Lending, error) {
	return cached(ctx, s, "lending/"+fy+"/"+strings.Join(countries, ","), func(ctx context.Context) (map[string]Lending, error) {
		rows, err := s.db.Query(ctx, `WITH `+placed+` SELECT p.country, l.id, l.status, l.ia_validation_status = 'pending' AND l.status IN ('disbursed', 'active', 'repaid')
 FROM bt_mfi_loan l JOIN placed p ON p.id = l.school_id WHERE l.deleted_at IS NULL AND $2::text <> ''`, countries, fy)
		if err != nil {
			return nil, fmt.Errorf("regional: reading the loans: %w", err)
		}
		out, ids := map[string]Lending{}, map[string][]string{}
		var in, id, status string
		var unverified bool
		if _, err := pgx.ForEachRow(rows, []any{&in, &id, &status, &unverified}, func() error {
			l := out[in]
			l.Loans++
			switch status {
			case "processing":
				l.Processing++
			case "active", "disbursed":
				l.Active++
			case "repaid":
				l.Repaid++
			case "defaulted":
				l.Defaulted++
			}
			if unverified {
				l.UnverifiedUse++
			}
			out[in], ids[in] = l, append(ids[in], id)
			return nil
		}); err != nil {
			return nil, fmt.Errorf("regional: reading the loans: %w", err)
		}
		for in, l := range out {
			if l.Metrics, err = btportfolio.MetricsOf(ctx, s.db, ids[in], fy, btportfolio.Filters{}, now); err != nil {
				return nil, err
			}
			out[in] = l
		}
		return out, nil
	})
}

// Technology is one country's verified school technology.
type Technology struct {
	Schools, Units, Working, Teachers, Learners, Waiting, Checked int
	// UnitsChecked are the devices a check or a partner's count of the last
	// six months speaks for, and Due the schools with devices without one.
	// Working devices come from those only. Using are the schools a check found
	// using devices InUseHours a week or more, the same schools every other
	// page counts, and Learners their enrollment. Teachers and hours are
	// asked for in the checks. Routers, licences and laboratories are not
	// devices (Gear).
	UnitsChecked, Due, Using int
	// Attendances are teachers' places at EdTech trainings: one teacher at
	// two trainings is two. Sessions are the online ones among the
	// trainings: one held for two countries is each one's, and once in a sum.
	Attendances, Trainings, Projects, Delivered int
	Financed                                    int
	Hours                                       *float64
	Sessions                                    []string
}

func (s *Service) technology(ctx context.Context, countries []string, fy string) (map[string]Technology, error) {
	return cached(ctx, s, "technology/"+fy+"/"+strings.Join(countries, ","), func(ctx context.Context) (map[string]Technology, error) {
		out := map[string]Technology{}
		rows, err := s.db.Query(ctx, `WITH `+work+`,
 kit AS MATERIALIZED (SELECT d.*, p.country AS held FROM impact_edtech_deployment d JOIN placed p ON p.id = d.school_id WHERE d.deleted_at IS NULL),
 `+Gear("gear", inPlaced, "current_date - "+strconv.Itoa(CheckDays), false)+`, `+used("gear", inPlaced, "current_date - "+strconv.Itoa(CheckDays), strconv.Itoa(InUseHours))+`,
 there AS (SELECT p.country AS held, p.id, p.enrollment, COALESCE((SELECT u.used FROM now_used u WHERE u.school_id = p.id), false) AS used, sum(g.units) AS units, sum(g.spoken) AS spoken, sum(g.working) AS working FROM gear g JOIN placed p ON p.id = g.school_id WHERE g.kind IN `+DevicesSQL+` GROUP BY 1, 2, 3, 4),
 held AS (SELECT held, count(*) AS schools, sum(units) AS units, sum(spoken) AS spoken, sum(working) AS working, count(*) FILTER (WHERE spoken < units) AS due, count(*) FILTER (WHERE used) AS in_use, COALESCE(sum(enrollment) FILTER (WHERE used), 0) AS learners FROM there GROUP BY 1),
 looked AS (SELECT DISTINCT ON (k.deployment_id) k.deployment_id, k.units_functional, k.teachers_using, k.weekly_use_hours
   FROM impact_edtech_check k JOIN kit ON kit.id = k.deployment_id WHERE k.deleted_at IS NULL AND k.verification_status = 'confirmed' AND k.checked_on > current_date - `+strconv.Itoa(CheckDays)+` ORDER BY k.deployment_id, k.checked_on DESC, k.id),
 online AS (SELECT x.country_id::text AS country, array_agg(DISTINCT s.id::text) AS sessions FROM org_structure.online_session s JOIN org_structure.online_session_country x ON x.session_id = s.id
   JOIN activity_catalogue_item i ON i.id = s.catalogue_item_id AND i.training_category = 'EdTech' WHERE s.fy = $2 AND s.status = 'completed' GROUP BY 1),
 came AS (SELECT o.country_id::text AS country, COALESCE(sum(o.teachers_attended), 0) AS teachers FROM org_structure.online_session s JOIN org_structure.online_session_school o ON o.session_id = s.id
   JOIN activity_catalogue_item i ON i.id = s.catalogue_item_id AND i.training_category = 'EdTech' WHERE s.fy = $2 AND s.status = 'completed' GROUP BY 1),
 taught AS (SELECT w.country, count(*) FILTER (WHERE w.status = ANY($3::text[])) AS trainings,
     COALESCE(sum(w.teachers_attended) FILTER (WHERE w.status = ANY($3::text[])), 0) AS teachers
   FROM work w JOIN activity_catalogue_item i ON i.id = w.catalogue_item_id AND i.training_category = 'EdTech' GROUP BY w.country),
 ran AS (SELECT w.country, count(DISTINCT w.project_id) AS projects, count(*) FILTER (WHERE w.status = ANY($3::text[])) AS delivered
   FROM work w JOIN project j ON j.id = w.project_id AND j.deleted_at IS NULL AND `+EdTechProject+` GROUP BY w.country)
 SELECT c.id::text, COALESCE(max(h.schools), 0), COALESCE(max(h.units), 0)::int,
  COALESCE(max(h.working), 0)::int, COALESCE(sum(l.teachers_using), 0), COALESCE(max(h.learners), 0)::int, count(*) FILTER (WHERE k.verification_status = 'pending'),
  count(l.deployment_id), COALESCE(max(t.teachers), 0) + COALESCE(max(e.teachers), 0), COALESCE(max(t.trainings), 0), COALESCE(max(r.projects), 0), COALESCE(max(r.delivered), 0),
  count(DISTINCT k.loan_id) FILTER (WHERE k.verification_status = 'confirmed'), avg(l.weekly_use_hours)::float8,
  COALESCE(max(h.spoken), 0)::int, COALESCE(max(h.due), 0), COALESCE(max(h.in_use), 0), COALESCE((SELECT o.sessions FROM online o WHERE o.country = c.id::text), '{}')
 FROM country_registry.country c LEFT JOIN kit k ON k.held = c.id::text LEFT JOIN looked l ON l.deployment_id = k.id LEFT JOIN held h ON h.held = c.id::text
 LEFT JOIN taught t ON t.country = c.id::text LEFT JOIN ran r ON r.country = c.id::text LEFT JOIN came e ON e.country = c.id::text WHERE c.id::text = ANY($1::text[]) GROUP BY c.id`, countries, fy, rules.Delivered)
		if err != nil {
			return nil, fmt.Errorf("regional: reading the school technology: %w", err)
		}
		var id string
		var t Technology
		_, err = pgx.ForEachRow(rows, []any{&id, &t.Schools, &t.Units, &t.Working, &t.Teachers, &t.Learners, &t.Waiting, &t.Checked, &t.Attendances, &t.Trainings,
			&t.Projects, &t.Delivered, &t.Financed, &t.Hours, &t.UnitsChecked, &t.Due, &t.Using, &t.Sessions}, func() error {
			t.Trainings += len(t.Sessions)
			out[id] = t
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("regional: reading the school technology: %w", err)
		}
		return out, nil
	})
}

// The figures of a region are read once and kept a minute: the same country
// totals answer the dashboard, the oversight pages and every holder's own
// page. Who may read them is decided before, on every request.
const kept = time.Minute

type memo struct {
	sync.Mutex
	list map[string]*slot
}

type slot struct {
	sync.Mutex
	at    time.Time
	value any
}

func cached[T any](ctx context.Context, s *Service, key string, read func(context.Context) (T, error)) (T, error) {
	// With pages kept, a figure holds until a record under it changes.
	if readcache.On(ctx) {
		return readcache.Do(ctx, "regional:"+countryctx.Wanted(ctx)+":"+key, read)
	}
	s.memo.Lock()
	if s.memo.list == nil || len(s.memo.list) > 500 {
		s.memo.list = map[string]*slot{}
	}
	x := s.memo.list[key]
	if x == nil {
		x = &slot{}
		s.memo.list[key] = x
	}
	s.memo.Unlock()
	// One reader works a figure out; the others wait for it.
	x.Lock()
	defer x.Unlock()
	if v, ok := x.value.(T); ok && s.now().Sub(x.at) < kept {
		return v, nil
	}
	v, err := read(ctx)
	if err != nil {
		var none T
		return none, err
	}
	x.at, x.value = s.now(), v
	return v, nil
}

// yearDays are a fiscal year's first and last day (1 October to 30 September).
func yearDays(fy string) (time.Time, time.Time) {
	n, _ := strconv.Atoi(fy)
	return time.Date(n-1, time.October, 1, 0, 0, 0, 0, time.UTC), time.Date(n, time.September, 30, 0, 0, 0, 0, time.UTC)
}
