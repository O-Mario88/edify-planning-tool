package rolehome

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/calendarpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/debriefs"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrregister"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrtoday"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

const (
	// localDay reads a moment as a day where the work is.

	// A pulse result stays hidden under this many answers, so that no one's
	// own can be worked out from a small group.
	pulseFloor    = 5
	pulseSurveys  = 40
	moraleWarning = 3.5
	moraleConcern = 3.0
	// Turnover over the year so far, in percent, at which it is flagged.
	turnoverWarning = 10.0
	turnoverConcern = 20.0
	deadlineDays    = 30
	reviewDays      = 60
	deadlinesShown  = 8
	ratedCountries  = 5
)

var localDay = " AT TIME ZONE '" + homecountry.ZoneName + "')::date"

type named struct {
	key, label string
	codes      []string
}

var (
	doneReviews  = []string{"closed", "employee_acknowledged", "signed_and_archived"}
	reviewStages = []named{
		{"priorities", "Setting priorities", []string{"not_started", "priorities_draft", "priorities_manager_review"}},
		{"reflection", "Agreed, in reflection", []string{"priorities_agreed", "employee_reflection"}},
		{"assessment", "With managers", []string{"manager_assessment", "manager_review_complete", "functional_manager_complete"}},
		{"calibration", "Calibration", []string{"calibration", "hr_quality_review", "ready_for_slt_calibration", "slt_calibrated"}},
		{"acknowledgement", "Awaiting acknowledgement", []string{"awaiting_acknowledgement", "final_rating_confirmed"}},
		{"complete", "Complete", doneReviews},
	}
	ratings = []named{{"exceeds", "Exceeds", []string{"far_exceeds", "exceeds"}}, {"met", "Met", []string{"met"}},
		{"below", "Below", []string{"met_some", "did_not_meet"}}}
	hiringStages = []named{{"", "Applied", []string{"applied"}}, {"", "Screening", []string{"screening"}},
		{"", "Interview and assessment", []string{"interview", "assessment"}}, {"", "Reference check", []string{"reference_check"}},
		{"", "Offer", []string{"offer", "accepted"}}}
	reviewTypes = map[string]string{"annual_priorities": "Annual priorities", "mid_year": "Mid-year review", "year_end": "Year-end review",
		"quarterly": "Quarterly review", "probation": "Probation review"}
	recovering     = []string{"active", "progress_review", "extended"}
	closedCases    = []string{"resolved", "closed"}
	grievances     = []string{"grievance", "dispute", "conflict"}
	serious        = []string{"high", "critical"}
	voluntaryExits = []string{"resignation", "retirement"}
	// The statuses a development request passes through once a course is
	// under way, done, or no longer going ahead.
	courseUnderWay   = []string{"enrollment_confirmed", "in_progress", "ended", "marked_complete"}
	courseDone       = []string{"certificate_uploaded", "bamboohr_confirmed", "accountability_submitted", "accountability_cleared", "awaiting_hr_signoff", "completed_closed"}
	courseInactive   = []string{"returned_by_supervisor", "returned_by_hr", "rejected", "cancelled", "deferred", "withdrawn"}
	pulseStatements  = [][2]string{{"purpose", "I understand how my work serves Edify's mission."}, {"support", "I get the support I need from my supervisor."}, {"workload", "My workload is manageable."}, {"recognition", "My contribution is recognised."}, {"growth", "I have opportunities to learn and grow."}}
	leaveTypes       = map[string]string{"personal_time_off": "Personal time off", "annual_leave": "Annual leave", "sick_leave": "Sick leave", "maternity_leave": "Maternity leave", "paternity_leave": "Paternity leave", "bereavement_leave": "Bereavement"}
	peopleRoleLabels = map[string]string{"CCEO": "CCEOs", "Program Lead": "Program Leads", "RegionalProgramLead": "Regional Programme Leads",
		"AssociateCountryDirector": "Associate Country Directors", "RegionalEducationTechnologyLead": "Regional EdTech Leads",
		"OnlineTrainingCoordinator": "Teacher Online Learning Managers", "CountryDirector": "Country Directors", "RegionalVicePresident": "RVPs",
		"ImpactAssessment": "Impact Assessment", "Accountant": "Accountants", "HumanResources": "HR", "ProjectCoordinator": "Project Coordinators",
		"BusinessTransformationOfficer": "Business Transformation Officers", "PartnerFieldOfficer": "Partner Officers", "PartnerAdmin": "Partner Admins", "Admin": "Admins"}
)

