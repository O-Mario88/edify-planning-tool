package mytargets

import (
	"context"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/targets"
)

// Behind is an area of the reader's targets behind pace this month, as My
// Targets' "Top Areas to Focus" lists it.
type Behind struct {
	Area, Status, Reason    string
	Achieved, Target        int
	ActionLabel, ActionLink string
}

// Focus is My Targets' focus list for the month in hand: at most three
// areas, the furthest behind first.
func Focus(ctx context.Context, db schooldirectory.Querier, p auth.Principal, now time.Time) ([]Behind, error) {
	today := targets.Day(now.In(local))
	pg := &page{p: p, person: targets.Person{UserID: p.UserID, StaffID: p.StaffProfileID}, today: today, now: now,
		fy: operationalFY(today), current: true}
	pg.currentMonth = max(targets.MonthOfFY(today, pg.fy), 1)
	pg.month = pg.currentMonth
	var err error
	if pg.roster, err = targets.Prepare(ctx, db, []targets.Person{pg.person}, pg.fy, nil); err != nil {
		return nil, err
	}
	f, err := pg.figures(ctx, db)
	if err != nil {
		return nil, err
	}
	out := make([]Behind, len(f.focus))
	for i, item := range f.focus {
		action := rules.NextActions[item.card.area.Key]
		link := action[1]
		if link == "?mscs=new" {
			link = Path
		}
		out[i] = Behind{Area: item.card.area.Label, Status: item.card.status, Reason: item.reason,
			Achieved: item.card.achieved, Target: item.card.target, ActionLabel: action[0], ActionLink: link}
	}
	return out, nil
}
