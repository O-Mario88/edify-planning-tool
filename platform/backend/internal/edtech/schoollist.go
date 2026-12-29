package edtech

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// The schools, found by what is wrong rather than by name: every list has the
// same filter of issues, and the schools ticked go into one follow-up.

var schoolTabs = [][2]string{{"all", "All Schools"}, {"core", "Core Schools"}, {"kit", "Equipment and Loans"}, {"training", "Training and Use"}}

func (v *view) schools(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) > 0 {
		return v.school(args)
	}
	if len(v.allowed) == 0 {
		return nil, pagegate.ErrNotAvailable
	}
	h := v.header("Schools", "Schools that CCEOs and Program Leads assigned for EdTech, and what each needs.")
	issueFilter, kindFilter := v.filter("issue", "What is missing", "Everything", issueChoices()), v.filter("type", "Schools", "Core and client", schoolTypes)
	filters := []*screensv1.PageFilter{issueFilter, kindFilter}
	if v.tab == "core" {
		filters = filters[:1]
	}
	var blocks []*screensv1.PageBlock
	var err error
	if v.tab == "kit" {
		paid, state := v.filter("paid", "Paid by", "Any way", kitWays()), v.filter("state", "Standing", "Any standing", kitStates)
		filters = []*screensv1.PageFilter{paid, state}
		blocks, err = v.kitTab(paid.Value, state.Value)
	} else {
		var list []regional.Journey
		var helped map[string]bool
		kind := kindFilter.Value
		if v.tab == "core" {
			kind = "core"
		}
		if list, helped, err = v.found(issueFilter.Value, kind); err != nil {
			return nil, err
		}
		switch v.tab {
		case "core":
			blocks, err = v.coreList(list, helped)
		case "training":
			blocks, err = v.useList(list)
		default:
			blocks = v.allList(list, helped, issueFilter.Value)
		}
	}
	if err != nil {
		return nil, err
	}
	h.Actions = append(h.Actions, v.download("schools"))
	out := answer(h, append([]*screensv1.PageBlock{v.filters(filters...)}, append(blocks, v.apart())...)...)
	if v.may(v.convenes) {
		at := asksPage + "/new"
		if issueFilter.Value != "" && v.tab != "kit" {
			at += "?issue=" + issueFilter.Value
		}
		out.Selection = &screensv1.PageSelection{Noun: "schools selected", Actions: []*screensv1.PageSelectionAction{{Label: "Follow up", Href: at, Param: "ids", Joined: true}}}
	}
	return out, nil
}

// found are the schools that have an issue and are of a kind.
func (v *view) found(code, kind string) ([]regional.Journey, map[string]bool, error) {
	list, err := v.journeys()
	if err != nil {
		return nil, nil, err
	}
	helped, err := v.s.helped(v.ctx, v.ids(), v.fy)
	if err != nil {
		return nil, nil, err
	}
	x, asked := issueOf(code)
	return slices.DeleteFunc(slices.Clone(list), func(j regional.Journey) bool {
		return kind != "" && j.Type != kind || asked && !x.is(j, helped[j.ID], v.today)
	}), helped, nil
}

// pickable is a school's row, ticked for a follow-up by whoever sends them.
func (v *view) pickable(id, name, country string, cells ...*screensv1.PageCell) *screensv1.PageRow {
	row := regional.RowOf(append([]*screensv1.PageCell{regional.Link(name, schoolPage(id))}, cells...)...)
	if v.convenes(country) {
		row.PickId, row.PickLabel = id, "Select "+name
	}
	return row
}

func inUse(j regional.Journey) *screensv1.PageCell {
	switch {
	case j.Units == 0:
		return regional.Cell("No devices")
	case j.UnitsChecked == 0:
		return regional.Cell("Not checked")
	case j.Using:
		return regional.Badge("In use", "success")
	}
	return regional.Badge("Not used", "warning")
}

