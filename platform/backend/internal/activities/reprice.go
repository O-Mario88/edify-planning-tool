package activities

// Re-pricing a plan the Cost Catalogue has moved past
// (activities.services.reprice_activity, as apps.budget.repricing asks it):
// the plan put through the single cost writer again at the card for its
// day. Work priced on its own is priced alone; a visit sharing its day has
// its day settled again (the batch re-prices every visit of the day and
// rebuilds its weekly request and monthly draft). The writer's finance
// guards keep a plan whose money has moved or whose request has left its
// owner's hands at the cost it was approved at. A plan priced online, as an
// in-school Training carried by its visit, or with a missing rate or a
// regional reference card, is not re-priced here yet: it is left.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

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
	if err != nil {
		return RepriceResult{}, err
	}
	switch priced.Path {
	case pricing.PathAlone:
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
	inputs, err := storedCostInputs(ctx, tx, id)
	if err != nil {
		return RepriceResult{}, err
	}
	prior, err := priorBuckets(ctx, tx, id)
	if err != nil {
		return RepriceResult{}, err
	}
	if err := n.PriceAloneInTx(ctx, tx, id, "", "", inputs); err != nil {
		if errors.Is(err, errCostMissing) || errors.Is(err, errReferenceCard) {
			return RepriceResult{Outcome: Left}, nil
		}
		return RepriceResult{}, err
	}
	// The weeks and months the old lines sat in are re-filed too, so a
	// request the plan left is not left with its old amount (prior_buckets).
	if err := refileDayMoney(ctx, tx, prior, n.clock()); err != nil {
		return RepriceResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return RepriceResult{}, fmt.Errorf("activities: committing the re-pricing: %w", err)
	}
	return RepriceResult{Outcome: Repriced}, nil
}

// repriceDay settles the plan's day again, through the costs-to-follow row
// every day settlement is written from.
func (n *NativePricing) repriceDay(ctx context.Context, id string) (RepriceResult, error) {
	var batch, owner *string
	if err := n.pool.QueryRow(ctx, `SELECT a.daily_visit_batch_id, b.responsible_user FROM activity a
LEFT JOIN daily_visit_batch b ON b.id = a.daily_visit_batch_id WHERE a.id = $1`, id).Scan(&batch, &owner); err != nil {
		return RepriceResult{}, fmt.Errorf("activities: reading the plan's day: %w", err)
	}
	if batch == nil || owner == nil {
		// Not yet on a day of its own: joining one is not done here.
		return RepriceResult{Outcome: Left}, nil
	}
	refusal, err := pricing.DayMoneyGuard(ctx, n.pool, *batch)
	if err != nil || refusal != "" {
		return RepriceResult{Outcome: Kept, Refusal: refusal, Day: *batch}, err
	}
	steps, err := json.Marshal(map[string]any{
		"days": [][]string{{*batch, *owner}}, "together": false, "weeks": [][]string{}, "months": [][]any{},
		"notes": []any{}, "change": nil,
	})
	if err != nil {
		return RepriceResult{}, err
	}
	owners, _ := json.Marshal([]string{*owner})
	provenance, _ := json.Marshal(map[string]any{"ip": nil, "agent": nil, "correlation": nil, "acting": nil})
	tx, err := n.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return RepriceResult{}, fmt.Errorf("activities: opening the day to re-price: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var row int64
	if err := tx.QueryRow(ctx, `
INSERT INTO daily_visit_costs_to_follow (created_at, updated_at, owners, asked_by, asked_by_role, steps,
  provenance, attempts, held_reason)
VALUES ($1, $1, $2, '', '', $3, $4, 0, '') RETURNING id`, n.clock(), owners, steps, provenance).Scan(&row); err != nil {
		return RepriceResult{}, fmt.Errorf("activities: keeping the day to re-price: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return RepriceResult{}, fmt.Errorf("activities: keeping the day to re-price: %w", err)
	}
	if err := n.Settle(ctx, []int64{row}, ""); err != nil {
		// Settle records the failure on the row, which the sweep settles.
		slog.WarnContext(ctx, "activities: the re-priced day was not settled; the sweep takes it",
			slog.String("activity", id), slog.Int64("row", row), slog.String("error", err.Error()))
		return RepriceResult{Outcome: Left, Day: *batch}, nil
	}
	return RepriceResult{Outcome: Repriced, Day: *batch}, nil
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
