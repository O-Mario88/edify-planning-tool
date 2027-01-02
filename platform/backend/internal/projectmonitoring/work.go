package projectmonitoring

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partneroversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolplanning"
)

// The work at each enrolled school (monitoring._school_rows with
// _attach_work and _attach_costs): who has it, whether it happened, and the
// one piece of it that speaks for the school. One piece speaks: the next
// thing planned, else a hand-over still with its Partner, else one handed
// back, else the latest work done.

var kampala = homecountry.Zone()

// projectActivity is one project activity at a school.
type projectActivity struct {
	id, project, school, status, delivery, partner, staff string
	planned, delivered, scheduled                         *time.Time
	kind, purpose, focus, purposeFocus, snapshot, course  string
	rescheduled                                           int
	pair                                                  string
	payment, evidence                                     string
}

// byPartner is whether a Partner delivers it.
func (a *projectActivity) byPartner() bool { return a.delivery == "partner" || a.partner != "" }

// day is partner_oversight_service.activity_day: the planned date, else the
// local day of the scheduled time.
func (a *projectActivity) day() *time.Time {
	if a.planned != nil {
		return a.planned
	}
	if a.scheduled == nil {
		return nil
	}
	l := a.scheduled.In(kampala)
	d := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
	return &d
}

// projectHandover is one hand-over of project work to a Partner.
type projectHandover struct {
	id, project, school, status, activity, partner string
	resolved                                       bool
	purpose, expected, course, catalogue, focus    string
	hasSource                                      bool
	sourceCourse, sourceSnapshot, sourceType       string
	scheduled                                      *time.Time
}

func (h *projectHandover) describe() (string, string, string) {
	return partneroversight.DescribeHandover(h.purpose, h.expected, h.course, h.catalogue, h.focus, h.hasSource,
		h.sourceCourse, h.sourceSnapshot, h.sourceType)
}

// workLine is ProjectWorkLine: one piece of project work in the table's
// words.
type workLine struct {
	training, purpose, intervention, code string
	status, state                         string
	costOf                                []string
	day                                   *time.Time
	// deliveredBy is the Partner or the staff member who has it; resolve and
	// withdraw name the hand-over the Project Coordinator decides on.
	deliveredBy       string
	byPartner         bool
	resolve, withdraw string
}

// siteWork is what the work at one enrolled school says of it.
type siteWork struct {
	stage, partner, plannedBy         string
	byCoordinator                     bool
	execution                         string
	planned, delivered, verified      int
	speaks                            *workLine
	calledOff                         *workLine
	training, purpose, label, impCode string
	state                             string
	day                               *time.Time
	awaitingDate                      bool
	cost                              *int
	// lines is every piece of work at the school, dated ones first by day.
	lines []*workLine
	// next is the day of the next piece, last the day work was last done.
	next, last *time.Time
}

// isPlanned is ProjectSchoolRow.is_planned.
func (w siteWork) isPlanned() bool { return w.stage != "not_planned" && w.stage != "partner_returned" }

// planningStage is ProjectSchoolRow.planning_stage.
func (w siteWork) planningStage() string {
	switch {
	case w.partner != "" && w.stage == "partner_awaiting":
		return "Awaiting " + w.partner
	case w.partner != "" && w.stage == "partner_returned":
		return "Returned by " + w.partner
	case w.stage == "staff_planned" && !w.byCoordinator:
		return "Staff planned"
	}
	return rules.PlanLabels[w.stage]
}

// plannedByName is ProjectSchoolRow.planned_by_name.
func (w siteWork) plannedByName() string {
	switch w.stage {
	case "partner_scheduled":
		return w.partner
	case "staff_planned":
		return w.plannedBy
	}
	return ""
}

// executionSummary is ProjectSchoolRow.execution_summary.
func (w siteWork) executionSummary() string {
	label := rules.ExecLabels[w.execution]
	if w.planned == 0 {
		return label
	}
	return fmt.Sprintf("%s · %d/%d done", label, w.delivered, w.planned)
}

