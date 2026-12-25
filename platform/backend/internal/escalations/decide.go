package escalations

// The addressee's half of the channel (escalation_service.acknowledge and
// resolve): pick an escalation up, then answer it with a decision and why.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// The raiser's two notices.
const (
	AcknowledgedEvent = "leadership_escalation_acknowledged"
	DecidedEvent      = "leadership_escalation_decided"
)

// Waiting is an escalation as the person it is addressed to decides it.
type Waiting struct {
	ID, Status, Subject, Detail, Asked string
	RaisedBy, RaisedByName             string
	// Level is the addressed level in words ("Country Director").
	Level string
}

// Decisions are the answers an escalation may be given.
func Decisions() [][2]string { return rules.Decisions }

// ForDecider reads an escalation p may decide, held for the save when lock
// is set. A refusal is a *RaiseError.
func ForDecider(ctx context.Context, q schooldirectory.Querier, p auth.Principal, id string, lock bool) (*Waiting, error) {
	r := reader{id: p.UserID, role: rules.Roles[p.ActiveRole]}
	country, err := (&Service{db: q}).countryOf(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	r.country = country
	query := `SELECT status, subject, detail, COALESCE(requested_decision, ''), raised_by_user_id, COALESCE(raised_by_name, ''),
  addressed_role, assigned_to_user_id, country_id FROM leadership_escalation WHERE id = $1`
	if lock {
		query += ` FOR UPDATE`
	}
	w, e := Waiting{ID: id}, escalation{ID: id}
	var countryID *string
	err = q.QueryRow(ctx, query, id).Scan(&w.Status, &w.Subject, &w.Detail, &w.Asked, &w.RaisedBy, &w.RaisedByName,
		&e.AddressedRole, &e.AssignedTo, &countryID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, &RaiseError{"Escalation not found."}
	}
	if err != nil {
		return nil, fmt.Errorf("escalations: reading the escalation: %w", err)
	}
	if countryID != nil {
		e.Country = *countryID
	}
	w.Level = addresseeLabel(e.AddressedRole)
	if !r.role.DecidesAll && (w.RaisedBy == p.UserID || !inInbox(r, e)) {
		return nil, &RaiseError{fmt.Sprintf("Only the %s this escalation is addressed to may act on it.", w.Level)}
	}
	return &w, nil
}

// Acknowledge is acknowledge's write.
func Acknowledge(ctx context.Context, tx pgx.Tx, w *Waiting, by string, now time.Time) error {
	if w.Status != rules.Statuses.Open {
		return &RaiseError{"This escalation has already been picked up."}
	}
	if _, err := tx.Exec(ctx, `UPDATE leadership_escalation SET status = $2, acknowledged_at = $3, acknowledged_by_user_id = $4,
  updated_at = $3 WHERE id = $1`, w.ID, rules.Statuses.Acknowledged, now, by); err != nil {
		return fmt.Errorf("escalations: acknowledging the escalation: %w", err)
	}
	return nil
}

// Resolve is resolve's write: the decision and why, both required. It
// answers the decision in words.
func Resolve(ctx context.Context, tx pgx.Tx, w *Waiting, by, decision, note string, now time.Time) (string, error) {
	if w.Status == rules.Statuses.Resolved {
		return "", &RaiseError{"This escalation is already resolved."}
	}
	label, ok := lookup(rules.Decisions, strings.TrimSpace(decision))
	if !ok {
		return "", &RaiseError{"Select a decision."}
	}
	if note = strings.TrimSpace(note); note == "" {
		return "", &RaiseError{"Record why — the raiser needs the reasoning, not just the verdict."}
	}
	if _, err := tx.Exec(ctx, `UPDATE leadership_escalation SET status = $2, decision = $3, decision_note = $4, resolved_at = $5,
  acknowledged_by_user_id = CASE WHEN acknowledged_at IS NULL THEN $6 ELSE acknowledged_by_user_id END,
  acknowledged_at = COALESCE(acknowledged_at, $5), updated_at = $5 WHERE id = $1`,
		w.ID, rules.Statuses.Resolved, strings.TrimSpace(decision), note, now, by); err != nil {
		return "", fmt.Errorf("escalations: recording the decision: %w", err)
	}
	return label, nil
}
