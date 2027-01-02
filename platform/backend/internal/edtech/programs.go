package edtech

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// The EdTech programs (docs/migration/194-edtech-programs.md). Each is an
// existing project, and its schools are that project's enrolments. A school is
// put forward by its CCEO, its Program Lead or the Project Coordinator, and
// joins when the Project Coordinator accepts it. How far it has come is worked
// out from the records; nobody sets it.

// kind is one of the four training programs.
type kind struct{ Code, Short, Title, Priority string }

var programs = []kind{
	{"eft", "EFT", "EdTech Foundation Training", "EDTECH_FOUNDATIONS"},
	{"eit", "EIT", "EdTech Integration Training", "EDTECH_INTEGRATION"},
	{"eic", "Innovation", "Innovation Competition and Skills", "EDTECH_SKILLING"},
	{"olp", "Online Learning", "Online Learning Platform", "LEARNING_PLATFORM"},
}

func kindOf(code string) kind {
	i := slices.IndexFunc(programs, func(k kind) bool { return k.Code == code })
	if i < 0 {
		return kind{Code: code, Short: code, Title: code}
	}
	return programs[i]
}

func (k kind) course() string {
	p, _ := regional.EdTechPriorityOf(k.Priority)
	return p.Course
}

// reasons are why a school is put forward. The last is the platform's own,
// for schools sorted out of an older EdTech project.
var reasons = desk.Choices{{"ssa", "SSA result"}, {"asked", "The school asked"}, {"core", "Core school plan"}, {"skills", "Teachers lack skills"}, {"unused", "Equipment not used"},
	{"projects", "Student projects"}, {"followup", "Advice after a follow-up"}, {"other", "Other"}}

const sortedIn = "sorted"

func reasonWords(code, note string) string {
	words := reasons.Label(code)
	if code == sortedIn {
		words = "Moved from an older EdTech project"
	}
	if note != "" {
		words += ": " + note
	}
	return words
}

// impressions are the short questions a person answers for one school. The
// readiness assessment comes later, from the Project Coordinator.
var impressions = []in{
	{name: "power", label: "Does it have electricity?", kind: "select", pick: yesNo, blank: "Not known"},
	{name: "internet", label: "Does it have internet?", kind: "select", pick: yesNo, blank: "Not known"},
	{name: "devices", label: "How many devices work?", kind: "number", most: 100000},
	{name: "teachers", label: "How many teachers use technology?", kind: "number", most: 10000},
	{name: "past", label: "Has it had EdTech training before?", kind: "select", pick: yesNo, blank: "Not known"},
	{name: "financing", label: "Is it interested in financing?", kind: "select", pick: yesNo, blank: "Not known"},
}

var yesNo = desk.Choices{{"yes", "Yes"}, {"no", "No"}}

// mostAtOnce is how many schools one form takes.
const mostAtOnce = 200

// running is a program set up in a country.
type running struct {
	Project, Code, Country, Name string
	Open                         bool
}

func (p running) kind() kind { return kindOf(p.Code) }

func readPrograms(ctx context.Context, q orgstructure.Querier, countries []string) ([]running, error) {
	return rowsOf[running](ctx, q, "reading the programs", `SELECT g.project_id, g.code, g.country_id::text, j.name, j.deleted_at IS NULL AND j.status NOT IN ('closed', 'cancelled', 'archived', 'paused')
 FROM edtech.program g JOIN project j ON j.id = g.project_id WHERE g.ended_at IS NULL AND g.country_id::text = ANY($1) ORDER BY array_position(ARRAY['eft', 'eit', 'eic', 'olp'], g.code::text), g.country_id`, countries)
}

func projectsOf(list []running) []string {
	out := make([]string, len(list))
	for i, p := range list {
		out[i] = p.Project
	}
	return out
}

// The steps of a school in a program, in order.
const (
	stepAccepted = iota + 1
	stepAssigned
	stepScheduled
	stepDelivered
	stepVerified
	stepFollowed
)

