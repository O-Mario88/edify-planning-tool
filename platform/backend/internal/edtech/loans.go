package edtech

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// A school's EdTech loan and what was bought with it
// (docs/migration/198-edtech-equipment-and-results.md). The lender, or the
// Business Transformation Officer for it, says what is planned before the
// money is paid out and what was bought after. Each kind is a School Evidence
// record of its own with the loan on it, which Impact Assessment confirms.
// Repayment is not shown here: it stays with those who see it today.

const loansPage = Root + "/loans"

func loanPage(id string) string { return loansPage + "/" + id }

func loanForms() []act {
	at := `/loans/` + key
	return []act{
		{at + "/plan", loanPlanForm, saveLoanPlan},
		{at + "/report", loanReportForm, saveLoanReport},
		{at + "/items/" + key + "/correct", loanItemForm, saveLoanItem},
	}
}

type loan struct {
	ID, School, SchoolName, SchoolCode, Country, Lender, Purpose, Reference, Status, Currency string
	Amount                                                                                    *int64
	PaidOn                                                                                    *time.Time
	// Planned, Reported and Confirmed are numbers of items; Lines the kinds
	// reported.
	Planned, Reported, Confirmed, Returned, Lines int
	// InUse is what the last confirmed visit found in use, nil when no
	// visit counted the loan's items.
	InUse *int
	// Others are the school's other EdTech loans with items: a visit counts
	// a school's loans together.
	Others int
	// Hours is the weekly use the last confirmed check of its items found,
	// where no visit counted them since.
	Hours *float64
}

func (l loan) paid() bool { return l.PaidOn != nil }

func (l loan) amount() string {
	if l.Amount == nil {
		return regional.None
	}
	return regional.MoneyOf(l.Currency, *l.Amount)
}

func (l loan) inUse() string {
	if l.Hours == nil && l.InUse != nil && *l.InUse > 0 && l.Others > 0 {
		return regional.Count(*l.InUse) + ", all its loans together"
	}
	return regional.Use(l.Hours, l.InUse)
}

// state is how far the loan's items are.
func (l loan) state() (string, string) {
	switch {
	case !l.paid():
		return "Not paid out yet", "neutral"
	case l.Returned > 0:
		return "Returned to correct", "danger"
	case l.Reported == 0:
		return "Not reported", "warning"
	case l.Confirmed < l.Reported:
		return "Waiting for Impact Assessment", "info"
	}
	return "Confirmed", "success"
}

// isPaid is the SQL of a loan l whose money the school has had.
const isPaid = `l.disbursement_date IS NOT NULL AND l.status IN ('disbursed', 'active', 'repaid', 'defaulted')`

var loanSQL = `WITH ` + regional.PlacedSchools + `
SELECT l.id, s.id, s.name, s.school_id, p.country, m.name, u.label, l.external_loan_reference, l.status, l.currency, round(COALESCE(l.disbursed_amount, l.approved_amount, l.requested_amount))::bigint, CASE WHEN ` + isPaid + ` THEN l.disbursement_date END,
 COALESCE((SELECT sum(i.planned) FROM edtech.loan_item i WHERE i.loan_id = l.id), 0)::int, COALESCE(d.said, 0)::int, COALESCE(d.sure, 0)::int, COALESCE(d.back, 0)::int, COALESCE(d.lines, 0)::int, v.in_use::int,
 (SELECT count(DISTINCT o.loan_id) FROM impact_edtech_deployment o WHERE o.school_id = s.id AND o.loan_id <> l.id AND o.deleted_at IS NULL AND o.verification_status = 'confirmed')::int, ` + regional.LastUse("d.loan_id = l.id", "COALESCE(v.day, '-infinity'::date)") + `
FROM bt_mfi_loan l JOIN bt_loan_purpose u ON u.id = l.purpose_id AND u.is_edtech JOIN placed p ON p.id = l.school_id JOIN school s ON s.id = p.id JOIN bt_mfi_organization m ON m.id = l.mfi_id
LEFT JOIN LATERAL (SELECT sum(x.quantity) FILTER (WHERE x.verification_status <> 'returned') AS said, sum(x.quantity) FILTER (WHERE x.verification_status = 'confirmed') AS sure, count(*) FILTER (WHERE x.verification_status = 'returned') AS back,
  count(DISTINCT x.asset_type) FILTER (WHERE x.verification_status <> 'returned') AS lines FROM impact_edtech_deployment x WHERE x.loan_id = l.id AND x.deleted_at IS NULL) d ON true
LEFT JOIN LATERAL (SELECT sum(r.in_use) AS in_use, max(COALESCE(b.actual_delivery_date, r.sent_at::date)) AS day FROM edtech.device_report r JOIN activity b ON b.id = r.activity_id WHERE COALESCE(d.sure, 0) > 0 AND (r.on_loan OR r.kind = 'none') AND r.activity_id = (SELECT x.activity_id FROM edtech.device_report x JOIN activity a ON a.id = x.activity_id AND a.deleted_at IS NULL
   WHERE x.school_id = s.id AND x.status = 'confirmed' ORDER BY COALESCE(a.actual_delivery_date, x.sent_at::date) DESC, x.activity_id DESC LIMIT 1)) v ON true
WHERE l.deleted_at IS NULL AND l.status <> 'canceled' AND `

