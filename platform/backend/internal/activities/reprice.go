package activities

// Re-pricing a plan the Cost Catalogue has moved past
// (activities.services.reprice_activity, as apps.budget.repricing asks it):
// the plan put through the single cost writer again at the card for its
// day. Work priced on its own is priced alone; a visit sharing its day has
// its day settled again (the batch re-prices every visit of the day and
// rebuilds its weekly request and monthly draft). The writer's finance
// guards keep a plan whose money has moved or whose request has left its
// owner's hands at the cost it was approved at. A plan priced online, as an
// in-school Training carried by its visit or with a missing rate, is not re-priced here yet: it is left.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pricing"
)

// Reprice outcomes.
const (
	Repriced = "repriced"
	Kept     = "kept"
	Left     = "left"
)

// RepriceResult is what re-pricing one plan did: the outcome, the refusal
// that kept it, and the day it settled ("" for work priced alone).
type RepriceResult struct {
	Outcome, Refusal, Day string
}

// Reprice re-prices the plan id.
func (n *NativePricing) Reprice(ctx context.Context, id string) (RepriceResult, error) {
	priced, err := pricing.PriceStored(ctx, n.pool, id)
	if errors.Is(err, pricing.ErrLockedWeek) {
		return RepriceResult{Outcome: Kept, Refusal: weekAlreadySent}, nil
	}
	if err != nil {
		return RepriceResult{}, err
	}
	switch priced.Path {
	case pricing.PathAlone, pricing.PathPair, pricing.PathOnline:
		return n.repriceAlone(ctx, id)
	case pricing.PathDay:
		return n.repriceDay(ctx, id)
	}
	return RepriceResult{Outcome: Left}, nil
}

func (n *NativePricing) repriceAlone(ctx context.Context, id string) (RepriceResult, error) {
	refusal, err := pricing.MoneyGuard(ctx, n.pool, []string{id})
	if err != nil || refusal != "" {
		return RepriceResult{Outcome: Kept, Refusal: refusal}, err
	}
	tx, err := n.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return RepriceResult{}, fmt.Errorf("activities: opening the re-pricing: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := n.repriceAloneIn(ctx, tx, id); err != nil {
		if errors.Is(err, errCostMissing) {
			return RepriceResult{Outcome: Left}, nil
		}
		return RepriceResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return RepriceResult{}, fmt.Errorf("activities: committing the re-pricing: %w", err)
	}
	return RepriceResult{Outcome: Repriced}, nil
}

// repriceAloneIn prices a plan priced on its own again inside tx. The weeks
// and months its old lines sat in are re-filed too, so a request the plan
// left is not left with its old amount (prior_buckets).
func (n *NativePricing) repriceAloneIn(ctx context.Context, tx pgx.Tx, id string) error {
	inputs, err := storedCostInputs(ctx, tx, id)
	if err != nil {
		return err
	}
	prior, err := priorBuckets(ctx, tx, id)
	if err != nil {
		return err
	}
	if err := n.PriceAloneInTx(ctx, tx, id, "", "", inputs); err != nil {
		return err
	}
	return refileDayMoney(ctx, tx, prior, n.clock())
}

