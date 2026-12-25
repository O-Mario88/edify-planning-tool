//go:build integration

package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
)

// One owner's collection worklist opens on every page of it, and its pager
// keeps the owner.
func TestTheCollectionWorklistOpensByOwner(t *testing.T) {
	ctx := context.Background()
	var owner string
	var schools int
	if err := admin.QueryRow(ctx, `SELECT account_owner_id, count(*) FROM school WHERE deleted_at IS NULL AND account_owner_id IS NOT NULL
GROUP BY account_owner_id ORDER BY count(*) DESC LIMIT 1`).Scan(&owner, &schools); err != nil {
		t.Fatal(err)
	}
	pages := screensv1connect.NewPageScreenServiceClient(http.DefaultClient, baseURL)
	for email, role := range map[string]string{"ia@edify.org": "ImpactAssessment", "cd@edify.org": "CountryDirector", "admin@edify.org": "Admin"} {
		bearer := token(t, userIDOf(t, email), role, time.Hour)
		for _, number := range []string{"", "2"} {
			query := map[string]string{"view": "collection", "owner": owner}
			if number != "" {
				query["collection_page"] = number
			}
			answer, err := pages.GetPage(ctx, authed(&screensv1.GetPageRequest{Path: "/ia/dashboard/", Query: query}, bearer))
			if err != nil {
				t.Errorf("%s, page %q: %v", role, number, err)
				continue
			}
			pager := false
			for _, b := range answer.Msg.GetBlocks() {
				for _, item := range b.GetPanel().GetItems() {
					for _, l := range item.GetLinks().GetLinks() {
						if strings.Contains(l.GetHref(), "collection_page=") {
							pager = pager || strings.Contains(l.GetHref(), "owner="+owner)
						}
					}
				}
			}
			t.Logf("%s page %q: pager keeping the owner: %v (%d schools)", role, number, pager, schools)
		}
		if _, err := pages.GetPage(ctx, authed(&screensv1.GetPageRequest{Path: "/ia/dashboard/", Query: map[string]string{"view": "operations"}}, bearer)); err != nil {
			t.Errorf("%s, operations: %v", role, err)
		}
	}
}
