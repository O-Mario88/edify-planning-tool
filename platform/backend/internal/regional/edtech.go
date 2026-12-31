package regional

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/frontdoor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

// How the EdTech pages count (docs/migration/193-regional-edtech-lead.md):
// one reading of every school, and the priorities' own records. Both are
// read once and kept a minute, like the region's other figures.

// CheckDays is how long a confirmed check or count of the devices speaks for a
// school: six months. InUseHours is the least weekly use that counts.
const (
	CheckDays  = 183
	InUseHours = 2
	// SupportMonths is how long after EdTech support began a school's score is
	// first held against the one before it, and LeastCompared how many such
	// schools a mean needs. Both are proposals for Impact Assessment to set.
	SupportMonths = 6
	LeastCompared = 30
)

// EdTechProject is the SQL that a project (aliased j) is an EdTech one: what
// the administrator said, else its code.
const EdTechProject = `COALESCE((SELECT ep.is_edtech FROM edtech.project ep WHERE ep.project_id = j.id), j.code ILIKE '%EDTECH%')`

// Steps of a school's journey with technology, in order.
const (
	NotStarted = iota
	Assessed
	Equipped
	TrainedFor
	InUse
	Sustained
)

// StepNames are the journey's steps as the pages say them.
var StepNames = []string{"Not started", "Assessed", "Equipped", "Trained", "In use", "Sustained"}

// StepNeeds is what a school at each step needs next.
var StepNeeds = []string{"Readiness assessment", "Equipment", "EdTech training", "A check that shows regular use", "Six months of use and someone who maintains it", "Nothing"}

// Journey is one open school and what is confirmed about its technology.
type Journey struct {
	ID, Code, Name, District, Country, Type string
	Learners                                int
	AssessedOn                              *time.Time
	SafeUse                                 *int
	Maintained, Planned                     bool
	Units                                   int
	EquippedOn                              *time.Time
	TrainedOn                               *time.Time
	Foundations                             bool
	CheckedOn                               *time.Time
	UnitsChecked, Working                   int
	Using, Held                             bool
	ObservedOn, ObservedAgain               *time.Time
	Observed, Applying                      int
	Faults                                  int
	Next                                    *time.Time
	// Integration is a confirmed Integration training. Officer is who holds the
	// school. Power and Internet are the last answers given about it, "yes" or
	// "no", and empty when nobody was asked.
	Integration              bool
	Officer, Power, Internet string
	// Assigned is whether a CCEO or a Program Lead put the school forward for an
	// EdTech program and it still stands, or it is a school of an EdTech
	// project. AssignedBy is who, with their role.
	Assigned   bool
	AssignedBy string
}

// AssignedOnly are the schools assigned for EdTech.
func AssignedOnly(list []Journey) []Journey {
	return slices.DeleteFunc(slices.Clone(list), func(j Journey) bool { return !j.Assigned })
}

// Step is how far the school has come: each step needs those before it, so
// a school whose equipment stops being used goes back.
func (j Journey) Step() int {
	for i, done := range []bool{j.AssessedOn != nil, j.Units > 0, j.TrainedOn != nil, j.Using, j.Held && j.Maintained} {
		if !done {
			return i
		}
	}
	return Sustained
}

// Need is the first thing missing. An unsafe answer about safe use comes
// before anything else.
func (j Journey) Need() string {
	if j.SafeUse != nil && *j.SafeUse == 0 {
		return "Safe and wise use"
	}
	return StepNeeds[j.Step()]
}

// taught is every EdTech course a school had: the plan's activities, and
// the Teacher Online Learning Manager's sessions it came to. A partner's training
// is a standard one that names its course; a follow-up names it too and is not
// a training.
var taught = `taught AS MATERIALIZED (
 SELECT x.school, i.stable_code AS course, x.day, x.fy, x.verified, x.who, x.ref FROM activity_catalogue_item i JOIN LATERAL (
   SELECT u.school, COALESCE(a.actual_delivery_date, a.planned_date) AS day, a.fy, a.status = ANY($4::text[]) AS verified, COALESCE(a.teachers_attended, 0) AS who, a.id AS ref
    FROM activity a CROSS JOIN LATERAL (SELECT a.school_id AS school WHERE a.school_id IS NOT NULL UNION SELECT unnest(a.attended_school_ids)) u
    WHERE (a.catalogue_item_id = i.id OR a.training_course_id = i.id AND a.activity_type LIKE '%training%' AND a.activity_type NOT LIKE '%follow_up%') AND a.deleted_at IS NULL AND a.status = ANY($3::text[])
   UNION ALL
   SELECT o.school_id, (s.starts_at AT TIME ZONE '` + homecountry.ZoneName + `')::date, s.fy, true, COALESCE(o.teachers_attended, 0), s.id::text
    FROM org_structure.online_session s JOIN org_structure.online_session_school o ON o.session_id = s.id
    WHERE s.catalogue_item_id = i.id AND s.status = 'completed' AND COALESCE(o.teachers_attended, 0) + COALESCE(o.leaders_attended, 0) > 0) x ON true
 WHERE i.training_category = 'EdTech' OR i.stable_code = 'LEARNER_CENTERED_APPROACHES')`

