package moneydesk

import (
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const ratesGate = "/cost-settings"

// canonical are the rates every card carries (apps.budget.reference.CANONICAL_RATES).
var canonical = []struct {
	key, label string
	cost       int64
	unit       string
}{
	{"onetest", "OneTest", 0, "per activity"},
	{"client_partner_visit", "Client Partner Visit", 40000, "per visit"},
	{"core_partner_visit", "Core Partner Visit", 40000, "per visit"},
	{"partner_meetings", "Partner Meetings", 40000, "per meeting"},
	{"tot_trainings", "TOT trainings", 0, "per training"},
	{"tot_trainings_meals", "TOT trainings - Meals", 5000, "per participant per day"},
	{"cluster_meetings_trainings_meals", "Cluster Meeting - Participant Meals", 5000, "per participant per day"},
	{"group_training_meals", "Group Training - Participant Meals", 5000, "per participant per day"},
	{"student_conference", "Student Conference", 0, "per event"},
	{"proprietor_conference", "Proprietor Conference", 0, "per event"},
	{"printing_training_materials", "Printing training materials", 0, "per page"},
	{"photocopying_training_materials", "Photocopying training materials", 0, "per page per copy"},
	{"group_training_venue_cost", "Venue Fee", 30000, "per day"},
	{"group_training_facilitation_fee", "Facilitation Fee", 50000, "per day"},
	{"primary_transport_per_day", "Transport Primary District", 50000, "per day"},
	{"secondary_transport_per_day", "Transport Secondary District", 80000, "per day"},
	{"lunch_per_day", "Lunch", 12000, "per day"},
	{"secondary_breakfast_per_day", "Breakfast", 8000, "per day away"},
	{"secondary_overnight_dinner_per_day", "Dinner", 12000, "per day away"},
	{"secondary_accommodation_per_night", "Accommodation - CCEO", 40000, "per night"},
	{"management_accommodation_per_night", "Accommodation - PL, CD, IA, Accountant and other staff", 40000, "per night"},
}

// aYear is a fiscal year in figures: str.isdigit, kept to four.
func aYear(v string) bool {
	_, err := strconv.ParseUint(v, 10, 32)
	return err == nil && len(v) == 4
}

func onlyDirector(c *desk.Call) error {
	if !c.Is(director) {
		return desk.Refuse("Only the Country Director prepares a fiscal year's rate card.")
	}
	return nil
}

func (s *Service) defaultRatesDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	if !homecountry.IsUganda() {
		return desk.Form("Add the Standard Costs", "FY"+c.Query.Get("fy"), "Add the List",
			desk.Line("Every standard cost is added with no price. Work can be costed once you have entered "+homecountry.Name+"'s own amounts, in "+homecountry.Currency+".")), nil
	}
	return desk.Form("Initialize Default Catalogue", "FY"+c.Query.Get("fy"), "Initialize",
		desk.Line("Every standard rate is added at its default cost. You can revise any of them afterwards.")), nil
}

