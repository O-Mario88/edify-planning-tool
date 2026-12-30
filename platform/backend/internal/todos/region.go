package todos

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

var briefingKinds = map[string]string{"weekly": "Weekly", "monthly": "Monthly", "quarterly": "Quarterly", "midyear": "Mid-Year", "annual": "Annual"}

// regionTodos is what the regional organization asks of the reader beyond
// its tasks: what waits for the Regional Vice President's answer, the
// milestones a holder's priorities have due, and the follow-ups online
// training still owes to schools.
func regionTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	// Most readers hold no position: one cheap question first.
	var held bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM org_structure.appointment WHERE user_id = $1 AND ended_at IS NULL)`, r.p.UserID).Scan(&held); err != nil || !held {
		return nil, err
	}
	access, err := orgstructure.Resolve(ctx, s.db, r.p, r.today)
	if err != nil {
		return nil, err
	}
	var out []todo
	add := func(id, title, linked, label, url, shape string, due *time.Time) {
		t := todo{ID: id, Title: title, Category: "Regional", Priority: "medium", StatusKey: "open", Actionable: true, StatusLabel: "Waiting for you", StatusTone: "warning",
			Linked: linked, ActionLabel: label, ActionURL: url, Shape: shape}
		if due != nil {
			t = withDue(t, r.today)
			t.Due = due
			if due.Before(r.today) {
				t.Priority, t.StatusLabel, t.StatusTone = "high", "Overdue", "danger"
			}
		}
		out = append(out, t)
	}
	money, err := orgstructure.SpendingWaiting(ctx, s.db, access)
	if err != nil {
		return nil, fmt.Errorf("todos: %w", err)
	}
	for _, x := range money {
		title := "Approve a Fund Request"
		if x.Accounts {
			title = "Approve Fund Accountability"
		}
		add("rfund-"+x.ID, title, x.Name+", "+x.What, "Review", "/regional/budget", "/regional/budget", nil)
	}
	for _, at := range access.Held {
		if access.Leads(at.RegionID) {
			rows, err := s.db.Query(ctx, `SELECT id::text, author_user_id, title FROM org_structure.recommendation WHERE region_id = $1::uuid AND status = 'open' ORDER BY created_at, id LIMIT 20`, at.RegionID)
			if err != nil {
				return nil, fmt.Errorf("todos: reading the recommendations: %w", err)
			}
			var id, who, title string
			if _, err := pgx.ForEachRow(rows, []any{&id, &who, &title}, func() error {
				add("radv-"+id, "Answer a Direct Report", title, "Answer", "/regional/direct-reports/"+who, "/regional/direct-reports/{id}", nil)
				return nil
			}); err != nil {
				return nil, fmt.Errorf("todos: reading the recommendations: %w", err)
			}
			rows, err = s.db.Query(ctx, `SELECT p.id::text, g.id::text, g.title FROM org_structure.goal_progress p JOIN org_structure.goal_share x ON x.id = p.share_id JOIN org_structure.goal g ON g.id = x.goal_id
 WHERE g.region_id = $1::uuid AND g.status = 'active' AND p.status = 'submitted' AND p.by_user_id <> $2 ORDER BY p.at, p.id LIMIT 20`, at.RegionID, r.p.UserID)
			if err != nil {
				return nil, fmt.Errorf("todos: reading the reported progress: %w", err)
			}
			if _, err := pgx.ForEachRow(rows, []any{&id, &who, &title}, func() error {
				add("rprog-"+id, "Accept Reported Progress", title, "Review", "/regional/priorities/"+who, "/regional/priorities/{id}", nil)
				return nil
			}); err != nil {
				return nil, fmt.Errorf("todos: reading the reported progress: %w", err)
			}
			rows, err = s.db.Query(ctx, `SELECT id::text, period, starts_on, ends_on FROM teacher_learning.report WHERE region_id = $1::uuid AND read_at IS NULL AND by_user_id <> $2 ORDER BY submitted_at, id LIMIT 20`, at.RegionID, r.p.UserID)
			if err != nil {
				return nil, fmt.Errorf("todos: reading the online learning reports: %w", err)
			}
			var starts, ends time.Time
			if _, err := pgx.ForEachRow(rows, []any{&id, &who, &starts, &ends}, func() error {
				add("rlearn-"+id, "Read an Online Learning Report", starts.Format("2 Jan")+" to "+ends.Format("2 Jan 2006"), "Read",
					"/teacher-learning/reports?tab="+who+"&start="+starts.Format(time.DateOnly), "/teacher-learning/reports", nil)
				return nil
			}); err != nil {
				return nil, fmt.Errorf("todos: reading the online learning reports: %w", err)
			}
			rows, err = s.db.Query(ctx, `SELECT id::text, kind, starts_on, ends_on FROM org_structure.briefing WHERE region_id = $1::uuid AND status = 'review' AND kind <> 'daily' ORDER BY ends_on DESC, kind LIMIT 20`, at.RegionID)
			if err != nil {
				return nil, fmt.Errorf("todos: reading the regional reports: %w", err)
			}
			if _, err := pgx.ForEachRow(rows, []any{&id, &who, &starts, &ends}, func() error {
				add("rbrief-"+id, "Review the "+briefingKinds[who]+" Report", starts.Format("2 Jan")+" to "+ends.Format("2 Jan 2006"), "Review", "/regional/briefings/"+id, "/regional/briefings/{id}", nil)
				return nil
			}); err != nil {
				return nil, fmt.Errorf("todos: reading the regional reports: %w", err)
			}
			continue
		}
		rows, err := s.db.Query(ctx, `SELECT m.id::text, g.id::text, m.title, m.due_on FROM org_structure.goal_milestone m JOIN org_structure.goal g ON g.id = m.goal_id AND g.status = 'active'
 JOIN org_structure.goal_share x ON x.goal_id = g.id AND x.status = 'active' WHERE g.region_id = $1::uuid AND x.user_id = $2 AND m.done_at IS NULL AND m.due_on <= $3::date + 14 ORDER BY m.due_on, m.id LIMIT 20`, at.RegionID, r.p.UserID, r.today)
		if err != nil {
			return nil, fmt.Errorf("todos: reading the milestones: %w", err)
		}
		var id, goal, title string
		var due time.Time
		if _, err := pgx.ForEachRow(rows, []any{&id, &goal, &title, &due}, func() error {
			add("rmile-"+id, "Reach a Milestone", title, "Open", "/regional/priorities/"+goal, "/regional/priorities/{id}", dateOf(due))
			return nil
		}); err != nil {
			return nil, fmt.Errorf("todos: reading the milestones: %w", err)
		}
		if !access.May(at.RegionID, orgstructure.OnlineManage) {
			continue
		}
		rows, err = s.db.Query(ctx, `SELECT o.session_id::text, o.school_id, sc.name, o.follow_up_due FROM org_structure.online_session_school o JOIN org_structure.online_session s ON s.id = o.session_id JOIN school sc ON sc.id = o.school_id
 WHERE s.region_id = $1::uuid AND o.follow_up <> '' AND o.follow_up_done_at IS NULL AND o.follow_up_due <= $2::date + 14 AND s.status <> 'cancelled' ORDER BY o.follow_up_due, o.school_id LIMIT 20`, at.RegionID, r.today)
		if err != nil {
			return nil, fmt.Errorf("todos: reading the training follow-ups: %w", err)
		}
		if _, err := pgx.ForEachRow(rows, []any{&id, &goal, &title, &due}, func() error {
			add("rfol-"+id+"-"+goal, "Follow Up Online Training", title, "Open", "/regional/online-training/sessions/"+id, "/regional/online-training/sessions/{id}", dateOf(due))
			return nil
		}); err != nil {
			return nil, fmt.Errorf("todos: reading the training follow-ups: %w", err)
		}
	}
	return out, nil
}

// technologyTodos is what EdTech asks of the reader: approvals, corrections,
// confirmations and the work a school needs.
func technologyTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if s.technology == nil {
		return nil, nil
	}
	list, err := s.technology(ctx, r.p)
	if err != nil {
		return nil, fmt.Errorf("todos: reading what EdTech asks: %w", err)
	}
	out := make([]todo, 0, len(list))
	for _, x := range list {
		t := todo{ID: x.ID, Title: x.Title, Category: "EdTech", Priority: "medium", StatusKey: "open", Actionable: true, StatusLabel: "Waiting for you", StatusTone: "warning",
			Linked: x.Linked, ActionLabel: x.Label, ActionURL: x.URL, Shape: "/edtech/"}
		if x.Category != "" {
			t.Category, t.Shape = x.Category, x.Shape
		}
		if x.Due != nil {
			t = withDue(t, r.today)
			t.Due = x.Due
			if x.Due.Before(r.today) {
				t.Priority, t.StatusLabel, t.StatusTone = "high", "Overdue", "danger"
			}
		}
		out = append(out, t)
	}
	return out, nil
}