// inPlaced is every school of the countries asked for.
const inPlaced = `school_id IN (SELECT id FROM placed)`

// Journeys are every open school of some countries, by name.
func (s *Service) Journeys(ctx context.Context, countries []string, today time.Time) ([]Journey, error) {
	return cached(ctx, s, "journeys/"+today.Format(time.DateOnly)+"/"+strings.Join(countries, ","), func(ctx context.Context) ([]Journey, error) {
		rows, err := s.db.Query(ctx, `WITH `+placed+`, `+taught+`,
`+Gear("gear", inPlaced, "$2::date - $5::int", false)+`, `+used("gear", inPlaced, "$2::date - $5::int", "$6::int")+`,
 has AS (SELECT school_id, sum(units) AS units, max(equipped) AS day, max(last) AS checked, sum(spoken) AS checked_units, sum(working) AS working, COALESCE(sum(damaged), 0) AS damaged FROM gear WHERE kind IN `+DevicesSQL+` GROUP BY 1),
 kept AS (SELECT school_id, max(day) - min(day) >= $5::int AS held FROM uses WHERE used GROUP BY 1),
 ready AS (SELECT DISTINCT ON (school_id) school_id, assessed_on, safe_use, maintainer <> '' AS maintained, maintenance_plan <> '' AS planned FROM edtech.readiness WHERE status = 'confirmed' ORDER BY school_id, assessed_on DESC, id),
 learnt AS (SELECT school, max(day) FILTER (WHERE day <= $2::date) AS day, bool_or(course = 'EDTECH_FOUNDATIONS') AS foundations, bool_or(course = 'EDTECH_INTEGRATION') AS integration FROM taught WHERE course <> 'LEARNER_CENTERED_APPROACHES' GROUP BY 1),
 watched AS (SELECT o.school_id, max(o.observed_on) AS day, max(o.observed_on) FILTER (WHERE o.round = 2) AS again, sum(o.observed) FILTER (WHERE o.observed_on > $2::date - 365) AS observed,
   sum(o.applying) FILTER (WHERE o.observed_on > $2::date - 365) AS applying FROM edtech.observation o WHERE o.status = 'confirmed' GROUP BY 1),
 told AS (SELECT DISTINCT ON (school_id) school_id, COALESCE(answers->>'power', '') AS power, COALESCE(answers->>'internet', '') AS internet FROM edtech.request WHERE COALESCE(answers->>'power', '') || COALESCE(answers->>'internet', '') <> '' ORDER BY school_id, added_at DESC, id),
 chosen AS (SELECT DISTINCT ON (c.school_id) c.school_id, CASE WHEN au.name <> '' THEN au.name || CASE au.active_role WHEN 'CCEO' THEN ', CCEO' WHEN 'Program Lead' THEN ', Program Lead' WHEN 'ProjectCoordinator' THEN ', Project Coordinator' ELSE '' END ELSE '' END AS by
   FROM (SELECT school_id, added_by AS who, added_at AS at FROM edtech.request WHERE status IN ('waiting', 'accepted')
    UNION ALL SELECT a.school_id, a.assigned_by, a.created_at FROM project_school_assignment a JOIN project j ON j.id = a.project_id WHERE `+EdTechProject+`) c LEFT JOIN "user" au ON au.id = c.who
   ORDER BY c.school_id, COALESCE(au.active_role, '') IN ('CCEO', 'Program Lead') DESC, au.name IS NULL, c.at DESC),
 broken AS (SELECT school_id, count(*) AS n FROM edtech.fault WHERE status <> 'closed' GROUP BY 1),
 next AS (SELECT a.school_id, min(a.planned_date) AS day FROM activity a WHERE a.planned_date >= $2::date AND a.deleted_at IS NULL AND a.school_id IS NOT NULL AND a.status = ANY($7::text[]) GROUP BY 1)
 SELECT p.id, s.school_id, s.name, COALESCE(d.name, ''), p.country, COALESCE(p.school_type, ''), p.enrollment, r.assessed_on, r.safe_use, COALESCE(r.maintained, false), COALESCE(r.planned, false),
  COALESCE(h.units, 0)::int, h.day, l.day, COALESCE(l.foundations, false), h.checked, COALESCE(h.checked_units, 0)::int, COALESCE(h.working, 0)::int, COALESCE(u.used, false), COALESCE(k.held, false),
  w.day, w.again, COALESCE(w.observed, 0)::int, COALESCE(w.applying, 0)::int, COALESCE(b.n, 0)::int, n.day, COALESCE(l.integration, false), COALESCE(ou.name, ''), COALESCE(t.power, ''), COALESCE(t.internet, ''), c.school_id IS NOT NULL, COALESCE(c.by, '')
 FROM placed p JOIN school s ON s.id = p.id LEFT JOIN district d ON d.id = s.district_id LEFT JOIN ready r ON r.school_id = p.id LEFT JOIN has h ON h.school_id = p.id LEFT JOIN kept k ON k.school_id = p.id LEFT JOIN now_used u ON u.school_id = p.id
 LEFT JOIN learnt l ON l.school = p.id LEFT JOIN watched w ON w.school_id = p.id LEFT JOIN broken b ON b.school_id = p.id LEFT JOIN next n ON n.school_id = p.id LEFT JOIN told t ON t.school_id = p.id LEFT JOIN chosen c ON c.school_id = p.id
 LEFT JOIN staff_profile o ON o.id = s.account_owner_id LEFT JOIN "user" ou ON ou.id = o.user_id
 WHERE NOT p.closed ORDER BY s.name, p.id`, countries, today, rules.Delivered, rules.Verified, CheckDays, InUseHours, rules.NotStarted)
		if err != nil {
			return nil, fmt.Errorf("regional: reading the schools' technology: %w", err)
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Journey])
		if err != nil {
			return nil, fmt.Errorf("regional: reading the schools' technology: %w", err)
		}
		return list, nil
	})
}

