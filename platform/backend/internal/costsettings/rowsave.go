package costsettings

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/audit"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/repricing"
)

// Refusal is a save refused in the existing application's words.
type Refusal struct{ Message string }

func (r *Refusal) Error() string { return r.Message }

func refuse(message string) error { return &Refusal{Message: message} }

// belowMinimum is the refusal of a rate under its approved minimum.
const belowMinimum = "The country operational rate is below the approved minimum viable cost. Revise the activity " +
	"scope, delivery method, or rate before publishing."

// rateChange is what the save publishes.
type rateChange struct {
	key, label, reason string
	cost               int64
	minimum            *int64
	// A cost added for one activity names it and its unit; it may be new to
	// the card.
	itemID *string
	unit   string
}

// Save saves the rate key from the drawer's values and answers the view's
// message. A refusal is a *Refusal; ErrHandOn is a save Go does not make.
func (r *Rows) Save(ctx context.Context, p auth.Principal, key string, values map[string]string) (string, error) {
	if p.ActiveRole != countryDirector || p.Acting != nil || p.InActingAppointment {
		return "", ErrHandOn
	}
	var s *setting
	if err := r.readOnly(ctx, func(tx pgx.Tx) error {
		card, err := activeCard(ctx, tx, false)
		if err != nil || card == nil {
			return errors.Join(err, ErrHandOn)
		}
		if s, err = shown(ctx, tx, card.id, key, false); err != nil || s == nil {
			return errors.Join(err, ErrHandOn)
		}
		return nil
	}); err != nil {
		return "", err
	}
	// cost_setting_row_view: the cost a whole number, commas allowed.
	cost, ok := pyInt(strings.ReplaceAll(strings.TrimSpace(values["unit_cost"]), ",", ""))
	if !ok {
		return "", refuse(notWholeCost)
	}
	// upsert_cost_setting's own checks, in its order.
	if cost < 0 {
		return "", refuse("unitCost cannot be negative.")
	}
	reason := strings.TrimSpace(values["reason"])
	if reason == "" {
		return "", refuse("An adjustment reason is required for every rate change.")
	}
	ch := rateChange{key: s.key, label: s.label, reason: reason, cost: cost, minimum: s.minimum}
	if posted, ok := values["approved_minimum"]; ok {
		ch.minimum = nil
		if posted != "" {
			m, ok := pyInt(strings.ReplaceAll(posted, ",", ""))
			if !ok {
				return "", refuse("Minimum viable cost must be a whole " + homecountry.Currency + " value.")
			}
			ch.minimum = &m
		}
	}
	if ch.minimum != nil && *ch.minimum < 0 {
		return "", refuse("Minimum viable cost cannot be negative.")
	}
	if ch.minimum != nil && ch.cost < *ch.minimum {
		return "", refuse(belowMinimum)
	}
	if err := r.publish(ctx, p, ch); err != nil {
		return "", err
	}
	return s.label + " saved. " + repricing.Summary(r.repriceAfter(ctx)), nil
}

// repriceAfter is reprice_after_catalogue_change: the plans made with the old
// rate re-priced for as long as the request can spare. Never the reason the
// save fails.
func (r *Rows) repriceAfter(ctx context.Context) repricing.Result {
	empty := repricing.Result{}
	if r.repricer == nil {
		return empty
	}
	deadline := r.now().Add(repricing.InlineSeconds)
	ids, err := repricing.StalePlanIDs(ctx, r.pool, 0)
	if err == nil {
		var res repricing.Result
		if res, err = repricing.RepriceStale(ctx, r.pool, r.repricer, r.logger, ids, deadline); err == nil {
			return res
		}
	}
	if r.logger != nil {
		r.logger.ErrorContext(ctx, "costsettings: re-pricing after a catalogue change failed", slog.String("error", err.Error()))
	}
	return empty
}

