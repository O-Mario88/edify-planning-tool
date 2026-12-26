package todos

import (
	"context"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

// review is an hr_performance_review row.
type review struct {
	id, staffID, reviewType, stage, status string
	due                                    *time.Time
	// talk is where the open window's conversation stands.
	talk conversation
}

// conversation is performance_engine.conversation_progress of one review:
// whether the window's figures are frozen, its sign-off, whether the employee
// has spoken since, and how many of the priorities the manager has rated.
type conversation struct {
	frozen, signedOff, reflected bool
	priorities, rated            int
}

// reviewee is one person the reader reviews.
type reviewee struct {
	staffID string
	name    *string
}

// reviewerTodos is hr.review_todos.reviewer_todos over
// performance_engine.team_review_rows: priorities waiting on the reviewer,
// conversations the open window still asks for, and reviews past their due
// date.
func reviewerTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	var reviewable []string
	for reviewee, reviewers := range rules.Lead.ReviewerRoles {
		if contains(reviewers, r.role) {
			reviewable = append(reviewable, reviewee)
		}
	}
	if len(reviewable) == 0 || r.p.StaffProfileID == "" {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, `SELECT sp.id, u.name FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id
WHERE sp.id IN (SELECT supervisee_id FROM staff_supervisor_assignment WHERE supervisor_id = $1)
  AND u.active_role = ANY($2) AND sp.deleted_at IS NULL AND NOT (sp.id = $1) AND u.deleted_at IS NULL
ORDER BY u.name ASC`, r.p.StaffProfileID, reviewable)
	if err != nil {
		return nil, err
	}
	people, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (reviewee, error) {
		var p reviewee
		return p, row.Scan(&p.staffID, &p.name)
	})
	if err != nil || len(people) == 0 {
		return nil, err
	}
	ids := make([]string, len(people))
	for i, p := range people {
		ids[i] = p.staffID
	}
	window := "none"
	if err := s.db.QueryRow(ctx, `SELECT COALESCE((SELECT active_window FROM hr_performance_cycle WHERE fy = $1 ORDER BY id ASC LIMIT 1), 'none')`,
		r.fy).Scan(&window); err != nil {
		return nil, err
	}
	rows, err = s.db.Query(ctx, `
SELECT r.id, r.staff_id, r.review_type, r.stage, r.status, r.due_date, w.id IS NOT NULL, w.signed_off_at IS NOT NULL,
  (btrim(COALESCE(r.employee_reflection, '')) <> '' OR COALESCE(p.spoke, false)
    OR EXISTS (SELECT 1 FROM hr_value_commitment v WHERE v.review_id = r.id AND COALESCE(v.employee_reflection, '') <> ''))
    AND (r.employee_reflection_at IS NULL OR w.taken_at IS NULL OR r.employee_reflection_at >= w.taken_at),
  COALESCE(p.n, 0), COALESCE(p.rated, 0)
FROM hr_performance_review r LEFT JOIN hr_performance_snapshot w ON w.review_id = r.id AND w."window" = $3
LEFT JOIN LATERAL (SELECT count(*) AS n,
    count(*) FILTER (WHERE (COALESCE(q.manager_rating, '') <> '' OR btrim(COALESCE(q.manager_assessment, '')) <> '')
      AND (w.taken_at IS NULL OR q.updated_at >= w.taken_at)) AS rated,
    bool_or(btrim(COALESCE(q.employee_reflection, '')) <> '' OR COALESCE(q.employee_rating, '') <> '') AS spoke
  FROM hr_performance_priority q WHERE q.review_id = r.id) p ON true
WHERE r.staff_id = ANY($1) AND r.fy = $2 ORDER BY r.due_date ASC, r.created_at ASC`, ids, r.fy, window)
	if err != nil {
		return nil, err
	}
	reviews, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (review, error) {
		var v review
		err := row.Scan(&v.id, &v.staffID, &v.reviewType, &v.stage, &v.status, &v.due, &v.talk.frozen, &v.talk.signedOff,
			&v.talk.reflected, &v.talk.priorities, &v.talk.rated)
		if v.due != nil {
			v.due = dateOf(*v.due)
		}
		return v, err
	})
	if err != nil {
		return nil, err
	}
	return reviewRows(r, people, reviews, window)
}

