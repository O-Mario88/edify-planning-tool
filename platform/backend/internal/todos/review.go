package todos

import (
	"context"
	"strconv"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/perfconversation"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/reviewteam"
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
	staff, found, window, err := reviewteam.Team(ctx, s.db, reviewteam.Reader{Role: r.role, StaffID: r.p.StaffProfileID,
		Reviewable: perfconversation.ReviewedRoles(r.role), LiveStates: perfconversation.LiveStates()}, r.fy)
	if err != nil || len(staff) == 0 {
		return nil, err
	}
	people := make([]reviewee, len(staff))
	for i, p := range staff {
		people[i] = reviewee{staffID: p.StaffID, name: p.Name}
	}
	reviews := make([]review, len(found))
	for i, v := range found {
		reviews[i] = review{id: v.ID, staffID: v.StaffID, reviewType: v.Type, stage: v.Stage, status: v.Status, due: v.Due,
			talk: conversation{frozen: v.Frozen, signedOff: v.SignedOff != nil, reflected: v.Reflected, priorities: v.Priorities, rated: v.Rated}}
		if v.Due != nil {
			reviews[i].due = dateOf(*v.Due)
		}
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
