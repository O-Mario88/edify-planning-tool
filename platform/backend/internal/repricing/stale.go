// Package repricing brings plans already made up to the Cost Catalogue as it
// now stands (apps.budget.repricing): a rate the Country Director saves
// publishes a new version of the catalogue, and the open plans priced
// against an earlier one are re-priced through the single cost writer.
package repricing

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/costing"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pricing"
)

// OpenStatuses is OPEN_STATUSES: work still a plan, staff's own and a
// Partner's before it is delivered.
var OpenStatuses = []string{"planned", "scheduled", "rescheduled", "assigned_to_partner", "partner_scheduled"}

// unpaidPaymentStatuses is UNPAID_PAYMENT_STATUSES.
var unpaidPaymentStatuses = []string{"", "none"}

const operationalKind = "operational"

// baseKey is _base_key: a line of a trip that crosses a month is stored
// "<key>#mYYYYMM".
func baseKey(key string) string {
	base, _, _ := strings.Cut(key, "#")
	return base
}

// rates is _rates: every rate of a catalogue by key.
func rates(ctx context.Context, db pricing.Querier, catalogueID string) (map[string]int64, error) {
	rows, err := db.Query(ctx, `SELECT key, unit_cost FROM cost_setting WHERE catalogue_id = $1`+costing.PricedOnly(), catalogueID)
	if err != nil {
		return nil, fmt.Errorf("repricing: reading the catalogue's rates: %w", err)
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var key string
		var cost int64
		if err := rows.Scan(&key, &cost); err != nil {
			return nil, fmt.Errorf("repricing: reading the catalogue's rates: %w", err)
		}
		out[key] = cost
	}
	return out, rows.Err()
}

// line is one distinct priced line of an open plan.
type line struct {
	activity, key, catalogue string
	day                      *time.Time
}

// StalePlanIDs is stale_plan_ids: the open, unpaid plans whose saved cost no
// longer agrees with the active Cost Catalogue, soonest first (at most limit
// of them; every one for limit 0).
func StalePlanIDs(ctx context.Context, db pricing.Querier, limit int) ([]string, error) {
	active, err := pricing.ReadCard(ctx, db, operationalKind, nil)
	if err != nil || active == nil {
		return nil, err
	}
	lines, err := openLines(ctx, db)
	if err != nil {
		return nil, err
	}
	cards := map[string]string{}
	cardFor := func(day *time.Time) (string, error) {
		if day == nil {
			return active.ID, nil
		}
		k := day.Format(time.DateOnly)
		if id, ok := cards[k]; ok {
			return id, nil
		}
		card, err := pricing.ReadCard(ctx, db, operationalKind, day)
		if err != nil {
			return "", err
		}
		id := ""
		if card != nil {
			id = card.ID
		}
		cards[k] = id
		return id, nil
	}
	before := map[string]map[string]int64{}
	rateOf := func(catalogue string) (map[string]int64, error) {
		if r, ok := before[catalogue]; ok {
			return r, nil
		}
		r, err := rates(ctx, db, catalogue)
		if err != nil {
			return nil, err
		}
		before[catalogue] = r
		return r, nil
	}
	stale, behind := map[string]bool{}, map[string]bool{}
	for _, l := range lines {
		card, err := cardFor(l.day)
		if err != nil {
			return nil, err
		}
		// One priced against the card for its own day is settled, whatever
		// it holds.
		if card == "" || l.catalogue == card {
			continue
		}
		behind[l.activity] = true
		if stale[l.activity] {
			continue
		}
		then, err := rateOf(l.catalogue)
		if err != nil {
			return nil, err
		}
		now, err := rateOf(card)
		if err != nil {
			return nil, err
		}
		key := baseKey(l.key)
		was, priced := then[key]
		is, kept := now[key]
		if !kept || (priced && was != is) {
			stale[l.activity] = true
		}
	}
	if err := addUnlinedPlans(ctx, db, active.ID, behind, stale); err != nil {
		return nil, err
	}
	return ordered(ctx, db, stale, limit)
}

// openLines is the distinct priced lines of the open, unpaid plans.
func openLines(ctx context.Context, db pricing.Querier) ([]line, error) {
	rows, err := db.Query(ctx, `
SELECT DISTINCT l.activity_id, l.cost_setting_key, l.catalogue_id, a.planned_date
FROM activity_schedule_cost_line l JOIN activity a ON a.id = l.activity_id
WHERE a.deleted_at IS NULL AND a.status = ANY($1) AND a.payment_status = ANY($2) AND l.catalogue_id IS NOT NULL`,
		OpenStatuses, unpaidPaymentStatuses)
	if err != nil {
		return nil, fmt.Errorf("repricing: reading the open plans' lines: %w", err)
	}
	defer rows.Close()
	var out []line
	for rows.Next() {
		var l line
		if err := rows.Scan(&l.activity, &l.key, &l.catalogue, &l.day); err != nil {
			return nil, fmt.Errorf("repricing: reading the open plans' lines: %w", err)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// addUnlinedPlans marks stale a plan priced on an earlier card of an
// activity the Country Director has since added a cost for, which has no
// line for it.
func addUnlinedPlans(ctx context.Context, db pricing.Querier, active string, behind, stale map[string]bool) error {
	waiting := func() []string {
		out := []string{}
		for id := range behind {
			if !stale[id] {
				out = append(out, id)
			}
		}
		return out
	}
	if len(waiting()) == 0 {
		return nil
	}
	rows, err := db.Query(ctx, `SELECT key, catalogue_item_id FROM cost_setting WHERE catalogue_id = $1 AND catalogue_item_id IS NOT NULL`,
		active)
	if err != nil {
		return fmt.Errorf("repricing: reading the linked costs: %w", err)
	}
	type linked struct{ key, item string }
	var costs []linked
	for rows.Next() {
		var c linked
		if err := rows.Scan(&c.key, &c.item); err != nil {
			rows.Close()
			return fmt.Errorf("repricing: reading the linked costs: %w", err)
		}
		costs = append(costs, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range costs {
		var missing []string
		if err := db.QueryRow(ctx, `
SELECT COALESCE(array_agg(a.id), '{}') FROM activity a
WHERE a.id = ANY($1) AND a.catalogue_item_id = $2 AND a.deleted_at IS NULL AND a.status = ANY($3) AND a.payment_status = ANY($4)
  AND NOT EXISTS (SELECT 1 FROM activity_schedule_cost_line l WHERE l.activity_id = a.id AND l.cost_setting_key = $5)`,
			waiting(), c.item, OpenStatuses, unpaidPaymentStatuses, c.key).Scan(&missing); err != nil {
			return fmt.Errorf("repricing: the plans without a linked cost: %w", err)
		}
		for _, id := range missing {
			stale[id] = true
		}
	}
	return nil
}

// ordered is the stale plans by their day, then id.
func ordered(ctx context.Context, db pricing.Querier, stale map[string]bool, limit int) ([]string, error) {
	if len(stale) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(stale))
	for id := range stale {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var out []string
	if err := db.QueryRow(ctx, `SELECT COALESCE(array_agg(id ORDER BY planned_date, id), '{}') FROM activity WHERE id = ANY($1)`, ids).
		Scan(&out); err != nil {
		return nil, fmt.Errorf("repricing: ordering the stale plans: %w", err)
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