// person is one member of staff the reader may see.
type person struct {
	id, user, name, country, state, department, role string
	active                                           bool
	created                                          time.Time
	lastDay, started                                 *time.Time
	exitReason, exitStatus                           string
	leaving                                          bool
}

func (p person) employed() bool { return p.state != "exited" && p.active }

// tally counts by a name, in the order names were first met.
type tally struct {
	names []string
	n     map[string]int
}

func (t *tally) add(name string, n int) {
	if t.n == nil {
		t.n = map[string]int{}
	}
	if _, seen := t.n[name]; !seen {
		t.names = append(t.names, name)
	}
	t.n[name] += n
}

func (t *tally) total() int {
	sum := 0
	for _, n := range t.n {
		sum += n
	}
	return sum
}

// most is the names by how many, the commonest first.
func (t *tally) most() []string {
	names := slices.Clone(t.names)
	slices.SortStableFunc(names, func(a, b string) int { return t.n[b] - t.n[a] })
	return names
}

func (t *tally) of(codes []string) int {
	sum := 0
	for _, c := range codes {
		sum += t.n[c]
	}
	return sum
}

type countryRow struct {
	country                                           string
	headcount, population, joined, left, voluntary    int
	leavingSoon, openRoles, awaitingApproval          int
	grievances, disciplinary, safety, recognised, ill int
}

func (r countryRow) turnover() *float64 { return turnoverOf(r.left, r.population) }

type month struct {
	label                   string
	headcount, joined, left int
}

type pulse struct {
	score      *float64
	answers    int
	survey     string
	statements []statement
}

type statement struct {
	words string
	score float64
}

func (p *pulse) lowest() *statement {
	if p == nil || len(p.statements) == 0 {
		return nil
	}
	low := slices.MinFunc(p.statements, func(a, b statement) int { return cmp.Compare(a.score, b.score) })
	return &low
}

type deadline struct {
	name, country, kind, url string
	day                      time.Time
}

// people is the HR dashboard's figures for the staff in reach.
type people struct {
	db                                 schooldirectory.Querier
	p                                  auth.Principal
	fy, country, department            string
	now, today, from, until, toDate    time.Time
	label                              string
	none                               bool
	countryOptions, departmentOptions  []string
	names                              map[string]string // a country as a record spells it, to its name
	staff                              []person
	ids                                []string
	rows                               []*countryRow
	at                                 map[string]*countryRow
	total                              countryRow
	months                             []month
	roles, departments                 tally
	vacancies                          tally
	replacements                       int
	stages                             tally
	hired                              int
	daysToHire                         *int
	reviews                            tally
	reviewsOverdue                     int
	rated                              map[string]*tally
	recovery, formal, ending, pastEnd  int
	development                        tally
	developing                         int
	cases, caseTypes                   tally
	seriousCases, casesClosed          int
	oldestCase                         *int
	safetyOpen, safetySerious          int
	safetyReported, nearMisses, lost   int
	overall                            *pulse
	morale                             map[string]*pulse
	openSurveys, openAnswers           int
	recognitions, recognised           int
	leave                              tally // days, by type
	leavePending, outToday, clashes    int
	holiday                            *calendarpage.Holiday
	pay, payReview, payDue, payOverdue int
	covered                            int
	standing                           []hrregister.Standing
	policies                           tally
	policyReviews                      int
	answers                            tally
	deadlines                          []deadline
	queues                             []hrtoday.Queue
	signals                            debriefs.Signals
	signalsKnown                       bool
}

func turnoverOf(left, population int) *float64 {
	if population == 0 {
		return nil
	}
	rate := schooldirectory.PyRound1(float64(left) * 100 / float64(population))
	return &rate
}

