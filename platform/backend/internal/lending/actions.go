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

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loanrecords"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loans/ledger"
)

const btCategory = "business_transformation"

// use is one purpose of a loan as it was planned.
type use struct{ ID, PurposeID, Code, Label, Output string }

func usesOf(c *desk.Call, loan string) ([]use, error) {
	return desk.Rows[use](c, `SELECT a.id, q.id, q.code, q.label, a.intended_output FROM bt_loan_purpose_allocation a JOIN bt_loan_purpose q ON q.id = a.purpose_id
WHERE a.loan_id = $1 ORDER BY a.planned_amount DESC, a.id`, loan)
}

var leadingNumber = regexp.MustCompile(`^[0-9][0-9,]*`)

// planned is how many the lender said the loan pays for; ok is false when the
// plan only has words.
func (u use) planned() (int, bool) {
	n, err := strconv.Atoi(strings.ReplaceAll(leadingNumber.FindString(u.Output), ",", ""))
	return n, err == nil
}

func (u use) name() string {
	if u.Output == "" {
		return u.Label
	}
	return u.Output
}

// ── the lender corrects a loan, or says what became of it ───────────────────

func (s *Service) correctDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	l, err := s.asked(c)
	if err != nil {
		return nil, err
	}
	if l.Salesforce == "confirmed" {
		return desk.Informs("Correct loan", l.School+", "+l.Ref, desk.Line("This loan is already in Salesforce as "+l.SalesforceID+". Ask Edify to change it.")), nil
	}
	uses, err := usesOf(c, l.ID)
	if err != nil {
		return nil, err
	}
	items := []*desk.Item{}
	if l.Salesforce == "returned" {
		items = append(items, desk.Note("Edify asked: "+l.SentBack, "warning"))
	}
	items = append(items, desk.Input("text", "reference", "Your loan number", l.Ref, true))
	if c.Is(roleLender) {
		items = append(items, desk.Input("text", "officer", "Loan officer's reference", l.Officer, false))
	}
	for _, u := range uses {
		items = append(items, desk.Input("text", "use_"+u.ID, u.Label+": what it pays for", u.Output, true))
	}
	items = append(items, desk.Area("note", "What you corrected", "", l.Salesforce == "returned", 500, ""),
		desk.Line("The amount and dates come from the payout. To change them, tell Edify what is wrong."))
	return desk.Form("Correct loan", l.School+", "+l.Ref, "Save correction", items...), nil
}

