package todos

import (
	"context"
	"fmt"
	"hash/fnv"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/debriefs"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/escalations"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrtoday"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/leaveapprovals"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/mytargets"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pddesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/plreview"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/staffactivity"
)

// Work one person hands to another: school actions, completions, partner
// invoices, leave, escalations, course requests, debriefs and follow-ups.
// Every row names one record, is read for the reader alone, and goes when the
// record moves on. A row without a Shape is gated by its address
// (pageaccess), which knows every page.

// Handoffs are the words and routes of those rows (export_todos_rules.
// handoff_rules).
type Handoffs struct {
	// PDOwn and PDReview are a course request's title, sentence, action and
	// priority by its status, for its owner and for whoever decides it.
	PDOwn             map[string][4]string `json:"pd_own"`
	PDReview          map[string][4]string `json:"pd_review"`
	PDFundedTypes     []string             `json:"pd_funded_types"`
	RestrictedRouting map[string][]string  `json:"restricted_routing"`
	RestrictedLabels  map[string]string    `json:"restricted_labels"`
	SupportLabels     map[string]string    `json:"support_labels"`
	RecommendedLabels map[string]string    `json:"recommended_labels"`
	InvoiceLabels     map[string]string    `json:"invoice_labels"`
	// LeadCategories are the Programme Lead's responsibilities by the start
	// of a row's id (_PL_CATEGORY_BY_PREFIX).
	LeadCategories [][2]string `json:"lead_categories"`
}

// leadCategory is pl_responsibility_for, or the row's own category.
func leadCategory(t todo) string {
	for _, c := range rules.Handoffs.LeadCategories {
		if strings.HasPrefix(t.ID, c[0]) {
			return c[1]
		}
	}
	return t.Category
}

// asked is a row waiting on the reader, with no date.
func asked(id, title, description, category, priority, linked, label, url string) todo {
	return todo{ID: id, Title: title, Description: description, Described: true, Category: category, Priority: priority,
		StatusKey: "waiting_me", StatusLabel: "Waiting on Me", StatusTone: "info", DueLabel: "—", DueTone: "neutral",
		Linked: linked, ActionLabel: label, ActionURL: url, Actionable: true}
}

// money is an amount in the country's own currency.
func money(n int64) string { return homecountry.Currency + " " + thousands(int(n)) }

// monthDay is strftime("%b %-d").
func monthDay(t time.Time) string { return t.Format("Jan 2") }

// heldBy is the registry id of the only country whose records a reader of a
// whole country may see, or nil where the reader has no single country.
func (r *reader) heldBy() *string {
	id := r.scope.CountryID
	if id == "" && r.p.Country != nil {
		id = r.p.Country.ID
	}
	if id == "" {
		return nil
	}
	return &id
}

// personHeld is the condition that an account works in the country the
// placeholder n names, true when it names none.
func personHeld(user string, n int) string {
	p := "$" + strconv.Itoa(n)
	return "(" + p + "::text IS NULL OR " + country.AccountIn(user, p) + ")"
}

// workHeld is the same for an activity's id.
func workHeld(activity string, n int) string {
	p := "$" + strconv.Itoa(n)
	return "(" + p + "::text IS NULL OR " + country.ActivityRowIn(activity, "ARRAY["+p+"::text]") + ")"
}

func rowsOf(ctx context.Context, s *Service, scan func(pgx.CollectableRow) (todo, error), sql string, args ...any) ([]todo, error) {
	rows, err := s.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scan)
}

