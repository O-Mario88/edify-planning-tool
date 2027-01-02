package todos

import (
	"context"
	"fmt"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ccelead"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/trainingsummary"
)

// leadRole is the Programme Lead (EdifyRole.COUNTRY_PROGRAM_LEAD).
const leadRole = "Program Lead"

// LeadRules are the vocabularies of the Programme Lead's builders
// (export_todos_rules.lead_rules).
type LeadRules struct {
	ReviewerRoles                  map[string][]string `json:"reviewer_roles"`
	ReviewCategory                 string              `json:"review_category"`
	ReviewStageManagerReview       string              `json:"review_stage_manager_review"`
	ReviewStagesBeforeConversation []string            `json:"review_stages_before_conversation"`
	ReviewDoneStages               []string            `json:"review_done_stages"`
	ReviewClosedStatuses           []string            `json:"review_closed_statuses"`
	ConversationWindows            []string            `json:"conversation_windows"`
	ConversationWindowLabels       map[string]string   `json:"conversation_window_labels"`
	CoachingCategory               string              `json:"coaching_category"`
	CoachingRowLimit               int                 `json:"coaching_row_limit"`
	OneToOneKind                   string              `json:"one_to_one_kind"`
	OneToOneDueDay                 int                 `json:"one_to_one_due_day"`
	LeadReviewableStatuses         []string            `json:"lead_reviewable_statuses"`
	AdvanceApproverPendingStatuses []string            `json:"advance_approver_pending_statuses"`
	CCEOBacklogStatuses            []string            `json:"cceo_backlog_statuses"`
	AnalyticsCompletedStatuses     []string            `json:"analytics_completed_statuses"`
	TeamTargetsCompletedStatuses   []string            `json:"team_targets_completed_statuses"`
	SSAPendingStatus               string              `json:"ssa_pending_status"`
}

// teamTargetsMissingSFIDs is the count of missing Salesforce IDs from which
// _team_target_todos raises its row.
const teamTargetsMissingSFIDs = 5

func init() {
	for name, build := range map[string]func(context.Context, *Service, *reader) ([]todo, error){
		"_pl_review_todos":       plReviewTodos,
		"_partner_invoice_todos": partnerInvoiceTodos,
		"_leave_todos":           leaveTodos,
		"_cd_flag_todos":         cdFlagTodos,
		"_pl_analytics_todos":    plAnalyticsTodos,
		"_team_target_todos":     teamTargetTodos,
		"_cce_leadership_todos":  regionalEngagementTodos,
		"apps.flags.escalation_todos:pl_escalation_todos":         leadEscalationTodos,
		"apps.hr.review_todos:reviewer_todos":                     reviewerTodos,
		"apps.hr.distribution_todos:distribution_todos":           distributionTodos,
		"apps.partners.engagement_todos:partner_engagement_todos": partnerEngagementTodos,
		"apps.planning.country_oversight.todos:followup_todos":    planningFollowUpTodos,
	} {
		register(name, build)
	}
}

func attendanceCategory(role string) string {
	if role == leadRole {
		return "Programme Implementation"
	}
	return "Planning"
}

