package activities

// A regional meeting's own work: one activity in its organizer's plan, however
// many countries and people it reaches, so it is planned, costed and counted
// once. The row, its price and its record are the Work Plan's own Add; only
// the delivery (online, in person or both) is the meeting's.

import (
	"context"
	"net/url"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

// MeetingWork is the plan a meeting puts on its organizer's calendar.
type MeetingWork struct {
	// ItemID is the catalogue's activity: a dated, non-school field event.
	ItemID string
	Day    time.Time
	// End is the last day of a meeting over several days.
	End *time.Time
	// Mode is online, physical or hybrid.
	Mode                     string
	Participants             int
	Venue, DistrictID        string
	Purpose, ExpectedOutcome string
}

// AddMeetingInTx adds the activity in the caller's transaction. after is
// called once that has committed.
func (s *Service) AddMeetingInTx(ctx context.Context, tx pgx.Tx, p auth.Principal, w MeetingWork, origin Origin) (id string, after func(context.Context), err error) {
	form := url.Values{"catalogue_item_id": {w.ItemID}, "scheduled_date": {w.Day.Format(time.DateOnly)}, "venue": {w.Venue}, "district_id": {w.DistrictID},
		"purpose": {w.Purpose}, "expected_outcome": {w.ExpectedOutcome}}
	if w.Participants > 0 {
		form.Set("expected_participants", strconv.Itoa(w.Participants))
	}
	if w.End != nil {
		form.Set("end_date", w.End.Format(time.DateOnly))
	}
	pl, err := s.prepareProgramme(ctx, p, form, origin, true)
	if err != nil {
		return "", nil, err
	}
	if pl.item.WorkflowKind != fieldEventType {
		return "", nil, refuse("%s", couldNotAdd+"Choose an activity that is planned without a school.")
	}
	if w.Mode == "online" || w.Mode == "hybrid" {
		pl.mode = w.Mode
	}
	pricer, ok := s.pricing.(AlonePricer)
	if !ok {
		return "", nil, handOn("no pricing for work on its own")
	}
	id, follow, err := s.writeProgrammeIn(ctx, tx, pricer, pl)
	if err != nil {
		return "", nil, err
	}
	return id, func(ctx context.Context) {
		s.settleProgramme(ctx, id, follow)
		if announcer, ok := s.pricing.(interface {
			Announce(ctx context.Context, activityID string) error
		}); ok {
			_ = announcer.Announce(ctx, id)
		}
	}, nil
}

// HandedIn is whether a plan's work has been handed in or closed: neither
// waiting to be done nor returned to be put right.
func HandedIn(status string) bool {
	return status != "" && status != "cancelled" && !in(startableStatuses, status) && !in(completableStatuses, status)
}

// Startable is whether a plan's work can begin.
func Startable(status string) bool { return in(startableStatuses, status) }