// EdTechPriority is one of the EdTech priorities: the eight of the strategic
// plan, whose numbers are the existing milestones', and the three added with
// the Regional EdTech Lead (Added).
type EdTechPriority struct {
	Code, Title, Unit, Role, Counts string
	// Course is the catalogue's course whose verified delivery counts.
	Course string
	// ByType is a number of schools, which core and client schools share.
	ByType, Added bool
	// ByUse counts the platform's use and not the course, which stays the one
	// its trainings are given in.
	ByUse bool
	codes []string
}

// EdTechPriorities are them, in the plan's order.
var EdTechPriorities = []EdTechPriority{
	{Code: "EDTECH_PIPELINE", Title: "EdTech pipeline", Unit: "schools", Role: "ProjectCoordinator", ByType: true, Counts: "Schools with a confirmed readiness assessment this year"},
	{Code: "EDTECH_FOUNDATIONS", Title: "EdTech Foundations", Unit: "schools", Role: "ProjectCoordinator", ByType: true, Course: "EDTECH_FOUNDATIONS", Counts: "Schools with a verified Foundations training this year"},
	{Code: "EDTECH_ACCESS", Title: "EdTech access", Unit: "schools", Role: "ProjectCoordinator", ByType: true, Counts: "Schools with confirmed equipment delivered this year"},
	{Code: "EDTECH_INTEGRATION", Title: "EdTech Integration", Unit: "schools", Role: "ProjectCoordinator", ByType: true, Course: "EDTECH_INTEGRATION", Counts: "Schools with a verified Integration training this year"},
	{Code: "EDTECH_SKILLING", Title: "EdTech skilling", Unit: "schools", Role: "ProjectCoordinator", ByType: true, Course: "TECH_SKILLS_EMPLOYABLE_FUTURE", Counts: "Schools with a verified digital skills training this year"},
	{Code: "LEARNING_PLATFORM", Title: "Learning platform with local content", Unit: "schools", Role: "ProjectCoordinator", ByType: true, Course: "LEARNER_CENTERED_APPROACHES", Counts: "Schools confirmed with learners active on the platform this year", ByUse: true, codes: []string{"LEARNING_PLATFORM_USAGE"}},
	{Code: "VENDOR_LENDING", Title: "Lending to EdTech vendors", Unit: "loans", Role: "BusinessTransformationOfficer", Counts: "Loans to vendors recorded as taken this year"},
	{Code: "EDTECH_CONFERENCE", Title: "EdTech conference", Unit: "events", Role: "ProjectCoordinator", Counts: "Conferences recorded as held this year", codes: []string{"EDTECH_CONFERENCES"}},
	{Code: "SAFE_USE", Title: "Safe and wise use", Unit: "schools", Role: "ProjectCoordinator", ByType: true, Added: true, Counts: "Schools confirmed ready for safe and wise use this year"},
	{Code: "STAFF_SKILLS", Title: "Staff EdTech skills", Unit: "staff", Role: "CountryDirector", Added: true, Counts: "Staff at level 3 or higher in all six EdTech skills"},
	{Code: "KEPT_WORKING", Title: "Equipment kept working", Unit: "schools", Role: "ProjectCoordinator", ByType: true, Added: true, Counts: "Schools with 80% or more of the checked devices working"},
}

// EdTechPriorityOf is a priority by its code.
func EdTechPriorityOf(code string) (EdTechPriority, bool) {
	i := slices.IndexFunc(EdTechPriorities, func(p EdTechPriority) bool { return p.Code == code })
	if i < 0 {
		return EdTechPriority{}, false
	}
	return EdTechPriorities[i], true
}

// Skilled is the level of a skill that counts, and Skills how many there are.
const (
	Skilled = 3
	Skills  = 6
)

// Counted is one thing that counts towards a priority, once: a school, a
// member of staff, a loan or an event, on the first day it did. The checks
// and the observations are counted too, for the plans' own lines.
type Counted struct {
	Priority, Country, Type, Ref string
	Day                          time.Time
}

// Checks and Observations are the codes the plans' lines count besides the
// priorities.
const (
	ChecksDone       = "CHECKS"
	ObservationsDone = "OBSERVATIONS"
)

