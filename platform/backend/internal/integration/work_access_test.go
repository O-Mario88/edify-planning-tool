//go:build integration

package integration

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
)

// copyWork stages a copy of a live activity with these columns, removed when
// the test ends.
func copyWork(t *testing.T, source, columns string, args ...any) string {
	t.Helper()
	ctx, id := context.Background(), cuid.New()
	day := openDay(time.Now().AddDate(0, 0, 5))
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM activity_schedule_change WHERE activity_id = $1`,
			`DELETE FROM notification WHERE context_id = $1`,
			`DELETE FROM activity WHERE id = $1`,
		} {
			_, _ = admin.Exec(ctx, q, id)
		}
	})
	if _, err := admin.Exec(ctx, `
INSERT INTO activity SELECT (jsonb_populate_record(NULL::activity, to_jsonb(a) || jsonb_build_object(
  'id', $2::text, 'planned_date', $3::text, 'scheduled_date', $4::text, 'fy', $5::text, 'payment_status', 'none',
  'execution_started_at', NULL, 'actual_delivery_date', NULL, 'reschedule_count', 0, 'daily_visit_batch_id', NULL,
  'paired_school_visit_id', NULL, 'created_at', now(), 'updated_at', now()) || jsonb_build_object(`+columns+`))).*
FROM activity a WHERE a.id = $1`, append([]any{source, id, day.Format(time.DateOnly), day.Format(time.RFC3339),
		strconv.Itoa(fiscalYearOf(day))}, args...)...); err != nil {
		t.Fatalf("staging the work: %v", err)
	}
	return id
}

// A Country Director runs the visits they booked for themselves and reads
// their team's (activities.services._assert_may_execute).
func TestACountryDirectorRunsTheirOwnVisits(t *testing.T) {
	ctx := context.Background()
	var source, director string
	if err := admin.QueryRow(ctx, `SELECT a.id, (SELECT sp.id FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE u.email = 'cd@edify.org')
FROM activity a JOIN school s ON s.id = a.school_id WHERE a.deleted_at IS NULL AND a.activity_type = 'school_visit' AND a.delivery_type = 'staff'
  AND a.project_id IS NULL AND s.closed_at IS NULL ORDER BY a.id LIMIT 1`).Scan(&source, &director); err != nil {
		t.Skipf("no staff visit in this seed: %v", err)
	}
	borrowAccount(t, "cd@edify.org")
	token := sessionOf(t, "cd@edify.org", seededPassword).GetAccessToken()
	drawers := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL)
	mine := copyWork(t, source, `'status', 'scheduled', 'responsible_staff_id', $6::text`, director)
	theirs := copyWork(t, source, `'status', 'scheduled'`)
	for _, path := range []string{"/my-plan/%/complete-drawer", "/my-plan/%/reschedule-drawer", "/my-plan/%/cancel-drawer", "/activities/%/start"} {
		answer, err := drawers.GetDrawer(ctx, authed(&screensv1.GetDrawerRequest{Path: strings.Replace(path, "%", mine, 1)}, token))
		if err != nil || !answer.Msg.GetDrawer().GetCanSubmit() {
			t.Errorf("%s on the Director's own visit: %v %v", path, answer, err)
		}
	}
	answer, err := drawers.GetDrawer(ctx, authed(&screensv1.GetDrawerRequest{Path: "/my-plan/" + theirs + "/cancel-drawer"}, token))
	if err != nil || answer.Msg.GetDrawer().GetCanSubmit() {
		t.Errorf("an officer's visit is offered to the Director: %v %v", answer, err)
	}
}

// Impact Assessment, a scheduler for the country, calls off a partner's work
// that another officer monitors; the partner still moves work it has begun.
func TestAPartnersWorkIsCalledOffByACountryScheduler(t *testing.T) {
	ctx := context.Background()
	var source, partnerLogin string
	if err := admin.QueryRow(ctx, `SELECT a.id, u.email FROM activity a JOIN school s ON s.id = a.school_id
JOIN partner p ON p.id = a.assigned_partner_id JOIN "user" u ON u.id = p.user_id
WHERE a.deleted_at IS NULL AND a.delivery_type = 'partner' AND a.activity_type = 'school_visit' AND s.closed_at IS NULL
  AND a.project_id IS NULL AND a.cluster_id IS NULL AND lower(COALESCE(s.school_type, '')) NOT LIKE '%core%' ORDER BY a.id LIMIT 1`).
		Scan(&source, &partnerLogin); err != nil {
		t.Skipf("no partner visit in this seed: %v", err)
	}
	drawers := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL)
	as := func(email string) string {
		borrowAccount(t, email)
		return sessionOf(t, email, seededPassword).GetAccessToken()
	}
	begun := copyWork(t, source, `'status', 'completion_started', 'partner_date_set_by', 'partner'`)
	answer, err := drawers.GetDrawer(ctx, authed(&screensv1.GetDrawerRequest{Path: "/my-plan/" + begun + "/reschedule-drawer"}, as(partnerLogin)))
	if err != nil || !answer.Msg.GetDrawer().GetCanSubmit() {
		t.Errorf("the partner's Reschedule drawer on begun work: %v %v", answer, err)
	}
	dated := copyWork(t, source, `'status', 'partner_scheduled', 'partner_date_set_by', 'partner'`)
	saved, err := drawers.SaveDrawer(ctx, authed(&screensv1.SaveDrawerRequest{Path: "/my-plan/" + dated + "/cancel-drawer",
		Values: map[string]string{"reason": "The school asked us to wait"}}, as("ia@edify.org")))
	if err != nil || !saved.Msg.GetSaved() {
		t.Fatalf("the cancel: %v %v", saved, err)
	}
	var status string
	if err := admin.QueryRow(ctx, `SELECT status FROM activity WHERE id = $1`, dated).Scan(&status); err != nil || status != "cancelled" {
		t.Errorf("the cancelled work: %s %v", status, err)
	}
}