func (s *Service) correct(c *desk.Call) (desk.Answer, error) {
	l, err := s.asked(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if !c.May(permLoan) {
		return desk.Answer{}, desk.Refuse(desk.NoPage)
	}
	uses, err := usesOf(c, l.ID)
	if err != nil {
		return desk.Answer{}, err
	}
	reference := c.Values.Text("reference")
	if !referenceText.MatchString(reference) {
		return desk.Answer{}, desk.Refuse("Give your loan number.")
	}
	if l.Salesforce == "returned" && c.Values.Text("note") == "" {
		return desk.Answer{}, desk.Refuse("Say what you corrected.")
	}
	type line struct {
		Purpose string `json:"purpose_id"`
		Amount  string `json:"amount"`
		Output  string `json:"intended_output"`
	}
	list := []line{}
	for _, u := range uses {
		words := c.Values.Text("use_" + u.ID)
		if words == "" {
			return desk.Answer{}, desk.Refuse("Say what the loan pays for.")
		}
		var held string
		if _, err := c.One(`SELECT planned_amount::text FROM bt_loan_purpose_allocation WHERE id = $1`, []any{u.ID}, &held); err != nil {
			return desk.Answer{}, err
		}
		list = append(list, line{u.PurposeID, held, words})
	}
	body, err := json.Marshal(list)
	if err != nil {
		return desk.Answer{}, err
	}
	var officer *string
	if c.Is(roleLender) {
		x := c.Values.Text("officer")
		officer = &x
	}
	if _, err := c.Exec(`SELECT gateway_loans_ledger.correct_loan($1, $2, $3, $4::jsonb, $5, $6)`, l.ID, reference, officer, string(body), c.Values.Text("note"), c.Person.UserID); err != nil {
		return desk.Answer{}, said(err)
	}
	if err := c.Audit("bt.loan.corrected", "MfiLoan", l.ID, map[string]any{"reference": reference, "note": c.Values.Text("note")}); err != nil {
		return desk.Answer{}, err
	}
	if err := c.Settle("bt.loan.sent_back", "MfiLoan", l.ID); err != nil {
		return desk.Answer{}, err
	}
	if l.Salesforce == "returned" {
		officers, err := c.Holders(roleBTO, "")
		if err != nil {
			return desk.Answer{}, err
		}
		c.Tells(desk.Notice{Event: "bt.loan.submitted", Category: btCategory, Priority: "medium", Kind: "MfiLoan", ID: l.ID,
			Title: "A lender corrected a loan you sent back", Body: l.School + ", " + l.Mfi + ": " + c.Values.Text("note")}, officers...)
	}
	return desk.Answer{Message: "Loan corrected."}, nil
}

// changes are what a person may decide about a loan where it stands.
func changes(l Loan) desk.Choices {
	switch l.Status {
	case processing:
		return desk.Choices{{canceled, "Canceled: it was never paid out"}}
	case active:
		return desk.Choices{{defaulted, "Defaulted: the school has stopped paying"}}
	case defaulted:
		return desk.Choices{{active, "Active again: the school is paying"}}
	}
	return nil
}

func (s *Service) statusDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	l, err := s.asked(c)
	if err != nil {
		return nil, err
	}
	can := changes(l)
	if len(can) == 0 {
		return desk.Informs("Change status", l.School+", "+l.Ref, desk.Line("A loan that is "+l.Status+" stays so.")), nil
	}
	return desk.Form("Change status", l.School+", "+l.Ref, "Save", desk.Select("status", "New status", can[0][0], true, can.Options("")),
		desk.Area("reason", "Reason", "", true, 500, "")), nil
}

func (s *Service) setStatus(c *desk.Call) (desk.Answer, error) {
	l, err := s.asked(c)
	if err != nil {
		return desk.Answer{}, err
	}
	to := c.Values.Text("status")
	if !changes(l).Has(to) || !c.May(permPay) {
		return desk.Answer{}, desk.Refuse("The loan cannot change to that from where it is.")
	}
	if _, err := c.Exec(`SELECT gateway_loans_ledger.set_status($1, $2, $3, $4)`, l.ID, to, c.Values.Text("reason"), c.Person.UserID); err != nil {
		return desk.Answer{}, said(err)
	}
	if err := c.Audit("bt.loan.status_changed", "MfiLoan", l.ID, map[string]any{"from": l.Status, "to": to, "reason": c.Values.Text("reason")}); err != nil {
		return desk.Answer{}, err
	}
	if to == defaulted {
		officers, err := c.Holders(roleBTO, "")
		if err != nil {
			return desk.Answer{}, err
		}
		c.Tells(desk.Notice{Event: "bt.loan.defaulted", Category: btCategory, Priority: "high", Kind: "MfiLoan", ID: l.ID,
			Title: "A lender marked a loan as defaulted", Body: l.School + ", " + l.Mfi + ": " + c.Values.Text("reason")}, officers...)
	}
	return desk.Answer{Message: "Status changed to " + desk.Upper1(to) + "."}, nil
}

// ── Salesforce ──────────────────────────────────────────────────────────────

// atOnce is how many loans the Salesforce form lists.
const atOnce = 10

func (s *Service) waiting(c *desk.Call) ([]Loan, error) {
	list, err := Read(c, s.pool, c.Person, c.Now, func(a *btportfolio.Args) string {
		also := " AND l.salesforce_status = 'pending'"
		if id := c.Query.Get("loan"); id != "" {
			also += " AND l.id = " + a.Add(id)
		}
		return also
	})
	list = slices.DeleteFunc(list, func(l Loan) bool { return !l.ForSalesforce() })
	slices.Reverse(list) // The one that has waited longest is first.
	return list, err
}

