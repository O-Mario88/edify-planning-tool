package debriefs

import (
	"context"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Listed is the condition on daily_debrief `d` that keeps the debriefs the
// Debriefs page lists for p, with its arguments: what a file of that page
// holds, restricted incidents left out for the same people.
func Listed(ctx context.Context, db schooldirectory.Querier, p auth.Principal, now time.Time) (string, []any, error) {
	s, err := readScope(pagegate.WithDjangoAbsent(ctx, true), db, p, now)
	if err != nil {
		return "", nil, err
	}
	return s.where, s.args, nil
}