// read works out every figure for the filters asked for. A filter narrows
// what the reader may see and never widens it.
func (h HumanResources) read(ctx context.Context, p auth.Principal, fy, country, department string) (*people, error) {
	now := h.Now()
	d := &people{db: h.DB, p: p, fy: fy, now: now, today: dayOf(now), at: map[string]*countryRow{}, rated: map[string]*tally{}, morale: map[string]*pulse{}}
	var year int
	if _, err := fmt.Sscan(fy, &year); err != nil {
		return nil, fmt.Errorf("rolehome: reading the fiscal year %q: %w", fy, err)
	}
	d.from, d.until = time.Date(year-1, time.October, 1, 0, 0, 0, 0, time.UTC), time.Date(year, time.October, 1, 0, 0, 0, 0, time.UTC)
	if d.toDate = d.today.AddDate(0, 0, 1); d.toDate.After(d.until) {
		d.toDate = d.until
	}
	if err := d.scope(ctx, country, department); err != nil {
		return nil, err
	}
	d.countStaff()
	for _, part := range []func(context.Context) error{d.readHiring, d.readReviews, d.readRecovery, d.readDevelopment, d.readCases, d.readSafety,
		d.readMorale, d.readRecognition, d.readLeave, d.readPay, d.readCompliance, d.readPolicies, d.readDeadlines} {
		if err := part(ctx); err != nil {
			return nil, err
		}
	}
	var err error
	if d.queues, err = h.Today.Queues(ctx, p); err != nil {
		return nil, err
	}
	d.signals, d.signalsKnown, err = debriefs.SignalsOf(ctx, h.DB, p, now)
	return d, err
}

func each(ctx context.Context, db schooldirectory.Querier, what, sql string, args []any, into []any, do func() error) error {
	rows, err := db.Query(ctx, sql, args...)
	if err == nil {
		_, err = pgx.ForEachRow(rows, into, do)
	}
	if err != nil {
		return fmt.Errorf("rolehome: reading %s: %w", what, err)
	}
	return nil
}

func (d *people) named(country string) string {
	if name, ok := d.names[country]; ok {
		return name
	}
	return country
}

// takes says whether a record that carries its own country and department
// is in the filters.
func (d *people) takes(country, department string) bool {
	return (d.country == "" || country == d.country) && (d.department == "" || department == d.department)
}

// row is a country's own line, which a country with nobody on record still
// has when the reader oversees it.
func (d *people) row(country string) *countryRow {
	r, ok := d.at[country]
	if !ok {
		r = &countryRow{country: country}
		if country != "" {
			d.at[country], d.rows = r, append(d.rows, r)
		}
	}
	return r
}

func (d *people) scope(ctx context.Context, country, department string) error {
	d.names = map[string]string{}
	var alias, name string
	if err := each(ctx, d.db, "the countries' names", `SELECT a.alias, c.name FROM country_registry.country_alias a JOIN country_registry.country c ON c.id = a.country_id`,
		nil, []any{&alias, &name}, func() error { d.names[alias] = name; return nil }); err != nil {
		return err
	}
	where, args, everywhere, err := hrregister.PeopleReachProfiles(ctx, d.db, d.p, nil)
	if err != nil {
		return err
	}
	if d.label, d.none, err = hrregister.PeopleReachLabel(ctx, d.db, d.p); err != nil {
		return err
	}
	if d.countryOptions, _, err = hrregister.PeopleReachCountryOptions(ctx, d.db, d.p); err != nil {
		return err
	}
	var all []person
	var x person
	if err := each(ctx, d.db, "the staff", `SELECT sp.id, COALESCE(sp.user_id, ''), COALESCE(NULLIF(u.name, ''), u.email), COALESCE(sp.country, ''), COALESCE(sp.onboarding_state, ''),
  COALESCE(sp.department, ''), COALESCE(NULLIF(u.active_role, ''), 'Unassigned'), u.is_active, (sp.created_at`+localDay+`, o.last_working_day, COALESCE(o.exit_reason, ''),
  COALESCE(o.status, ''), o.id IS NOT NULL, COALESCE(b.start_date, (b.created_at`+localDay+`)
 FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id LEFT JOIN hr_offboarding o ON o.staff_id = sp.id LEFT JOIN hr_onboarding_plan b ON b.staff_id = sp.id
 WHERE sp.deleted_at IS NULL AND u.deleted_at IS NULL AND `+where+` ORDER BY u.name, sp.id`, args,
		[]any{&x.id, &x.user, &x.name, &x.country, &x.state, &x.department, &x.role, &x.active, &x.created, &x.lastDay, &x.exitReason, &x.exitStatus, &x.leaving, &x.started},
		func() error {
			x.country = d.named(strings.TrimSpace(x.country))
			all = append(all, x)
			return nil
		}); err != nil {
		return err
	}
	for i, c := range d.countryOptions {
		d.countryOptions[i] = d.named(c)
	}
	for _, x := range all {
		if x.country != "" {
			d.countryOptions = append(d.countryOptions, x.country)
		}
		if x.department != "" {
			d.departmentOptions = append(d.departmentOptions, x.department)
		}
	}
	slices.Sort(d.countryOptions)
	slices.Sort(d.departmentOptions)
	d.countryOptions, d.departmentOptions = slices.Compact(d.countryOptions), slices.Compact(d.departmentOptions)
	// A country goes by several names on record, so its names are not counted.
	if n := len(d.countryOptions); !everywhere && !d.none && n > 0 {
		if d.label = strconv.Itoa(n) + " countries"; n == 1 {
			d.label = d.countryOptions[0]
		}
	}
	if slices.Contains(d.countryOptions, country) {
		d.country = country
	}
	if slices.Contains(d.departmentOptions, department) {
		d.department = department
	}
	for _, c := range d.countryOptions {
		if d.country == "" || c == d.country {
			d.row(c)
		}
	}
	d.ids = []string{}
	for _, x := range all {
		if d.takes(x.country, x.department) {
			d.staff, d.ids = append(d.staff, x), append(d.ids, x.id)
		}
	}
	return nil
}

