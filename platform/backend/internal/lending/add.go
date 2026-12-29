package lending

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btpages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loans/ledger"
)

const (
	addPath    = LoansPath + "/add"
	findPath   = LoansPath + "/find-school"
	schoolPick = "school"
	mostRows   = 120
)

// said turns a rule the database refused into words for the person.
func said(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "LN001" {
		return desk.Refuse("%s", pg.Message)
	}
	return err
}

// typed is an amount as people write it: 24,000,000.
func typed(raw, label string) (ledger.Money, error) {
	clean := strings.NewReplacer(",", "", " ", "", homecountry.Currency, "").Replace(raw)
	m, err := ledger.ParseMoney(clean)
	if err != nil || m <= 0 {
		return 0, desk.Refuse("%s has to be an amount above zero.", label)
	}
	return m, nil
}

func whole(raw, label string, least, most int) (int, error) {
	n, err := strconv.Atoi(strings.ReplaceAll(raw, ",", ""))
	if err != nil || n < least || n > most {
		return 0, desk.Refuse("%s has to be a whole number from %d to %s.", label, least, desk.Thousands(int64(most)))
	}
	return n, nil
}

// purpose is one thing a loan may be for, and what is counted of it.
type purpose struct {
	ID, Code, Label string
	EdTech          bool
}

var counted = []struct{ part, one, many string }{
	{"CLASSROOM", "classroom", "classrooms"}, {"DORMITORY", "dormitory", "dormitories"}, {"LAND", "acre of land", "acres of land"},
	{"VAN", "school van", "school vans"}, {"BUS", "school bus", "school buses"}, {"EDTECH", "computer or device", "computers or devices"},
	{"LAB", "laboratory", "laboratories"},
}

// output is "2 classrooms"; what cannot be counted keeps its own name.
func (p purpose) output(n int) string {
	for _, c := range counted {
		if strings.Contains(p.Code, c.part) {
			if n == 1 {
				return "1 " + c.one
			}
			return desk.Thousands(int64(n)) + " " + c.many
		}
	}
	return desk.Thousands(int64(n)) + " × " + p.Label
}

func purposes(c *desk.Call) ([]purpose, error) {
	return desk.Rows[purpose](c, `SELECT id, code, label, is_edtech FROM bt_loan_purpose WHERE active ORDER BY label`)
}

type member struct{ ID, Name, Officer string }

// mine are the lenders a person works for.
func mine(c *desk.Call) ([]member, error) {
	return desk.Rows[member](c, `SELECT m.id, m.name, COALESCE(b.officer_reference, '') FROM bt_mfi_membership b JOIN bt_mfi_organization m ON m.id = b.mfi_id
WHERE b.user_id = $1 AND b.active AND m.active AND m.deleted_at IS NULL ORDER BY m.name, m.id`, c.Person.UserID)
}

// facilities are the money from Edify a lender still has to lend.
func facilities(c *desk.Call, lender string) (desk.Choices, error) {
	type money struct{ ID, Name, Left string }
	list, err := desk.Rows[money](c, `SELECT f.id, f.name, GREATEST(gateway_loans_ledger.facility_available(f.id, 'original'), 0)::text
 FROM bt_funding_facility f WHERE f.mfi_id = $1 AND f.status = 'active' ORDER BY f.starts_on, f.id`, lender)
	out := desk.Choices{}
	for _, x := range list {
		left, err := ledger.ParseMoney(x.Left)
		if err != nil {
			return nil, err
		}
		if left > 0 {
			out = append(out, [2]string{x.ID, x.Name + " (" + amount(left) + " left to lend)"})
		}
	}
	return out, err
}

var frequencies = desk.Choices{{"termly", "Every school term"}, {"monthly", "Every month"}}

var methods = desk.Choices{{"none", "No interest"}, {"declining_balance", "On what is still owed"}, {"flat", "On the whole loan, each time"}}

var purposeUnits = "Classrooms, dormitories, acres, vehicles, computers or devices."

