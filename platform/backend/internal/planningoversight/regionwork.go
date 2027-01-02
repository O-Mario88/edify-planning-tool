package planningoversight

import (
	"context"
	"math"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

// WorkItem is one planned activity or hand-over of a region, as the Regional
// Lead's dashboard groups it: where it is, whose it is and who leads them.
type WorkItem struct {
	Type, School, Cluster, Owner, Lead string
	it                                 *item
}

// Reached says the work is done, so its school or cluster was reached.
func (w WorkItem) Reached() bool { return w.it != nil && w.it.completed() }

// Planned says the work has a day and stands in the plan.
func (w WorkItem) Planned() bool { return w.it != nil && w.it.planned() }

// Figures are a group of work's headline figures. Execution is the share of
// the work due by today that is done, nil when nothing is due yet.
type Figures struct {
	Planned, Completed, Due, DoneOfDue, AtRisk, Awaiting int
	Execution                                            *int
}

// RegionWork is every activity and undated hand-over of one year in the
// reader's region: the rows Planning Oversight lists, so a figure on the
// dashboard cannot disagree with the page it opens.
func (s *Service) RegionWork(ctx context.Context, p auth.Principal, fy string) ([]WorkItem, error) {
	now := s.now()
	regions, err := s.regionalReach(ctx, p, now)
	if err != nil {
		return nil, err
	}
	items, err := s.countryItems(ctx, regions, teamPlan{years: []string{fy}, today: workDay(now)}, "")
	if err != nil {
		return nil, err
	}
	out := make([]WorkItem, len(items))
	for i, it := range items {
		out[i] = WorkItem{Type: it.activityType, School: it.schoolPK, Cluster: it.clusterID, Owner: it.owner, Lead: it.lead, it: it}
	}
	return out, nil
}

func workDay(now time.Time) time.Time {
	local := now.In(zone)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
}

func foldWork(work []WorkItem, now time.Time) fold {
	items := make([]*item, len(work))
	for i, w := range work {
		items[i] = w.it
	}
	return summarize(items, workDay(now))
}

// FiguresOf adds a group of work up.
func (s *Service) FiguresOf(work []WorkItem) Figures {
	f := foldWork(work, s.now())
	out := Figures{Planned: f.total, Completed: f.completed, Due: f.due, DoneOfDue: f.completedDue, AtRisk: f.atRisk, Awaiting: f.awaiting}
	if f.due > 0 {
		share := int(math.RoundToEven(float64(f.completedDue) * 100 / float64(f.due)))
		out.Execution = &share
	}
	return out
}

// RegionStrip is Planning Oversight's own regional figures over the work.
func (s *Service) RegionStrip(work []WorkItem, title string) *screensv1.PageBlock {
	return kpiStrip(foldWork(work, s.now()), rules.TeamPlan.LensKPILabels["region"], title)
}
