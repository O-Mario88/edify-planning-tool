package todos

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ccelead"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partneroversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/planningmonitor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ssaverify"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/teamtargets"
)

// The Programme Lead's team and collaboration work, and the Country
// Director's and Vice President's turn of the same builders.

// handoffsShown is how many rows of one kind these lists hold; the pages
// list the rest.
const handoffsShown = 8

// derived is derived_rows.todo_row: a row dated by due, or by today with no
// date on it.
func derived(r *reader, id, title, description, category, priority, linked, label, url string, due *time.Time) todo {
	t := derivedWords(asked(id, title, truncateRunes(description, 180), category, priority, linked, label, url), due, r.today)
	t.Due = &r.today
	if due != nil {
		t.Due = due
	}
	return t
}

// openWith is a page with its query, in the order given and without what is
// empty.
func openWith(path string, pairs ...string) string {
	q := make([]string, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			q = append(q, pairs[i]+"="+url.QueryEscape(pairs[i+1]))
		}
	}
	return path + "?" + strings.Join(q, "&")
}

func dayOf(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	return dateOf(*t)
}

// teamTargetTodos is _team_target_todos: the officers far behind, the
// catch-up plans to decide and the missing Activity SF IDs of the reader's
// own team, as Team Targets counts them.
func teamTargetTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if r.role != leadRole {
		return nil, nil
	}
	behind, missing, err := teamtargets.Attention(ctx, s.db, r.p, r.now)
	if err != nil {
		return nil, err
	}
	const category, page = "Team Targets", "/team-targets"
	var out []todo
	for _, m := range behind {
		out = append(out, derived(r, "team-risk-"+m.UserID, "Review high-risk CCEO — "+m.Name,
			fmt.Sprintf("%d%% vs expected pace %d%% (%s). Open the recovery queue.", m.Percent, m.Pace, m.Status), category, "high", "Team Targets", "Review", page, nil))
	}
	var plans int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM target_catchup_plan WHERE pl_user_id = $1 AND status = 'submitted'`, r.p.UserID).Scan(&plans); err != nil {
		return nil, err
	}
	if plans > 0 {
		t := derived(r, "team-catchup-queue", "Approve "+plural(plans, "catch-up plan"), "Submitted recovery plans are waiting for your decision.",
			category, "high", "Recovery queue", "Open Queue", page, nil)
		t.StatusTone = "info"
		out = append(out, t)
	}
	if missing >= teamTargetsMissingSFIDs {
		out = append(out, derived(r, "team-sfid-backlog", fmt.Sprintf("Follow up %d missing Activity SF IDs", missing),
			"Completed team activities are not credited until the Activity SF ID is entered.", category, "medium", "SF ID backlog", "Open Backlog", page, nil))
	}
	return out, nil
}

// regionalEngagementTodos is _cce_leadership_todos: the Regional Lead's own
// month, the training feedback a Programme Lead has to acknowledge, and the
// reports the Vice President reviews.
func regionalEngagementTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	const category = "CCE leadership"
	switch r.role {
	case regionalLeadRole:
		return regionalLeadTodos(ctx, s, r)
	case rvpRole:
		reports, err := ccelead.ToReview(ctx, s.db, r.p, r.now, handoffsShown)
		if err != nil {
			return nil, err
		}
		var out []todo
		for _, x := range reports {
			summary, where := x.Summary, strings.Join(x.Countries, ", ")
			if summary == "" {
				summary = "A Regional Lead submitted a monthly report."
			}
			if where == "" {
				where = "Region"
			}
			out = append(out, derived(r, "cce-report-review-"+x.ID, "Review the "+x.Period.Format("January")+" CCE report", summary, category, "high", where,
				"Review", "/cce-leadership/reports", nil))
		}
		return out, nil
	case leadRole:
		if r.p.StaffProfileID == "" {
			return nil, nil
		}
		return rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
			var id, subject, country string
			if err := row.Scan(&id, &subject, &country); err != nil {
				return todo{}, err
			}
			return derived(r, "cce-feedback-"+id, "Acknowledge training feedback", subject, category, "high", country, "Acknowledge", "/cce-leadership/feedback", nil), nil
		}, `SELECT id, COALESCE(subject, ''), COALESCE(NULLIF(country, ''), 'Training feedback') FROM cce_regional_engagement
