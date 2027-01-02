//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/identity"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loanrecords"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationjobs"
)

// noticesOf are the titles and addresses of a person's notices of one event.
func noticesOf(t *testing.T, person, event string) [][2]string {
	t.Helper()
	rows, err := admin.Query(context.Background(), `SELECT title, COALESCE(target_route, '') FROM notification
 WHERE recipient_id = $1 AND source_event_type = $2 ORDER BY created_at, id`, person, event)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) ([2]string, error) {
		var n [2]string
		return n, r.Scan(&n[0], &n[1])
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func forget(t *testing.T, events ...string) {
	t.Helper()
	clean := func() {
		if _, err := admin.Exec(context.Background(), `DELETE FROM notification WHERE source_event_type = ANY($1)`, events); err != nil {
			t.Error(err)
		}
	}
	clean()
	t.Cleanup(clean)
}

// The morning after its day passed, live work is announced to whoever does
// it, once; so is a school whose confirmed SSA has a critical score.
func TestMorningTellsOfLateWorkAndSchoolsInNeed(t *testing.T) {
	ctx := context.Background()
	forget(t, "activity_overdue", "critical_school_ssa")
	me := userIDOf(t, "cceo@edify.org")
	kampala, err := time.LoadLocation("Africa/Kampala")
	if err != nil {
		t.Fatal(err)
	}
	// A day no seeded work or SSA is near.
	now := time.Date(2041, 3, 13, 4, 0, 0, 0, time.UTC)
	var work, owned string
	if err := admin.QueryRow(ctx, `SELECT id FROM activity WHERE deleted_at IS NULL AND delivery_type IS DISTINCT FROM 'partner'
 ORDER BY id LIMIT 1`).Scan(&work); err != nil {
		t.Fatal(err)
	}
	tx, err := admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	must := func(sql string, args ...any) {
		t.Helper()
		if tag, err := tx.Exec(ctx, sql, args...); err != nil || tag.RowsAffected() == 0 {
			t.Fatalf("%s: %v, %d rows", sql, err, tag.RowsAffected())
		}
	}
	must(`UPDATE activity SET planned_date = '2041-03-12', end_date = NULL, status = 'scheduled',
  responsible_staff_id = (SELECT id FROM staff_profile WHERE user_id = $2) WHERE id = $1`, work, me)
	if err := tx.QueryRow(ctx, `SELECT r.id FROM ssa_record r JOIN school s ON s.id = r.school_id AND s.deleted_at IS NULL
 WHERE r.deleted_at IS NULL AND r.verification_status = 'confirmed' ORDER BY r.id LIMIT 1`).Scan(&owned); err != nil {
		t.Fatal(err)
	}
	must(`UPDATE ssa_record SET verified_at = '2041-03-12T09:00:00Z' WHERE id = $1`, owned)
	must(`UPDATE ssa_score SET score = 2 WHERE ssa_record_id = $1`, owned)
	must(`UPDATE school SET account_owner_id = $2 WHERE id = (SELECT school_id FROM ssa_record WHERE id = $1)`, owned, me)
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE edify_gateway`); err != nil {
		t.Fatal(err)
	}
	for again, want := range []int{2, 0} {
		sent, err := notificationjobs.Attention(ctx, tx, now, kampala, notificationjobs.Notices{Logger: slog.Default()})
		if err != nil || sent != want {
			t.Fatalf("run %d sent %d, %v; want %d", again+1, sent, err, want)
		}
	}
	for event, route := range map[string]string{"activity_overdue": "/my-plan/" + work} {
		var at string
		if err := tx.QueryRow(ctx, `SELECT target_route FROM notification WHERE recipient_id = $1 AND source_event_type = $2`, me, event).Scan(&at); err != nil || at != route {
			t.Errorf("%s opens %q, %v; want %q", event, at, err, route)
		}
	}
}

// A person is told that their leave was approved.
func TestLeaveApprovalReachesWhoAsked(t *testing.T) {
	ctx := context.Background()
	forget(t, "leave_approved")
	me := userIDOf(t, "cceo@edify.org")
	const id = "go-leave-told"
	clean := func() {
		_, _ = admin.Exec(ctx, `DELETE FROM temporary_coverage_assignment WHERE leave_request_id = $1`, id)
		_, _ = admin.Exec(ctx, `DELETE FROM leave WHERE id = $1`, id)
	}
	clean()
	t.Cleanup(clean)
	if _, err := admin.Exec(ctx, `INSERT INTO leave (id, created_at, updated_at, type, start_date, end_date, days, status, staff_id, coverage_status)
 SELECT $1, now(), now(), 'annual_leave', '2027-02-01', '2027-02-03', 3, 'pending', id, 'No Cover Needed' FROM staff_profile WHERE user_id = $2`, id, me); err != nil {
		t.Fatal(err)
	}
	borrowAccount(t, "pl1@edify.org")
	drawers := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL)
	answer, err := drawers.SaveDrawer(ctx, authed(&screensv1.SaveDrawerRequest{Path: "/leave/approvals/" + id + "/approve"},
		sessionOf(t, "pl1@edify.org", seededPassword).GetAccessToken()))
	if err != nil || !answer.Msg.GetSaved() {
		t.Fatalf("approving: %v %v", answer, err)
	}
	if got := noticesOf(t, me, "leave_approved"); len(got) != 1 || got[0][0] != "Leave Request Approved" {
		t.Fatalf("the person who asked was told %v", got)
	}
}

// Work moved by somebody else is announced to whoever does it; a person's
// own move is not.
func TestAMoveBySomeoneElseReachesTheOwner(t *testing.T) {
	ctx := context.Background()
	forget(t, "activity_rescheduled")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	service, err := activities.NewService(gateway, activities.StandalonePricing{}, logger, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	authenticator := auth.NewAuthenticator(auth.NewVerifier(signingSecret, time.Now), identity.NewStore(gateway))
	person := func(email string) auth.Principal {
		borrowAccount(t, email)
		p, err := authenticator.Authenticate(ctx, "Bearer "+sessionOf(t, email, seededPassword).GetAccessToken())
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	owner, officer := person("cceo@edify.org"), person("cceo1@edify.org")
	var school string
	if err := admin.QueryRow(ctx, `SELECT s.school_id FROM school s WHERE s.deleted_at IS NULL AND s.account_owner_id IN ($1, $2)
 AND LOWER(COALESCE(s.school_type, '')) NOT LIKE '%core%' AND COALESCE(s.school_id, '') <> '' AND s.closed_at IS NULL ORDER BY s.id DESC LIMIT 1`,
		owner.StaffProfileID, owner.UserID).Scan(&school); err != nil {
		t.Fatal(err)
	}
	day := func(ahead int) string {
		d := time.Now().UTC().AddDate(0, 0, ahead)
		for d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			d = d.AddDate(0, 0, 1)
		}
		return d.Format(time.DateOnly)
	}
	made, err := service.Schedule(ctx, owner, activities.Request{SchoolID: school, Purpose: "donor_visit", Date: day(28),
		Goal: "To be moved", Outcome: "Moved"}, activities.Origin{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, sql := range []string{`DELETE FROM activity_schedule_change WHERE activity_id = $1`, `DELETE FROM daily_visit_costs_to_follow WHERE activity_id = $1`,
			`DELETE FROM activity WHERE id = $1`} {
			_, _ = admin.Exec(ctx, sql, made.ActivityID)
		}
	})
	move := func(by auth.Principal, to string) {
		t.Helper()
		if _, err := service.Reschedule(ctx, by, activities.MoveRequest{ActivityID: made.ActivityID, Date: to, Reason: "Moved", Sessions: true}, activities.Origin{}); err != nil {
			t.Fatal(err)
		}
	}
	move(owner, day(31))
	// The school's owner plans what a colleague carries out.
	if _, err := admin.Exec(ctx, `UPDATE activity SET responsible_staff_id = $2 WHERE id = $1`, made.ActivityID, officer.StaffProfileID); err != nil {
		t.Fatal(err)
	}
	if got := noticesOf(t, owner.UserID, "activity_rescheduled"); len(got) != 0 {
		t.Fatalf("told of their own move: %v", got)
	}
	move(owner, day(35))
	if got := noticesOf(t, officer.UserID, "activity_rescheduled"); len(got) != 1 || got[0][1] != "/my-plan/"+made.ActivityID {
		t.Fatalf("the owner was told %v", got)
	}
}

func TestADisbursementReachesTheLoanOfficers(t *testing.T) {
	forget(t, "bt.loan.disbursed")
	director := userIDOf(t, "cd@edify.org")
	desk := loanrecords.Desk{DB: gateway, Logger: slog.Default(), Now: time.Now}
	for range 2 {
		desk.TellDisbursed(context.Background(), "00000000-0000-4000-8000-000000000001", "Hill School", "Mango Finance")
	}
	if got := noticesOf(t, director, "bt.loan.disbursed"); len(got) != 1 {
		t.Fatalf("the director was told %v", got)
	}
}

// Someone acting for their leader keeps their own notifications: they turn
// their settings and a tap opens what the appointment opens, which their own
// role does not.
func TestActingInARoleANotificationOpensThatRolesPage(t *testing.T) {
	r := asPeople(t)
	user, _ := staffOf(t, "cceo@edify.org")
	const id = "push-test-acting"
	if _, err := admin.Exec(context.Background(), `INSERT INTO notification (id, created_at, updated_at, recipient_id, recipient_role, title,
  category, target_route, action_required, priority, status, reminder_count)
VALUES ($1, now(), now(), $2, 'CCEO', 'Your team', 'planning', '/my-team', false, 'normal', 'unread', 0)`, id, user); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), `DELETE FROM notification WHERE id = $1`, id)
	})
	ask := func(method, path string) (int, map[string]any) {
		t.Helper()
		request, _ := http.NewRequest(method, baseURL+"/api/v1/notifications/"+path, strings.NewReader("{}"))
		request.Header.Set("Authorization", "Bearer "+r.tokens["cceo"])
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var said map[string]any
		_ = json.NewDecoder(response.Body).Decode(&said)
		return response.StatusCode, said
	}
	if code, said := ask("POST", id+"/open"); code != 200 || said["url"] != "/notifications?role=1" {
		t.Fatalf("in their own role: %d %v", code, said)
	}
	r.appointed("pl1", "cceo")
	if code, said := ask("POST", id+"/open"); code != 200 || said["url"] != "/my-team" {
		t.Fatalf("acting: %d %v", code, said)
	}
	if code, said := ask("GET", "settings"); code != 200 {
		t.Fatalf("their settings while acting: %d %v", code, said)
	}
	if code, said := ask("POST", "push/test"); code != 200 {
		t.Fatalf("a test while acting: %d %v", code, said)
	}
}
