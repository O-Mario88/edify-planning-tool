package todos

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// The builders of a field officer's queue, by the queue's own name for each
// (todo_service._get_todos and MODULE_TODO_BUILDERS). Each says, above it,
// which function it ports. A builder whose records Go does not read yet is a
// guard: it answers errPassOn when the reader has any, so the existing
// application builds the page; otherwise it has nothing to add, as the
// builder would not.
func init() {
	for name, build := range map[string]func(context.Context, *Service, *reader) ([]todo, error){
		"_activity_todos":                                   activityTodos,
		"_school_action_todos":                              schoolActionTodos,
		"_visit_request_todos":                              visitRequestTodos,
		"_partner_delay_todos":                              partnerDelayTodos,
		"_partner_assignment_todos":                         partnerAssignmentTodos,
		"_project_ssa_todos":                                projectSSATodos,
		"_extra_work_todos":                                 extraWorkTodos,
		"_returned_assignment_todos":                        returnedAssignmentTodos,
		"_fund_request_todos":                               fundRequestTodos,
		"_school_quality_todos":                             schoolQualityTodos,
		"_route_todos":                                      routeTodos,
		"_my_target_todos":                                  myTargetTodos,
		"_core_school_todos":                                coreSchoolTodos,
		"_pd_todos":                                         pdTodos,
		"_field_debrief_todos":                              fieldDebriefTodos,
		"_business_transformation_todos":                    byRole(loanVerificationTodos, loanTodosIA),
		"apps.staff_activity.todos:follow_up_todos":         followUpTodos,
		"apps.cce_leadership.todos:coaching_todos":          coachingTodos,
		"apps.cce_leadership.guidance_todos:guidance_todos": guidanceTodos,
		"apps.ssa.collection_todos:collection_todos":        byRole(cdOr(directorSSATodos, returnedSSATodos), collectionIA),
		"apps.impact.evidence_todos:evidence_todos":         byRole(cdOr(evidenceTodosIA, evidenceTodos), evidenceTodosIA),
		"apps.planning.fy_todos:fy_planning_todos":          fyPlanningTodos,
		"apps.clusters.followups:attendance_todos":          attendanceTodos,
		"_rvp_todos":                                        rvpTodos,
		"_strategy_note_todos":                              strategyNoteTodos,
		"_cd_analytics_todos":                               cdAnalyticsTodos,
	} {
		register(name, build)
	}
}

// Shapes of the links rows carry (rules.OpenLinks).
func idShape(url, id string) string { return strings.Replace(url, "/"+id, "/{id}", 1) }

// pyStr is str() of a value that may be None.
func pyStr(s *string) string {
	if s == nil {
		return "None"
	}
	return *s
}

func dateOf(t time.Time) *time.Time {
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	return &d
}

func fmtDayMon(t time.Time) string {
	return t.Format("2 Jan")
}

func plural(n int, word string) string {
	if n == 1 {
		return strconv.Itoa(n) + " " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}

// exists answers whether a statement finds a row.
func (s *Service) exists(ctx context.Context, sql string, args ...any) (bool, error) {
	var found bool
	if err := s.db.QueryRow(ctx, "SELECT EXISTS ("+sql+")", args...).Scan(&found); err != nil {
		return false, err
	}
	return found, nil
}

func passOnIf(found bool, err error) ([]todo, error) {
	if err != nil {
		return nil, err
	}
	if found {
		return nil, errPassOn
	}
	return nil, nil
}

// activityTodos is _activity_todos: the reader's live activities this year
// (responsible, or monitoring partner delivery), at most 120, newest first,
// each with its next action when that is the reader's to take or wait on.
func activityTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if len(r.owners) == 0 && len(r.partners) == 0 {
		return nil, nil
	}
	partners := r.partners
	if partners == nil {
		partners = []string{}
	}
	rows, err := s.db.Query(ctx, `
SELECT a.id, a.status, COALESCE(a.delivery_type, ''), COALESCE(a.evidence_status, ''), a.planned_date,
  COALESCE(a.salesforce_activity_id, ''), a.activity_type, COALESCE(a.teachers_attended, 0), COALESCE(a.leaders_attended, 0),
  COALESCE(a.ia_verification_status, ''), COALESCE(a.payment_status, ''), a.school_id IS NOT NULL, s.name,
  COALESCE(s.current_fy_ssa_status, ''), a.cluster_id IS NOT NULL, c.name
FROM activity a LEFT OUTER JOIN school s ON s.id = a.school_id LEFT OUTER JOIN cluster c ON c.id = a.cluster_id
WHERE a.deleted_at IS NULL AND a.fy = $1
  AND (a.responsible_staff_id = ANY($2) OR (a.monitored_by_staff_id = ANY($2) AND a.delivery_type = 'partner')
       OR a.assigned_partner_id = ANY($4))
  AND NOT (a.status = ANY($3))
ORDER BY a.created_at DESC LIMIT 120`, r.fy, r.owners, rules.ActivitySettledStatuses, partners)
	if err != nil {
		return nil, err
	}
	type found struct {
		a                   activity
		hasCluster          bool
		schoolName, cluster *string
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (found, error) {
		var f found
		var planned *time.Time
		err := row.Scan(&f.a.ID, &f.a.Status, &f.a.DeliveryType, &f.a.EvidenceStatus, &planned, &f.a.SalesforceID,
			&f.a.ActivityType, &f.a.Teachers, &f.a.Leaders, &f.a.IAVerification, &f.a.Payment, &f.a.HasSchool,
			&f.schoolName, &f.a.SchoolSSAStatus, &f.hasCluster, &f.cluster)
		if planned != nil {
			f.a.PlannedDate = dateOf(*planned)
		}
		return f, err
	})
	if err != nil || len(list) == 0 {
		return nil, err
	}
	ids := make([]string, len(list))
	for i, f := range list {
		ids[i] = f.a.ID
	}
	advances, err := s.advances(ctx, ids)
	if err != nil {
		return nil, err
	}
	var out []todo
	for _, f := range list {
		a := f.a
		a.Advances = advances[a.ID]
		na := computeNextAction(a, r.today)
		actionable := contains(rules.Actionable, na.Action)
		if !actionable && !contains(rules.Waiting, na.Action) {
			continue
		}
		meta, ok := rules.ActionMeta[na.Action]
		if !ok {
			meta = [2]string{"Execution", "View"}
		}
		where := "—"
		switch {
		case a.HasSchool:
			where = pyStr(f.schoolName)
		case f.hasCluster:
			where = pyStr(f.cluster)
		}
		key, label, tone := actStatus(a, na.Action, r.today)
		out = append(out, withDue(todo{ID: "act-" + a.ID, Title: na.Text, Category: meta[0], Priority: actPriority(a, na.Action, r.today),
			StatusKey: key, StatusLabel: label, StatusTone: tone, Actionable: actionable,
			Linked: where + " · " + typeLabel(a.ActivityType), ActionLabel: meta[1], ActionURL: na.URL,
			Shape: idShape(na.URL, a.ID), Due: a.PlannedDate, Description: na.Description + " — " + where}, r.today))
	}
	return out, nil
}

