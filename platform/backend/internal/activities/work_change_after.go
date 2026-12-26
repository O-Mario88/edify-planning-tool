package activities

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/audit"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// giveBackSlots is give_back_slots: the package slots a called-off plan held
// go back to their package, and what is still live takes the first slots; with
// a school's code, the slot that school no longer holds.
func (s *Service) giveBackSlots(ctx context.Context, tx pgx.Tx, id, schoolCode string, now time.Time) error {
	rows, err := tx.Query(ctx, `SELECT gateway_desk.give_back_slots($1, $2, $3)`, id, schoolCode, now)
	if err != nil {
		return fmt.Errorf("activities: giving the package slots back: %w", err)
	}
	plans, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("activities: giving the package slots back: %w", err)
	}
	for _, plan := range plans {
		if err := resyncPlanCompletion(ctx, tx, plan, now); err != nil {
			return err
		}
	}
	return nil
}

func writeTrail(ctx context.Context, tx pgx.Tx, id, kind string, from, to time.Time, was, is, reason string, now time.Time) error {
	if _, err := tx.Exec(ctx, `INSERT INTO activity_schedule_change (id, kind, from_day, to_day, from_status,
  to_status, reason, changed_at, activity_id) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, cuid.New(), kind,
		from.Format(time.DateOnly), to.Format(time.DateOnly), was, is, reason, now, id); err != nil {
		return fmt.Errorf("activities: writing the schedule trail: %w", err)
	}
	return nil
}

// auditPlan is one view's audit row about a plan, with the stamps log() adds.
func (s *Service) auditPlan(ctx context.Context, p auth.Principal, action, id string, success bool, reason string, payload map[string]any, origin Origin) error {
	return s.inWriteTx(ctx, func(tx pgx.Tx) error {
		cover, err := coverageStamp(ctx, tx, p.UserID, s.now())
		if err != nil {
			return err
		}
		var kept any
		if payload != nil || cover != nil {
			if payload == nil {
				payload = map[string]any{}
			}
			kept = withStamps(payload, cover)
		}
		_, err = audit.Append(ctx, tx, audit.Entry{Action: action, SubjectKind: audit.Text("Activity"), SubjectID: audit.Text(id),
			ActorID: audit.Text(p.UserID), ActorRole: &p.ActiveRole, Success: success, Reason: audit.Text(reason), Payload: kept,
			IPAddress: nilIfEmpty(origin.IP), UserAgent: nilIfEmpty(origin.UserAgent), CorrelationID: nilIfEmpty(origin.CorrelationID)}, s.now())
		return err
	})
}

// settlePlanNotices closes the notices a plan's change answers: its overdue
// reminder. The owner's day-off notices are the day_off_alerts job's.
func (s *Service) settlePlanNotices(ctx context.Context, id string) error {
	return s.inWriteTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `SELECT gateway_notifications.resolve_condition($1, 'activity', $2, $3)`, rules.Move.OverdueEvent, id, s.now())
		return err
	})
}

// tellFrozenWeek is _notify_frozen_weekly_request: a sent or approved week
// still holds the cancelled amount, so its owner and the accountants are told
// to have it returned.
func (s *Service) tellFrozenWeek(ctx context.Context, stop *cancelPlan) error {
	type week struct {
		id, owner string
		start     time.Time
		total     int64
	}
	rows, err := s.db.Query(ctx, `SELECT DISTINCT w.id, w.responsible_user, w.week_start_date, w.total_amount FROM weekly_fund_request w
  JOIN weekly_fund_request_line l ON l.weekly_fund_request_id = w.id JOIN activity_schedule_cost_line cl ON cl.id = l.activity_budget_line_id
 WHERE cl.activity_id = $1 AND NOT (w.status = ANY ($2)) AND w.status NOT IN ('disbursed', 'accounted')`, stop.a.id, rebuildableWeeklyStatuses)
	if err != nil {
		return fmt.Errorf("activities: reading the sent requests: %w", err)
	}
	weeks, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (w week, err error) {
		return w, r.Scan(&w.id, &w.owner, &w.start, &w.total)
	})
	if err != nil {
		return fmt.Errorf("activities: reading the sent requests: %w", err)
	}
	if rows, err = s.db.Query(ctx, `SELECT id FROM "user" WHERE active_role = 'Accountant' AND is_active ORDER BY id`); err != nil {
		return fmt.Errorf("activities: reading the accountants: %w", err)
	}
	accountants, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("activities: reading the accountants: %w", err)
	}
	var what string
	if err := s.db.QueryRow(ctx, `SELECT COALESCE(NULLIF(activity_name_snapshot, ''), initcap(replace(activity_type, '_', ' '))) FROM activity WHERE id = $1`,
		stop.a.id).Scan(&what); err != nil {
		return fmt.Errorf("activities: reading the plan's name: %w", err)
	}
	notices := workflowNotices{db: s.db, push: s.noticePush, live: s.live, logger: s.logger}
	for _, w := range weeks {
		told := []noticeRecipient{}
		for _, id := range append([]string{w.owner}, accountants...) {
			if id != "" {
				told = append(told, noticeRecipient{id: id, route: "/fund-requests/weekly/" + w.id, label: "Open Request"})
			}
		}
		if err := notices.sendTo(ctx, s.now(), w.id, stop.p.UserID, Origin{}, scheduledNotice{
			title: "Cancelled work inside a submitted weekly request", event: "weekly_fund_request_invalidated", category: "finance",
			contextType: "WeeklyFundRequest", priority: "high",
			body: fmt.Sprintf("%s was cancelled, but its amount is still inside the submitted/approved week of %s ("+homecountry.Currency+" %s). "+
				"Return that request so the week rebuilds without it — it cannot be disbursed as approved.", what, w.start.Format("02 Jan"), groupThousands(w.total)),
		}, told); err != nil {
			return err
		}
	}
	return nil
}
