package plreview

import (
	"context"
	"net/url"
	"slices"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

// LeadRegister is completion_reviews_context as a Programme Lead's dashboard
// carries it under Execution & Completion: the completions waiting on them,
// for the officer asked for, the one a link named offered first.
func (s *Service) LeadRegister(ctx context.Context, p auth.Principal, query url.Values) ([]*screensv1.PageBlock, error) {
	rows, options, chosen, err := s.rows(ctx, p, query)
	if err != nil {
		return nil, err
	}
	blocks := page(rows, options, chosen, query).Blocks
	if open := strings.TrimSpace(query.Get("open")); open != "" && slices.ContainsFunc(rows, func(r row) bool { return r.ID == open }) {
		panel := blocks[0].GetPanel()
		panel.Items = append(panel.Items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{
			Links: []*screensv1.PageLink{{Text: "Open the completion this link names", Href: Path + "/" + open + "/drawer", Drawer: true}}}}})
	}
	return blocks, nil
}

// Waiting is pl_review.services.waiting_count: how many completions wait on
// this reviewer (the Programme Lead dashboard's Completed work to confirm).
func (s *Service) Waiting(ctx context.Context, p auth.Principal) (int, error) {
	rows, err := s.queue(ctx, p)
	return len(rows), err
}

// WaitingOwners is whose completions those are: the staff member responsible
// for each, or "" where none is recorded.
func (s *Service) WaitingOwners(ctx context.Context, p auth.Principal) ([]string, error) {
	rows, err := s.queue(ctx, p)
	owners := make([]string, len(rows))
	for i, r := range rows {
		owners[i] = r.Owner
	}
	return owners, err
}

// WaitingIDs are the completions waiting on this reviewer.
func (s *Service) WaitingIDs(ctx context.Context, p auth.Principal) ([]string, error) {
	rows, err := s.queue(ctx, p)
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	return ids, err
}
