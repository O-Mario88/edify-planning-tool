package edtech

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// Vendors, what they sell, the agreements with them and the ways to pay.
// The Regional EdTech Lead keeps them; a Country Director decides which
// solutions the country's schools are offered.

func partnerForms() []act {
	return slices.Concat([]act{
		{"/vendors/new", vendorForm, saveVendor},
		{"/vendors/" + ref + "/edit", vendorForm, saveVendor},
		{"/vendors/" + ref + "/solutions/new", solutionForm, saveSolution},
		{"/solutions/" + ref + "/edit", solutionForm, saveSolution},
		{"/solutions/" + ref + "/offer", offerSolution, saveOffered},
		{"/solutions/" + ref + "/countries/" + ref + "/approve", solutionAnswer(true), saveSolutionAnswer(true)},
		{"/solutions/" + ref + "/countries/" + ref + "/decline", solutionAnswer(false), saveSolutionAnswer(false)},
		{"/vendors/" + ref + "/agreements/new", agreementForm, saveAgreement},
		{"/agreements/" + ref + "/renew", agreementForm, saveAgreement},
		{"/agreements/" + ref + "/end", agreementEnd, saveAgreementEnd},
		{"/financing/new", offerForm, saveOffer},
		{"/financing/" + ref + "/close", offerClose, saveOfferClose},
		{"/financing/" + ref + "/taken", offerTaken, saveOfferTaken},
	}, purchaseForms(), eventForms())
}

// keepsFinancing is who records ways to pay in a country.
func (r *reader) keepsFinancing(country string) bool {
	return r.leadsIn(country) || r.answersTo(suggestion{To: roleBTO, Country: country})
}

type vendor struct {
	ID, Region, Partner, Name, About, Contact, Phone, Email string
	Countries                                               []string
	Active                                                  bool
	Solutions, Agreements, Rated                            int
	Score                                                   *float64
}

// The weights of a vendor's marks; they add to 100.
var ratingParts = []struct {
	key, label string
	weight     int
}{{"quality", "Quality of the equipment", 25}, {"repairs", "Repairs and support", 20}, {"delivery", "Delivery on time", 15}, {"price", "Fair price", 15}, {"satisfaction", "The school is satisfied", 15}, {"agreement", "Kept to the agreement", 10}}

// ratedFrom is how many confirmed deliveries a vendor needs before a mark is
// shown.
const ratedFrom = 5

func scoreSQL() string {
	out := []string{}
	for _, p := range ratingParts {
		out = append(out, p.key+" * "+strconv.Itoa(p.weight))
	}
	return "avg(" + strings.Join(out, " + ") + ")::float8 / 100"
}

var vendorSQL = `SELECT v.id::text, v.region_id::text, v.partner_id, v.name, v.about, v.contact, v.phone, v.email, v.countries::text[], v.active, (SELECT count(*) FROM edtech.solution s WHERE s.vendor_id = v.id AND s.active)::int,
 (SELECT count(*) FROM edtech.agreement a WHERE a.vendor_id = v.id AND a.status = 'active')::int, (SELECT count(*) FROM edtech.rating r WHERE r.vendor_id = v.id)::int, (SELECT ` + scoreSQL() + ` FROM edtech.rating r WHERE r.vendor_id = v.id) FROM edtech.vendor v WHERE `

