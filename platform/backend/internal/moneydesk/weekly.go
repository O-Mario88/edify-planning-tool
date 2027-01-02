package moneydesk

import (
	"fmt"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/disbursements"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

// weekly is a weekly fund request as its decisions read it.
type weekly struct {
	ID, Status, Owner, OwnerName string
	Total                        int64
	Start, End                   time.Time
}

var weeklySQL = `SELECT w.id, COALESCE(w.status, ''), w.responsible_user, COALESCE(NULLIF(u.name, ''), 'a staff member'), w.total_amount,
  w.week_start_date, w.week_end_date FROM weekly_fund_request w LEFT JOIN "user" u ON u.id = w.responsible_user WHERE w.id = $1`

func week(c *desk.Call, id string) (*weekly, error) {
	w, err := one[weekly](c, weeklySQL, id)
	if err == nil && w == nil {
		err = missing("Weekly fund request")
	}
	return w, err
}

func lockedWeek(c *desk.Call, id string) (*weekly, error) {
	if err := hold(c, "week", id); err != nil {
		return nil, err
	}
	return week(c, id)
}

func (w *weekly) span() string { return span(w.Start, w.End) }

func (w *weekly) audit(c *desk.Call, action string, more map[string]any) error {
	payload := map[string]any{"week_start": w.Start.Format(time.DateOnly), "total": w.Total}
	for k, v := range more {
		payload[k] = v
	}
	return c.Audit(action, "WeeklyFundRequest", w.ID, payload)
}

func (w *weekly) tell(c *desk.Call, event, title, body string) {
	tell(c, "WeeklyFundRequest", w.ID, event, title, body, w.Owner)
}

// stage is _require_weekly_approver: whose turn the request is at, for a
// person who may act on it there.
func (w *weekly) stage(c *desk.Call) (string, error) {
	if w.Status != "submitted_to_pl" && w.Status != "submitted_to_cd" && w.Status != orgstructure.WithVicePresident {
		return "", desk.Refuse("%s", "Request is not awaiting approval (status '"+w.Status+"').")
	}
	if w.Owner == c.Person.UserID {
		return "", desk.Refuse("You cannot approve your own fund request.")
	}
	if err := withheld(c, "Deciding a weekly advance request"); err != nil {
		return "", err
	}
	if w.Status == orgstructure.WithVicePresident {
		if err := vicePresident(c, w.Owner); err != nil {
			return "", err
		}
		return "rvp", nil
	}
	if w.Status == "submitted_to_cd" {
		if !countryAuthority(c) {
			return "", desk.Refuse("Only the Country Director can act on this request.")
		}
		return "cd", nil
	}
	if countryAuthority(c) {
		return "pl", nil
	}
	if !c.Is(lead) {
		return "", desk.Refuse("Only the owner's Program Lead can act on this request.")
	}
	mine, err := supervises(c, w.Owner)
	if err == nil && !mine {
		err = desk.Refuse("This request belongs to another Program Lead's team.")
	}
	return "pl", err
}

func (s *Service) approveWeekDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	w, err := week(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	if _, err := w.stage(c); err != nil {
		return nil, err
	}
	return desk.Form("Approve "+w.OwnerName+"'s weekly request", w.span(), "Approve", desk.Facts("Requested", ugx(w.Total)),
		desk.Note("It goes to the Accountant to disburse.", "info")), nil
}

// approveWeek is weekly_service.approve_weekly_request.
func (s *Service) approveWeek(c *desk.Call) (desk.Answer, error) {
	return desk.Answer{Message: "Weekly fund request approved and sent to the Accountant."}, approveWeek(c, c.Args[0])
}

func approveWeek(c *desk.Call, id string) error {
	w, err := lockedWeek(c, id)
	if err != nil {
		return err
	}
	stage, err := w.stage(c)
	if err != nil {
		return err
	}
	if _, err := c.Exec(`SELECT gateway_money_desk.approve_week($1, $2)`, id, c.Now); err != nil {
		return err
	}
	if err := w.audit(c, "weekly_fund_request.approve", map[string]any{"stage": stage}); err != nil {
		return err
	}
	w.tell(c, "weekly_fund_request_approved", "Weekly fund request approved",
		"Your weekly fund request ("+w.span()+") was approved and sent to the Accountant for disbursement.")
	return tellAccountants(c, "WeeklyFundRequest", w.ID, "weekly_fund_request_ready", "Weekly fund request ready to disburse",
		"An approved weekly fund request ("+w.span()+", "+ugx(w.Total)+") is ready for disbursement.")
}

func (s *Service) returnWeekDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	w, err := week(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	if w.Status == "confirmed_for_advance" {
		if !c.May(payAct) {
			return nil, desk.Refuse("Only the Accountant can return an approved request.")
		}
	} else if _, err := w.stage(c); err != nil {
		return nil, err
	}
	return desk.Form("Return "+w.OwnerName+"'s weekly request", w.span(), "Return for correction",
		desk.Facts("Requested", ugx(w.Total)),
		desk.Area("reason", "Reason for return", "", true, 500, "What the owner should correct…")), nil
}

func (s *Service) returnWeek(c *desk.Call) (desk.Answer, error) {
	return desk.Answer{Message: "Weekly advance request returned to its owner for correction."}, s.sendBack(c, c.Args[0], c.Values.Text("reason"))
}

// sendBack is weekly_service.return_weekly_request.
func (s *Service) sendBack(c *desk.Call, id, reason string) error {
	switch {
	case reason == "":
		return desk.Refuse(noReason)
	case len([]rune(reason)) > 500:
		return desk.Refuse(longReason)
	}
	w, err := lockedWeek(c, id)
	if err != nil {
		return err
	}
	if w.Status == "confirmed_for_advance" {
		return s.fromAccounts(c, w, reason)
	}
	stage, err := w.stage(c)
	if err != nil {
		return err
	}
	// The status names the step after the Program Lead's; the audit names
	// whose it was.
	to := "returned_by_cd"
	if stage == "pl" {
		to = "returned_by_pl"
	}
	if _, err := c.Exec(`SELECT gateway_money_desk.return_week($1, $2, $3, $4, $5)`, id, to, reason, c.Person.UserID, c.Now); err != nil {
		return err
	}
	if err := s.resplit(c, w.Owner, w.Start, w.End); err != nil {
		return err
	}
	if err := w.audit(c, "weekly_fund_request.return", map[string]any{"stage": stage, "reason": reason}); err != nil {
		return err
	}
	w.tell(c, "weekly_fund_request_returned", "Weekly fund request returned",
		"Your weekly fund request ("+w.span()+") was returned for correction. Reason: "+reason)
	return nil
}

// fromAccounts is disbursement_dashboard_service.return_weekly_request, the
// accountant's own return.
func (s *Service) fromAccounts(c *desk.Call, w *weekly, reason string) error {
	if !c.Is(accountant) {
		return desk.Refuse(onlyAccountant)
	}
	if w.Status != "confirmed_for_advance" {
		return desk.Refuse("%s", "Only a confirmed request can be returned by the accountant — this one is already "+disbursements.WeeklyStatus(w.Status, false, false, false)+".")
	}
	var moved int
	if _, err := c.One(`SELECT gateway_money_desk.return_week_from_accounts($1, $2, $3, $4)`,
		[]any{w.ID, reason, c.Person.UserID, c.Now}, &moved); err != nil {
		return err
	}
	if err := s.resplit(c, w.Owner, w.Start, w.End); err != nil {
		return err
	}
	if err := c.AuditRow(desk.Row{Action: "weekly_fund_request.return_by_accountant", Kind: "WeeklyFundRequest", ID: w.ID, Reason: reason,
		Payload: map[string]any{"reason": reason, "total_amount": w.Total, "advances_returned": moved}}); err != nil {
		return err
	}
	w.tell(c, "weekly_fund_request_returned", "Weekly fund request returned",
		"The Accountant returned your weekly request for correction. Reason: "+reason)
	return nil
}

// payWeek is weekly_service.disburse.
func payWeek(c *desk.Call, id string) error {
	if !c.May(payAct) {
		return desk.Refuse(onlyPays)
	}
	w, err := lockedWeek(c, id)
	if err != nil {
		return err
	}
	if w.Status != "confirmed_for_advance" {
		return desk.Refuse("Only a confirmed request can be disbursed by the accountant.")
	}
	amount, given, ok := whole(c.Values.Text("amount"))
	if !ok {
		return desk.Refuse("Enter the amount as a whole number of %s.", homecountry.Currency)
	}
	if !given || amount == 0 {
		amount = w.Total
	}
	if amount <= 0 || amount > w.Total {
		return desk.Refuse(badTotal)
	}
	method, reference := c.Values.Text("method"), c.Values.Text("reference")
	if method == "" {
		method = "mobile_money"
	}
	var barred int
	if _, err := c.One(`SELECT gateway_money_desk.pay_week($1, $2, $3, $4, $5, $6)`,
		[]any{id, amount, c.Person.UserID, method, reference, c.Now}, &barred); err != nil {
		return err
	}
	if err := barredLines(barred); err != nil {
		return err
	}
	if err := w.audit(c, "weekly_fund_request.disburse", map[string]any{"disbursed": amount, "method": method, "reference": reference}); err != nil {
		return err
	}
	w.tell(c, "weekly_fund_request_disbursed", "Funds disbursed — confirm receipt",
		ugx(amount)+" for your week of "+w.Start.Format("02 Jan")+" was disbursed via "+method+
			". Only click Fund Received after receiving the bank message and verifying the funds arrived.")
	return nil
}

// barredLines is lock_disbursable_advances' refusal.
func barredLines(n int) error {
	switch {
	case n < 0:
		return desk.Refuse("Cannot disburse — this request has no approved budget-line ledger.")
	case n > 0:
		return desk.Refuse("%s", fmt.Sprintf("Cannot disburse — %d of this request's budget lines are missing an approved advance or already had money released. "+
			"Reconcile the request before paying it.", n))
	}
	return nil
}
