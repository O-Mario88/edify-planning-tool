//go:build integration

package integration

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

// What waits for the Regional Vice President is on their To-Do list, and
// leaves it once it is answered (audit of 30 December 2026, §5 and §20).
func TestWhatWaitsForTheVicePresidentIsOnTheirList(t *testing.T) {
	r := startRegion(t)
	r.furnish()
	now := time.Now()
	stage(t, "leadership_escalation", map[string]any{"raised_by_user_id": r.ids["cd"], "raised_by_name": "Test Director", "addressed_role": "RVP",
		"category": "budget", "severity": "high", "subject": "Fuel prices are up", "detail": "By a fifth", "status": "open", "country_id": "Uganda", "created_at": now, "updated_at": now})
	stage(t, "leadership_escalation", map[string]any{"raised_by_user_id": r.ids["cceo"], "raised_by_name": "Test Officer", "addressed_role": "CD",
		"category": "budget", "severity": "high", "subject": "For the director only", "detail": "—", "status": "open", "country_id": "Uganda", "created_at": now, "updated_at": now})
	stage(t, "leave", map[string]any{"staff_id": r.text(`SELECT id FROM staff_profile WHERE user_id = $1`, r.ids["cd"]), "type": "annual", "start_date": now.AddDate(0, 1, 0).Format(time.DateOnly), "end_date": now.AddDate(0, 1, 2).Format(time.DateOnly),
		"days": 3, "status": "pending", "reason": "Rest", "created_at": now, "updated_at": now})
	report := r.text(`INSERT INTO teacher_learning.report (region_id, period, starts_on, ends_on, figures, achievements, challenges, next_steps, by_user_id, submitted_at)
 VALUES ($1::uuid, 'weekly', '2026-12-21', '2026-12-27', '{}', 'Two courses', '', '', $2, now()) RETURNING id::text`, r.region, r.ids["otc"])
	t.Cleanup(func() { r.exec(`DELETE FROM teacher_learning.report WHERE id = $1::uuid`, report) })
	r.shows("rvp", "/todos", "Decide an Escalation", "Fuel prices are up", "Review Leave Request", "Read an Online Learning Report")
	if got := r.page("rvp", "/todos"); strings.Contains(got, "For the director only") {
		t.Error("the Regional Vice President is asked to decide what was put to the Country Director")
	}
	if got := r.page("hrd", "/todos"); strings.Contains(got, "Fuel prices are up") {
		t.Error("the HR Director is asked to decide an escalation of the Vice President's")
	}
	r.saves("rvp", "/teacher-learning/reports/weekly/2026-12-21/read", nil)
	if got := r.page("rvp", "/todos"); strings.Contains(got, "Read an Online Learning Report") {
		t.Error("a report that was read is still asked for")
	}
}

// The Dashboard counts schools without an assessment, and what is still
// owed, as the country page and Tasks do.
func TestTheVicePresidentsFiguresAgree(t *testing.T) {
	r := startRegion(t)
	r.furnish()
	number := func(page, pattern string) string {
		t.Helper()
		m := regexp.MustCompile(pattern).FindStringSubmatch(page)
		if m == nil {
			t.Fatalf("no %s in %s", pattern, shorten(page))
		}
		return strings.ReplaceAll(m[1], ",", "")
	}
	country := number(r.page("rvp", "/regional/countries/ug?tab=schools"), `(\d[\d,]*) schools have no confirmed SSA this year`)
	if operating := r.text(`SELECT count(*)::text FROM school s WHERE s.deleted_at IS NULL AND NOT EXISTS (SELECT 1 FROM ssa_record x WHERE x.school_id = s.id AND x.deleted_at IS NULL AND x.verification_status = 'confirmed' AND x.fy = $1)`, fyNow()); country != operating {
		t.Errorf("the country page counts %s schools without an assessment, the records say %s", country, operating)
	}
	// A follow-up the Regional Program Lead keeps on their own pages is not
	// one of the Vice President's tasks.
	open := number(r.page("rvp", "/regional/tasks"), `"label":\s*"Open",\s*"value":\s*"(\d+)"`)
	if pending := number(r.page("rvp", "/regional/direct-reports"), `"label":\s*"Pending tasks",\s*"value":\s*"(\d+)"`); pending != open {
		t.Errorf("Direct Reports counts %s tasks and Tasks %s", pending, open)
	}
}

// People who came to an online session are in the region's training totals,
// and a session a staff plan records too counts once. Each year is read once,
// since a figure is kept for a while.
func TestOnlineAttendanceIsInTheTrainingTotals(t *testing.T) {
	r := startRegion(t)
	r.furnish()
	school := r.text(`SELECT id FROM school WHERE deleted_at IS NULL ORDER BY id LIMIT 1`)
	uganda := r.text(`SELECT id::text FROM country_registry.country WHERE code = 'UG'`)
	session := r.text(`SELECT id::text FROM org_structure.online_session WHERE region_id = $1::uuid ORDER BY starts_at LIMIT 1`, r.region)
	r.exec(`DELETE FROM org_structure.online_session_school WHERE session_id = $1::uuid`, session)
	r.exec(`INSERT INTO org_structure.online_session_school (session_id, school_id, country_id, teachers_attended, leaders_attended, added_by, added_at) VALUES ($1::uuid, $2, $3::uuid, 7, 2, 'test', now())`, session, school, uganda)
	for _, year := range []struct {
		fy   string
		plan bool
	}{{"2025", false}, {"2026", true}} {
		day := "20" + year.fy[2:] + "-03-10"
		r.exec(`UPDATE org_structure.online_session SET status = 'completed', owner_position = '', fy = $2, starts_at = ($3::date + time '09:00') AT TIME ZONE 'Africa/Kampala' WHERE id = $1::uuid`, session, year.fy, day)
		if year.plan {
			stage(t, "activity", map[string]any{"activity_type": "training", "fy": year.fy, "quarter": "Q2", "delivery_type": "staff", "status": "ia_verified", "school_id": school,
				"planned_date": mustDay(t, day), "delivery_method_snapshot": "online", "teachers_attended": 7, "leaders_attended": 2})
		}
		page := r.page("rvp", "/regional/programs?fy="+year.fy)
		m := regexp.MustCompile(`"label":\s*"Teachers and leaders",\s*"value":\s*"([^"]+)",\s*"helper":\s*"([^"]+)"`).FindStringSubmatch(page)
		if m == nil || m[1] != "9" || !strings.HasPrefix(m[2], "9 of them online") {
			t.Errorf("%s: nine people came online, the page says %v", year.fy, m)
		}
	}
}

func mustDay(t *testing.T, day string) time.Time {
	t.Helper()
	d, err := time.Parse(time.DateOnly, day)
	if err != nil {
		t.Fatal(err)
	}
	return d
}