func (v *view) vendors(where string, args ...any) ([]vendor, error) {
	rows, err := v.s.db.Query(v.ctx, vendorSQL+where, args...)
	if err != nil {
		return nil, fail("reading the vendors", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[vendor])
}

func (x vendor) rating() string {
	if x.Rated < ratedFrom || x.Score == nil {
		return "Not rated yet, " + regional.Of(x.Rated, ratedFrom) + " deliveries"
	}
	return strconv.FormatFloat(*x.Score, 'f', 1, 64) + " of 5, from " + strconv.Itoa(x.Rated) + " deliveries"
}

func (v *view) namesOf(ids []string) string {
	out := []string{}
	for _, id := range ids {
		if n := v.nameOfCountry(id); n != "" {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}

// Forms.

func (c *call) theVendor(id string) (vendor, error) {
	list, err := desk.Rows[vendor](c.Call, vendorSQL+`v.id::text = $1`+c.lock("v"), orgstructure.LongID(id))
	if err != nil {
		return vendor{}, err
	}
	if len(list) == 0 || !c.who.May(list[0].Region, orgstructure.EdTechManage) {
		return vendor{}, closed()
	}
	return list[0], nil
}

func regionChoices(r orgstructure.Region) desk.Choices {
	out := desk.Choices{}
	for _, x := range r.Countries {
		out = append(out, [2]string{x.ID, x.Name})
	}
	return out
}

func vendorForm(c *call) (*sheet, error) {
	x := vendor{Active: true}
	f := &sheet{title: "Add a vendor", submit: "Add"}
	if len(c.Args) > 0 {
		var err error
		if x, err = c.theVendor(c.Args[0]); err != nil {
			return nil, err
		}
		f.title, f.sub, f.submit = "Change the vendor", x.Name, "Save"
	} else {
		r, err := c.itsRegion()
		if err != nil {
			return nil, err
		}
		x.Region, f.sub = r.ID, r.Name
	}
	r, _ := c.who.Structure.Region(x.Region)
	partners, err := c.Pairs(`SELECT id, name FROM partner WHERE deleted_at IS NULL ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	state := "yes"
	if !x.Active {
		state = "no"
	}
	f.about = x
	f.in = []in{
		{name: "name", label: "Name", value: x.Name, must: true, long: 160}, {name: "about", label: "What they supply", kind: "textarea", value: x.About, must: true, long: 4000},
		{name: "countries", label: "Countries they serve", kind: "checklist", value: strings.Join(x.Countries, ","), must: true, pick: regionChoices(r)},
		{name: "contact", label: "Contact person", value: x.Contact, must: true, long: 160}, {name: "phone", label: "Phone", value: x.Phone, long: 60}, {name: "email", label: "Email", value: x.Email, long: 254},
		{name: "partner", label: "Partner record", kind: "select", value: x.Partner, pick: partners, blank: "None", help: "When the vendor is also a partner on the platform."},
		{name: "active", label: "In use", kind: "select", value: state, must: true, pick: desk.Choices{{"yes", "Yes"}, {"no", "No, kept for the record"}}}}
	return f, nil
}

func saveVendor(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(vendor)
	countries := c.Values.List("countries")
	if e := c.text("email"); e != "" && !strings.Contains(e, "@") {
		return desk.Answer{}, desk.Refuse("Give a full email address, or leave it empty.")
	}
	id := x.ID
	if id == "" {
		made, err := c.One(`INSERT INTO edtech.vendor (region_id, partner_id, name, about, contact, phone, email, countries, active, created_by, created_at, updated_at) VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8::text[]::uuid[], $9, $10, $11, $11) ON CONFLICT (region_id, lower(name)) DO NOTHING RETURNING id::text`,
			[]any{x.Region, c.text("partner"), c.text("name"), c.text("about"), c.text("contact"), c.text("phone"), c.text("email"), countries, c.text("active") == "yes", c.Person.UserID, c.Now}, &id)
		if err != nil {
			return desk.Answer{}, err
		}
		if !made {
			return desk.Answer{}, desk.Refuse("A vendor with this name is already kept.")
		}
	} else {
		var twin bool
		if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM edtech.vendor WHERE region_id = $1::uuid AND lower(name) = lower($2) AND id <> $3::uuid)`, []any{x.Region, c.text("name"), id}, &twin); err != nil {
			return desk.Answer{}, err
		}
		if twin {
			return desk.Answer{}, desk.Refuse("A vendor with this name is already kept.")
		}
		if _, err := c.Exec(`UPDATE edtech.vendor SET partner_id = $2, name = $3, about = $4, contact = $5, phone = $6, email = $7, countries = $8::text[]::uuid[], active = $9, updated_at = $10 WHERE id = $1::uuid`,
			id, c.text("partner"), c.text("name"), c.text("about"), c.text("contact"), c.text("phone"), c.text("email"), countries, c.text("active") == "yes", c.Now); err != nil {
			return desk.Answer{}, err
		}
	}
	return done("Saved.", Root+"/vendors/"+id), c.Audit("edtech.vendor_saved", "EdTechVendor", id, map[string]any{"name": c.text("name"), "active": c.text("active")})
}

// Solutions.

var solutionKinds = desk.Choices{{"devices", "Devices"}, {"computer_lab", "Computer laboratory"}, {"projector", "Projector or screen"}, {"content", "Digital content or library"}, {"software", "School software"}, {"connectivity", "Internet connection"}, {"power", "Power for devices"}, {"other", "Other"}}

type solution struct {
	ID, Vendor, VendorName, Region, Name, Kind, About string
	Price                                             int64
	Currency                                          string
	Priced                                            time.Time
	Warranty                                          int
	Power, Internet, Training                         string
	Active                                            bool
}

const solutionSQL = `SELECT s.id::text, s.vendor_id::text, v.name, v.region_id::text, s.name, s.kind, s.about, s.price, s.currency, s.priced_on, s.warranty_months, s.power, s.internet, s.training, s.active FROM edtech.solution s JOIN edtech.vendor v ON v.id = s.vendor_id WHERE `

func (c *call) theSolution(id string) (solution, error) {
	list, err := desk.Rows[solution](c.Call, solutionSQL+`s.id::text = $1`+c.lock("s"), orgstructure.LongID(id))
	if err != nil {
		return solution{}, err
	}
	if len(list) == 0 {
		return solution{}, closed()
	}
	return list[0], nil
}

func solutionForm(c *call) (*sheet, error) {
	x := solution{Active: true, Priced: c.Today()}
	f := &sheet{title: "Add a solution", submit: "Add"}
	var from vendor
	var err error
	if strings.HasPrefix(c.Path, Root+"/solutions/") {
		if x, err = c.theSolution(c.Args[0]); err != nil {
			return nil, err
		}
		f.title, f.submit = "Change the solution", "Save"
		from, err = c.theVendor(x.Vendor)
	} else {
		from, err = c.theVendor(c.Args[0])
		x.Vendor = from.ID
	}
	if err != nil {
		return nil, err
	}
	money, err := c.currencies(from.Countries...)
	if err != nil {
		return nil, err
	}
	state := "yes"
	if !x.Active {
		state = "no"
	}
	f.sub, f.about = from.Name, x
	f.in = []in{{name: "name", label: "Name", value: x.Name, must: true, long: 160}, {name: "kind", label: "Kind", kind: "select", value: x.Kind, must: true, pick: solutionKinds, blank: "Choose"},
		{name: "about", label: "What a school gets", kind: "textarea", value: x.About, must: true, long: 4000}, {name: "price", label: "Price", kind: "number", value: number(x.Price), must: true, least: 1},
		{name: "currency", label: "Currency", kind: "select", value: x.Currency, must: true, pick: money, blank: "Choose"}, {name: "priced_on", label: "Price given on", kind: "date", value: x.Priced.Format(time.DateOnly), must: true, past: true},
		{name: "warranty", label: "Warranty in months", kind: "number", value: strconv.Itoa(x.Warranty), must: true, most: 240}, {name: "power", label: "Power it needs", value: x.Power}, {name: "internet", label: "Internet it needs", value: x.Internet}, {name: "training", label: "Training that comes with it", value: x.Training},
		{name: "active", label: "Still sold", kind: "select", value: state, must: true, pick: desk.Choices{{"yes", "Yes"}, {"no", "No"}}}}
	return f, nil
}

func saveSolution(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(solution)
	id := x.ID
	args := []any{c.text("name"), c.text("kind"), c.text("about"), c.whole("price"), c.text("currency"), c.day("priced_on"), c.whole("warranty"), c.text("power"), c.text("internet"), c.text("training"), c.text("active") == "yes", c.Now}
	if id == "" {
		if _, err := c.One(`INSERT INTO edtech.solution (name, kind, about, price, currency, priced_on, warranty_months, power, internet, training, active, created_at, updated_at, vendor_id, created_by) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $12, $13::uuid, $14) RETURNING id::text`,
			append(args, x.Vendor, c.Person.UserID), &id); err != nil {
			return desk.Answer{}, err
		}
	} else if _, err := c.Exec(`UPDATE edtech.solution SET name = $1, kind = $2, about = $3, price = $4, currency = $5, priced_on = $6, warranty_months = $7, power = $8, internet = $9, training = $10, active = $11, updated_at = $12 WHERE id = $13::uuid`, append(args, id)...); err != nil {
		return desk.Answer{}, err
	}
	return done("Saved. Put it to a Country Director before schools are offered it.", Root+"/vendors/"+x.Vendor), c.Audit("edtech.solution_saved", "EdTechSolution", id, map[string]any{"name": c.text("name"), "price": c.whole("price"), "currency": c.text("currency"), "before": x.Price})
}

type offered struct {
	solution
	open desk.Choices
}

func offerSolution(c *call) (*sheet, error) {
	x, err := c.theSolution(c.Args[0])
	if err != nil {
		return nil, err
	}
	from, err := c.theVendor(x.Vendor)
	if err != nil {
		return nil, err
	}
	if !x.Active {
		return nil, desk.Refuse("This solution is no longer sold.")
	}
	asked, err := desk.Column[string](c.Call, `SELECT country_id::text FROM edtech.solution_country WHERE solution_id = $1::uuid AND status <> 'declined'`, x.ID)
	if err != nil {
		return nil, err
	}
	list := desk.Choices{}
	for _, id := range from.Countries {
		if p, ok := c.who.placeOf(id); ok && !slices.Contains(asked, id) {
			list = append(list, [2]string{id, p.Name})
		}
	}
	if len(list) == 0 {
		return nil, desk.Refuse("It has been put to every country this vendor serves.")
	}
	return &sheet{title: "Put to Country Directors", sub: x.Name, submit: "Send", about: offered{x, list}, above: []*desk.Item{desk.Line("Each decides for their own country. Until then its schools are not offered it.")},
		in: []in{{name: "countries", label: "Countries", kind: "checklist", must: true, pick: list}, {name: "note", label: "Why it suits their schools", kind: "textarea", must: true, long: 2000}}}, nil
}

func saveOffered(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(offered)
	for _, id := range c.Values.List("countries") {
		if _, err := c.Exec(`INSERT INTO edtech.solution_country (solution_id, country_id, note, proposed_by, proposed_at) VALUES ($1::uuid, $2::uuid, $3, $4, $5)
 ON CONFLICT (solution_id, country_id) DO UPDATE SET status = 'proposed', note = excluded.note, proposed_by = excluded.proposed_by, proposed_at = excluded.proposed_at, conflict = NULL, conflict_note = '', decided_by = NULL, decided_at = NULL`, x.ID, id, c.text("note"), c.Person.UserID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		if err := c.tell(office{roleCD, id}, x.Region, "vendors", x.Vendor, "EdTech solution to approve", x.Name+" from "+x.VendorName+". "+c.text("note"), "normal"); err != nil {
			return desk.Answer{}, err
		}
	}
	return done("Sent to the Country Directors.", Root+"/vendors/"+x.Vendor), c.Audit("edtech.solution_proposed", "EdTechSolution", x.ID, map[string]any{"countries": c.Values.List("countries")})
}

type decided struct {
	solution
	country, proposer string
}

func solutionAnswer(approve bool) func(*call) (*sheet, error) {
	return func(c *call) (*sheet, error) {
		x, err := c.theSolution(c.Args[0])
		if err != nil {
			return nil, err
		}
		country := orgstructure.LongID(c.Args[1])
		if !c.who.is(country, roleCD) {
			return nil, closed()
		}
		var note, by string
		found, err := c.One(`SELECT note, proposed_by FROM edtech.solution_country o WHERE solution_id = $1::uuid AND country_id = $2::uuid AND status = 'proposed'`+c.lock("o"), []any{x.ID, country}, &note, &by)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, desk.Refuse("This does not wait for your answer.")
		}
		f := &sheet{title: "Approve for the country", sub: x.Name + ", " + x.VendorName, submit: "Approve", about: decided{x, country, by}, above: []*desk.Item{desk.Facts("Price", regional.MoneyOf(x.Currency, x.Price), "Price given on", dayWords(x.Priced), "Warranty", regional.Plural(x.Warranty, "month", "months")), desk.Line(x.About), desk.Line(note)},
			in: []in{{name: "conflict", label: "Do you or your family have an interest in this vendor?", kind: "select", must: true, pick: desk.Choices{{"no", "No"}, {"yes", "Yes"}}, blank: "Choose"}, {name: "conflict_note", label: "If yes, what it is", kind: "textarea", long: 2000}, {name: "note", label: "Note", kind: "textarea", long: 2000}}}
		if !approve {
			f.title, f.submit = "Decline for the country", "Decline"
			f.in = []in{{name: "note", label: "Why", kind: "textarea", must: true, long: 2000}}
		}
		return f, nil
	}
}

func saveSolutionAnswer(approve bool) func(*call, *sheet) (desk.Answer, error) {
	return func(c *call, f *sheet) (desk.Answer, error) {
		x := f.about.(decided)
		status := "declined"
		var conflict *bool
		if approve {
			status = "approved"
			yes := c.text("conflict") == "yes"
			conflict = &yes
			if yes {
				// Someone with an interest does not decide: it goes back to
				// the Lead, who takes it to the RVP.
				if c.text("conflict_note") == "" {
					return desk.Answer{}, desk.Refuse("Say what the interest is.")
				}
				status = "declined"
			}
		}
		if _, err := c.Exec(`UPDATE edtech.solution_country SET status = $3, conflict = $4, conflict_note = $5, note = $6, decided_by = $7, decided_at = $8 WHERE solution_id = $1::uuid AND country_id = $2::uuid`,
			x.ID, x.country, status, conflict, c.text("conflict_note"), c.text("note"), c.Person.UserID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		body, message := x.Name+": "+status+". "+c.text("note"), upperFirst(status)+"."
		if approve && status == "declined" {
			body, message = x.Name+": not approved, because the Country Director declared an interest in the vendor.", "Not approved, because you declared an interest. The Regional EdTech Lead has been told."
		}
		c.says("vendors", x.Vendor, "EdTech solution "+status, body, "normal", x.proposer)
		return done(message, Root+"/vendors/"+x.Vendor), c.Audit("edtech.solution_"+status, "EdTechSolution", x.ID, map[string]any{"country": x.country, "conflict": c.text("conflict"), "note": c.text("note")})
	}
}

// Agreements.

type agreement struct {
	ID, Vendor, VendorName, Region, Title string
	Countries                             []string
	From, To                              time.Time
	Delivery, Repair                      int
	Terms, File, Status, EndNote          string
	Conflict                              bool
}

const agreementSQL = `SELECT a.id::text, a.vendor_id::text, v.name, v.region_id::text, a.title, a.countries::text[], a.starts_on, a.ends_on, a.delivery_days, a.repair_days, a.terms, a.file_name, a.status, a.end_note, a.conflict FROM edtech.agreement a JOIN edtech.vendor v ON v.id = a.vendor_id WHERE `

func (c *call) theAgreement(id string) (agreement, error) {
	list, err := desk.Rows[agreement](c.Call, agreementSQL+`a.id::text = $1`+c.lock("a"), orgstructure.LongID(id))
	if err != nil {
		return agreement{}, err
	}
	if len(list) == 0 || !c.who.May(list[0].Region, orgstructure.EdTechManage) {
		return agreement{}, closed()
	}
	if list[0].Status != "active" {
		return agreement{}, desk.Refuse("This agreement is already %s.", list[0].Status)
	}
	return list[0], nil
}

func agreementForm(c *call) (*sheet, error) {
	x := agreement{From: c.Today()}
	f := &sheet{title: "Add an agreement", submit: "Add"}
	vendorID := c.Args[0]
	if strings.HasPrefix(c.Path, Root+"/agreements/") {
		var err error
		if x, err = c.theAgreement(c.Args[0]); err != nil {
			return nil, err
		}
		x.From, x.To = x.To.AddDate(0, 0, 1), x.To.AddDate(1, 0, 0)
		vendorID = x.Vendor
		f.title, f.submit = "Renew the agreement", "Renew"
	}
	from, err := c.theVendor(vendorID)
	if err != nil {
		return nil, err
	}
	x.Vendor, x.VendorName = from.ID, from.Name
	r, _ := c.who.Structure.Region(from.Region)
	to := ""
	if !x.To.IsZero() {
		to = x.To.Format(time.DateOnly)
	}
	f.sub, f.about = from.Name, x
	f.in = []in{{name: "title", label: "Title", value: x.Title, must: true, long: 200}, {name: "countries", label: "Countries it covers", kind: "checklist", value: strings.Join(x.Countries, ","), must: true, pick: regionChoices(r)},
		{name: "from", label: "Starts", kind: "date", value: x.From.Format(time.DateOnly), must: true}, {name: "to", label: "Ends", kind: "date", value: to, must: true},
		{name: "delivery", label: "Days to deliver", kind: "number", value: number(int64(x.Delivery)), must: true, most: 1000}, {name: "repair", label: "Days to repair", kind: "number", value: number(int64(x.Repair)), must: true, most: 1000},
		{name: "terms", label: "Main terms", kind: "textarea", value: x.Terms, must: true, long: 6000},
		{name: "conflict", label: "Does anyone at Edify who worked on it have an interest in the vendor?", kind: "select", must: true, pick: desk.Choices{{"no", "No"}, {"yes", "Yes"}}, blank: "Choose"}, {name: "conflict_note", label: "If yes, who and what", kind: "textarea", long: 2000},
		{name: "file", label: "Signed agreement", kind: "file", must: true}}
	return f, nil
}

func saveAgreement(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(agreement)
	if c.day("to").Before(*c.day("from")) {
		return desk.Answer{}, desk.Refuse("It ends before it starts. Check the two days.")
	}
	if c.text("conflict") == "yes" && c.text("conflict_note") == "" {
		return desk.Answer{}, desk.Refuse("Say who has the interest and what it is.")
	}
	stored, name, err := c.keep("file")
	if err != nil {
		return desk.Answer{}, err
	}
	var id string
	if _, err := c.One(`INSERT INTO edtech.agreement (vendor_id, title, countries, starts_on, ends_on, delivery_days, repair_days, terms, conflict, conflict_note, file_name, stored_name, created_by, created_at) VALUES ($1::uuid, $2, $3::text[]::uuid[], $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14) RETURNING id::text`,
		[]any{x.Vendor, c.text("title"), c.Values.List("countries"), c.day("from"), c.day("to"), c.whole("delivery"), c.whole("repair"), c.text("terms"), c.text("conflict") == "yes", c.text("conflict_note"), name, stored, c.Person.UserID, c.Now}, &id); err != nil {
		return desk.Answer{}, err
	}
	if x.ID != "" {
		if _, err := c.Exec(`UPDATE edtech.agreement SET status = 'renewed' WHERE id = $1::uuid`, x.ID); err != nil {
			return desk.Answer{}, err
		}
	}
	return done("Saved.", Root+"/vendors/"+x.Vendor), c.Audit("edtech.agreement_saved", "EdTechAgreement", id, map[string]any{"vendor": x.Vendor, "renews": x.ID, "ends_on": iso(c.day("to")), "conflict": c.text("conflict")})
}

func agreementEnd(c *call) (*sheet, error) {
	x, err := c.theAgreement(c.Args[0])
	if err != nil {
		return nil, err
	}
	return &sheet{title: "End the agreement", sub: x.Title, submit: "End it", about: x, in: []in{{name: "note", label: "Why, and what happens to open orders and repairs", kind: "textarea", must: true, long: 2000}}}, nil
}

func saveAgreementEnd(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(agreement)
	if _, err := c.Exec(`UPDATE edtech.agreement SET status = 'ended', end_note = $2 WHERE id = $1::uuid`, x.ID, c.text("note")); err != nil {
		return desk.Answer{}, err
	}
	return done("Ended.", Root+"/vendors/"+x.Vendor), c.Audit("edtech.agreement_ended", "EdTechAgreement", x.ID, map[string]any{"note": c.text("note")})
}

// Ways to pay.

var offerWays = desk.Choices{{"loan", "School loan"}, {"instalments", "Instalments with the vendor"}, {"lease", "Lease"}, {"grant", "Grant"}, {"vendor_loan", "Loan to an EdTech vendor"}}

type wayToPay struct {
	ID, Country, Way, Provider, VendorName, Terms string
	Yearly                                        *string
	Months                                        *int
	Least, Most                                   *int64
	Currency                                      string
	Ends, Taken                                   *time.Time
	Active                                        bool
}

const offerSQL = `SELECT o.id::text, o.country_id::text, o.way, o.provider, COALESCE(v.name, ''), o.terms, o.yearly_cost::text, o.months, o.least, o.most, o.currency, o.ends_on, o.taken_on, o.active FROM edtech.offer o LEFT JOIN edtech.vendor v ON v.id = o.vendor_id WHERE `

func offerForm(c *call) (*sheet, error) {
	list := c.who.places(c.who.keepsFinancing)
	if len(list) == 0 {
		return nil, closed()
	}
	money, err := c.currencies(idsOf(list)...)
	if err != nil {
		return nil, err
	}
	vendors, err := c.Pairs(`SELECT id::text, name FROM edtech.vendor WHERE active AND countries && $1::text[]::uuid[] ORDER BY name`, idsOf(list))
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Add a way to pay", submit: "Add", about: list, in: []in{
		{name: "country", label: "Country", kind: "select", must: true, pick: countryChoices(list), blank: "Choose"}, {name: "way", label: "Kind", kind: "select", must: true, pick: offerWays, blank: "Choose"},
		{name: "provider", label: "Who offers it", must: true, long: 160}, {name: "vendor", label: "Vendor", kind: "select", pick: vendors, blank: "None", help: "For instalments with a vendor, or a loan to one."},
		{name: "terms", label: "Terms", kind: "textarea", must: true, long: 4000}, {name: "yearly", label: "Yearly cost in per cent", kind: "number", most: 1000, long: -1, help: "Interest and fees together."}, {name: "months", label: "Longest time to pay, in months", kind: "number", most: 600},
		{name: "least", label: "Smallest amount", kind: "number"}, {name: "most", label: "Largest amount", kind: "number"}, {name: "currency", label: "Currency", kind: "select", must: true, pick: money, blank: "Choose"},
		{name: "ends", label: "Offered until", kind: "date", ahead: true}}}, nil
}