// defaultRates is initialize_default_catalogue_view: a card for the year
// with every standard rate it still lacks.
func (s *Service) defaultRates(c *desk.Call) (desk.Answer, error) {
	if err := onlyDirector(c); err != nil {
		return desk.Answer{}, err
	}
	fy := strings.TrimSpace(c.Query.Get("fy"))
	if !aYear(fy) {
		fy = schooldirectory.OperationalFY(c.Now)
	}
	card, err := one[struct{ ID, Country, FY string }](c, `SELECT id, country, fy FROM cost_catalogue
 WHERE fy = $1 AND is_active AND kind = 'operational' ORDER BY fy DESC, version DESC LIMIT 1`, fy)
	if err != nil {
		return desk.Answer{}, err
	}
	id, country := "", homeCountry
	if card != nil {
		id, country = card.ID, card.Country
	} else {
		id = cuid.New()
		if _, err := c.Exec(`INSERT INTO cost_catalogue (created_at, updated_at, id, country, fy, kind, version, is_active, status, label,
  currency, required_school_visits_per_day, is_provisional) VALUES ($1, $1, $2, $3, $4, 'operational', 1, true, 'published', $5, '`+homecountry.Currency+`', $6, false)`,
			c.Now, id, homeCountry, fy, homecountry.Name+" FY"+fy+" Country Cost Catalogue", dailyVisits); err != nil {
			return desk.Answer{}, err
		}
	}
	if _, err := c.Exec(`INSERT INTO cost_catalogue (created_at, updated_at, id, country, fy, kind, version, is_active, status, label, notes,
  currency, required_school_visits_per_day, is_provisional)
SELECT $1, $1, $2, $3::varchar, $4::varchar, 'reference', 0, false, 'draft', 'Regional Standard Funding Rate Card — Configuration Required',
  'Reference rates have not been approved. Operational values were not copied into this card.', '`+homecountry.Currency+`', $5, false
 WHERE NOT EXISTS (SELECT 1 FROM cost_catalogue WHERE country = $3 AND fy = $4 AND kind = 'reference' AND version = 0)`,
		c.Now, cuid.New(), country, fy, dailyVisits); err != nil {
		return desk.Answer{}, err
	}
	batch := &pgx.Batch{}
	for _, r := range canonical {
		if !homecountry.IsUganda() {
			r.cost = 0 // the amounts are Uganda's
		}
		batch.Queue(`INSERT INTO cost_setting (created_at, updated_at, id, catalogue_id, key, label, unit_cost, approved_minimum, fy, version, unit)
SELECT $1, $1, $2, $3::varchar, $4::varchar, $5, $6::bigint, $6::bigint, $7, 1, $8 WHERE NOT EXISTS (SELECT 1 FROM cost_setting WHERE catalogue_id = $3 AND key = $4)`,
			c.Now, cuid.New(), id, r.key, r.label, r.cost, fy, r.unit)
	}
	if err := c.Tx().SendBatch(c, batch).Close(); err != nil {
		return desk.Answer{}, err
	}
	if !homecountry.IsUganda() {
		return desk.Answer{Message: "The FY" + fy + " list of costs is ready. Enter each amount in " + homecountry.Currency + "."}, nil
	}
	return desk.Answer{Message: "The FY" + fy + " cost catalogue is ready."}, nil
}

const dailyVisits = 5

func (s *Service) carryRatesDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	fy := c.Query.Get("fy")
	n, _ := strconv.Atoi(fy)
	before := strconv.Itoa(n - 1)
	return desk.Form("Carry Forward FY"+before+" Rates", "FY"+fy, "Carry Forward FY"+before+" Rates",
		desk.Line("FY"+fy+" work cannot be costed until FY"+fy+" has its own rate card. Start from the FY"+before+
			" published rates; the card is marked provisional until you revise or confirm them.")), nil
}

// card is a year's rate card, by position.
type card struct {
	ID, Kind, Label string
	Version         int
}

// carryRates is governance_service.carry_forward_rate_card.
func (s *Service) carryRates(c *desk.Call) (desk.Answer, error) {
	if err := onlyDirector(c); err != nil {
		return desk.Answer{}, err
	}
	fy := strings.TrimSpace(c.Query.Get("fy"))
	if !aYear(fy) {
		return desk.Answer{}, desk.Refuse("Choose the fiscal year to prepare.")
	}
	open, err := activities.PlanningOpen(c, c.Q, fy, c.Now)
	if err != nil {
		return desk.Answer{}, err
	}
	if !open {
		return desk.Answer{}, desk.Refuse("%s", "FY"+fy+" is not open for planning yet.")
	}
	year, _ := strconv.Atoi(fy)
	before := strconv.Itoa(year - 1)
	active := func(fy, kind string) (*card, error) {
		return one[card](c, `SELECT id, kind, COALESCE(label, ''), version FROM cost_catalogue WHERE country = $1 AND fy = $2 AND kind = $3
   AND status = 'published' AND is_active ORDER BY version DESC LIMIT 1`, homeCountry, fy, kind)
	}
	// One preparation of the year at a time.
	if _, err := c.Exec(`SELECT pg_advisory_xact_lock(hashtext($1))`, "cost_catalogue:"+fy); err != nil {
		return desk.Answer{}, err
	}
	if got, err := active(fy, "operational"); err != nil || got != nil {
		if err == nil {
			err = desk.Refuse("%s", "FY"+fy+" already has a published operational rate card.")
		}
		return desk.Answer{}, err
	}
	made := int64(0)
	for _, kind := range []string{"operational", "reference"} {
		source, err := active(before, kind)
		if err != nil {
			return desk.Answer{}, err
		}
		if source == nil {
			if kind == "operational" {
				return desk.Answer{}, desk.Refuse("%s", "FY"+before+" has no published operational rate card to carry forward.")
			}
			continue
		}
		n, err := carry(c, *source, fy, before)
		if err != nil {
			return desk.Answer{}, err
		}
		if kind == "operational" {
			made = n
		}
	}
	return desk.Answer{Message: "FY" + fy + " rate card prepared from FY" + before + " (" + strconv.FormatInt(made, 10) +
		" rates). It is marked provisional until you revise or confirm the rates."}, nil
}

