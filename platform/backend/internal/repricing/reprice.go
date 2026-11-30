package repricing

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pricing"
)

// InlineSeconds is INLINE_SECONDS: how long a rate change spends re-pricing
// inside the Country Director's own request before the sweep takes the rest.
const InlineSeconds = 12 * time.Second

// Repricer re-prices one plan (activities.NativePricing).
type Repricer interface {
	Reprice(ctx context.Context, id string) (activities.RepriceResult, error)
}

// Result is reprice_stale_plans' answer: the plans re-priced, kept at the
// cost already approved, and left for a later run.
type Result struct {
	Repriced, Kept, Left []string
}

// RepriceStale is reprice_stale_plans over ids, in their order: each plan
// through the single cost writer, a day's visits settled once, none started
// after deadline (zero for none). A plan the writer refuses, or that fails,
// is kept; one Go does not re-price yet is left.
func RepriceStale(ctx context.Context, db pricing.Querier, r Repricer, logger *slog.Logger, ids []string,
	deadline time.Time) (Result, error) {
	res := Result{Repriced: []string{}, Kept: []string{}, Left: []string{}}
	settled := map[string]bool{}
	for i, id := range ids {
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			res.Left = append(res.Left, ids[i:]...)
			break
		}
		var day *string
		if err := db.QueryRow(ctx, `SELECT daily_visit_batch_id FROM activity WHERE id = $1`, id).Scan(&day); err != nil {
			// Gone since it was found stale.
			continue
		}
		if day != nil && settled[*day] {
			res.Repriced = append(res.Repriced, id)
			continue
		}
		done, err := r.Reprice(ctx, id)
		if err != nil {
			if logger != nil {
				logger.ErrorContext(ctx, "repricing: re-pricing a plan failed", slog.String("activity", id),
					slog.String("error", err.Error()))
			}
			res.Kept = append(res.Kept, id)
			continue
		}
		switch done.Outcome {
		case activities.Repriced:
			if done.Day != "" {
				settled[done.Day] = true
			}
			res.Repriced = append(res.Repriced, id)
		case activities.Kept:
			res.Kept = append(res.Kept, id)
		default:
			res.Left = append(res.Left, id)
		}
	}
	return res, nil
}

// Summary is summary: one sentence for the person who changed the catalogue.
func Summary(r Result) string {
	done, kept, left := len(r.Repriced), len(r.Kept), len(r.Left)
	if done == 0 && kept == 0 && left == 0 {
		return "No planned activity was priced with it."
	}
	parts := []string{}
	if done > 0 {
		noun := "activities"
		if done == 1 {
			noun = "activity"
		}
		parts = append(parts, fmt.Sprintf("%d planned %s re-priced at the new cost", done, noun))
	}
	if left > 0 {
		parts = append(parts, fmt.Sprintf("%d more will be re-priced in the next few minutes", left))
	}
	if kept > 0 {
		parts = append(parts, fmt.Sprintf("%d kept at the cost already approved (their week has been submitted or money has moved)", kept))
	}
	return capitalize(strings.Join(parts, "; ")) + "."
}

// capitalize is str.capitalize: the first letter upper, the rest lower.
func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + strings.ToLower(s[1:])
}
