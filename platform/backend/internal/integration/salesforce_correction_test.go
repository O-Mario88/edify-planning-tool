//go:build integration

package integration

import (
	"context"
	"net/http"
	"testing"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
)

// Work already handed in takes its Salesforce ID from whoever may see it
// (hand_in_with_id), though they may no longer change its plan; and a rule's
// refusal is a drawer that says so, not a failure.
func TestWorkAlreadyHandedInTakesItsSalesforceID(t *testing.T) {
	ctx := context.Background()
	borrowAccount(t, "cceo1@edify.org")
	borrowAccount(t, "cceo@edify.org")
	var id, status string
	if err := admin.QueryRow(ctx, `
SELECT a.id, a.status FROM activity a JOIN "user" u ON u.id = a.responsible_staff_id
 WHERE u.email = 'cceo1@edify.org' AND a.delivery_type = 'staff' AND a.activity_type = 'school_visit' AND a.deleted_at IS NULL
   AND COALESCE(a.salesforce_activity_id, '') = '' ORDER BY a.id LIMIT 1`).Scan(&id, &status); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for sql, args := range map[string][]any{
			`DELETE FROM activity_salesforce_reference WHERE activity_id = $1`:             {id},
			`UPDATE activity SET status = $2, salesforce_activity_id = NULL WHERE id = $1`: {id, status},
		} {
			if _, err := admin.Exec(ctx, sql, args...); err != nil {
				t.Errorf("cleaning up: %v", err)
			}
		}
	})
	if _, err := admin.Exec(ctx, `UPDATE activity SET status = 'awaiting_ia_verification' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	drawers := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL)
	path := "/activities/" + id + "/salesforce-id"
	owner := sessionOf(t, "cceo1@edify.org", seededPassword).GetAccessToken()
	shown, err := drawers.GetDrawer(ctx, authed(&screensv1.GetDrawerRequest{Path: path}, owner))
	if err != nil || !shown.Msg.GetDrawer().GetCanSubmit() {
		t.Fatalf("the drawer: %v %v", shown, err)
	}
	// A colleague sees the school's visits, not another officer's meeting.
	var meeting string
	if err := admin.QueryRow(ctx, `
SELECT a.id FROM activity a JOIN "user" u ON u.id = a.responsible_staff_id
 WHERE u.email = 'cceo1@edify.org' AND a.activity_type = 'cluster_meeting' AND a.delivery_type = 'staff' AND a.deleted_at IS NULL
 ORDER BY a.id LIMIT 1`).Scan(&meeting); err != nil {
		t.Fatal(err)
	}
	other := sessionOf(t, "cceo@edify.org", seededPassword).GetAccessToken()
	refused, err := drawers.GetDrawer(ctx, authed(&screensv1.GetDrawerRequest{Path: "/activities/" + meeting + "/salesforce-id"}, other))
	if err != nil || refused.Msg.GetDrawer().GetCanSubmit() || len(refused.Msg.GetDrawer().GetItems()) != 1 {
		t.Fatalf("someone who may not see the work: %v %v; want a drawer that says so", refused, err)
	}
	saved, err := drawers.SaveDrawer(ctx, authed(&screensv1.SaveDrawerRequest{Path: path,
		Values: map[string]string{"salesforce_id": "SV-99007731"}}, owner))
	if err != nil || !saved.Msg.GetSaved() {
		t.Fatalf("the ID: %v %v", saved, err)
	}
	var held, now string
	if err := admin.QueryRow(ctx, `SELECT salesforce_activity_id, status FROM activity WHERE id = $1`, id).Scan(&held, &now); err != nil ||
		held != "SV-99007731" || now != "awaiting_ia_verification" {
		t.Fatalf("held %q, status %q, %v; want the ID kept and the status as it was", held, now, err)
	}
}