// Accepted are a year's confirmed results in some countries.
func (s *Service) Accepted(ctx context.Context, countries []string, fy string, today time.Time) ([]Counted, error) {
	return cached(ctx, s, "accepted/"+fy+"/"+today.Format(time.DateOnly)+"/"+strings.Join(countries, ","), func(ctx context.Context) ([]Counted, error) {
		first, last := yearDays(fy)
		courses, codes := []string{}, []string{}
		for _, p := range EdTechPriorities {
			if p.Course != "" && !p.ByUse {
				courses, codes = append(courses, p.Course), append(codes, p.Code)
			}
		}
		rows, err := s.db.Query(ctx, `WITH `+placed+`, `+taught+`, `+Gear("gear", inPlaced, "$5::date - 1", false)+`, found AS (
 SELECT c.code, t.school AS ref, t.day FROM taught t JOIN unnest($7::text[], $8::text[]) AS c (course, code) ON c.course = t.course WHERE t.fy = $2 AND t.verified
 UNION ALL SELECT 'LEARNING_PLATFORM', school_id, (month + interval '1 month' - interval '1 day')::date FROM edtech.online_use WHERE status = 'confirmed' AND used AND fy = $2
 UNION ALL SELECT 'EDTECH_PIPELINE', school_id, assessed_on FROM edtech.readiness WHERE status = 'confirmed' AND assessed_on BETWEEN $5::date AND $6::date
 UNION ALL SELECT 'SAFE_USE', school_id, assessed_on FROM (SELECT DISTINCT ON (school_id) school_id, assessed_on, safe_use FROM edtech.readiness WHERE status = 'confirmed' AND assessed_on BETWEEN $5::date AND $6::date ORDER BY school_id, assessed_on DESC, id) x WHERE safe_use = 2
 UNION ALL SELECT 'EDTECH_ACCESS', school_id, deployed_on FROM impact_edtech_deployment WHERE deleted_at IS NULL AND verification_status = 'confirmed' AND deployed_on BETWEEN $5::date AND $6::date
 UNION ALL SELECT '`+ChecksDone+`', school_id, checked_on FROM impact_edtech_check WHERE deleted_at IS NULL AND verification_status = 'confirmed' AND checked_on BETWEEN $5::date AND $6::date
 UNION ALL SELECT DISTINCT '`+ChecksDone+`', school_id, day FROM gear_said WHERE day BETWEEN $5::date AND $6::date
 UNION ALL SELECT '`+ObservationsDone+`', school_id, observed_on FROM edtech.observation WHERE status = 'confirmed' AND observed_on BETWEEN $5::date AND $6::date
 UNION ALL SELECT 'KEPT_WORKING', school_id, max(last) FROM gear WHERE kind IN `+DevicesSQL+` AND spoken > 0 AND last <= $6::date GROUP BY 2 HAVING sum(working) * 100 >= sum(spoken) * 80)
 SELECT f.code, p.country, COALESCE(p.school_type, ''), f.ref, min(COALESCE(f.day, $5::date)) FROM found f JOIN placed p ON p.id = f.ref WHERE cardinality($3::text[]) + cardinality($4::text[]) > 0 GROUP BY 1, 2, 3, 4
 UNION ALL SELECT 'VENDOR_LENDING', country_id::text, '', id::text, taken_on FROM edtech.offer WHERE way = 'vendor_loan' AND country_id::text = ANY($1::text[]) AND taken_on BETWEEN $5::date AND $6::date
 UNION ALL SELECT 'EDTECH_CONFERENCE', country_id::text, '', id::text, held_on FROM edtech.event WHERE kind = 'conference' AND status = 'held' AND country_id::text = ANY($1::text[]) AND held_on BETWEEN $5::date AND $6::date
 UNION ALL SELECT 'STAFF_SKILLS', al.country_id::text, '', sp.id, max(m.at)::date FROM staff_profile sp JOIN country_registry.country_alias al ON al.alias = sp.country
   JOIN (SELECT DISTINCT ON (staff_id, skill) staff_id, skill, level, at FROM edtech.skill_mark WHERE at < $6::date + 1 ORDER BY staff_id, skill, at DESC, id) m ON m.staff_id = sp.id AND m.level >= `+strconv.Itoa(Skilled)+`
   WHERE sp.deleted_at IS NULL AND al.country_id::text = ANY($1::text[]) GROUP BY al.country_id, sp.id HAVING count(*) = `+strconv.Itoa(Skills)+`
 ORDER BY 1, 2, 4`, countries, fy, rules.Delivered, rules.Verified, first, last, courses, codes)
		if err != nil {
			return nil, fmt.Errorf("regional: reading the EdTech results: %w", err)
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Counted])
		if err != nil {
			return nil, fmt.Errorf("regional: reading the EdTech results: %w", err)
		}
		return list, nil
	})
}

// EdTechTarget is one priority in one country in a year: its number, what
// was done and what should have been by today.
type EdTechTarget struct {
	Priority                    EdTechPriority
	Country                     string
	Core, Client, Whole         *int
	CoreDone, ClientDone, Done  int
	Value                       *int
	ToDate                      float64
	FromPlan, AgreedHere, Asked bool
	// Sent is a number a country's own copy sent.
	Sent bool
}