func (s *Service) confirmDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	list, err := s.waiting(c)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return desk.Informs("Confirm in Salesforce", "", desk.Line("No loan is waiting for its Salesforce number.")), nil
	}
	sub := plural(len(list), "loan waits", "loans wait")
	if len(list) > atOnce {
		sub += fmt.Sprintf(". Here are the %d that waited longest", atOnce)
	}
	items := []*desk.Item{desk.Line("Type the numbers you have, for example Loan-19650. Leave the others empty: they stay in the list.")}
	for _, l := range list[:min(atOnce, len(list))] {
		f := &desk.F{Name: "sf_" + l.ID, Label: l.School + " (" + l.Code + ")", Kind: "text", Placeholder: "Loan-",
			Help: fmt.Sprintf("%s, loan %s. %s for %s, paid out on %s.", l.Mfi, l.Ref, amount(l.Disbursed), l.Use, day(l.PaidOutOn))}
		if len(list) == 1 {
			f.Required = true
		}
		items = append(items, desk.Field(f))
	}
	return desk.Form("Confirm in Salesforce", sub, "Confirm", items...), nil
}

func (s *Service) confirm(c *desk.Call) (desk.Answer, error) {
	list, err := s.waiting(c)
	if err != nil {
		return desk.Answer{}, err
	}
	done, trouble := 0, ""
	for _, l := range list {
		number := c.Values.Text("sf_" + l.ID)
		if number == "" || number == "Loan-" {
			continue
		}
		if len(number) < 20 && leadingNumber.FindString(number) == number {
			number = "Loan-" + number
		}
		_, err := s.Records.ConfirmSalesforce(c, c.Person, l.ID, map[string]string{"salesforceLoanId": number}, c.Origin)
		var no *loanrecords.Refused
		if errors.As(err, &no) {
			trouble += " " + l.School + ": " + no.Message
			continue
		}
		if err != nil {
			return desk.Answer{}, err
		}
		done++
	}
	switch {
	case done == 0 && trouble == "":
		return desk.Answer{}, desk.Refuse("Type at least one Salesforce number.")
	case done == 0:
		return desk.Answer{}, desk.Refuse("%s", strings.TrimSpace(trouble))
	}
	return desk.Answer{Message: plural(done, "loan", "loans") + " confirmed. " + desk.Upper1(plural(len(list)-done, "loan still waits", "loans still wait")) + "." + trouble}, nil
}

func (s *Service) sendBackDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	l, err := s.asked(c)
	if err != nil {
		return nil, err
	}
	return desk.Form("Send back to "+l.Mfi, l.School+", "+l.Ref, "Send back", desk.Line("The lender gets a notice that opens the loan, with what you write here."),
		desk.Area("reason", "What to correct", "", true, 500, "For example: the payout date is before the approval.")), nil
}

// lenderTeam is who works for a lender; for a loan, its officer and the
// administrators.
func lenderTeam(c *desk.Call, lender, officer string) ([]string, error) {
	return desk.Column[string](c, `SELECT user_id FROM bt_mfi_membership WHERE mfi_id = $1 AND active AND ($2 = '' OR role = 'admin' OR officer_reference = $2) ORDER BY role, user_id`, lender, officer)
}