var memberSteps = []string{"", "Accepted", "Assigned", "Scheduled", "Delivered", "Verified", "Followed up"}

// member is a school in a program and what its records say.
type member struct {
	ID, Project, Program, School, Code, Name, Type, District, Country string
	Learners                                                          int
	// Staff is whose place it uses, Officer who holds the school, By the
	// account that added it.
	Staff, Officer, By, ByName, FY     string
	Partner                            string
	Held, Scheduled, Delivered         bool
	Verified                           string
	ScheduledOn, VerifiedOn, NextVisit *time.Time
	// Undated is the hand-over no day has been set for, HeldSince when it
	// was made, and Asked whether it is asked back.
	Undated   string
	HeldSince *time.Time
	Asked     bool
	// Back is who last returned the school, and BackWhy why, when nobody
	// has taken it since.
	Back, BackCategory, BackWhy string
	// Looks are the follow-ups after the training and Unsampled a client
	// school that has none (looksOf); Online is the step on the platform.
	Looks     []look `db:"-"`
	Unsampled bool   `db:"-"`
	Online    string `db:"-"`
}

// Step is the furthest the school has come; each step counts as the ones
// before it.
func (m member) Step() int {
	switch {
	case m.Verified != "" && m.followed() != nil:
		return stepFollowed
	case m.Verified != "":
		return stepVerified
	case m.Delivered:
		return stepDelivered
	case m.Scheduled:
		return stepScheduled
	case m.Held || m.Partner != "":
		return stepAssigned
	}
	return stepAccepted
}

// In is whether the school is in the program's count for a year: it joined
// then, or joined before and was not finished when the year began.
func (m member) In(fy string) bool {
	return m.FY <= fy && (m.FY == fy || m.Verified == "" || m.Verified >= fy)
}

// handedIn are an activity's states after it was delivered and its evidence
// sent, before the region counts it as done.
var handedIn = []string{"awaiting_ia_verification", "evidence_uploaded", "evidence_accepted", "submitted_to_pl", "salesforce_id_required"}

