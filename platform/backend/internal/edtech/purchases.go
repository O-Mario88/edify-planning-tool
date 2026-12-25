package edtech

import (
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// A purchase follows one school from what it needs to working equipment:
// need, chosen, funded, ordered, delivered, confirmed. The platform orders
// and pays nothing; it keeps what was agreed and shows what it costs.

func purchaseForms() []act {
	at := "/purchases/" + ref
	return []act{
		{"/schools/" + key + "/need", needForm, saveNeed},
		{at + "/choose", chooseForm, saveChoice},
		{at + "/fund", fundForm, saveFunding},
		{at + "/order", orderForm, saveOrder},
		{at + "/deliver", deliverForm, saveDelivery},
		{at + "/stop", stopForm, saveStop},
		{at + "/rate", rateForm, saveRating},
	}
}

var payWays = desk.Choices{{"loan", "School loan"}, {"instalments", "Instalments with the vendor"}, {"own", "The school's own money"}, {"grant", "Grant or special project"}}

// The costs besides the price, over three years.
var costs = desk.Choices{{"installation", "Installation"}, {"training", "Training"}, {"repairs", "Repairs"}, {"internet", "Internet"}, {"licences", "Licences"}, {"power", "Power"}, {"interest", "Interest and fees"}, {"resale", "Worth after three years"}}

type purchase struct {
	ID, School, SchoolName, SchoolCode, Country, Need, Status, Solution, SolutionName, Kind, Vendor, VendorName string
	Units                                                                                                       int
	Price                                                                                                       int64
	Currency                                                                                                    string
	Learners                                                                                                    *int64
	Costs                                                                                                       []*int64
	Loan                                                                                                        string
	Ordered, Expected, Delivered                                                                                *time.Time
	Deployment, Evidence, Reason                                                                                string
	Made                                                                                                        time.Time
	Rated                                                                                                       bool
}

const purchaseSQL = `SELECT p.id::text, p.school_id, c.name, c.school_id, p.country_id::text, p.need, p.status, COALESCE(p.solution_id::text, ''), COALESCE(s.name, ''), COALESCE(s.kind, ''), COALESCE(s.vendor_id::text, ''), COALESCE(n.name, ''), p.units, p.price, p.currency, p.learners::bigint,
 ARRAY[p.installation, p.training, p.repairs, p.internet, p.licences, p.power, p.interest, p.resale], p.loan_id, p.ordered_on, p.expected_on, p.delivered_on, p.deployment_id, COALESCE(d.verification_status, ''), p.closed_reason, p.created_at, EXISTS (SELECT 1 FROM edtech.rating r WHERE r.purchase_id = p.id)
 FROM edtech.purchase p JOIN school c ON c.id = p.school_id LEFT JOIN edtech.solution s ON s.id = p.solution_id LEFT JOIN edtech.vendor n ON n.id = s.vendor_id LEFT JOIN impact_edtech_deployment d ON d.id = p.deployment_id AND d.deleted_at IS NULL WHERE `

func (v *view) purchases(where string, args ...any) ([]purchase, error) {
	rows, err := v.s.db.Query(v.ctx, purchaseSQL+where+` ORDER BY p.created_at DESC, p.id`, args...)
	if err != nil {
		return nil, fail("reading the purchases", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[purchase])
	if err != nil {
		return nil, fail("reading the purchases", err)
	}
	return list, nil
}

// confirmed is whether Impact Assessment confirmed what was delivered.
func (p purchase) confirmed() bool { return p.Status == "delivered" && p.Evidence == "confirmed" }

func (p purchase) state() (string, string) {
	switch p.Status {
	case "need":
		return "Need recorded", "neutral"
	case "chosen":
		return "Solution chosen", "info"
	case "funded":
		return "Paid for", "info"
	case "ordered":
		return "Ordered", "info"
	case "stopped":
		return "Stopped", "neutral"
	}
	switch p.Evidence {
	case "confirmed":
		return "Delivered and confirmed", "success"
	case "returned":
		return "Delivery returned", "danger"
	}
	return "Delivered, to be confirmed", "warning"
}

// perLearner is what one learner's use costs a year over three years, and
// which parts of it nobody has given.
func (p purchase) perLearner() (string, []string) {
	missing := []string{}
	sum := p.Price
	for i, c := range costs {
		switch n := p.Costs[i]; {
		case n == nil:
			missing = append(missing, lower1(c[1]))
		case c[0] == "resale":
			sum -= *n
		default:
			sum += *n
		}
	}
	if p.Learners == nil || *p.Learners == 0 {
		return "Give the learners who will use it", missing
	}
	return regional.MoneyOf(p.Currency, sum/(*p.Learners*3)), missing
}

func (v *view) purchaseTable(title, none string, list []purchase) *screensv1.PageBlock {
	rows := []*screensv1.PageRow{}
	for _, p := range list {
		state, tone := p.state()
		late := regional.When(p.Expected)
		if p.Status == "ordered" && p.Expected != nil && p.Expected.Before(v.today) {
			late += ", late"
		}
		row := regional.RowOf(regional.Link(p.SchoolName, Root+"/purchases/"+p.ID), regional.Cell(p.SchoolCode), regional.Cell(p.Need), regional.Cell(regional.OrNone(p.SolutionName)), regional.Cell(regional.OrNone(p.VendorName)), regional.Cell(regional.OrNone(price(p))), regional.Badge(state, tone), regional.Cell(late))
		desk.Act(row, v.purchaseActions(p, desk.Menu)...)
		rows = append(rows, row)
	}
	return regional.Paged(title, none, cols("School", "School ID", "Need", "Solution", "Vendor", "#Price", "State", "Expected"), rows, v.query, "purchases_page")
}

func price(p purchase) string {
	if p.Price == 0 {
		return ""
	}
	return regional.MoneyOf(p.Currency, p.Price)
}

// choosable is whether the Country Director has approved any solution yet.
func (v *view) choosable(country string) bool {
	if v.sold == nil {
		v.sold = map[string]bool{}
	}
	ok, known := v.sold[country]
	if !known {
		if err := v.s.db.QueryRow(v.ctx, `SELECT EXISTS (SELECT 1 FROM edtech.solution_country o JOIN edtech.solution s ON s.id = o.solution_id AND s.active JOIN edtech.vendor n ON n.id = s.vendor_id AND n.active WHERE o.country_id::text = $1 AND o.status = 'approved')`, country).Scan(&ok); err != nil {
			// The form says why there is nothing to choose.
			return true
		}
		v.sold[country] = ok
	}
	return ok
}

func (v *view) purchaseActions(p purchase, control func(label, path string) *screensv1.PageAction) []*screensv1.PageAction {
	at := Root + "/purchases/" + p.ID
	out := []*screensv1.PageAction{}
	add := func(label, path string) { out = append(out, control(label, at+path)) }
	if v.plans(p.Country) {
		switch p.Status {
		case "need":
			if v.choosable(p.Country) {
				add("Choose a solution", "/choose")
			}
		case "chosen":
			add("Say how it is paid", "/fund")
			add("Change the solution", "/choose")
		case "funded":
			add("Record the order", "/order")
		case "ordered":
			add("Record the delivery", "/deliver")
		}
		if p.Status != "delivered" && p.Status != "stopped" {
			add("Stop", "/stop")
		}
	}
	if p.confirmed() && !p.Rated && v.plans(p.Country) {
		add("Rate the vendor", "/rate")
	}
	return out
}

func (v *view) purchase(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) != 1 {
		return nil, pagegate.ErrNotAvailable
	}
	list, err := v.purchases(`p.id::text = $1`, orgstructure.LongID(args[0]))
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || !v.trades(list[0].Country) {
		return nil, pagegate.ErrNotAvailable
	}
	p := list[0]
	state, _ := p.state()
	h := &screensv1.PageHeader{Eyebrow: v.nameOfCountry(p.Country), Title: "Technology for " + p.SchoolName, Description: state + "."}
	h.Actions = v.purchaseActions(p, func(label, path string) *screensv1.PageAction { return desk.Button(label, path, false) })
	each, missing := p.perLearner()
	rows := []*screensv1.PageRow{regional.RowOf(regional.Cell("Price"), regional.Cell(regional.OrNone(price(p))))}
	for i, c := range costs {
		value := "Not given"
		if n := p.Costs[i]; n != nil {
			value = regional.MoneyOf(p.Currency, *n)
			if c[0] == "resale" && *n > 0 {
				value = "Less " + value
			}
		}
		rows = append(rows, regional.RowOf(regional.Cell(c[1]), regional.Cell(value)))
	}
	cost := regional.Table("Cost over three years", "", cols("What", "#Amount"), rows)
	if p.Price > 0 {
		cost.GetTable().Footnote = "For each learner a year: " + each + "."
		if len(missing) > 0 {
			cost.GetTable().Footnote += " Not counted, because nobody has given it: " + join(missing) + "."
		}
	}
	blocks := []*screensv1.PageBlock{panel("Where it stands", "", facts("School", p.SchoolName+", "+p.SchoolCode, "Need", p.Need, "Solution", p.SolutionName, "Vendor", p.VendorName, "Devices", number(int64(p.Units)), "Learners who will use it", onFile(p.Learners),
		"Ordered", regional.When(p.Ordered), "Expected", regional.When(p.Expected), "Delivered", regional.When(p.Delivered), "Stopped because", p.Reason),
		links(&screensv1.PageLink{Text: "Open the school", Href: schoolPage(p.School)}))}
	if p.Status == "need" {
		compare, err := v.compare(p)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, compare)
	} else {
		blocks = append(blocks, cost)
	}
	paid, err := v.s.db.Query(v.ctx, `SELECT way, amount, provider FROM edtech.payment_part WHERE purchase_id = $1::uuid AND amount > 0 ORDER BY amount DESC, way`, p.ID)
	if err != nil {
		return nil, fail("reading how it is paid", err)
	}
	var way, provider string
	var amount int64
	parts := []*screensv1.PageRow{}
	if _, err := pgx.ForEachRow(paid, []any{&way, &amount, &provider}, func() error {
		parts = append(parts, regional.RowOf(regional.Cell(payWays.Label(way)), regional.Cell(regional.MoneyOf(p.Currency, amount)), regional.Cell(regional.OrNone(provider))))
		return nil
	}); err != nil {
		return nil, fail("reading how it is paid", err)
	}
	past, err := v.decisions("purchase", p.ID)
	if err != nil {
		return nil, err
	}
	return answer(h, append(blocks, regional.Table("How it is paid", "Not said yet.", cols("Way", "#Amount", "From"), parts), history(past))...), nil
}

