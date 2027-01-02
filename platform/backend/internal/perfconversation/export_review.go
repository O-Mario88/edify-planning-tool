package perfconversation

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// ReviewerRoles is REVIEWER_ROLE_FOR: the roles that review someone working
// in role.
func ReviewerRoles(role string) []string { return rules.ReviewerRoles[role] }

// ReviewedRoles is reviewees_of's reviewable roles: those a reader working in
// role reviews.
func ReviewedRoles(role string) []string {
	out := []string{}
	for reviewee, reviewers := range rules.ReviewerRoles {
		if slices.Contains(reviewers, role) {
			out = append(out, reviewee)
		}
	}
	slices.Sort(out)
	return out
}

// Reviews is review_authority.is_reviewer_of for the People record target
// (working in targetRole) and the reader's own People record viewer.
func Reviews(ctx context.Context, db schooldirectory.Querier, target, targetRole, viewer string, now time.Time) (bool, error) {
	if viewer == "" {
		return false, nil
	}
	return (&Service{db: db}).reviews(ctx, person{id: target, role: targetRole}, viewer, now)
}

// LiveStates are the onboarding states of someone who can review.
func LiveStates() []string { return slices.Clone(rules.LiveStates) }

// Reviewers are the accounts that review the People record staff, who works
// in role.
func Reviewers(ctx context.Context, db schooldirectory.Querier, staff, role string) ([]string, error) {
	rows, err := db.Query(ctx, `SELECT DISTINCT su.id FROM staff_supervisor_assignment l JOIN staff_profile sp ON sp.id = l.supervisor_id JOIN "user" su ON su.id = sp.user_id
WHERE l.supervisee_id = $1 AND sp.id <> $1 AND su.active_role = ANY($2) AND su.is_active AND su.deleted_at IS NULL AND sp.deleted_at IS NULL AND sp.onboarding_state = ANY($3)
ORDER BY su.id`, staff, ReviewerRoles(role), LiveStates())
	if err != nil {
		return nil, fmt.Errorf("perfconversation: reading the reviewers: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