func (s *Service) sendBack(c *desk.Call) (desk.Answer, error) {
	l, err := s.asked(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if !c.May(permConfirm) {
		return desk.Answer{}, desk.Refuse(desk.NoPage)
	}
	reason := c.Values.Text("reason")
	if _, err := c.Exec(`SELECT gateway_loans_ledger.send_back($1, $2, $3)`, l.ID, reason, c.Person.UserID); err != nil {
		return desk.Answer{}, said(err)
	}
	if err := c.Audit("bt.loan.sent_back", "MfiLoan", l.ID, map[string]any{"reason": reason}); err != nil {
		return desk.Answer{}, err
	}
	if err := c.Settle("bt.loan.submitted", "MfiLoan", l.ID); err != nil {
		return desk.Answer{}, err
	}
	team, err := lenderTeam(c, l.MfiID, l.Officer)
	if err != nil {
		return desk.Answer{}, err
	}
	c.Tells(desk.Notice{Event: "bt.loan.sent_back", Category: btCategory, Priority: "high", Kind: "MfiLoan", ID: l.ID, Sender: c.Person.UserID,
		Title: "Edify asks you to correct a loan", Body: l.School + ", " + l.Ref + ": " + reason}, team...)
	return desk.Answer{Message: "Sent back to " + l.Mfi + "."}, nil
}

// ── reminders ───────────────────────────────────────────────────────────────

// about is what a loan's lender may be asked about it.
func about(l Loan) string {
	if l.Late() {
		return fmt.Sprintf("%s is %s late. Please record the payment, or say what the school has agreed.", amount(l.Overdue), plural(l.DaysLate, "day", "days"))
	}
	return ""
}

// lenderNamed is the lender a route names.
func lenderNamed(c *desk.Call, id string) (string, error) {
	var name string
	found, err := c.One(`SELECT name FROM bt_mfi_organization WHERE id = $1 AND deleted_at IS NULL`, []any{id}, &name)
	if err == nil && !found {
		err = desk.Refuse("This lender is not on record.")
	}
	return name, err
}

func (s *Service) lateOf(c *desk.Call, id string) ([]Loan, Totals, error) {
	list, err := Read(c, c.Q, c.Person, c.Now, func(a *btportfolio.Args) string { return " AND l.mfi_id = " + a.Add(id) })
	if err != nil {
		return nil, Totals{}, err
	}
	late := slices.DeleteFunc(list, func(l Loan) bool { return !l.Late() })
	return late, Sum(late, today(c.Now)), nil
}

func (s *Service) remindLenderDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	name, err := lenderNamed(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	_, t, err := s.lateOf(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	words := ""
	if t.Loans > 0 {
		words = fmt.Sprintf("%s overdue, %s in all. Please record the payments you have received, and note what each school has agreed.", plural(t.Loans, "loan is", "loans are"), amount(t.Overdue))
	}
	return desk.Form("Send reminder to "+name, "One message for all of them", "Send reminder", desk.Area("words", "Message", words, true, 500, "")), nil
}

func (s *Service) remindLender(c *desk.Call) (desk.Answer, error) {
	id, words := c.Args[0], c.Values.Text("words")
	name, err := lenderNamed(c, id)
	if err != nil {
		return desk.Answer{}, err
	}
	if words == "" {
		return desk.Answer{}, desk.Refuse("Write the message.")
	}
	team, err := lenderTeam(c, id, "")
	if err != nil {
		return desk.Answer{}, err
	}
	if len(team) == 0 {
		return desk.Answer{}, desk.Refuse("Nobody at %s has an account to read this.", name)
	}
	if err := c.Audit("bt.lender.reminded", "MfiOrganization", id, map[string]any{"words": words}); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Reminder sent to " + name + "."}, c.Trigger(desk.Notice{Event: "bt.lender.reminder", Category: btCategory, Priority: "medium", Kind: "MfiOrganization", ID: id,
		Sender: c.Person.UserID, Title: "Edify asks about late payments", Body: words}, team...)
}

// ── money from Edify ────────────────────────────────────────────────────────

func (s *Service) moneyDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	name, err := lenderNamed(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	return desk.Form("Money sent to "+name, "The lender is asked to say that it arrived. It can be lent after that.", "Save",
		desk.Input("money", "amount", "Amount ("+homecountry.Currency+")", "", true), capped(desk.Day("sent", "Sent on", "", true, ""), today(c.Now)),
		desk.Input("text", "reference", "Bank or transfer number", "", true), desk.Input("text", "source", "Where the money comes from", "Edify", false)), nil
}