// siteKey is a project's school.
type siteKey struct{ project, school string }

// projectWork is every piece of project work the rows are read from.
type projectWork struct {
	live, calledOff map[siteKey][]*projectActivity
	open            map[siteKey][]*projectHandover
	byActivity      map[string]*projectHandover
	partners, staff map[string]string
	coordinators    map[string][]string
	costs           map[string]int
	today           time.Time
}

// readWork reads the project work at these schools in these years: the
// activities, the hand-overs and the names on them.
func readWork(ctx context.Context, q schooldirectory.Querier, projects, schools, years []string, now time.Time) (*projectWork, error) {
	w := &projectWork{live: map[siteKey][]*projectActivity{}, calledOff: map[siteKey][]*projectActivity{},
		open: map[siteKey][]*projectHandover{}, byActivity: map[string]*projectHandover{}, partners: map[string]string{},
		staff: map[string]string{}, coordinators: map[string][]string{}, costs: map[string]int{},
		today: schoolDay(now)}
	if len(projects) == 0 || len(schools) == 0 {
		return w, nil
	}
	rows, err := q.Query(ctx, `
SELECT a.id, a.project_id, a.school_id, COALESCE(a.status, ''), COALESCE(a.delivery_type, ''), COALESCE(a.assigned_partner_id, ''),
  COALESCE(a.responsible_staff_id, ''), a.planned_date, a.actual_delivery_date, a.scheduled_date, COALESCE(a.activity_type, ''),
  COALESCE(a.purpose_type, ''), COALESCE(a.focus_intervention, ''), COALESCE(a.purpose_intervention, ''),
  COALESCE(a.activity_name_snapshot, ''), COALESCE(NULLIF(tc.display_name, ''), tc.source_name, ''),
  COALESCE(a.reschedule_count, 0), COALESCE(a.paired_school_visit_id, ''), COALESCE(a.payment_status, ''),
  COALESCE(a.evidence_status, '')
FROM activity a LEFT JOIN activity_catalogue_item tc ON tc.id = a.training_course_id
WHERE a.project_id = ANY($1) AND a.school_id = ANY($2) AND a.fy = ANY($3) AND a.deleted_at IS NULL
  AND (a.status = 'cancelled' OR NOT (a.status = ANY($4)))
ORDER BY a.planned_date, CASE WHEN a.status = 'cancelled' THEN a.updated_at END, a.id`, projects, schools, years, rules.Work.NotLive)
	if err != nil {
		return nil, fmt.Errorf("projectmonitoring: reading the project work: %w", err)
	}
	staff, partners := map[string]bool{}, map[string]bool{}
	for rows.Next() {
		a := &projectActivity{}
		if err := rows.Scan(&a.id, &a.project, &a.school, &a.status, &a.delivery, &a.partner, &a.staff, &a.planned, &a.delivered,
			&a.scheduled, &a.kind, &a.purpose, &a.focus, &a.purposeFocus, &a.snapshot, &a.course, &a.rescheduled, &a.pair,
			&a.payment, &a.evidence); err != nil {
			rows.Close()
			return nil, fmt.Errorf("projectmonitoring: reading the project work: %w", err)
		}
		key := siteKey{a.project, a.school}
		if a.status == "cancelled" {
			w.calledOff[key] = append(w.calledOff[key], a)
			continue
		}
		w.live[key] = append(w.live[key], a)
		staff[a.staff], partners[a.partner] = true, true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("projectmonitoring: reading the project work: %w", err)
	}
	if err := w.readHandovers(ctx, q, projects, schools); err != nil {
		return nil, err
	}
	if w.staff, err = peopleNames(ctx, q, keysOf(staff)); err != nil {
		return nil, err
	}
	if err := w.readPartners(ctx, q, keysOf(partners)); err != nil {
		return nil, err
	}
	return w, w.readCoordinators(ctx, q, projects)
}