func join(list []string) string {
	out := ""
	for i, x := range list {
		switch {
		case i == 0:
			out = x
		case i == len(list)-1:
			out += " and " + x
		default:
			out += ", " + x
		}
	}
	return out
}

// compare sets the country's approved solutions side by side, for a school
// that has not chosen, with the ways to pay for them.
func (v *view) compare(p purchase) (*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, solutionSQL+`s.active AND EXISTS (SELECT 1 FROM edtech.solution_country o WHERE o.solution_id = s.id AND o.country_id::text = $1 AND o.status = 'approved') ORDER BY s.kind, s.price, s.id`, p.Country)
	if err != nil {
		return nil, fail("reading the approved solutions", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[solution])
	if err != nil {
		return nil, fail("reading the approved solutions", err)
	}
	makers, err := v.vendors(`$1::uuid = ANY(v.countries)`, p.Country)
	if err != nil {
		return nil, err
	}
	out := []*screensv1.PageRow{}
	for _, x := range list {
		rating := regional.None
		if i := slices.IndexFunc(makers, func(m vendor) bool { return m.ID == x.Vendor }); i >= 0 {
			rating = makers[i].rating()
		}
		out = append(out, regional.RowOf(&screensv1.PageCell{Text: x.Name, Strong: true}, regional.Link(x.VendorName, Root+"/vendors/"+x.Vendor), regional.Cell(regional.MoneyOf(x.Currency, x.Price)), regional.Cell(dayWords(x.Priced)), regional.Cell(regional.Plural(x.Warranty, "month", "months")), regional.Cell(regional.OrNone(x.Power)), regional.Cell(regional.OrNone(x.Internet)), regional.Cell(regional.OrNone(x.Training)), regional.Cell(rating)))
	}
	return regional.Table("Solutions this country has approved", "The Country Director has approved none yet.", cols("Solution", "Vendor", "#Price", "Price given on", "Warranty", "Power", "Internet", "Training", "Vendor's rating"), out), nil
}