func (s *Service) recordMoney(c *desk.Call) (desk.Answer, error) {
	id := c.Args[0]
	name, err := lenderNamed(c, id)
	if err != nil {
		return desk.Answer{}, err
	}
	m, err := typed(c.Values.Text("amount"), "The amount")
	if err != nil {
		return desk.Answer{}, err
	}
	on, ok := desk.ISODay(c.Values.Text("sent"))
	if !ok || on.After(today(c.Now)) {
		return desk.Answer{}, desk.Refuse("Give the day the money was sent. It cannot be in the future.")
	}
	reference := c.Values.Text("reference")
	if reference == "" || len([]rune(reference)) > 128 {
		return desk.Answer{}, desk.Refuse("Give the bank or transfer number.")
	}
	var tranche string
	if _, err := c.One(`SELECT gateway_loans_ledger.record_money($1, $2::numeric, $3, $4, $5::date, $6, $7, $8)`,
		[]any{id, m.String(), homecountry.Currency, homecountry.Code, on.Format(time.DateOnly), reference, c.Values.Text("source"), c.Person.UserID}, &tranche); err != nil {
		return desk.Answer{}, said(err)
	}
	if err := c.Audit("bt.facility.money_recorded", "FundingFacilityTranche", tranche, map[string]any{"mfi_id": id, "amount": m.String(), "reference": reference}); err != nil {
		return desk.Answer{}, err
	}
	team, err := desk.Column[string](c, `SELECT user_id FROM bt_mfi_membership WHERE mfi_id = $1 AND active AND role = 'admin' ORDER BY user_id`, id)
	if err != nil {
		return desk.Answer{}, err
	}
	c.Tells(desk.Notice{Event: "bt.facility.money_sent", Category: btCategory, Priority: "high", Kind: "FundingFacilityTranche", ID: tranche, Sender: c.Person.UserID,
		Title: "Say that money from Edify arrived", Body: amount(m) + ", " + reference + ", sent on " + day(&on) + "."}, team...)
	return desk.Answer{Message: amount(m) + " recorded. " + name + " is asked to say that it arrived."}, nil
}

type tranche struct {
	ID, Amount, Reference, Status, By, Lender string
	On                                        time.Time
}

const trancheSQL = `SELECT t.id, t.amount::text, t.external_reference, CASE WHEN EXISTS (SELECT 1 FROM bt_funding_facility_tranche_reversal r WHERE r.tranche_id = t.id) THEN 'disputed' ELSE t.reconciliation_status END,
  COALESCE(t.confirmed_by, ''), f.mfi_id, t.value_date FROM bt_funding_facility_tranche t JOIN bt_funding_facility f ON f.id = t.facility_id WHERE `

func (s *Service) unanswered(c *desk.Call) (tranche, []string, error) {
	ids, err := btportfolio.MfiIDs(c, c.Q, c.Person.UserID)
	if err != nil {
		return tranche{}, nil, err
	}
	list, err := desk.Rows[tranche](c, trancheSQL+`t.id = $1 AND f.mfi_id = ANY($2)`, c.Args[0], ids)
	if err != nil {
		return tranche{}, nil, err
	}
	if len(list) == 0 || list[0].Status != "awaiting_lender" {
		return tranche{}, nil, desk.Refuse("This money is already answered for.")
	}
	return list[0], ids, nil
}

func (s *Service) answerDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	x, _, err := s.unanswered(c)
	if err != nil {
		return nil, err
	}
	m, err := ledger.ParseMoney(x.Amount)
	if err != nil {
		return nil, err
	}
	return desk.Form("Money from Edify", "", "Save", desk.Facts("Amount", amount(m), "Sent on", day(&x.On), "Number", x.Reference),
		desk.Select("arrived", "Did it arrive?", "yes", true, desk.Choices{{"yes", "Yes, all of it"}, {"no", "No, or not all of it"}}.Options("")),
		&desk.Item{Kind: &screensv1.DrawerItem_Field{Field: &desk.F{Name: "reason", Label: "What is wrong", Kind: "textarea", ShowWhen: []*screensv1.DrawerCondition{{Field: "arrived", Values: []string{"no"}}}}}}), nil
}