func saveOffer(c *call, f *sheet) (desk.Answer, error) {
	p, ok := c.who.placeOf(c.text("country"))
	if !ok {
		return desk.Answer{}, closed()
	}
	if c.text("way") == "vendor_loan" && c.text("vendor") == "" {
		return desk.Answer{}, desk.Refuse("Choose the vendor the loan is for.")
	}
	if a, b := c.maybe("least"), c.maybe("most"); a != nil && b != nil && *a > *b {
		return desk.Answer{}, desk.Refuse("The smallest amount is larger than the largest.")
	}
	var yearly *string
	if y := c.text("yearly"); y != "" {
		yearly = &y
	}
	var id string
	if _, err := c.One(`INSERT INTO edtech.offer (region_id, country_id, way, provider, vendor_id, terms, yearly_cost, months, least, most, currency, ends_on, created_by, created_at) VALUES ($1::uuid, $2::uuid, $3, $4, NULLIF($5, '')::uuid, $6, $7::text::numeric, $8, $9, $10, $11, $12, $13, $14) RETURNING id::text`,
		[]any{p.Region.ID, p.ID, c.text("way"), c.text("provider"), c.text("vendor"), c.text("terms"), yearly, c.maybe("months"), c.maybe("least"), c.maybe("most"), c.text("currency"), c.day("ends"), c.Person.UserID, c.Now}, &id); err != nil {
		return desk.Answer{}, err
	}
	return done("Added.", Root+"/partners?tab=financing"), c.Audit("edtech.offer_added", "EdTechOffer", id, map[string]any{"way": c.text("way"), "provider": c.text("provider"), "country": p.ID})
}