// lacks is the first thing wrong at a school, in the order the issues are
// listed, and its place in that order; a school with none is behind them all.
func (v *view) lacks(j regional.Journey, helped bool) (string, int) {
	for i, x := range issues {
		if x.is(j, helped, v.today) {
			return x.at(), i
		}
	}
	return "", len(issues)
}

// has is a school's devices in one cell.
func has(j regional.Journey) string {
	if j.Units == 0 {
		return "None"
	}
	if j.UnitsChecked == 0 {
		return regional.Count(j.Units) + ", not checked"
	}
	return regional.Of(j.Working, j.UnitsChecked) + " working"
}

// several is whether the page shows more than one country, and so names them.
func (v *view) several() bool { return len(v.countries) > 1 }

// allList is every school, those that need something first: what each lacks
// stands beside its name.
func (v *view) allList(list []regional.Journey, helped map[string]bool, asked string) []*screensv1.PageBlock {
	said := func(j regional.Journey) (string, int) {
		if x, ok := issueOf(asked); ok {
			return x.at(), 0
		}
		return v.lacks(j, helped[j.ID])
	}
	slices.SortStableFunc(list, func(a, b regional.Journey) int {
		_, x := said(a)
		_, y := said(b)
		return cmp.Compare(x, y)
	})
	labels := []string{"School", "What is missing", "Assigned by", "Devices", "In use", "Last trained", "Next step", "School ID", "District", "Type"}
	if v.several() {
		labels = append(labels, "Country")
	}
	return []*screensv1.PageBlock{regional.PagedBy("Assigned schools, those that need something first", "No school assigned for EdTech matches.", cols(labels...), len(list), func(i int) *screensv1.PageRow {
		j := list[i]
		missing := regional.Cell(regional.None)
		if s, _ := said(j); s != "" {
			missing = regional.Badge(s, "warning")
		}
		use := inUse(j)
		if j.Units == 0 {
			use = regional.Cell(regional.None)
		}
		cells := []*screensv1.PageCell{missing, regional.Cell(regional.OrNone(j.AssignedBy)), regional.Cell(has(j)), use, regional.Cell(regional.When(j.TrainedOn)), regional.Cell(j.Need()), regional.Cell(j.Code), regional.Cell(regional.OrNone(j.District)), regional.Cell(upperFirst(regional.OrNone(j.Type)))}
		if v.several() {
			cells = append(cells, regional.Cell(v.nameOfCountry(j.Country)))
		}
		return v.pickable(j.ID, j.Name, j.Country, cells...)
	}, v.query, "schools_page")}
}

// minimumParts are the four things of a core school's year, and whether each
// is done.
func minimumParts(j regional.Journey, first time.Time) (done int, missing []string) {
	since := func(t *time.Time) bool { return t != nil && !t.Before(first) }
	for _, x := range []struct {
		what string
		ok   bool
	}{{"assessment", since(j.AssessedOn)}, {"Foundation Training", j.Foundations}, {"observation", since(j.ObservedOn)}, {"maintenance plan", j.Planned}} {
		if x.ok {
			done++
		} else {
			missing = append(missing, x.what)
		}
	}
	return done, missing
}