// repriceDay settles the plan's day again, through the costs-to-follow row
// every day settlement is written from. A plan not on its owner's day for
// its date (its owner or its day changed) leaves the day it is on for that
// one, made when the owner has none (attach_activity_to_batch).
func (n *NativePricing) repriceDay(ctx context.Context, id string) (RepriceResult, error) {
	var batch, held *string
	var owner, districtID, districtName string
	var day, on *time.Time
	if err := n.pool.QueryRow(ctx, `SELECT a.daily_visit_batch_id, b.responsible_user, b.visit_date, a.planned_date,
  COALESCE((SELECT p.user_id FROM staff_profile p WHERE p.id = a.responsible_staff_id), (SELECT u.id FROM "user" u WHERE u.id = a.responsible_staff_id), ''),
  COALESCE(d.id, ''), COALESCE(d.name, '')
FROM activity a LEFT JOIN daily_visit_batch b ON b.id = a.daily_visit_batch_id LEFT JOIN school s ON s.id = a.school_id
LEFT JOIN cluster c ON c.id = a.cluster_id
LEFT JOIN district d ON d.id = COALESCE(s.district_id, c.district_id, a.event_district_id) WHERE a.id = $1`, id).Scan(&batch, &held, &on, &day, &owner, &districtID, &districtName); err != nil {
		return RepriceResult{}, fmt.Errorf("activities: reading the plan's day: %w", err)
	}
	if day == nil || owner == "" {
		return RepriceResult{Outcome: Left}, nil
	}
	settled := batch != nil && held != nil && *held == owner && on != nil && sameDay(*on, *day)
	refusal, err := "", error(nil)
	if batch != nil {
		refusal, err = pricing.DayMoneyGuard(ctx, n.pool, *batch)
	} else {
		refusal, err = pricing.MoneyGuard(ctx, n.pool, []string{id})
	}
	if err != nil || refusal != "" {
		return RepriceResult{Outcome: Kept, Refusal: refusal, Day: deref(batch)}, err
	}
	home, err := n.loadStaffProfile(ctx, owner)
	if err != nil {
		return RepriceResult{}, err
	}
	tx, err := n.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return RepriceResult{}, fmt.Errorf("activities: opening the day to re-price: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	days, weeks, months, owners := [][]string{}, [][]string{}, [][]any{}, []string{owner}
	joined := deref(batch)
	if !settled {
		prior, err := priorBuckets(ctx, tx, id)
		if err != nil {
			return RepriceResult{}, err
		}
		for _, w := range prior.sortedWeeks() {
			weeks, owners = append(weeks, []string{w.owner, w.start.Format(time.DateOnly)}), append(owners, w.owner)
		}
		for _, m := range prior.sortedMonths() {
			months, owners = append(months, []any{m.owner, m.fy, m.month}), append(owners, m.owner)
		}
		if batch != nil && held != nil {
			days, owners = append(days, []string{*batch, *held}), append(owners, *held)
		}
		if joined, err = n.ownDay(ctx, tx, owner, *day, n.resolveDistrictType(home, districtID, districtName)); err != nil {
			return RepriceResult{}, err
		}
		if _, err := tx.Exec(ctx, `UPDATE activity SET daily_visit_batch_id = $2, updated_at = $3 WHERE id = $1`, id, joined, n.clock()); err != nil {
			return RepriceResult{}, fmt.Errorf("activities: joining the owner's day: %w", err)
		}
	}
	days = append(days, []string{joined, owner})
	steps, err := json.Marshal(map[string]any{
		"days": days, "together": false, "weeks": weeks, "months": months,
		"notes": []any{}, "change": nil,
	})
	if err != nil {
		return RepriceResult{}, err
	}
	sort.Strings(owners)
	ownersJSON, _ := json.Marshal(slices.Compact(owners))
	provenance, _ := json.Marshal(map[string]any{"ip": nil, "agent": nil, "correlation": nil, "acting": nil})
	var row int64
	if err := tx.QueryRow(ctx, `
INSERT INTO daily_visit_costs_to_follow (created_at, updated_at, owners, asked_by, asked_by_role, steps,
  provenance, attempts, held_reason)
VALUES ($1, $1, $2, '', '', $3, $4, 0, '') RETURNING id`, n.clock(), ownersJSON, steps, provenance).Scan(&row); err != nil {
		return RepriceResult{}, fmt.Errorf("activities: keeping the day to re-price: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return RepriceResult{}, fmt.Errorf("activities: keeping the day to re-price: %w", err)
	}
	if err := n.Settle(ctx, []int64{row}, ""); err != nil {
		// Settle records the failure on the row, which the sweep settles.
		slog.WarnContext(ctx, "activities: the re-priced day was not settled; the sweep takes it",
			slog.String("activity", id), slog.Int64("row", row), slog.String("error", err.Error()))
		return RepriceResult{Outcome: Left, Day: joined}, nil
	}
	return RepriceResult{Outcome: Repriced, Day: joined}, nil
}

// JoinDayInTx puts work with no school on its owner's day, made when the
// owner has none, and answers the day and the owner's user id.
func (n *NativePricing) JoinDayInTx(ctx context.Context, tx pgx.Tx, activityID, responsible, districtID string, day time.Time) (string, string, error) {
	prof, err := n.loadStaffProfile(ctx, responsible)
	if err != nil {
		return "", "", err
	}
	owner := prof.UserID
	if owner == "" {
		owner = responsible
	}
	var name string
	if districtID != "" {
		if err := tx.QueryRow(ctx, `SELECT COALESCE(name, '') FROM district WHERE id = $1`, districtID).Scan(&name); err != nil {
			return "", "", fmt.Errorf("activities: reading the work's district: %w", err)
		}
	}
	batch, err := n.ownDay(ctx, tx, owner, day, n.resolveDistrictType(prof, districtID, name))
	if err != nil {
		return "", "", err
	}
	if _, err := tx.Exec(ctx, `UPDATE activity SET daily_visit_batch_id = $2 WHERE id = $1`, activityID, batch); err != nil {
		return "", "", fmt.Errorf("activities: joining the owner's day: %w", err)
	}
	return batch, owner, nil
}

// ownDay is the owner's day, locked, or a new one with its defaults.
func (n *NativePricing) ownDay(ctx context.Context, tx pgx.Tx, owner string, day time.Time, districtType string) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `SELECT id FROM daily_visit_batch WHERE responsible_user = $1 AND visit_date = $2
ORDER BY created_at LIMIT 1 FOR UPDATE`, owner, day.Format(time.DateOnly)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		id = cuid.New()
		_, err = tx.Exec(ctx, `
INSERT INTO daily_visit_batch (id, created_at, updated_at, responsible_user, visit_date, district_type,
  rate_snapshot, daily_pool_amount, school_count, per_school_amount, workload_snapshot)
VALUES ($1, $2, $2, $3, $4, $5, '{}', 0, 0, 0, '{}')`, id, n.clock(), owner, day.Format(time.DateOnly), districtType)
	}
	if err != nil {
		return "", fmt.Errorf("activities: the owner's day: %w", err)
	}
	return id, nil
}

// priorBuckets is _price_activity's prior_buckets: the owner's weeks and
// months the plan's lines sit in before it is priced again.
func priorBuckets(ctx context.Context, tx pgx.Tx, id string) (*dayMoney, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT COALESCE(responsible_user, ''), COALESCE(fiscal_year, ''), COALESCE(month, 0),
  week_start_date FROM activity_schedule_cost_line WHERE activity_id = $1`, id)
	if err != nil {
		return nil, fmt.Errorf("activities: reading the plan's old weeks and months: %w", err)
	}
	defer rows.Close()
	money := newDayMoney()
	for rows.Next() {
		var owner, fy string
		var month int
		var week *time.Time
		if err := rows.Scan(&owner, &fy, &month, &week); err != nil {
			return nil, fmt.Errorf("activities: reading the plan's old weeks and months: %w", err)
		}
		money.addMonth(owner, fy, month)
		if week != nil {
			money.addWeek(owner, *week)
		}
	}
	return money, rows.Err()
}
