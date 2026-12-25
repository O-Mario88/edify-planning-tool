package projectcapacity

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/audit"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// What a project's own page (internal/projectprofile) reads and saves here:
// whether the reader may read the project, the schools added to it and the
// schools withdrawn from it.

// The answers to a reader opening one project.
var (
	ErrNoProject  = errors.New("projectcapacity: no such project")
	ErrNotManaged = errors.New("projectcapacity: the reader does not have this project")
)

// maxWithdrawals is MAX_BULK_SCHOOL_WITHDRAWALS.
const maxWithdrawals = 100

// offeredSchools is how many schools the Add Schools drawer lists.
const offeredSchools = 300

// Readable is get_scoped_project: nil when p may read the project, else
// ErrNotManaged for one that exists and ErrNoProject for one that does not.
func (s *Service) Readable(ctx context.Context, p auth.Principal, scope schooldirectory.Scope, projectID string) error {
	clause, extra, reads := readableClause(p, scope, 2)
	if !reads && p.ActiveRole != roleProjectCoordinator {
		clause, extra, reads = staffClause(p, scope, 2)
	}
	if !reads {
		clause, extra = " AND false", nil
	}
	var exists, readable bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM project p WHERE p.deleted_at IS NULL AND p.id = $1),
  EXISTS (SELECT 1 FROM project p WHERE p.deleted_at IS NULL AND p.id = $1`+clause+`)`,
		append([]any{projectID}, extra...)...).Scan(&exists, &readable); err != nil {
		return fmt.Errorf("projectcapacity: reading whether the reader has the project: %w", err)
	}
	switch {
	case !exists:
		return ErrNoProject
	case !readable:
		return ErrNotManaged
	}
	return nil
}

// staffClause is scoped_projects for the roles that hold schools: a project
// they run, are assigned to, hold places on (or a supervised officer does),
// or that reaches a school of theirs.
func staffClause(p auth.Principal, scope schooldirectory.Scope, next int) (string, []any, bool) {
	parts, args := []string{}, []any{}
	if p.StaffProfileID != "" {
		args = append(args, p.StaffProfileID)
		parts = append(parts, fmt.Sprintf(`p.manager_staff_id = $%[1]d
  OR EXISTS (SELECT 1 FROM project_staff_assignment sa WHERE sa.project_id = p.id AND sa.staff_id = $%[1]d AND sa.is_active)
  OR EXISTS (SELECT 1 FROM project_staff_capacity c WHERE c.project_id = p.id AND (c.staff_id = $%[1]d
     OR c.staff_id IN (SELECT supervisee_id FROM staff_supervisor_assignment WHERE supervisor_id = $%[1]d)))`, next))
	}
	if len(scope.SchoolIDs) > 0 {
		args = append(args, scope.SchoolIDs)
		parts = append(parts, fmt.Sprintf(`EXISTS (SELECT 1 FROM project_school_assignment a
  WHERE a.project_id = p.id AND a.school_id = ANY($%d))`, next+len(args)-1))
	}
	if len(parts) == 0 {
		return "", nil, false
	}
	return " AND (" + strings.Join(parts, " OR ") + ")", args, true
}

// ── Adding schools ──────────────────────────────────────────────────────────

// closedTo is why a project takes no new school now, or "".
func (pr enrolProject) closedTo() string {
	if slices.Contains(rules.OpenStatuses, pr.status) {
		return ""
	}
	return fmt.Sprintf("'%s' is %s — no new schools or activities can be assigned to it. Ask the RVP to reactivate it first.",
		pr.name, strings.ToLower(statusLabel(pr.status)))
}

// AddSchool is project_assign_school_action_view: one school of the page's
// own form. The refusal is "" when it joined. A school already enrolled is
// said to be, rather than joining twice.
func (s *Service) AddSchool(ctx context.Context, p auth.Principal, projectID, code, reason string, origin activities.Origin) (said, refusal string, err error) {
	pr, err := s.readEnrolProject(ctx, projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "Project not found.", nil
	}
	if err != nil {
		return "", "", err
	}
	if closed := pr.closedTo(); closed != "" {
		return "", closed, nil
	}
	var id string
	err = s.db.QueryRow(ctx, `SELECT id FROM school WHERE school_id = $1 AND deleted_at IS NULL`, strings.TrimSpace(code)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "Unknown school.", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("projectcapacity: finding the school: %w", err)
	}
	if !rbac.Grants(p.ActiveRole, "project.assignSchool") {
		return "", "You do not have permission to assign schools to projects.", nil
	}
	sc, err := s.readEnrolSchool(ctx, id)
	if err != nil {
		return "", "", err
	}
	refusal, err = s.join(ctx, p, pr, sc, reason, origin)
	if err != nil || refusal != "" {
		return "", refusal, err
	}
	return "School " + sc.code + " added to this Project priority.", "", nil
}

// join is assign_school for one school, with the row it audits.
func (s *Service) join(ctx context.Context, p auth.Principal, pr enrolProject, sc enrolSchool, reason string, origin activities.Origin) (string, error) {
	answer, holder, err := s.assignSchool(ctx, p, pr, sc, EnrolForm{ProjectID: pr.id, Notes: reason})
	if err != nil {
		return "", err
	}
	if !answer.Saved {
		return answer.Error, nil
	}
	s.enrolAudit(ctx, p, "project.school_added", "School", sc.id, "", map[string]any{
		"projectId": pr.id, "project": pr.name, "school": sc.name, "staffId": nilIfEmpty(holder),
		"previous": map[string]any{"enrolled": false}, "new": map[string]any{"enrolled": true},
	}, origin)
	return "", nil
}

// Offer is a school the Add Schools drawer lists.
type Offer struct {
	ID, Code, Name, Type, SubCounty string
	Projects                        int
}

// AddForm is project_bulk_assign_drawer_view opened.
type AddForm struct {
	Project string
	// Maximum and Assigned are the reader's own allocation, when they hold
	// one here (Held).
	Held              bool
	Maximum, Assigned int
	// Block is why this reader can add none; Closed why the project takes
	// none.
	Block, Closed string
	// Program is whether it is an EdTech program, with its own form.
	Program bool
	Schools []Offer
}

// AddSchoolsForm is the drawer for a project the reader may read. The
// refusal is the view's when the role may not add schools.
func (s *Service) AddSchoolsForm(ctx context.Context, p auth.Principal, scope schooldirectory.Scope, projectID string) (AddForm, string, error) {
	pr, err := s.readEnrolProject(ctx, projectID)
	if err != nil {
		return AddForm{}, "", fmt.Errorf("projectcapacity: reading the project: %w", err)
	}
	f := AddForm{Project: pr.name}
	if !rbac.Grants(p.ActiveRole, "project.assignSchool") {
		return f, noPermission, nil
	}
	if program, err := s.IsProgram(ctx, pr.id); err != nil {
		return f, "", err
	} else if program {
		f.Closed, f.Program = programForm(pr.name), true
		return f, "", nil
	}
	places, err := s.placesFor(ctx, consumingStaffID(p), []enrolmentProject{{id: pr.id, name: pr.name}})
	if err != nil {
		return f, "", err
	}
	if held := places.held[pr.id]; held != nil {
		f.Held, f.Maximum, f.Assigned = true, held.maximum, held.assigned
	}
	f.Block = capacityBlock(pr.name, places.held[pr.id], places.managed[pr.id], places.team[pr.id])
	if !slices.Contains(rules.OpenStatuses, pr.status) {
		f.Closed = pr.name + " is " + strings.ToLower(statusLabel(pr.status)) + " — it is not accepting new schools."
	}
	if f.Block != "" || f.Closed != "" {
		return f, "", nil
	}
	args := []any{pr.id, rules.OpenStatuses}
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	f.Schools, err = s.offers(ctx, schooldirectory.ReadScope(scope, arg)+`
  AND NOT EXISTS (SELECT 1 FROM project_school_assignment a WHERE a.project_id = $1 AND a.school_id = s.id)`, "sc.name, s.name", args)
	return f, "", err
}

// OwnSchools is the page's own form's schools: the reader's direct
// portfolio, by name, enrolled here or not.
func (s *Service) OwnSchools(ctx context.Context, scope schooldirectory.Scope) ([]Offer, error) {
	args := []any{"", rules.OpenStatuses}
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	return s.offers(ctx, "$1 = '' AND "+schooldirectory.DirectPortfolio(scope, arg), "s.name", args)
}

func (s *Service) offers(ctx context.Context, where, order string, args []any) ([]Offer, error) {
	rows, err := s.db.Query(ctx, `SELECT s.id, COALESCE(s.school_id, ''), s.name, COALESCE(s.school_type, ''), COALESCE(sc.name, ''),
  (SELECT count(*) FROM project_school_assignment pa JOIN project pr ON pr.id = pa.project_id
    WHERE pa.school_id = s.id AND pr.deleted_at IS NULL AND pr.status = ANY($2))