// Progress is what was done of what should have been by now, 100 at most;
// nil with no number or nothing due yet.
func (t EdTechTarget) Progress() *float64 {
	if t.Value == nil || t.ToDate < 0.5 {
		return nil
	}
	v := math.Min(100, float64(t.Done)/t.ToDate*100)
	return &v
}

// EdTechTargets are every country's priorities: the number agreed in the
// country, else the strategic plan's own; what is due by today follows the
// country's approved plan where it has the priority, else the year's days.
func (s *Service) EdTechTargets(ctx context.Context, countries []orgstructure.Country, fy string, today time.Time) ([]EdTechTarget, error) {
	here, apart, err := s.apart(ctx, countries, fy)
	if err != nil {
		return nil, err
	}
	ids := orgstructure.IDs(here)
	done, err := s.Accepted(ctx, ids, fy, today)
	if err != nil {
		return nil, err
	}
	type set struct {
		Country, Priority, Type string
		Value                   int
		Agreed                  bool
	}
	rows, err := s.db.Query(ctx, `SELECT country_id::text, priority, school_type, value, true FROM edtech.target WHERE status = 'agreed' AND fy = $1 AND country_id::text = ANY($2)
 UNION ALL SELECT c.id::text, m.code, k.type, k.value::int, false FROM hr_priority_milestone m JOIN hr_strategic_priority p ON p.id = m.priority_id AND p.fy = $1
   JOIN country_registry.country c ON c.id::text = ANY($2) AND m.country_applicability ?| ARRAY[c.name, c.code, c.id::text]
   CROSS JOIN LATERAL (VALUES ('', m.target_value), ('core', m.core_target), ('client', m.client_target)) AS k (type, value) WHERE k.value IS NOT NULL AND NOT m.needs_confirmation ORDER BY 5`, fy, ids)
	if err != nil {
		return nil, fmt.Errorf("regional: reading the EdTech targets: %w", err)
	}
	sets, err := pgx.CollectRows(rows, pgx.RowToStructByPos[set])
	if err != nil {
		return nil, fmt.Errorf("regional: reading the EdTech targets: %w", err)
	}
	rows, err = s.db.Query(ctx, `SELECT d.country_id::text, l.priority, l.quarter::text, sum(l.target)::int, true FROM edtech.document d JOIN edtech.plan_line l ON l.document_id = d.id AND l.removed_at IS NULL AND l.target > 0 AND l.work <> 'other'
 WHERE d.kind = 'plan' AND d.status = 'approved' AND d.fy = $1 AND d.country_id::text = ANY($2) GROUP BY 1, 2, 3`, fy, ids)
	if err != nil {
		return nil, fmt.Errorf("regional: reading the EdTech plans: %w", err)
	}
	planned, err := pgx.CollectRows(rows, pgx.RowToStructByPos[set])
	if err != nil {
		return nil, fmt.Errorf("regional: reading the EdTech plans: %w", err)
	}
	out := []EdTechTarget{}
	for _, c := range ids {
		for _, p := range EdTechPriorities {
			t := EdTechTarget{Priority: p, Country: c}
			for _, x := range sets {
				if x.Country != c || x.Priority != p.Code && !slices.Contains(p.codes, x.Priority) {
					continue
				}
				v := x.Value
				switch x.Type {
				case "core":
					t.Core = &v
				case "client":
					t.Client = &v
				default:
					t.Whole = &v
				}
				t.AgreedHere = t.AgreedHere || x.Agreed
			}
			t.Value = t.Whole
			if t.Core != nil || t.Client != nil {
				sum := value(t.Core) + value(t.Client)
				t.Value = &sum
			}
			for _, d := range done {
				if d.Priority != p.Code || d.Country != c {
					continue
				}
				t.Done++
				switch d.Type {
				case "core":
					t.CoreDone++
				case "client":
					t.ClientDone++
				}
			}
			if t.Value != nil {
				quarters := [4]int{}
				for _, x := range planned {
					if n, err := strconv.Atoi(x.Type); err == nil && x.Country == c && x.Priority == p.Code && n >= 1 && n <= 4 {
						quarters[n-1] += x.Value
						t.FromPlan = true
					}
				}
				t.ToDate = float64(*t.Value) * gone(fy, 0, today)
				if t.FromPlan {
					t.ToDate = 0
					for q, n := range quarters {
						t.ToDate += float64(n) * gone(fy, q+1, today)
					}
				}
			}
			out = append(out, t)
		}
	}
	for _, x := range apart {
		if x.EdTech == nil {
			continue
		}
		for _, n := range x.EdTech.Numbers {
			if p, ok := EdTechPriorityOf(n.Code); ok {
				v := int(n.Target)
				out = append(out, EdTechTarget{Priority: p, Country: x.Country.ID, Value: &v, Done: int(n.Done), ToDate: float64(n.Due) / 10, Sent: true})
			}
		}
	}
	return out, nil
}