// Forms.

func needForm(c *call) (*sheet, error) {
	s, err := c.recordable(c.Args[0])
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Record a need", sub: s.Name, submit: "Save", about: s, in: []in{{name: "need", label: "What the school needs, and for what", kind: "textarea", must: true, long: 2000}, {name: "learners", label: "Learners who would use it", kind: "number", value: number(int64(s.Learners)), must: true, least: 1, most: 1000000}}}, nil
}

func saveNeed(c *call, f *sheet) (desk.Answer, error) {
	s := f.about.(school)
	var id string
	if _, err := c.One(`INSERT INTO edtech.purchase (school_id, country_id, need, learners, created_by, created_at, updated_at) VALUES ($1, $2::uuid, $3, $4, $5, $6, $6) RETURNING id::text`, []any{s.ID, s.Country, c.text("need"), c.whole("learners"), c.Person.UserID, c.Now}, &id); err != nil {
		return desk.Answer{}, err
	}
	return done("Need recorded.", Root+"/purchases/"+id), c.stepped(purchase{ID: id, School: s.ID}, "need", c.text("need"))
}

// stepped keeps a purchase's step.
func (c *call) stepped(p purchase, step, note string) error {
	if err := c.decide("purchase", p.ID, step, map[string]string{"need": "need_recorded", "chosen": "solution_chosen", "funded": "paid_for", "ordered": "ordered", "delivered": "delivered", "stopped": "stopped"}[step], note); err != nil {
		return err
	}
	return c.Audit("edtech.purchase_"+step, "EdTechPurchase", p.ID, map[string]any{"school": p.School, "note": note})
}

