package costsettings

// Editing one rate of the Cost Catalogue (finance_views.cost_setting_row_view
// over budget_services.upsert_cost_setting), with the existing application
// absent: the Country Director's drawer for a rate the register shows, and
// its save, which publishes a new version of the catalogue (the old card
// superseded, every rate carried onto the new one, the edited rate moved
// with its version bumped and a copy left on the old card, the change in the
// rate's history and the audit), then re-prices the plans made with the old
// rate for as long as the request can spare (apps.budget.repricing). A
// published regional reference card, a history longer than a page and
// another role are the existing application's.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/costing"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/repricing"
)

// RowPathPrefix is the row's path before its key.
const RowPathPrefix = "/cost-settings/row/"

const (
	countryDirector = "CountryDirector"
	notWholeCost    = "Enter a valid whole-number cost."
)

// ErrHandOn is a drawer or a save Go does not make.
var ErrHandOn = errors.New("costsettings: handed on")

// Rows draws and saves one rate.
type Rows struct {
	pool     *pgxpool.Pool
	repricer repricing.Repricer
	logger   *slog.Logger
	now      func() time.Time
}

// NewRows is the rate drawer over pool; repricer re-prices the plans a
// saved rate leaves behind.
func NewRows(pool *pgxpool.Pool, repricer repricing.Repricer, logger *slog.Logger, now func() time.Time) *Rows {
	if now == nil {
		now = time.Now
	}
	return &Rows{pool: pool, repricer: repricer, logger: logger, now: now}
}

// setting is the rate as the drawer reads it.
type setting struct {
	id, key, label, unit string
	unitCost             int64
	minimum              *int64
	version              int
	itemID, itemName     *string
}

// shown reads the rate the active card shows under key (visible_rates), or
// nil.
func shown(ctx context.Context, db pgx.Tx, card, key string, lock bool) (*setting, error) {
	q := `SELECT s.id, s.key, s.label, s.unit, s.unit_cost, s.approved_minimum, s.version, s.catalogue_item_id, i.display_name
FROM cost_setting s LEFT JOIN activity_catalogue_item i ON i.id = s.catalogue_item_id
WHERE s.catalogue_id = $1 AND s.key = $2 AND (s.key = ANY($3) OR s.catalogue_item_id IS NOT NULL)`
	if lock {
		q += ` FOR UPDATE OF s`
	}
	var s setting
	err := db.QueryRow(ctx, q, card, key, costing.CanonicalRateKeys()).Scan(&s.id, &s.key, &s.label, &s.unit, &s.unitCost,
		&s.minimum, &s.version, &s.itemID, &s.itemName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("costsettings: reading the rate: %w", err)
	}
	return &s, nil
}

// activeCard is active_catalogue(): the newest published, active
// operational card of the country, and whether it is provisional.
func activeCard(ctx context.Context, tx pgx.Tx, lock bool) (*catalogue, error) {
	q := `SELECT id, kind, country, fy, version, is_provisional FROM cost_catalogue
WHERE country = $1 AND kind = $2 AND status = $3 AND is_active ORDER BY fy DESC, version DESC LIMIT 1`
	if lock {
		q += ` FOR UPDATE`
	}
	var c catalogue
	err := tx.QueryRow(ctx, q, auth.SettingsName(ctx, rules.Country), rules.OperationalKind, rules.PublishedStatus).
		Scan(&c.id, &c.kind, &c.country, &c.fy, &c.version, &c.provisional)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("costsettings: reading the published card: %w", err)
	}
	return &c, nil
}

// referenceRate is the key's rate on the published regional reference card,
// which the drawer shows beside the country's; nil where there is none.
func referenceRate(ctx context.Context, tx pgx.Tx, key string) (*int64, error) {
	var rate *int64
	err := tx.QueryRow(ctx, `SELECT s.unit_cost FROM cost_setting s WHERE s.key = $3 AND s.catalogue_id = (
  SELECT id FROM cost_catalogue WHERE country = $1 AND kind = 'reference' AND status = $2 AND is_active
  ORDER BY fy DESC, version DESC LIMIT 1) ORDER BY s.id LIMIT 1`, auth.SettingsName(ctx, rules.Country), rules.PublishedStatus, key).Scan(&rate)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("costsettings: reading the reference card: %w", err)
	}
	return rate, nil
}