func (c *call) theOffer() (wayToPay, error) {
	list, err := desk.Rows[wayToPay](c.Call, offerSQL+`o.id::text = $1`+c.lock("o"), orgstructure.LongID(c.Args[0]))
	if err != nil {
		return wayToPay{}, err
	}
	if len(list) == 0 || !c.who.keepsFinancing(list[0].Country) {
		return wayToPay{}, closed()
	}
	return list[0], nil
}

func offerClose(c *call) (*sheet, error) {
	x, err := c.theOffer()
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Close this way to pay", sub: x.Provider, submit: "Close", about: x, above: []*desk.Item{desk.Line("Schools are no longer shown it. Its record stays.")}}, nil
}

func saveOfferClose(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(wayToPay)
	if _, err := c.Exec(`UPDATE edtech.offer SET active = false WHERE id = $1::uuid`, x.ID); err != nil {
		return desk.Answer{}, err
	}
	return done("Closed.", Root+"/partners?tab=financing"), c.Audit("edtech.offer_closed", "EdTechOffer", x.ID, nil)
}

func offerTaken(c *call) (*sheet, error) {
	x, err := c.theOffer()
	if err != nil {
		return nil, err
	}
	if x.Way != "vendor_loan" || x.Taken != nil {
		return nil, desk.Refuse("Only an open loan to a vendor is recorded as taken.")
	}
	return &sheet{title: "Record the loan as taken", sub: x.VendorName, submit: "Save", about: x, above: []*desk.Item{desk.Line("It then counts towards lending to EdTech vendors.")}, in: []in{{name: "on", label: "Taken on", kind: "date", must: true, past: true}}}, nil
}

