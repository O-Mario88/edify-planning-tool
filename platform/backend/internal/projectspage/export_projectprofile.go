package projectspage

import (
	"context"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// What a project's own page (internal/projectprofile) draws as this one does.

// UGX is _fmt_ugx: "UGX 2.48B", "UGX 1.2M", "UGX 50K", "UGX 900".
func UGX(amount int64) string { return ugx(amount) }

// CoordinatorName is _coordinator_name.
func CoordinatorName(ctx context.Context, q schooldirectory.Querier, staffID string) (string, error) {
	return coordinatorName(ctx, q, staffID)
}