WHERE kind = 'training_observation' AND feedback_shared_at IS NOT NULL AND acknowledged_at IS NULL AND $1 = ANY(program_lead_ids)
ORDER BY held_on DESC, created_at DESC LIMIT $2`, r.p.StaffProfileID, handoffsShown)
	}
	return nil, nil
}

// milestonesNamed is how many team targets get a row before the rest fold
// into one.
const milestonesNamed = 5

// distributionTodos is distribution_todos: the approved team targets not yet
// shared out within the reader's team, and the approved shares whose
// quarterly spread waits for them.
func distributionTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	staff := r.p.StaffProfileID
	if r.role != leadRole || staff == "" {
		return nil, nil
	}
	const (
		category = "Strategic Direction"
		cycle    = ` JOIN hr_priority_milestone m ON m.id = a.milestone_id JOIN hr_strategic_priority p ON p.id = m.priority_id
JOIN hr_strategic_priority_cycle c ON c.id = p.cycle_id AND c.status <> 'archived'`
	)
	page := func(fy string) string { return "/target-distribution/team?fy=" + url.QueryEscape(fy) }
	type target struct {
		ID, Title, FY string
		Started       bool
	}
	rows, err := s.db.Query(ctx, `SELECT a.id, m.title, p.fy, k.live > 0 FROM hr_milestone_allocation a`+cycle+`
CROSS JOIN LATERAL (SELECT count(*) FILTER (WHERE x.status NOT IN ('rejected', 'superseded')) live, count(*) FILTER (WHERE x.status = 'approved') approved
  FROM hr_milestone_allocation x WHERE x.parent_id = a.id) k
WHERE a.allocated_to_type = 'team' AND a.team_id = $1 AND a.status = 'approved' AND m.active AND (k.live = 0 OR k.approved < k.live)
ORDER BY p.fy, p.sequence, m.source_order, a.id`, staff)
	if err != nil {
		return nil, err
	}
	open, err := pgx.CollectRows(rows, pgx.RowToStructByPos[target])
	if err != nil {
		return nil, err
	}
	var out []todo
	named := min(len(open), milestonesNamed)
	for _, x := range open[:named] {
		words, action := "Impact Assessment approved this target for your team. Distribute it across yourself and your officers.", "Distribute"
		if x.Started {
			words, action = "Your team's distribution is drafted but not approved: balance it across yourself and your officers, then approve it.", "Continue distribution"
		}
		out = append(out, derived(r, "distribution-team-"+x.ID, "Distribute your FY"+x.FY+" team target — "+x.Title, words, category, "high", x.Title, action, page(x.FY), nil))
	}
	if rest := open[named:]; len(rest) > 0 {
		var years []string
		for _, x := range rest {
			if !contains(years, x.FY) {
				years = append(years, x.FY)
			}
		}
		out = append(out, derived(r, "distribution-team-more-"+staff, "Distribute "+plural(len(rest), "more team target"),
			"Further targets Impact Assessment approved for your team are not distributed within the team yet (FY"+strings.Join(years, ", FY")+").",
			category, "high", "Team Target Distribution", "Open distribution", page(years[0]), nil))
	}
	spreads, err := rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
		var holder, name, fy string
		var targets []string
		if err := row.Scan(&holder, &name, &fy, &targets); err != nil {
			return todo{}, err
		}
		title := "Approve " + name + "'s quarterly spread"
		if holder == staff {
			title = "Approve your own quarterly spread"
		}
		words := plural(len(targets), "approved target") + " waiting for a quarterly spread: " + strings.Join(targets[:min(len(targets), 3)], "; ")
		if len(targets) > 3 {
			words += "…"
		}
		return derived(r, "distribution-spread-"+holder, title, words, category, "medium", name, "Approve spread", page(fy), nil), nil
	}, `SELECT a.employee_id, COALESCE(NULLIF(max(u.name), ''), 'an officer'), min(p.fy), array_agg(m.title ORDER BY p.fy, m.title)