func saveOfferTaken(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(wayToPay)
	if _, err := c.Exec(`UPDATE edtech.offer SET taken_on = $2 WHERE id = $1::uuid`, x.ID, c.day("on")); err != nil {
		return desk.Answer{}, err
	}
	return done("Saved.", Root+"/partners?tab=financing"), c.Audit("edtech.vendor_loan_taken", "EdTechOffer", x.ID, map[string]any{"on": iso(c.day("on"))})
}

// The pages.

func (v *view) partners([]string) (*screensv1.GetPageResponse, error) {
	about := "Who supplies technology, on what terms, how schools pay and what each purchase came to."
	if v.anywhere(v.watches) {
		about = "What partners plan and have done in schools, who supplies technology, and how schools pay."
	}
	h := v.header("Partners and Financing", about)
	var blocks []*screensv1.PageBlock
	var pick *screensv1.PageSelection
	var err error
	switch v.tab {
	case plansTab:
		blocks, pick, err = v.partnerPlansTab(h)
	case "solutions":
		if blocks, err = v.solutionsTab(); err == nil {
			var more []*screensv1.PageBlock
			more, err = v.agreementsTab()
			blocks = append(blocks, more...)
		}
	case "financing":
		if v.anywhere(v.keepsFinancing) {
			h.Actions = append(h.Actions, desk.Button("Add a way to pay", Root+"/financing/new", true))
		}
		blocks, err = v.moneyTab()
	case "events":
		if v.anywhere(v.holdsEvents) {
			h.Actions = append(h.Actions, desk.Button("Plan an event", Root+"/events/new", !v.plans(v.home.ID)))
		}
		if v.plans(v.home.ID) {
			h.Actions = append(h.Actions, desk.Button("Plan an exhibition", Root+"/events/exhibition", true))
		}
		blocks, err = v.eventsTab()
	default:
		for _, r := range v.leading() {
			h.Actions = append(h.Actions, desk.Button("Add a vendor", Root+"/vendors/new?region="+r.ID, true))
		}
		blocks, err = v.vendorsTab()
	}
	if err != nil {
		return nil, err
	}
	h.Actions = append(h.Actions, v.download("partners"))
	if v.tab != plansTab {
		blocks = append([]*screensv1.PageBlock{v.filters()}, blocks...)
	}
	out := answer(h, blocks...)
	out.Selection = pick
	return out, nil
}