// readOnly runs read in a read-only transaction.
func (r *Rows) readOnly(ctx context.Context, read func(tx pgx.Tx) error) error {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return fmt.Errorf("costsettings: opening the read: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	return read(tx)
}

// Drawer is the edit drawer for the rate key (mode=edit). ErrHandOn is a
// drawer Go does not draw.
func (r *Rows) Drawer(ctx context.Context, p auth.Principal, key string, query url.Values) (*screensv1.PageDrawer, error) {
	if p.ActiveRole != countryDirector || p.ActsForLeader() || query.Get("mode") != "edit" {
		return nil, ErrHandOn
	}
	for name := range query {
		if name != "mode" {
			return nil, ErrHandOn
		}
	}
	var d *screensv1.PageDrawer
	err := r.readOnly(ctx, func(tx pgx.Tx) error {
		card, err := activeCard(ctx, tx, false)
		if err != nil || card == nil {
			return errors.Join(err, ErrHandOn)
		}
		s, err := shown(ctx, tx, card.id, key, false)
		if err != nil || s == nil {
			return errors.Join(err, ErrHandOn)
		}
		reference, err := referenceRate(ctx, tx, key)
		if err != nil {
			return err
		}
		history, err := readHistory(ctx, tx, key)
		if err != nil {
			return err
		}
		d = rowDrawer(s, reference, history)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return d, nil
}

// change is one row of cost_setting_history with who made it.
type change struct {
	at                     time.Time
	oldCost                *int64
	newCost                int64
	oldMinimum, newMinimum *int64
	version                int
	by, reason             *string
}

// readHistory is cost_setting_history(key), newest first, with each
// changer's name.
func readHistory(ctx context.Context, tx pgx.Tx, key string) ([]change, error) {
	rows, err := tx.Query(ctx, `SELECT h.changed_at, h.old_unit_cost, h.new_unit_cost, h.old_approved_minimum,
  h.new_approved_minimum, h.version, u.name, h.reason
FROM cost_setting_history h LEFT JOIN "user" u ON u.id = h.changed_by_user_id
WHERE h.key = $1 ORDER BY h.changed_at DESC`, key)
	if err != nil {
		return nil, fmt.Errorf("costsettings: reading the rate's history: %w", err)
	}
	defer rows.Close()
	var out []change
	for rows.Next() {
		var c change
		if err := rows.Scan(&c.at, &c.oldCost, &c.newCost, &c.oldMinimum, &c.newMinimum, &c.version, &c.by, &c.reason); err != nil {
			return nil, fmt.Errorf("costsettings: reading the rate's history: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// rowDrawer is edit_drawer.html as the feed reads it.
func rowDrawer(s *setting, reference *int64, history []change) *screensv1.PageDrawer {
	subtitle := s.unit
	if s.itemID != nil {
		subtitle += " · linked to " + deref(s.itemName)
	}
	subtitle += " · version " + strconv.Itoa(s.version)
	minimum := ""
	if s.minimum != nil {
		minimum = strconv.FormatInt(*s.minimum, 10)
	}
	field := func(f *screensv1.DrawerField) *screensv1.DrawerItem {
		return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Field{Field: f}}
	}
	zero, one, most := float64(0), float64(1), int32(512)
	items := []*screensv1.DrawerItem{
		field(&screensv1.DrawerField{Name: "unit_cost", Label: "Country operational cost (" + homecountry.Currency + ")", Kind: "text",
			Value: strconv.FormatInt(s.unitCost, 10), Required: true}),
		field(&screensv1.DrawerField{Name: "approved_minimum", Label: "Minimum viable cost (" + homecountry.Currency + ") (optional)", Kind: "number",
			Value: minimum, Placeholder: "Not set", Min: &zero, Step: &one}),
		field(&screensv1.DrawerField{Name: "reason", Label: "Why is this rate changing?", Kind: "text", Required: true,
			Help:        "Saving publishes a new catalogue version; every budget priced from this rate uses the new figure.",
			Placeholder: "Kept on the rate's record", MaxLength: &most}),
	}
	if reference != nil {
		items = slices.Insert(items, 2, &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Text{
			Text: "Regional reference for this rate: " + homecountry.Currency + " " + currency(reference)}})
	}
	if len(history) == 0 {
		items = append(items, &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Text{
			Text: "No recorded change yet — this rate is at its original value."}})
	} else {
		items = append(items, &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Block{Block: &screensv1.PageBlock{
			Kind: &screensv1.PageBlock_Table{Table: historyTable(history)}}}})
	}
	// The feed reads text as the page shows it: whitespace collapsed.
	return &screensv1.PageDrawer{Title: collapse("Edit " + s.label), Subtitle: collapse(subtitle), HasRequired: true, Items: items,
		SubmitLabel: "Save rate", CancelLabel: "Cancel", CanSubmit: true}
}

// historyTable is the drawer's change history.
func historyTable(history []change) *screensv1.PageTable {
	columns := []*screensv1.PageColumn{{Label: "When"}, {Label: "Change"}, {Label: "By"}, {Label: "Reason"}}
	rows := make([]*screensv1.PageRow, 0, len(history))
	for _, c := range history {
		amount := currency(&c.newCost) + " v" + strconv.Itoa(c.version)
		if c.oldCost != nil {
			amount = currency(c.oldCost) + " → " + amount
		}
		amount += " Minimum: " + minimumWords(c.oldMinimum) + " → " + minimumWords(c.newMinimum)
		rows = append(rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{
			{Text: c.at.UTC().Format(time.DateOnly)}, {Text: amount}, {Text: collapse(orDash(c.by))}, {Text: collapse(orDash(c.reason))},
		}})
	}
	return &screensv1.PageTable{Columns: columns, Rows: rows}
}

func minimumWords(v *int64) string {
	if v == nil {
		return "Not set"
	}
	return currency(v)
}

func orDash(v *string) string {
	if v == nil || *v == "" {
		return "—"
	}
	return *v
}

func deref(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

// pyInt is int(text) for a whole number: optional surrounding space, a sign,
// and digits that underscores may separate.
func pyInt(text string) (int64, bool) {
	t := strings.TrimFunc(text, unicode.IsSpace)
	sign := ""
	if strings.HasPrefix(t, "+") || strings.HasPrefix(t, "-") {
		sign, t = t[:1], t[1:]
	}
	if t == "" || strings.HasPrefix(t, "_") || strings.HasSuffix(t, "_") || strings.Contains(t, "__") {
		return 0, false
	}
	for _, r := range t {
		if r != '_' && (r < '0' || r > '9') {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(sign+strings.ReplaceAll(t, "_", ""), 10, 64)
	return v, err == nil
}