// Routes are the pages' forms.
func (s *Service) Routes() []desk.Route {
	lenders := []string{roleLender, roleOfficer}
	return []desk.Route{
		{Path: addPath, Gate: LoansPath, Roles: lenders, Drawer: s.addDrawer, Save: s.add},
		{Path: LoansPath + "/pay", Gate: LoansPath, Roles: lenders, Drawer: s.payDrawer, Save: s.pay},
		{Path: LoansPath + "/([^/]+)/payments/([^/]+)/reverse", Gate: LoansPath, Roles: []string{roleLender}, Denied: "Your organization's administrator reverses a payment.", Drawer: s.reverseDrawer, Save: s.reverse},
		{Path: LoansPath + "/([^/]+)/correct", Gate: LoansPath, Roles: lenders, Drawer: s.correctDrawer, Save: s.correct},
		{Path: LoansPath + "/([^/]+)/status", Gate: LoansPath, Roles: lenders, Drawer: s.statusDrawer, Save: s.setStatus},
		{Path: LoansPath + "/salesforce/confirm", Gate: LoansPath, Roles: []string{roleBTO}, Drawer: s.confirmDrawer, Save: s.confirm, Own: true},
		{Path: LoansPath + "/([^/]+)/send-back", Gate: LoansPath, Roles: []string{roleBTO}, Drawer: s.sendBackDrawer, Save: s.sendBack},
		{Path: LoansPath + "/([^/]+)/note", Gate: LoansPath, Roles: []string{roleBTO, roleLender, roleOfficer}, Drawer: s.noteDrawer, Save: s.note},
		{Path: LoansPath + "/([^/]+)/use-check", Open: true, Roles: []string{roleCCEO, rolePL, roleBTO}, Drawer: s.useDrawer, Save: s.recordUse},
		{Path: askPath, Open: true, Roles: []string{roleBTO, roleCD}, Drawer: s.askDrawer, Save: s.saveAsk},
		{Path: btpages.GovernmentPath + "/record", Open: true, Roles: []string{roleCCEO, rolePL, roleCD}, Drawer: s.recordDrawer, Save: s.record},
		{Path: btpages.GovernmentPath + "/confirm", Open: true, Roles: []string{roleIA}, Drawer: s.checkDrawer, Save: s.check},
		{Path: btpages.GovernmentPath + "/add", Open: true, Roles: []string{roleBTO, roleCD}, Drawer: s.requirementDrawer, Save: s.addRequirement},
		{Path: QuarterPath + "/write", Open: true, Roles: []string{roleBTO}, Drawer: s.writeDrawer, Save: s.write},
		{Path: QuarterPath + "/send", Open: true, Roles: []string{roleBTO}, Drawer: s.sendDrawer, Save: s.send},
		{Path: PartnersPath + "/([^/]+)/remind", Open: true, Roles: []string{roleBTO}, Drawer: s.remindLenderDrawer, Save: s.remindLender},
		{Path: PartnersPath + "/([^/]+)/people/add", Open: true, Roles: []string{roleBTO}, Drawer: s.joinDrawer, Save: s.join},
		{Path: PartnersPath + "/([^/]+)/people/([^/]+)/remove", Open: true, Roles: []string{roleBTO}, Drawer: s.leaveDrawer, Save: s.leave},
		{Path: PartnersPath + "/([^/]+)/money", Open: true, Roles: []string{roleBTO}, Drawer: s.moneyDrawer, Save: s.recordMoney},
		{Path: PartnersPath + "/money/([^/]+)/answer", Open: true, Roles: []string{roleLender}, Drawer: s.answerDrawer, Save: s.answerMoney},
	}
}

// Offer answers the school search of the Add loan form.
func (s *Service) Offer(d *desk.Desk) {
	d.Offer(findPath, LoansPath, func(c *desk.Call, words string) (desk.Choices, error) {
		if !c.May(permLoan) {
			return nil, desk.Refuse(desk.NoPage)
		}
		words = strings.TrimSpace(words)
		if len([]rune(words)) < 2 {
			return desk.Choices{}, nil
		}
		like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(words) + "%"
		return c.Pairs(`SELECT s.id, s.name || ' (' || COALESCE(s.school_id, '') || COALESCE(', ' || d.name, '') || ')' FROM school s LEFT JOIN district d ON d.id = s.district_id
WHERE s.deleted_at IS NULL AND (s.name ILIKE $1 OR s.school_id ILIKE $1) ORDER BY position(lower($2) IN lower(s.name)), s.name LIMIT 25`, like, words)
	})
}

