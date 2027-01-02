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

// A partner login moves work it has dated from My Plan's Reschedule drawer,
// with Django absent: the drawer names who monitors the work, a past day is
// refused in the existing words, and the move re-dates the work, keeps the
// date the partner's, re-prices it with the move's note on its line and
// leaves the move in the schedule trail.
func TestAPartnerMovesItsOwnDatedWorkInGo(t *testing.T) {
	ctx := context.Background()
	const email = "partner@edify.org"
	borrowAccount(t, email)
	kampala, err := time.LoadLocation("Africa/Kampala")
	if err != nil {
		t.Fatal(err)
	}

	// One of the partner's own school visits, copied as work it dated for a
	// free day ahead, so no seeded row changes.
	var source, school, schoolName string
	if err := admin.QueryRow(ctx, `
SELECT a.id, a.school_id, s.name FROM activity a JOIN school s ON s.id = a.school_id
WHERE a.deleted_at IS NULL AND a.delivery_type = 'partner' AND a.activity_type = 'school_visit'
  AND a.assigned_partner_id = (SELECT p.id FROM partner p JOIN "user" u ON u.id = p.user_id WHERE u.email = $1)
  AND a.daily_visit_batch_id IS NULL AND a.paired_school_visit_id IS NULL AND a.cluster_id IS NULL
  AND a.project_id IS NULL AND a.end_date IS NULL AND s.closed_at IS NULL
  AND LOWER(COALESCE(s.school_type, '')) NOT LIKE '%core%'
  AND NOT EXISTS (SELECT 1 FROM activity o WHERE o.paired_school_visit_id = a.id)
ORDER BY a.id LIMIT 1`, email).Scan(&source, &school, &schoolName); err != nil {
		t.Fatalf("the partner's school visit: %v", err)
	}
	today := time.Now().In(kampala)
	day := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, kampala).AddDate(0, 0, 3)
	for {
		var busy bool
		if err := admin.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM activity WHERE deleted_at IS NULL AND school_id = $1
  AND planned_date IN ($2::date, $3::date))`, school, day.Format(time.DateOnly), day.AddDate(0, 0, 1).Format(time.DateOnly)).Scan(&busy); err != nil {
			t.Fatal(err)
		}
		if !busy && !closedDay(day) && !closedDay(day.AddDate(0, 0, 1)) && fiscalYearOf(day) == fiscalYearOf(day.AddDate(0, 0, 1)) {
			break
		}
		day = day.AddDate(0, 0, 1)
	}
	next := day.AddDate(0, 0, 1)
	id := cuid.New()
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM activity_schedule_cost_line WHERE activity_id = $1`,
			`DELETE FROM activity_cost_snapshot WHERE activity_id = $1`,
			`DELETE FROM activity_schedule_change WHERE activity_id = $1`,
			`DELETE FROM notification WHERE context_id = $1`,
			`DELETE FROM activity WHERE id = $1`,
		} {
			_, _ = admin.Exec(ctx, q, id)
		}
	})
	if _, err := admin.Exec(ctx, `
INSERT INTO activity SELECT (jsonb_populate_record(NULL::activity, to_jsonb(a) || jsonb_build_object(
  'id', $2::text, 'status', 'partner_scheduled', 'planned_date', $3::text, 'scheduled_date', $4::text,
  'fy', $5::text, 'partner_date_set_by', 'partner', 'payment_status', 'none', 'execution_started_at', NULL,
  'actual_delivery_date', NULL, 'reschedule_count', 0,
  'created_at', now(), 'updated_at', now()))).*
FROM activity a WHERE a.id = $1`, source, id, day.Format(time.DateOnly),
		day.Add(13*time.Hour).Format(time.RFC3339), strconv.Itoa(fiscalYearOf(day))); err != nil {
		t.Fatalf("staging the partner's dated work: %v", err)
	}

	token := sessionOf(t, email, seededPassword).GetAccessToken()
	drawers := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL)
	path := "/my-plan/" + id + "/reschedule-drawer"
	opened, err := drawers.GetDrawer(ctx, authed(&screensv1.GetDrawerRequest{Path: path}, token))
	if err != nil {
		t.Fatalf("the drawer: %v", err)
	}
	d := opened.Msg.GetDrawer()
	if d.GetTitle() != "Reschedule School Visit for "+schoolName || d.GetSubmitLabel() != "Save new date" {
		t.Fatalf("the drawer: %+v", d)
	}
	save := func(date, reason string) *screensv1.SaveDrawerResponse {
		t.Helper()
		answer, err := drawers.SaveDrawer(ctx, authed(&screensv1.SaveDrawerRequest{Path: path,
			Values: map[string]string{"scheduled_date": date, "reason": reason}}, token))
		if err != nil {
			t.Fatalf("saving %s: %v", date, err)
		}
		return answer.Msg
	}
	yesterday := today.AddDate(0, 0, -1)
	if r := save(yesterday.Format(time.DateOnly), "Too late"); r.GetSaved() ||
		r.GetError() != yesterday.Format("2 January 2006")+" has passed. Schedule work from "+today.Format("2 January 2006")+" onwards." {
		t.Fatalf("a past day: %+v", r)
	}
	if r := save(next.Format(time.DateOnly), "Rains closed the road"); !r.GetSaved() ||
		r.GetMessage() != "Saved. Press Refresh to see it on the page. ×" {
		t.Fatalf("the move: %+v", r)
	}

	var planned, status, datedBy string
	var count int
	if err := admin.QueryRow(ctx, `SELECT planned_date::text, status, partner_date_set_by, reschedule_count FROM activity WHERE id = $1`,
		id).Scan(&planned, &status, &datedBy, &count); err != nil {
		t.Fatal(err)
	}
	if planned != next.Format(time.DateOnly) || status != "partner_scheduled" || datedBy != "partner" || count != 1 {
		t.Fatalf("the moved work: %s %s %s %d", planned, status, datedBy, count)
	}
	var description string
	if err := admin.QueryRow(ctx, `SELECT COALESCE(description, '') FROM activity_schedule_cost_line WHERE activity_id = $1`,
		id).Scan(&description); err != nil {
		t.Fatalf("the re-priced line: %v", err)
	}
	if !strings.Contains(description, "[Audit: Rescheduled due to Rains closed the road. Old period: Week") {
		t.Fatalf("the line's note: %q", description)
	}
	var trail int
	if err := admin.QueryRow(ctx, `SELECT count(*) FROM activity_schedule_change WHERE activity_id = $1 AND from_day = $2
  AND to_day = $3 AND to_status = 'partner_scheduled'`, id, day.Format(time.DateOnly), next.Format(time.DateOnly)).Scan(&trail); err != nil || trail != 1 {
		t.Fatalf("the schedule trail: %d %v", trail, err)
	}
}