func readLoans(ctx context.Context, q orgstructure.Querier, countries []string, where string, args ...any) ([]loan, error) {
	return rowsOf[loan](ctx, q, "reading the EdTech loans", loanSQL+where+` ORDER BY l.disbursement_date DESC NULLS FIRST, l.id`, append([]any{countries}, args...)...)
}

// lent is whether the loan is one the person reads and reports on as its
// lender, as the Loans page decides it.
func (r *reader) lent(ctx context.Context, id string, now time.Time) (bool, error) {
	if !btportfolio.MfiUser(r.p.ActiveRole) || !btportfolio.Holds(r.p, "businessTransformation.loan.write") {
		return false, nil
	}
	return r.seesLoan(ctx, id, now)
}

// seesLoan is whether the Loans page shows the person the loan.
func (r *reader) seesLoan(ctx context.Context, id string, now time.Time) (bool, error) {
	if r.p.InActingAppointment || !btportfolio.Opens(r.p.ActiveRole, "/loans") {
		return false, nil
	}
	args := &btportfolio.Args{}
	where, err := btportfolio.LoansWhere(ctx, r.q, r.p, now, args)
	if err != nil {
		return false, err
	}
	var in bool
	err = r.q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM bt_mfi_loan l JOIN school s ON s.id = l.school_id WHERE `+where+` AND l.id = `+args.Add(id)+`)`, *args...).Scan(&in)
	if err != nil {
		return false, fail("reading whose loan it is", err)
	}
	return in, nil
}

// everywhere are the countries of every region.
func (r *reader) everywhere() []string { return idsOf(r.places(func(string) bool { return true })) }

// loanOf is an EdTech loan and what the person may do about it: read it, and
// say what is bought with it.
func (r *reader) loanOf(ctx context.Context, id string, now time.Time) (l loan, reads, reports bool, err error) {
	list, err := readLoans(ctx, r.q, r.everywhere(), `l.id = $2`, id)
	if err != nil || len(list) == 0 {
		return l, false, false, err
	}
	l = list[0]
	lent, err := r.lent(ctx, id, now)
	if err != nil {
		return l, false, false, err
	}
	reports = lent || r.lends(l.Country)
	reads = reports || r.trades(l.Country)
	if !reads {
		// Whoever has the loan on the Loans page reads what it bought.
		reads, err = r.seesLoan(ctx, id, now)
	}
	return l, reads, reports, err
}

// reportable is the loan a form is about, for the person who reports on it.
func (c *call) reportable() (loan, error) {
	l, _, reports, err := c.who.loanOf(c, c.Args[0], c.Now)
	if err != nil {
		return l, err
	}
	if !reports || c.Person.InActingAppointment {
		return l, closed()
	}
	return l, nil
}

// ── What is planned ─────────────────────────────────────────────────────────

// kindGroups are the kinds as a form lists them.
func kindGroups() []struct {
	title string
	kinds desk.Choices
} {
	devices, rest := desk.Choices{}, desk.Choices{}
	for _, k := range assets {
		if regional.Device(k[0]) {
			devices = append(devices, k)
		} else {
			rest = append(rest, k)
		}
	}
	return []struct {
		title string
		kinds desk.Choices
	}{{"Devices", devices}, {"Other equipment, software and rooms", rest}}
}

func itemFields(values map[string]int) []in {
	out := []in{}
	for _, g := range kindGroups() {
		out = append(out, in{kind: headingLine, label: g.title})
		for _, k := range g.kinds {
			out = append(out, in{name: "n_" + k[0], label: k[1], kind: "number", most: 100000, value: number(int64(values[k[0]]))})
		}
	}
	return out
}

// items are the kinds that were given a number, in the form's order.
func (c *call) items() []device {
	out := []device{}
	for _, k := range assets {
		if n := c.whole("n_" + k[0]); n > 0 {
			out = append(out, device{Kind: k[0], Found: int(n)})
		}
	}
	return out
}

func plannedItems(ctx context.Context, q orgstructure.Querier, id string) (map[string]int, error) {
	list, err := rowsOf[struct {
		Kind string
		N    int
	}](ctx, q, "reading what the loan is for", `SELECT kind, planned FROM edtech.loan_item WHERE loan_id = $1 AND planned > 0`, id)
	out := map[string]int{}
	for _, x := range list {
		out[x.Kind] = x.N
	}
	return out, err
}

func loanPlanForm(c *call) (*sheet, error) {
	l, err := c.reportable()
	if err != nil {
		return nil, err
	}
	if l.paid() {
		return nil, desk.Refuse("This loan was paid out on %s. Report what was bought instead.", dayWords(*l.PaidOn))
	}
	planned, err := plannedItems(c, c.Q, l.ID)
	if err != nil {
		return nil, err
	}
	return &sheet{title: "What the loan will buy", sub: l.SchoolName, submit: "Save the items", about: l, above: []*desk.Item{desk.Line("Leave a kind empty when the loan does not pay for it. After the loan is paid out you report what was bought.")}, in: itemFields(planned)}, nil
}

func saveLoanPlan(c *call, f *sheet) (desk.Answer, error) {
	l := f.about.(loan)
	list := c.items()
	if len(list) == 0 {
		return desk.Answer{}, desk.Refuse("Give the number of at least one kind.")
	}
	if _, err := c.Exec(`UPDATE edtech.loan_item SET planned = 0, planned_by = $2, planned_at = $3 WHERE loan_id = $1`, l.ID, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	for _, d := range list {
		if _, err := c.Exec(`INSERT INTO edtech.loan_item (loan_id, kind, planned, planned_by, planned_at) VALUES ($1, $2, $3, $4, $5) ON CONFLICT (loan_id, kind) DO UPDATE SET planned = excluded.planned, planned_by = excluded.planned_by, planned_at = excluded.planned_at`,
			l.ID, d.Kind, d.Found, c.Person.UserID, c.Now); err != nil {
			return desk.Answer{}, err
		}
	}
	return done("Saved.", loanPage(l.ID)), c.Audit("edtech.loan_planned", "MfiLoan", l.ID, map[string]any{"school": l.School, "kinds": len(list)})
}

// ── What was bought ─────────────────────────────────────────────────────────

// bought is one of the loan's records.
type bought struct {
	ID, Kind                     string
	N                            int
	On                           time.Time
	Reference, Note, Status, Why string
	Recorder, Who                string
}

func boughtWith(ctx context.Context, q orgstructure.Querier, id string) ([]bought, error) {
	return rowsOf[bought](ctx, q, "reading what the loan bought", `SELECT d.id, d.asset_type, d.quantity, d.deployed_on, d.evidence_reference, d.notes, d.verification_status, d.return_reason, d.recorded_by_user_id, COALESCE(u.name, '') FROM impact_edtech_deployment d LEFT JOIN "user" u ON u.id = d.recorded_by_user_id WHERE d.loan_id = $1 AND d.deleted_at IS NULL ORDER BY d.deployed_on, d.created_at, d.asset_type, d.id`, id)
}

func (b bought) says() string { return itemsOf(b.N, b.Kind) }

func loanReportForm(c *call) (*sheet, error) {
	l, err := c.reportable()
	if err != nil {
		return nil, err
	}
	if !l.paid() {
		return nil, desk.Refuse("This loan has not been paid out yet. Say what it will buy, and report what was bought after.")
	}
	planned, err := plannedItems(c, c.Q, l.ID)
	if err != nil {
		return nil, err
	}
	before, err := boughtWith(c, c.Q, l.ID)
	if err != nil {
		return nil, err
	}
	above := []*desk.Item{desk.Facts("Lender", l.Lender, "Amount", l.amount(), "Paid out", dayWords(*l.PaidOn)), desk.Line(confirmLine)}
	if len(before) > 0 {
		had := []string{}
		for _, b := range before {
			had = append(had, b.says())
			planned[b.Kind] = 0
		}
		above = append(above, desk.Note("On record already: "+strings.Join(had, ", ")+". Add only what is new.", "info"))
	} else if len(planned) > 0 {
		above = append(above, desk.Line("The numbers start from what was planned. Change them to what was bought."))
	}
	return &sheet{title: "What the loan bought", sub: l.SchoolName, submit: "Send to Impact Assessment", about: l, above: above, in: slices.Concat([]in{{name: "on", label: "Delivered on", kind: "date", must: true, past: true, value: c.Today().Format(time.DateOnly)}}, itemFields(planned), []in{
		{kind: headingLine, label: "Evidence"},
		{name: "reference", label: "Invoice, delivery note or serial numbers", must: true, long: 512},
		{name: "file", label: "Invoice or delivery note", kind: "file", help: "Optional."},
		{name: "note", label: "Notes", kind: "textarea", long: 4000}})}, nil
}

func saveLoanReport(c *call, f *sheet) (desk.Answer, error) {
	l := f.about.(loan)
	list, on := c.items(), *c.day("on")
	switch {
	case len(list) == 0:
		return desk.Answer{}, desk.Refuse("Give the number of at least one kind.")
	case on.Before(*l.PaidOn):
		return desk.Answer{}, desk.Refuse("The loan was paid out on %s. What it bought was delivered on that day or later.", dayWords(*l.PaidOn))
	}
	s, found, err := readSchool(c, c.Q, l.School)
	if err != nil {
		return desk.Answer{}, err
	}
	if !found {
		return desk.Answer{}, closed()
	}
	before, err := boughtWith(c, c.Q, l.ID)
	if err != nil {
		return desk.Answer{}, err
	}
	ids, says := []string{}, []string{}
	for _, d := range list {
		if slices.ContainsFunc(before, func(b bought) bool { return b.Kind == d.Kind && b.N == d.Found && b.On.Equal(on) }) {
			return desk.Answer{}, desk.Refuse("%s: the same number from the same day is on record already.", assets.Label(d.Kind))
		}
		id, err := c.keepEquipment(s, delivered{Kind: d.Kind, N: int64(d.Found), On: on, Funding: "loan", Loan: l.ID, Reference: c.text("reference"), Note: c.text("note")})
		if err != nil {
			return desk.Answer{}, err
		}
		ids, says = append(ids, id), append(says, bought{Kind: d.Kind, N: d.Found}.says())
	}
	stored, name, err := c.keep("file")
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`INSERT INTO edtech.loan_report (loan_id, records, stored, name, reported_by, reported_at) VALUES ($1, $2, $3, $4, $5, $6)`, l.ID, ids, stored, name, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	at, _ := c.who.placeOf(l.Country)
	if err := c.tell(office{roleIA, l.Country}, at.Region.ID, "loans", l.ID, "A loan's equipment to confirm", l.SchoolName+", "+l.Lender+": "+strings.Join(says, ", ")+".", "normal"); err != nil {
		return desk.Answer{}, err
	}
	return done("Sent. Impact Assessment has been asked to confirm it.", loanPage(l.ID)), c.Audit("edtech.loan_items_reported", "MfiLoan", l.ID, map[string]any{"school": l.School, "records": ids})
}

type boughtItem struct {
	loan loan
	bought
}

func loanItemForm(c *call) (*sheet, error) {
	l, err := c.reportable()
	if err != nil {
		return nil, err
	}
	if c.saving {
		var held string
		if _, err := c.One(`SELECT id FROM impact_edtech_deployment WHERE id = $1 FOR UPDATE`, []any{c.Args[1]}, &held); err != nil {
			return nil, err
		}
	}
	list, err := boughtWith(c, c.Q, l.ID)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(list, func(b bought) bool { return b.ID == c.Args[1] })
	if i < 0 {
		return nil, closed()
	}
	b := list[i]
	if b.Status == "confirmed" {
		return nil, desk.Refuse("A confirmed record is no longer changed. Report what is new instead.")
	}
	above := []*desk.Item{}
	if b.Why != "" {
		above = append(above, desk.Note("Returned: "+b.Why, "warning"))
	}
	return &sheet{title: "Correct the item", sub: l.SchoolName + ", " + b.says(), submit: "Save and send again", about: boughtItem{l, b}, above: above, in: []in{
		{name: "asset", label: "Kind", kind: "select", value: b.Kind, must: true, pick: assets},
		{name: "quantity", label: "How many", kind: "number", value: number(int64(b.N)), must: true, least: 1, most: 100000},
		{name: "on", label: "Delivered on", kind: "date", value: b.On.Format(time.DateOnly), must: true, past: true},
		{name: "reference", label: "Invoice, delivery note or serial numbers", value: b.Reference, must: true, long: 512},
		{name: "note", label: "Notes", kind: "textarea", value: b.Note, long: 4000}}}, nil
}

func saveLoanItem(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(boughtItem)
	on := *c.day("on")
	if x.loan.PaidOn != nil && on.Before(*x.loan.PaidOn) {
		return desk.Answer{}, desk.Refuse("The loan was paid out on %s. What it bought was delivered on that day or later.", dayWords(*x.loan.PaidOn))
	}
	if _, err := c.Exec(`UPDATE impact_edtech_deployment SET asset_type = $2, quantity = $3, deployed_on = $4, evidence_reference = $5, notes = $6, fy = $7, verification_status = 'pending', return_reason = '', verified_by_user_id = NULL, verified_at = NULL, updated_at = $8 WHERE id = $1`,
		x.ID, c.text("asset"), c.whole("quantity"), on, c.text("reference"), c.text("note"), fiscal(on), c.Now); err != nil {
		return desk.Answer{}, err
	}
	at, _ := c.who.placeOf(x.loan.Country)
	if err := c.tell(office{roleIA, x.loan.Country}, at.Region.ID, "loans", x.loan.ID, "A loan's equipment to confirm", x.loan.SchoolName+", corrected.", "normal"); err != nil {
		return desk.Answer{}, err
	}
	return done("Sent again. Impact Assessment has been asked to confirm it.", loanPage(x.loan.ID)), c.Audit("edtech.equipment_corrected", recordNames["equipment"], x.ID, map[string]any{"school": x.loan.School, "loan": x.loan.ID})
}

// equipmentSays is what Impact Assessment reads of a delivery before it
// decides: who paid, what it rests on, what was planned, and what a partner
// found of that kind, when that is another number.
func (c *call) equipmentSays(id string) ([]*desk.Item, error) {
	var kind, funding, reference, loanID, schoolID, report, name string
	var n int
	found, err := c.One(`SELECT d.asset_type, d.funding, d.evidence_reference, COALESCE(d.loan_id, ''), d.school_id, d.quantity, COALESCE(r.id::text, ''), COALESCE(r.name, '') FROM impact_edtech_deployment d LEFT JOIN edtech.loan_report r ON r.loan_id = d.loan_id AND d.id = ANY(r.records) AND r.stored <> '' WHERE d.id = $1`, []any{id}, &kind, &funding, &reference, &loanID, &schoolID, &n, &report, &name)
	if err != nil || !found {
		return nil, err
	}
	list := []string{"Paid by", fundings.Label(funding), "Invoice, delivery note or serial numbers", reference}
	out := []*desk.Item{}
	if loanID != "" {
		loans, err := readLoans(c, c.Q, c.who.everywhere(), `l.id = $2`, loanID)
		if err != nil {
			return nil, err
		}
		if len(loans) > 0 {
			list = append(list, "Lender", loans[0].Lender, "Loan", loans[0].amount())
		}
		planned, err := plannedItems(c, c.Q, loanID)
		if err != nil {
			return nil, err
		}
		if len(planned) > 0 {
			list = append(list, "Planned", strconv.Itoa(planned[kind]))
		}
	}
	out = append(out, desk.Facts(list...))
	if report != "" {
		out = append(out, desk.Link("Open "+name, Root+"/files/loan/"+report))
	}
	var there int
	var on time.Time
	seen, err := c.One(`SELECT x.found, x.day FROM (SELECT sum(r.found)::int AS found, COALESCE(a.actual_delivery_date, r.sent_at::date) AS day FROM edtech.device_report r JOIN activity a ON a.id = r.activity_id AND a.deleted_at IS NULL WHERE r.school_id = $1 AND r.kind = $2 AND r.status IN ('sent', 'confirmed') GROUP BY r.activity_id, 2) x ORDER BY x.day DESC LIMIT 1`, []any{schoolID, kind}, &there, &on)
	if err != nil {
		return nil, err
	}
	if seen {
		tone, words := "info", fmt.Sprintf("On %s a partner counted %d at the school.", dayWords(on), there)
		if there != n {
			tone, words = "warning", fmt.Sprintf("On %s a partner counted %d at the school, and this record says %d.", dayWords(on), there, n)
		}
		out = append(out, desk.Note(words, tone))
	}
	return out, nil
}

// ── The pages ───────────────────────────────────────────────────────────────

func (v *view) loan(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) != 1 {
		return nil, pagegate.ErrNotAvailable
	}
	l, reads, reports, err := v.loanOf(v.ctx, args[0], v.now)
	if err != nil {
		return nil, err
	}
	if !reads {
		return nil, pagegate.ErrNotAvailable
	}
	at := loanPage(l.ID)
	h := &screensv1.PageHeader{Eyebrow: v.nameOfCountry(l.Country), Title: "EdTech loan, " + l.SchoolName, Description: "What the loan is for and what was bought with it. School ID " + l.SchoolCode + "."}
	if reports && l.paid() {
		h.Actions = append(h.Actions, desk.Button("Report what was bought", at+"/report", l.Lines == 0))
	} else if reports {
		h.Actions = append(h.Actions, desk.Button("Say what it will buy", at+"/plan", true))
	}
	planned, err := plannedItems(v.ctx, v.s.db, l.ID)
	if err != nil {
		return nil, err
	}
	list, err := boughtWith(v.ctx, v.s.db, l.ID)
	if err != nil {
		return nil, err
	}
	state, _ := l.state()
	about := []*screensv1.PagePanelItem{facts("Lender", l.Lender, "Amount", l.amount(), "Purpose", l.Purpose, "Paid out", regional.When(l.PaidOn), "Items", state, "In use at the last check or visit", l.inUse())}
	if v.watches(l.Country) {
		about = append(about, links(&screensv1.PageLink{Text: "Open the school's technology page", Href: schoolPage(l.School)}))
	}
	blocks := []*screensv1.PageBlock{panel("The loan", l.Reference, about...)}
	rows := []*screensv1.PageRow{}
	for _, k := range assets {
		said, sure := 0, 0
		for _, b := range list {
			if b.Kind == k[0] && b.Status != "returned" {
				said += b.N
				if b.Status == "confirmed" {
					sure += b.N
				}
			}
		}
		if planned[k[0]]+said == 0 {
			continue
		}
		rows = append(rows, regional.RowOf(regional.Cell(k[1]), regional.Cell(regional.Count(planned[k[0]])), regional.Cell(regional.Count(said)), regional.Cell(regional.Count(sure))))
	}
	blocks = append(blocks, regional.Table("Items", "Nothing planned or reported yet.", cols("Kind", "#Planned", "#Bought", "#Confirmed"), rows))
	files, err := rowsOf[struct{ ID, Name, Records string }](v.ctx, v.s.db, "reading the loan's evidence", `SELECT id::text, name, array_to_string(records, ',') FROM edtech.loan_report WHERE loan_id = $1 AND stored <> '' ORDER BY reported_at, id`, l.ID)
	if err != nil {
		return nil, err
	}
	rows = nil
	for _, b := range list {
		state, tone := record{Status: b.Status}.state()
		proof := regional.Cell(regional.OrNone(b.Reference))
		for _, f := range files {
			if slices.Contains(strings.Split(f.Records, ","), b.ID) {
				proof = regional.Link(cmp.Or(b.Reference, f.Name), Root+"/files/loan/"+f.ID)
			}
		}
		row := regional.RowOf(regional.Cell(assets.Label(b.Kind)), regional.Cell(regional.Count(b.N)), regional.Cell(dayWords(b.On)), proof, regional.Cell(regional.OrNone(b.Who)), regional.Badge(state, tone), regional.Cell(regional.OrNone(b.Why)))
		if b.Status == "pending" && v.confirms(l.Country, b.Recorder) {
			desk.Act(row, desk.Menu("Confirm", Root+"/equipment/"+b.ID+"/confirm"), desk.Menu("Return", Root+"/equipment/"+b.ID+"/return"))
		}
		if b.Status != "confirmed" && reports {
			desk.Act(row, desk.Menu("Correct", at+"/items/"+b.ID+"/correct"))
		}
		rows = append(rows, row)
	}
	blocks = append(blocks, regional.Table("What was reported", "Nothing reported yet.", cols("Kind", "#How many", "Delivered", "Evidence", "Reported by", "State", "Returned because"), rows))
	return answer(h, blocks...), nil
}

func (v *view) loansTable(title, none string, list []loan) *screensv1.PageBlock {
	rows := []*screensv1.PageRow{}
	for _, l := range list {
		state, tone := l.state()
		items := "None"
		if l.Lines > 0 {
			items = fmt.Sprintf("%s in %s", regional.Plural(l.Reported, "item", "items"), regional.Plural(l.Lines, "kind", "kinds"))
		} else if l.Planned > 0 {
			items = regional.Plural(l.Planned, "item", "items") + " planned"
		}
		rows = append(rows, regional.RowOf(regional.Link(l.SchoolName, loanPage(l.ID)), regional.Cell(l.SchoolCode), regional.Cell(l.Lender), regional.Cell(l.amount()), regional.Cell(l.Purpose), regional.Cell(regional.When(l.PaidOn)), regional.Cell(items), regional.Cell(regional.Count(l.Confirmed)), regional.Cell(l.inUse()), regional.Badge(state, tone)))
	}
	return regional.Paged(title, none, cols("School", "School ID", "Lender", "#Amount", "Purpose", "Paid out", "Items", "#Confirmed", "In use", "Standing"), rows, v.query, "loans_page")
}

func (v *view) loansTab() ([]*screensv1.PageBlock, error) {
	list, err := readLoans(v.ctx, v.s.db, v.ids(), `true`)
	if err != nil {
		return nil, err
	}
	paid, silent, waiting, items, sure := 0, 0, 0, 0, 0
	for _, l := range list {
		if l.paid() {
			paid++
			if l.Reported == 0 {
				silent++
			}
		}
		if l.Confirmed < l.Reported {
			waiting++
		}
		items, sure = items+l.Reported, sure+l.Confirmed
	}
	t := v.loansTable("EdTech loans", "No school has an EdTech loan yet.", list)
	t.GetTable().Footnote = "Every EdTech loan, whatever the year. One loan is counted once, however many items it bought. In use is what the last confirmed check or partner's visit found, and says Not reported until there is one."
	return []*screensv1.PageBlock{regional.Strip("", regional.MetricOf("Loans paid out", regional.Count(paid), "", ""), regional.MetricOf("Items bought", regional.Count(items), regional.Count(sure)+" confirmed", ""),
		regional.MetricOf("Loans with nothing reported", regional.Count(silent), "Paid out, and nobody has said what was bought", ""), regional.MetricOf("Loans waiting for Impact Assessment", regional.Count(waiting), "", "")), t}, nil
}

func equipmentSource(e regional.Equipment) string {
	switch {
	case e.Loaned > 0 && e.Counted:
		return "Loan and partner"
	case e.Loaned > 0:
		return "Loan"
	case e.Counted:
		return "Partner"
	}
	return "Delivery record"
}

// equipmentTable is what schools have, both ways of tracking it in one
// count. What nobody has counted is said to be that, and never none.
func (v *view) equipmentTable(title, none string, list []regional.Equipment, named bool) *screensv1.PageBlock {
	rows := []*screensv1.PageRow{}
	told := func(n *int) string {
		if n == nil {
			return "Not reported"
		}
		return regional.Count(*n)
	}
	for _, e := range list {
		working := "Not reported"
		if e.Spoken > 0 {
			working = regional.Of(e.Working, e.Spoken)
		}
		counted := "Device"
		if !regional.Device(e.Kind) {
			counted = "Listed apart"
		}
		cells := []*screensv1.PageCell{}
		if named {
			cells = append(cells, regional.Link(e.Name, schoolPage(e.School)), regional.Cell(e.Code))
		}
		rows = append(rows, regional.RowOf(append(cells, regional.Cell(assets.Label(e.Kind)), regional.Cell(counted), regional.Cell(equipmentSource(e)), regional.Cell(regional.Count(e.Reported)), regional.Cell(regional.Count(e.Confirmed)), regional.Cell(working), regional.Cell(regional.Use(e.Hours, e.InUse)), regional.Cell(told(e.Damaged)), regional.Cell(regional.When(e.Last)))...))
	}
	labels := []string{"Kind", "Counted as", "From", "#Reported", "#Confirmed", "#Working", "In use", "#Damaged or missing", "Last reported"}
	if named {
		labels = append([]string{"School", "School ID"}, labels...)
	}
	return regional.Paged(title, none, cols(labels...), rows, v.query, "equipment_page")
}

func (v *view) equipmentTab() ([]*screensv1.PageBlock, error) {
	list, err := v.s.region.Equipment(v.ctx, v.ids(), "")
	if err != nil {
		return nil, err
	}
	schools := map[string]bool{}
	var devices, spoken, working, gone int
	for _, e := range list {
		if !regional.Device(e.Kind) || e.Confirmed == 0 {
			continue
		}
		schools[e.School] = true
		devices, spoken, working = devices+e.Confirmed, spoken+e.Spoken, working+e.Working
		if e.Damaged != nil {
			gone += *e.Damaged
		}
	}
	t := v.equipmentTable("Equipment in schools", "Not reported. Nothing is recorded or counted yet.", list, true)
	t.GetTable().Footnote = "A partner counts everything at the school, a loan's items among them, so nothing is counted twice. Working, in use and damaged are what the last confirmed check or visit said, however long ago."
	return []*screensv1.PageBlock{regional.Strip("", regional.MetricOf("Schools with devices", regional.Count(len(schools)), "Confirmed", ""), regional.MetricOf("Devices", regional.Count(devices), "Confirmed. Other equipment is listed apart", ""),
		regional.MetricOf("Working", regional.Of(working, spoken), "Of the devices ever checked or counted", ""), regional.MetricOf("Damaged or missing", regional.Count(gone), "At partners' last visits", "")), t}, nil
}

// ── What waits, and what the clock says ─────────────────────────────────────

// loansWaiting is what a lender, or the officer who reports for it, owes:
// what a paid loan bought, and what came back.
func (s *Service) loansWaiting(ctx context.Context, r *reader, today time.Time) ([]Item, error) {
	args := []any{}
	where := ""
	switch {
	case btportfolio.MfiUser(r.p.ActiveRole) && btportfolio.Holds(r.p, "businessTransformation.loan.write"):
		a := &btportfolio.Args{}
		scope, err := btportfolio.LoansWhere(ctx, s.db, r.p, s.now(), a)
		if err != nil {
			return nil, err
		}
		rows, err := rowsOf[struct{ ID string }](ctx, s.db, "reading the lender's loans", `SELECT l.id FROM bt_mfi_loan l JOIN bt_loan_purpose u ON u.id = l.purpose_id AND u.is_edtech JOIN school s ON s.id = l.school_id WHERE `+scope, *a...)
		if err != nil {
			return nil, err
		}
		ids := []string{}
		for _, x := range rows {
			ids = append(ids, x.ID)
		}
		where, args = `l.id = ANY($2) AND (COALESCE(d.back, 0) > 0 OR COALESCE(d.said, 0) = 0 AND `+isPaid+` AND l.disbursement_date > $3::date - 365)`, []any{ids, today}
	case r.p.ActiveRole == roleBTO:
		// A loan with nothing on record is a suggestion of its own (loan).
		where = `COALESCE(d.back, 0) > 0`
	default:
		return nil, nil
	}
	countries := r.everywhere()
	if r.p.ActiveRole == roleBTO {
		countries = idsOf(r.places(r.lends))
	}
	list, err := readLoans(ctx, s.db, countries, where, args...)
	if err != nil {
		return nil, err
	}
	out := []Item{}
	for _, l := range list[:min(len(list), 20)] {
		if l.Returned > 0 {
			out = append(out, Item{"eloan-" + l.ID, "Correct what a loan bought", l.SchoolName, "Open", loanPage(l.ID), nil})
		} else {
			out = append(out, Item{"eloan-" + l.ID, "Report what a loan bought", l.SchoolName + ", paid out on " + dayWords(*l.PaidOn), "Open", loanPage(l.ID), nil})
		}
	}
	return out, nil
}

// toldDays is how fresh a payment is still news: an older loan is not spoken
// of when this first runs.
const toldDays = 30

// tellLoans says once that an EdTech loan was paid out: to the lender, who
// reports what it buys, and to the Project Coordinator and the Business
// Transformation Officer.
func (c *call) tellLoans(today time.Time) error {
	list, err := readLoans(c, c.Q, c.who.everywhere(), isPaid+` AND l.disbursement_date <= $2::date AND NOT EXISTS (SELECT 1 FROM edtech.loan_told t WHERE t.loan_id = l.id)`, today)
	if err != nil {
		return err
	}
	for _, l := range list {
		n, err := c.Exec(`INSERT INTO edtech.loan_told (loan_id, told_at) VALUES ($1, $2) ON CONFLICT (loan_id) DO NOTHING`, l.ID, c.Now)
		if err != nil {
			return err
		}
		if n == 0 || l.PaidOn.Before(today.AddDate(0, 0, -toldDays)) {
			continue
		}
		to := []string{}
		for _, role := range []string{officeCoordinator, roleBTO} {
			who, err := c.who.holders(c, office{role, l.Country}, "")
			if err != nil {
				return err
			}
			to = append(to, who...)
		}
		slices.Sort(to)
		words := fmt.Sprintf("%s: %s from %s for %s, on %s.", l.SchoolName, l.amount(), l.Lender, lower1(l.Purpose), dayWords(*l.PaidOn))
		c.says("loans", l.ID, "EdTech loan paid out", words, "normal", slices.Compact(to)...)
		if l.Reported > 0 {
			continue
		}
		lenders, err := desk.Rows[struct{ ID string }](c.Call, `SELECT DISTINCT u.id FROM bt_mfi_loan l JOIN bt_mfi_membership m ON m.mfi_id = l.mfi_id AND m.active JOIN "user" u ON u.id = m.user_id AND u.is_active AND u.deleted_at IS NULL WHERE l.id = $1 AND (m.role = 'admin' OR u.id = l.registered_by OR m.officer_reference <> '' AND m.officer_reference = l.assigned_officer_reference) ORDER BY 1`, l.ID)
		if err != nil {
			return err
		}
		to = nil
		for _, x := range lenders {
			to = append(to, x.ID)
		}
		c.says("loans", l.ID, "Report what the loan bought", words+" Report the equipment once it is delivered.", "normal", to...)
	}
	return nil
}

// keepReach keeps the enrollment of each school whose EdTech support began
// this year, so that the year's figure does not move with a later count.
func (c *call) keepReach(today time.Time) error {
	fy := fiscal(today)
	list, err := regional.Supported(c, c.Q, c.who.everywhere(), fy)
	if err != nil {
		return err
	}
	for _, x := range list {
		if x.Kept {
			continue
		}
		if _, err := c.Exec(`INSERT INTO edtech.reach (school_id, fy, first_on, enrollment, kept_at) VALUES ($1, $2, $3, $4, $5) ON CONFLICT (school_id, fy) DO NOTHING`, x.ID, fy, x.On, x.Learners, c.Now); err != nil {
			return err
		}
	}
	return nil
}

// loanFile is whose the evidence of a loan's report is, and the file.
func (s *Service) loanFile(ctx context.Context, r *reader, id string) (name, stored string, may bool, err error) {
	var of string
	err = s.db.QueryRow(ctx, `SELECT name, stored, loan_id FROM edtech.loan_report WHERE id::text = $1`, id).Scan(&name, &stored, &of)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, pagegate.ErrNotAvailable
	}
	if err != nil {
		return "", "", false, fail("reading the loan's evidence", err)
	}
	_, may, _, err = r.loanOf(ctx, of, s.now())
	return name, stored, may, err
}