func keysOf(set map[string]bool) []string {
	out := []string{}
	for k := range set {
		if k != "" {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// readHandovers keeps the hand-overs their Partner has not scheduled, the
// ones handed back that nobody has decided on, and the hand-over behind
// each activity.
func (w *projectWork) readHandovers(ctx context.Context, q schooldirectory.Querier, projects, schools []string) error {
	rows, err := q.Query(ctx, `
SELECT pa.id, pa.project_id, pa.school_id, pa.status, COALESCE(pa.scheduled_activity_id, ''), COALESCE(p.name, ''),
  pa.resolved_at IS NOT NULL, COALESCE(pa.purpose_of_visit, ''), COALESCE(pa.expected_activity_type, ''),
  COALESCE(NULLIF(tc.display_name, ''), tc.source_name, ''), COALESCE(NULLIF(ci.display_name, ''), ci.source_name, ''),
  COALESCE(pa.focus_intervention, ''), sa.id IS NOT NULL, COALESCE(NULLIF(sc.display_name, ''), sc.source_name, ''),
  COALESCE(sa.activity_name_snapshot, ''), COALESCE(sa.activity_type, ''), pa.scheduled_date
FROM partner_assignment pa LEFT JOIN partner p ON p.id = pa.partner_id
LEFT JOIN activity_catalogue_item tc ON tc.id = pa.training_course_id
LEFT JOIN activity_catalogue_item ci ON ci.id = pa.catalogue_item_id
LEFT JOIN activity sa ON sa.id = pa.source_activity_id
LEFT JOIN activity_catalogue_item sc ON sc.id = sa.training_course_id
WHERE pa.project_id = ANY($1) AND pa.school_id = ANY($2) ORDER BY pa.created_at, pa.id`, projects, schools)
	if err != nil {
		return fmt.Errorf("projectmonitoring: reading the project hand-overs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		h := &projectHandover{}
		if err := rows.Scan(&h.id, &h.project, &h.school, &h.status, &h.activity, &h.partner, &h.resolved, &h.purpose, &h.expected,
			&h.course, &h.catalogue, &h.focus, &h.hasSource, &h.sourceCourse, &h.sourceSnapshot, &h.sourceType, &h.scheduled); err != nil {
			return fmt.Errorf("projectmonitoring: reading the project hand-overs: %w", err)
		}
		if h.activity != "" {
			w.byActivity[h.activity] = h
		}
		if in(rules.Work.UnscheduledHandover, h.status) || h.status == rules.Work.ReturnedHandover && !h.resolved {
			key := siteKey{h.project, h.school}
			w.open[key] = append(w.open[key], h)
		}
	}
	return rows.Err()
}

func (w *projectWork) readPartners(ctx context.Context, q schooldirectory.Querier, ids []string) error {
	rows, err := q.Query(ctx, `SELECT id, name FROM partner WHERE id = ANY($1)`, ids)
	if err != nil {
		return fmt.Errorf("projectmonitoring: reading the partners: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return fmt.Errorf("projectmonitoring: reading the partners: %w", err)
		}
		w.partners[id] = name
	}
	return rows.Err()
}

// readCoordinators is _coordinator_ids: each project's coordinator, by the
// profile's id and the account's.
func (w *projectWork) readCoordinators(ctx context.Context, q schooldirectory.Querier, projects []string) error {
	rows, err := q.Query(ctx, `
SELECT p.id, p.manager_staff_id, COALESCE(sp.user_id, '') FROM project p
LEFT JOIN staff_profile sp ON sp.id = p.manager_staff_id AND sp.deleted_at IS NULL
WHERE p.id = ANY($1) AND COALESCE(p.manager_staff_id, '') <> ''`, projects)
	if err != nil {
		return fmt.Errorf("projectmonitoring: reading the coordinators: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, staff, user string
		if err := rows.Scan(&id, &staff, &user); err != nil {
			return fmt.Errorf("projectmonitoring: reading the coordinators: %w", err)
		}
		w.coordinators[id] = []string{staff, user}
	}
	return rows.Err()
}

// statusOf is _activity_status_key.
func statusOf(a *projectActivity) string {
	switch {
	case in(rules.Work.Verified, a.status):
		return "completed"
	case in(rules.Work.AwaitingVerification, a.status):
		return "awaiting_verification"
	case in(rules.Work.NeedsReplanning, a.status):
		return "returned"
	case a.byPartner() && (a.status == "assigned_to_partner" || a.planned == nil):
		return "awaiting_partner"
	case a.status == "in_progress" || a.status == "completion_started":
		return "in_progress"
	}
	return "scheduled"
}

// stateOf is _activity_state: the Activity Status of one live activity.
func stateOf(a *projectActivity, status string, day *time.Time) string {
	switch {
	case status == "awaiting_verification" || status == "completed":
		return "completed"
	case status == "in_progress":
		return "scheduled"
	case status != "scheduled" || day == nil:
		return ""
	case a.status == "rescheduled" || a.rescheduled > 0:
		return "rescheduled"
	}
	return "scheduled"
}

func first(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// activityLine is _activity_line.
func (w *projectWork) activityLine(a *projectActivity, site []*projectActivity) *workLine {
	line := &workLine{status: statusOf(a), byPartner: a.byPartner(), deliveredBy: w.staff[a.staff]}
	if line.byPartner {
		line.deliveredBy = w.partners[a.partner]
	}
	if h := w.byActivity[a.id]; h != nil {
		line.doors(h, a)
		// The hand-over says why and which course; the activity says when.
		line.training, line.purpose, line.intervention = partneroversight.DescribeHandedWork(h.purpose, h.course, h.catalogue, h.focus,
			h.hasSource, h.sourceCourse, h.sourceSnapshot, h.sourceType, a.purpose, a.kind, a.course, a.snapshot, a.focus, a.purposeFocus)
		line.code = first(h.focus, a.focus, a.purposeFocus)
	} else {
		line.training, line.purpose, line.intervention = partneroversight.DescribeActivity(a.purpose, a.kind, a.course, "", a.snapshot,
			a.focus, a.purposeFocus)
		line.code = first(a.focus, a.purposeFocus)
	}
	switch line.status {
	case "awaiting_partner":
	case "awaiting_verification", "completed", "returned":
		if line.day = a.delivered; line.day == nil {
			line.day = a.day()
		}
	default:
		line.day = a.day()
	}
	line.state = stateOf(a, line.status, line.day)
	// _pair_ids: an in-school Training and its School Visit share one cost.
	line.costOf = []string{a.id}
	if a.pair != "" {
		line.costOf = append(line.costOf, a.pair)
	}
	for _, other := range site {
		if other.pair == a.id && !in(line.costOf, other.id) {
			line.costOf = append(line.costOf, other.id)
		}
	}
	return line
}

func handoverLine(h *projectHandover, status string) *workLine {
	line := &workLine{status: status, code: h.focus, byPartner: true, deliveredBy: h.partner}
	line.doors(h, nil)
	line.training, line.purpose, line.intervention = h.describe()
	return line
}

// doors are the Project Coordinator's on one piece of partner work
// (monitoring._attach_doors): Resolve on a hand-back nobody has decided,
// Withdraw or reassign while the withdrawal would act on it. A hand-over
// whose activity lies outside the years read says nothing here.
func (line *workLine) doors(h *projectHandover, a *projectActivity) {
	if h.status == rules.Work.ReturnedHandover {
		if !h.resolved {
			line.resolve = h.id
		}
		return
	}
	if h.activity != "" && a == nil {
		return
	}
	if a != nil && !partneroversight.Withdrawable(h.status, a.id, a.status, a.payment, a.evidence) {
		return
	}
	line.withdraw = h.id
}

// overdue is ProjectSchoolRow.is_overdue: the next day has passed and
// nothing was delivered.
func (w siteWork) overdue(today time.Time) bool {
	return w.next != nil && w.next.Before(today) && (w.execution == "scheduled" || w.execution == "none")
}

// at is what the work at one school says.
func (w *projectWork) at(e enrolment, p project) siteWork {
	key := siteKey{e.ProjectID, e.SchoolPK}
	site := w.live[key]
	out := siteWork{stage: "not_planned", execution: "none", planned: len(site)}
	var upcoming []*projectActivity
	done, verified, returned := 0, 0, 0
	for _, a := range site {
		switch {
		case in(rules.Work.Verified, a.status):
			verified++
		case in(rules.Work.AwaitingVerification, a.status):
			done++
		case in(rules.Work.NeedsReplanning, a.status):
			returned++
		default:
			upcoming = append(upcoming, a)
		}
	}
	out.delivered, out.verified = done+verified, verified
	switch {
	case verified > 0:
		out.execution = "verified"
	case done > 0:
		out.execution = "delivered"
	case returned > 0:
		out.execution = "returned"
	case len(upcoming) > 0:
		out.execution = "scheduled"
	}
	var ahead *projectActivity
	for _, a := range upcoming {
		if a.planned != nil && !a.planned.Before(w.today) {
			ahead = a
			break
		}
	}
	if ahead == nil && len(upcoming) > 0 {
		ahead = upcoming[0]
	}
	if ahead != nil {
		out.next = ahead.planned
	}
	latest := ahead
	if latest == nil && len(site) > 0 {
		latest = site[len(site)-1]
	}
	if latest != nil {
		if latest.byPartner() {
			out.stage = "partner_scheduled"
			if latest.status == "assigned_to_partner" || latest == ahead && latest.planned == nil {
				out.stage = "partner_awaiting"
			}
			out.partner = w.partners[latest.partner]
		} else {
			out.stage = "staff_planned"
			out.plannedBy = w.staff[latest.staff]
			out.byCoordinator = latest.staff != "" && in(w.coordinators[e.ProjectID], latest.staff)
		}
	}
	of := map[string]*workLine{}
	for _, a := range site {
		of[a.id] = w.activityLine(a, site)
		out.lines = append(out.lines, of[a.id])
	}
	var awaiting, back *projectHandover
	var waits, returnedLine *workLine
	var given []*workLine
	for _, h := range w.open[key] {
		if h.status == rules.Work.ReturnedHandover {
			back, returnedLine = h, handoverLine(h, "partner_returned")
			given = append(given, returnedLine)
		} else {
			awaiting, waits = h, handoverLine(h, "awaiting_partner")
			out.lines = append(out.lines, waits)
		}
	}
	out.lines = append(out.lines, given...)
	switch {
	case ahead != nil:
		out.speaks = of[ahead.id]
	case awaiting != nil:
		out.stage, out.partner = "partner_awaiting", awaiting.partner
		out.speaks, out.next = waits, awaiting.scheduled
	case back != nil:
		out.stage, out.partner = "partner_returned", back.partner
		out.speaks = returnedLine
	case len(site) > 0:
		last, lastDay := site[0], time.Time{}
		for i, a := range site {
			day := time.Time{}
			if a.delivered != nil {
				day = *a.delivered
			} else if a.planned != nil {
				day = *a.planned
			}
			if i == 0 || day.After(lastDay) {
				last, lastDay = a, day
			}
		}
		out.speaks = of[last.id]
	}
	for _, a := range site {
		if !in(rules.Work.Verified, a.status) && !in(rules.Work.AwaitingVerification, a.status) {
			continue
		}
		day := a.delivered
		if day == nil {
			day = a.planned
		}
		if day != nil && (out.last == nil || day.After(*out.last)) {
			out.last = day
		}
	}
	if !p.measuredBySSA() {
		// No SSA intervention measures this project: its work is General,
		// whatever a record happens to name.
		for _, line := range out.lines {
			line.intervention, line.code = rules.General, ""
		}
	}
	slices.SortStableFunc(out.lines, func(a, b *workLine) int {
		switch {
		case a.day == nil && b.day == nil:
			return 0
		case a.day == nil:
			return 1
		case b.day == nil:
			return -1
		}
		return a.day.Compare(*b.day)
	})
	out.fill(e, p, w.calledOff[key])
	return out
}

// fill is _attach_work's columns: the speaking work's, or what the school
// was enrolled for and what was called off there.
func (out *siteWork) fill(e enrolment, p project, calledOff []*projectActivity) {
	measured := p.measuredBySSA()
	out.label, out.impCode = enrolmentLabel(e, p), enrolmentCode(e, p)
	if f := out.speaks; f != nil {
		out.training, out.purpose, out.state, out.day = f.training, f.purpose, f.state, f.day
		if f.intervention != "" {
			out.label, out.impCode = f.intervention, f.code
		}
		out.awaitingDate = f.status == "awaiting_partner"
		return
	}
	out.purpose = e.Participation
	if len(calledOff) == 0 {
		return
	}
	last := calledOff[len(calledOff)-1]
	training, purpose, intervention := partneroversight.DescribeActivity(last.purpose, last.kind, last.course, "", last.snapshot,
		last.focus, last.purposeFocus)
	out.state, out.training = "cancelled", training
	if purpose != "" {
		out.purpose = purpose
	}
	if measured && intervention != "" {
		out.label, out.impCode = intervention, first(last.focus, last.purposeFocus)
	}
}

// rowStatus is the row's Status word.
func (w siteWork) rowStatus() string {
	if w.speaks == nil {
		return rules.RowStatusLabels["awaiting_coordinator"]
	}
	return rules.RowStatusLabels[w.speaks.status]
}

// EnrolledSchool is one row of the consolidated Project Schools table: the
// project table's own cells by key (school_table.FIELDS). A cell with
// nothing to say is nil; the date is a day, or what it waits for.
type EnrolledSchool struct {
	ProjectID, Project, SchoolPK string
	Planned                      bool
	Cells                        map[string]any
}

// EnrolledSchools is monitoring.enrolled_schools with school_table.values:
// every enrolment the reader may see, project by project, by school name.
func EnrolledSchools(ctx context.Context, q schooldirectory.Querier, p auth.Principal, scope schooldirectory.Scope, fy string,
	now time.Time) ([]EnrolledSchool, error) {
	l := lensFor(p)
	projects, err := projectsFor(ctx, q, l, scope)
	if err != nil || len(projects) == 0 {
		return nil, err
	}
	ids, codes := []string{}, []string{}
	add := func(code string) {
		if code != "" && !in(codes, code) {
			codes = append(codes, code)
		}
	}
	for _, pr := range projects {
		ids = append(ids, pr.ID)
		for _, c := range pr.targetList() {
			add(c)
		}
	}
	list, err := enrolments(ctx, q, l, ids)
	if err != nil {
		return nil, err
	}
	schools := map[string]bool{}
	byProject := map[string][]enrolment{}
	for _, e := range list {
		schools[e.SchoolPK] = true
		byProject[e.ProjectID] = append(byProject[e.ProjectID], e)
	}
	op, _ := strconv.Atoi(schooldirectory.OperationalFY(now))
	years, err := schoolplanning.Horizon(ctx, q, p.Country, fy, op, schooldirectory.FYOptions(now), now)
	if err != nil {
		return nil, err
	}
	w, err := readWork(ctx, q, ids, keysOf(schools), years, now)
	if err != nil {
		return nil, err
	}
	sites := map[string]siteWork{}
	wanted := map[string]bool{}
	for _, pr := range projects {
		for _, e := range byProject[pr.ID] {
			site := w.at(e, pr)
			sites[e.ID] = site
			if isIntervention(site.impCode) {
				add(site.impCode)
			}
			if site.costed() {
				for _, id := range site.speaks.costOf {
					wanted[id] = true
				}
			}
		}
	}
	if err := w.readCosts(ctx, q, keysOf(wanted)); err != nil {
		return nil, err
	}
	readings, err := focusReadings(ctx, q, codes, keysOf(schools))
	if err != nil {
		return nil, err
	}
	out := []EnrolledSchool{}
	for _, pr := range projects {
		for _, e := range byProject[pr.ID] {
			site := sites[e.ID]
			out = append(out, EnrolledSchool{ProjectID: pr.ID, Project: pr.Name, SchoolPK: e.SchoolPK, Planned: site.isPlanned(),
				Cells: w.cells(e, pr, site, readings[e.SchoolPK])})
		}
	}
	return out, nil
}

// readCosts is _cost_by_activity.
func (w *projectWork) readCosts(ctx context.Context, q schooldirectory.Querier, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	rows, err := q.Query(ctx, `SELECT activity_id, COALESCE(SUM(amount), 0)::bigint FROM activity_schedule_cost_line
WHERE activity_id = ANY($1) GROUP BY activity_id`, ids)
	if err != nil {
		return fmt.Errorf("projectmonitoring: reading the work's costs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var total int
		if err := rows.Scan(&id, &total); err != nil {
			return fmt.Errorf("projectmonitoring: reading the work's costs: %w", err)
		}
		w.costs[id] = total
	}
	return rows.Err()
}

// cells is school_table.values.
func (w *projectWork) cells(e enrolment, p project, site siteWork, history map[string][]reading) map[string]any {
	out := map[string]any{"project": p.Name, "school_id": e.SchoolCode, "school": e.SchoolName, "district": e.District,
		"course": site.training, "purpose": site.purpose, "intervention": site.label, "status": site.rowStatus(),
		"enrolled_on": e.enrolledOn(), "stage": site.planningStage(), "by_name": site.plannedByName(),
		"execution": site.executionSummary(), "activity_status": rules.Work.ActivityStates[site.state]}
	if site.day != nil {
		out["date"] = *site.day
	} else if site.awaitingDate {
		out["date"] = rules.Work.AwaitingScheduling
	}
	if site.impCode != "" {
		// A project's own focus reads the enrolment's snapshot against the
		// need it was matched on, or its primary target without one.
		primary, supporting := p.plan()
		matched := first(e.Matched, primary)
		if site.impCode != matched && site.impCode != primary && !in(supporting, site.impCode) {
			matched = e.Matched
		}
		r := readingOf(site.impCode, e, e.enrolledOn(), history[site.impCode], matched)
		if r.Baseline != nil {
			out["previous_score"] = *r.Baseline
		}
		if r.Latest != nil {
			out["current_score"] = *r.Latest
		}
		if change := r.change(); change != nil {
			out["improvement"] = *change
		}
	}
	if cost := w.costAt(site); cost != nil {
		out["cost"] = *cost
	}
	return out
}

// costed is whether the row's own piece of work shows its cost.
func (w siteWork) costed() bool { return w.speaks != nil && in(rules.Work.CostedStates, w.state) }

// costAt is _attach_costs for one school: nil until its work is priced.
func (w *projectWork) costAt(site siteWork) *int {
	if !site.costed() {
		return nil
	}
	total, priced := 0, false
	for _, id := range site.speaks.costOf {
		if c, ok := w.costs[id]; ok {
			total, priced = total+c, true
		}
	}
	if !priced {
		return nil
	}
	return &total
}

// schoolDay is the day it is in Uganda.
func schoolDay(now time.Time) time.Time {
	l := now.In(kampala)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
}

// FloatText is a score as Python writes it.
func FloatText(x float64) string { return floatStr(x) }