FROM school s LEFT JOIN sub_county sc ON sc.id = s.sub_county_id
WHERE `+where+` ORDER BY `+order+fmt.Sprintf(` LIMIT %d`, offeredSchools), args...)
	if err != nil {
		return nil, fmt.Errorf("projectcapacity: reading the schools to offer: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Offer, error) {
		var o Offer
		err := row.Scan(&o.ID, &o.Code, &o.Name, &o.Type, &o.SubCounty, &o.Projects)
		o.Type = schoolTypeLabel(o.Type)
		return o, err
	})
	if err != nil {
		return nil, fmt.Errorf("projectcapacity: reading a school to offer: %w", err)
	}
	return out, nil
}

// AddSchools is project_bulk_assign_drawer_view's save: what it did, or why
// the whole selection was refused.
func (s *Service) AddSchools(ctx context.Context, p auth.Principal, projectID string, ids []string, reason string,
	origin activities.Origin) (said, refusal string, err error) {
	if !rbac.Grants(p.ActiveRole, "project.assignSchool") {
		return "", noPermission, nil
	}
	pr, err := s.readEnrolProject(ctx, projectID)
	if err != nil {
		return "", "", fmt.Errorf("projectcapacity: reading the project: %w", err)
	}
	if !slices.Contains(rules.OpenStatuses, pr.status) {
		return "", pr.name + " is " + strings.ToLower(statusLabel(pr.status)) + " — no new schools can be added to it.", nil
	}
	if len(ids) == 0 {
		return "", "Tick the schools to add first.", nil
	}
	if program, err := s.IsProgram(ctx, pr.id); err != nil || program {
		return "", programForm(pr.name), err
	}
	schools, err := s.enrollable(ctx, p, ids, "s.name")
	if err != nil {
		return "", "", err
	}
	fresh, duplicates := []enrolSchool{}, 0
	for _, sc := range schools {
		already, err := s.enrolled(ctx, pr.id, sc.id)
		if err != nil {
			return "", "", err
		}
		if already {
			duplicates++
			continue
		}
		fresh = append(fresh, sc)
	}
	if refusal, err := s.selectionFits(ctx, p, pr, fresh); err != nil || refusal != "" {
		return "", refusal, err
	}
	added, refused := 0, []string{}
	for _, sc := range fresh {
		why, err := s.join(ctx, p, pr, sc, strings.TrimSpace(reason), origin)
		if err != nil {
			return "", "", err
		}
		if why != "" {
			refused = append(refused, sc.name+": "+why)
			continue
		}
		added++
	}
	said = addedMessage(pr.name, added, duplicates, refused)
	if added == 0 {
		return "", said, nil
	}
	return said, "", nil
}

func addedMessage(project string, added, duplicates int, refused []string) string {
	said := fmt.Sprintf("Added %d school(s) to %s.", added, project)
	if duplicates > 0 {
		said += fmt.Sprintf(" %d already in the cohort.", duplicates)
	}
	if n := len(refused); n > 0 {
		more := ""
		if n > 3 {
			more = fmt.Sprintf(" and %d more", n-3)
		}
		said += fmt.Sprintf(" Skipped %d: %s%s.", n, strings.Join(refused[:min(3, n)], "; "), more)
	}
	return said
}

// ── Withdrawing schools ─────────────────────────────────────────────────────

// Enrolment is one school's place in a project.
type Enrolment struct{ ID, SchoolID, AssignedStaff, AssignedBy string }

// Leaving is whether a reader may take an enrolment out now: Mine when it is
// theirs to withdraw, and Block why its work keeps it in.
type Leaving struct {
	Mine  bool
	Block *Block
}

// Can is whether its box can be ticked.
func (l Leaving) Can() bool { return l.Mine && l.Block == nil }

// Reason is why its box is greyed, or "".
func (l Leaving) Reason() string {
	switch {
	case l.Can():
		return ""
	case l.Mine:
		return l.Block.Title
	}
	return "Only the officer who added it, or the Project Coordinator, can withdraw it"
}

// MarkLeaving is mark_withdrawable: each enrolment's state, by its id.
func (s *Service) MarkLeaving(ctx context.Context, p auth.Principal, projectID string, list []Enrolment) (map[string]Leaving, error) {
	out := make(map[string]Leaving, len(list))
	if len(list) == 0 {
		return out, nil
	}
	directs, err := s.directsProject(ctx, p, projectID)
	if err != nil {
		return nil, err
	}
	schools := make([]string, len(list))
	for i, e := range list {
		schools[i] = e.SchoolID
	}
	stages := map[string][]string{}
	rows, err := s.db.Query(ctx, `SELECT school_id, COALESCE(status, ''), COALESCE(evidence_status, '') FROM activity
 WHERE project_id = $1 AND school_id = ANY($2) AND deleted_at IS NULL`, projectID, schools)
	if err != nil {
		return nil, fmt.Errorf("projectcapacity: reading the schools' project work: %w", err)
	}
	var school, status, evidence string
	if _, err := pgx.ForEachRow(rows, []any{&school, &status, &evidence}, func() error {
		stages[school] = append(stages[school], stageOf(status, evidence))
		return nil
	}); err != nil {
		return nil, fmt.Errorf("projectcapacity: reading a piece of project work: %w", err)
	}
	rows, err = s.db.Query(ctx, `SELECT DISTINCT school_id FROM partner_assignment
 WHERE project_id = $1 AND school_id = ANY($2) AND status IS DISTINCT FROM $3`, projectID, schools, rules.PartnerReturnedStatus)
	if err != nil {
		return nil, fmt.Errorf("projectcapacity: reading the schools' partner work: %w", err)
	}
	handed, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("projectcapacity: reading a school's partner work: %w", err)
	}
	for _, e := range list {
		out[e.ID] = Leaving{Mine: directs || enrolmentHolders{e.AssignedStaff, e.AssignedBy}.heldBy(p),
			Block: blockFor(stages[e.SchoolID], slices.Contains(handed, e.SchoolID))}
	}
	return out, nil
}

// withdrawalReason is withdrawal_reason_text, or why the reason is refused.
func withdrawalReason(code, other string) (reason, refusal string) {
	for _, r := range rules.WithdrawalReasons {
		if r[0] != code {
			continue
		}
		if code != "other" {
			return r[1], ""
		}
		if other = strings.TrimSpace(other); other == "" {
			return "", "Say why the school is being withdrawn."
		}
		return "Other: " + other, ""
	}
	return "", "Choose a reason for withdrawing the school."
}

const goneEnrolment = "This school is not enrolled in the project."

// WithdrawSchool is project_withdraw_school_view's save, for one enrolment.
func (s *Service) WithdrawSchool(ctx context.Context, p auth.Principal, enrolmentID, code, other string,
	origin activities.Origin) (said, refusal string, err error) {
	school, project, refusal, err := s.withdraw(ctx, p, enrolmentID, code, other, origin)
	if err != nil || refusal != "" {
		return "", refusal, err
	}
	return school + " withdrawn from " + project + ".", "", nil
}

// WithdrawSchools is project_bulk_withdraw_view's save: the schools ticked
// that can leave, each on its own, one refused leaving the others withdrawn.
func (s *Service) WithdrawSchools(ctx context.Context, p auth.Principal, projectID, project string, list []Enrolment,
	code, other string, origin activities.Origin) (said, refusal string, err error) {
	leaving, err := s.MarkLeaving(ctx, p, projectID, list)
	if err != nil {
		return "", "", err
	}
	list = slices.DeleteFunc(slices.Clone(list), func(e Enrolment) bool { return !leaving[e.ID].Can() })
	switch {
	case len(list) == 0:
		return "", "Tick the schools to withdraw first.", nil
	case len(list) > maxWithdrawals:
		return "", fmt.Sprintf("Withdraw at most %d schools at a time.", maxWithdrawals), nil
	case code == "" && strings.TrimSpace(other) == "":
		return "", "Give a reason for withdrawing the schools.", nil
	}
	if _, refusal := withdrawalReason(code, other); refusal != "" {
		return "", refusal, nil
	}
	done, left := 0, []string{}
	for _, e := range list {
		school, _, why, err := s.withdraw(ctx, p, e.ID, code, other, origin)
		if err != nil {
			return "", "", err
		}
		if why == "" {
			done++
			continue
		}
		if school == "" {
			school = "a school"
		}
		left = append(left, school+" ("+why+")")
	}
	plural := "s"
	if done == 1 {
		plural = ""
	}
	said = fmt.Sprintf("%d school%s withdrawn from %s.", done, plural, project)
	if len(left) > 0 {
		said += " Not withdrawn: " + strings.Join(left, "; ")
	}
	if done == 0 {
		return "", said, nil
	}
	return said, "", nil
}

// withdraw is remove_school: who may, the reason and the block, then the
// history, the audit row and the enrolment's removal, together or not at all.
func (s *Service) withdraw(ctx context.Context, p auth.Principal, enrolmentID, code, other string, origin activities.Origin) (school, project, refusal string, err error) {
	if s.saves == nil {
		return "", "", "", errors.New("projectcapacity: no saves")
	}
	tx, err := s.saves.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return "", "", "", fmt.Errorf("projectcapacity: opening the withdrawal: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if school, project, refusal, err = s.WithdrawIn(ctx, tx, p, enrolmentID, code, other, origin); err != nil || refusal != "" {
		return school, project, refusal, err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", "", "", fmt.Errorf("projectcapacity: committing the withdrawal: %w", err)
	}
	return school, project, "", nil
}

// WithdrawIn is withdraw in a save's own transaction.
func (s *Service) WithdrawIn(ctx context.Context, tx pgx.Tx, p auth.Principal, enrolmentID, code, other string, origin activities.Origin) (school, project, refusal string, err error) {
	var projectID, schoolID, staffName string
	var holders enrolmentHolders
	var joined time.Time
	err = s.db.QueryRow(ctx, `SELECT a.project_id, a.school_id, COALESCE(a.assigned_staff_id, ''), COALESCE(a.assigned_by, ''), a.created_at,
  sc.name, pr.name, COALESCE(u.name, '')