FROM hr_milestone_allocation a JOIN hr_milestone_allocation t ON t.id = a.parent_id AND t.allocated_to_type = 'team' AND t.team_id = $1 AND t.status = 'approved'`+cycle+`
JOIN staff_profile sp ON sp.id = a.employee_id LEFT JOIN "user" u ON u.id = sp.user_id
WHERE a.allocated_to_type = 'employee' AND a.status = 'approved' AND a.quarter_status IS DISTINCT FROM 'approved'
GROUP BY a.employee_id ORDER BY 2, 1`, staff)
	return append(out, spreads...), err
}

// partnerEngagementTodos is partner_engagement_todos: the follow-ups the
// reader promised a partner, the Regional Lead's observations a lead has to
// take up, and the flags they acknowledged and have not resolved.
func partnerEngagementTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if r.role != leadRole && r.role != cdRole {
		return nil, nil
	}
	const category = "Collaboration"
	out, err := rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
		var id, partner, name, agreed string
		var due time.Time
		if err := row.Scan(&id, &partner, &name, &agreed, &due); err != nil {
			return todo{}, err
		}
		priority := "medium"
		if dateOf(due).Before(r.today) {
			priority = "high"
		}
		return derived(r, "pengage-followup-"+id, "Follow up "+name+" on the agreed improvements", agreed, category, priority, name, "Follow up",
			openWith("/partners/"+partner, "engagement", id, "step", "follow-up"), dateOf(due)), nil
	}, `SELECT e.id, e.partner_id, COALESCE(p.name, 'the partner'), COALESCE(NULLIF(e.agreed_improvements, ''), e.subject, ''), e.follow_up_due
FROM partner_engagement e LEFT JOIN partner p ON p.id = e.partner_id
WHERE e.author_id = $1 AND e.follow_up_due <= $2 AND e.follow_up_done_at IS NULL ORDER BY e.follow_up_due, e.created_at LIMIT $3`, r.p.UserID, r.today, handoffsShown)
	if err != nil || r.role != leadRole {
		return out, err
	}
	seen, err := partneroversight.OpenObservations(ctx, s.db, r.p, "")
	if err != nil {
		return nil, err
	}
	for _, o := range seen[:min(len(seen), handoffsShown)] {
		out = append(out, derived(r, "pengage-observation-"+o.ID, "Follow up "+o.PartnerName+" on the Regional Lead's observation", o.Recommendation+": "+o.Said,
			category, "high", o.PartnerName, "Record engagement", openWith("/partners/"+o.Partner, "record", "1", "source", o.ID), nil))
	}
	flags, err := rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
		var id, note, priority, scope string
		if err := row.Scan(&id, &note, &priority, &scope); err != nil {
			return todo{}, err
		}
		if priority != "high" {
			priority = "medium"
		}
		return derived(r, "cdflag-resolve-"+id, "Resolve the Country Director's flag", note, category, priority, scope, "Resolve",
			openWith("/quality-checks", "resolve", id), nil), nil
	}, `SELECT id, COALESCE(NULLIF(note, ''), recommended_action, ''), priority, COALESCE(NULLIF(scope_name, ''), 'Quality flag') FROM cd_flag
WHERE assigned_to_user_id = $1 AND status = 'acknowledged' ORDER BY created_at, id LIMIT $2`, r.p.UserID, handoffsShown)
	return append(out, flags...), err
}

// followUpsRead is how many planning follow-ups the list holds.
const followUpsRead = 25

// executionVerbs are the titles of the execution follow-ups that ask a lead
// for something other than speaking to an officer (ExecutionIssue.todo_verb).
var executionVerbs = map[string]string{
	"exec_pl_review_backlog": "Clear the PL Review Backlog",
	"exec_partner_gap":       "Follow Up the Partner's Execution",
}

// planningFollowUpTodos is followup_todos: the gaps the Country Director
// sent this lead, and the ones a lead returned to the Director of their
// country.
func planningFollowUpTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	switch r.role {
	case leadRole:
		return rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
			var id, issue, module, subject, priority, fy, kind, period, officer string
			var left, needed int
			var start time.Time
			var due *time.Time
			if err := row.Scan(&id, &issue, &module, &subject, &left, &needed, &period, &priority, &fy, &kind, &start, &officer, &due); err != nil {
				return todo{}, err
			}
			label, _ := planningmonitor.FollowUpIssue(issue)
			title, words := "Follow Up with CCEO on Planning Gap", ""
			if module == "execution" {
				if label == "" {
					label = "Execution gap"
				}
				if title = executionVerbs[issue]; title == "" {
					title = "Follow Up with CCEO on Execution Gap"
				}
				words = fmt.Sprintf("%s · %s · %s open (%s)", label, subject, thousands(left), period)
			} else {
				if label == "" {
					label = "Planning gap"
				}
				words = fmt.Sprintf("%s · %s · %s of %s remaining (%s)", label, subject, thousands(left), thousands(needed), period)
			}
			switch priority {
			case "critical":
			case "high", "attention":
				priority = "high"
			default:
				priority = "medium"
			}
			return derived(r, "cpofu-"+id, title, words, "Team Leadership", priority, subject, "Open",
				planningmonitor.TeamOversightLink(id, fy, kind, start, officer), dayOf(due)), nil
		}, `SELECT id, issue_type, module, COALESCE(NULLIF(activity_label, ''), NULLIF(partner_name, ''), NULLIF(cceo_name, ''), NULLIF(school_name, ''), 'your team'),
  remaining_value::int, required_value::int, period_label, priority, fy, period_type, period_start, COALESCE(cceo_staff_id, ''), due_date FROM planning_oversight_follow_up
