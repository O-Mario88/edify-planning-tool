package staffactivity

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Asked is a follow-up waiting on the reader, in the words of their list.
type Asked struct {
	ID, Title, Detail, Priority, Status string
	Due                                 time.Time
}

// waitingListLimit is how many follow-ups the list reads.
const waitingListLimit = 100

// Waiting are the follow-ups waiting on p, the earliest due first: those sent
// to them, those they sent that came back for clarification and, for a
// Country Director, the escalated ones. One whose condition the record shows
// met is left out.
func Waiting(ctx context.Context, db schooldirectory.Querier, p auth.Principal, now func() time.Time) ([]Asked, error) {
	if p.UserID == "" {
		return nil, nil
	}
	rows, err := db.Query(ctx, followUpSelect+` WHERE (f.assignee_id = $1 AND f.status = ANY($2)) OR (f.created_by_id = $1 AND f.status = $3)
  OR ($4 AND f.status = $5) ORDER BY f.due_date, f.id LIMIT $6`, p.UserID, []string{"sent", "acknowledged", "support_scheduled", "waiting_for_staff"},
		statusSentBack, p.ActiveRole == rules.Roles.CountryDirector, statusEscalated, waitingListLimit)
	if err != nil {
		return nil, fmt.Errorf("staffactivity: reading the follow-ups waiting: %w", err)
	}
	found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*followUp, error) { return scanFollowUp(row) })
	if err != nil {
		return nil, fmt.Errorf("staffactivity: reading the follow-ups waiting: %w", err)
	}
	if err := NewService(db, now).asSwept(ctx, found); err != nil {
		return nil, err
	}
	var out []Asked
	for _, f := range found {
		if slices.Contains(resolvedStatuses, f.status) {
			continue
		}
		subject := f.subject.name
		if subject == "" {
			subject = f.subject.email
		}
		sender := f.createdBy.name
		if sender == "" {
			sender = "Your manager"
		}
		title := "Respond to " + sender + "'s follow-up"
		switch {
		case f.status == statusSentBack:
			title = "Clarify your follow-up with " + subject
		case f.status == statusEscalated:
			title = "Escalated follow-up: " + subject
		case f.route == routeDirector:
			title = "Follow up with " + subject
		}
		out = append(out, Asked{ID: f.id, Title: title, Detail: f.triggerLabel() + " — " + f.note, Priority: f.priority, Status: f.statusLabel(), Due: f.due})
	}
	return out, nil
}
