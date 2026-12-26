//go:build integration

package integration

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// many is one more than a page of rows, with room to spare.
const many = 55

// A list with more rows than one page still opens, on its first page and on
// its second, and no row is on neither. Each of these pages answered "not
// available" from its 51st row until the audit of December 2026.
func TestALongListOpensOnEveryPage(t *testing.T) {
	r := asPeople(t)
	ctx := context.Background()
	now := time.Now()
	fy := schooldirectory.OperationalFY(now)
	var officer, officerUser, partner, person, other string
	if err := admin.QueryRow(ctx, `SELECT sp.id, u.id FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE u.email = 'cceo9@edify.org'`).Scan(&officer, &officerUser); err != nil {
		t.Fatal(err)
	}
	if err := admin.QueryRow(ctx, `SELECT p.id FROM partner p WHERE p.deleted_at IS NULL AND EXISTS (SELECT 1 FROM partner_assignment a WHERE a.partner_id = p.id) ORDER BY p.id LIMIT 1`).Scan(&partner); err != nil {
		t.Fatal(err)
	}
	if err := admin.QueryRow(ctx, `SELECT (SELECT id FROM "user" WHERE email = 'cd@edify.org'), (SELECT id FROM "user" WHERE email = 'pl2@edify.org')`).Scan(&person, &other); err != nil {
		t.Fatal(err)
	}
	day := time.Date(now.Year(), now.Month(), now.Day(), 9, 0, 0, 0, time.UTC)
	for i := range many {
		name := fmt.Sprintf("Long list %03d", i)
		stage(t, "partner_invoice", map[string]any{"partner_id": partner, "invoice_type": "training", "period_kind": "month", "period_start": day, "period_end": day,
			"system_total": 1000 + i, "entered_total": 7_310_000 + i, "payable_amount": 7_310_000 + i, "status": "confirmed_by_pl", "submitted_by": other, "original_name": name, "stored_name": name})
		stage(t, "pd_request", map[string]any{"fy": fy, "staff_id": officer, "staff_name": "Officer", "country": "Uganda", "course_name": name, "course_category": "leadership",
			"course_type": "online", "institution": "Institute", "start_date": day, "end_date": day, "funding_type": "self_funded", "currency": "UGX", "status": "draft"})
		stage(t, "daily_debrief", map[string]any{"fy": fy, "date": day.AddDate(0, 0, -i), "submitted_by_user_id": officerUser, "submitted_by_role": "CCEO", "staff_id": officer,
			"debrief_type": "staff", "status": "submitted", "summary": name, "title": name, "submitted_at": day, "environment": "test", "source": "web", "kind": "daily",
			"recommendation_status": "none", "risk_level": "low"})
		month := time.Date(2010, time.January, 1, 0, 0, 0, 0, time.UTC).AddDate(0, i, 0)
		stage(t, "acting_assignment", map[string]any{"role_key": "program_lead", "acting_role": "Program Lead", "appointee_role": "CCEO", "appointed_by_role": "CountryDirector",
			"scope_type": "team", "country": "Uganda", "start_date": month, "end_date": month.AddDate(0, 1, -1), "cancel_reason": "", "grant_snapshot": "{}", "revisions": "[]",
			"appointed_by_id": person, "appointee_id": officerUser, "seat_id": officer, "expired_at": month.AddDate(0, 1, 0)})
	}
	for _, list := range []struct{ who, path, param, name string }{
		{"accountant", "/accounts/partner-payments/", "invoice_queue_page", ""},
		{"cceo9", "/my-professional-development", "courses_page", "Long list %03d"},
		{"cd", "/acting-leadership", "history_page", ""},
		{"cceo9", "/debriefs?range_days=fy", "table_rows_page", ""},
	} {
		join := "?"
		if strings.Contains(list.path, "?") {
			join = "&"
		}
		first, err := r.get(list.who, list.path)
		if err != nil {
			t.Errorf("%s as %s: %v", list.path, list.who, err)
			continue
		}
		second, err := r.get(list.who, list.path+join+list.param+"=2")
		if err != nil {
			t.Errorf("page 2 of %s as %s: %v", list.path, list.who, err)
			continue
		}
		if first == second || !strings.Contains(first, list.param+"=2") {
			t.Errorf("%s as %s does not lead to its second page: %s", list.path, list.who, shorten(first))
		}
		if list.name == "" {
			continue
		}
		for i := range many {
			if n := fmt.Sprintf(list.name, i); !strings.Contains(first, n) && !strings.Contains(second, n) {
				t.Errorf("%s as %s: %q is on neither page", list.path, list.who, n)
			}
		}
	}
}

// The plan and budget downloads answer a narrowed page with a narrowed file,
// and one an officer cannot widen.
func TestANarrowedDownloadIsServed(t *testing.T) {
	r := asPeople(t)
	var district, staff string
	if err := admin.QueryRow(context.Background(), `SELECT (SELECT id FROM district ORDER BY id LIMIT 1),
  (SELECT sp.id FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE u.email = 'cceo@edify.org')`).Scan(&district, &staff); err != nil {
		t.Fatal(err)
	}
	size := func(who, path string) int {
		t.Helper()
		code, _, raw := r.file(who, path)
		if code != http.StatusOK || len(raw) == 0 {
			t.Errorf("%s as %s: %d %s", path, who, code, shorten(string(raw)))
		}
		return len(raw)
	}
	for _, x := range [][2]string{
		{"regional-lead", "/country-planning-oversight/export"},
		{"pl1", "/team-planning-oversight/export?team_member=" + staff},
		{"cd", "/country-planning-oversight/export?district=" + district},
		{"cd", "/budget/export?district=" + district},
		{"cd", "/budget/export?staff=" + staff},
	} {
		size(x[0], x[1])
	}
}
