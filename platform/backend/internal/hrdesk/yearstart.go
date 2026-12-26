package hrdesk

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/perfconversation"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const yearBegun = "The new fiscal year has started. Agree every applicable non-student activity target—including visits, SSA, training and MSCS—with your " +
	"manager. Prior-year results remain available as history."

// StartYear is ensure_current_fiscal_year: once a year, from 1 October, it
// keeps the old year's figures, closes its cycles, opens the new ones, sets
// each school's assessment state from the new year's own records and drafts
// everyone's agreement. It opens new containers and never clears an old
// one, so last year stays readable. The year's row is locked while it runs:
// a second scheduler waits, then finds the year started. It answers how
// many agreements it drafted.
func StartYear(ctx context.Context, d *desk.Desk) (int, error) {
	c := d.System(ctx)
	fy := schooldirectory.FYOfDay(c.Now.In(c.Zone))
	var started bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM hr_fiscal_year_rollover WHERE fy = $1 AND completed_at IS NOT NULL)`, []any{fy}, &started); err != nil || started {
		return 0, err
	}
	drafted := 0
	err := c.InTx(func() (err error) {
		drafted, err = startYear(c, fy)
		return err
	})
	return drafted, err
}

func startYear(c *desk.Call, fy string) (int, error) {
	const by = "system"
	n, err := strconv.Atoi(fy)
	if err != nil {
		return 0, fmt.Errorf("hrdesk: the financial year %q: %w", fy, err)
	}
	last, deadline := strconv.Itoa(n-1), time.Date(n-1, time.October, 31, 0, 0, 0, 0, time.UTC)

	if _, err := c.Exec(`INSERT INTO hr_fiscal_year_rollover (id, created_at, updated_at, fy, previous_fy, initiated_by, started_at, summary)
VALUES ($1, $2, $2, $3, $4, $5, $2, '{}') ON CONFLICT (fy) DO NOTHING`, cuid.New(), c.Now, fy, last, by); err != nil {
		return 0, err
	}
	var marker string
	var started bool
	if _, err := c.One(`SELECT id, completed_at IS NOT NULL FROM hr_fiscal_year_rollover WHERE fy = $1 FOR UPDATE`, []any{fy}, &marker, &started); err != nil || started {
		return 0, err
	}

	frozen, err := closeYear(c, last)
	if err != nil {
		return 0, err
	}
	strategic, cycle, err := openYear(c, fy, by, deadline)
	if err != nil {
		return 0, err
	}
	var reset int
	if _, err := c.One(`SELECT gateway_scheduler.start_ssa_year($1, $2)`, []any{fy, c.Now}, &reset); err != nil {
		return 0, err
	}

	type member struct {
		ID, User, Role string
		Schools        int
		Drafted        bool
	}
	staff, err := desk.Rows[member](c, `
SELECT sp.id, u.id, COALESCE(u.active_role, ''), (SELECT count(*) FROM staff_school_assignment a WHERE a.staff_id = sp.id)::int,
  EXISTS (SELECT 1 FROM hr_performance_review r WHERE r.staff_id = sp.id AND r.fy = $1 AND r.review_type = $2)
FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id
WHERE sp.deleted_at IS NULL AND sp.onboarding_state = 'active' AND u.is_active AND u.deleted_at IS NULL ORDER BY sp.id`, fy, annual)
	if err != nil {
		return 0, err
	}
	carried, err := commitments(c, fy)
	if err != nil {
		return 0, err
	}
	drafted, told := 0, make([]string, 0, len(staff))
	for _, m := range staff {
		told = append(told, m.User)
		if m.Drafted {
			continue
		}
		if err := draft(c, m.ID, fy, deadline, m.Schools, carried[m.Role]); err != nil {
			return 0, err
		}
		drafted++
	}

	var activities, credits, verified, validated int
	if _, err := c.One(`SELECT (SELECT count(*) FROM activity WHERE fy = $1), (SELECT count(*) FROM target_achievement_ledger WHERE fy = $1 AND validation_status = 'validated'),
  (SELECT count(*) FROM activity WHERE fy = $2 AND deleted_at IS NULL AND status IN ('ia_verified', 'accountant_confirmed', 'closed')),
  (SELECT count(*) FROM target_achievement_ledger WHERE fy = $2 AND validation_status = 'validated')`,
		[]any{last, fy}, &activities, &credits, &verified, &validated); err != nil {
		return 0, err
	}
	summary := map[string]any{"fy": fy, "previousFy": last, "previousActivities": activities, "previousValidatedCredits": credits,
		"previousYearSnapshotsCreated": frozen, "activeStaff": len(staff), "draftAgreementsCreated": drafted, "currentVerifiedActivities": verified,
		"currentValidatedCredits": validated, "schoolsResetToSsaRequired": reset, "prioritySource": "user_set_strategic_priorities_and_agreements"}
	if _, err := c.Exec(`UPDATE hr_fiscal_year_rollover SET previous_fy = $2, initiated_by = $3, performance_cycle_id = $4, strategic_priority_cycle_id = $5,
  summary = $6, completed_at = $7, updated_at = $7 WHERE id = $1`, marker, last, by, cycle, strategic, summary, c.Now); err != nil {
		return 0, err
	}
	c.Tells(desk.Notice{Event: "fiscal_year_priority_setting", Category: "hr", Priority: "high", Title: "Set your FY" + fy + " priorities", Body: yearBegun,
		Kind: "PerformanceCycle", ID: fy}, told...)
	return drafted, c.AuditRow(desk.Row{Action: "hr.fiscal_year_rolled_over", Kind: "FiscalYearRollover", ID: fy, Actor: by, NoRole: true, Payload: summary})
}

// closeYear keeps the year-end figures of every agreement that has none and
// closes the year's two cycles. It answers how many it kept.
func closeYear(c *desk.Call, fy string) (int, error) {
	closed, err := c.Exec(`UPDATE hr_performance_cycle SET active_window = 'none', status = 'closed', updated_at = $2 WHERE fy = $1`, fy, c.Now)
	if err != nil {
		return 0, err
	}
	kept := 0
	if closed > 0 {
		reviews, err := desk.Column[string](c, `SELECT r.id FROM hr_performance_review r WHERE r.fy = $1 AND r.review_type = $2
  AND NOT EXISTS (SELECT 1 FROM hr_performance_snapshot s WHERE s.review_id = r.id AND s."window" = 'year_end') ORDER BY r.id`, fy, annual)
		if err != nil {
			return 0, err
		}
		for _, id := range reviews {
			if err := freeze(c, id, "year_end"); err != nil {
				return 0, err
			}
			kept++
		}
	}
	_, err = c.Exec(`UPDATE hr_strategic_priority_cycle SET status = 'closed', updated_at = $2 WHERE financial_year = $1 AND status NOT IN ('closed', 'archived')`, fy, c.Now)
	return kept, err
}

// openYear is the year's two cycles: made, or the ones people already
// began, with the priorities written before there was a cycle to hold them.
func openYear(c *desk.Call, fy, by string, deadline time.Time) (strategic, cycle string, err error) {
	if _, err = c.Exec(`INSERT INTO hr_strategic_priority_cycle (id, created_at, updated_at, financial_year, title, scope_type, status, version, created_by, updated_by)
VALUES ($1, $2, $2, $3::varchar, 'FY' || $3::varchar || ' Strategic Priorities', 'regional', 'draft', 1, $4, $4) ON CONFLICT (financial_year) DO NOTHING`,
		cuid.New(), c.Now, fy, by); err != nil {
		return "", "", err
	}
	if _, err = c.One(`SELECT id FROM hr_strategic_priority_cycle WHERE financial_year = $1`, []any{fy}, &strategic); err != nil {
		return "", "", err
	}
	if _, err = c.Exec(`UPDATE hr_strategic_priority SET cycle_id = $2 WHERE fy = $1 AND cycle_id IS NULL`, fy, strategic); err != nil {
		return "", "", err
	}
	if _, err = c.Exec(`INSERT INTO hr_performance_cycle (id, created_at, updated_at, fy, strategic_priority_cycle_id, active_window, window_opened_at, window_deadline, status, reopening_reason)
VALUES ($1, $2, $2, $3, $4, 'priority_setting', $2, $5, 'open', '') ON CONFLICT (fy) DO UPDATE SET
  strategic_priority_cycle_id = EXCLUDED.strategic_priority_cycle_id,
  status = CASE WHEN hr_performance_cycle.status = 'closed' THEN 'open' ELSE hr_performance_cycle.status END,
  window_opened_at = CASE WHEN hr_performance_cycle.active_window = 'none' THEN EXCLUDED.window_opened_at ELSE hr_performance_cycle.window_opened_at END,
  window_deadline = CASE WHEN hr_performance_cycle.active_window = 'none' THEN EXCLUDED.window_deadline ELSE hr_performance_cycle.window_deadline END,
  active_window = CASE WHEN hr_performance_cycle.active_window = 'none' THEN 'priority_setting' ELSE hr_performance_cycle.active_window END,
  updated_at = EXCLUDED.updated_at`, cuid.New(), c.Now, fy, strategic, deadline); err != nil {
		return "", "", err
	}
	_, err = c.One(`SELECT id FROM hr_performance_cycle WHERE fy = $1`, []any{fy}, &cycle)
	return strategic, cycle, err
}

// freeze keeps an agreement's figures for a window.
func freeze(c *desk.Call, review, window string) error {
	data, err := perfconversation.Freeze(c, c.Q, review, c.Now)
	if err != nil {
		return err
	}
	_, err = c.Exec(`INSERT INTO hr_performance_snapshot (id, created_at, updated_at, review_id, "window", data, taken_at) VALUES ($1, $2, $2, $3, $4, $5, $2)`,
		cuid.New(), c.Now, review, window, data)
	return err
}
