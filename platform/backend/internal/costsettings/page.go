package costsettings

import (
	"net/url"
	"sort"
	"strconv"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/costing"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pricing"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/tablepager"
)

// covered is one row of activity_cost_coverage.
type covered struct {
	name, activityType, delivery, intervention, profile string
	components                                          []string
	ready                                               bool
}

// coverageOf is activity_cost_coverage over a published card: each
// activity priced as one staff day in a primary district for one
// participant, with the costs linked to it. An activity whose costing
// profile the engine does not know cannot be priced, and needs its rates
// set up (the existing page fails for everyone instead).
func coverageOf(items []item, card *pricing.Card) []covered {
	out := make([]covered, 0, len(items))
	for _, it := range items {
		a := costing.Activity{
			ActivityType: it.workflowKind, DeliveryType: "staff", DistrictType: "primary",
			ExpectedParticipants: intp(1), Days: 1,
		}
		known := true
		if it.profile != "" {
			var resolved [2]string
			if resolved, known = rules.CostingProfiles[it.profile]; known {
				a.ActivityType, a.CostingKind = resolved[0], resolved[1]
			}
		}
		cost := costing.Cost{CostMissing: true}
		if known {
			a.LinkedRates = card.LinkedRates(it.id)
			cost = costing.CostForActivity(a, card.Rates)
		}
		c := covered{
			name:         it.name,
			activityType: display(rules.ActivityTypes, &it.activityType),
			delivery:     display(rules.DeliveryMethods, &it.delivery),
			intervention: "Administrative / inherited",
			profile:      pyTitle(strings.ReplaceAll(it.profile, "_", " ")),
			components:   []string{},
			ready:        !cost.CostMissing,
		}
		if it.hasPrimary {
			c.intervention = display(rules.Interventions, it.primaryIntervention)
		}
		for _, line := range cost.Lines {
			// The existing page asks whether the full label is listed and
			// lists the label without its rate basis.
			if !contains(c.components, line.Label) {
				c.components = append(c.components, strings.SplitN(line.Label, " [Rate basis:", 2)[0])
			}
		}
		out = append(out, c)
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func intp(n int) *int { return &n }

type view struct {
	path, fy string
	years    []string
	role     role
	card     catalogue
	rates    []rate
	coverage []covered
	reviews  []review
	query    url.Values
}

func (v view) header() *screensv1.PageHeader {
	h := &screensv1.PageHeader{
		Eyebrow:     "Finance",
		Title:       titles[v.path],
		Description: "FY" + v.fy + " approved cost items for activity budgeting",
	}
	if v.role.Manage {
		h.Actions = []*screensv1.PageAction{{
			Key: "add_new_cost", Label: "Add new cost", Enabled: true,
			Href: "/cost-settings/add?fy=" + v.fy, Drawer: true,
		}}
	}
	return h
}

func panel(title, subtitle string, items ...*screensv1.PagePanelItem) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: title, Subtitle: subtitle, Items: items}}}
}

func text(s string) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Text{Text: s}}
}

func heading(s string) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Heading{Heading: s}}
}

func columns(labels ...string) []*screensv1.PageColumn {
	out := make([]*screensv1.PageColumn, len(labels))
	for i, l := range labels {
		numeric := strings.HasPrefix(l, "#")
		out[i] = &screensv1.PageColumn{Label: strings.TrimPrefix(l, "#"), Numeric: numeric}
	}
	return out
}

func cell(s string) *screensv1.PageCell { return &screensv1.PageCell{Text: collapse(s)} }

func table(cols []*screensv1.PageColumn, rows []*screensv1.PageRow) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: &screensv1.PageTable{Columns: cols, Rows: rows}}}
}

// intro is what every year's page opens with.
func (v view) intro() []*screensv1.PageBlock {
	year := &screensv1.PageFilter{Name: "fy", Label: "Fiscal year", Value: v.fy}
	for _, y := range v.years {
		year.Options = append(year.Options, &screensv1.PageFilterOption{Value: y, Label: "FY" + y})
	}
	return []*screensv1.PageBlock{
		{Kind: &screensv1.PageBlock_Filters{Filters: &screensv1.PageFilters{Filters: []*screensv1.PageFilter{year}}}},
		panel("Country operational cost",
			"Prices the planned activities in budgets and weekly requests. This is the cost submitted to the RVP for approval.",
			heading("Minimum viable cost"),
			text("Shown to staff while planning. The same planned quantities are automatically priced at country operational rates for funding. Unset minimum rates are flagged, never assumed.")),
	}
}