func (c *call) thePurchase(states ...string) (purchase, error) {
	list, err := desk.Rows[purchase](c.Call, purchaseSQL+`p.id::text = $1`+c.lock("p"), orgstructure.LongID(c.Args[0]))
	if err != nil {
		return purchase{}, err
	}
	if len(list) == 0 || !c.who.plans(list[0].Country) {
		return purchase{}, closed()
	}
	if !slices.Contains(states, list[0].Status) {
		state, _ := list[0].state()
		return purchase{}, desk.Refuse("This is not the next step. It stands at: %s.", lower1(state))
	}
	return list[0], nil
}

func chooseForm(c *call) (*sheet, error) {
	p, err := c.thePurchase("need", "chosen")
	if err != nil {
		return nil, err
	}
	pick, err := c.Pairs(`SELECT s.id::text, s.name || ', ' || v.name || ' (' || s.currency || ' ' || trim(to_char(s.price, '999,999,999,999')) || ')' FROM edtech.solution s JOIN edtech.vendor v ON v.id = s.vendor_id AND v.active JOIN edtech.solution_country o ON o.solution_id = s.id AND o.country_id::text = $1 AND o.status = 'approved' WHERE s.active ORDER BY s.kind, s.price, s.id`, p.Country)
	if err != nil {
		return nil, err
	}
	if len(pick) == 0 {
		return nil, desk.Refuse("The Country Director has approved no solution for this country yet.")
	}
	money, err := c.currencies(p.Country)
	if err != nil {
		return nil, err
	}
	if p.Currency == "" {
		p.Currency = money[0][0]
	}
	f := &sheet{title: "Choose a solution", sub: p.SchoolName, submit: "Save", about: p, above: []*desk.Item{desk.Line("The choice is the school's. Give every cost you know: a cost left empty is shown as missing, never as nothing.")}, in: []in{
		{name: "solution", label: "Solution", kind: "select", value: p.Solution, must: true, pick: pick, blank: "Choose"}, {name: "units", label: "How many devices", kind: "number", value: number(int64(p.Units)), must: true, least: 1, most: 100000},
		{name: "price", label: "Price agreed for all of it", kind: "number", value: number(p.Price), must: true, least: 1}, {name: "currency", label: "Currency", kind: "select", value: p.Currency, must: true, pick: money},
		{name: "learners", label: "Learners who will use it", kind: "number", value: onFile(p.Learners), must: true, least: 1, most: 1000000}}}
	for i, x := range costs {
		label := x[1] + ", three years"
		if x[0] == "resale" || x[0] == "installation" || x[0] == "interest" {
			label = x[1]
		}
		f.in = append(f.in, in{name: x[0], label: label, kind: "number", value: onFile(p.Costs[i])})
	}
	return f, nil
}