// advances are each activity's advance requests, cost line by cost line, as
// the prefetch schedule_cost_lines__advance_requests reads them: the lines
// in the order they come back, each line's advances newest first.
func (s *Service) advances(ctx context.Context, activityIDs []string) (map[string][]advance, error) {
	rows, err := s.db.Query(ctx, `SELECT id, activity_id FROM activity_schedule_cost_line WHERE activity_id = ANY($1)`, activityIDs)
	if err != nil {
		return nil, err
	}
	type line struct{ id, activity string }
	lines, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (line, error) {
		var l line
		return l, row.Scan(&l.id, &l.activity)
	})
	if err != nil || len(lines) == 0 {
		return nil, err
	}
	lineIDs := make([]string, len(lines))
	for i, l := range lines {
		lineIDs[i] = l.id
	}
	rows, err = s.db.Query(ctx, `
SELECT budget_line_id, status, reimbursement_receipt_confirmed_at IS NOT NULL, COALESCE(accountability_netsuite_id, '') <> ''
FROM advance_request WHERE budget_line_id = ANY($1) ORDER BY created_at DESC`, lineIDs)
	if err != nil {
		return nil, err
	}
	byLine := map[string][]advance{}
	for rows.Next() {
		var lineID string
		var a advance
		if err := rows.Scan(&lineID, &a.Status, &a.ReceiptConfirmed, &a.NetSuite); err != nil {
			rows.Close()
			return nil, err
		}
		byLine[lineID] = append(byLine[lineID], a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := map[string][]advance{}
	for _, l := range lines {
		out[l.activity] = append(out[l.activity], byLine[l.id]...)
	}
	return out, nil
}

// schoolActionGuard stands for _school_action_todos: a school action handed
// to the reader opens the route recorded with it, which Go cannot gate yet.
func schoolActionGuard(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	return passOnIf(s.exists(ctx, `SELECT 1 FROM team_action WHERE recipient_id = $1 AND state = ANY($2)`,
		r.p.UserID, rules.TeamActionActiveStates))
}

// visitRequestTodos is _visit_request_todos: visits into the reader's
// portfolio waiting for their yes, oldest planned date first, at most ten.
func visitRequestTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if len(r.owners) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, `
SELECT a.id, a.planned_date, a.school_id IS NOT NULL, s.name,
       COALESCE(u_direct.name, u_staff.name, '')
FROM activity a
LEFT OUTER JOIN school s ON s.id = a.school_id
LEFT OUTER JOIN "user" u_direct ON u_direct.id = a.responsible_staff_id
LEFT OUTER JOIN staff_profile sp ON sp.id = a.responsible_staff_id
LEFT OUTER JOIN "user" u_staff ON u_staff.id = sp.user_id
WHERE a.deleted_at IS NULL AND a.status = $1 AND a.approval_owner_id = ANY($2)
ORDER BY a.planned_date ASC NULLS LAST, a.created_at ASC
LIMIT 10`, rules.VisitRequestAwaiting, r.owners)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (todo, error) {
		var id, requester string
		var planned *time.Time
		var hasSchool bool
		var schoolName *string
		err := row.Scan(&id, &planned, &hasSchool, &schoolName, &requester)
		where := "your school"
		if hasSchool && schoolName != nil && *schoolName != "" {
			where = *schoolName
		}
		if requester == "" {
			requester = "A staff member"
		}
		when := "a date to confirm"
		var due *time.Time
		if planned != nil {
			when = fmtDayMon(*planned)
			due = dateOf(*planned)
		}
		return todo{
			ID: "visitreq-" + id, Title: "Decide on Visit Request",
			Description: fmt.Sprintf("%s asks to visit %s on %s", requester, where, when),
			Described:   true,
			Category:    "Execution", Priority: "high",
			StatusKey: "waiting_me", StatusLabel: "Waiting on Me", StatusTone: "info",
			DueLabel: when, DueTone: "neutral",
			Linked: where + " · visit request", ActionLabel: "Decide",
			ActionURL: "/planning/visit-requests", Shape: "/planning/visit-requests",
			Actionable: true, Due: due,
		}, err
	})
}

// partnerDelayTodos is _partner_delay_todos: partner work the reader
// monitors that is past its date and not yet handed in, at most ten.
func partnerDelayTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if len(r.owners) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, `
SELECT a.id, a.planned_date, a.school_id IS NOT NULL, s.name
FROM activity a LEFT OUTER JOIN school s ON s.id = a.school_id
WHERE a.deleted_at IS NULL AND a.delivery_type = 'partner' AND a.monitored_by_staff_id = ANY($1) AND a.planned_date < $2
  AND NOT (a.status = ANY($3))
ORDER BY a.created_at DESC LIMIT 10`, r.owners, r.today, rules.PartnerDelaySettledStatuses)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (todo, error) {
		var id string
		var planned time.Time
		var hasSchool bool
		var name *string
		err := row.Scan(&id, &planned, &hasSchool, &name)
		where := "the field"
		if hasSchool {
			where = pyStr(name)
		}
		return todo{ID: "pdelay-" + id, Title: "Chase Partner Delivery", Category: "Partner", Priority: "high", StatusKey: "overdue",
			StatusLabel: "Overdue", StatusTone: "danger", DueLabel: "Overdue", DueTone: "danger",
			Actionable: true, Linked: where + " · partner", ActionLabel: "Open", ActionURL: "/my-plan/" + id,
			Shape: "/my-plan/{id}", Due: dateOf(planned)}, err
	})
}

// projectSSATodos is _project_ssa_todos: schools the reader enrolled in a
// project with no baseline, and follow-ups whose window has opened.
func projectSSATodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if r.p.UserID == "" {
		return nil, nil
	}
	var out []todo
	for _, q := range []struct {
		key, where, title, status, tone string
		args                            []any
	}{
		{"psa-baseline-", `psa.assigned_by = $1 AND psa.baseline_score IS NULL`, "Collect Current FY SSA", "Current FY SSA missing", "danger", []any{r.p.UserID}},
		{"psa-followup-", `psa.assigned_by = $1 AND psa.impact_classification = $2 AND psa.follow_up_due_on <= $3 AND psa.follow_up_ssa_id IS NULL`,
			"Complete Follow-Up SSA", "Follow-up due", "warning", []any{r.p.UserID, rules.ProjectNotYetMeasurable, r.today}},
	} {
		rows, err := s.db.Query(ctx, `
SELECT psa.id, psa.school_id, s.name, p.name
FROM project_school_assignment psa INNER JOIN project p ON p.id = psa.project_id INNER JOIN school s ON s.id = psa.school_id
WHERE `+q.where+` LIMIT 20`, q.args...)
		if err != nil {
			return nil, err
		}
		got, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (todo, error) {
			var id, schoolID string
			var school, project *string
			err := row.Scan(&id, &schoolID, &school, &project)
			return withDue(todo{ID: q.key + id, Title: q.title, Category: "Special Project", Priority: "high", StatusKey: "open", Actionable: true,
				StatusLabel: q.status, StatusTone: q.tone,
				Linked: pyStr(school) + " · " + pyStr(project), ActionLabel: "Open school", ActionURL: "/schools/" + schoolID,
				Shape: "/schools/{id}", Due: &r.today}, r.today), err
		})
		if err != nil {
			return nil, err
		}
		out = append(out, got...)
	}
	return out, nil
}