func hint(item *desk.Item, help string) *desk.Item {
	item.GetField().Help = help
	return item
}

func capped(item *desk.Item, on time.Time) *desk.Item {
	item.GetField().MaxDate = on.Format(time.DateOnly)
	return item
}

func (s *Service) addDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	work, err := mine(c)
	if err != nil {
		return nil, err
	}
	if len(work) == 0 {
		return nil, desk.Refuse("Your account is not joined to a lender yet. Ask Business Transformation at Edify to add you.")
	}
	uses, err := purposes(c)
	if err != nil {
		return nil, err
	}
	for_ := desk.Choices{}
	for _, u := range uses {
		for_ = append(for_, [2]string{u.ID, u.Label})
	}
	now := today(c.Now)
	items := []*desk.Item{desk.Heading("School")}
	schools := desk.Choices{}
	school, reference, granted, wanted := c.Query.Get("school"), "", "", ""
	waiting := Loan{}
	if id := c.Query.Get("loan"); id != "" {
		found := false
		if waiting, found, err = s.within(c, id); err != nil {
			return nil, err
		} else if !found || waiting.Status != processing {
			return nil, desk.Refuse("This loan is not waiting to be paid out.")
		}
		school, reference = waiting.SchoolPK, waiting.Ref
		if waiting.Approved > 0 {
			granted = desk.Thousands(waiting.Approved.Whole())
		}
		if _, err := c.One(`SELECT purpose_id FROM bt_mfi_loan WHERE id = $1`, []any{id}, &wanted); err != nil {
			return nil, err
		}
	}
	if id := school; id != "" {
		if schools, err = c.Pairs(`SELECT id, name || ' (' || COALESCE(school_id, '') || ')' FROM school WHERE id = $1 AND deleted_at IS NULL`, id); err != nil {
			return nil, err
		}
	}
	if waiting.ID == "" {
		items = append(items, desk.Field(&desk.F{Name: "q", Label: "Find the school", Kind: "search", Placeholder: "School name or ID", ReloadsPath: findPath, ReloadsTarget: schoolPick}))
	}
	items = append(items, desk.Select(schoolPick, "School", school, true, schools.Options("Type a name above, then choose")),
		desk.Input("number", "learners", "Learners at the school now", "", true))
	if len(work) > 1 {
		names := desk.Choices{}
		for _, m := range work {
			names = append(names, [2]string{m.ID, m.Name})
		}
		items = append(items, desk.Select("lender", "Lender", work[0].ID, true, names.Options("")))
	}
	items = append(items, desk.Heading("Loan"),
		desk.Input("text", "reference", "Your loan number", reference, true),
		desk.Input("money", "amount", "Amount paid out ("+homecountry.Currency+")", granted, true),
		capped(desk.Day("paid_on", "Paid out on", "", true, ""), now),
		desk.Heading("What it is for"),
		desk.Select("purpose", "Purpose", wanted, true, for_.Options("Choose")),
		hint(desk.Input("number", "count", "How many", "", true), purposeUnits),
		desk.Select("purpose2", "Second purpose, if there is one", "", false, for_.Options("None")),
		desk.Input("number", "count2", "How many of the second", "", false),
		desk.Input("money", "amount2", "Amount for the second ("+homecountry.Currency+")", "", false),
		desk.Heading("How it is paid back"),
		desk.Input("number", "payments", "Number of payments", "", true),
		desk.Select("frequency", "How often", "termly", true, frequencies.Options("")),
		desk.Day("first_payment", "First payment on", "", true, ""),
		desk.Select("method", "Interest", "declining_balance", true, methods.Options("")),
		&desk.Item{Kind: &screensv1.DrawerItem_Field{Field: &desk.F{Name: "rate", Label: "Interest for each payment period (%)", Kind: "money", Placeholder: "For example 3",
			Help: "The rate for one term, or for one month when payments are monthly.", ShowWhen: []*screensv1.DrawerCondition{{Field: "method", Values: []string{"declining_balance", "flat"}}}}}})
	from, err := facilities(c, work[0].ID)
	if err != nil {
		return nil, err
	}
	if len(from) > 0 && len(work) == 1 {
		items = append(items, desk.Select("money", "Whose money it is", from[0][0], false, append(desk.Choices{}, append(from, [2]string{"own", "Our own money"})...).Options("")))
	}
	if waiting.ID != "" {
		return desk.Form("Record payout", waiting.School+", "+waiting.Ref, "Save payout", items...), nil
	}
	return desk.Form("Add loan", "For a loan you have already paid out. The payment dates and balances are worked out for you.", "Save loan", items...), nil
}