func saveChoice(c *call, f *sheet) (desk.Answer, error) {
	p := f.about.(purchase)
	args := []any{p.ID, c.text("solution"), c.whole("units"), c.whole("price"), c.text("currency"), c.whole("learners"), c.Now}
	for _, x := range costs {
		args = append(args, c.maybe(x[0]))
	}
	if _, err := c.Exec(`UPDATE edtech.purchase SET status = 'chosen', solution_id = $2::uuid, units = $3, price = $4, currency = $5, learners = $6, updated_at = $7, installation = $8, training = $9, repairs = $10, internet = $11, licences = $12, power = $13, interest = $14, resale = $15 WHERE id = $1::uuid`, args...); err != nil {
		return desk.Answer{}, err
	}
	return done("Saved. Now say how it is paid.", Root+"/purchases/"+p.ID), c.stepped(p, "chosen", regional.MoneyOf(c.text("currency"), c.whole("price")))
}

func fundForm(c *call) (*sheet, error) {
	p, err := c.thePurchase("chosen")
	if err != nil {
		return nil, err
	}
	loans, err := c.Pairs(`SELECT l.id, COALESCE(NULLIF(l.external_loan_reference, ''), l.id) || ', ' || l.status FROM bt_mfi_loan l JOIN bt_loan_purpose u ON u.id = l.purpose_id AND u.is_edtech WHERE l.school_id = $1 AND l.deleted_at IS NULL ORDER BY 2, 1`, p.School)
	if err != nil {
		return nil, err
	}
	f := &sheet{title: "How it is paid", sub: p.SchoolName, submit: "Save", about: p, above: []*desk.Item{desk.Facts("Price", regional.MoneyOf(p.Currency, p.Price)), desk.Line("The parts have to add up to the price. Leave a part empty when it is not used.")}}
	for _, w := range payWays {
		f.in = append(f.in, in{name: w[0], label: w[1], kind: "number"})
		if w[0] != "own" {
			f.in = append(f.in, in{name: w[0] + "_from", label: "From whom", long: 160})
		}
	}
	f.in = append(f.in, in{name: "loan_id", label: "The loan's record", kind: "select", pick: loans, blank: "None yet"})
	return f, nil
}