// blocks is the page as the feed reads it, its two registers a page at a time.
func (v view) blocks() []*screensv1.PageBlock {
	out := v.intro()
	if len(v.reviews) > 0 {
		out = append(out,
			panel("Cost review requests", "", text("Current approved/estimated amount remains unchanged until a governed correction is approved.")),
			table(columns("Activity", "Reason", "#Current", "#Proposed", "Status"), v.reviewRows()))
	}
	c := v.card
	state := ""
	if c.provisional {
		state = " · Provisional: " + c.note
	}
	out = append(out, panel("", "",
		text(collapse("Published Country Operational Rate Card: "+display(rules.KindLabels, &c.kind)+" · "+c.country+" FY"+c.fy+" v"+strconv.Itoa(c.version))),
		text("Version "+strconv.Itoa(c.version)+" · "+strconv.Itoa(len(v.rates))+" reusable rates · "+strconv.Itoa(len(v.coverage))+" governed activities covered"+state),
	))

	ordered := v.orderedRates()
	rateRows := []*screensv1.PageRow{}
	for _, r := range ordered {
		rateRows = append(rateRows, v.rateRow(r))
	}
	out = append(out, tablepager.CutBlock(table(columns("Item", "#Country operational ("+homecountry.Currency+")", "#Minimum viable ("+homecountry.Currency+")", ""), rateRows), rules.TablePageSize, v.query, ratesPageParam))

	out = append(out, panel("All approved budget activities", "Activity coverage", text(strconv.Itoa(len(v.coverage))+" activities")))
	coverRows := []*screensv1.PageRow{}
	for _, a := range v.coverage {
		status := "Needs rate setup"
		if a.ready {
			status = "Ready"
		}
		name := cell(a.name)
		name.Strong = true
		coverRows = append(coverRows, &screensv1.PageRow{Cells: []*screensv1.PageCell{
			name, cell(a.activityType), cell(a.delivery), cell(a.intervention),
			cell(a.profile + " " + strings.Join(a.components, ", ")), cell(status),
		}})
	}
	out = append(out, tablepager.CutBlock(table(columns("Activity", "Type", "Delivery", "Intervention", "Cost recipe", "Status"), coverRows), rules.TablePageSize, v.query, coveragePageParam))
	return out
}

func (v view) reviewRows() []*screensv1.PageRow {
	rows := []*screensv1.PageRow{}
	for _, r := range v.reviews {
		current := r.current
		reason := r.reason
		rows = append(rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{
			cell(r.activity), cell(display(rules.ReviewReasons, &reason)),
			cell(homecountry.Currency + " " + currency(&current)), cell(homecountry.Currency + " " + currency(r.proposed)), cell(pyTitle(r.status)),
		}})
	}
	return rows
}

// orderedRates is the register's order: the registry's (activity rates,
// partner rates, session components, travel), then the costs added for one
// activity, each by label.
func (v view) orderedRates() []rate {
	order := map[string]int{}
	for i, key := range costing.CanonicalRateKeys() {
		order[key] = i
	}
	rank := func(key string) int {
		if i, ok := order[key]; ok {
			return i
		}
		return len(order)
	}
	out := append([]rate(nil), v.rates...)
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := rank(out[i].key), rank(out[j].key)
		if ri != rj {
			return ri < rj
		}
		return strings.ToLower(out[i].label) < strings.ToLower(out[j].label)
	})
	return out
}

func (v view) rateRow(r rate) *screensv1.PageRow {
	name := r.label + " " + r.unit
	if r.itemID != nil {
		linked := ""
		if r.itemName != nil {
			linked = *r.itemName
		}
		name += " · linked to " + linked
	}
	name += " Key: " + r.key + " · Ver: " + strconv.Itoa(r.version)
	minimum := "Not set"
	if r.minimum != nil {
		minimum = homecountry.Currency + " " + currency(r.minimum)
	}
	cost := r.unitCost
	action := &screensv1.PageCell{}
	if v.role.Manage {
		action.Actions = []*screensv1.PageAction{{
			Key: "button", Label: "Edit", Primary: true, Enabled: true,
			Href: "/cost-settings/row/" + r.key + "?mode=edit", Drawer: true,
		}}
	}
	return &screensv1.PageRow{Cells: []*screensv1.PageCell{cell(name), cell(homecountry.Currency + " " + currency(&cost)), cell(minimum), action}}
}