var referenceText = regexp.MustCompile(`^[^\s].{0,126}[^\s]$|^[^\s]$`)

// dueDates are the payment dates: the same day of the month, or the last one
// of a shorter month.
func dueDates(first time.Time, count, months int) []time.Time {
	out := make([]time.Time, count)
	for i := range out {
		month := time.Date(first.Year(), first.Month()+time.Month(i*months), 1, 0, 0, 0, 0, time.UTC)
		last := month.AddDate(0, 1, -1).Day()
		out[i] = time.Date(month.Year(), month.Month(), min(first.Day(), last), 0, 0, 0, 0, time.UTC)
	}
	return out
}

// planned reads the form's purposes and shares the amount between them.
func planned(c *desk.Call, uses []purpose, total ledger.Money) ([]map[string]any, error) {
	find := func(id string) (purpose, bool) {
		i := slices.IndexFunc(uses, func(u purpose) bool { return u.ID == id })
		if i < 0 {
			return purpose{}, false
		}
		return uses[i], true
	}
	first, ok := find(c.Values.Text("purpose"))
	if !ok {
		return nil, desk.Refuse("Choose what the loan is for.")
	}
	n, err := whole(c.Values.Text("count"), "How many", 1, 100000)
	if err != nil {
		return nil, err
	}
	second, has := find(c.Values.Text("purpose2"))
	if !has {
		if c.Values.Text("count2") != "" || c.Values.Text("amount2") != "" {
			return nil, desk.Refuse("Choose the second purpose, or clear its number and amount.")
		}
		return []map[string]any{{"purpose_id": first.ID, "amount": total.String(), "intended_output": first.output(n)}}, nil
	}
	if second.ID == first.ID {
		return nil, desk.Refuse("The two purposes are the same. Give one with the whole number.")
	}
	m, err := whole(c.Values.Text("count2"), "How many of the second", 1, 100000)
	if err != nil {
		return nil, err
	}
	part, err := typed(c.Values.Text("amount2"), "The amount for the second purpose")
	if err != nil {
		return nil, err
	}
	if part >= total {
		return nil, desk.Refuse("The amount for the second purpose has to be less than the whole loan.")
	}
	return []map[string]any{{"purpose_id": first.ID, "amount": (total - part).String(), "intended_output": first.output(n)},
		{"purpose_id": second.ID, "amount": part.String(), "intended_output": second.output(m)}}, nil
}

func rows(schedule []ledger.Installment) []map[string]any {
	out := make([]map[string]any, len(schedule))
	for i, x := range schedule {
		out[i] = map[string]any{"number": x.Number, "due_date": x.DueDate.Format(time.DateOnly), "principal": x.Principal.String(), "interest": x.Interest.String(), "fee": x.Fee.String()}
	}
	return out
}

