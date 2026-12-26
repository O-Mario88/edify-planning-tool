package costing

import "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"

// NotPriced picks out the rates of a card a country has not given its own
// price yet. The standard list of costs carries Uganda's amounts; another
// country's starts with the same list at nothing (moneydesk.defaultRates),
// and until its Country Director enters an amount the rate is missing
// rather than free, so no plan is costed at a price nobody chose.
const NotPriced = `(unit_cost = 0 AND version = 1 AND key = ANY(ARRAY['client_partner_visit', 'core_partner_visit', 'partner_meetings',
 'tot_trainings_meals', 'cluster_meetings_trainings_meals', 'group_training_meals', 'group_training_venue_cost', 'group_training_facilitation_fee',
 'primary_transport_per_day', 'secondary_transport_per_day', 'lunch_per_day', 'secondary_breakfast_per_day', 'secondary_overnight_dinner_per_day',
 'secondary_accommodation_per_night', 'management_accommodation_per_night']))`

// PricedOnly narrows a query on cost_setting to rates that have a price.
// Uganda's own list has every price already and is read as it always was.
func PricedOnly() string {
	if homecountry.IsUganda() {
		return ""
	}
	return " AND NOT " + NotPriced
}
