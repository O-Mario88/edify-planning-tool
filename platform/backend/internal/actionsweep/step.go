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
	ID, ConditionKey, State, Issue, School, Requested, Sender, Recipient string
}

// ReadAction reads the action, held for the step when lock is set; nil when
// there is none.
func ReadAction(ctx context.Context, q activities.Querier, id string, lock bool) (*Action, error) {
	query := `SELECT id, condition_key, state, issue_type, COALESCE(school_id, ''), requested_action, COALESCE(sender_id, ''), COALESCE(recipient_id, '')
FROM team_action WHERE id = $1`
	if lock {
		query += ` FOR UPDATE`
	}
	var a Action
	err := q.QueryRow(ctx, query, id).Scan(&a.ID, &a.ConditionKey, &a.State, &a.Issue, &a.School, &a.Requested, &a.Sender, &a.Recipient)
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

// Start is start: the recipient is at work on it. It reports whether
// anything changed.
func Start(ctx context.Context, tx pgx.Tx, a *Action, now time.Time) (bool, error) {
	if !slices.Contains([]string{"open", "acknowledged", "blocked", "overdue"}, a.State) {
		return false, nil
	}
	return true, step(ctx, tx, `UPDATE team_action SET state = 'in_progress', started_at = COALESCE(started_at, $2), updated_at = $2 WHERE id = $1`, a.ID, now)
}

// Block is block: the recipient says what stands in the way.
func Block(ctx context.Context, tx pgx.Tx, a *Action, reason string, now time.Time) error {
	switch {
	case reason == "":
		return refuse("Say what is blocking this before marking it blocked.")
	case !slices.Contains(ActiveStates, a.State):
		return refuse("This action is already closed.")
	}
	return step(ctx, tx, `UPDATE team_action SET state = 'blocked', blocked_reason = $3, updated_at = $2 WHERE id = $1`, a.ID, now, reason)
}

// Return is return_to_sender: the recipient declines the work, which goes
// back to be routed again.
func Return(ctx context.Context, tx pgx.Tx, push activities.NoticePush, a *Action, by, reason string, now time.Time) error {
	switch {
	case reason == "":
		return refuse("Say why you are returning this before sending it back.")
	case !slices.Contains(ActiveStates, a.State):
		return refuse("This action is already closed.")
	}
	if err := step(ctx, tx, `UPDATE team_action SET state = 'returned', returned_reason = $3, resolved_at = $2, updated_at = $2 WHERE id = $1`, a.ID, now, reason); err != nil {
		return err
	}
	school, err := schoolName(ctx, tx, a.School)
	if err != nil {
		return err
	}
	return notify(ctx, tx, push, now, a.Sender, a.ID, "school_action_returned", "Action returned",
		fmt.Sprintf("%s returned %s at %s: %s", by, strings.ToLower(a.Requested), school, reason), "/actions/sent")
}

// Cancel is cancel: the sender withdraws what they asked for.
func Cancel(ctx context.Context, tx pgx.Tx, push activities.NoticePush, a *Action, by, reason string, now time.Time) error {
	if !slices.Contains(ActiveStates, a.State) {
		return refuse("This action is already closed.")
	}
	if err := step(ctx, tx, `UPDATE team_action SET state = 'cancelled', returned_reason = $3, resolved_at = $2, updated_at = $2 WHERE id = $1`, a.ID, now, reason); err != nil {
		return err
	}
	school, err := schoolName(ctx, tx, a.School)
	if err != nil {
		return err
	}
	return notify(ctx, tx, push, now, a.Recipient, a.ID, "school_action_cancelled", "Action withdrawn",
		fmt.Sprintf("%s withdrew %s at %s.", by, strings.ToLower(a.Requested), school), "/actions/mine")
}

// Resolve is resolve_manually: the sender closes what no record can show. A
// condition the records settle closes on its own, never by hand.
func Resolve(ctx context.Context, tx pgx.Tx, a *Action, reason string, now time.Time) error {
	switch {
	case slices.Contains(rules.SystemVerifiable, a.Issue):
		return refuse("'%s' is verified from the record and closes on its own once the work is done. It cannot be marked resolved by hand.", a.Issue)
	case reason == "":
		return refuse("A manual resolution needs a reason.")
	case !slices.Contains(ActiveStates, a.State):
		return refuse("This action is already closed.")
	}
	return step(ctx, tx, `UPDATE team_action SET state = 'resolved', resolved_at = $2, manual_resolution_reason = $3, resolved_by_system = FALSE, updated_at = $2
WHERE id = $1`, a.ID, now, reason)
}

func step(ctx context.Context, tx pgx.Tx, sql string, args ...any) error {
	if _, err := tx.Exec(ctx, sql, args...); err != nil {
		return fmt.Errorf("actionsweep: moving the action: %w", err)
	}
	return nil
}