// membersOf are the schools of some projects; school narrows them to one.
func membersOf(ctx context.Context, q orgstructure.Querier, projects []string, school string) ([]member, error) {
	if len(projects) == 0 {
		return nil, nil
	}
	return rowsOf[member](ctx, q, "reading the programs' schools", `WITH work AS MATERIALIZED (
 SELECT a.project_id, u.school, a.status, a.planned_date, COALESCE(a.actual_delivery_date, a.planned_date) AS day, a.fy FROM activity a
  CROSS JOIN LATERAL (SELECT a.school_id AS school WHERE a.school_id IS NOT NULL UNION SELECT unnest(a.attended_school_ids)) u
  WHERE a.project_id = ANY($1) AND a.deleted_at IS NULL AND NOT a.status = ANY($3::text[]) AND ($2 = '' OR u.school = $2)),
 done AS (SELECT project_id, school, bool_or(planned_date IS NOT NULL AND status <> 'assigned_to_partner') AS scheduled, bool_or(status = ANY($4::text[]) OR status = ANY($5::text[])) AS delivered,
   COALESCE(min(fy) FILTER (WHERE status = ANY($6::text[])), '') AS verified, max(planned_date) FILTER (WHERE status <> 'assigned_to_partner') AS scheduled_on, min(day) FILTER (WHERE status = ANY($6::text[])) AS verified_on,
   min(planned_date) FILTER (WHERE status = ANY($7::text[]) AND status <> 'assigned_to_partner') AS next FROM work GROUP BY 1, 2),
 given AS (SELECT DISTINCT ON (h.project_id, h.school_id) h.project_id, h.school_id, t.name, CASE WHEN h.status IN ('assigned', 'pending_scheduling') THEN h.id END AS undated, h.created_at,
   EXISTS (SELECT 1 FROM edtech.take_back k WHERE k.assignment_id = h.id AND k.status = 'open') AS asked FROM partner_assignment h JOIN partner t ON t.id = h.partner_id
   WHERE h.project_id = ANY($1) AND h.school_id IS NOT NULL AND h.status IS DISTINCT FROM 'returned_to_staff' ORDER BY h.project_id, h.school_id, h.created_at DESC, h.id),
 back AS (SELECT DISTINCT ON (h.project_id, h.school_id) h.project_id, h.school_id, h.created_at, t.name, COALESCE(h.return_reason_category, '') AS category, COALESCE(h.return_reason, '') AS why FROM partner_assignment h JOIN partner t ON t.id = h.partner_id
   WHERE h.project_id = ANY($1) AND h.school_id IS NOT NULL AND h.status = 'returned_to_staff' AND NOT EXISTS (SELECT 1 FROM partner_assignment_withdrawal w WHERE w.assignment_id = h.id) ORDER BY h.project_id, h.school_id, h.created_at DESC, h.id)
 SELECT a.id, a.project_id, g.code, s.id, COALESCE(s.school_id, ''), s.name, COALESCE(s.school_type, ''), COALESCE(d.name, ''), g.country_id::text, COALESCE(s.enrollment, 0), COALESCE(a.assigned_staff_id, ''), COALESCE(ou.name, ''),
  COALESCE(a.assigned_by, ''), COALESCE(bu.name, ''), to_char((a.created_at AT TIME ZONE '`+homecountry.ZoneName+`') + interval '3 months', 'YYYY'), COALESCE(v.name, ''), w.school IS NOT NULL, COALESCE(w.scheduled, false), COALESCE(w.delivered, false),
  COALESCE(w.verified, ''), w.scheduled_on, w.verified_on, w.next,
  COALESCE(v.undated, ''), v.created_at, COALESCE(v.asked, false), COALESCE(b.name, ''), COALESCE(b.category, ''), COALESCE(b.why, '')
 FROM project_school_assignment a JOIN edtech.program g ON g.project_id = a.project_id JOIN school s ON s.id = a.school_id AND s.deleted_at IS NULL LEFT JOIN district d ON d.id = s.district_id
 LEFT JOIN staff_profile o ON o.id = s.account_owner_id LEFT JOIN "user" ou ON ou.id = o.user_id LEFT JOIN "user" bu ON bu.id = a.assigned_by
 LEFT JOIN done w ON w.project_id = a.project_id AND w.school = a.school_id LEFT JOIN given v ON v.project_id = a.project_id AND v.school_id = a.school_id
 LEFT JOIN back b ON b.project_id = a.project_id AND b.school_id = a.school_id AND (v.created_at IS NULL OR b.created_at > v.created_at)
 WHERE a.project_id = ANY($1) AND ($2 = '' OR a.school_id = $2) ORDER BY s.name, s.id`, projects, school, regional.NotInPlanStatuses(), regional.DeliveredStatuses(), handedIn, regional.VerifiedStatuses(), regional.NotStartedStatuses())
}

// request is a school put forward for a program.
type request struct {
	ID, Project, Program, Country, School, Code, Name, Type, District string
	Learners                                                          int
	FY, Reason, Note, Staff, By, ByName, Status, Said, SaidBy         string
	At                                                                time.Time
	SaidAt                                                            *time.Time
	Answers                                                           []byte
}

const requestSQL = `SELECT r.id::text, r.project_id, g.code, g.country_id::text, s.id, COALESCE(s.school_id, ''), s.name, COALESCE(s.school_type, ''), COALESCE(d.name, ''), COALESCE(s.enrollment, 0),
 r.fy, r.reason, r.note, r.staff_id, r.added_by, COALESCE(u.name, ''), r.status, r.decision_note, COALESCE(k.name, ''), r.added_at, r.decided_at, r.answers
 FROM edtech.request r JOIN edtech.program g ON g.project_id = r.project_id JOIN school s ON s.id = r.school_id LEFT JOIN district d ON d.id = s.district_id LEFT JOIN "user" u ON u.id = r.added_by LEFT JOIN "user" k ON k.id = r.decided_by WHERE `

