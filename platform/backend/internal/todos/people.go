package todos

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrforms"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrregister"
)

const staffCategory = "Staff"

// peopleTodos is what staffing asks of the reader outside Human Resources
// (whose own list comes from HR Today): a vacancy to decide, a new employee
// to confirm as ready, and their own priorities to send.
func peopleTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	var out []todo
	each := func(what, query string, args []any, add func(id, a, b string)) error {
		rows, err := s.db.Query(ctx, query, args...)
		if err != nil {
			return fmt.Errorf("todos: reading %s: %w", what, err)
		}
		var id, a, b string
		if _, err := pgx.ForEachRow(rows, []any{&id, &a, &b}, func() error { add(id, a, b); return nil }); err != nil {
			return fmt.Errorf("todos: reading %s: %w", what, err)
		}
		return nil
	}
	if r.role == cdRole || r.role == rvpRole {
		where, args, err := hrregister.PeopleReachCountryRows(ctx, s.db, r.p, "v.country", []any{r.p.UserID})
		if err != nil {
			return nil, err
		}
		whose := hrforms.VacancyForRegion
		if r.role == cdRole {
			whose = "NOT " + whose
		}
		if err := each("the vacancies to decide", `SELECT v.id, v.role, v.country FROM hr_vacancy v WHERE v.status = 'pending_approval' AND v.requested_by_id IS DISTINCT FROM $1 AND `+whose+` AND `+where+`
ORDER BY v.created_at, v.id LIMIT 10`, args, func(id, role, country string) {
			out = append(out, asked("vacancy-"+id, "Decide a Vacancy", "Human Resources asks for a "+role+" in "+country+". Approve it or decline it.", staffCategory, "high", role+" · "+country, "Decide", "/recruitment"))
		}); err != nil {
			return nil, err
		}
	}
	if r.p.InActingAppointment {
		return out, nil // what follows is the person's own, not the seat's
	}
	if r.role == cdRole || r.role == rvpRole || r.role == leadRole {
		if err := each("the new employees to confirm", `SELECT p.id, u.name, '' FROM hr_onboarding_plan p JOIN staff_profile sp ON sp.id = p.staff_id JOIN "user" u ON u.id = sp.user_id
WHERE p.status = 'supervisor_review' AND sp.deleted_at IS NULL AND u.deleted_at IS NULL AND u.id <> $1
  AND EXISTS (SELECT 1 FROM staff_supervisor_assignment l JOIN staff_profile m ON m.id = l.supervisor_id WHERE l.supervisee_id = sp.id AND m.user_id = $1) ORDER BY p.updated_at, p.id LIMIT 10`,
			[]any{r.p.UserID}, func(id, name, _ string) {
				out = append(out, asked("onboarding-"+id, "Confirm a New Employee Is Ready", "Human Resources asks whether "+name+" has finished onboarding.", staffCategory, "high", name, "Answer", "/onboarding"))
			}); err != nil {
			return nil, err
		}
	}
	return out, each("the priorities to send", `SELECT r.id, r.fy, '' FROM hr_performance_review r JOIN staff_profile sp ON sp.id = r.staff_id
WHERE sp.user_id = $1 AND r.fy = $2 AND r.review_type = 'annual_priorities' AND r.stage IN ('priorities_draft', 'not_started') AND EXISTS (SELECT 1 FROM hr_performance_priority x WHERE x.review_id = r.id)
ORDER BY r.id LIMIT 1`, []any{r.p.UserID, r.fy}, func(id, fy, _ string) {
		out = append(out, asked("priorities-"+id, "Send Your Priorities to Your Manager", "Read your FY"+fy+" priorities and send them to be agreed.", staffCategory, "medium", "FY"+fy, "Open", "/performance-conversation"))
	})
}