// carry copies one card into the year, provisional, and says how many rates
// it took.
func carry(c *desk.Call, source card, fy, before string) (int64, error) {
	var taken bool
	var version int
	if _, err := c.One(`SELECT COALESCE(bool_or(is_active), false), COALESCE(max(version), 0) + 1 FROM cost_catalogue
 WHERE country = $1 AND fy = $2 AND kind = $3`, []any{homeCountry, fy, source.Kind}, &taken, &version); err != nil || taken {
		return 0, err
	}
	label := strings.ReplaceAll(source.Label, "FY"+before, "FY"+fy)
	if label == "" {
		label = homecountry.Name + " FY" + fy + " Country Cost Catalogue"
	}
	year, _ := strconv.Atoi(fy)
	id := cuid.New()
	note := "Carried forward from FY" + before + " v" + strconv.Itoa(source.Version) + " on " + c.Now.UTC().Format("2 January 2006") +
		". Confirm or revise the rates for FY" + fy + "."
	if _, err := c.Exec(`INSERT INTO cost_catalogue (created_at, updated_at, id, country, fy, kind, version, is_active, status, label, effective_from,
  effective_to, currency, created_by, approved_by, published_by, published_at, activated_at, source_note, is_provisional,
  material_difference_threshold_bps, required_school_visits_per_day)
SELECT $2, $2, $3, country, $4, kind, $5, true, 'published', $6, $7, $8, currency, $9, $9, $9, $2, $2, $10, true,
  material_difference_threshold_bps, required_school_visits_per_day FROM cost_catalogue WHERE id = $1`,
		source.ID, c.Now, id, fy, version, label, time.Date(year-1, 10, 1, 0, 0, 0, 0, time.UTC), time.Date(year, 9, 30, 0, 0, 0, 0, time.UTC),
		c.Person.UserID, note); err != nil {
		return 0, err
	}
	old, err := desk.Column[string](c, `SELECT id FROM cost_setting WHERE catalogue_id = $1`, source.ID)
	if err != nil {
		return 0, err
	}
	fresh := make([]string, len(old))
	for i := range old {
		fresh[i] = cuid.New()
	}
	n, err := c.Exec(`INSERT INTO cost_setting (created_at, updated_at, id, catalogue_id, key, label, unit_cost, fy, version, unit, approved_minimum,
  geographic_scope, costing_profile_scope, catalogue_item_id, created_by)
SELECT $1, $1, m.fresh, $2, s.key, s.label, s.unit_cost, $3, s.version, s.unit, s.approved_minimum, s.geographic_scope,
  s.costing_profile_scope, s.catalogue_item_id, $4 FROM unnest($5::text[], $6::text[]) AS m(old, fresh) JOIN cost_setting s ON s.id = m.old`,
		c.Now, id, fy, c.Person.UserID, old, fresh)
	if err != nil {
		return 0, err
	}
	return n, c.Audit("rate_card.carried_forward", "CostCatalogue", id, map[string]any{"kind": source.Kind, "fy": fy, "version": version,
		"previous": map[string]any{"catalogueId": source.ID, "fy": before, "version": source.Version},
		"new":      map[string]any{"catalogueId": id, "rates": n}})
}