// moneyTab is what technology cost, then the loans, the purchases, the
// equipment they came to and the ways to pay, one open at a time. A download
// of one of them holds that one.
func (v *view) moneyTab() ([]*screensv1.PageBlock, error) {
	type part struct {
		key, label string
		build      func() ([]*screensv1.PageBlock, error)
	}
	parts := []part{{"loans", "EdTech loans", v.loansTab}}
	if v.tradesOnly() {
		parts = append(parts, part{"purchases", "Purchases", func() ([]*screensv1.PageBlock, error) {
			list, err := v.purchases(`p.country_id::text = ANY($1)`, v.ids())
			return []*screensv1.PageBlock{v.purchaseTable("Schools getting technology", "No school has recorded a need yet.", list)}, err
		}}, part{"equipment", "Equipment", v.equipmentTab})
	}
	parts = append(parts, part{"ways", "Ways to pay", v.waysTab})
	whole := regional.Whole(v.query)
	paid, err := v.paidTable()
	if err != nil {
		return nil, err
	}
	out := []*screensv1.PageBlock{}
	if v.part == "" || !whole {
		out = append(out, paid)
	}
	sections := &screensv1.PageSegments{}
	for i, p := range parts {
		if whole && v.part != "" && p.key != v.part {
			continue
		}
		blocks, err := p.build()
		if err != nil {
			return nil, err
		}
		if whole {
			// A workbook has a sheet for each table and no sections.
			out = append(out, blocks...)
			continue
		}
		sections.Segments = append(sections.Segments, &screensv1.PageSegment{Label: p.label, Active: p.key == v.part || v.part == "" && i == 0, Blocks: blocks})
	}
	if whole {
		return out, nil
	}
	return append(out, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Segments{Segments: sections}}), nil
}

func (v *view) vendorsTab() ([]*screensv1.PageBlock, error) {
	list, err := v.vendors(`v.countries && $1::text[]::uuid[] ORDER BY v.active DESC, v.name`, v.ids())
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		state, tone := "In use", "success"
		if !x.Active {
			state, tone = "Not in use", "neutral"
		}
		rows = append(rows, regional.RowOf(regional.Link(x.Name, Root+"/vendors/"+x.ID), regional.Cell(v.namesOf(x.Countries)), regional.Cell(regional.Count(x.Solutions)), regional.Cell(regional.Count(x.Agreements)), regional.Cell(x.rating()), regional.Badge(state, tone)))
	}
	return []*screensv1.PageBlock{regional.Table("Vendors", "No vendor yet.", cols("Vendor", "Countries", "#Solutions", "#Agreements", "Rating", "State"), rows)}, nil
}

func (v *view) vendor(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) != 1 {
		return nil, pagegate.ErrNotAvailable
	}
	list, err := v.vendors(`v.id::text = $1`, orgstructure.LongID(args[0]))
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || !slices.ContainsFunc(list[0].Countries, func(c string) bool { return v.trades(c) }) && !v.May(list[0].Region, orgstructure.EdTechManage) {
		return nil, pagegate.ErrNotAvailable
	}
	x := list[0]
	at := Root + "/vendors/" + x.ID
	h := &screensv1.PageHeader{Eyebrow: "Vendor", Title: x.Name, Description: x.About}
	leads := v.May(x.Region, orgstructure.EdTechManage)
	if leads {
		h.Actions = append(h.Actions, desk.Button("Change", at+"/edit", false), desk.Button("Add a solution", at+"/solutions/new", true), desk.Button("Add an agreement", at+"/agreements/new", false))
	}
	solutions, err := v.solutionTable(`s.vendor_id = $1::uuid ORDER BY s.active DESC, s.name`, x.ID)
	if err != nil {
		return nil, err
	}
	waiting, err := v.offeredTable(`o.solution_id IN (SELECT id FROM edtech.solution WHERE vendor_id = $1::uuid)`, x.ID)
	if err != nil {
		return nil, err
	}
	agreements, err := v.agreementTable(`a.vendor_id = $1::uuid ORDER BY a.ends_on DESC, a.id`, x.ID)
	if err != nil {
		return nil, err
	}
	bought, err := v.purchases(`s.vendor_id = $1::uuid AND p.country_id::text = ANY($2)`, x.ID, v.ids())
	if err != nil {
		return nil, err
	}
	ratings, err := v.ratingTable(x)
	if err != nil {
		return nil, err
	}
	now, err := v.openWith(x, leads)
	if err != nil {
		return nil, err
	}
	return answer(h, now, panel("About", "", facts("Countries", v.namesOf(x.Countries), "Contact", x.Contact, "Phone", x.Phone, "Email", x.Email, "Rating", x.rating())), solutions, waiting, agreements, ratings, v.purchaseTable("Schools buying from them", "No school yet.", bought)), nil
}

// openWith is what is open with a vendor: the repairs it was asked for, the
// oldest first, and its agreements that end within 90 days.
func (v *view) openWith(x vendor, leads bool) (*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, agreementSQL+`a.vendor_id = $1::uuid AND a.status = 'active' ORDER BY a.ends_on, a.id`, x.ID)
	if err != nil {
		return nil, fail("reading the vendor's agreements", err)
	}
	terms, err := pgx.CollectRows(rows, pgx.RowToStructByPos[agreement])
	if err != nil {
		return nil, fail("reading the vendor's agreements", err)
	}
	broken, err := v.faults(`f.vendor_id = $1::uuid AND f.status = 'vendor' AND f.country_id::text = ANY($2)`, x.ID, v.ids())
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(broken, func(a, b fault) int { return compareDays(a.Sent, b.Sent) })
	out := []*screensv1.PageRow{}
	for _, f := range broken {
		sent := f.Reported
		if f.Sent != nil {
			sent = *f.Sent
		}
		days := int(v.now.Sub(sent).Hours() / 24)
		standing := regional.Cell(regional.Plural(days, "day", "days") + " with the vendor")
		if i := slices.IndexFunc(terms, func(a agreement) bool { return slices.Contains(a.Countries, f.Country) }); i >= 0 {
			if late := days - terms[i].Repair; late > 0 {
				standing = regional.Badge(regional.Plural(late, "day", "days")+" later than agreed", "danger")
			} else {
				standing = regional.Cell(standing.Text + ", " + strconv.Itoa(terms[i].Repair) + " agreed")
			}
		}
		out = append(out, regional.RowOf(&screensv1.PageCell{Text: "Repair: " + short(f.What, 80), Strong: true}, regional.Link(f.SchoolName, schoolPage(f.School)), regional.Cell(regional.When(&sent)), standing))
	}
	for _, a := range terms {
		left := int(math.Ceil(a.To.Sub(v.today).Hours() / 24))
		if left > 90 {
			continue
		}
		standing := regional.Badge("Ends in "+regional.Plural(left, "day", "days"), "warning")
		if left < 0 {
			standing = regional.Badge("Past its end", "danger")
		}
		row := regional.RowOf(&screensv1.PageCell{Text: "Agreement: " + a.Title, Strong: true}, regional.Cell(v.namesOf(a.Countries)), regional.Cell(dayWords(a.To)), standing)
		if leads {
			desk.Act(row, desk.Button("Renew", Root+"/agreements/"+a.ID+"/renew", false))
		}
		out = append(out, row)
	}
	return regional.Table("Open now", "No repair is waiting and no agreement ends soon.", cols("What", "Where", "Day", "Standing"), out), nil
}