func (d *people) thisYear(day *time.Time) bool {
	return day != nil && !day.Before(d.from) && day.Before(d.toDate)
}

func (d *people) countStaff() {
	for _, x := range d.staff {
		r := d.row(x.country)
		bump := func(where func(*countryRow) *int) { *where(r)++; *where(&d.total)++ }
		if x.employed() {
			bump(func(r *countryRow) *int { return &r.headcount })
			d.roles.add(x.role, 1)
			d.departments.add(orElse(x.department, "No department recorded"), 1)
		}
		// Employed at some point this year. Someone who left with no last day
		// on file cannot be placed in time, and is left out.
		gone := x.lastDay != nil && x.lastDay.Before(d.from) || x.state == "exited" && x.lastDay == nil
		if x.created.Before(d.toDate) && !gone {
			bump(func(r *countryRow) *int { return &r.population })
		}
		if d.thisYear(x.started) {
			bump(func(r *countryRow) *int { return &r.joined })
		}
		if d.thisYear(x.lastDay) {
			bump(func(r *countryRow) *int { return &r.left })
			if slices.Contains(voluntaryExits, x.exitReason) {
				bump(func(r *countryRow) *int { return &r.voluntary })
			}
		}
		if x.leaving && x.exitStatus != "Closed" && x.lastDay != nil && !x.lastDay.Before(d.today) {
			bump(func(r *countryRow) *int { return &r.leavingSoon })
		}
	}
	for start := d.from; start.Before(d.toDate); start = start.AddDate(0, 1, 0) {
		// The month under way is counted as it stands today.
		end := start.AddDate(0, 1, 0)
		if end.After(d.toDate) {
			end = d.toDate
		}
		m := month{label: start.Format("Jan 2006")}
		in := func(day *time.Time) bool { return day != nil && !day.Before(start) && day.Before(end) }
		for _, x := range d.staff {
			if in(x.started) {
				m.joined++
			}
			if in(x.lastDay) {
				m.left++
			}
			if x.created.Before(end) && (x.lastDay == nil && x.state != "exited" || x.lastDay != nil && !x.lastDay.Before(end)) {
				m.headcount++
			}
		}
		d.months = append(d.months, m)
	}
}

// inReach is the condition that keeps the records of a country in reach.
func (d *people) inReach(ctx context.Context, column string, args ...any) (string, []any, error) {
	return hrregister.PeopleReachCountryRows(ctx, d.db, d.p, column, args)
}

