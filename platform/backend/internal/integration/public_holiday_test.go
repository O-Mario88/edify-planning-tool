//go:build integration

package integration

import (
	"context"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/calendarpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
)

// closedDay is whether a day is a public holiday, on which nothing can be
// planned.
func closedDay(d time.Time) bool {
	said, err := calendarpage.HolidayRefusal(context.Background(), admin, d, d)
	return err != nil || said != ""
}

// openDay is the first day from d that is no public holiday.
func openDay(d time.Time) time.Time {
	for closedDay(d) {
		d = d.AddDate(0, 0, 1)
	}
	return d
}

// holidayOn records a public holiday for the length of the test, and answers
// the start of what a refused save says of it.
func holidayOn(t *testing.T, d time.Time) string {
	t.Helper()
	ctx, id := context.Background(), cuid.New()
	if _, err := admin.Exec(ctx, `INSERT INTO public_holiday (id, created_at, updated_at, name, date) VALUES ($1, now(), now(), 'Day of the Test', $2)`, id, d.Format(time.DateOnly)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(ctx, `DELETE FROM public_holiday WHERE id = $1`, id) })
	return d.Format("2 January 2006") + " is a public holiday: Day of the Test"
}