func (v *view) ratingTable(x vendor) (*screensv1.PageBlock, error) {
	if x.Rated < ratedFrom {
		return nil, nil
	}
	rows := []*screensv1.PageRow{}
	for _, p := range ratingParts {
		var mark float64
		if err := v.s.db.QueryRow(v.ctx, `SELECT avg(CASE $2 WHEN 'quality' THEN quality WHEN 'repairs' THEN repairs WHEN 'delivery' THEN delivery WHEN 'price' THEN price WHEN 'satisfaction' THEN satisfaction ELSE agreement END)::float8 FROM edtech.rating WHERE vendor_id = $1::uuid`, x.ID, p.key).Scan(&mark); err != nil {
			return nil, fail("reading the vendor's marks", err)
		}
		rows = append(rows, regional.RowOf(regional.Cell(p.label), regional.Cell(strconv.Itoa(p.weight)+"%"), regional.Cell(regional.Decimal(&mark))))
	}
	return regional.Table("How the rating is made", "", cols("What", "#Weight", "#Mean mark, of 5"), rows), nil
}

func (v *view) solutionsTab() ([]*screensv1.PageBlock, error) {
	waiting, err := v.offeredTable(`o.country_id::text = ANY($1) AND o.status = 'proposed'`, v.ids())
	if err != nil {
		return nil, err
	}
	t, err := v.solutionTable(`v.countries && $1::text[]::uuid[] ORDER BY s.active DESC, s.kind, s.name`, v.ids())
	return []*screensv1.PageBlock{waiting, t}, err
}

func (v *view) solutionTable(where string, args ...any) (*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, solutionSQL+where, args...)
	if err != nil {
		return nil, fail("reading the solutions", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[solution])
	if err != nil {
		return nil, fail("reading the solutions", err)
	}
	ids := []string{}
	for _, x := range list {
		ids = append(ids, x.ID)
	}
	approved := map[string][]string{}
	var id, country string
	got, err := v.s.db.Query(v.ctx, `SELECT solution_id::text, country_id::text FROM edtech.solution_country WHERE status = 'approved' AND solution_id::text = ANY($1)`, ids)
	if err != nil {
		return nil, fail("reading where the solutions are approved", err)
	}
	if _, err := pgx.ForEachRow(got, []any{&id, &country}, func() error { approved[id] = append(approved[id], country); return nil }); err != nil {
		return nil, fail("reading where the solutions are approved", err)
	}
	out := []*screensv1.PageRow{}
	for _, x := range list {
		day := regional.Cell(dayWords(x.Priced))
		if x.Priced.Before(v.today.AddDate(0, -6, 0)) {
			day = regional.Badge(dayWords(x.Priced)+", ask again", "warning")
		}
		row := regional.RowOf(&screensv1.PageCell{Text: x.Name, Strong: true}, regional.Link(x.VendorName, Root+"/vendors/"+x.Vendor), regional.Cell(solutionKinds.Label(x.Kind)), regional.Cell(regional.MoneyOf(x.Currency, x.Price)), day, regional.Cell(regional.Plural(x.Warranty, "month", "months")), regional.Cell(regional.OrNone(v.namesOf(approved[x.ID]))))
		if v.May(x.Region, orgstructure.EdTechManage) {
			desk.Act(row, desk.Menu("Change", Root+"/solutions/"+x.ID+"/edit"))
			if x.Active {
				desk.Act(row, desk.Menu("Put to Country Directors", Root+"/solutions/"+x.ID+"/offer"))
			}
		}
		out = append(out, row)
	}
	return regional.Paged("Solutions", "No solution yet.", cols("Solution", "Vendor", "Kind", "#Price", "Price given on", "Warranty", "Approved for"), out, v.query, "solutions_page"), nil
}

func (v *view) offeredTable(where string, args ...any) (*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, `SELECT o.solution_id::text, o.country_id::text, s.name, n.name, o.status, o.conflict, o.note, COALESCE(u.name, ''), COALESCE(o.decided_at, o.proposed_at), s.price, s.currency FROM edtech.solution_country o JOIN edtech.solution s ON s.id = o.solution_id JOIN edtech.vendor n ON n.id = s.vendor_id LEFT JOIN "user" u ON u.id = COALESCE(o.decided_by, o.proposed_by) WHERE `+where+` ORDER BY o.status = 'proposed' DESC, s.name, o.country_id`, args...)
	if err != nil {
		return nil, fail("reading the countries' decisions", err)
	}
	var id, country, name, from, status, note, by, currency string
	var conflict *bool
	var at time.Time
	var price int64
	out := []*screensv1.PageRow{}
	if _, err := pgx.ForEachRow(rows, []any{&id, &country, &name, &from, &status, &conflict, &note, &by, &at, &price, &currency}, func() error {
		if !v.trades(country) {
			return nil
		}
		tone, state := map[string]string{"proposed": "info", "approved": "success", "declined": "danger"}[status], upperFirst(status)
		if status == "proposed" {
			state = "With the Country Director"
		}
		interest := regional.None
		if conflict != nil {
			interest = map[bool]string{true: "Declared", false: "None"}[*conflict]
		}
		day := at
		row := regional.RowOf(&screensv1.PageCell{Text: name, Strong: true}, regional.Cell(from), regional.Cell(v.nameOfCountry(country)), regional.Cell(regional.MoneyOf(currency, price)), regional.Badge(state, tone), regional.Cell(interest), regional.Cell(by+", "+regional.When(&day)), regional.Cell(regional.OrNone(note)))
		if status == "proposed" && v.is(country, roleCD) {
			at := Root + "/solutions/" + id + "/countries/" + country
			desk.Act(row, desk.Menu("Approve", at+"/approve"), desk.Menu("Decline", at+"/decline"))
		}
		out = append(out, row)
		return nil
	}); err != nil {
		return nil, fail("reading the countries' decisions", err)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return regional.Table("Countries' decisions", "", cols("Solution", "Vendor", "Country", "#Price", "State", "Interest in the vendor", "By", "Note"), out), nil
}

