package activities

import (
	"context"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/calendarpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// openDays refuses days that hold a public holiday. Every statement that puts
// work on a day asks it first; recording the day work was really done does
// not.
func openDays(ctx context.Context, q schooldirectory.Querier, from, to time.Time) error {
	said, err := calendarpage.HolidayRefusal(ctx, q, from, to)
	if err != nil {
		return err
	}
	if said != "" {
		return &Refusal{Message: said}
	}
	return nil
}

// openUntil is openDays for work whose last day is written as a date, or that
// has none.
func openUntil(ctx context.Context, q schooldirectory.Querier, from time.Time, end *string) error {
	to := from
	if end != nil {
		if last, err := time.Parse(time.DateOnly, *end); err == nil {
			to = last
		}
	}
	return openDays(ctx, q, from, to)
}

// openPosted is openDays for the day a form sent, said once for a whole
// selection. A day it cannot read is left to the save, which says so.
func openPosted(ctx context.Context, q schooldirectory.Querier, posted string) error {
	day, err := time.Parse(time.DateOnly, posted)
	if err != nil {
		return nil
	}
	return openDays(ctx, q, day, day)
}