// publish is upsert_cost_setting's transaction for a rate the card already
// carries: the card locked and superseded by its next version, every rate
// carried onto it, the edited rate moved onto it changed and a copy of it
// as it was left on the old card, its history and the audit row.
func (r *Rows) publish(ctx context.Context, p auth.Principal, ch rateChange) error {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return fmt.Errorf("costsettings: opening the publish: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	card, err := activeCard(ctx, tx, true)
	if err != nil {
		return err
	}
	if card == nil {
		return refuse("No active CD Cost Catalogue exists for this fiscal year. Publish the catalogue before setting rates.")
	}
	existing, err := shown(ctx, tx, card.id, ch.key, true)
	if err != nil {
		return err
	}
	if existing == nil && ch.itemID == nil {
		// Moved off the card since it was read: the existing application's.
		return ErrHandOn
	}
	now := r.now()
	var next int
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(version), 0) + 1 FROM cost_catalogue WHERE country = $1 AND fy = $2 AND kind = $3`,
		card.country, card.fy, card.kind).Scan(&next); err != nil {
		return fmt.Errorf("costsettings: the next version: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE cost_catalogue SET is_active = false, status = 'superseded', superseded_at = $2, updated_at = $2
WHERE id = $1`, card.id, now); err != nil {
		return fmt.Errorf("costsettings: superseding the card: %w", err)
	}
	newCard := cuid.New()
	if _, err := tx.Exec(ctx, `
INSERT INTO cost_catalogue (created_at, updated_at, id, country, fy, kind, version, is_active, status, label, effective_from,
  effective_to, currency, created_by, approved_by, published_by, published_at, activated_at, notes,
  material_difference_threshold_bps, required_school_visits_per_day, is_provisional)
SELECT $2, $2, $3, country, fy, kind, $4, true, $5, label, effective_from, effective_to, currency, $6, $6, $6, $2, $2, $7,
  material_difference_threshold_bps, required_school_visits_per_day, false
FROM cost_catalogue WHERE id = $1`, card.id, now, newCard, next, rules.PublishedStatus, p.UserID, ch.reason); err != nil {
		return fmt.Errorf("costsettings: publishing the new card: %w", err)
	}
	// Every other rate carried onto the new card as it stands.
	var carried []string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(array_agg(id ORDER BY id), '{}') FROM cost_setting WHERE catalogue_id = $1 AND key <> $2`,
		card.id, ch.key).Scan(&carried); err != nil {
		return fmt.Errorf("costsettings: reading the rates to carry: %w", err)
	}
	fresh := make([]string, len(carried))
	for i := range carried {
		fresh[i] = cuid.New()
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO cost_setting (created_at, updated_at, id, catalogue_id, key, label, unit_cost, fy, version, unit, approved_minimum,
  geographic_scope, costing_profile_scope, catalogue_item_id, created_by)
SELECT $1, $1, m.fresh, $2, s.key, s.label, s.unit_cost, $3, s.version, s.unit, s.approved_minimum,
  s.geographic_scope, s.costing_profile_scope, s.catalogue_item_id, $4
FROM unnest($5::text[], $6::text[]) AS m(old, fresh) JOIN cost_setting s ON s.id = m.old`,
		now, newCard, card.fy, p.UserID, carried, fresh); err != nil {
		return fmt.Errorf("costsettings: carrying the rates onto the new card: %w", err)
	}
	var oldCost, oldMinimum *int64
	version := 1
	if existing != nil {
		if err := moveRate(ctx, tx, existing, ch, card, newCard, p.UserID, now); err != nil {
			return err
		}
		oldCost, oldMinimum, version = &existing.unitCost, existing.minimum, existing.version+1
	} else if _, err := tx.Exec(ctx, `
INSERT INTO cost_setting (created_at, updated_at, id, catalogue_id, key, label, unit_cost, fy, version, unit, approved_minimum,
  catalogue_item_id, created_by)
VALUES ($1, $1, $2, $3, $4, $5, $6, $7, 1, $8, $9, $10, $11)`, now, cuid.New(), newCard, ch.key, ch.label, ch.cost, card.fy,
		ch.unit, ch.minimum, ch.itemID, p.UserID); err != nil {
		return fmt.Errorf("costsettings: adding the cost to the new card: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO cost_setting_history (created_at, updated_at, id, key, label, old_unit_cost, new_unit_cost, old_approved_minimum,
  new_approved_minimum, version, fy, changed_by_user_id, reason, changed_at)
VALUES ($1, $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $1)`, now, cuid.New(), ch.key, ch.label, oldCost,
		ch.cost, oldMinimum, ch.minimum, version, card.fy, p.UserID, ch.reason); err != nil {
		return fmt.Errorf("costsettings: recording the rate's history: %w", err)
	}
	role := p.ActiveRole
	if _, err := audit.Append(ctx, tx, audit.Entry{Action: "rate_card.operational.version.published",
		SubjectKind: audit.Text("CostCatalogue"), SubjectID: audit.Text(newCard), ActorID: audit.Text(p.UserID),
		ActorRole: &role, Success: true, Payload: map[string]any{
			"supersedes": card.id, "version": next, "changedKey": ch.key, "oldUnitCost": intOrNil(oldCost),
			"newUnitCost": ch.cost, "oldApprovedMinimum": intOrNil(oldMinimum), "newApprovedMinimum": intOrNil(ch.minimum),
		}}, now); err != nil {
		return fmt.Errorf("costsettings: the publish's audit row: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("costsettings: committing the publish: %w", err)
	}
	return nil
}

func intOrNil(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

// moveRate moves the edited rate onto the new card, changed, keeping its
// identity, and leaves a copy of it as it was on the old card once it has
// left it.
func moveRate(ctx context.Context, tx pgx.Tx, existing *setting, ch rateChange, card *catalogue, newCard, by string,
	now time.Time) error {
	var old struct {
		fy, geographic, profile, item, by *string
	}
	if err := tx.QueryRow(ctx, `SELECT fy, geographic_scope, costing_profile_scope, catalogue_item_id, created_by
FROM cost_setting WHERE id = $1`, existing.id).Scan(&old.fy, &old.geographic, &old.profile, &old.item, &old.by); err != nil {
		return fmt.Errorf("costsettings: reading the rate as it was: %w", err)
	}
	if _, err := tx.Exec(ctx, `
UPDATE cost_setting SET catalogue_id = $2, label = $3, unit_cost = $4, approved_minimum = $5, fy = $6, version = version + 1,
  created_by = $7, updated_at = $8
WHERE id = $1`, existing.id, newCard, ch.label, ch.cost, ch.minimum, card.fy, by, now); err != nil {
		return fmt.Errorf("costsettings: moving the rate: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO cost_setting (created_at, updated_at, id, catalogue_id, key, label, unit_cost, fy, version, unit, approved_minimum,
  geographic_scope, costing_profile_scope, catalogue_item_id, created_by)
VALUES ($1, $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`, now, cuid.New(), card.id, ch.key, existing.label,
		existing.unitCost, old.fy, existing.version, existing.unit, existing.minimum, old.geographic, old.profile, old.item,
		old.by); err != nil {
		return fmt.Errorf("costsettings: keeping the old rate on the old card: %w", err)
	}
	return nil
}