// Apart is a country whose schools are in its own copy, and what it sent
// about their technology in a year, or in words why there is nothing.
type Apart struct {
	Country orgstructure.Country
	Abroad
}

// apart parts the countries whose records are here from those kept in their
// own copies. What one of those did not send is never counted as zero.
func (s *Service) apart(ctx context.Context, countries []orgstructure.Country, fy string) (here []orgstructure.Country, there []Apart, err error) {
	for _, c := range countries {
		if s.elsewhere(c) {
			there = append(there, Apart{Country: c, Abroad: Abroad{Standing: "No figures received"}})
		} else {
			here = append(here, c)
		}
	}
	if len(there) == 0 || s.TechnologyAbroad == nil {
		return here, there, nil
	}
	sent, err := s.TechnologyAbroad(ctx)
	if err != nil {
		return nil, nil, err
	}
	for i, x := range there {
		a, ok := sent[x.Country.Code]
		if !ok {
			continue
		}
		if a.EdTech != nil && a.EdTech.FY != fy {
			a.EdTech, a.Standing = nil, "No figures received for FY"+fy
		}
		there[i].Abroad = a
	}
	return here, there, nil
}

// Missing says which countries sent nothing, for the foot of a total; empty
// when all did.
func (s *Service) Missing(ctx context.Context, countries []orgstructure.Country, fy string) (string, error) {
	_, there, err := s.apart(ctx, countries, fy)
	out := []string{}
	for _, x := range there {
		if x.EdTech == nil {
			out = append(out, x.Country.Name+" ("+strings.ToLower(x.Standing[:1])+x.Standing[1:]+")")
		}
	}
	if len(out) == 0 {
		return "", err
	}
	return "Not in these totals: " + strings.Join(out, ", ") + ".", err
}

// Kept is whether a country's records are in this copy.
func (s *Service) Kept(c orgstructure.Country) bool { return !s.elsewhere(c) }

func value(n *int) int {
	if n == nil {
		return 0
	}
	return *n
}

// gone is the share of a fiscal year (quarter 0) or of one of its quarters
// that has passed on a day.
func gone(fy string, quarter int, today time.Time) float64 {
	first, last := yearDays(fy)
	if quarter > 0 {
		first, last = QuarterDays(fy, quarter)
	}
	whole := last.Sub(first).Hours()/24 + 1
	return math.Max(0, math.Min(1, (today.Sub(first).Hours()/24+1)/whole))
}

// YearDays are a fiscal year's first and last day.
func YearDays(fy string) (time.Time, time.Time) { return yearDays(fy) }

// QuarterDays are a quarter's first and last day.
func QuarterDays(fy string, quarter int) (time.Time, time.Time) {
	first, _ := yearDays(fy)
	first = first.AddDate(0, 3*(quarter-1), 0)
	return first, first.AddDate(0, 3, -1)
}

// warm reads the two large sets side by side: the callers then find them
// kept. A failure is left for whoever asks next.
func (s *Service) warm(ctx context.Context, ids []string, fy string, today time.Time) {
	var both sync.WaitGroup
	both.Go(func() { _, _ = s.Journeys(ctx, ids, today) })
	both.Go(func() { _, _ = s.Accepted(ctx, ids, fy, today) })
	both.Go(func() { _, _ = s.environment(ctx, ids) })
	both.Wait()
}

// environment is the mean change of the Learning Environment score over the
// schools with EdTech support that can be compared (Movement).
func (s *Service) environment(ctx context.Context, ids []string) (change, error) {
	moved, err := s.Movements(ctx, ids)
	x, sum := change{}, 0.0
	for _, m := range moved {
		if m.Began != nil && m.Environment != nil {
			x.Schools++
			sum += *m.Environment
		}
	}
	if x.Schools > 0 {
		mean := sum / float64(x.Schools)
		x.Change = &mean
	}
	return x, err
}

type change struct {
	Change  *float64
	Schools int
}

// EdTechMeasures are the six figures the EdTech pages open with.
type EdTechMeasures struct {
	Progress                     *float64
	Counted, Priorities          int
	CoreUsing, Core              int
	Working, UnitsChecked, Units int
	Applying, Observed           int
	// Financed is what confirmed purchases of the year were paid with, by
	// currency and way. Lent is the money of the EdTech loans paid out in the
	// year and LentEver in every year, by currency; a purchase's own record of
	// one of those loans is left out of Financed, so no money counts twice.
	Financed                                      map[string]map[string]int64
	Lent, LentEver                                map[string]int64
	Loans, LoansEver                              int
	SSA                                           *float64
	SSASchools                                    int
	Steps                                         [6]int
	CheckDue, NeverAssessed, Unsafe, Faults, Open int
}

// least is how many checked devices, observed teachers or schools a share
// needs before it is shown.
const least = 5