// supervisees are the reader's direct supervisees' profile and account ids
// (StaffSupervisorAssignment.supervisor = the reader's profile).
func (s *Service) supervisees(ctx context.Context, r *reader) ([]string, error) {
	if r.p.StaffProfileID == "" {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, `SELECT sp.id, COALESCE(sp.user_id, '') FROM staff_supervisor_assignment a
JOIN staff_profile sp ON sp.id = a.supervisee_id WHERE a.supervisor_id = ANY($1) AND sp.id <> $2`, r.p.SupervisorIDs(), r.p.StaffProfileID)
	if err != nil {
		return nil, err
	}
	pairs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) ([2]string, error) {
		var p [2]string
		return p, row.Scan(&p[0], &p[1])
	})
	var ids []string
	for _, p := range pairs {
		for _, id := range p {
			if id != "" && !contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	return ids, err
}

// cdFlagTodos is _cd_flag_todos: open quality flags assigned to a Programme
// Lead or Impact Assessment, and overdue open flags followed up by a Country
// Director or Admin. Every other role has none.
func cdFlagTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	var out []todo
	if r.role == leadRole || r.role == roleIA {
		rows, err := s.db.Query(ctx, `
SELECT id, COALESCE(note, ''), COALESCE(priority, ''), COALESCE(due_date, ''), COALESCE(scope_name, '')
FROM cd_flag
WHERE assigned_to_user_id = $1 AND status = 'open'
ORDER BY created_at ASC
LIMIT 10`, r.p.UserID)
		if err != nil {
			return nil, err
		}
		got, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (todo, error) {
			var id, note, priority, dueRaw, scopeName string
			err := row.Scan(&id, &note, &priority, &dueRaw, &scopeName)
			desc := "A flag from the Country Director."
			if note != "" {
				desc = truncateRunes(note, 160)
			}
			prio := "high"
			if priority == "high" {
				prio = "critical"
			}
			dueLabel, dueTone := "—", "neutral"
			if dueRaw != "" {
				dueLabel, dueTone = dueRaw, "warning"
			}
			linked := scopeName
			if linked == "" {
				linked = "Quality flag"
			}
			var due *time.Time
			if parsed, perr := time.Parse("2006-01-02", dueRaw); perr == nil {
				due = dateOf(parsed)
			}
			return todo{
				ID: "cdflag-" + id, Title: "Respond to CD Flag",
				Description: desc, Described: true,
				Category: "Leadership", Priority: prio,
				StatusKey: "waiting_me", StatusLabel: "Waiting on Me", StatusTone: "warning",
				DueLabel: dueLabel, DueTone: dueTone,
				Linked: linked, ActionLabel: "Respond",
				ActionURL: "/quality-checks", Shape: "/quality-checks",
				Actionable: true, Due: due,
			}, err
		})
		if err != nil {
			return nil, err
		}
		out = append(out, got...)
	}
	if r.role == "CountryDirector" || r.role == "Admin" {
		rows, err := s.db.Query(ctx, `
SELECT id, COALESCE(due_date, ''), COALESCE(scope_name, '')
FROM cd_flag
WHERE status = 'open'
ORDER BY created_at ASC
LIMIT 50`)
		if err != nil {
			return nil, err
		}
		type flagRow struct{ id, dueRaw, scopeName string }
		flags, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (flagRow, error) {
			var f flagRow
			return f, row.Scan(&f.id, &f.dueRaw, &f.scopeName)
		})
		if err != nil {
			return nil, err
		}
		for _, f := range flags {
			parsed, perr := time.Parse("2006-01-02", f.dueRaw)
			if perr != nil {
				continue
			}
			due := dateOf(parsed)
			if !due.Before(r.today) {
				continue
			}
			scopeLabel := f.scopeName
			if scopeLabel == "" {
				scopeLabel = "A flag"
			}
			linked := f.scopeName
			if linked == "" {
				linked = "Quality flag"
			}
			dueStr := fmtDayMon(*due)
			out = append(out, todo{
				ID: "cdflag-overdue-" + f.id, Title: "Follow Up Overdue Flag",
				Description: fmt.Sprintf("%s was due %s and is still open.", scopeLabel, dueStr),
				Described:   true,
				Category:    "Leadership", Priority: "high",
				StatusKey: "overdue", StatusLabel: "Overdue", StatusTone: "danger",
				DueLabel: dueStr, DueTone: "warning",
				Linked: linked, ActionLabel: "Follow up",
				ActionURL: "/quality-checks", Shape: "/quality-checks",
				Actionable: true, Due: due,
			})
		}
	}
	return out, nil
}

// regionalLeadTodos is _cce_leadership_todos for the Regional Lead
// (ccelead.RegionalLeadTodos).
func regionalLeadTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	rows, err := ccelead.RegionalLeadTodos(ctx, s.db, r.p, r.now)
	if err != nil {
		return nil, err
	}
	out := make([]todo, len(rows))
	for i, c := range rows {
		due := c.Due
		if due == nil {
			due = &r.today
		}
		out[i] = todo{ID: c.ID, Title: c.Title, Description: c.Description, Category: "CCE leadership", Priority: c.Priority,
			StatusKey: c.StatusKey, StatusLabel: c.StatusLabel, StatusTone: c.StatusTone, DueLabel: c.DueLabel,
			DueTone: c.DueTone, Actionable: true, Linked: c.Linked, ActionLabel: c.ActionLabel, ActionURL: c.URL,
			Shape: c.URL, Due: due}
	}
	return out, nil
}