// schoolActionTodos is _school_action_todos: a school issue sent to the
// reader by name. An escalated one stays: escalation adds an observer.
func schoolActionTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if r.p.UserID == "" {
		return nil, nil
	}
	return rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
		var id, title, url, severity, state, school string
		var due *time.Time
		if err := row.Scan(&id, &title, &url, &severity, &due, &state, &school); err != nil {
			return todo{}, err
		}
		t := asked("tact-"+id, title, school, "Urgent Attention", "high", school, "Open", url)
		if severity == "critical" {
			t.Priority = "critical"
		}
		if due != nil {
			t.Due = dateOf(*due)
		}
		switch {
		case t.Due != nil && t.Due.Before(r.today):
			t.StatusKey, t.StatusLabel, t.StatusTone = "overdue", "Overdue", "danger"
		case t.Due != nil && t.Due.Equal(r.today):
			t.StatusKey, t.StatusLabel, t.StatusTone = "due_today", "Due Today", "warning"
		case state == "blocked":
			t.StatusKey, t.StatusLabel, t.StatusTone = "blocked", "Blocked", "danger"
		}
		return withDue(t, r.today), nil
	}, `SELECT a.id, a.requested_action, a.workflow_route, a.severity, a.due_date, a.state, COALESCE(sc.name, 'School')
FROM team_action a LEFT JOIN school sc ON sc.id = a.school_id AND sc.deleted_at IS NULL
WHERE a.recipient_id = $1 AND a.state = ANY($2) ORDER BY a.due_date, a.created_at LIMIT 25`, r.p.UserID, rules.TeamActionActiveStates)
}

// completionsShown is how many waiting completions the list names.
const completionsShown = 10

// plReviewTodos is _pl_review_todos: the completions on the reader's own
// review queue, the latest first.
func plReviewTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if r.role != leadRole && r.role != adminRole {
		return nil, nil
	}
	ids, err := plreview.NewService(s.db, func() time.Time { return r.now }).WaitingIDs(ctx, r.p)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	return rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
		var id, kind, where string
		if err := row.Scan(&id, &kind, &where); err != nil {
			return todo{}, err
		}
		label := typeLabel(kind)
		if label == "" {
			label = "Activity"
		}
		return asked("plrev-"+id, "Review Completion", label+" at "+where+" is waiting on your confirmation", "Execution", "high",
			where+" · completion", "Review", "/pl/review-queue"), nil
	}, `SELECT a.id, COALESCE(a.activity_type, ''), COALESCE(NULLIF(sc.name, ''), NULLIF(c.name, ''), 'the field')
FROM activity a LEFT JOIN school sc ON sc.id = a.school_id LEFT JOIN cluster c ON c.id = a.cluster_id
WHERE a.id = ANY($1) ORDER BY a.updated_at DESC, a.id LIMIT $2`, ids, completionsShown)
}

// partnerInvoiceTodos is _partner_invoice_todos: a Programme Lead confirms
// their own team's invoices against the plan; the Accountant pays confirmed
// ones.
func partnerInvoiceTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	status, title, action := "confirmed_by_pl", "Process Partner Payment", "Pay"
	// An invoice with nothing on it yet is in no country, so everyone sees it.
	where, args := `($2::text IS NULL OR NOT EXISTS (SELECT 1 FROM partner_invoice_item i WHERE i.invoice_id = pi.id) OR EXISTS (SELECT 1 FROM partner_invoice_item i WHERE i.invoice_id = pi.id AND `+workHeld("i.activity_id", 2)+`))`, []any{status, r.heldBy()}
	switch r.role {
	case leadRole:
		status, title, action = "submitted_to_pl", "Confirm Partner Invoice Against the Plan", "Confirm"
		team, err := s.supervisees(ctx, r)
		if err != nil || len(team) == 0 {
			return nil, err
		}
		where, args = `EXISTS (SELECT 1 FROM partner_invoice_item i JOIN activity a ON a.id = i.activity_id WHERE i.invoice_id = pi.id
  AND (a.responsible_staff_id = ANY($2) OR (a.responsible_staff_id IS NULL AND a.monitored_by_staff_id = ANY($2))))`, []any{status, team}
	case "Accountant", adminRole:
	default:
		return nil, nil
	}
	return rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
		var id, partner, kind string
		var from, to time.Time
		var off bool
		if err := row.Scan(&id, &partner, &kind, &from, &to, &off); err != nil {
			return todo{}, err
		}
		label := rules.Handoffs.InvoiceLabels[kind]
		if label == "" {
			label = kind
		}
		title, action := title, action
		if off && status == "confirmed_by_pl" {
			// It cannot be paid: the accountant takes it off the list.
			title, action = "Void Partner Invoice: Its Work Was Cancelled", "Open"
		}
		return asked("pinv-"+id, title, partner+" · "+label+" · "+from.Format("02 Jan")+" – "+to.Format("02 Jan 2006"), "Finance", "high", partner, action, "/partner-invoices/"+id), nil
	}, `SELECT pi.id, COALESCE(p.name, 'Partner'), pi.invoice_type, pi.period_start, pi.period_end,
  EXISTS (SELECT 1 FROM partner_invoice_item i JOIN activity a ON a.id = i.activity_id WHERE i.invoice_id = pi.id AND (a.status IN ('cancelled', 'rejected') OR a.deleted_at IS NOT NULL))
FROM partner_invoice pi
LEFT JOIN partner p ON p.id = pi.partner_id AND p.deleted_at IS NULL WHERE pi.status = $1 AND `+where+` ORDER BY pi.created_at, pi.id LIMIT 20`, args...)
}

