package detailpages

import (
	"context"
	"errors"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
)

// NoActivity is what someone reads who may not open an activity.
const NoActivity = "Access Denied: You do not have permission to view this activity."

// ActivityDrawer is an activity's own page in a drawer, for the readers and
// the activities My Plan's drawer does not draw (a partner's, a Country
// Director's, the unpriced half of a pair); a refusal in words when p may not
// open it.
func (s *Service) ActivityDrawer(ctx context.Context, p auth.Principal, id string) (*screensv1.PageDrawer, string, error) {
	page, _, err := s.activityDetail(ctx, p, id, "/my-plan/"+id)
	if errors.Is(err, pagegate.ErrNotAvailable) {
		return nil, NoActivity, nil
	}
	if err != nil {
		return nil, "", err
	}
	header := page.GetHeader()
	d := &screensv1.PageDrawer{Title: header.GetTitle(), Subtitle: header.GetDescription(), CancelLabel: "Close"}
	for _, b := range page.GetBlocks() {
		d.Items = append(d.Items, &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Block{Block: b}})
	}
	return d, "", nil
}