func (s *Service) answerMoney(c *desk.Call) (desk.Answer, error) {
	x, ids, err := s.unanswered(c)
	if err != nil {
		return desk.Answer{}, err
	}
	arrived := c.Values.Text("arrived") == "yes"
	if _, err := c.Exec(`SELECT gateway_loans_ledger.answer_money($1, $2, $3, $4, $5)`, x.ID, ids, arrived, c.Values.Text("reason"), c.Person.UserID); err != nil {
		return desk.Answer{}, said(err)
	}
	if err := c.Audit("bt.facility.money_answered", "FundingFacilityTranche", x.ID, map[string]any{"arrived": arrived, "reason": c.Values.Text("reason")}); err != nil {
		return desk.Answer{}, err
	}
	if err := c.Settle("bt.facility.money_sent", "FundingFacilityTranche", x.ID); err != nil {
		return desk.Answer{}, err
	}
	if arrived {
		return desk.Answer{Message: "Saved. You can lend it now."}, nil
	}
	c.Tells(desk.Notice{Event: "bt.facility.money_disputed", Category: btCategory, Priority: "high", Kind: "MfiOrganization", ID: x.Lender, Sender: c.Person.UserID,
		Title: "A lender says money did not arrive", Body: x.Reference + ": " + c.Values.Text("reason")}, x.By)
	return desk.Answer{Message: "Saved. Edify is told what is wrong."}, nil
}

// ── what the loan paid for, seen at the school ──────────────────────────────

var inUse = desk.Choices{{"weekly", "Yes, every week"}, {"sometimes", "Sometimes"}, {"no", "No"}}

// visits are the person's own visits to the loan's school that a check can
// belong to: done lately, or planned.
func visits(c *desk.Call, school string) (desk.Choices, error) {
	return c.Pairs(`SELECT a.id, COALESCE(NULLIF(a.activity_name_snapshot, ''), 'Visit') || ', ' || to_char(COALESCE(a.actual_delivery_date, a.planned_date), 'FMDD Mon YYYY')
FROM activity a WHERE a.school_id = $1 AND a.deleted_at IS NULL AND a.status NOT IN ('cancelled', 'canceled', 'rejected', 'closed', 'ia_verified', 'accountant_confirmed')
  AND COALESCE(a.actual_delivery_date, a.planned_date) BETWEEN $2::date - 90 AND $2::date + 90
  AND a.responsible_staff_id IN (SELECT $3::varchar UNION SELECT id FROM staff_profile WHERE user_id = $3)
ORDER BY abs(COALESCE(a.actual_delivery_date, a.planned_date) - $2::date), a.id LIMIT 20`, school, today(c.Now).Format(time.DateOnly), c.Person.UserID)
}

func (s *Service) useDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	l, err := s.asked(c)
	if err != nil {
		return nil, err
	}
	if l.UseCheck == "verified" {
		return desk.Informs("Check what the loan paid for", l.School, desk.Line("The use of this loan is already verified.")), nil
	}
	uses, err := usesOf(c, l.ID)
	if err != nil {
		return nil, err
	}
	when, err := visits(c, l.SchoolPK)
	if err != nil {
		return nil, err
	}
	if len(when) == 0 {
		return desk.Informs("Check what the loan paid for", l.School, desk.Line("The check is part of a visit. You have no visit to this school from the last three months or planned for the next three."),
			desk.Link("Plan a visit", "/planning?q="+l.Code)), nil
	}
	items := []*desk.Item{desk.Select("visit", "Which visit", when[0][0], true, when.Options(""))}
	for _, u := range uses {
		items = append(items, desk.Heading("The lender reported "+strings.ToLower(u.name()[:1])+u.name()[1:]),
			desk.Input("number", "seen_"+u.ID, "How many did you see?", "", true), desk.Input("number", "work_"+u.ID, "How many of them work, or are finished?", "", true))
	}
	items = append(items, desk.Select("in_use", "Are learners or teachers using what you saw?", "", true, inUse.Options("Choose")),
		desk.Tick("other", "The money was used for something else", false, ""),
		desk.Area("notes", "Anything different from the report, or help the school needs", "", false, 1000, ""))
	return desk.Form("Check what the loan paid for", l.School+", "+place(l), "Save what I saw", items...), nil
}

