package calendarpage

import (
	"context"
	"fmt"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// HolidayRefusal is why nothing can be planned from one day to another, or ""
// when no day between them is a public holiday (Edwin, 2026-12-26: "block
// public holidays completely"). Sundays, blackout days and leave still only
// warn. It is asked when a day is chosen, never of work already done.
func HolidayRefusal(ctx context.Context, db schooldirectory.Querier, from, to time.Time) (string, error) {
	first, last := day(from.Year(), from.Month(), from.Day()), day(to.Year(), to.Month(), to.Day())
	if last.Before(first) {
		last = first
	}
	days, err := newHolidayBook(db).publicBetween(ctx, first, last)
	if err != nil {
		return "", err
	}
	for d := first; !d.After(last); d = d.AddDate(0, 0, 1) {
		if name, held := days[d]; held {
			return fmt.Sprintf("%s is a public holiday: %s. Nothing can be planned on a public holiday. Choose another date.",
				d.Format("2 January 2006"), name), nil
		}
	}
	return "", nil
}