// regionalLeadRole is the CCE Regional Programme Lead.
const regionalLeadRole = "RegionalProgramLead"

// guidanceTodos is guidance_todos: for an officer, guidance to acknowledge is
// built directly; for a lead, draft or due-for-review guidance is built natively.
func guidanceTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if r.role == leadRole {
		return leadGuidanceTodos(ctx, s, r)
	}
	if r.role != "CCEO" {
		return nil, nil
	}
	return officerGuidanceTodos(ctx, s, r)
}

// coachingTodos is coaching_todos. An officer's coaching to acknowledge is
// built directly. For a lead, authored coaching drafts/follow-ups and the
// month's one-to-ones still to hold are built natively.
func coachingTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if r.role == "CCEO" {
		return officerCoachingTodos(ctx, s, r)
	}
	if r.role != leadRole {
		return nil, nil
	}
	regional, err := regionalCoachingTodos(ctx, s, r)
	if err != nil {
		return nil, err
	}
	members, err := trainingsummary.TeamMembers(ctx, s.db, r.p.StaffProfileID, r.now)
	if err != nil || len(members) == 0 {
		return regional, err
	}
	ids, names := make([]string, len(members)), map[string]string{}
	for i, m := range members {
		ids[i], names[m.StaffID] = m.StaffID, m.Name
		if m.Name == "" {
			names[m.StaffID] = "officer"
		}
	}
	authored, err := leadAuthoredCoachingTodos(ctx, s, r, names)
	if err != nil {
		return nil, err
	}
	authored = append(authored, regional...)
	start := time.Date(r.today.Year(), r.today.Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	monthEnd := end.AddDate(0, 0, -1)
	dueFrom := start.AddDate(0, 0, rules.Lead.OneToOneDueDay-1)
	rows, err := s.db.Query(ctx, `SELECT DISTINCT cceo_staff_id FROM cce_cceo_coaching
WHERE kind = $1 AND cceo_staff_id = ANY($2) AND held_on >= $3 AND held_on < $4`,
		rules.Lead.OneToOneKind, ids, start, end)
	if err != nil {
		return nil, err
	}
	held, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	if r.today.Before(dueFrom) {
		return authored, nil
	}
	priority := "medium"
	if r.today.Day() >= 20 {
		priority = "high"
	}
	status := "waiting_me"
	if monthEnd.Equal(r.today) {
		status = "due_today"
	}
	var out []todo
	for _, m := range members {
		if contains(held, m.StaffID) || len(out) == rules.Lead.CoachingRowLimit {
			continue
		}
		name := m.Name
		if name == "" {
			name = "officer"
		}
		q := url.Values{"open": {"new"}, "cceo": {m.StaffID}, "kind": {"one_to_one"}}
		due := monthEnd
		t := todo{ID: "coaching-one-to-one-" + start.Format("2006-01") + "-" + m.StaffID, Title: "Hold " + start.Format("January") + " one-to-one with " + name,
			Category: rules.Lead.CoachingCategory, Priority: priority, Actionable: true, Linked: name,
			ActionLabel: "Log one-to-one", ActionURL: "/team/coaching?" + pyURLEncode(q, "open", "cceo", "kind"),
			Shape: "/team/coaching?open=new&cceo={id}&kind=one_to_one", Due: &due}
		t = derivedWords(t, &due, r.today)
		t.StatusKey = status
		out = append(out, t)
	}
	return append(out, authored...), nil
}

// pyURLEncode is urlencode() of the keys in the order the dict gave them.
func pyURLEncode(q url.Values, keys ...string) string {
	out := ""
	for i, k := range keys {
		if i > 0 {
			out += "&"
		}
		out += url.QueryEscape(k) + "=" + url.QueryEscape(q.Get(k))
	}
	return out
}