// leavesRead and leavesShown are how many waiting leaves are looked through,
// and how many of those the reader decides are listed.
const leavesRead, leavesShown = 100, 10

// leaveTodos is _leave_todos: the leave the reader themselves decides, by
// the rule the approvals page uses.
func leaveTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if !contains([]string{leadRole, cdRole, "HumanResources", rvpRole, adminRole}, r.role) {
		return nil, nil
	}
	found, err := rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
		var id, status, kind, days, who string
		if err := row.Scan(&id, &status, &kind, &days, &who); err != nil {
			return todo{}, err
		}
		title := "Review Leave Request"
		if status == "hr_review" {
			title = "Escalated Leave Request"
		}
		return asked("leave-"+id, title, who+" requested "+kind+" ("+days+" days)", "Leave", "medium", "Leave · "+who, "Review", "/leave/approvals?id="+id), nil
	}, `SELECT l.id, l.status, COALESCE(NULLIF(l.type, ''), 'leave'), COALESCE(NULLIF(l.days, 0)::text, '—'), COALESCE(NULLIF(u.name, ''), 'a staff member')
FROM leave l LEFT JOIN staff_profile sp ON sp.id = l.staff_id LEFT JOIN "user" u ON u.id = sp.user_id
WHERE l.status IN ('pending', 'hr_review') ORDER BY l.start_date, l.id LIMIT $1`, leavesRead)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	ids := make([]string, len(found))
	for i, t := range found {
		ids[i] = strings.TrimPrefix(t.ID, "leave-")
	}
	may, err := leaveapprovals.Decidable(ctx, s.db, r.p, r.now, ids)
	if err != nil {
		return nil, err
	}
	found = slices.DeleteFunc(found, func(t todo) bool { return !contains(may, strings.TrimPrefix(t.ID, "leave-")) })
	return found[:min(len(found), leavesShown)], nil
}

// delegatedDays is how long a delegated decision stays on its raiser's list.
const delegatedDays = 14

// escalation is a leadership escalation as the two lists read it.
type escalation struct {
	id, raiser, subject, asks, severity, category, status, note, level string
	created                                                            time.Time
	due, resolved                                                      *time.Time
}