func (v *view) agreementsTab() ([]*screensv1.PageBlock, error) {
	t, err := v.agreementTable(`a.countries && $1::text[]::uuid[] ORDER BY a.status = 'active' DESC, a.ends_on, a.id`, v.ids())
	return []*screensv1.PageBlock{t}, err
}

func (v *view) agreementTable(where string, args ...any) (*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, agreementSQL+where, args...)
	if err != nil {
		return nil, fail("reading the agreements", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[agreement])
	if err != nil {
		return nil, fail("reading the agreements", err)
	}
	out := []*screensv1.PageRow{}
	for _, x := range list {
		state, tone := "Active", "success"
		left := int(math.Ceil(x.To.Sub(v.today).Hours() / 24))
		switch {
		case x.Status == "renewed":
			state, tone = "Renewed", "neutral"
		case x.Status == "ended":
			state, tone = "Ended", "neutral"
		case left < 0:
			state, tone = "Past its end", "danger"
		case left <= 90:
			state, tone = "Ends in "+regional.Plural(left, "day", "days"), "warning"
		}
		doc := regional.Cell(regional.None)
		if x.File != "" {
			doc = &screensv1.PageCell{Text: x.File, Href: Root + "/files/agreement/" + x.ID}
		}
		row := regional.RowOf(&screensv1.PageCell{Text: x.Title, Strong: true}, regional.Link(x.VendorName, Root+"/vendors/"+x.Vendor), regional.Cell(v.namesOf(x.Countries)), regional.Cell(dayWords(x.From)+" to "+dayWords(x.To)), regional.Cell(strconv.Itoa(x.Delivery)), regional.Cell(strconv.Itoa(x.Repair)), regional.Badge(state, tone), doc)
		if x.Status == "active" && v.May(x.Region, orgstructure.EdTechManage) {
			desk.Act(row, desk.Menu("Renew", Root+"/agreements/"+x.ID+"/renew"), desk.Menu("End", Root+"/agreements/"+x.ID+"/end"))
		}
		out = append(out, row)
	}
	return regional.Table("Agreements", "No agreement yet.", cols("Agreement", "Vendor", "Countries", "Term", "#Days to deliver", "#Days to repair", "State", "Document"), out), nil
}

func (v *view) waysTab() ([]*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, offerSQL+`o.country_id::text = ANY($1) ORDER BY o.active DESC, o.way, o.provider, o.id`, v.ids())
	if err != nil {
		return nil, fail("reading the ways to pay", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[wayToPay])
	if err != nil {
		return nil, fail("reading the ways to pay", err)
	}
	out := []*screensv1.PageRow{}
	for _, x := range list {
		state, tone := "Open", "success"
		if x.Taken != nil {
			state, tone = "Taken on "+dayWords(*x.Taken), "info"
		} else if !x.Active || x.Ends != nil && x.Ends.Before(v.today) {
			state, tone = "Closed", "neutral"
		}
		yearly, months, amount := regional.None, regional.None, regional.None
		if x.Yearly != nil {
			yearly = strings.TrimSuffix(strings.TrimSuffix(*x.Yearly, "0"), ".0") + "%"
		}
		if x.Months != nil {
			months = strconv.Itoa(*x.Months)
		}
		if x.Least != nil || x.Most != nil {
			switch {
			case x.Least == nil:
				amount = "Up to " + regional.MoneyOf(x.Currency, *x.Most)
			case x.Most == nil:
				amount = "From " + regional.MoneyOf(x.Currency, *x.Least)
			default:
				amount = regional.MoneyOf(x.Currency, *x.Least) + " to " + regional.Big(*x.Most)
			}
		}
		row := regional.RowOf(&screensv1.PageCell{Text: x.Provider, Strong: true}, regional.Cell(offerWays.Label(x.Way)), regional.Cell(v.nameOfCountry(x.Country)), regional.Cell(yearly), regional.Cell(months), regional.Cell(amount), regional.Cell(x.Terms), regional.Badge(state, tone))
		if x.Active && x.Taken == nil && v.keepsFinancing(x.Country) {
			if x.Way == "vendor_loan" {
				desk.Act(row, desk.Menu("Record as taken", Root+"/financing/"+x.ID+"/taken"))
			}
			desk.Act(row, desk.Menu("Close", Root+"/financing/"+x.ID+"/close"))
		}
		out = append(out, row)
	}
	return []*screensv1.PageBlock{regional.Table("Ways to pay", "None recorded yet.", cols("Who offers it", "Kind", "Country", "#Yearly cost", "#Months", "Amount", "Terms", "State"), out)}, nil
}

// paidTable is what the year's technology was paid with: the EdTech loans
// beside the schools' own purchases. Each currency stays by itself.
func (v *view) paidTable() (*screensv1.PageBlock, error) {
	rows := []*screensv1.PageRow{}
	for _, p := range v.countries {
		m, err := v.s.region.EdTech(v.ctx, []orgstructure.Country{p.Country}, v.fy, v.today)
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
			by := m.Financed[currency]
			lent := m.Lent[currency] + by["loan"]
			cells, sum := []*screensv1.PageCell{regional.Cell(p.Name), regional.Cell(currency), regional.Cell(regional.Big(lent))}, lent
			for _, w := range payWays {
				if w[0] == "loan" {
					continue
				}
				cells = append(cells, regional.Cell(regional.Big(by[w[0]])))
				sum += by[w[0]]
			}
			rows = append(rows, regional.RowOf(append(cells, regional.Cell(regional.Big(sum)), regional.Cell(regional.Big(m.LentEver[currency])))...))
		}
	}
	t := regional.Table("Technology paid for this year", "No EdTech loan or confirmed purchase yet.", cols("Country", "Currency", "#EdTech loans", "#Instalments", "#Own money", "#Grants and projects", "#Together", "#EdTech loans, all years"), rows)
	t.GetTable().Footnote = "Loans count in the year they were paid out, and purchases once their delivery is confirmed. A purchase paid with one of these loans is counted once."
	return t, nil
}
