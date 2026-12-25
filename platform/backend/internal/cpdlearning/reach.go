package cpdlearning

import (
	"context"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Scoped is whose Professional Development a person may act on: everyone
// (all), or the staff listed, and the country a Director is held to.
func Scoped(ctx context.Context, db schooldirectory.Querier, p auth.Principal, now time.Time) (all bool, ids []string, locked string, err error) {
	s, err := readScope(ctx, db, p, now)
	return s.all, s.ids, s.locked, err
}

// Waiting is a person who has not applied this year.
type Waiting struct{ StaffID, UserID, Name, Allocation string }

// NotApplied is staff_without_requests: the page's own Not Applied rows, so
// a reminder reaches exactly the list it is read from.
func NotApplied(ctx context.Context, db schooldirectory.Querier, p auth.Principal, fy, country, role string, now time.Time) ([]Waiting, error) {
	sc, err := readScope(ctx, db, p, now)
	if err != nil {
		return nil, err
	}
	if sc.locked != "" {
		country = sc.locked
	}
	people, err := reader{db: db, sc: sc, fy: fy}.people(ctx, country, role)
	if err != nil {
		return nil, err
	}
	out := []Waiting{}
	for _, x := range people {
		if fundStatus(x.req) == "not_applied" {
			out = append(out, Waiting{StaffID: x.staffID, UserID: x.userID, Name: x.name, Allocation: money(x.currency, x.cents)})
		}
	}
	return out, nil
}