func (s *Service) escalations(ctx context.Context, where string, args ...any) ([]escalation, error) {
	rows, err := s.db.Query(ctx, `SELECT id, COALESCE(NULLIF(raised_by_name, ''), 'your officer'), subject, COALESCE(requested_decision, ''), severity,
  category, status, COALESCE(btrim(decision_note), ''), addressed_role, created_at, due_date, resolved_at FROM leadership_escalation WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (escalation, error) {
		var e escalation
		return e, row.Scan(&e.id, &e.raiser, &e.subject, &e.asks, &e.severity, &e.category, &e.status, &e.note, &e.level, &e.created, &e.due, &e.resolved)
	})
}

func (e escalation) days(now time.Time) string {
	return strconv.Itoa(int(now.Sub(e.created).Hours() / 24))
}

// countryEscalationTodos is _escalation_todos: what the Country Director's
// own country's escalations need from them (every country's for the Admin).
func countryEscalationTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if r.role != cdRole && r.role != adminRole {
		return nil, nil
	}
	var in *string
	if r.role == cdRole {
		name := r.scope.Country
		if name == "" {
			name = homecountry.Name
		}
		in = &name
	}
	open, err := s.escalations(ctx, `($1::text IS NULL OR country_id = $1) AND status <> 'resolved' ORDER BY created_at, id LIMIT 50`, in)
	if err != nil {
		return nil, err
	}
	var out []todo
	for _, e := range open {
		if !escalations.Overdue(e.status, e.severity, e.created, r.now) {
			continue
		}
		t := asked("esc-overdue-"+e.id, "Chase Overdue Escalation", e.subject+" has waited "+e.days(r.now)+" days for the RVP.", "Leadership", "high",
			"Escalation · "+e.category, "Open", "/escalations")
		t.StatusKey, t.StatusLabel, t.StatusTone = "overdue", "Overdue", "danger"
		t.DueLabel, t.DueTone, t.Due = e.days(r.now)+"d open", "warning", &r.today
		out = append(out, t)
	}
	back, err := s.escalations(ctx, `($1::text IS NULL OR country_id = $1) AND status = 'resolved' AND decision = 'delegated_back' AND resolved_at >= $2
ORDER BY resolved_at DESC, id LIMIT 10`, in, r.now.AddDate(0, 0, -delegatedDays))
	if err != nil {
		return nil, err
	}
	for _, e := range back {
		note := "."
		if e.note != "" {
			note = ": " + e.note
		}
		t := asked("esc-delegated-"+e.id, "Act on Delegated Escalation", "The RVP delegated “"+e.subject+"” back to you"+note, "Leadership", "high",
			"Escalation · "+e.category, "Open", "/escalations")
		t.DueLabel, t.Due = "This week", &r.today
		out = append(out, t)
	}
	return out, nil
}

// leadEscalationTodos is pl_escalation_todos: the escalations the reader
// decides, by the board's own rule, and their own that were delegated back.
func leadEscalationTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if r.role != leadRole {
		return nil, nil
	}
	const category = "Team Leadership"
	var out []todo
	args := []any{r.p.UserID}
	inbox, err := escalations.InboxClause(ctx, s.db, r.p, &args)
	if err != nil {
		return nil, err
	}
	if inbox != "" {
		decide, err := s.escalations(ctx, inbox+` AND status <> 'resolved' AND raised_by_user_id <> $1 ORDER BY created_at, id LIMIT 50`, args...)
		if err != nil {
			return nil, err
		}
		for _, e := range decide {
			description := e.subject
			if e.asks != "" {
				description += " — asks: " + e.asks
			}
			due := localDate(e.created).AddDate(0, 0, escalations.SLADays(e.severity))
			if e.due != nil {
				due = *dateOf(*e.due)
			}
			t := asked("esc-decide-"+e.id, "Decide escalation from "+e.raiser, truncateRunes(description, 180), category, "medium",
				"Escalation · "+escalations.CategoryLabel(e.category), "Open", "/escalations")
			if e.severity == "critical" || e.severity == "high" {
				t.Priority = e.severity
			}
			t.StatusTone, t.DueLabel, t.DueTone, t.Due = "warning", dayMonth(due), "warning", &due
			if escalations.Overdue(e.status, e.severity, e.created, r.now) {
				t.Priority, t.StatusKey, t.StatusLabel, t.StatusTone = "critical", "overdue", "Overdue", "danger"
				t.DueLabel, t.DueTone = e.days(r.now)+"d open", "danger"
			}
			out = append(out, t)
		}
	}
	back, err := s.escalations(ctx, `raised_by_user_id = $1 AND status = 'resolved' AND decision = 'delegated_back' AND resolved_at >= $2
ORDER BY resolved_at DESC, id LIMIT 10`, r.p.UserID, r.now.AddDate(0, 0, -delegatedDays))
	if err != nil {
		return nil, err
	}
	for _, e := range back {
		note := "."
		if e.note != "" {
			note = ": " + e.note
		}
		due := localDate(*e.resolved).AddDate(0, 0, delegatedDays)
		t := asked("esc-delegated-"+e.id, "Act on delegated escalation",
			truncateRunes("The "+escalations.AddresseeLabel(e.level)+" delegated “"+e.subject+"” back to you"+note, 180), category, "high",
			"Escalation · "+escalations.CategoryLabel(e.category), "Open", "/escalations")
		t.StatusTone, t.DueLabel, t.DueTone, t.Due = "warning", "This fortnight", "warning", &due
		out = append(out, t)
	}
	return out, nil
}

// pdRow is a course request's row.
func pdRow(key, id string, words [4]string, description, linked string, updated time.Time) todo {
	t := asked(key+id, words[0], description, "Professional Development", words[3], linked, words[2], "/my-professional-development/request?id="+id)
	due := localDate(updated)
	t.StatusTone, t.Due = "warning", &due
	return t
}

// pdTodos is _pd_todos: the reader's own course requests waiting on them,
// and those they decide.
func pdTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	var out []todo
	if r.p.StaffProfileID != "" {
		statuses := make([]string, 0, len(rules.Handoffs.PDOwn))
		for status := range rules.Handoffs.PDOwn {
			if status != pdAccountability {
				statuses = append(statuses, status)
			}
		}
		own, err := rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
			var id, status, course string
			var updated time.Time
			if err := row.Scan(&id, &status, &course, &updated); err != nil {
				return todo{}, err
			}
			words := rules.Handoffs.PDOwn[status]
			return pdRow("pd-own-", id, words, words[1]+" “"+course+"”.", course, updated), nil
		}, `SELECT id, status, COALESCE(course_name, ''), updated_at FROM pd_request
WHERE staff_id = $1 AND (status = ANY($2) OR (status = $3 AND funding_type = ANY($4))) ORDER BY updated_at, id`,
			r.p.StaffProfileID, statuses, pdAccountability, rules.Handoffs.PDFundedTypes)
		if err != nil {
			return nil, err
		}
		out = own
	}
	decides, err := pddesk.Reviewing(ctx, s.db, r.p, r.now)
	if err != nil {
		return nil, err
	}
	for _, q := range decides {
		words := rules.Handoffs.PDReview[q.Status]
		out = append(out, pdRow("pd-review-", q.ID, words, words[1]+" "+q.Staff+" — “"+q.Course+"”.", q.Staff+" · "+q.Course, q.Updated))
	}
	return out, nil
}

// pdAccountability is the status whose next step is accounting for the
// money, which only a funded course has.
const pdAccountability = "bamboohr_confirmed"

// fieldDebriefTodos is _field_debrief_todos: the clarifications, decisions,
// actions, recommendations, support and restricted incidents debriefs ask of
// the reader, among the debriefs they may read.
func fieldDebriefTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	const category = "Field Debrief"
	readable, scope, ok, err := debriefs.Readable(ctx, s.db, r.p, r.now)
	if err != nil {
		return nil, err
	}
	var out []todo
	// add runs one of the kinds: each row is the debrief's id, its title, the
	// row's own id, one word it needs and when it last moved.
	add := func(build func(debrief, title, id, word string) todo, sql string, args ...any) error {
		got, err := rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
			var debrief, title, id, word string
			var moved time.Time
			if err := row.Scan(&debrief, &title, &id, &word, &moved); err != nil {
				return todo{}, err
			}
			t := build(debrief, title, id, word)
			due := localDate(moved)
			t.Due = &due
			return t, nil
		}, sql, args...)
		out = append(out, got...)
		return err
	}
	with := func(more ...any) []any { return append(slices.Clone(scope), more...) }
	at := func(n int) string { return "$" + strconv.Itoa(len(scope)+n) }
	const unanswered = ` AND NOT EXISTS (SELECT 1 FROM daily_debrief_action x WHERE x.debrief_id = d.id AND x.status IN ('open', 'assigned', 'in_progress'))`
	from := `FROM daily_debrief d WHERE d.deleted_at IS NULL AND ` + readable
	if ok {
		if err := add(func(debrief, title, id, _ string) todo {
			t := asked("debrief-clarify-"+id, "Respond to Debrief Clarification", "Your supervisor requested clarification on “"+title+"”.", category, "high", title, "Respond", "/debriefs/"+debrief)
			t.StatusTone = "warning"
			return t
		}, `SELECT d.id, d.title, d.id, '', d.updated_at `+from+` AND d.submitted_by_user_id = `+at(1)+` AND d.status = 'clarification_requested' ORDER BY d.date DESC, d.id`,
			with(r.p.UserID)...); err != nil {
			return nil, err
		}
	}
	leaders := []string{leadRole, cdRole, "HumanResources", roleIA, rvpRole, adminRole}
	if ok && contains(leaders, r.role) {
		if err := add(func(debrief, title, id, by string) todo {
			t := asked("debrief-escalated-"+id, "Review Escalated Field Debrief", "“"+title+"” by "+by+" is escalated and needs a leadership decision.", category, "high", title, "Review", "/debriefs/"+debrief)
			t.StatusTone = "danger"
			return t
		}, `SELECT d.id, d.title, d.id, COALESCE(d.submitted_by_role, ''), d.updated_at `+from+` AND d.status = 'escalated'`+unanswered+` ORDER BY d.date DESC, d.id`, with()...); err != nil {
			return nil, err
		}
	}
	actions, err := rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
		var id, action, priority, debrief, title string
		var due *time.Time
		var moved time.Time
		if err := row.Scan(&id, &action, &priority, &due, &moved, &debrief, &title); err != nil {
			return todo{}, err
		}
		if _, known := rules.PriorityOrder[priority]; !known {
			priority = "medium"
		}
		t := asked("debrief-action-"+id, "Resolve Field Debrief Action", action, category, priority, title, "Resolve", "/debriefs/"+debrief)
		t.StatusTone = "neutral"
		if priority == "high" || priority == "critical" {
			t.StatusTone = "warning"
		}
		day := localDate(moved)
		if due != nil {
			day = *dateOf(*due)
			t.DueLabel = day.Format("02 Jan")
			if day.Before(r.today) {
				t.DueTone = "danger"
			}
		}
		t.Due = &day
		return t, nil
	}, `SELECT x.id, x.action, x.priority, x.due_date, x.updated_at, d.id, d.title FROM daily_debrief_action x JOIN daily_debrief d ON d.id = x.debrief_id
WHERE x.owner_user_id = $1 AND x.status NOT IN ('resolved', 'closed') ORDER BY x.created_at DESC, x.id`, r.p.UserID)
	if err != nil {
		return nil, err
	}
	out = append(out, actions...)
	if !ok {
		return out, nil
	}
	if contains([]string{leadRole, cdRole, adminRole}, r.role) {
		if err := add(func(debrief, title, id, kind string) todo {
			what := rules.Handoffs.RecommendedLabels[kind]
			if what == "" {
				what = "a follow-up"
			}
			t := asked("debrief-recommendation-"+id, "Decide Debrief Recommendation", "“"+title+"” recommends "+what+" — accept or reject.", category, "medium", title, "Decide", "/debriefs/"+debrief)
			t.StatusTone = "neutral"
			return t
		}, `SELECT d.id, d.title, d.id, COALESCE(d.recommended_next_activity_type, ''), d.updated_at `+from+` AND d.recommendation_status = 'proposed' ORDER BY d.date DESC, d.id`, with()...); err != nil {
			return nil, err
		}
	}
	if err := add(func(debrief, title, id, kind string) todo {
		what := rules.Handoffs.SupportLabels[kind]
		if what == "" {
			what = kind
		}
		t := asked("debrief-support-"+id, "Respond to Support Request", what+" requested on “"+title+"”.", category, "medium", title, "Respond", "/debriefs/"+debrief)
		t.StatusTone = "neutral"
		return t
	}, `SELECT d.id, d.title, q.id, q.support_type, q.updated_at FROM daily_debrief_support_request q JOIN daily_debrief d ON d.id = q.debrief_id
WHERE d.deleted_at IS NULL AND `+readable+` AND q.status = 'open' AND q.requested_from_role = `+at(1)+` ORDER BY q.created_at, q.id`, with(r.role)...); err != nil {
		return nil, err
	}
	routed := []string{}
	for kind, roles := range rules.Handoffs.RestrictedRouting {
		if contains(roles, r.role) {
			routed = append(routed, kind)
		}
	}
	err = add(func(debrief, title, id, kind string) todo {
		what := rules.Handoffs.RestrictedLabels[kind]
		if what == "" {
			what = "no category"
		}
		t := asked("debrief-restricted-"+id, "Review Restricted Incident",
			"“"+title+"” is a restricted incident ("+what+") awaiting first-touch review.", category, "critical", title, "Review", "/debriefs/"+debrief)
		t.StatusTone = "danger"
		return t
	}, `SELECT d.id, d.title, d.id, COALESCE(d.restricted_incident_category, ''), d.updated_at `+from+` AND d.is_restricted_incident AND d.status = 'restricted_incident'`+
		unanswered+` AND (`+at(1)+` OR d.restricted_incident_category = ANY(`+at(2)+`)) ORDER BY d.date DESC, d.id`, with(r.role == adminRole, routed)...)
	return out, err
}

// followUpTodos is follow_up_todos: the Staff Activity follow-ups waiting on
// the reader.
func followUpTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	found, err := staffactivity.Waiting(ctx, s.db, r.p, func() time.Time { return r.now })
	if err != nil {
		return nil, err
	}
	var out []todo
	for _, f := range found {
		t := asked("staff-follow-up-"+f.ID, f.Title, truncateRunes(f.Detail, 180), "Team Leadership", "medium", "Staff Activity · "+f.Status, "Open", "/staff-activity/follow-ups/"+f.ID)
		if f.Priority == "high" || f.Priority == "low" {
			t.Priority = f.Priority
		}
		due := *dateOf(f.Due)
		t.StatusTone, t.DueLabel, t.DueTone, t.Due = "warning", dayMonth(due), "warning", &due
		if due.Before(r.today) {
			t.Priority, t.StatusKey, t.StatusLabel, t.StatusTone, t.DueTone = "critical", "overdue", "Overdue", "danger", "danger"
		}
		out = append(out, t)
	}
	return out, nil
}

// myTargetTodos is _my_target_todos: each area of the reader's own targets
// behind pace this month, as My Targets lists them.
func myTargetTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if !contains([]string{"CCEO", leadRole, coordinatorRole}, r.role) {
		return nil, nil
	}
	behind, err := mytargets.Focus(ctx, s.db, r.p, r.now)
	if err != nil {
		return nil, err
	}
	var out []todo
	for _, b := range behind {
		t := asked("target-"+strings.ReplaceAll(strings.ToLower(b.Area), " ", "-"), "Recover "+b.Area+" target",
			fmt.Sprintf("%d of %d this month — %s.", b.Achieved, b.Target, b.Reason), "My Targets", "medium", "My Targets", b.ActionLabel, b.ActionLink)
		if b.Status == "Off Track" {
			t.Priority, t.StatusTone = "high", "warning"
		}
		t.Due = &r.today
		out = append(out, t)
	}
	return out, nil
}

// hrShown is how many of HR's own matters the list holds.
const hrShown = 20

// hrExceptionTodos is _hr_exception_todos: what HR Today shows as waiting on
// HR. Its other queues are other people's work.
func hrExceptionTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if r.role != "HumanResources" && r.role != adminRole {
		return nil, nil
	}
	found, err := hrtoday.NewService(s.db, func() time.Time { return r.now }).WaitingOnHR(ctx, r.p)
	if err != nil {
		return nil, err
	}
	var out []todo
	for _, x := range found[:min(len(found), hrShown)] {
		h := fnv.New32a()
		_, _ = h.Write([]byte(x.URL + x.Detail))
		linked := x.Person
		if linked == "" {
			linked = x.Detail
		}
		t := asked(fmt.Sprintf("hrx-%s-%08d", x.Kind, h.Sum32()%1e8), x.Title, x.Detail, "People", "medium", linked, "Open", x.URL)
		if x.Severity == "critical" || x.Severity == "high" {
			t.Priority = "high"
		}
		t.StatusLabel, t.StatusTone = "Waiting on HR", "warning"
		if x.Due != "" {
			t.DueLabel = x.Due
		}
		if x.Severity == "critical" {
			t.DueTone = "danger"
		}
		out = append(out, t)
	}
	return out, nil
}