func (d *people) readHiring(ctx context.Context) error {
	where, args, err := d.inReach(ctx, "v.country")
	if err != nil {
		return err
	}
	var country, department, status, kind string
	if err := each(ctx, d.db, "the vacancies", `SELECT v.country, COALESCE(v.department, ''), lower(COALESCE(v.status, '')), COALESCE(v.replacement_or_new_role, '')
 FROM hr_vacancy v WHERE `+where, args, []any{&country, &department, &status, &kind}, func() error {
		if country = d.named(country); !d.takes(country, department) {
			return nil
		}
		d.vacancies.add(status, 1)
		switch status {
		case "open":
			d.row(country).openRoles++
			if kind == "replacement" {
				d.replacements++
			}
		case "pending_approval":
			d.row(country).awaitingApproval++
		}
		return nil
	}); err != nil {
		return err
	}
	var stage string
	var hiredOn, asked, updated *time.Time
	waits := []int{}
	if err := each(ctx, d.db, "the candidates", `SELECT v.country, COALESCE(v.department, ''), a.stage, (a.provisioned_at`+localDay+`,
  (COALESCE(v.approved_at, v.created_at)`+localDay+`, (a.updated_at`+localDay+` FROM hr_application a JOIN hr_vacancy v ON v.id = a.vacancy_id WHERE `+where,
		args, []any{&country, &department, &stage, &hiredOn, &asked, &updated}, func() error {
			if !d.takes(d.named(country), department) {
				return nil
			}
			d.stages.add(stage, 1)
			when := hiredOn
			if when == nil {
				when = updated
			}
			if stage == "hired" && d.thisYear(when) {
				d.hired++
				if hiredOn != nil && asked != nil {
					waits = append(waits, int(hiredOn.Sub(*asked).Hours()/24))
				}
			}
			return nil
		}); err != nil {
		return err
	}
	if n := len(waits); n > 0 {
		slices.Sort(waits)
		middle := int(math.RoundToEven(float64(waits[(n-1)/2]+waits[n/2]) / 2))
		d.daysToHire = &middle
	}
	return nil
}

func (d *people) readReviews(ctx context.Context) error {
	var country, stage, rating string
	var overdue bool
	return each(ctx, d.db, "the performance reviews", `SELECT COALESCE(sp.country, ''), COALESCE(r.stage, ''), COALESCE(r.rating, ''), COALESCE(r.due_date < $5::date, false)
 FROM hr_performance_review r JOIN staff_profile sp ON sp.id = r.staff_id WHERE r.staff_id = ANY($1)
  AND (r.fy = $2 OR r.fy IS NULL AND r.due_date >= $3::date AND r.due_date < $4::date)`, []any{d.ids, d.fy, d.from, d.until, d.today},
		[]any{&country, &stage, &rating, &overdue}, func() error {
			d.reviews.add(stage, 1)
			if overdue && !slices.Contains(doneReviews, stage) {
				d.reviewsOverdue++
			}
			for _, b := range ratings {
				if slices.Contains(b.codes, rating) {
					for _, who := range []string{"", d.named(country)} {
						if d.rated[who] == nil {
							d.rated[who] = &tally{}
						}
						d.rated[who].add(b.key, 1)
					}
				}
			}
			return nil
		})
}

func (d *people) readRecovery(ctx context.Context) error {
	var kind string
	var end *time.Time
	soon := d.today.AddDate(0, 0, deadlineDays)
	return each(ctx, d.db, "the recovery plans", `SELECT COALESCE(plan_type, ''), end_date FROM hr_pip_plan WHERE staff_id = ANY($1) AND status = ANY($2)`,
		[]any{d.ids, recovering}, []any{&kind, &end}, func() error {
			d.recovery++
			if kind == "formal" {
				d.formal++
			}
			if end != nil && end.Before(d.today) {
				d.pastEnd++
			} else if end != nil && !end.After(soon) {
				d.ending++
			}
			return nil
		})
}

func (d *people) readDevelopment(ctx context.Context) error {
	var staff, status string
	active := map[string]bool{}
	err := each(ctx, d.db, "the development requests", `SELECT staff_id, status FROM pd_request WHERE fy = $1 AND staff_id = ANY($2) AND status <> 'draft'`,
		[]any{d.fy, d.ids}, []any{&staff, &status}, func() error {
			d.development.add(status, 1)
			if !slices.Contains(courseInactive, status) {
				active[staff] = true
			}
			return nil
		})
	d.developing = len(active)
	return err
}

// readCases counts every case in the reader's countries, confidential ones
// among them, as the Employee Relations register does: a count names nobody.
func (d *people) readCases(ctx context.Context) error {
	where, args, err := d.inReach(ctx, "c.country")
	if err != nil {
		return err
	}
	var country, department, kind, severity, status string
	var opened time.Time
	var closed *time.Time
	return each(ctx, d.db, "the employee relations cases", `SELECT COALESCE(c.country, ''), COALESCE(sp.department, ''), COALESCE(c.case_type, ''), COALESCE(c.severity, ''), c.status,
  (COALESCE(c.opened_at, c.created_at)`+localDay+`, (c.closed_at`+localDay+` FROM hr_relations_case c LEFT JOIN staff_profile sp ON sp.id = c.subject_staff_id WHERE `+where,
		args, []any{&country, &department, &kind, &severity, &status, &opened, &closed}, func() error {
			if country = d.named(country); !d.takes(country, department) {
				return nil
			}
			if slices.Contains(closedCases, status) {
				if d.thisYear(closed) {
					d.casesClosed++
				}
				return nil
			}
			r := d.row(country)
			d.cases.add(status, 1)
			d.caseTypes.add(kind, 1)
			if kind == "disciplinary" {
				r.disciplinary++
			}
			if slices.Contains(grievances, kind) {
				r.grievances++
			}
			if slices.Contains(serious, severity) {
				d.seriousCases++
			}
			age := int(d.today.Sub(opened).Hours() / 24)
			if d.oldestCase == nil || age > *d.oldestCase {
				d.oldestCase = &age
			}
			return nil
		})
}