func readRequests(ctx context.Context, q orgstructure.Querier, where string, args ...any) ([]request, error) {
	return rowsOf[request](ctx, q, "reading the schools put forward", requestSQL+where, args...)
}

// impression is what the person said about the school, as label and answer.
func (r request) impression() []string {
	got := map[string]string{}
	_ = json.Unmarshal(r.Answers, &got)
	out := []string{}
	for _, i := range impressions {
		if v := got[i.name]; v != "" {
			out = append(out, i.label, i.pick.Label(v))
		}
	}
	return out
}

// quota is a person's places in a program for a year.
type quota struct {
	Project, Staff, Name, User  string
	Most                        *int
	Waiting, Accepted, Returned int
}

func (q *quota) used() int { return q.Waiting + q.Accepted }

type quotas struct {
	by map[string]*quota
	// limited are the programs where places are given at all: until the
	// first is, anybody may add.
	limited map[string]bool
}

func (q quotas) of(project, staff string) *quota {
	x := q.by[project+"|"+staff]
	if x == nil {
		x = &quota{Project: project, Staff: staff}
		q.by[project+"|"+staff] = x
	}
	return x
}

// left is how many schools the person may still put forward; free is whether
// nothing limits them.
func (q quotas) left(project, staff string) (left int, free bool) {
	if staff == "" || !q.limited[project] {
		return 0, true
	}
	x := q.of(project, staff)
	if x.Most == nil {
		return 0, false
	}
	return max(*x.Most-x.used(), 0), false
}

// quotasOf counts the places from what uses them now, so that a school sent
// back or finished in an earlier year uses none.
func quotasOf(ctx context.Context, q orgstructure.Querier, projects []string, fy string) (quotas, error) {
	out := quotas{map[string]*quota{}, map[string]bool{}}
	if len(projects) == 0 {
		return out, nil
	}
	var project, staff string
	var most, waiting, returned int
	rows, err := q.Query(ctx, `SELECT DISTINCT ON (project_id, staff_id) project_id, staff_id, most FROM edtech.staff_limit WHERE project_id = ANY($1) AND fy <= $2 ORDER BY project_id, staff_id, fy DESC`, projects, fy)
	if err != nil {
		return out, fail("reading the limits", err)
	}
	if _, err := pgx.ForEachRow(rows, []any{&project, &staff, &most}, func() error {
		n := most
		out.of(project, staff).Most = &n
		out.limited[project] = true
		return nil
	}); err != nil {
		return out, fail("reading the limits", err)
	}
	rows, err = q.Query(ctx, `SELECT project_id, staff_id, count(*) FILTER (WHERE status = 'waiting'), count(*) FILTER (WHERE status = 'returned' AND fy = $2) FROM edtech.request WHERE project_id = ANY($1) AND staff_id <> '' GROUP BY 1, 2`, projects, fy)
	if err != nil {
		return out, fail("counting the places", err)
	}
	if _, err := pgx.ForEachRow(rows, []any{&project, &staff, &waiting, &returned}, func() error {
		x := out.of(project, staff)
		x.Waiting, x.Returned = waiting, returned
		return nil
	}); err != nil {
		return out, fail("counting the places", err)
	}
	members, err := membersOf(ctx, q, projects, "")
	if err != nil {
		return out, err
	}
	for _, m := range members {
		if m.Staff != "" && m.In(fy) {
			out.of(m.Project, m.Staff).Accepted++
		}
	}
	return out, nil
}