func (v *view) coreList(list []regional.Journey, helped map[string]bool) ([]*screensv1.PageBlock, error) {
	list = slices.DeleteFunc(list, func(j regional.Journey) bool { return j.Type != "core" })
	first, _ := regional.YearDays(v.fy)
	online, err := v.onlineUse()
	if err != nil {
		return nil, err
	}
	every, err := v.everySchool()
	if err != nil {
		return nil, err
	}
	open := 0
	for _, j := range every {
		open += btoi(j.Type == "core")
	}
	n := map[bool]int{}
	using := 0
	for _, j := range list {
		n[full(j, first)]++
		if j.Using {
			using++
		}
	}
	slices.SortStableFunc(list, func(a, b regional.Journey) int {
		if h := cmp.Compare(btoi(helped[a.ID]), btoi(helped[b.ID])); h != 0 {
			return h
		}
		return cmp.Compare(a.Step(), b.Step())
	})
	labels := []string{"School", "#Done", "Still missing", "Integration Training", "Devices", "In use", "Online learning", "CCEO", "School ID"}
	if v.several() {
		labels = append(labels, "Country")
	}
	t := regional.PagedBy("Core schools, those with no support first", "No core school matches.", cols(labels...), len(list), func(i int) *screensv1.PageRow {
		j := list[i]
		done, missing := minimumParts(j, first)
		says := regional.Badge("Nothing", "success")
		switch {
		case done == 0:
			says = regional.Badge("Everything", "danger")
		case len(missing) > 0:
			says = regional.Cell(upperFirst(join(missing)))
		}
		second := "No"
		if j.Integration {
			second = "Yes"
		}
		cells := []*screensv1.PageCell{regional.Cell(regional.Of(done, done+len(missing))), says, regional.Cell(second), regional.Cell(has(j)), inUse(j), regional.Cell(cmp.Or(online[j.ID], "Not started")), regional.Cell(regional.OrNone(j.Officer)), regional.Cell(j.Code)}
		if v.several() {
			cells = append(cells, regional.Cell(v.nameOfCountry(j.Country)))
		}
		return v.pickable(j.ID, j.Name, j.Country, cells...)
	}, v.query, "schools_page")
	t.GetTable().Footnote = "The minimum is an assessment and an observation this year, Foundation Training and a maintenance plan. Integration Training comes after it."
	return []*screensv1.PageBlock{
		regional.Strip("", regional.MetricOf("Assigned for EdTech", regional.Of(len(list), open), "Of the open core schools", ""), regional.MetricOf("With the full minimum", regional.Of(n[true], len(list)), "Assessed, trained, observed and a maintenance plan", ""), regional.MetricOf("Using technology", regional.Of(using, len(list)), "2 hours a week or more", "")), t}, nil
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// onlineUse is how far each school is on the Online Learning Platform.
func (v *view) onlineUse() (map[string]string, error) {
	list, err := readPrograms(v.ctx, v.s.db, v.ids())
	if err != nil {
		return nil, err
	}
	list = slices.DeleteFunc(list, func(p running) bool { return p.Code != "olp" })
	members, err := membersOf(v.ctx, v.s.db, projectsOf(list), "")
	if err != nil {
		return nil, err
	}
	uses, err := usesOf(v.ctx, v.s.db, projectsOf(list))
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, m := range members {
		out[m.School] = cmp.Or(onlineStep(m, uses[m.Project+"|"+m.School], v.today), "Joined")
	}
	return out, nil
}

func (v *view) useList(list []regional.Journey) ([]*screensv1.PageBlock, error) {
	sums, err := v.useTable()
	if err != nil {
		return nil, err
	}
	list = slices.DeleteFunc(list, func(j regional.Journey) bool { return j.TrainedOn == nil && j.Units == 0 })
	return []*screensv1.PageBlock{sums,
		regional.PagedBy("Schools with training or devices", "No school matches.", cols("School", "School ID", "Country", "Type", "Last trained", "Last observed", "Teachers applying it", "In use", "#Learners who could benefit", "Needs next"), len(list), func(i int) *screensv1.PageRow {
			j := list[i]
			return v.pickable(j.ID, j.Name, j.Country, regional.Cell(j.Code), regional.Cell(v.nameOfCountry(j.Country)), regional.Cell(upperFirst(regional.OrNone(j.Type))), regional.Cell(regional.When(j.TrainedOn)), regional.Cell(regional.When(j.ObservedOn)), regional.Cell(applying(j)), inUse(j), regional.Cell(regional.Count(j.Learners)), regional.Cell(j.Need()))
		}, v.query, "schools_page")}, nil
}

// useTable is how far training went into use, by country.
func (v *view) useTable() (*screensv1.PageBlock, error) {
	nations, err := v.nations()
	if err != nil {
		return nil, err
	}
	sums := []*screensv1.PageRow{}
	for _, n := range nations {
		x := n.Figures
		if x == nil {
			sums = append(sums, regional.RowOf(regional.Cell(n.Name), regional.Cell(regional.None), regional.Cell(regional.None), regional.Cell(regional.None), regional.Cell(regional.None), regional.Cell(regional.None), regional.Cell(n.Standing)))
			continue
		}
		applied := "Too few"
		if x.Observed >= tooFew {
			applied = regional.Percent(regional.ShareOf(int(x.Applying), int(x.Observed)))
		}
		sums = append(sums, regional.RowOf(regional.Cell(n.Name), regional.Cell(big(x.EverTrained)), regional.Cell(big(x.Seen)), regional.Cell(big(x.Issues["unobserved"])), regional.Cell(applied), regional.Cell(share(x.Using, x.Equipped)), regional.Cell(n.Standing)))
	}
	return regional.Table("From training to use", "", cols("Country", "#Schools trained", "#Observed", "#Not observed in 90 days", "#Teachers applying it", "#Using it, of those with devices", "Figures"), sums), nil
}

// ── Equipment and how it was paid ───────────────────────────────────────────

// kit is what one school got in one way: with one loan, or together with one
// other source of money.
type kit struct {
	School, Name, Code, Country, Funding, Loan, Items string
	On                                                *time.Time
	Units, Sure, Back                                 int
}

const kitSQL = `WITH ` + regional.PlacedSchools + `
SELECT s.id, s.name, s.school_id, p.country, d.funding, COALESCE(d.loan_id, ''), string_agg(%ITEM%, ', ' ORDER BY d.quantity DESC, d.id), min(d.deployed_on)::timestamptz, sum(d.quantity)::int, COALESCE(sum(d.quantity) FILTER (WHERE d.verification_status = 'confirmed'), 0)::int, count(*) FILTER (WHERE d.verification_status = 'returned')::int
FROM impact_edtech_deployment d JOIN placed p ON p.id = d.school_id JOIN school s ON s.id = p.id WHERE d.deleted_at IS NULL GROUP BY 1, 2, 3, 4, 5, 6 ORDER BY 8 DESC, 2, 6`

const paidByLoan = "loan"

func kitWays() desk.Choices { return append(desk.Choices{}, fundings...) }

var kitStates = desk.Choices{{"unused", "Not used"}, {"waiting", "Waiting for confirmation"}, {"silent", "Paid out, nothing reported"}, {"unchecked", "Not checked"}}

func (v *view) kitTab(paid, state string) ([]*screensv1.PageBlock, error) {
	list, err := rowsOf[kit](v.ctx, v.s.db, "reading what schools got", strings.Replace(kitSQL, "%ITEM%", countSQL("d.quantity", "d.asset_type"), 1), v.ids())
	if err != nil {
		return nil, err
	}
	loans, err := readLoans(v.ctx, v.s.db, v.ids(), isPaid)
	if err != nil {
		return nil, err
	}
	for _, l := range loans {
		if !slices.ContainsFunc(list, func(k kit) bool { return k.Loan == l.ID }) {
			list = append(list, kit{School: l.School, Name: l.SchoolName, Code: l.SchoolCode, Country: l.Country, Funding: paidByLoan, Loan: l.ID, On: l.PaidOn})
		}
	}
	schools, err := v.everySchool()
	if err != nil {
		return nil, err
	}
	now := map[string]regional.Journey{}
	for _, j := range schools {
		now[j.ID] = j
	}
	rows := []*screensv1.PageRow{}
	for _, k := range list {
		j, open := now[k.School]
		standing, next := "", ""
		confirmed := regional.Cell(regional.Of(k.Sure, k.Units))
		switch {
		case k.Units == 0:
			standing, next, confirmed = "silent", "Record what the loan bought", regional.Cell(regional.None)
		case k.Back > 0:
			standing, next = "waiting", "Correct the returned record"
		case k.Sure < k.Units:
			standing, next = "waiting", "Impact Assessment confirms it"
		case !open:
			next = "None, the school is closed"
		case j.UnitsChecked == 0 && j.Units > 0:
			standing, next = "unchecked", "Check the devices"
		case j.Units > 0 && !j.Using:
			standing, next = "unused", "Find out why it is not used"
		case open:
			next = j.Need()
		}
		if paid != "" && k.Funding != paid || state != "" && state != standing {
			continue
		}
		row := v.pickable(k.School, k.Name, k.Country, regional.Cell(k.Code), regional.Cell(cmp.Or(fundings.Label(k.Funding), "Not recorded")), regional.Cell(upperFirst(cmp.Or(k.Items, "Not reported"))), regional.Cell(regional.When(k.On)), confirmed, regional.Cell(working(j)), inUse(j), regional.Cell(next))
		if k.Loan != "" {
			row.Cells[2].Href = loanPage(k.Loan)
		}
		rows = append(rows, row)
	}
	money, err := v.kitMoney()
	if err != nil {
		return nil, err
	}
	out := []*screensv1.PageBlock{money, regional.Paged("What schools got", "Nothing matches.", cols("School", "School ID", "Paid by", "Equipment", "Acquired", "#Confirmed", "Working", "In use", "Next step"), rows, v.query, "kit_page")}
	out[1].GetTable().Footnote = "One line for each loan, and one for each other source of money. For a loan with nothing reported yet, Acquired is the day the money was paid out. Working and In use are the school's, at its last confirmed check."
	buying, err := v.purchases(`p.country_id::text = ANY($1) AND p.status NOT IN ('delivered', 'stopped')`, v.ids())
	if err != nil {
		return nil, err
	}
	if len(buying) > 0 && paid == "" && state == "" {
		out = append(out, v.purchaseTable("Being bought", "", buying))
	}
	return out, nil
}

// spent is what one country's technology cost in one currency.
type spent struct {
	Country, Currency   string
	Loans, LoansEver    int
	Lent, Own, LentEver int64
}

// paidFor is what the technology cost, loans apart from the rest, in each
// country's own money. What another country sent is in it.
func (s *Service) paidFor(ctx context.Context, countries []place, fy string, today time.Time) ([]spent, error) {
	out := []spent{}
	for _, p := range countries {
		m, err := s.region.EdTech(ctx, []orgstructure.Country{p.Country}, fy, today)
		if err != nil {
			return nil, err
		}
		currencies := sorted(m.LentEver)
		for _, c := range sorted(m.Financed) {
			if !slices.Contains(currencies, c) {
				currencies = append(currencies, c)
			}
		}
		for _, currency := range currencies {
			x := spent{Country: p.Name, Currency: currency, Loans: m.Loans, LoansEver: m.LoansEver, Lent: m.Lent[currency] + m.Financed[currency][paidByLoan], LentEver: m.LentEver[currency]}
			for way, n := range m.Financed[currency] {
				if way != paidByLoan {
					x.Own += n
				}
			}
			out = append(out, x)
		}
	}
	return out, nil
}

func (v *view) kitMoney() (*screensv1.PageBlock, error) {
	list, err := v.s.paidFor(v.ctx, v.countries, v.fy, v.today)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		rows = append(rows, regional.RowOf(regional.Cell(x.Country), regional.Cell(regional.Count(x.LoansEver)), regional.Cell(regional.MoneyOf(x.Currency, x.LentEver)), regional.Cell(regional.Count(x.Loans)), regional.Cell(regional.MoneyOf(x.Currency, x.Lent)), regional.Cell(regional.MoneyOf(x.Currency, x.Own)), regional.Cell(regional.MoneyOf(x.Currency, x.Lent+x.Own))))
	}
	return regional.Table("Technology paid for", "No EdTech loan or confirmed purchase yet.", cols("Country", "#Loans, all years", "#Lent, all years", "#Loans in FY"+v.fy, "#Lent in FY"+v.fy, "#Own money and other sources", "#Together in FY"+v.fy), rows), nil
}