// reviewRows turns team_review_rows into reviewer_todos' rows.
func reviewRows(r *reader, people []reviewee, reviews []review, window string) ([]todo, error) {
	byStaff := map[string][]review{}
	annual := map[string]review{}
	for _, v := range reviews {
		byStaff[v.staffID] = append(byStaff[v.staffID], v)
		if _, ok := annual[v.staffID]; !ok && v.reviewType == rules.TargetReviewType {
			annual[v.staffID] = v
		}
	}
	var out []todo
	for _, p := range people {
		name := pyStr(p.name)
		v, hasAnnual := annual[p.staffID]
		hold := hasAnnual && contains(rules.Lead.ConversationWindows, window) && v.talk.frozen && !v.talk.signedOff &&
			!contains(rules.Lead.ReviewStagesBeforeConversation, v.stage)
		var overdue []review
		for _, late := range byStaff[p.staffID] {
			if late.due != nil && late.due.Before(r.today) && !contains(rules.Lead.ReviewDoneStages, late.stage) &&
				!contains(rules.Lead.ReviewClosedStatuses, late.status) {
				overdue = append(overdue, late)
			}
		}
		annualOverdue := false
		for _, late := range overdue {
			annualOverdue = annualOverdue || (hasAnnual && late.id == v.id)
		}
		waiting := hasAnnual && v.stage == rules.Lead.ReviewStageManagerReview
		var due *time.Time
		if annualOverdue {
			due = v.due
		}
		if hold {
			t := reviewRow(r, "review-hold-"+v.id+"-"+window, "Hold the "+rules.Lead.ConversationWindowLabels[window]+" conversation with "+name, p.staffID, name, due, annualOverdue)
			t.Description, t.Described = v.talk.left(name), true
			out = append(out, t)
		}
		if waiting {
			out = append(out, reviewRow(r, "review-agree-"+v.id, "Review "+name+"'s priorities", p.staffID, name, due, annualOverdue))
		}
		for _, late := range overdue {
			if hasAnnual && late.id == v.id && (waiting || hold) {
				continue
			}
			out = append(out, reviewRow(r, "review-overdue-"+late.id, "Complete "+name+"'s overdue performance review", p.staffID, name, late.due, true))
		}
	}
	return out, nil
}

// left is what the open window's conversation still lacks, in words
// (_conversation_left).
func (c conversation) left(name string) string {
	rated := strconv.Itoa(c.rated) + " of " + strconv.Itoa(c.priorities) + " manager columns saved."
	switch {
	case !c.reflected:
		return "Waiting for " + name + "'s reflection · " + rated
	case c.rated < c.priorities:
		return rated + " Rate each priority, then sign off to lock the record."
	}
	return "Every column is saved. Sign the conversation off to lock the record."
}

func reviewRow(r *reader, key, title, staffID, name string, due *time.Time, overdue bool) todo {
	t := todo{ID: key, Title: title, Category: rules.Lead.ReviewCategory, Priority: "medium", StatusKey: "waiting_me",
		Actionable: true, Linked: name, ActionLabel: "Open conversation",
		ActionURL: "/performance-conversation?staff=" + staffID, Shape: "/performance-conversation?staff={id}", Due: due}
	t.StatusLabel, t.StatusTone, t.DueLabel, t.DueTone = "Waiting on Me", "warning", "—", "neutral"
	if due != nil {
		t.DueLabel, t.DueTone = dayMonth(*due), "warning"
	}
	if overdue {
		t.Priority, t.StatusKey, t.StatusLabel, t.StatusTone, t.DueTone = "high", "overdue", "Overdue", "danger", "danger"
	}
	if t.Due == nil {
		today := r.today
		t.Due = &today
	}
	return t
}