WHERE program_lead_user_id = $1 AND status IN ('sent_to_pl', 'acknowledged', 'escalated') ORDER BY due_date, assigned_at LIMIT $2`, r.p.UserID, followUpsRead)
	case cdRole:
		in := r.scope.Country
		return rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
			var id, issue, module, lead, reason string
			var due *time.Time
			if err := row.Scan(&id, &issue, &module, &lead, &reason, &due); err != nil {
				return todo{}, err
			}
			title := "Clarify Planning Follow-Up"
			if module == "execution" {
				title = "Clarify Execution Follow-Up"
			}
			label, _ := planningmonitor.FollowUpIssue(issue)
			if label == "" {
				label = issue
			}
			return derived(r, "cpofu-back-"+id, title, lead+" returned “"+label+"”: "+reason, "Leadership", "high", lead, "Clarify",
				"/country-planning-oversight/drawer?kind=followups&focus="+id, dayOf(due)), nil
		}, `SELECT id, issue_type, module, program_lead_name, returned_reason, due_date FROM planning_oversight_follow_up
WHERE status = 'returned_for_clarification' AND ($1 = '' OR country = $1) ORDER BY returned_at, id LIMIT $2`, in, followUpsRead)
	}
	return nil, nil
}

// leadGuidanceTodos is guidance_todos for the lead: their issued guidance
// whose review day has come.
func leadGuidanceTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	return rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
		var id, title, fy string
		var review time.Time
		var sent, answered int
		if err := row.Scan(&id, &title, &fy, &review, &sent, &answered); err != nil {
			return todo{}, err
		}
		words := fmt.Sprintf("%d of %d officers acknowledged", answered, sent)
		if waiting := sent - answered; waiting > 0 {
			words += "; " + strconv.Itoa(waiting) + " still to answer."
		} else {
			words += "."
		}
		priority, due := "medium", dateOf(review)
		if due.Before(r.today) {
			priority = "high"
		}
		return derived(r, "guidance-review-"+id, "Review guidance responses — "+title, words, "Strategic Direction", priority, title, "Review",
			openWith("/priorities/guidance", "fy", fy, "open", id, "step", "review"), due), nil
	}, `SELECT g.id, g.title, g.fy, g.review_on, (SELECT count(*) FROM cce_team_guidance_receipt x WHERE x.guidance_id = g.id),
  (SELECT count(*) FROM cce_team_guidance_receipt x WHERE x.guidance_id = g.id AND x.acknowledged_at IS NOT NULL) FROM cce_team_guidance g
WHERE g.author_id = $1 AND g.issued_at IS NOT NULL AND g.withdrawn_at IS NULL AND g.review_on <= $2 ORDER BY g.review_on, g.created_at LIMIT $3`, r.p.UserID, r.today, handoffsShown)
}

// draftReminderDays is how old an unshared coaching note is before it is
// asked for.
const draftReminderDays = 2

// leadAuthoredCoachingTodos is the lead's own notes to share and agreed
// actions to follow up, with officers still on their team. names are the
// team's, by staff profile.
func leadAuthoredCoachingTodos(ctx context.Context, s *Service, r *reader, names map[string]string) ([]todo, error) {
	team := make([]string, 0, len(names))
	for id := range names {
		team = append(team, id)
	}
	if len(team) == 0 {
		return nil, nil
	}
	const page = "/team/coaching"
	drafts, err := rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
		var id, officer, subject string
		if err := row.Scan(&id, &officer, &subject); err != nil {
			return todo{}, err
		}
		name := names[officer]
		return derived(r, "coaching-share-"+id, "Share coaching notes with "+name, subject, rules.Lead.CoachingCategory, "medium", name, "Share",
			openWith(page, "open", id, "step", "share"), nil), nil
	}, `SELECT id, cceo_staff_id, subject FROM cce_cceo_coaching WHERE author_id = $1 AND cceo_staff_id = ANY($2) AND shared_at IS NULL AND created_at <= $3