func saveFunding(c *call, f *sheet) (desk.Answer, error) {
	p := f.about.(purchase)
	var sum int64
	for _, w := range payWays {
		n := c.whole(w[0])
		sum += n
		if n > 0 && w[0] != "own" && c.text(w[0]+"_from") == "" {
			return desk.Answer{}, desk.Refuse("Say from whom: %s.", lower1(w[1]))
		}
	}
	if sum != p.Price {
		return desk.Answer{}, desk.Refuse("The parts come to %s and the price is %s. Correct them so that they are the same.", regional.MoneyOf(p.Currency, sum), regional.MoneyOf(p.Currency, p.Price))
	}
	for _, w := range payWays {
		if _, err := c.Exec(`INSERT INTO edtech.payment_part (purchase_id, way, amount, provider, updated_at) VALUES ($1::uuid, $2, $3, $4, $5) ON CONFLICT (purchase_id, way) DO UPDATE SET amount = excluded.amount, provider = excluded.provider, updated_at = excluded.updated_at`,
			p.ID, w[0], c.whole(w[0]), c.text(w[0]+"_from"), c.Now); err != nil {
			return desk.Answer{}, err
		}
	}
	if _, err := c.Exec(`UPDATE edtech.purchase SET status = 'funded', loan_id = $2, updated_at = $3 WHERE id = $1::uuid`, p.ID, c.text("loan_id"), c.Now); err != nil {
		return desk.Answer{}, err
	}
	return done("Saved.", Root+"/purchases/"+p.ID), c.stepped(p, "funded", "")
}

func orderForm(c *call) (*sheet, error) {
	p, err := c.thePurchase("funded")
	if err != nil {
		return nil, err
	}
	expected := ""
	var days int
	if found, err := c.One(`SELECT delivery_days FROM edtech.agreement WHERE vendor_id::text = $1 AND status = 'active' AND $2::uuid = ANY(countries) ORDER BY ends_on DESC LIMIT 1`, []any{p.Vendor, p.Country}, &days); err != nil {
		return nil, err
	} else if found {
		expected = c.Today().AddDate(0, 0, days).Format(time.DateOnly)
	}
	return &sheet{title: "Record the order", sub: p.SchoolName, submit: "Save", about: p, above: []*desk.Item{desk.Line("The school orders from the vendor itself. This keeps the days.")}, in: []in{
		{name: "on", label: "Ordered on", kind: "date", value: c.Today().Format(time.DateOnly), must: true, past: true}, {name: "expected", label: "Expected on", kind: "date", value: expected, must: true}}}, nil
}

func saveOrder(c *call, f *sheet) (desk.Answer, error) {
	p := f.about.(purchase)
	if c.day("expected").Before(*c.day("on")) {
		return desk.Answer{}, desk.Refuse("It is expected before it was ordered. Check the two days.")
	}
	if _, err := c.Exec(`UPDATE edtech.purchase SET status = 'ordered', ordered_on = $2, expected_on = $3, updated_at = $4 WHERE id = $1::uuid`, p.ID, c.day("on"), c.day("expected"), c.Now); err != nil {
		return desk.Answer{}, err
	}
	return done("Saved.", Root+"/purchases/"+p.ID), c.stepped(p, "ordered", "Expected "+dayWords(*c.day("expected")))
}

type delivery struct {
	purchase
	of school
}

func deliverForm(c *call) (*sheet, error) {
	p, err := c.thePurchase("ordered")
	if err != nil {
		return nil, err
	}
	s, err := c.recordable(p.School)
	if err != nil {
		return nil, err
	}
	// The largest part says who paid, as School Evidence asks it.
	way, funding := "", ""
	if _, err := c.One(`SELECT way FROM edtech.payment_part WHERE purchase_id = $1::uuid ORDER BY amount DESC, way LIMIT 1`, []any{p.ID}, &way); err != nil {
		return nil, err
	}
	funding = map[string]string{"loan": "loan", "instalments": "school", "own": "school", "grant": "grant"}[way]
	asset := map[string]string{"projector": "projector", "content": "digital_library", "connectivity": "connectivity", "computer_lab": "desktop"}[p.Kind]
	fields, err := c.equipFields(equipment{Asset: asset, Quantity: int64(p.Units), On: c.Today(), Funding: funding, Learners: p.Learners})
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Record the delivery", sub: p.SchoolName, submit: "Save", about: delivery{p, s}, above: []*desk.Item{desk.Line("Count what arrived yourself. It also becomes the school's equipment record, which Impact Assessment confirms.")}, in: fields}, nil
}