func (d *people) readSafety(ctx context.Context) error {
	where, args, err := d.inReach(ctx, "i.country")
	if err != nil {
		return err
	}
	var country, department, category, severity, status string
	var on *time.Time
	var lost int
	return each(ctx, d.db, "the safety incidents", `SELECT COALESCE(i.country, ''), COALESCE(sp.department, ''), COALESCE(i.category, ''), COALESCE(i.severity, ''), i.status, i.incident_date,
  COALESCE(i.days_lost, 0) FROM hr_safety_incident i LEFT JOIN staff_profile sp ON sp.id = i.affected_staff_id WHERE `+where,
		args, []any{&country, &department, &category, &severity, &status, &on, &lost}, func() error {
			if country = d.named(country); !d.takes(country, department) {
				return nil
			}
			if status != "closed" {
				d.safetyOpen++
				d.row(country).safety++
				if slices.Contains(serious, severity) {
					d.safetySerious++
				}
			}
			if d.thisYear(on) {
				d.safetyReported++
				d.lost += lost
				if category == "near_miss" {
					d.nearMisses++
				}
			}
			return nil
		})
}

// pulseOf is the mean of each statement's own mean, as the survey's results
// page works it out.
func pulseOf(survey string, answers []map[string]any) *pulse {
	out := &pulse{survey: survey, answers: len(answers)}
	sum := 0.0
	for _, s := range pulseStatements {
		var n int
		var of float64
		for _, a := range answers {
			if v, ok := a[s[0]].(float64); ok && v != 0 {
				n, of = n+1, of+v
			}
		}
		if n > 0 {
			mean := schooldirectory.PyRound1(of / float64(n))
			out.statements = append(out.statements, statement{s[1], mean})
			sum += mean
		}
	}
	if n := len(out.statements); n > 0 {
		score := schooldirectory.PyRound1(sum / float64(n))
		out.score = &score
	}
	return out
}

func (d *people) readMorale(ctx context.Context) error {
	type survey struct {
		id, title string
		open      bool
	}
	var surveys []survey
	var s survey
	var listed []byte
	var closes time.Time
	var status string
	if err := each(ctx, d.db, "the pulse surveys", `SELECT id, title, COALESCE(countries, '[]')::text::bytea, closes_on, status FROM hr_pulse_survey ORDER BY closes_on DESC, opens_on DESC, id LIMIT $1`,
		[]any{pulseSurveys}, []any{&s.id, &s.title, &listed, &closes, &status}, func() error {
			var asked []string
			if err := json.Unmarshal(listed, &asked); err != nil {
				return err
			}
			if slices.ContainsFunc(asked, func(c string) bool { return d.at[d.named(c)] != nil }) {
				s.open = status == "open" && !closes.Before(d.today)
				surveys = append(surveys, s)
			}
			return nil
		}); err != nil {
		return err
	}
	ids := make([]string, len(surveys))
	for i, s := range surveys {
		ids[i] = s.id
	}
	answers := map[[2]string][]map[string]any{}
	whole := map[string][]map[string]any{}
	var id, country string
	var scores []byte
	if err := each(ctx, d.db, "the pulse answers", `SELECT survey_id, COALESCE(country, ''), COALESCE(scores, '{}')::text::bytea FROM hr_pulse_response WHERE survey_id = ANY($1)`,
		[]any{ids}, []any{&id, &country, &scores}, func() error {
			if country = d.named(country); d.at[country] == nil {
				return nil
			}
			var a map[string]any
			if err := json.Unmarshal(scores, &a); err != nil {
				return err
			}
			key := [2]string{id, country}
			answers[key], whole[id] = append(answers[key], a), append(whole[id], a)
			return nil
		}); err != nil {
		return err
	}
	for _, s := range surveys {
		if s.open {
			d.openSurveys++
			d.openAnswers += len(whole[s.id])
		}
		if d.overall == nil && len(whole[s.id]) >= pulseFloor {
			d.overall = pulseOf(s.title, whole[s.id])
		}
		for _, r := range d.rows {
			if a := answers[[2]string{s.id, r.country}]; d.morale[r.country] == nil && len(a) >= pulseFloor {
				d.morale[r.country] = pulseOf(s.title, a)
			}
		}
	}
	return nil
}