// Work a partner dated before every path stamped a scheduled moment (a
// planned day only) moves in Go as the fixed existing save moves it: the
// day it left is its planned day, its line gets no move note (that note
// reads a moment), and the trail names both days.
func TestAPartnerMovesWorkWithNoScheduledMomentInGo(t *testing.T) {
	ctx := context.Background()
	const email = "partner@edify.org"
	borrowAccount(t, email)
	kampala, err := time.LoadLocation("Africa/Kampala")
	if err != nil {
		t.Fatal(err)
	}
	var source, school string
	if err := admin.QueryRow(ctx, `
SELECT a.id, a.school_id FROM activity a JOIN school s ON s.id = a.school_id
WHERE a.deleted_at IS NULL AND a.delivery_type = 'partner' AND a.activity_type = 'school_visit'
  AND a.assigned_partner_id = (SELECT p.id FROM partner p JOIN "user" u ON u.id = p.user_id WHERE u.email = $1)
  AND a.daily_visit_batch_id IS NULL AND a.paired_school_visit_id IS NULL AND a.cluster_id IS NULL
  AND a.project_id IS NULL AND a.end_date IS NULL AND s.closed_at IS NULL
  AND LOWER(COALESCE(s.school_type, '')) NOT LIKE '%core%'
  AND NOT EXISTS (SELECT 1 FROM activity o WHERE o.paired_school_visit_id = a.id)
ORDER BY a.id LIMIT 1`, email).Scan(&source, &school); err != nil {
		t.Fatalf("the partner's school visit: %v", err)
	}
	today := time.Now().In(kampala)
	day := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, kampala).AddDate(0, 0, 4)
	for {
		var busy bool
		if err := admin.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM activity WHERE deleted_at IS NULL AND school_id = $1
  AND planned_date IN ($2::date, $3::date))`, school, day.Format(time.DateOnly), day.AddDate(0, 0, 1).Format(time.DateOnly)).Scan(&busy); err != nil {
			t.Fatal(err)
		}
		if !busy && !closedDay(day) && !closedDay(day.AddDate(0, 0, 1)) && fiscalYearOf(day) == fiscalYearOf(day.AddDate(0, 0, 1)) {
			break
		}
		day = day.AddDate(0, 0, 1)
	}
	next := day.AddDate(0, 0, 1)
	id := cuid.New()
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM activity_schedule_cost_line WHERE activity_id = $1`,
			`DELETE FROM activity_cost_snapshot WHERE activity_id = $1`,
			`DELETE FROM activity_schedule_change WHERE activity_id = $1`,
			`DELETE FROM notification WHERE context_id = $1`,
			`DELETE FROM activity WHERE id = $1`,
		} {
			_, _ = admin.Exec(ctx, q, id)
		}
	})
	if _, err := admin.Exec(ctx, `
INSERT INTO activity SELECT (jsonb_populate_record(NULL::activity, to_jsonb(a) || jsonb_build_object(
  'id', $2::text, 'status', 'partner_scheduled', 'planned_date', $3::text, 'scheduled_date', NULL,
  'fy', $4::text, 'partner_date_set_by', 'partner', 'payment_status', 'none', 'execution_started_at', NULL,
  'actual_delivery_date', NULL, 'reschedule_count', 0, 'created_at', now(), 'updated_at', now()))).*
FROM activity a WHERE a.id = $1`, source, id, day.Format(time.DateOnly), strconv.Itoa(fiscalYearOf(day))); err != nil {
		t.Fatalf("staging the partner's work: %v", err)
	}
	token := sessionOf(t, email, seededPassword).GetAccessToken()
	drawers := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL)
	answer, err := drawers.SaveDrawer(ctx, authed(&screensv1.SaveDrawerRequest{Path: "/my-plan/" + id + "/reschedule-drawer",
		Values: map[string]string{"scheduled_date": next.Format(time.DateOnly), "reason": "The road is closed"}}, token))
	if err != nil || !answer.Msg.GetSaved() {
		t.Fatalf("the move: %+v %v", answer, err)
	}
	var planned string
	if err := admin.QueryRow(ctx, `SELECT planned_date::text FROM activity WHERE id = $1`, id).Scan(&planned); err != nil ||
		planned != next.Format(time.DateOnly) {
		t.Fatalf("the moved day: %s %v", planned, err)
	}
	var noted bool
	if err := admin.QueryRow(ctx, `SELECT COALESCE(bool_or(description LIKE '%Rescheduled due to%'), false)
FROM activity_schedule_cost_line WHERE activity_id = $1`, id).Scan(&noted); err != nil || noted {
		t.Fatalf("a move note on the line: %v %v", noted, err)
	}
	var trail int
	if err := admin.QueryRow(ctx, `SELECT count(*) FROM activity_schedule_change WHERE activity_id = $1 AND from_day = $2
  AND to_day = $3`, id, day.Format(time.DateOnly), next.Format(time.DateOnly)).Scan(&trail); err != nil || trail != 1 {
		t.Fatalf("the schedule trail: %d %v", trail, err)
	}
}

