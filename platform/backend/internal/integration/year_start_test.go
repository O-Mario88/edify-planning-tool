//go:build integration

package integration

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrdesk"
)

// The year starts once: last year's figures are kept and its cycles closed,
// the new ones opened, everyone active has an agreement carrying the
// published priorities, and a school reads assessed only from the new
// year's own records. Two schedulers at the same moment start it once.
func TestAFinancialYearStartsOnceAndKeepsTheOldOne(t *testing.T) {
	ctx := context.Background()
	const last, fy = "2041", "2042"
	kampala, err := time.LoadLocation("Africa/Kampala")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2041, time.September, 30, 22, 5, 0, 0, time.UTC) // 1 October, 01:05 in Kampala
	count := func(sql string, args ...any) (n int) {
		t.Helper()
		if err := admin.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := admin.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE year_start_schools AS SELECT id, current_fy_ssa_status, planning_readiness, updated_at FROM school`)
	t.Cleanup(func() {
		for _, sql := range []string{
			`UPDATE school s SET current_fy_ssa_status = k.current_fy_ssa_status, planning_readiness = k.planning_readiness, updated_at = k.updated_at FROM year_start_schools k WHERE k.id = s.id`,
			`DROP TABLE year_start_schools`,
			`DELETE FROM hr_fiscal_year_rollover WHERE fy = '2042'`,
			`DELETE FROM hr_performance_priority WHERE review_id IN (SELECT id FROM hr_performance_review WHERE fy = '2042')`,
			`DELETE FROM hr_value_commitment WHERE review_id IN (SELECT id FROM hr_performance_review WHERE fy = '2042')`,
			`DELETE FROM hr_performance_snapshot WHERE review_id IN (SELECT id FROM hr_performance_review WHERE fy IN ('2041', '2042'))`,
			`DELETE FROM hr_performance_review WHERE fy = '2042'`,
			`DELETE FROM hr_performance_cycle WHERE fy = '2042'`,
			`UPDATE hr_strategic_priority SET cycle_id = NULL WHERE fy = '2042'`,
			`DELETE FROM hr_strategic_priority_cycle WHERE financial_year = '2042'`,
			`DELETE FROM notification WHERE context_id = '2042'`,
		} {
			if _, err := admin.Exec(ctx, sql); err != nil {
				t.Errorf("clearing up: %v", err)
			}
		}
	})

	var staff, role string
	if err := admin.QueryRow(ctx, `SELECT sp.id, u.active_role FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id
WHERE sp.deleted_at IS NULL AND sp.onboarding_state = 'active' AND u.is_active AND u.deleted_at IS NULL AND u.active_role = 'CCEO' ORDER BY sp.id LIMIT 1`).Scan(&staff, &role); err != nil {
		t.Fatal(err)
	}
	stage(t, "hr_performance_cycle", map[string]any{"fy": last, "active_window": "q3", "status": "open"})
	stage(t, "hr_strategic_priority_cycle", map[string]any{"financial_year": last, "status": "published", "version": 1})
	old := stage(t, "hr_performance_review", map[string]any{"staff_id": staff, "fy": last, "period": "FY" + last, "review_type": "annual_priorities", "stage": "priorities_agreed"})
	priority := stage(t, "hr_strategic_priority", map[string]any{"fy": fy, "title": "Visit every school", "level": "regional", "status": "published", "weight_min": 5, "weight_max": 40, "sequence": 1})
	stage(t, "hr_strategic_priority_role_rule", map[string]any{"priority_id": priority, "role": role, "accountability": "owner", "outcome_statement": "Each school visited", "metric_key": "direct_visits", "default_weight": 20, "sequence": 1})

	schools := []string{}
	rows, err := admin.Query(ctx, `SELECT id FROM school WHERE deleted_at IS NULL AND COALESCE(cluster_id, '') <> '' ORDER BY id LIMIT 4`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		schools = append(schools, id)
	}
	rows.Close()
	if len(schools) < 4 {
		t.Fatal("the test needs four schools in clusters")
	}
	exec(`UPDATE school SET current_fy_ssa_status = 'done', planning_readiness = 'ready_for_support_planning' WHERE id = ANY($1)`, schools[:3])
	exec(`UPDATE school SET current_fy_ssa_status = 'done', planning_readiness = 'scheduled' WHERE id = $1`, schools[3])
	stage(t, "ssa_record", map[string]any{"school_id": schools[1], "fy": fy, "verification_status": "confirmed", "deleted_at": nil})
	stage(t, "ssa_record", map[string]any{"school_id": schools[2], "fy": fy, "verification_status": "pending", "deleted_at": nil})

	d := &desk.Desk{Pool: gateway, Logger: slog.Default(), Now: func() time.Time { return now }, Zone: kampala}
	drafted, failed := [2]int{}, [2]error{}
	var both sync.WaitGroup
	for i := range 2 {
		both.Go(func() { drafted[i], failed[i] = hrdesk.StartYear(ctx, d) })
	}
	both.Wait()
	for _, err := range failed {
		if err != nil {
			t.Fatal(err)
		}
	}
	active := count(`SELECT count(*) FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.deleted_at IS NULL AND sp.onboarding_state = 'active' AND u.is_active AND u.deleted_at IS NULL`)
	if drafted[0]+drafted[1] != active || drafted[0]*drafted[1] != 0 {
		t.Errorf("agreements drafted %v, want all %d by one of the two", drafted, active)
	}
	if n := count(`SELECT count(*) FROM hr_performance_review WHERE fy = $1 AND review_type = 'annual_priorities' AND due_date = '2041-10-31'`, fy); n != active {
		t.Errorf("%d agreements for the new year, want %d", n, active)
	}
	for what, sql := range map[string]string{
		"the old cycle closed":              `SELECT count(*) FROM hr_performance_cycle WHERE fy = '2041' AND status = 'closed' AND active_window = 'none'`,
		"the old priorities closed":         `SELECT count(*) FROM hr_strategic_priority_cycle WHERE financial_year = '2041' AND status = 'closed'`,
		"the new cycle open until 31 Oct":   `SELECT count(*) FROM hr_performance_cycle WHERE fy = '2042' AND status = 'open' AND active_window = 'priority_setting' AND window_deadline = '2041-10-31' AND strategic_priority_cycle_id IS NOT NULL`,
		"the priorities joined their cycle": `SELECT count(*) FROM hr_strategic_priority p JOIN hr_strategic_priority_cycle c ON c.id = p.cycle_id WHERE p.fy = '2042' AND c.financial_year = '2042'`,
		"the year recorded":                 `SELECT count(*) FROM hr_fiscal_year_rollover WHERE fy = '2042' AND completed_at IS NOT NULL AND previous_fy = '2041'`,
		"one line in the audit":             `SELECT count(*) FROM audit_log WHERE action = 'hr.fiscal_year_rolled_over' AND subject_id = '2042'`,
	} {
		if n := count(sql); n != 1 {
			t.Errorf("%s: found %d, want 1", what, n)
		}
	}
	if n := count(`SELECT count(*) FROM hr_performance_snapshot WHERE review_id = $1 AND "window" = 'year_end'`, old); n != 1 {
		t.Errorf("last year's figures kept %d times, want once", n)
	}
	if n := count(`SELECT count(*) FROM hr_performance_review WHERE id = $1 AND stage = 'priorities_agreed'`, old); n != 1 {
		t.Error("last year's agreement was changed")
	}
	if n := count(`SELECT count(*) FROM hr_performance_priority p JOIN hr_performance_review r ON r.id = p.review_id WHERE r.staff_id = $1 AND r.fy = $2 AND p.metric_key = 'direct_visits' AND p.weight = 20`, staff, fy); n != 1 {
		t.Errorf("the officer's agreement carries the priority %d times, want once", n)
	}
	if n := count(`SELECT count(*) FROM notification WHERE context_id = $1 AND source_event_type = 'fiscal_year_priority_setting'`, fy); n != active {
		t.Errorf("%d people told, want %d", n, active)
	}
	for i, want := range [][2]string{{"not_done", "ready_for_baseline_ssa"}, {"done", "ready_for_support_planning"}, {"partner_assigned", "ready_for_baseline_ssa"}, {"not_done", "scheduled"}} {
		var got [2]string
		if err := admin.QueryRow(ctx, `SELECT current_fy_ssa_status, planning_readiness FROM school WHERE id = $1`, schools[i]).Scan(&got[0], &got[1]); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("school %d reads %v, want %v", i, got, want)
		}
	}
	if n, err := hrdesk.StartYear(ctx, d); err != nil || n != 0 {
		t.Errorf("a later run drafted %d (%v), want nothing", n, err)
	}
}
