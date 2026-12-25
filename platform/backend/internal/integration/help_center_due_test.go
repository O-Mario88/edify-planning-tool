//go:build integration

package integration

import (
	"context"
	"net/http"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
)

// The Help home opens for every reader while an article is past its review
// date and before any route is mapped: the existing home writes both as it
// opens, and Go has no need of either.
func TestTheHelpHomeOpensWithAnArticlePastItsReview(t *testing.T) {
	ctx := context.Background()
	if _, err := admin.Exec(ctx, `INSERT INTO help_center_helpcategory (id, created_at, updated_at, slug, name, description, icon, sort_order)
VALUES ('hc-due', now(), now(), 'hc-due', 'Due area', '', '', 1) ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(ctx, `DELETE FROM help_center_helparticle WHERE id = 'ha-due'`)
		_, _ = admin.Exec(ctx, `DELETE FROM help_center_helpcategory WHERE id = 'hc-due'`)
	})
	if _, err := admin.Exec(ctx, `INSERT INTO help_center_helparticle (id, created_at, updated_at, slug, title, summary, content, search_document,
  category_id, feature, workflow, keywords, source_paths, state, version, reviewer_name, review_due_at, estimated_reading_minutes)
VALUES ('ha-due', now(), now(), 'ha-due', 'Overdue zebra guide', 'Its review is due.', '[{"heading":"One","body":"Find the quagga here."}]', '',
  'hc-due', 'planning', 'due-flow', '[]', '[]', 'published', 1, 'Edify', now() - interval '1 day', 2)`); err != nil {
		t.Fatal(err)
	}
	pages := screensv1connect.NewPageScreenServiceClient(http.DefaultClient, baseURL)
	rows, err := admin.Query(ctx, `SELECT DISTINCT ON (active_role) id, active_role FROM "user" WHERE is_active AND active_role <> 'ClusterLeader' ORDER BY active_role, id`)
	if err != nil {
		t.Fatal(err)
	}
	readers := [][2]string{}
	for rows.Next() {
		var r [2]string
		if err := rows.Scan(&r[0], &r[1]); err != nil {
			t.Fatal(err)
		}
		readers = append(readers, r)
	}
	rows.Close()
	for _, r := range readers {
		bearer := token(t, r[0], r[1], time.Hour)
		answer, err := pages.GetPage(ctx, authed(&screensv1.GetPageRequest{Path: "/help"}, bearer))
		if err != nil || len(answer.Msg.GetBlocks()) == 0 {
			t.Errorf("%s: the Help home: %v", r[1], err)
		}
		if _, err := pages.GetPage(ctx, authed(&screensv1.GetPageRequest{Path: "/help/search", Query: map[string]string{"q": "zebra"}}, bearer)); err != nil {
			t.Errorf("%s: searching an article saved without its search text: %v", r[1], err)
		}
	}
	if len(readers) < 12 {
		t.Errorf("only %d roles were asked", len(readers))
	}
}