// EdTech works them out for some countries.
func (s *Service) EdTech(ctx context.Context, countries []orgstructure.Country, fy string, today time.Time) (EdTechMeasures, error) {
	m := EdTechMeasures{Financed: map[string]map[string]int64{}, Lent: map[string]int64{}, LentEver: map[string]int64{}}
	if len(countries) == 0 {
		return m, nil
	}
	here, there, err := s.apart(ctx, countries, fy)
	if err != nil {
		return m, err
	}
	ids := orgstructure.IDs(here)
	s.warm(ctx, ids, fy, today)
	schools, err := s.Journeys(ctx, ids, today)
	if err != nil {
		return m, err
	}
	for _, j := range schools {
		step := j.Step()
		m.Open++
		m.Steps[step]++
		m.Units, m.UnitsChecked, m.Working = m.Units+j.Units, m.UnitsChecked+j.UnitsChecked, m.Working+j.Working
		m.Observed, m.Applying, m.Faults = m.Observed+j.Observed, m.Applying+j.Applying, m.Faults+j.Faults
		if j.Type == "core" {
			m.Core++
			if j.Using {
				m.CoreUsing++
			}
			if j.AssessedOn == nil {
				m.NeverAssessed++
			}
		}
		if j.Units > 0 && j.UnitsChecked < j.Units {
			m.CheckDue++
		}
		if j.SafeUse != nil && *j.SafeUse == 0 {
			m.Unsafe++
		}
	}
	targets, err := s.EdTechTargets(ctx, countries, fy, today)
	if err != nil {
		return m, err
	}
	sum := 0.0
	for _, t := range targets {
		if t.Value != nil {
			m.Priorities++
		}
		if p := t.Progress(); p != nil {
			sum += *p
			m.Counted++
		}
	}
	if m.Counted > 0 {
		v := sum / float64(m.Counted)
		m.Progress = &v
	}
	first, last := yearDays(fy)
	rows, err := s.db.Query(ctx, `SELECT p.currency, k.way, sum(k.amount)::bigint FROM edtech.purchase p JOIN edtech.payment_part k ON k.purchase_id = p.id JOIN impact_edtech_deployment d ON d.id = p.deployment_id AND d.deleted_at IS NULL AND d.verification_status = 'confirmed' WHERE p.delivered_on BETWEEN $1 AND $2
 AND p.country_id::text = ANY($3) AND k.amount > 0 AND NOT (k.way = 'loan' AND EXISTS (SELECT 1 FROM bt_mfi_loan l WHERE l.id = p.loan_id AND l.deleted_at IS NULL)) GROUP BY 1, 2`, first, last, ids)
	if err != nil {
		return m, fmt.Errorf("regional: reading the technology paid for: %w", err)
	}
	var currency, way string
	var amount int64
	if _, err := pgx.ForEachRow(rows, []any{&currency, &way, &amount}, func() error {
		if m.Financed[currency] == nil {
			m.Financed[currency] = map[string]int64{}
		}
		m.Financed[currency][way] = amount
		return nil
	}); err != nil {
		return m, fmt.Errorf("regional: reading the technology paid for: %w", err)
	}
	if rows, err = s.db.Query(ctx, `WITH `+placed+` SELECT l.currency, sum(round(COALESCE(l.disbursed_amount, l.approved_amount, 0)))::bigint, COALESCE(sum(round(COALESCE(l.disbursed_amount, l.approved_amount, 0))) FILTER (WHERE l.disbursement_date BETWEEN $2 AND $3), 0)::bigint,
  count(*), count(*) FILTER (WHERE l.disbursement_date BETWEEN $2 AND $3)
 FROM bt_mfi_loan l JOIN bt_loan_purpose u ON u.id = l.purpose_id AND u.is_edtech JOIN placed p ON p.id = l.school_id WHERE l.deleted_at IS NULL AND l.disbursement_date IS NOT NULL AND l.status IN ('disbursed', 'active', 'repaid', 'defaulted') GROUP BY 1`, ids, first, last); err != nil {
		return m, fmt.Errorf("regional: reading the EdTech loans: %w", err)
	}
	var ever, year int64
	var loans, fresh int
	if _, err := pgx.ForEachRow(rows, []any{&currency, &ever, &year, &loans, &fresh}, func() error {
		m.LentEver[currency], m.LoansEver, m.Loans = ever, m.LoansEver+loans, m.Loans+fresh
		if fresh > 0 {
			m.Lent[currency] = year
		}
		return nil
	}); err != nil {
		return m, fmt.Errorf("regional: reading the EdTech loans: %w", err)
	}
	got, err := s.environment(ctx, ids)
	if err != nil {
		return m, fmt.Errorf("regional: reading the Learning Environment scores: %w", err)
	}
	m.SSA, m.SSASchools = got.Change, got.Schools
	for _, x := range there {
		if x.EdTech != nil {
			m.join(x.EdTech, x.Currency)
		}
	}
	return m, nil
}