// extraWorkTodos is _extra_work_todos: the reader's open extra work, what
// waits on their review, and what they assigned that is overdue.
func extraWorkTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if r.p.UserID == "" {
		return nil, nil
	}
	row := func(id string, due time.Time, status, title, label, priority, linked, word, tone string) todo {
		return withDue(todo{ID: "xw-" + id, Title: title, Category: "Extra Work", Priority: priority, StatusKey: status, Actionable: true,
			StatusLabel: word, StatusTone: tone,
			Linked: linked, ActionLabel: label, ActionURL: "/extra-work", Shape: "/extra-work", Due: dateOf(due)}, r.today)
	}
	var out []todo
	read := func(sql string, args []any, each func(id string, due time.Time, status, title, urgency string)) error {
		rows, err := s.db.Query(ctx, `SELECT id, due_date, status, title, urgency, EXISTS (SELECT 1 FROM org_structure.task t WHERE t.task_id = hr_extra_assignment.id)
 FROM hr_extra_assignment WHERE `+sql, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var due time.Time
			var id, status, title, urgency string
			var regional bool
			if err := rows.Scan(&id, &due, &status, &title, &urgency, &regional); err != nil {
				return err
			}
			n := len(out)
			each(id, due, status, title, urgency)
			if regional {
				// A task of the region has a page of its own.
				t := &out[n]
				t.Category, t.ActionURL, t.Shape = "Regional Task", "/regional/tasks/"+id, "/regional/tasks/{id}"
				t.Title = strings.NewReplacer("Extra Work", "Task", "Extra Assignment", "Task").Replace(t.Title)
			}
		}
		return rows.Err()
	}
	err := read(`assignee_id = $1 AND status = ANY($2) ORDER BY due_date ASC LIMIT 20`, []any{r.p.UserID, rules.ExtraOpenStatuses},
		func(id string, due time.Time, status, title, urgency string) {
			switch {
			case status == "returned":
				out = append(out, row(id, due, status, "Correct Returned Extra Work", "Correct", "high", title, "Returned", "danger"))
			case due.Before(r.today):
				out = append(out, row(id, due, status, "Resolve Overdue Extra Work", "Complete", "high", title, "Overdue", "danger"))
			default:
				priority := "high"
				if urgency == "normal" {
					priority = "medium"
				}
				out = append(out, row(id, due, status, "Complete Extra Assignment", "Open", priority, title, extraStatusLabel(status), "neutral"))
			}
		})
	if err != nil {
		return nil, err
	}
	err = read(`reviewer_id = $1 AND status = 'submitted' ORDER BY submitted_at ASC LIMIT 20`, []any{r.p.UserID},
		func(id string, due time.Time, status, title, _ string) {
			out = append(out, row(id, due, status, "Review Extra Work", "Review", "high", title, "Submitted", "info"))
		})
	if err != nil {
		return nil, err
	}
	err = read(`assigner_id = $1 AND status = ANY($2) AND due_date < $3 ORDER BY due_date ASC LIMIT 10`,
		[]any{r.p.UserID, rules.ExtraOpenStatuses, r.today},
		func(id string, due time.Time, status, title, _ string) {
			out = append(out, row(id, due, status, "Chase Overdue Extra Work", "Follow up", "medium", title, "Overdue", "warning"))
		})
	if err != nil {
		return nil, err
	}
	more, err := regionTodos(ctx, s, r)
	if err != nil {
		return nil, err
	}
	asked, err := technologyTodos(ctx, s, r)
	return slices.Concat(out, more, asked), err
}

// returnedAssignmentTodos is _returned_assignment_todos: partner work handed
// back to the reader and not yet decided, newest return first, at most ten.
func returnedAssignmentTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if len(r.owners) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, `
SELECT pa.id, pa.school_id IS NOT NULL, s.name, pa.cluster_id IS NOT NULL, c.name, p.name, pa.partner_id, pa.returned_at
FROM partner_assignment pa INNER JOIN partner p ON p.id = pa.partner_id
  LEFT OUTER JOIN school s ON s.id = pa.school_id LEFT OUTER JOIN cluster c ON c.id = pa.cluster_id
WHERE pa.status = $1 AND pa.assigning_staff_id = ANY($2) AND pa.resolved_at IS NULL
ORDER BY pa.returned_at DESC LIMIT 10`, rules.ReturnedToStaffStatus, r.owners)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (todo, error) {
		var hasSchool, hasCluster bool
		var school, cluster, partner *string
		var id, partnerID string
		var returned *time.Time
		err := row.Scan(&id, &hasSchool, &school, &hasCluster, &cluster, &partner, &partnerID, &returned)
		where := "an assignment"
		switch {
		case hasSchool:
			where = pyStr(school)
		case hasCluster:
			where = pyStr(cluster)
		}
		t := todo{ID: "pret-" + id, Title: "Resolve Returned Partner Assignment", Category: "Partner", Priority: "high", StatusKey: "returned",
			StatusLabel: "Returned to you", StatusTone: "warning",
			Actionable: true, Linked: where + " · " + pyStr(partner), ActionLabel: "Review",
			ActionURL: "/partner-oversight/?partner=" + partnerID + "&status=returned",
			Shape:     "/partner-oversight/?partner={id}&status=returned"}
		days := 0
		if returned != nil {
			day := localDate(*returned)
			t.Due = &day
			days = int(r.today.Sub(day).Hours() / 24)
		}
		t.DueLabel, t.DueTone = "Returned today", "warning"
		if days != 0 {
			t.DueLabel = "Waiting " + plural(days, "day")
		}
		if days >= 3 {
			t.DueTone = "danger"
		}
		return t, err
	})
}