func (d *people) readRecognition(ctx context.Context) error {
	where, args, err := d.inReach(ctx, "r.country", d.from, d.toDate)
	if err != nil {
		return err
	}
	who := map[string]bool{}
	var country, department, staff string
	err = each(ctx, d.db, "the recognitions", `SELECT COALESCE(r.country, ''), COALESCE(sp.department, ''), COALESCE(r.staff_id, '') FROM hr_staff_recognition r
 LEFT JOIN staff_profile sp ON sp.id = r.staff_id WHERE r.awarded_on >= $1::date AND r.awarded_on < $2::date AND `+where, args,
		[]any{&country, &department, &staff}, func() error {
			if country = d.named(country); d.takes(country, department) {
				d.recognitions++
				who[staff] = true
				d.row(country).recognised++
			}
			return nil
		})
	d.recognised = len(who)
	return err
}

func iso(day time.Time) string { return day.Format(time.DateOnly) }

func (d *people) readLeave(ctx context.Context) error {
	if err := d.db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status = 'pending'), count(*) FILTER (WHERE status = 'approved' AND start_date <= $2 AND end_date >= $2)
 FROM leave WHERE staff_id = ANY($1)`, d.ids, iso(d.today)).Scan(&d.leavePending, &d.outToday); err != nil {
		return fmt.Errorf("rolehome: counting the leave: %w", err)
	}
	// Leave in the next week over field work the person still has booked.
	if err := d.db.QueryRow(ctx, `SELECT count(*) FROM leave l JOIN staff_profile sp ON sp.id = l.staff_id
 WHERE l.staff_id = ANY($1) AND l.status = 'approved' AND l.start_date <= $3 AND l.end_date >= $2 AND EXISTS (SELECT 1 FROM activity a
  WHERE a.responsible_staff_id IN (sp.id, sp.user_id) AND a.deleted_at IS NULL AND `+workcount.Unfinished("a")+`
   AND to_char(a.scheduled_date AT TIME ZONE '`+homecountry.ZoneName+`', 'YYYY-MM-DD') BETWEEN l.start_date AND l.end_date)`,
		d.ids, iso(d.today), iso(d.today.AddDate(0, 0, 7))).Scan(&d.clashes); err != nil {
		return fmt.Errorf("rolehome: counting the leave over booked work: %w", err)
	}
	var kind, country string
	var days int
	if err := each(ctx, d.db, "the leave taken", `SELECT COALESCE(l.type, ''), COALESCE(sp.country, ''), COALESCE(sum(l.days), 0)::int FROM leave l JOIN staff_profile sp ON sp.id = l.staff_id
 WHERE l.staff_id = ANY($1) AND l.status = 'approved' AND l.start_date >= $2 AND l.start_date < $3 GROUP BY 1, 2 ORDER BY 1, 2`,
		[]any{d.ids, iso(d.from), iso(d.toDate)}, []any{&kind, &country, &days}, func() error {
			d.leave.add(kind, days)
			if kind == "sick_leave" {
				d.row(d.named(country)).ill += days
			}
			return nil
		}); err != nil {
		return err
	}
	next, err := calendarpage.Upcoming(ctx, d.db, d.today, 1)
	if len(next) > 0 {
		d.holiday = &next[0]
	}
	return err
}

func (d *people) readPay(ctx context.Context) error {
	employed := []string{}
	for _, x := range d.staff {
		if x.employed() {
			employed = append(employed, x.id)
		}
	}
	if err := d.db.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status = 'HR Review'), count(*) FILTER (WHERE next_review_date BETWEEN $2::date AND $3::date),
  count(*) FILTER (WHERE next_review_date < $2::date), count(*) FILTER (WHERE COALESCE(medical_cover, '') NOT IN ('', 'none'))
 FROM hr_compensation WHERE staff_id = ANY($1)`, employed, d.today, d.today.AddDate(0, 0, reviewDays)).
		Scan(&d.pay, &d.payReview, &d.payDue, &d.payOverdue, &d.covered); err != nil {
		return fmt.Errorf("rolehome: counting the pay records: %w", err)
	}
	return nil
}