// join adds what another country's copy sent. Progress already has its
// priorities.
func (m *EdTechMeasures) join(x *frontdoor.EdTech, currency string) {
	m.Open, m.Core, m.CoreUsing, m.NeverAssessed = m.Open+int(x.Open), m.Core+int(x.Core), m.CoreUsing+int(x.CoreUsing), m.NeverAssessed+int(x.CoreNever)
	m.Units, m.UnitsChecked, m.Working = m.Units+int(x.Units), m.UnitsChecked+int(x.UnitsChecked), m.Working+int(x.UnitsWorking)
	m.Observed, m.Applying = m.Observed+int(x.Observed), m.Applying+int(x.Applying)
	m.CheckDue, m.Faults, m.Unsafe = m.CheckDue+int(x.CheckDue), m.Faults+int(x.Faults), m.Unsafe+int(x.Unsafe)
	m.Loans, m.LoansEver = m.Loans+int(x.Loans), m.LoansEver+int(x.LoansEver)
	if x.Lent > 0 {
		m.Lent[currency] += x.Lent
	}
	if x.LentEver > 0 {
		m.LentEver[currency] += x.LentEver
	}
	for way, n := range x.Other {
		if m.Financed[currency] == nil {
			m.Financed[currency] = map[string]int64{}
		}
		m.Financed[currency][way] += n
	}
	if x.Compared > 0 {
		sum := float64(x.Change) / 100
		if m.SSA != nil {
			sum += *m.SSA * float64(m.SSASchools)
		}
		m.SSASchools += int(x.Compared)
		mean := sum / float64(m.SSASchools)
		m.SSA = &mean
	}
}

// ways are how a school pays, as the pages say them.
var ways = []struct{ key, label string }{{"loan", "other loans"}, {"instalments", "instalments"}, {"own", "own money"}, {"grant", "grants and projects"}}

// Metrics are the six figures as a strip, each opening the page behind it.
func (m EdTechMeasures) Metrics(at func(path string, more ...string) string) []*Metric {
	enough := func(n, total int, what string) (string, string) {
		if total < least {
			return "Too few", plural(total, what, what+"s") + " so far"
		}
		return percent(share(n, total)), of(n, total) + " " + what + "s"
	}
	const oversight, strategy, partners = "/edtech/oversight", "/edtech/strategy", "/edtech/partners"
	progress, from := "None yet", "No priority has a number due yet"
	if m.Progress != nil {
		progress, from = percent(m.Progress), "Mean of "+plural(m.Counted, "priority", "priorities")+" with a number due"
	}
	working, checked := enough(m.Working, m.UnitsChecked, "checked device")
	applying, seen := enough(m.Applying, m.Observed, "observed teacher")
	paid, by := m.Paid()
	ssa, why := "Too few to compare", plural(m.SSASchools, "school", "schools")+" assessed before EdTech support and "+strconv.Itoa(SupportMonths)+" months after. "+strconv.Itoa(LeastCompared)+" are needed"
	if m.SSA != nil && m.SSASchools >= LeastCompared {
		ssa = strconv.FormatFloat(*m.SSA, 'f', 1, 64)
		if *m.SSA > 0 {
			ssa = "+" + ssa
		}
		why = plural(m.SSASchools, "school", "schools") + " assessed before EdTech support and " + strconv.Itoa(SupportMonths) + " months after, 0 to 10. Shown beside, not credited"
	}
	return []*Metric{
		metric("Progress on priorities", progress, from, at(strategy, "tab", "priorities")),
		metric("Core schools using technology", percent(share(m.CoreUsing, m.Core)), of(m.CoreUsing, m.Core)+" core schools", at(oversight, "tab", "core")),
		metric("Devices working", working, checked, at(oversight, "tab", "schools")),
		metric("Teachers applying it", applying, seen, at(oversight, "tab", "training")),
		metric("Technology paid for", paid, by, at(partners, "tab", "financing")),
		metric("Learning Environment change", ssa, why, at(oversight, "tab", "countries")),
	}
}

// Paid is the technology paid for in the year, in words: the total of each
// currency, and what it came from. Loans stand beside the schools' own
// purchases, and a year without either says what earlier years had.
func (m EdTechMeasures) Paid() (total, from string) {
	currencies := sortedKeys(m.Lent)
	for _, c := range sortedKeys(m.Financed) {
		if !slices.Contains(currencies, c) {
			currencies = append(currencies, c)
		}
	}
	totals, parts := []string{}, []string{}
	for _, c := range currencies {
		sum := m.Lent[c]
		if len(currencies) == 1 && sum > 0 {
			parts = append(parts, plural(m.Loans, "EdTech loan", "EdTech loans")+" "+big(sum))
		}
		for _, w := range ways {
			if n := m.Financed[c][w.key]; n > 0 {
				sum += n
				if len(currencies) == 1 {
					parts = append(parts, w.label+" "+big(n))
				}
			}
		}
		totals = append(totals, money(c, sum))
	}
	switch {
	case len(totals) > 1:
		return strings.Join(totals, ", "), "Each currency by itself"
	case len(totals) == 1:
		return totals[0], strings.Join(parts, ", ")
	case m.LoansEver > 0:
		earlier := []string{}
		for _, c := range sortedKeys(m.LentEver) {
			earlier = append(earlier, money(c, m.LentEver[c]))
		}
		return "None this year", plural(m.LoansEver, "EdTech loan", "EdTech loans") + " in earlier years, " + strings.Join(earlier, ", ")
	}
	return none, "No EdTech loan or confirmed purchase this year"
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