func (s *Service) add(c *desk.Call) (desk.Answer, error) {
	v := c.Values
	work, err := mine(c)
	if err != nil {
		return desk.Answer{}, err
	}
	at := 0
	if v.Text("lender") != "" {
		at = slices.IndexFunc(work, func(m member) bool { return m.ID == v.Text("lender") })
	}
	if at < 0 || len(work) == 0 || !c.May(permLoan) {
		return desk.Answer{}, desk.Refuse(desk.NoPage)
	}
	lender := work[at]
	total, err := typed(v.Text("amount"), "The amount")
	if err != nil {
		return desk.Answer{}, err
	}
	if total%100 != 0 {
		return desk.Answer{}, desk.Refuse("Give the amount in whole %s.", homecountry.Currency)
	}
	paid, ok := desk.ISODay(v.Text("paid_on"))
	if !ok || paid.After(today(c.Now)) {
		return desk.Answer{}, desk.Refuse("Give the day the loan was paid out. It cannot be in the future.")
	}
	first, ok := desk.ISODay(v.Text("first_payment"))
	if !ok || !first.After(paid) {
		return desk.Answer{}, desk.Refuse("The first payment comes after the loan was paid out.")
	}
	learners, err := whole(v.Text("learners"), "Learners at the school", 1, 100000)
	if err != nil {
		return desk.Answer{}, err
	}
	count, err := whole(v.Text("payments"), "Number of payments", 1, mostRows)
	if err != nil {
		return desk.Answer{}, err
	}
	reference := v.Text("reference")
	if !referenceText.MatchString(reference) {
		return desk.Answer{}, desk.Refuse("Give your loan number.")
	}
	if !frequencies.Has(v.Text("frequency")) || !methods.Has(v.Text("method")) {
		return desk.Answer{}, desk.Refuse("Choose how often it is paid and the interest.")
	}
	months := 1
	if v.Text("frequency") == "termly" {
		months = 4
	}
	terms := ledger.Terms{Principal: total, Method: ledger.Method(v.Text("method")), DueDates: dueDates(first, count, months)}
	if terms.Method != ledger.MethodNone {
		if terms.Rate, err = ledger.ParseRate(strings.TrimSuffix(v.Text("rate"), "%")); err != nil || terms.Rate.PPM <= 0 || terms.Rate.PPM > 1_000_000 {
			return desk.Answer{}, desk.Refuse("Give the interest for each payment period, such as 3, or choose No interest.")
		}
	}
	schedule, err := ledger.BuildSchedule(terms)
	if err != nil {
		return desk.Answer{}, desk.Refuse("These terms do not make a payment plan. Check the amount and the number of payments.")
	}
	uses, err := purposes(c)
	if err != nil {
		return desk.Answer{}, err
	}
	what, err := planned(c, uses, total)
	if err != nil {
		return desk.Answer{}, err
	}
	facility := v.Text("money")
	if facility == "own" {
		facility = ""
	}
	if facility != "" {
		if from, err := facilities(c, lender.ID); err != nil {
			return desk.Answer{}, err
		} else if !from.Has(facility) {
			return desk.Answer{}, desk.Refuse("That money from Edify has nothing left to lend. Choose your own money.")
		}
	}
	var school string
	if found, err := c.One(`SELECT name FROM school WHERE id = $1 AND deleted_at IS NULL`, []any{v.Text(schoolPick)}, &school); err != nil {
		return desk.Answer{}, err
	} else if !found {
		return desk.Answer{}, desk.Refuse("Find the school by name, then choose it from the list.")
	}
	body, err := json.Marshal(map[string]any{"loan_id": c.Query.Get("loan"), "mfi_id": lender.ID, "school_id": v.Text(schoolPick), "reference": reference, "officer": lender.Officer, "facility_id": facility,
		"amount": total.String(), "approved_on": paid.Format(time.DateOnly), "paid_on": paid.Format(time.DateOnly), "term_months": count * months, "frequency": v.Text("frequency"),
		"installment": schedule[0].Total().String(), "currency": homecountry.Currency, "zone": homecountry.ZoneName, "learners": learners, "purposes": what, "schedule": rows(schedule)})
	if err != nil {
		return desk.Answer{}, err
	}
	var id string
	if _, err := c.One(`SELECT gateway_loans_ledger.add_loan($1::jsonb, $2)`, []any{string(body), c.Person.UserID}, &id); err != nil {
		return desk.Answer{}, said(err)
	}
	if err := c.Audit("bt.loan.added", "MfiLoan", id, map[string]any{"mfi_id": lender.ID, "school_id": v.Text(schoolPick), "amount": total.String(), "reference": reference}); err != nil {
		return desk.Answer{}, err
	}
	officers, err := c.Holders(roleBTO, "")
	if err != nil {
		return desk.Answer{}, err
	}
	c.Tells(desk.Notice{Event: "bt.loan.submitted", Category: "business_transformation", Priority: "medium", Kind: "MfiLoan", ID: id,
		Title: "New loan waits for its Salesforce number", Body: school + ", " + lender.Name + "."}, officers...)
	last := schedule[len(schedule)-1]
	return desk.Answer{Message: fmt.Sprintf("Loan %s saved. %s, the first of %s on %s, the last on %s.", reference, plural(count, "payment", "payments"),
		amount(schedule[0].Total()), schedule[0].DueDate.Format("2 Jan 2006"), last.DueDate.Format("2 Jan 2006")), Redirect: LoansPath + "/" + id}, nil
}