// fundRequestTodos is _fund_request_todos: approver queues for Programme Leads
// and Country Directors plus the reader's own weekly requests to confirm or
// fix, returned monthly plans, and disbursed funds to confirm.
func fundRequestTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	var out []todo
	if status, approves := rules.WeeklyApproverStatus[r.role]; approves {
		approvals, err := leadApprovalsTodos(ctx, s, r, status)
		if err != nil {
			return nil, err
		}
		out = append(out, approvals...)
	}
	uid := r.p.UserID
	rows, err := s.db.Query(ctx, `SELECT id, status, week_start_date FROM weekly_fund_request
WHERE responsible_user = $1 AND status = ANY($2) ORDER BY week_start_date DESC LIMIT 10`,
		uid, append([]string{rules.WeeklyConfirmStatus}, rules.WeeklyReturnedStatuses...))
	if err != nil {
		return nil, err
	}
	got, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (todo, error) {
		var id, status string
		var week time.Time
		err := row.Scan(&id, &status, &week)
		t := todo{ID: "wfr-" + id, Title: "Confirm Fund Request", Category: "Finance", Priority: "high", StatusKey: "waiting_me",
			StatusLabel: "Waiting on Me", StatusTone: "info", DueLabel: "Today", DueTone: "warning", Actionable: true, Linked: "Weekly Fund Request · " + week.Format("Jan") + " " + strconv.Itoa(week.Day()),
			ActionLabel: "Open", ActionURL: "/fund-requests/weekly/" + id, Shape: "/fund-requests/weekly/{id}", Due: &r.today}
		if contains(rules.WeeklyReturnedStatuses, status) {
			t.Title, t.Priority, t.StatusKey = "Fix Fund Request", "critical", "returned"
			t.StatusLabel, t.StatusTone = "Returned", "danger"
		}
		return t, err
	})
	if err != nil {
		return nil, err
	}
	out = append(out, got...)
	monthly := func(key, sql, title, priority, status, label string, args ...any) error {
		word, tone := "Waiting on Me", "info"
		if status == "returned" {
			word, tone = "Returned", "danger"
		}
		rows, err := s.db.Query(ctx, `SELECT id, COALESCE(period_key, 'None') FROM fund_request WHERE `+sql, args...)
		if err != nil {
			return err
		}
		got, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (todo, error) {
			var id, period string
			err := row.Scan(&id, &period)
			return todo{ID: key + id, Title: title, Category: "Finance", Priority: priority, StatusKey: status, Actionable: true,
				StatusLabel: word, StatusTone: tone, DueLabel: "Today", DueTone: "warning",
				Linked: "Monthly Fund Plan · " + period, ActionLabel: label, ActionURL: "/fund-requests/weekly",
				Shape: "/fund-requests/weekly", Due: &r.today}, err
		})
		out = append(out, got...)
		return err
	}
	if err := monthly("frmonth-", `submitted_by_user_id = $1 AND period = 'monthly' AND status = ANY($2) ORDER BY reviewed_at DESC LIMIT 8`,
		"Fix Returned Fund Request", "critical", "returned", "Fix", uid, rules.MonthlyReturnedStatuses); err != nil {
		return nil, err
	}
	rows, err = s.db.Query(ctx, `SELECT id, week_start_date FROM weekly_fund_request
WHERE responsible_user = $1 AND status = 'disbursed' AND receipt_confirmed_at IS NULL ORDER BY disbursed_at DESC LIMIT 5`, uid)
	if err != nil {
		return nil, err
	}
	got, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (todo, error) {
		var id string
		var week time.Time
		err := row.Scan(&id, &week)
		return todo{ID: "wfrreceipt-" + id, Title: "Confirm Receipt of Funds", Category: "Finance", Priority: "high", StatusKey: "waiting_me",
			StatusLabel: "Waiting on Me", StatusTone: "info", DueLabel: "Today", DueTone: "warning",
			Actionable: true, Linked: "Weekly Fund Request · " + week.Format("02 Jan"), ActionLabel: "Confirm",
			ActionURL: "/fund-requests/weekly/" + id, Shape: "/fund-requests/weekly/{id}", Due: &r.today}, err
	})
	if err != nil {
		return nil, err
	}
	out = append(out, got...)
	if err := monthly("frreceipt-", `submitted_by_user_id = $1 AND period = 'monthly' AND status = 'disbursed' AND receipt_confirmed_at IS NULL
ORDER BY disbursed_at DESC LIMIT 5`, "Confirm Receipt of Funds", "high", "waiting_me", "Confirm", uid); err != nil {
		return nil, err
	}
	return out, nil
}

// schoolQualityTodos is _school_quality_todos: the reader's own operating
// schools (a lead's own only; anyone else's own, or their scope when they
// own none) with no contact, no cluster, or no SSA this year, eight of each.
func schoolQualityTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	ids := r.scope.OwnSchoolIDs
	if len(ids) == 0 && r.role != "Program Lead" {
		ids = r.scope.SchoolIDs
	}
	if len(ids) == 0 {
		return nil, nil
	}
	var out []todo
	for _, q := range []struct{ key, where, title, category, priority, label, url string }{
		{"contact", `(s.primary_contact_name IS NULL OR s.primary_contact_name = '')`, "Fix School Contact", "Data Quality", "low", "Fix", "/schools"},
		{"cluster", `s.cluster_status = 'unclustered'`, "Add School to Cluster", "Planning", "medium", "Cluster", "/clusters"},
		{"ssa", `s.cluster_status = 'clustered' AND s.current_fy_ssa_status = 'not_done'`, "Schedule SSA Visit", "SSA", "medium", "Schedule", "/planning"},
	} {
		rows, err := s.db.Query(ctx, `SELECT s.id, s.name FROM school s
WHERE s.deleted_at IS NULL AND s.id = ANY($1) AND s.operational_status = ANY($2) AND `+q.where+`
ORDER BY s.created_at DESC LIMIT 8`, ids, rules.OperatingStatuses)
		if err != nil {
			return nil, err
		}
		got, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (todo, error) {
			var id string
			var name *string
			err := row.Scan(&id, &name)
			return todo{ID: "sch-" + id + "-" + q.key, Description: pyStr(name), Described: true, Title: q.title, Category: q.category, Priority: q.priority, StatusKey: "waiting_me", Actionable: true,
				StatusLabel: "Waiting on Me", StatusTone: "info", DueLabel: "—", DueTone: "neutral",
				Linked: pyStr(name), ActionLabel: q.label, ActionURL: q.url, Shape: q.url}, err
		})
		if err != nil {
			return nil, err
		}
		out = append(out, got...)
	}
	return out, nil
}

// routeTodos is _route_todos: the reader's coming visit days whose route
// reads weak location data, and the first that is not feasible.
func routeTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if r.role != "CCEO" && r.role != "Program Lead" {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, `SELECT visit_date, COALESCE(confidence, ''), COALESCE(feasible, false), COALESCE(status, '')
FROM daily_visit_route_batch WHERE responsible_user = $1 AND visit_date >= $2 ORDER BY visit_date ASC LIMIT 10`, r.p.UserID, r.today)
	if err != nil {
		return nil, err
	}
	type batch struct {
		day                time.Time
		confidence, status string
		feasible           bool
	}
	batches, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (batch, error) {
		var b batch
		return b, row.Scan(&b.day, &b.confidence, &b.feasible, &b.status)
	})
	if err != nil {
		return nil, err
	}
	var out []todo
	for _, b := range batches {
		if b.confidence == "low" || b.confidence == "needs_cleanup" {
			out = append(out, todo{ID: "route-fix-location", Title: "Fix school location / coordinates", Category: "Data Quality", Priority: "medium",
				StatusKey: "waiting_me", StatusLabel: "Waiting on Me", StatusTone: "info", DueLabel: "—", DueTone: "neutral",
				Actionable: true, Linked: "Route Intelligence", ActionLabel: "Review Schools",
				ActionURL: "/my-plan", Shape: "/my-plan", Due: &r.today})
			break
		}
	}
	for _, b := range batches {
		if !b.feasible || b.status == "not_feasible" || b.status == "blocked" {
			out = append(out, todo{ID: "route-infeasible-" + b.day.Format("2006-01-02"), Title: "Rework route plan — day overloaded", Category: "Planning", Priority: "high",
				StatusKey: "waiting_me", StatusLabel: "Waiting on Me", StatusTone: "warning",
				DueLabel: b.day.Format("02 Jan"), DueTone: "warning", Actionable: true, Linked: "Route Intelligence", ActionLabel: "Open My Plan",
				ActionURL: "/my-plan", Shape: "/my-plan", Due: dateOf(b.day)})
			break
		}
	}
	return out, nil
}

