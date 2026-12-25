package actionsweep

// The two steps a person makes on a school action by hand
// (action_service.acknowledge and escalate): the recipient says they have
// it, or its sender raises it to their own supervisor.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
)

// ActiveStates are the states of an action somebody still owes.
var ActiveStates = []string{"open", "acknowledged", "in_progress", "blocked", "overdue", "escalated"}

// Action is one team_action as its steps read it.
type Action struct {
	ID, ConditionKey, State, School, Requested, Sender, Recipient string
}

// ReadAction reads the action, held for the step when lock is set; nil when
// there is none.
func ReadAction(ctx context.Context, q activities.Querier, id string, lock bool) (*Action, error) {
	query := `SELECT id, condition_key, state, COALESCE(school_id, ''), requested_action, COALESCE(sender_id, ''), COALESCE(recipient_id, '')
FROM team_action WHERE id = $1`
	if lock {
		query += ` FOR UPDATE`
	}
	var a Action
	err := q.QueryRow(ctx, query, id).Scan(&a.ID, &a.ConditionKey, &a.State, &a.School, &a.Requested, &a.Sender, &a.Recipient)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("actionsweep: reading the action: %w", err)
	}
	return &a, nil
}

// Acknowledge is acknowledge: open work its recipient has seen. It reports
// whether anything changed.
func Acknowledge(ctx context.Context, tx pgx.Tx, a *Action, now time.Time) (bool, error) {
	if a.State != "open" {
		return false, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE team_action SET state = 'acknowledged', acknowledged_at = $2, updated_at = $2 WHERE id = $1`,
		a.ID, now); err != nil {
		return false, fmt.Errorf("actionsweep: acknowledging the action: %w", err)
	}
	return true, nil
}

// Escalate is escalate: one more person, the sender's supervisor, knows the
// recipient owes the work. A refusal is a *SendError.
func Escalate(ctx context.Context, tx pgx.Tx, push activities.NoticePush, a *Action, now time.Time) (told string, err error) {
	if !slices.Contains(ActiveStates, a.State) {
		return "", refuse("This action is already closed.")
	}
	err = tx.QueryRow(ctx, `SELECT COALESCE(sup.user_id, '') FROM staff_supervisor_assignment l
JOIN staff_profile sup ON sup.id = l.supervisor_id
WHERE l.supervisee_id = (SELECT id FROM staff_profile WHERE user_id = $1 ORDER BY id LIMIT 1)
ORDER BY l.created_at LIMIT 1`, a.Sender).Scan(&told)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("actionsweep: reading the sender's supervisor: %w", err)
	}
	if told == "" {
		return "", refuse("No supervisor is recorded above the sender to escalate to.")
	}
	if _, err := tx.Exec(ctx, `UPDATE team_action SET state = 'escalated', escalated_at = $2, escalated_to_id = $3, updated_at = $2
WHERE id = $1`, a.ID, now, told); err != nil {
		return "", fmt.Errorf("actionsweep: escalating the action: %w", err)
	}
	var school, who *string
	if err := tx.QueryRow(ctx, `SELECT (SELECT name FROM school WHERE id = $1), (SELECT name FROM "user" WHERE id = $2)`,
		a.School, a.Recipient).Scan(&school, &who); err != nil {
		return "", fmt.Errorf("actionsweep: naming the escalated action: %w", err)
	}
	or := func(s *string, otherwise string) string {
		if s == nil || strings.TrimSpace(*s) == "" {
			return otherwise
		}
		return *s
	}
	return told, notify(ctx, tx, push, now, told, a.ID, "school_action_escalated", "Escalated action",
		fmt.Sprintf("%s at %s is overdue with %s.", a.Requested, or(school, "the school"), or(who, "a colleague")), "/actions/sent")
}
