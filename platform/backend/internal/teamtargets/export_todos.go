package teamtargets

import (
	"context"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// AtRisk is a team member far enough behind this month to be reviewed.
type AtRisk struct {
	UserID, Name, Status string
	Percent, Pace        int
}

// Attention is what Team Targets asks its reader to act on this month: the
// members at High Risk or Critical, and how many completed activities of the
// team still lack their Activity SF ID.
func Attention(ctx context.Context, db schooldirectory.Querier, p auth.Principal, now time.Time) ([]AtRisk, int, error) {
	today, operational := periodAt(now)
	d, err := read(ctx, db, p, readQuery(nil), today, operational)
	if err != nil {
		return nil, 0, err
	}
	_, missing, err := d.sfCompliance(ctx, db)
	if err != nil {
		return nil, 0, err
	}
	var out []AtRisk
	for _, r := range d.t.where("High Risk", "Critical") {
		x := AtRisk{UserID: r.member.UserID, Name: r.member.Name, Status: r.Status, Pace: r.Pace}
		if r.MonthPct != nil {
			x.Percent = *r.MonthPct
		}
		out = append(out, x)
	}
	return out, missing, nil
}