// myTargetGuard stands for _my_target_todos, whose focus list is drawn from
// the reader's agreed priorities or legacy monthly targets: with neither it
// is empty (and the achievement rebuild it runs first writes nothing that
// the list reads).
func myTargetGuard(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	found, err := s.exists(ctx, `SELECT 1 FROM hr_performance_review WHERE staff_id = $1 AND review_type = $2 AND NOT (stage = ANY($3))
UNION ALL SELECT 1 FROM monthly_personal_target WHERE user_id = $4 AND target > 0`,
		r.p.StaffProfileID, rules.TargetReviewType, rules.TargetReviewStagesNotAgreed, r.p.UserID)
	return passOnIf(found, err)
}

// pdGuard stands for _pd_todos: any Professional Development request.
func pdGuard(ctx context.Context, s *Service, _ *reader) ([]todo, error) {
	return passOnIf(s.exists(ctx, `SELECT 1 FROM pd_request`))
}

// fieldDebriefGuard stands for _field_debrief_todos: any live debrief, or a
// debrief action the reader owns.
func fieldDebriefGuard(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	return passOnIf(s.exists(ctx, `SELECT 1 FROM daily_debrief WHERE deleted_at IS NULL
UNION ALL SELECT 1 FROM daily_debrief_action WHERE owner_user_id = $1`, r.p.UserID))
}

// followUpGuard stands for follow_up_todos: a Staff Activity follow-up sent
// to the reader or by them (whose listing also resolves those the record
// shows were met, a write Go does not make).
func followUpGuard(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	return passOnIf(s.exists(ctx, `SELECT 1 FROM staff_usage_follow_up WHERE assignee_id = $1 OR created_by_id = $1`, r.p.UserID))
}

var coachingKindLabels = map[string]string{
	"one_to_one":           "Monthly one-to-one",
	"field_observation":    "School visit observation",
	"training_observation": "Training observation",
	"performance_checkin":  "Performance check-in",
	"debrief_feedback":     "Field debrief feedback",
	"recognition":          "Recognition",
	"regional_feedback":    "Regional Lead feedback passed on",
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// officerCoachingTodos is coaching_todos._officer_todos: shared coaching
// records addressed to this CCEO and not yet acknowledged, at most eight.
func officerCoachingTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	rows, err := s.db.Query(ctx, `
SELECT c.id, COALESCE(c.subject, ''), COALESCE(c.kind, ''), COALESCE(u.name, '')
FROM cce_cceo_coaching c
LEFT OUTER JOIN "user" u ON u.id = c.author_id
WHERE c.shared_at IS NOT NULL AND c.acknowledged_at IS NULL
  AND (c.cceo_user_id = $1 OR ($2 <> '' AND c.cceo_staff_id = $2))
ORDER BY c.shared_at ASC, c.created_at ASC
LIMIT 8`, r.p.UserID, r.p.StaffProfileID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (todo, error) {
		var id, subject, kind, lead string
		err := row.Scan(&id, &subject, &kind, &lead)
		if lead == "" {
			lead = "your Programme Lead"
		}
		linked := coachingKindLabels[kind]
		if linked == "" {
			linked = "Coaching"
		}
		return todo{
			ID: "coaching-acknowledge-" + id, Title: "Acknowledge coaching from " + lead,
			Description: truncateRunes(subject, 180), Described: true,
			Category: "Coaching", Priority: "high",
			StatusKey: "waiting_me", StatusLabel: "Waiting on Me", StatusTone: "warning",
			DueLabel: "—", DueTone: "neutral",
			Linked: linked, ActionLabel: "Acknowledge",
			ActionURL: "/my-coaching?open=" + id, Shape: "/my-coaching?open={id}",
			Actionable: true, Due: &r.today,
		}, err
	})
}

// officerGuidanceTodos is guidance_todos._officer_todos: issued, active
// guidance receipts for this CCEO not yet acknowledged, at most eight.
func officerGuidanceTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	rows, err := s.db.Query(ctx, `
SELECT rec.id, g.id, COALESCE(g.title, ''), g.review_on, COALESCE(u.name, '')
FROM cce_team_guidance_receipt rec
INNER JOIN cce_team_guidance g ON g.id = rec.guidance_id
LEFT OUTER JOIN "user" u ON u.id = g.author_id
WHERE rec.acknowledged_at IS NULL
  AND g.issued_at IS NOT NULL AND g.withdrawn_at IS NULL
  AND (rec.recipient_user_id = $1 OR ($2 <> '' AND rec.recipient_staff_id = $2))
ORDER BY g.issued_at ASC, rec.created_at ASC
LIMIT 8`, r.p.UserID, r.p.StaffProfileID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (todo, error) {
		var receiptID, guidanceID, title, lead string
		var reviewOn *time.Time
		err := row.Scan(&receiptID, &guidanceID, &title, &reviewOn, &lead)
		if lead == "" {
			lead = "your Programme Lead"
		}
		overdue := reviewOn != nil && dateOf(*reviewOn).Before(r.today)
		statusKey, statusLabel, statusTone := "waiting_me", "Waiting on Me", "warning"
		if overdue {
			statusKey, statusLabel, statusTone = "overdue", "Overdue", "danger"
		} else if reviewOn != nil && dateOf(*reviewOn).Equal(r.today) {
			statusKey, statusLabel, statusTone = "due_today", "Due Today", "warning"
		}
		dueLabel, dueTone := "—", "neutral"
		due := &r.today
		if reviewOn != nil {
			d := dateOf(*reviewOn)
			dueLabel = fmtDayMon(*d)
			due = d
			if overdue {
				dueTone = "danger"
			} else {
				dueTone = "warning"
			}
		}
		return todo{
			ID: "guidance-acknowledge-" + receiptID, Title: "Acknowledge guidance from " + lead,
			Description: truncateRunes(title, 180), Described: true,
			Category: "Priorities", Priority: "high",
			StatusKey: statusKey, StatusLabel: statusLabel, StatusTone: statusTone,
			DueLabel: dueLabel, DueTone: dueTone,
			Linked: title, ActionLabel: "Acknowledge",
			ActionURL: "/priorities?guidance=" + guidanceID, Shape: "/priorities?guidance={id}",
			Actionable: true, Due: due,
		}, err
	})
}

