package ssaverify

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Decidable is verifiable_records' count for p, by the rule the page
// decides on, and when the oldest of them was entered.
func Decidable(ctx context.Context, q schooldirectory.Querier, p auth.Principal, scope schooldirectory.Scope) (n int, oldest *time.Time, err error) {
	a := &args{}
	reach := readable(scope, a)
	own := slices.DeleteFunc([]string{p.UserID, scope.StaffID}, func(id string) bool { return id == "" })
	mine := decides(p, scope, own, a)
	if mine == "" {
		return 0, nil, nil
	}
	if err := q.QueryRow(ctx, `SELECT count(*), min(r.created_at) `+from+`WHERE `+reach+` AND r.verification_status = 'pending' AND `+mine, *a...).Scan(&n, &oldest); err != nil {
		return 0, nil, fmt.Errorf("ssaverify: counting the waiting records: %w", err)
	}
	return n, oldest, nil
}