func (d *people) readCompliance(ctx context.Context) error {
	list, err := hrregister.ComplianceStanding(ctx, d.db, d.p, d.ids)
	for _, s := range list {
		if s.Country != "All" {
			s.Country = d.named(s.Country)
		}
		if d.country == "" || s.Country == "All" || s.Country == d.country {
			d.standing = append(d.standing, s)
		}
	}
	return err
}

func (d *people) readPolicies(ctx context.Context) error {
	countries, everything, err := hrregister.PeopleReachCountries(ctx, d.db, d.p)
	if err != nil {
		return err
	}
	versions := []string{}
	var country, status string
	var version *string
	var review *time.Time
	soon := d.today.AddDate(0, 0, reviewDays)
	if err := each(ctx, d.db, "the policies", `SELECT COALESCE(a.country, ''), a.status, a.current_version_id, v.review_date FROM document_asset a LEFT JOIN document_version v ON v.id = a.current_version_id
 WHERE a.document_type IN ('policy', 'manual') AND a.status <> 'archived' AND ($1 OR COALESCE(a.country, '') = '' OR a.country = ANY($2))`,
		[]any{everything, countries}, []any{&country, &status, &version, &review}, func() error {
			if country != "" && d.country != "" && d.named(country) != d.country {
				return nil
			}
			d.policies.add(status, 1)
			if version != nil {
				versions = append(versions, *version)
			}
			if review != nil && !review.After(soon) {
				d.policyReviews++
			}
			return nil
		}); err != nil {
		return err
	}
	users := []string{}
	for _, x := range d.staff {
		if x.employed() && x.user != "" {
			users = append(users, x.user)
		}
	}
	var n int
	return each(ctx, d.db, "the policies' acknowledgements", `SELECT state, count(*)::int FROM document_acknowledgement WHERE version_id = ANY($1) AND user_id = ANY($2) GROUP BY state`,
		[]any{versions, users}, []any{&status, &n}, func() error { d.answers.add(status, n); return nil })
}

func (d *people) readDeadlines(ctx context.Context) error {
	var x deadline
	var kind string
	if err := each(ctx, d.db, "the people deadlines", `SELECT name, country, kind, day, url FROM (
 (SELECT r.staff_id, COALESCE(r.review_type, '') kind, r.due_date AS day, '/performance-reviews' url FROM hr_performance_review r
   WHERE r.staff_id = ANY($1) AND r.due_date <= $3::date AND r.stage <> ALL($4) AND COALESCE(r.status, '') NOT IN ('Completed', 'Closed'))
 UNION ALL (SELECT o.staff_id, 'Probation decision', o.probation_review_date, '/onboarding' FROM hr_onboarding_plan o
   WHERE o.staff_id = ANY($1) AND o.probation_review_date <= $3::date AND o.status <> 'closed')
 UNION ALL (SELECT p.staff_id, 'Recovery plan outcome', p.end_date, '/recovery-plans' FROM hr_pip_plan p WHERE p.staff_id = ANY($1) AND p.status = ANY($5) AND p.end_date <= $3::date)
 UNION ALL (SELECT c.staff_id, q.name || ' expires', c.expiry_date, '/compliance-register' FROM hr_employee_compliance_record c JOIN hr_compliance_requirement q ON q.id = c.requirement_id
   WHERE c.staff_id = ANY($1) AND c.expiry_date <= $3::date)
 UNION ALL (SELECT f.staff_id, 'Last working day', f.last_working_day, '/offboarding' FROM hr_offboarding f
   WHERE f.staff_id = ANY($1) AND f.last_working_day BETWEEN $2::date AND $3::date AND f.status <> 'Closed')) due
 JOIN (SELECT sp.id, COALESCE(NULLIF(u.name, ''), u.email) name, COALESCE(sp.country, '') country FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id) who ON who.id = due.staff_id
 ORDER BY day, name, kind LIMIT $6`, []any{d.ids, d.today, d.today.AddDate(0, 0, deadlineDays), doneReviews, recovering, deadlinesShown},
		[]any{&x.name, &x.country, &kind, &x.day, &x.url}, func() error {
			x.country, x.kind = d.named(x.country), orElse(reviewTypes[kind], kind)
			d.deadlines = append(d.deadlines, x)
			return nil
		}); err != nil {
		return err
	}
	return nil
}