FROM project_school_assignment a JOIN project pr ON pr.id = a.project_id JOIN school sc ON sc.id = a.school_id
LEFT JOIN staff_profile sp ON sp.id = a.assigned_staff_id LEFT JOIN "user" u ON u.id = sp.user_id
WHERE a.id = $1 AND pr.deleted_at IS NULL`, enrolmentID).Scan(&projectID, &schoolID, &holders.assignedStaff, &holders.assignedBy, &joined,
		&school, &project, &staffName)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", goneEnrolment, nil
	}
	if err != nil {
		return "", "", "", fmt.Errorf("projectcapacity: reading the enrolment: %w", err)
	}
	if !holders.heldBy(p) {
		directs, err := s.directsProject(ctx, p, projectID)
		if err != nil {
			return "", "", "", err
		}
		if !directs {
			return school, project, "Only the staff member who added this school, or the project's Project Coordinator, can withdraw it.", nil
		}
	}
	reason, refusal := withdrawalReason(code, other)
	if refusal != "" {
		return school, project, refusal, nil
	}
	block, err := s.withdrawalBlock(ctx, projectID, schoolID)
	if err != nil {
		return "", "", "", err
	}
	if block != nil {
		return school, project, block.Title + ". " + block.Message, nil
	}
	now := s.now()
	var answer string
	if err := tx.QueryRow(ctx, `SELECT gateway_project_profile.withdraw($1, $2, $3, $4, $5, $6)`,
		enrolmentID, cuid.New(), p.UserID, reason, code, now).Scan(&answer); err != nil {
		return "", "", "", fmt.Errorf("projectcapacity: withdrawing: %w", err)
	}
	switch answer {
	case "ok":
	case "gone":
		return school, project, goneEnrolment, nil
	default:
		return school, project, "This school's project work has just begun, so it can no longer be withdrawn.", nil
	}
	if _, err := audit.Append(ctx, tx, audit.Entry{
		Action: "project.school_withdrawn", SubjectKind: audit.Text("School"), SubjectID: audit.Text(schoolID),
		ActorID: audit.Text(p.UserID), ActorRole: audit.Text(p.ActiveRole), Success: true, Reason: audit.Text(reason),
		IPAddress: audit.Text(origin.IP), UserAgent: audit.Text(origin.UserAgent), CorrelationID: audit.Text(origin.CorrelationID),
		Payload: map[string]any{
			"projectId": projectID, "project": project, "school": school, "staffId": nilIfEmpty(holders.assignedStaff),
			"staff": nilIfEmpty(staffName), "assignedAt": pythonISO(joined),
			"previous": map[string]any{"projectId": projectID, "enrolled": true},
			"new":      map[string]any{"projectId": projectID, "enrolled": false},
		},
	}, now); err != nil {
		return "", "", "", fmt.Errorf("projectcapacity: auditing the withdrawal: %w", err)
	}
	return school, project, "", nil
}

// pythonISO is datetime.isoformat() of an aware UTC time.
func pythonISO(t time.Time) string {
	t = t.UTC()
	if t.Nanosecond()/int(time.Microsecond) == 0 {
		return t.Format("2006-01-02T15:04:05") + "+00:00"
	}
	return t.Format("2006-01-02T15:04:05.000000") + "+00:00"
}

// BlockIn is the reason a school cannot leave a project now, read through
// another save's transaction; empty when it can.
func BlockIn(ctx context.Context, q schooldirectory.Querier, projectID, schoolID string) (string, error) {
	block, err := (&Service{db: q}).withdrawalBlock(ctx, projectID, schoolID)
	if err != nil || block == nil {
		return "", err
	}
	return block.Title + ". " + block.Message, nil
}

// PythonISO is a moment as datetime.isoformat writes it.
func PythonISO(t time.Time) string { return pythonISO(t) }
