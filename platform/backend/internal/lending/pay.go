package lending

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loans"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loans/ledger"
)

// standing is what a payer needs to see of a loan before typing.
func standing(l Loan) string {
	switch {
	case l.Late():
		return fmt.Sprintf("%s is overdue, %s late. Principal left: %s.", amount(l.Overdue), plural(l.DaysLate, "day", "days"), amount(l.Outstanding))
	case l.NextDue != nil:
		return fmt.Sprintf("Next: %s on %s. Principal left: %s.", amount(l.NextAmount), day(l.NextDue), amount(l.Outstanding))
	}
	return "Principal left: " + amount(l.Outstanding) + "."
}

// paying are the loans a payment can go to, the late ones first.
func (s *Service) paying(c *desk.Call) ([]Loan, error) {
	list, err := Read(c, c.Q, c.Person, c.Now, func(*btportfolio.Args) string { return " AND l.status IN ('disbursed', 'active', 'defaulted')" })
	if err != nil {
		return nil, err
	}
	list = slices.DeleteFunc(list, func(l Loan) bool { return !l.Ledger })
	slices.SortStableFunc(list, func(a, b Loan) int {
		if a.Late() != b.Late() {
			return map[bool]int{true: -1, false: 1}[a.Late()]
		}
		return strings.Compare(strings.ToLower(a.School), strings.ToLower(b.School))
	})
	return list, nil
}

func (s *Service) payDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	list, err := s.paying(c)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return desk.Informs("Record repayment", "", desk.Line("None of your loans is waiting for a payment.")), nil
	}
	chosen := c.Query.Get("loan")
	at := slices.IndexFunc(list, func(l Loan) bool { return l.ID == chosen })
	items := []*desk.Item{}
	sub := ""
	if at >= 0 {
		l := list[at]
		sub = l.School + ", " + l.Ref
		items = append(items, desk.Note(standing(l), map[bool]string{true: "warning", false: "info"}[l.Late()]))
	}
	options := []*screensv1.DrawerOption{{Label: "Choose"}}
	for _, l := range list {
		options = append(options, &screensv1.DrawerOption{Value: l.ID, Label: l.School + ", " + l.Ref, Detail: standing(l)})
	}
	expects := ""
	if at >= 0 {
		if l := list[at]; l.Overdue > 0 {
			expects = desk.Thousands(l.Overdue.Whole())
		} else if l.NextAmount > 0 {
			expects = desk.Thousands(l.NextAmount.Whole())
		}
	}
	paid := desk.Input("money", "amount", "Amount received ("+homecountry.Currency+")", "", true)
	if expects != "" {
		paid.GetField().Placeholder = "Expected: " + expects
	}
	if at < 0 {
		chosen = ""
	}
	items = append(items, desk.Select("loan", "School and loan", chosen, true, options), paid,
		capped(desk.Day("received", "Received on", today(c.Now).Format(time.DateOnly), true, ""), today(c.Now)),
		desk.Input("text", "reference", "Receipt or bank number", "", true),
		desk.Line("The payment goes to the oldest amount due first, and to interest before principal."))
	return desk.Form("Record repayment", sub, "Save payment", items...), nil
}

func (s *Service) pay(c *desk.Call) (desk.Answer, error) {
	if !c.May(permPay) {
		return desk.Answer{}, desk.Refuse(desk.NoPage)
	}
	list, err := s.paying(c)
	if err != nil {
		return desk.Answer{}, err
	}
	at := slices.IndexFunc(list, func(l Loan) bool { return l.ID == c.Values.Text("loan") })
	if at < 0 {
		return desk.Answer{}, desk.Refuse("Choose the school and loan.")
	}
	l := list[at]
	got, err := typed(c.Values.Text("amount"), "The amount received")
	if err != nil {
		return desk.Answer{}, err
	}
	on, ok := desk.ISODay(c.Values.Text("received"))
	if !ok || on.After(today(c.Now)) {
		return desk.Answer{}, desk.Refuse("Give the day the money was received. It cannot be in the future.")
	}
	reference := c.Values.Text("reference")
	if reference == "" || len([]rune(reference)) > 120 {
		return desk.Answer{}, desk.Refuse("Give the receipt or bank number.")
	}
	// One payment at a time on a loan, so that two do not settle the same
	// installment.
	if _, err := c.Exec(`SELECT pg_advisory_xact_lock(hashtext('bt-pay:' || $1))`, l.ID); err != nil {
		return desk.Answer{}, err
	}
	// A receipt is recorded once. One recorded wrongly and reversed may be
	// recorded again: its number then says which time this is.
	var held, used int
	if _, err := c.One(`SELECT count(*) FILTER (WHERE NOT EXISTS (SELECT 1 FROM bt_repayment_transaction r WHERE r.reversal_of_id = t.id)), count(*) FROM bt_repayment_transaction t
WHERE t.loan_id = $1 AND t.kind = 'payment' AND lower(regexp_replace(t.external_reference, ' \([0-9]+\)$', '')) = lower($2)`, []any{l.ID, reference}, &held, &used); err != nil {
		return desk.Answer{}, err
	}
	if held > 0 {
		return desk.Answer{}, desk.Refuse("A payment with the number %s is already recorded on this loan.", reference)
	}
	if used > 0 {
		reference = fmt.Sprintf("%s (%d)", reference, used+1)
	}
	_, book, _, err := loans.NewStore(s.pool).LedgerBook(c, l.ID)
	if err != nil {
		return desk.Answer{}, err
	}
	split, over := ledger.Allocate(got, book.Installments, book.AllocatedAsOf(time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)), ledger.DefaultOrder)
	if over > 0 {
		return desk.Answer{}, desk.Refuse("%s is more than this loan still asks for, which is %s. Check the amount and the loan.", amount(got), amount(got-over))
	}
	parts := make([]map[string]string, len(split))
	var principal, interest ledger.Money
	for i, a := range split {
		parts[i] = map[string]string{"installment_id": a.InstallmentID, "component": string(a.Component), "amount": a.Amount.String()}
		if a.Component == ledger.Principal {
			principal += a.Amount
		} else {
			interest += a.Amount
		}
	}
	body, err := json.Marshal(parts)
	if err != nil {
		return desk.Answer{}, err
	}
	var id string
	if _, err := c.One(`SELECT gateway_loans_ledger.post_repayment($1, $2, $3, '', $4::numeric, $5::date, $5::date, $6::jsonb, $7)`,
		[]any{l.ID, "web:" + cuid.New(), reference, got.String(), on.Format(time.DateOnly), string(body), c.Person.UserID}, &id); err != nil {
		return desk.Answer{}, said(err)
	}
	if err := c.Audit("bt.repayment.recorded", "MfiLoan", l.ID, map[string]any{"transaction_id": id, "amount": got.String(), "reference": reference, "principal": principal.String()}); err != nil {
		return desk.Answer{}, err
	}
	after, found, err := s.within(c, l.ID)
	if err != nil || !found {
		return desk.Answer{Message: "Payment saved."}, err
	}
	words := fmt.Sprintf("Payment of %s saved: %s to principal, %s to interest and fees. ", amount(got), amount(principal), amount(interest))
	switch {
	case after.Status == repaid:
		words += "The loan is fully repaid."
	case after.Late():
		words += amount(after.Overdue) + " is still overdue. Principal left: " + amount(after.Outstanding) + "."
	default:
		words += "Principal left: " + amount(after.Outstanding) + "."
	}
	if !after.Late() {
		if err := c.Settle("bt.loan.arrears_threshold", "MfiLoan", l.ID); err != nil {
			return desk.Answer{}, err
		}
	}
	return desk.Answer{Message: words, Redirect: LoansPath + "/" + l.ID}, nil
}