// named puts the people's names on the quotas and gives them in order.
func (q quotas) named(ctx context.Context, db orgstructure.Querier) ([]*quota, error) {
	ids := []string{}
	for _, x := range q.by {
		ids = append(ids, x.Staff)
	}
	rows, err := db.Query(ctx, `SELECT sp.id, COALESCE(u.name, ''), COALESCE(u.id, '') FROM staff_profile sp LEFT JOIN "user" u ON u.id = sp.user_id WHERE sp.id = ANY($1)`, ids)
	if err != nil {
		return nil, fail("reading the staff", err)
	}
	names := map[string][2]string{}
	var id, name, user string
	if _, err := pgx.ForEachRow(rows, []any{&id, &name, &user}, func() error { names[id] = [2]string{name, user}; return nil }); err != nil {
		return nil, fail("reading the staff", err)
	}
	out := []*quota{}
	for _, x := range q.by {
		x.Name, x.User = names[x.Staff][0], names[x.Staff][1]
		out = append(out, x)
	}
	slices.SortFunc(out, func(a, b *quota) int { return strings.Compare(a.Name+a.Staff+a.Project, b.Name+b.Staff+b.Project) })
	return out, nil
}

// adds is whether the person puts schools forward in the country.
func (r *reader) adds(country string) bool {
	return r.plans(country) || r.is(country, roleCCEO, rolePL) && r.p.StaffProfileID != ""
}

// own are the record ids of a CCEO's schools, a Program Lead's team's
// included.
func (r *reader) own(ctx context.Context, now time.Time) ([]string, error) {
	scope, err := schooldirectory.ResolveScope(ctx, r.q, r.p, now)
	if err != nil {
		return nil, fail("reading the person's schools", err)
	}
	return scope.SchoolIDs, nil
}

// suggested is the training program the records point to next, and why; the
// SSA has no EdTech score, so it cannot choose. in are those joined already.
func suggested(j regional.Journey, marks map[string]int, in map[string]bool) (code, why string) {
	teachers, assessed := marks["teachers"]
	content, seen := marks["content"]
	switch {
	case !in["eft"] && assessed && teachers == 0:
		return "eft", "Teachers' own skills were marked not ready."
	case !in["eft"] && !j.Foundations && (!assessed || teachers < 2):
		return "eft", "No EdTech Foundations training is recorded."
	case !in["eit"] && j.Units > 0:
		return "eit", "Teachers have the basics and the school has " + regional.Plural(j.Units, "device", "devices") + "."
	case !in["olp"] && j.Units > 0 && seen && content == 0:
		return "olp", "It has devices, and digital lessons were marked not ready."
	case j.Units == 0:
		return "", "It has no confirmed devices yet, which every other program needs. The Project Coordinator records the need on its EdTech page."
	}
	return "", "Nothing in the records points to another program now."
}

// marksOf are the last readiness marks of a school.
func marksOf(ctx context.Context, q orgstructure.Querier, school string) (map[string]int, error) {
	rows, err := q.Query(ctx, `SELECT areas FROM edtech.readiness WHERE school_id = $1 AND status <> 'returned' ORDER BY assessed_on DESC, id LIMIT 1`, school)
	if err != nil {
		return nil, fail("reading the readiness", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	out := map[string]int{}
	if err == nil && len(list) == 1 {
		err = json.Unmarshal(list[0], &out)
	}
	return out, err
}

func (p running) of(country string) string {
	if country == "" {
		return p.kind().Title
	}
	return fmt.Sprintf("%s, %s", p.kind().Title, country)
}

// nextYear is the fiscal year after one.
func nextYear(fy string) string {
	n, _ := strconv.Atoi(fy)
	return strconv.Itoa(n + 1)
}

// rowsOf reads a query's rows into a struct by position.
func rowsOf[T any](ctx context.Context, q orgstructure.Querier, what, sql string, args ...any) ([]T, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fail(what, err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[T])
	if err != nil {
		return nil, fail(what, err)
	}
	return list, nil
}