// coreSchoolTodos is _core_school_todos: for each core school of the
// reader's own (a lead) or in their scope (a field officer), its returned
// slots (two) and the next unscheduled slot of each kind, twelve rows at
// most; and for a lead one follow-up per officer whose core schools have
// gaps.
func coreSchoolTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	switch r.role {
	case leadRole:
		own, err := s.ownCoreTodos(ctx, r, r.scope.OwnSchoolIDs)
		if err != nil {
			return nil, err
		}
		team, err := s.teamCoreTodos(ctx, r)
		return append(own, team...), err
	case "CCEO":
		return s.ownCoreTodos(ctx, r, r.scope.SchoolIDs)
	}
	return nil, errPassOn
}

// corePlans reads the year's core plans of the schools named by code, with
// their slots.
func (s *Service) corePlans(ctx context.Context, codes []string, fy, limit string) (plans []corePlan, err error) {
	rows, err := s.db.Query(ctx, `SELECT id, school_id FROM core_plan
WHERE school_id = ANY($1) AND fy = $2 AND NOT (status = ANY($3) AND status IS NOT NULL)`+limit,
		codes, fy, []string{"Cancelled", "cancelled"})
	if err != nil {
		return nil, err
	}
	plans, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (corePlan, error) {
		var p corePlan
		return p, row.Scan(&p.id, &p.school)
	})
	if err != nil || len(plans) == 0 {
		return nil, err
	}
	at := map[string]int{}
	ids := make([]string, len(plans))
	for i, p := range plans {
		ids[i], at[p.id] = p.id, i
	}
	rows, err = s.db.Query(ctx, `SELECT id, core_plan_id, activity_type, sequence_number, status FROM core_activity_slot
WHERE core_plan_id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var sl coreSlot
		var planID string
		if err := rows.Scan(&sl.ID, &planID, &sl.Kind, &sl.Sequence, &sl.Status); err != nil {
			return nil, err
		}
		p := &plans[at[planID]]
		p.slots = append(p.slots, sl)
	}
	return plans, rows.Err()
}

func (s *Service) ownCoreTodos(ctx context.Context, r *reader, schoolIDs []string) ([]todo, error) {
	if len(schoolIDs) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, `SELECT school_id, name FROM school
WHERE deleted_at IS NULL AND operational_status = ANY($1) AND id = ANY($2) AND school_type = 'core' ORDER BY created_at DESC`,
		rules.OperatingStatuses, schoolIDs)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	var codes []string
	for rows.Next() {
		var code, name *string
		if err := rows.Scan(&code, &name); err != nil {
			rows.Close()
			return nil, err
		}
		if code == nil {
			continue // a None key matches no plan
		}
		if _, seen := names[*code]; !seen {
			codes = append(codes, *code)
		}
		names[*code] = pyStr(name)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(codes) == 0 {
		return nil, err
	}
	plans, err := s.corePlans(ctx, codes, r.fy, " LIMIT 40")
	if err != nil {
		return nil, err
	}
	var out []todo
	for _, p := range plans {
		name, ok := names[p.school]
		if !ok {
			name = p.school
		}
		returned, missing := corePlanGaps(p.slots)
		for _, sl := range returned[:min(2, len(returned))] {
			out = append(out, todo{ID: "core-returned-" + sl.ID, Title: "Fix returned core " + sl.Kind + " — " + name, Category: "Core Schools",
				Priority: "high", StatusKey: "returned", StatusLabel: "Returned", StatusTone: "danger", DueLabel: "—", DueTone: "neutral",
				Actionable: true, Linked: name, ActionLabel: "Open Core Schools",
				ActionURL: "/core-schools", Shape: "/core-schools", Due: &r.today})
		}
		for _, m := range missing {
			tag := "Core Assessment"
			if m.kind != "assessment" {
				tag = m.label[:1] + strconv.Itoa(m.slot.Sequence) + " Core " + m.label
			}
			out = append(out, todo{ID: "core-slot-" + m.slot.ID, Title: "Schedule " + tag + " — " + name, Category: "Core Schools", Priority: "medium",
				StatusKey: "waiting_me", StatusLabel: "Waiting on Me", StatusTone: "info", DueLabel: "—", DueTone: "neutral",
				Actionable: true, Linked: name, ActionLabel: "Plan Now", ActionURL: "/core-schools",
				Shape: "/core-schools", Due: &r.today})
		}
	}
	return out[:min(12, len(out))], nil
}

// teamCoreTodos is _team_core_school_todos.
func (s *Service) teamCoreTodos(ctx context.Context, r *reader) ([]todo, error) {
	team, err := s.supervisees(ctx, r)
	if err != nil || len(team) == 0 {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `SELECT sp.id, COALESCE(NULLIF(u.name, ''), 'CCEO'), s.school_id FROM staff_school_assignment a
JOIN staff_profile sp ON sp.id = a.staff_id LEFT JOIN "user" u ON u.id = sp.user_id
JOIN school s ON s.id = a.school_id
WHERE sp.id = ANY($1) AND s.deleted_at IS NULL AND s.operational_status = ANY($2) AND s.school_type = 'core' AND s.school_id IS NOT NULL
GROUP BY 1, 2, 3 ORDER BY 2, 1, 3`, team, rules.OperatingStatuses)
	if err != nil {
		return nil, err
	}
	var officers []*coreOfficer
	holders, codes := map[string][]*coreOfficer{}, []string{}
	for rows.Next() {
		var id, name, code string
		if err := rows.Scan(&id, &name, &code); err != nil {
			rows.Close()
			return nil, err
		}
		if n := len(officers); n == 0 || officers[n-1].id != id {
			officers = append(officers, &coreOfficer{id: id, name: name})
		}
		if holders[code] == nil {
			codes = append(codes, code)
		}
		holders[code] = append(holders[code], officers[len(officers)-1])
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(codes) == 0 {
		return nil, err
	}
	plans, err := s.corePlans(ctx, codes, r.fy, "")
	if err != nil {
		return nil, err
	}
	for _, p := range plans {
		returned, missing := corePlanGaps(p.slots)
		if len(returned) == 0 && len(missing) == 0 {
			continue
		}
		for _, o := range holders[p.school] {
			o.schools, o.missing, o.returned = o.schools+1, o.missing+len(missing), o.returned+len(returned)
		}
	}
	var out []todo
	for _, o := range officers {
		if o.schools == 0 {
			continue
		}
		priority, tone := "medium", "info"
		if o.returned > 0 {
			priority, tone = "high", "warning"
		}
		out = append(out, todo{ID: "core-team-" + o.id, Title: "Follow up " + o.name + "'s core school plan", Category: "Programme Implementation",
			Priority: priority, StatusKey: "waiting_me", StatusLabel: "Waiting on Me", StatusTone: tone, DueLabel: "—", DueTone: "neutral",
			Actionable: true, Linked: o.name + " · core schools", ActionLabel: "Open Core Schools", ActionURL: "/core-schools",
			Shape: "/core-schools", Due: &r.today, Description: o.gaps()})
	}
	return out, nil
}

// gaps is what an officer's core schools still need.
func (o *coreOfficer) gaps() string {
	var parts []string
	if o.missing > 0 {
		parts = append(parts, plural(o.missing, "slot")+" not yet scheduled")
	}
	if o.returned > 0 {
		parts = append(parts, strconv.Itoa(o.returned)+" returned")
	}
	return strings.Join(parts, " and ") + " across " + plural(o.schools, "core school") + " this financial year."
}

// coreOfficer is one officer's core schools with gaps.
type coreOfficer struct {
	id, name                   string
	schools, missing, returned int
}

type corePlan struct {
	id, school string
	slots      []coreSlot
}

// coreSlot is one slot of a core plan.
type coreSlot struct {
	ID, Kind, Status string
	Sequence         int
}

type coreGap struct {
	kind, label string
	slot        coreSlot
}

// corePlanGaps is _core_plan_gaps: a plan's returned slots, and for each
// kind its first slot by sequence that is neither done, in flight nor
// returned.
func corePlanGaps(slots []coreSlot) ([]coreSlot, []coreGap) {
	var returned []coreSlot
	for _, sl := range slots {
		if contains(rules.CoreReturnedStatuses, sl.Status) {
			returned = append(returned, sl)
		}
	}
	var missing []coreGap
	for _, k := range rules.CoreKinds {
		var kind []coreSlot
		for _, sl := range slots {
			if sl.Kind == k[0] {
				kind = append(kind, sl)
			}
		}
		sortStable(kind, func(a, b coreSlot) bool { return a.Sequence < b.Sequence })
		for _, sl := range kind {
			if !contains(rules.CoreDoneStatuses, sl.Status) && !contains(rules.CoreInFlightStatuses, sl.Status) &&
				!contains(rules.CoreReturnedStatuses, sl.Status) {
				missing = append(missing, coreGap{k[0], k[1], sl})
				break
			}
		}
	}
	return returned, missing
}

// loanVerificationTodos is _business_transformation_todos for a field
// officer: loan-use verification visits to plan at their schools.
func loanVerificationTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if r.role == cdRole {
		return btDirectorTodos(ctx, s, r)
	}
	if r.role == mfiAdminRole || r.role == mfiOfficerRole {
		return mfiTodos(ctx, s, r)
	}
	if r.role == leadRole {
		if len(r.scope.OwnSchoolIDs) == 0 {
			return nil, nil
		}
		return btVerificationTodos(ctx, s, r, r.scope.OwnSchoolIDs)
	}
	if r.role == adminRole && contains(rules.Admin.BTVerificationSchedulingRoles, r.role) {
		// The Admin's only desk of this builder; the Country Director's has
		// more and is not built yet (the BT officer's is btOfficerTodos).
		return loanVerificationsToSchedule(ctx, s, r)
	}
	if r.role == btRole {
		return btOfficerTodos(ctx, s, r)
	}
	if r.role != "CCEO" {
		return nil, errPassOn
	}
	if len(r.scope.SchoolIDs) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, `
SELECT r.id, r.due_date, s.name, s.school_id
FROM bt_loan_verification_requirement r INNER JOIN bt_mfi_loan l ON l.id = r.loan_id INNER JOIN school s ON s.id = l.school_id
WHERE r.loan_id IN (SELECT id FROM bt_mfi_loan WHERE deleted_at IS NULL AND school_id = ANY($1))
  AND r.activity_id IS NULL AND r.status = ANY($2)
ORDER BY r.due_date ASC LIMIT 30`, r.scope.SchoolIDs, rules.LoanFieldVerificationStates)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (todo, error) {
		var id string
		var due time.Time
		var name, code *string
		err := row.Scan(&id, &due, &name, &code)
		t := todo{ID: "bt-field-verification-" + id, Title: "Complete Loan-Use Verification", Category: "Business Transformation", Priority: "high",
			StatusKey: "waiting_me", StatusLabel: "Waiting on Me", StatusTone: "info",
			DueLabel: due.Format("Jan ") + strconv.Itoa(due.Day()), DueTone: "warning", Actionable: true, Linked: pyStr(name), ActionLabel: "Plan Visit",
			ActionURL: "/schools/" + pyStr(code) + "#school-bt-title", Shape: "/schools/{code}#school-bt-title", Due: dateOf(due)}
		if dateOf(due).Before(r.today) {
			t.Priority, t.StatusKey, t.StatusLabel, t.StatusTone = "critical", "overdue", "Overdue", "danger"
			t.DueLabel, t.DueTone = "Overdue", "danger"
		}
		return t, err
	})
}

// returnedSSATodos is collection_todos for field officers, Programme Leads,
// and Admins: pending/blocked SSA items plus records returned to the reader.
func returnedSSATodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	var out []todo
	if r.role == leadRole {
		confirm, err := leadSSAConfirmTodos(ctx, s, r)
		if err != nil {
			return nil, err
		}
		out = append(out, confirm...)
	} else if r.role == adminRole {
		blocked, err := collectionBlockedRows(ctx, s, r)
		if err != nil {
			return nil, err
		}
		out = append(out, blocked...)
	} else if !contains(rules.SSAKeyingRoles, r.role) {
		return nil, errPassOn
	}
	returned, err := returnedSSARows(ctx, s, r)
	if err != nil {
		return nil, err
	}
	return append(out, returned...), nil
}

// returnedSSARows is collection_todos._returned_rows, for every role that
// keys SSA scores.
func returnedSSARows(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if len(r.owners) == 0 {
		return nil, nil
	}
	var n int
	var oldest *time.Time
	if err := s.db.QueryRow(ctx, `SELECT COUNT(id), MIN(returned_at) FROM ssa_record
WHERE deleted_at IS NULL AND verification_status = 'returned' AND collected_by_user_id = ANY($1)`, r.owners).Scan(&n, &oldest); err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, nil
	}
	t := todo{ID: "ssa-returned-mine", Title: "Correct " + plural(n, "SSA record") + " returned to you", Category: "Baseline & Field Data",
		Priority: "high", StatusKey: "waiting_me", Actionable: true, Linked: plural(n, "record"),
		ActionLabel: "Open Returned SSA", ActionURL: "/ssa/verification/?status=returned&mine=1",
		Shape: "/ssa/verification/?status=returned&mine=1", Due: &r.today,
		StatusLabel: "Waiting on Me", StatusTone: "warning", DueLabel: "—", DueTone: "neutral"}
	if oldest != nil {
		due := dateOf(oldest.In(zone)).AddDate(0, 0, 7)
		t.Due = &due
		t.DueLabel = "Since " + dayMonth(due)
		if due.Before(r.today) {
			t.StatusKey, t.StatusLabel, t.StatusTone, t.DueTone = "overdue", "Overdue", "danger", "danger"
		}
	}
	return []todo{t}, nil
}

// evidenceTodos is evidence_todos for a field officer: returned school
// evidence to correct plus delivered OneTest visits with no results recorded.
func evidenceTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if !contains(rules.PCBT.EvidenceFieldRoles, r.role) {
		return nil, errPassOn
	}
	var out []todo
	var parts []string
	for _, table := range rules.EvidenceTables {
		parts = append(parts, `SELECT COUNT(*) AS n FROM `+pgx.Identifier{table}.Sanitize()+` WHERE verification_status = $1 AND recorded_by_user_id = $2`)
	}
	if len(parts) > 0 {
		var returnedCount int
		if err := s.db.QueryRow(ctx, `SELECT COALESCE(SUM(n), 0) FROM (`+strings.Join(parts, " UNION ALL ")+`) t`,
			rules.EvidenceReturned, r.p.UserID).Scan(&returnedCount); err != nil {
			return nil, err
		}
		if returnedCount > 0 {
			out = append(out, todo{
				ID: "evidence-returned-mine", Title: "Correct " + plural(returnedCount, "returned evidence record"),
				Category: "Evidence", Priority: "high",
				StatusKey: "returned", StatusLabel: "Returned", StatusTone: "danger",
				DueLabel: "—", DueTone: "neutral",
				Linked: plural(returnedCount, "record"), ActionLabel: "Open My Plan",
				ActionURL: "/my-plan", Shape: "/my-plan",
				Actionable: true, Due: &r.today,
			})
		}
	}
	if len(r.owners) == 0 {
		return out, nil
	}
	rows, err := s.db.Query(ctx, `
SELECT a.id, s.name, a.actual_delivery_date, a.planned_date
FROM activity a INNER JOIN school s ON s.id = a.school_id LEFT OUTER JOIN activity_catalogue_item ci ON ci.id = a.catalogue_item_id
WHERE (a.responsible_staff_id = ANY($1) OR a.monitored_by_staff_id = ANY($1))
  AND (a.costing_profile_snapshot = 'ONETEST' OR ci.costing_profile = 'ONETEST')
  AND a.deleted_at IS NULL AND a.school_id IS NOT NULL AND a.status = ANY($2) AND a.fy = $3
  AND NOT EXISTS (SELECT 1 FROM impact_learning_result lr WHERE lr.source_activity_id = a.id AND lr.deleted_at IS NULL)
ORDER BY a.actual_delivery_date ASC, a.planned_date ASC, a.id ASC LIMIT 10`, r.owners, rules.OnetestDeliveredStatuses, r.fy)
	if err != nil {
		return nil, err
	}
	onetest, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (todo, error) {
		var id string
		var name *string
		var delivered, planned *time.Time
		err := row.Scan(&id, &name, &delivered, &planned)
		if delivered == nil {
			delivered = planned
		}
		t := todo{ID: "onetest-results-" + id, Title: "Record OneTest results for " + pyStr(name), Category: "My Work", Priority: "normal",
			StatusKey: "waiting_me", Actionable: true, Linked: "1 waiting", ActionLabel: "Record Results",
			ActionURL: "/my-plan/" + id + "?learning_results=1", Shape: "/my-plan/{id}?learning_results=1", Due: &r.today,
			StatusLabel: "Waiting on Me", StatusTone: "warning", DueLabel: "—", DueTone: "neutral"}
		if delivered != nil {
			d := dateOf(*delivered)
			t.Due = d
			t.DueLabel = "Oldest " + dayMonth(*d)
			if r.today.Sub(*d) > 7*24*time.Hour {
				t.Priority, t.StatusKey, t.StatusLabel, t.StatusTone, t.DueTone = "critical", "overdue", "Overdue", "danger", "danger"
			}
		}
		return t, err
	})
	if err != nil {
		return nil, err
	}
	return append(out, onetest...), nil
}

// fyPlanningTodos is fy_planning_todos: for a planner, the nearest future
// year open for planning while nothing of theirs is planned in it; for the
// Country Director, that year while it has no published operational rate
// card.
func fyPlanningTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if !contains(rules.PCBT.FYPlannerRoles, r.role) && r.role != cdRole {
		return nil, errPassOn
	}
	operational, _ := strconv.Atoi(r.fy)
	rows, err := s.db.Query(ctx, `SELECT fy, execution_start FROM fiscal_year_planning_policy
WHERE country = $1 AND planning_open_at <= $2 ORDER BY fy ASC`, rules.PlanningCountry, r.now)
	if err != nil {
		return nil, err
	}
	type policy struct {
		fy     string
		starts *time.Time
	}
	policies, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (policy, error) {
		var p policy
		return p, row.Scan(&p.fy, &p.starts)
	})
	if err != nil {
		return nil, err
	}
	for _, p := range policies {
		fy, err := strconv.Atoi(p.fy)
		if err != nil {
			return nil, fmt.Errorf("a planning year that is not a year: %q", p.fy)
		}
		if fy <= operational {
			continue
		}
		var starts *time.Time
		if p.starts != nil {
			starts = dateOf(*p.starts)
		}
		if r.role == cdRole {
			return rateCardTodos(ctx, s, r, p.fy, starts)
		}
		if len(r.owners) == 0 {
			return nil, nil
		}
		planned, err := s.exists(ctx, `SELECT 1 FROM activity WHERE fy = $1 AND deleted_at IS NULL AND responsible_staff_id = ANY($2)`,
			p.fy, r.owners)
		if err != nil || planned {
			return nil, err
		}
		t := todo{ID: "fy-plan-" + p.fy, Title: "Plan FY" + p.fy + " Activities", Category: "Planning", Priority: "medium",
			Actionable: true, Linked: "FY" + p.fy, ActionLabel: "Open Planning", ActionURL: "/planning", Shape: "/planning",
			Due: &r.today}
		if starts != nil {
			t.Due = starts
		}
		return []todo{derivedWords(t, starts, r.today)}, nil
	}
	return nil, nil
}

// rateCardTodos is fy_planning_todos' Country Director row: "Prepare the
// FY Rate Card" while the year open for planning has no published, active
// operational rate card in the planning country.
func rateCardTodos(ctx context.Context, s *Service, r *reader, fy string, starts *time.Time) ([]todo, error) {
	published, err := s.exists(ctx, `SELECT 1 FROM cost_catalogue WHERE country = $1 AND fy = $2
  AND kind = 'operational' AND status = 'published' AND is_active`, rules.PlanningCountry, fy)
	if err != nil || published {
		return nil, err
	}
	link := "/cost-settings?fy=" + fy
	t := todo{ID: "fy-rate-card-" + fy, Title: "Prepare the FY" + fy + " Rate Card", Category: "Finance", Priority: "high", Actionable: true,
		Linked: "FY" + fy, ActionLabel: "Open Cost Settings", ActionURL: link, Shape: "/cost-settings?fy={fy}", Due: &r.today,
		Description: "FY" + fy + " is open for planning, but no FY" + fy + " rate card is published, so FY" + fy +
			" activities cannot be costed."}
	if starts != nil {
		t.Due = starts
	}
	return []todo{derivedWords(t, starts, r.today)}, nil
}

// extraStatusLabels are ExtraAssignment.STATUSES' words.
var extraStatusLabels = map[string]string{"draft": "Draft", "assigned": "Assigned", "acknowledged": "Acknowledged",
	"in_progress": "In Progress", "submitted": "Submitted", "returned": "Returned for Correction",
	"verified": "Completed & Verified", "cancelled": "Cancelled"}

// extraStatusLabel is get_status_display(): the word, or the stored value.
func extraStatusLabel(status string) string {
	if word, ok := extraStatusLabels[status]; ok {
		return word
	}
	return status
}