// The officer who owns a partner's dated work calls it off from My Plan's
// Cancel drawer with Django absent: a cancel with no reason is refused in
// the existing words, and the cancel stands, the partner told.
func TestTheOwnerCancelsAPartnersDatedWorkInGo(t *testing.T) {
	ctx := context.Background()
	kampala, err := time.LoadLocation("Africa/Kampala")
	if err != nil {
		t.Fatal(err)
	}
	var source, owner, partnerUser string
	if err := admin.QueryRow(ctx, `
SELECT a.id, u.email, p.user_id FROM activity a
JOIN school s ON s.id = a.school_id
JOIN partner p ON p.id = a.assigned_partner_id
JOIN "user" u ON u.id = a.responsible_staff_id
  OR u.id = (SELECT sp.user_id FROM staff_profile sp WHERE sp.id = a.responsible_staff_id)
WHERE a.deleted_at IS NULL AND a.delivery_type = 'partner' AND a.activity_type = 'school_visit'
  AND p.user_id IS NOT NULL AND u.deleted_at IS NULL AND u.active_role = 'CCEO'
  AND a.daily_visit_batch_id IS NULL AND a.paired_school_visit_id IS NULL AND a.cluster_id IS NULL
  AND a.project_id IS NULL AND a.end_date IS NULL AND s.closed_at IS NULL
  AND LOWER(COALESCE(s.school_type, '')) NOT LIKE '%core%'
  AND NOT EXISTS (SELECT 1 FROM activity o WHERE o.paired_school_visit_id = a.id)
ORDER BY a.id LIMIT 1`).Scan(&source, &owner, &partnerUser); err != nil {
		t.Skipf("no partner school visit owned by a CCEO in this seed: %v", err)
	}
	borrowAccount(t, owner)
	today := time.Now().In(kampala)
	day := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, kampala).AddDate(0, 0, 5)
	id := cuid.New()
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
  'id', $2::text, 'status', 'partner_scheduled', 'planned_date', $3::text, 'scheduled_date', $4::text,
  'fy', $5::text, 'partner_date_set_by', 'partner', 'payment_status', 'none', 'execution_started_at', NULL,
  'actual_delivery_date', NULL, 'reschedule_count', 0, 'created_at', now(), 'updated_at', now()))).*
