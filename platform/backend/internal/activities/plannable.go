package activities

import (
	"context"
	"fmt"
	"time"
)

// Plannable is whether the Activity Catalogue can schedule work of a kind:
// an active item of that activity type, or one the kind resolves to
// (core_package_kind_gaps).
func Plannable(ctx context.Context, q Querier, kind string, on time.Time) (bool, error) {
	var typed bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM activity_catalogue_item WHERE activity_type = $1 AND status = 'active')`, kind).
		Scan(&typed); err != nil {
		return false, fmt.Errorf("activities: the catalogue's items of a kind: %w", err)
	}
	if typed {
		return true, nil
	}
	found, err := resolveForKind(ctx, q, kind, on)
	return found != nil, err
}