func saveDelivery(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(delivery)
	if x.Ordered != nil && c.day("on").Before(*x.Ordered) {
		return desk.Answer{}, desk.Refuse("It was ordered on %s. It cannot be delivered before that.", dayWords(*x.Ordered))
	}
	id, err := c.equip(x.of, c.text("project"))
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE edtech.purchase SET status = 'delivered', delivered_on = $2, deployment_id = $3, updated_at = $4 WHERE id = $1::uuid`, x.ID, c.day("on"), id, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if err := c.stepped(x.purchase, "delivered", c.text("quantity")+" delivered"); err != nil {
		return desk.Answer{}, err
	}
	a, err := c.recorded("equipment", id, x.of, "recorded")
	a.Redirect = Root + "/purchases/" + x.ID
	return a, err
}

func stopForm(c *call) (*sheet, error) {
	p, err := c.thePurchase("need", "chosen", "funded", "ordered")
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Stop", sub: p.SchoolName, submit: "Stop", about: p, in: []in{{name: "reason", label: "Why it stops", kind: "textarea", must: true, long: 2000}}}, nil
}

func saveStop(c *call, f *sheet) (desk.Answer, error) {
	p := f.about.(purchase)
	if _, err := c.Exec(`UPDATE edtech.purchase SET status = 'stopped', closed_reason = $2, updated_at = $3 WHERE id = $1::uuid`, p.ID, c.text("reason"), c.Now); err != nil {
		return desk.Answer{}, err
	}
	return done("Stopped.", Root+"/purchases/"+p.ID), c.stepped(p, "stopped", c.text("reason"))
}

func rateForm(c *call) (*sheet, error) {
	p, err := c.thePurchase("delivered")
	if err != nil {
		return nil, err
	}
	if !p.confirmed() {
		return nil, desk.Refuse("Rate the vendor once Impact Assessment has confirmed the delivery.")
	}
	if p.Rated {
		return nil, desk.Refuse("This delivery is rated already.")
	}
	marks := desk.Choices{{"5", "5, very good"}, {"4", "4, good"}, {"3", "3, fair"}, {"2", "2, poor"}, {"1", "1, very poor"}}
	f := &sheet{title: "Rate the vendor", sub: p.VendorName + ", " + p.SchoolName, submit: "Save", about: p, above: []*desk.Item{desk.Line("Ask the school for its marks. A vendor's rating is shown after " + strconv.Itoa(ratedFrom) + " deliveries.")}}
	for _, x := range ratingParts {
		f.in = append(f.in, in{name: x.key, label: x.label, kind: "select", must: true, pick: marks, blank: "Choose"})
	}
	f.in = append(f.in, in{name: "note", label: "What the school said", kind: "textarea", must: true, long: 2000})
	return f, nil
}

func saveRating(c *call, f *sheet) (desk.Answer, error) {
	p := f.about.(purchase)
	args := []any{p.ID, p.Vendor, c.text("note"), c.Person.UserID, c.Now}
	for _, x := range ratingParts {
		args = append(args, c.whole(x.key))
	}
	if _, err := c.Exec(`INSERT INTO edtech.rating (purchase_id, vendor_id, note, by_user_id, at, quality, repairs, delivery, price, satisfaction, agreement) VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11)`, args...); err != nil {
		return desk.Answer{}, err
	}
	return done("Rated.", Root+"/purchases/"+p.ID), c.Audit("edtech.vendor_rated", "EdTechPurchase", p.ID, map[string]any{"vendor": p.Vendor})
}
