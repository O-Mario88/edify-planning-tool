package costsettings

// Adding a cost for one activity (finance_views.add_linked_cost_view over
// budget_services.add_linked_cost), with the existing application absent:
// the Country Director's drawer, and its save, which publishes the cost on
// a new version of the catalogue keyed to the activity and its name (or
// changes the cost already there under that key), then re-prices the plans
// it leaves behind.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/repricing"
)

// AddPath is the add drawer's path.
const AddPath = "/cost-settings/add"

const (
	noActivity = "Choose the activity this cost belongs to."
	linkedUnit = "per activity"
	slugLimit  = 48
)

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)

// linkedKey is linked_rate_key: the item's code and the cost's name, so two
// costs on one activity never collide.
func linkedKey(stableCode, label string) (string, error) {
	slug := strings.Trim(notSlug.ReplaceAllString(strings.ToLower(strings.TrimSpace(label)), "_"), "_")
	if len(slug) > slugLimit {
		slug = slug[:slugLimit]
	}
	if slug == "" {
		return "", refuse("Give the cost a name.")
	}
	return "activity:" + strings.ToLower(stableCode) + ":" + slug, nil
}

// AddDrawer is add_drawer.html as the feed reads it: the activities in
// force today, by name. ErrHandOn is a drawer Go does not draw.
func (r *Rows) AddDrawer(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.PageDrawer, error) {
	if p.ActiveRole != countryDirector || p.Acting != nil || p.InActingAppointment {
		return nil, ErrHandOn
	}
	for name := range query {
		if name != "fy" {
			return nil, ErrHandOn
		}
	}
	local := r.now().In(zone)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	options := []*screensv1.DrawerOption{{Label: "Choose an activity"}}
	if err := r.readOnly(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, display_name FROM activity_catalogue_item
WHERE status = $1 AND (effective_from IS NULL OR effective_from <= $2) AND (effective_to IS NULL OR effective_to >= $2)
ORDER BY display_name, stable_code`, rules.ActiveItemStatus, today)
		if err != nil {
			return fmt.Errorf("costsettings: reading the activities: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var id, name string
			if err := rows.Scan(&id, &name); err != nil {
				return fmt.Errorf("costsettings: reading the activities: %w", err)
			}
			options = append(options, &screensv1.DrawerOption{Value: id, Label: collapse(name)})
		}
		return rows.Err()
	}); err != nil {
		return nil, err
	}
	field := func(f *screensv1.DrawerField) *screensv1.DrawerItem {
		return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Field{Field: f}}
	}
	zero, one, name, why := float64(0), float64(1), int32(120), int32(512)
	return &screensv1.PageDrawer{Title: "Add new cost", HasRequired: true, SubmitLabel: "Add cost", CancelLabel: "Cancel",
		CanSubmit: true, Items: []*screensv1.DrawerItem{
			field(&screensv1.DrawerField{Name: "catalogue_item", Label: "Activity this cost belongs to", Kind: "select",
				Required: true, Help: "Every schedule of this activity carries the cost as a line.", Options: options}),
			field(&screensv1.DrawerField{Name: "label", Label: "Cost name", Kind: "text", Required: true,
				Placeholder: "e.g. Diagnostic kit", MaxLength: &name}),
			field(&screensv1.DrawerField{Name: "unit_cost", Label: "Country operational (" + homecountry.Currency + ")", Kind: "number", Required: true,
				Min: &zero, Step: &one}),
			field(&screensv1.DrawerField{Name: "approved_minimum", Label: "Minimum viable (" + homecountry.Currency + ") (optional)", Kind: "number",
				Placeholder: "Not set", Min: &zero, Step: &one}),
			field(&screensv1.DrawerField{Name: "reason", Label: "Why this cost is being added", Kind: "text", Required: true,
				Placeholder: "Kept on the cost's record", MaxLength: &why}),
		}}, nil
}

// AddSave adds the cost and answers the view's message. A refusal is a
// *Refusal; ErrHandOn is a save Go does not make.
func (r *Rows) AddSave(ctx context.Context, p auth.Principal, values map[string]string) (string, error) {
	if p.ActiveRole != countryDirector || p.Acting != nil || p.InActingAppointment {
		return "", ErrHandOn
	}
	itemID := strings.TrimSpace(values["catalogue_item"])
	if itemID == "" {
		return "", refuse(noActivity)
	}
	var code string
	if err := r.readOnly(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT stable_code FROM activity_catalogue_item WHERE id = $1`, itemID).Scan(&code)
		if errors.Is(err, pgx.ErrNoRows) {
			return refuse(noActivity)
		}
		return err
	}); err != nil {
		return "", err
	}
	label := strings.TrimSpace(values["label"])
	key, err := linkedKey(code, label)
	if err != nil {
		return "", err
	}
	// upsert_cost_setting's checks, in its order.
	posted, ok := values["unit_cost"]
	if !ok {
		return "", refuse("unitCost is required.")
	}
	cost, ok := pyInt(strings.ReplaceAll(posted, ",", ""))
	if !ok {
		return "", refuse("unitCost must be a whole " + homecountry.Currency + " value.")
	}
	if cost < 0 {
		return "", refuse("unitCost cannot be negative.")
	}
	reason := strings.TrimSpace(values["reason"])
	if reason == "" {
		return "", refuse("An adjustment reason is required for every rate change.")
	}
	ch := rateChange{key: key, label: label, reason: reason, cost: cost, itemID: &itemID, unit: linkedUnit}
	if m := values["approved_minimum"]; m != "" {
		minimum, ok := pyInt(strings.ReplaceAll(m, ",", ""))
		if !ok {
			return "", refuse("Minimum viable cost must be a whole " + homecountry.Currency + " value.")
		}
		ch.minimum = &minimum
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
	return label + " added to the Cost Catalogue. " + repricing.Summary(r.repriceAfter(ctx)), nil
}