ORDER BY held_on, created_at LIMIT $4`, r.p.UserID, team, r.now.AddDate(0, 0, -draftReminderDays), handoffsShown)
	if err != nil {
		return nil, err
	}
	due, err := rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
		var id, officer, agreed string
		var on time.Time
		if err := row.Scan(&id, &officer, &agreed, &on); err != nil {
			return todo{}, err
		}
		name := names[officer]
		return derived(r, "coaching-follow-up-"+id, "Follow up agreed actions with "+name, agreed, rules.Lead.CoachingCategory, "high", name, "Follow up",
			openWith(page, "open", id, "step", "follow-up"), dateOf(on)), nil
	}, `SELECT id, cceo_staff_id, COALESCE(NULLIF(agreed_actions, ''), subject), follow_up_due FROM cce_cceo_coaching
WHERE author_id = $1 AND cceo_staff_id = ANY($2) AND follow_up_due <= $3 AND follow_up_done_at IS NULL ORDER BY follow_up_due, created_at LIMIT $4`,
		r.p.UserID, team, r.today, handoffsShown)
	return append(drafts, due...), err
}

// regionalCoachingTodos is the coaching the Regional Lead shared with this
// Programme Lead, to acknowledge.
func regionalCoachingTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if r.p.StaffProfileID == "" {
		return nil, nil
	}
	return rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
		var id, subject, agreed string
		var due *time.Time
		if err := row.Scan(&id, &subject, &agreed, &due); err != nil {
			return todo{}, err
		}
		t := derived(r, "cce-pl-coaching-"+id, "Acknowledge Regional Lead coaching", agreed, "Collaboration", "high", subject, "Acknowledge",
			openWith("/cce-leadership/coaching", "open", id), dayOf(due))
		if t.StatusKey == "overdue" {
			// The day the actions are due, not the day to acknowledge them by.
			t.StatusKey, t.StatusLabel, t.StatusTone, t.DueTone = "waiting_me", "Waiting on Me", "warning", "warning"
		}
		return t, nil
	}, `SELECT id, subject, COALESCE(NULLIF(agreed_actions, ''), subject), follow_up_due FROM cce_regional_engagement
WHERE kind = 'pl_coaching' AND feedback_shared_at IS NOT NULL AND acknowledged_at IS NULL AND $1 = ANY(program_lead_ids)
ORDER BY held_on, created_at LIMIT $2`, r.p.StaffProfileID, handoffsShown)
}

// verifyDays is how long a score may wait for the person who confirms it.
const verifyDays = 7

// ssaConfirmTodos is collection_todos' row for the scores the reader is the
// one to confirm (_lead_rows, _fallback_rows), by the verification page's
// own rule.
func ssaConfirmTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	n, oldest, err := ssaverify.Decidable(ctx, s.db, r.p, r.scope)
	if err != nil || n == 0 {
		return nil, err
	}
	id, title, words := "ssa-lead-confirm", "Confirm "+plural(n, "SSA record")+" your officers entered",
		"Your officers' SSA scores count once you confirm them. Scores keyed on a visit are confirmed when you approve the visit."
	if r.role == cdRole {
		id, title, words = "ssa-cd-fallback", "Confirm "+plural(n, "SSA record")+" Impact Assessment collected",
			"Scores an Impact Assessment officer keyed cannot be confirmed by that officer; you are the fallback verifier."
	}
	t := asked(id, title, words, "Baseline & Field Data", "high", plural(n, "record"), "Open SSA Verification", "/ssa/verification/")
	t.StatusTone, t.Due = "warning", &r.today
	if oldest != nil {
		due := localDate(*oldest).AddDate(0, 0, verifyDays)
		t.Due, t.DueLabel = &due, "Since "+dayMonth(due)
		if due.Before(r.today) {
			t.StatusKey, t.StatusLabel, t.StatusTone, t.DueTone = "overdue", "Overdue", "danger", "danger"
		}
	}
	return []todo{t}, nil
}
