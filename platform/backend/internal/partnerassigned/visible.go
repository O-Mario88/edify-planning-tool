package partnerassigned

import (
	"context"
	"slices"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// ActivityVisible is RolePermissionService.can_view_record for an activity,
// whoever asks: a partner's login reads the work given to its organisation
// (a team member's, only at their schools), everyone else as My Plan decides.
// Work that is not there is not visible.
func ActivityVisible(ctx context.Context, db schooldirectory.Querier, p auth.Principal, id string, now time.Time) (bool, error) {
	if p.ActiveRole != rolePartnerAdmin && p.ActiveRole != rolePartnerFO {
		return myplan.ActivityVisible(ctx, db, p, id, now)
	}
	partner, school, found, err := myplan.ActivityHolder(ctx, db, id)
	if err != nil || !found {
		return false, err
	}
	member, schools, err := (&Service{db: db}).teamMember(ctx, p)
	if err != nil || (member && !slices.Contains(schools, school)) {
		return false, err
	}
	partners, err := PartnerIDs(ctx, db, p)
	return partner != "" && slices.Contains(partners, partner), err
}