// within reads one loan in the save's own transaction.
func (s *Service) within(c *desk.Call, id string) (Loan, bool, error) {
	list, err := Read(c, c.Q, c.Person, c.Now, func(a *btportfolio.Args) string { return " AND l.id = " + a.Add(id) })
	if err != nil || len(list) == 0 {
		return Loan{}, false, err
	}
	return list[0], true, nil
}

// asked is the loan a route names, which the person may see.
func (s *Service) asked(c *desk.Call) (Loan, error) {
	l, found, err := s.within(c, c.Args[0])
	if err == nil && !found {
		err = desk.Refuse("This loan is not one of yours.")
	}
	return l, err
}

type payment struct {
	ID, Kind, Amount, Reference, By, Reason string
	On                                      time.Time
	Reversed                                bool
}

const paymentsSQL = `SELECT t.id, t.kind, t.amount::text, t.external_reference, COALESCE(u.name, ''), t.reason, t.value_date,
  EXISTS (SELECT 1 FROM bt_repayment_transaction r WHERE r.reversal_of_id = t.id)
FROM bt_repayment_transaction t LEFT JOIN "user" u ON u.id = t.posted_by WHERE t.loan_id = $1`

func (s *Service) reversing(c *desk.Call) (Loan, payment, error) {
	l, err := s.asked(c)
	if err != nil {
		return l, payment{}, err
	}
	list, err := desk.Rows[payment](c, paymentsSQL+` AND t.id = $2`, l.ID, c.Args[1])
	if err != nil {
		return l, payment{}, err
	}
	if len(list) == 0 || list[0].Kind != "payment" || list[0].Reversed {
		return l, payment{}, desk.Refuse("This payment cannot be reversed: it is already reversed, or is not a payment.")
	}
	return l, list[0], nil
}

func (s *Service) reverseDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	l, x, err := s.reversing(c)
	if err != nil {
		return nil, err
	}
	m, err := ledger.ParseMoney(x.Amount)
	if err != nil {
		return nil, err
	}
	return desk.Form("Reverse payment", l.School+", "+l.Ref, "Reverse payment", desk.Facts("Amount", amount(m), "Received on", day(&x.On), "Number", x.Reference),
		desk.Note("The balance goes back to what it was. The payment and its reversal both stay in the history.", "warning"),
		desk.Area("reason", "Why it is reversed", "", true, 500, "")), nil
}

func (s *Service) reverse(c *desk.Call) (desk.Answer, error) {
	l, x, err := s.reversing(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if !c.May(permReverse) {
		return desk.Answer{}, desk.Refuse(desk.NoPage)
	}
	if c.Values.Text("reason") == "" {
		return desk.Answer{}, desk.Refuse("Say why the payment is reversed.")
	}
	var id string
	if _, err := c.One(`SELECT gateway_loans_ledger.reverse_repayment($1, $2, $3, $4, '', $5)`,
		[]any{x.ID, "web:" + cuid.New(), c.Values.Text("reason"), "Reversal of " + x.Reference, c.Person.UserID}, &id); err != nil {
		return desk.Answer{}, said(err)
	}
	if err := c.Audit("bt.repayment.reversed", "MfiLoan", l.ID, map[string]any{"transaction_id": x.ID, "reversal_id": id, "reason": c.Values.Text("reason")}); err != nil {
		return desk.Answer{}, err
	}
	after, _, err := s.within(c, l.ID)
	return desk.Answer{Message: "Payment reversed. Principal left: " + amount(after.Outstanding) + "."}, err
}