FROM activity a WHERE a.id = $1`, source, id, day.Format(time.DateOnly),
		day.Add(13*time.Hour).Format(time.RFC3339), strconv.Itoa(fiscalYearOf(day))); err != nil {
		t.Fatalf("staging the partner's dated work: %v", err)
	}
	token := sessionOf(t, owner, seededPassword).GetAccessToken()
	drawers := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL)
	path := "/my-plan/" + id + "/cancel-drawer"
	save := func(reason string) *screensv1.SaveDrawerResponse {
		t.Helper()
		answer, err := drawers.SaveDrawer(ctx, authed(&screensv1.SaveDrawerRequest{Path: path,
			Values: map[string]string{"reason": reason}}, token))
		if err != nil {
			t.Fatalf("cancelling: %v", err)
		}
		return answer.Msg
	}
	if r := save(""); r.GetSaved() || !strings.Contains(r.GetError(), "Give a reason this activity is being cancelled.") {
		t.Fatalf("no reason: %+v", r)
	}
	if r := save("The school asked us to wait"); !r.GetSaved() {
		t.Fatalf("the cancel: %+v", r)
	}
	var status string
	if err := admin.QueryRow(ctx, `SELECT status FROM activity WHERE id = $1`, id).Scan(&status); err != nil || status != "cancelled" {
		t.Fatalf("the cancelled work: %s %v", status, err)
	}
	var told int
	if err := admin.QueryRow(ctx, `SELECT count(*) FROM notification WHERE context_id = $1 AND recipient_id = $2
  AND source_event_type = 'partner_booking_cancelled'`, id, partnerUser).Scan(&told); err != nil || told != 1 {
		t.Fatalf("the partner told: %d %v", told, err)
	}
}

// fiscalYearOf is the operational year a day falls in (October first).
func fiscalYearOf(day time.Time) int {
	if day.Month() >= time.October {
		return day.Year() + 1
	}
	return day.Year()
}