// finding is what the answers come to, in the words the app keeps.
func finding(planned, seen, working int, counted bool, using string, other bool) string {
	switch {
	case other:
		return "possible_diversion"
	case seen == 0:
		return "asset_not_delivered"
	case counted && seen < planned:
		return "partly_approved"
	case working < seen || using == "no":
		return "asset_not_operational"
	}
	return "fully_approved"
}

func (s *Service) recordUse(c *desk.Call) (desk.Answer, error) {
	l, err := s.asked(c)
	if err != nil {
		return desk.Answer{}, err
	}
	uses, err := usesOf(c, l.ID)
	if err != nil {
		return desk.Answer{}, err
	}
	when, err := visits(c, l.SchoolPK)
	if err != nil {
		return desk.Answer{}, err
	}
	v := c.Values
	if !when.Has(v.Text("visit")) || !inUse.Has(v.Text("in_use")) {
		return desk.Answer{}, desk.Refuse("Choose the visit, and whether what you saw is used.")
	}
	planned, seen, working, counted := 0, 0, 0, true
	saw, words := []map[string]any{}, []string{}
	for _, u := range uses {
		n, err := whole(v.Text("seen_"+u.ID), "How many you saw", 0, 100000)
		if err != nil {
			return desk.Answer{}, err
		}
		w, err := whole(v.Text("work_"+u.ID), "How many work", 0, 100000)
		if err != nil {
			return desk.Answer{}, err
		}
		if w > n {
			return desk.Answer{}, desk.Refuse("More work than you saw. Check the two numbers.")
		}
		p, ok := u.planned()
		if !ok {
			p, counted = n, false
		}
		planned, seen, working = planned+p, seen+n, working+w
		saw = append(saw, map[string]any{"allocation_id": u.ID, "planned": p, "seen": n, "working": w})
		words = append(words, fmt.Sprintf("%s: saw %d, %d working or finished", u.name(), n, w))
	}
	words = append(words, "In use: "+strings.ToLower(inUse.Label(v.Text("in_use"))))
	if x := v.Text("notes"); x != "" {
		words = append(words, x)
	}
	what := finding(planned, seen, working, counted, v.Text("in_use"), v.On("other"))
	if what != "fully_approved" && v.Text("notes") == "" {
		return desk.Answer{}, desk.Refuse("This is different from what the lender reported. Say what you found.")
	}
	body := map[string]any{"activity": v.Text("visit"), "finding": what, "notes": strings.Join(words, ". ") + ".", "seen": saw}
	if l.EdTech {
		body["edtech_working"] = working > 0
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return desk.Answer{}, err
	}
	var id string
	if _, err := c.One(`SELECT gateway_loans_ledger.record_use($1, $2::jsonb, $3)`, []any{l.ID, string(raw), c.Person.UserID}, &id); err != nil {
		return desk.Answer{}, said(err)
	}
	if err := c.Audit("bt.loan.use_recorded", "MfiLoan", l.ID, map[string]any{"finding": what, "visit": v.Text("visit")}); err != nil {
		return desk.Answer{}, err
	}
	if what != "fully_approved" {
		officers, err := c.Holders(roleBTO, "")
		if err != nil {
			return desk.Answer{}, err
		}
		c.Tells(desk.Notice{Event: "bt.loan.use_concern", Category: btCategory, Priority: "high", Kind: "MfiLoan", ID: l.ID, Sender: c.Person.UserID,
			Title: "A loan was not used as reported", Body: l.School + ": " + strings.Join(words, ". ") + "."}, officers...)
	}
	return desk.Answer{Message: "Saved. Impact Assessment confirms it with the visit."}, nil
}
