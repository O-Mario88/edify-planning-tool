package debriefs

import (
	"context"
	"errors"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Readable is the condition on daily_debrief `d` naming the debriefs p may
// read, and its arguments. ok is false for a reader the pages hand on.
func Readable(ctx context.Context, db schooldirectory.Querier, p auth.Principal, now time.Time) (where string, args []any, ok bool, err error) {
	s, err := readScope(ctx, db, p, now)
	if errors.Is(err, errHandOn) {
		return "FALSE", nil, false, nil
	}
	if err != nil {
		return "", nil, false, err
	}
	return s.where, s.args, true, nil
}
