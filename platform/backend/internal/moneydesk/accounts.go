package moneydesk

import (
	"fmt"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/closurepages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/moneynotice"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/plreview"
)

// advance is an advance as its accountability's decisions read it.
type advance struct {
	ID, Status, Type, Owner, OwnerName, NetSuite    string
	Amount                                          int64
	Disbursed, Accounted, Returned, Reimbursed      *int64
	Verified                                        bool
	Activity, ActivityStatus, IAStatus, Label, Note string
	// AgreedBy is the Program Lead (or country leader) who approved it.
	AgreedBy, AgreedName string
}

var advanceSQL = `SELECT r.id, r.status, COALESCE(r.advance_type, ''), COALESCE(r.responsible_user_id, ''),
  COALESCE(NULLIF(u.name, ''), 'a staff member'), TRIM(COALESCE(r.accountability_netsuite_id, '')), COALESCE(r.amount, 0), r.disbursed_amount,
  r.accounted_amount, r.returned_amount, r.reimbursed_amount, r.return_verified_at IS NOT NULL, r.activity_id, a.status,
  COALESCE(a.ia_verification_status, ''), COALESCE(l.label, ''), COALESCE(r.last_note, ''),
  COALESCE(r.accountability_pl_approved_by, ''), COALESCE(NULLIF(pl.name, ''), 'the Program Lead')
  FROM advance_request r JOIN activity a ON a.id = r.activity_id LEFT JOIN activity_schedule_cost_line l ON l.id = r.budget_line_id
  LEFT JOIN "user" u ON u.id = r.responsible_user_id LEFT JOIN "user" pl ON pl.id = r.accountability_pl_approved_by WHERE `

func (a *advance) disbursed() int64 {
	if a.Disbursed != nil {
		return *a.Disbursed
	}
	if a.Type == "self_funded" {
		return 0
	}
	return a.Amount
}

func (a *advance) accounted() int64 { return pick(a.Accounted, 0) }
func (a *advance) returned() int64  { return pick(a.Returned, 0) }

// due is what a claim is owed: the spend less what was already paid out,
// plus anything given back.
func (a *advance) due() int64 { return a.accounted() - a.disbursed() + a.returned() }

// short is what was neither spent nor given back.
func (a *advance) short() int64 { return max(a.disbursed()-a.accounted()-a.returned(), 0) }

// unagreed is why an accountant may not accept a's shortfall, or "". The
// owner's rule (2026-12-26): the one who had the money explains it, the lead
// agrees, and then the accountant clears it. Three people, never one.
func (a *advance) unagreed(accountant string) string {
	switch {
	case a.short() == 0:
		return ""
	case strings.TrimSpace(a.Note) == "":
		return "Cannot clear — " + ugx(a.short()) + " was neither spent nor returned, and nobody has explained it."
	case a.AgreedBy == "" || a.AgreedBy == a.Owner:
		return "Cannot clear — " + ugx(a.short()) + " was neither spent nor returned, and the Program Lead has not agreed to the explanation."
	case accountant == a.AgreedBy || accountant == a.Owner:
		return "Cannot clear — someone else must accept this explanation: you have already had a part in it."
	}
	return ""
}

func (a *advance) worked() bool {
	return a.IAStatus == "confirmed" || a.ActivityStatus == "ia_verified" || a.ActivityStatus == "closed"
}

func (a *advance) tell(c *desk.Call, event, title, body string) {
	tell(c, "AdvanceRequest", a.ID, event, title, body, a.Owner)
}

func readAdvance(c *desk.Call, id string) (*advance, error) {
	a, err := one[advance](c, advanceSQL+`r.id = $1`, id)
	if err == nil && a == nil {
		err = missing("Advance request")
	}
	return a, err
}

func lockedAdvance(c *desk.Call, id string) (*advance, error) {
	if err := hold(c, "advance", id); err != nil {
		return nil, err
	}
	return readAdvance(c, id)
}

// reviewer is _require_accountability_approver.
func (a *advance) reviewer(c *desk.Call) error {
	if err := withheld(c, "Approving a fund accountability"); err != nil {
		return err
	}
	if a.Owner == c.Person.UserID {
		return desk.Refuse("You cannot approve your own accountability.")
	}
	var role string
	if _, err := c.One(`SELECT COALESCE(active_role, '') FROM "user" WHERE id = $1`, []any{a.Owner}, &role); err != nil {
		return err
	}
	if orgstructure.SpendsForRegion(role) {
		return vicePresident(c, a.Owner)
	}
	if c.Is("Admin") || countryAuthority(c) {
		return nil
	}
	if !c.Is(lead) {
		return desk.Refuse("Only the owner's Program Lead (or country leadership) can act on this accountability.")
	}
	mine, err := supervises(c, a.Owner)
	if err == nil && !mine {
		err = desk.Refuse("This accountability belongs to another Program Lead's team.")
	}
	return err
}

func (a *advance) waiting() bool {
	return a.Status == "accountability_pl_pending" || a.Status == "reimbursement_pl_pending"
}

func review(c *desk.Call, a *advance, reason any) (now string, err error) {
	_, err = c.One(`SELECT gateway_money_desk.review_accounts($1, $2, $3, $4)`, []any{a.ID, c.Person.UserID, reason, c.Now}, &now)
	return now, err
}

// approveAccountsDrawer asks the lead to agree, with what they agree to.
func (s *Service) approveAccountsDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, err := readAdvance(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	if err := a.reviewer(c); err != nil {
		return nil, err
	}
	items := []*desk.Item{desk.Facts("Activity cost", a.Label, "Given", ugx(a.disbursed()), "Spent", ugx(a.accounted()), "Returned", ugx(a.returned()))}
	if a.short() > 0 {
		items = append(items, desk.Note(ugx(a.short())+" was neither spent nor returned. "+a.OwnerName+" explained: “"+a.Note+
			"” Approve only if you agree. The Accountant then decides whether to accept it.", "warning"))
	}
	items = append(items, desk.Note("You confirm the money is accounted for. It goes to the Accountant to clear.", "info"))
	return desk.Form("Approve Accountability", a.OwnerName, "Approve", items...), nil
}

// approveAccounts is advance_service.pl_approve_accountability.
func (s *Service) approveAccounts(c *desk.Call) (desk.Answer, error) {
	a, err := lockedAdvance(c, c.Args[0])
	if err != nil {
		return desk.Answer{}, err
	}
	if !a.waiting() {
		return desk.Answer{}, desk.Refuse("Nothing to approve — this accountability is not awaiting PL approval.")
	}
	if err := a.reviewer(c); err != nil {
		return desk.Answer{}, err
	}
	routed, err := review(c, a, nil)
	if err != nil {
		return desk.Answer{}, err
	}
	accounted := any(nil)
	if a.Accounted != nil {
		accounted = *a.Accounted
	}
	if err := c.Audit("advance_request.pl_approve_accountability", "AdvanceRequest", a.ID,
		map[string]any{"accounted": accounted, "routed_to": routed}); err != nil {
		return desk.Answer{}, err
	}
	body, ready := "Your accountability was approved and sent to the Accountant.", "Accountability ready for review"
	if routed == "reimbursement_submitted" {
		body, ready = "Your reimbursement claim was approved and sent to the Accountant.", "Reimbursement claim ready to pay"
	}
	a.tell(c, "accountability_pl_approved", "Accountability approved by your Program Lead", body)
	return desk.Answer{Message: "Accountability approved and sent to the Accountant."},
		tellAccountants(c, "AdvanceRequest", a.ID, "advance_accountability_ready", ready,
			ugx(a.accounted())+" from "+a.OwnerName+" cleared PL approval.")
}

func (s *Service) returnAccountsDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, err := readAdvance(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	if err := a.reviewer(c); err != nil {
		return nil, err
	}
	return desk.Form("Return Accountability", a.OwnerName, "Return for correction",
		desk.Facts("Activity cost", a.Label, "Spent", ugx(a.accounted()), "Returned", ugx(a.returned()), "NetSuite code", a.NetSuite),
		desk.Area("reason", "Reason for return", "", true, 512, "What the owner should correct…")), nil
}

// returnAccounts is advance_service.pl_return_accountability.
func (s *Service) returnAccounts(c *desk.Call) (desk.Answer, error) {
	reason := c.Values.Text("reason")
	if reason == "" {
		return desk.Answer{}, desk.Refuse(noReason)
	}
	a, err := lockedAdvance(c, c.Args[0])
	if err != nil {
		return desk.Answer{}, err
	}
	if !a.waiting() {
		return desk.Answer{}, desk.Refuse("Nothing to return — this accountability is not awaiting PL approval.")
	}
	if err := a.reviewer(c); err != nil {
		return desk.Answer{}, err
	}
	if _, err := review(c, a, cut(reason, 512)); err != nil {
		return desk.Answer{}, err
	}
	if err := c.Audit("advance_request.pl_return_accountability", "AdvanceRequest", a.ID, map[string]any{"reason": reason}); err != nil {
		return desk.Answer{}, err
	}
	a.tell(c, "accountability_pl_returned", "Accountability returned by your Program Lead", "Correct and resubmit. Reason: "+reason)
	return desk.Answer{Message: "Accountability returned for correction."}, nil
}

// weekAdvances are a week's advances in its lines' order.
func weekAdvances(c *desk.Call, request string, pending bool) ([]advance, error) {
	where := `r.budget_line_id IN (SELECT activity_budget_line_id FROM weekly_fund_request_line WHERE weekly_fund_request_id = $1)`
	if pending {
		where += ` AND r.status = 'accountability_pending'`
	}
	return desk.Rows[advance](c, advanceSQL+where+` ORDER BY r.created_at, r.id`, request)
}

// clearWeek is confirm_accountability_action: every submitted accountability
// of the week verified and cleared, and the week closed once all are.
func (s *Service) clearWeek(c *desk.Call, id string) error {
	if err := hold(c, "week", id); err != nil {
		return err
	}
	w, err := week(c, id)
	if err != nil {
		return err
	}
	pending, err := weekAdvances(c, id, true)
	if err != nil {
		return err
	}
	if len(pending) == 0 {
		return desk.Refuse("No submitted accountability awaits review on this request.")
	}
	var spent, back, owed, short int64
	for i := range pending {
		a := &pending[i]
		if err := clearAccounts(c, a.ID); err != nil {
			return err
		}
		spent, back, owed = spent+a.accounted(), back+a.returned(), owed+max(a.accounted()-a.disbursed(), 0)
		short += a.short()
	}
	if _, err = c.Exec(`SELECT gateway_money_desk.close_week($1, $2)`, id, c.Now); err != nil {
		return err
	}
	body := fmt.Sprintf("The Accountant cleared your accountability for the week of %s: %s spent, %s returned.", w.Start.Format("02 Jan"), ugx(spent), ugx(back))
	if owed > 0 {
		body += " " + ugx(owed) + " is owed to you and will be paid back."
	}
	if short > 0 {
		body += " Your explanation for the other " + ugx(short) + " was accepted."
	}
	w.tell(c, "accountability_cleared", "Accountability cleared", body)
	return nil
}

// clearAccounts is verify_return and approve_accountability.
func clearAccounts(c *desk.Call, id string) error {
	a, err := lockedAdvance(c, id)
	if err != nil {
		return err
	}
	if a.Status != "accountability_pending" {
		return desk.Refuse("Nothing to approve — advance is not pending accountability.")
	}
	if a.returned() != 0 {
		if _, err := c.Exec(`SELECT gateway_money_desk.verify_return($1, $2, $3)`, a.ID, c.Person.UserID, c.Now); err != nil {
			return err
		}
		var reference *string
		if _, err := c.One(`SELECT return_reference FROM advance_request WHERE id = $1`, []any{a.ID}, &reference); err != nil {
			return err
		}
		if err := c.Audit("advance_request.verify_return", "AdvanceRequest", a.ID,
			map[string]any{"returned_amount": a.returned(), "reference": reference}); err != nil {
			return err
		}
		a.Verified = true
	}
	short, explained := a.short(), false
	if short > 0 {
		if said := a.unagreed(c.Person.UserID); said != "" {
			return desk.Refuse("%s", said)
		}
		if !c.Values.On("accept_short") {
			return desk.Refuse("Tick that you accept the explanation for the money that was neither spent nor returned, or return the accountability.")
		}
		explained = true
	}
	calledOff := a.ActivityStatus == "cancelled" || a.ActivityStatus == "deferred"
	over := a.accounted() - a.disbursed()
	switch {
	case a.NetSuite == "":
		return desk.Refuse("Cannot clear — no NetSuite Code on this accountability submission.")
	case !a.worked() && !calledOff:
		return desk.Refuse("Cannot final-clear — IA has not verified this activity yet. Finance clearance requires IA verification.")
	case over < 0 && !a.Verified && !explained:
		return desk.Refuse("Cannot clear — the returned funds have not been verified by the Accountant yet (verify the return first).")
	case over <= 0 && a.accounted() != a.disbursed()-a.returned()-short+pick(a.Reimbursed, 0):
		return desk.Refuse("Cannot clear — accounted amount does not reconcile with disbursed minus returned plus reimbursed. Critical finance error.")
	}
	if _, err := c.Exec(`SELECT gateway_money_desk.clear_accounts($1, $2, $3)`, a.ID, over <= 0, c.Now); err != nil {
		return err
	}
	// The activity is saved only once its last line is accounted for.
	var saved bool
	if _, err := c.One(`SELECT updated_at = $2 FROM activity WHERE id = $1`, []any{a.Activity, c.Now}, &saved); err != nil {
		return err
	}
	closes(c, moneynotice.AccountsCleared, "AdvanceRequest", a.ID)
	if saved {
		if err := plreview.RaiseSaved(c, c.Tx(), a.Activity, c.Now); err != nil {
			return err
		}
	}
	if over > 0 {
		return c.Audit("advance_request.route_to_reimbursement", "AdvanceRequest", a.ID,
			map[string]any{"reimbursement_due": over, "activity_id": a.Activity})
	}
	record := map[string]any{"accounted_amount": a.accounted(), "activity_id": a.Activity}
	if explained {
		record["not_returned"], record["explanation"], record["agreed_by"] = short, a.Note, a.AgreedBy
	}
	return c.Audit("advance_request.approve_accountability", "AdvanceRequest", a.ID, record)
}

// reimburse is process_reimbursement_action and advance_service.reimburse.
func reimburse(c *desk.Call, id string) error {
	amount, given, ok := whole(c.Values.Text("amount"))
	if !ok {
		return desk.Refuse("Reimbursed amount must be a whole number of %s.", homecountry.Currency)
	}
	a, err := lockedAdvance(c, id)
	if err != nil {
		return err
	}
	if !given {
		amount = a.due()
	}
	switch {
	case a.Status != "reimbursement_submitted":
		return desk.Refuse("Only a submitted reimbursement claim can be reimbursed.")
	case !a.worked():
		return desk.Refuse("Cannot reimburse — IA has not verified this activity yet. Reimbursement requires IA verification that the work was done.")
	case a.due() <= 0:
		return desk.Refuse("Nothing to reimburse — the accounted spend does not exceed the amount already disbursed for this advance.")
	case amount != a.due():
		return desk.Refuse("%s", "Reimbursed amount must be positive and equal to the reimbursement due ("+ugx(a.due())+
			") — the accounted spend less the amount already disbursed, plus any amount returned.")
	}
	if _, err := c.Exec(`SELECT gateway_money_desk.reimburse($1, $2, $3, $4, 'bank_transfer', $5, $6)`,
		a.ID, amount, c.Values.Text("netsuite_id"), c.Person.UserID, c.Values.Text("reference"), c.Now); err != nil {
		return err
	}
	return c.Audit("advance_request.reimburse", "AdvanceRequest", a.ID, map[string]any{"reimbursed_amount": amount, "activity_id": a.Activity})
}

// actionDrawer is finance_action_drawer_view.
func (s *Service) actionDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	if !c.Is(accountant, "Admin") {
		return nil, desk.Refuse(unauthorized)
	}
	action := c.Query.Get("action")
	switch action {
	case "disburse_advance", "confirm_accountability", "return_correction":
		w, err := week(c, c.Query.Get("request_id"))
		if err != nil {
			return nil, err
		}
		under := "Week of " + w.Start.Format("2006-01-02")
		switch action {
		case "disburse_advance":
			amount := desk.Input("number", "amount", "Disbursed amount ("+homecountry.Currency+")", itoa(w.Total), true)
			amount.GetField().Min, amount.GetField().Max = ptr(1), ptr(float64(w.Total))
			return desk.Form("Disburse advance to "+w.OwnerName, under, "Disburse advance", amount,
				desk.Select("method", "Disbursement method", "mobile_money", true, desk.Choices{{"mobile_money", "Mobile Money"},
					{"bank_transfer", "Bank Transfer"}, {"cash", "Cash / Petty Cash"}}.Options("")),
				hinted(desk.Input("text", "reference", "Payment reference", "", true), "e.g. TXN-123456789")), nil
		case "return_correction":
			return desk.Form("Return "+w.OwnerName+"'s advance for correction", under, "Return for correction",
				desk.Area("reason", "Reason for return", "", true, 500, "e.g. Missing receipts, incorrect amount…")), nil
		}
		return clearDrawer(c, w, under)
	case "clear_partner_payment":
		return s.partnerDrawer(c, c.Query.Get("activity_id"))
	case "process_reimbursement":
		a, err := readAdvance(c, c.Query.Get("advance_id"))
		if err != nil {
			return nil, err
		}
		// The one payable figure, where the existing drawer offers the
		// advance's own amount and the save then refuses it.
		return desk.Form("Process reimbursement", a.OwnerName, "Process reimbursement",
			hinted(desk.Input("text", "netsuite_id", "NetSuite expense ID", a.NetSuite, true), "e.g. EXP-200394"),
			desk.Input("number", "amount", "Reimbursement amount ("+homecountry.Currency+")", itoa(a.due()), true),
			hinted(desk.Input("text", "reference", "Transaction reference", "", true), "e.g. Mobile money transaction ID")), nil
	}
	return nil, desk.Refuse("Unknown action.")
}

func clearDrawer(c *desk.Call, w *weekly, under string) (*screensv1.PageDrawer, error) {
	pending, err := weekAdvances(c, w.ID, true)
	if err != nil {
		return nil, err
	}
	var paid, spent, back int64
	codes, lines, note := []string{}, []string{}, ""
	for i := range pending {
		a := &pending[i]
		paid, spent, back = paid+a.disbursed(), spent+a.accounted(), back+a.returned()
		code := a.NetSuite
		if code == "" {
			code = "no code"
		} else if !desk.Among(code, codes...) {
			codes = append(codes, code)
		}
		lines = append(lines, a.Label, ugx(a.accounted())+" spent · "+ugx(a.returned())+" returned · "+code)
		if note == "" {
			note = a.Note
		}
	}
	shown := strings.Join(codes, ", ")
	if shown == "" {
		shown = "Missing"
	}
	facts := []string{"Disbursed", ugx(paid), "Accounted spent", ugx(spent), "Returned balance", ugx(back), "NetSuite code", shown}
	if note != "" {
		facts = append(facts, "Variance note", note)
	}
	items := []*desk.Item{desk.Heading("Submitted accountability"), desk.Facts(facts...), desk.Lines(lines...)}
	var short int64
	for i := range pending {
		a := &pending[i]
		if a.short() == 0 {
			continue
		}
		if said := a.unagreed(c.Person.UserID); said != "" {
			items = append(items, desk.Note(said, "warning"))
			continue
		}
		short += a.short()
		items = append(items, desk.Note(a.Label+": "+ugx(a.short())+" was neither spent nor returned. "+a.OwnerName+" explained: “"+a.Note+"” "+a.AgreedName+" agreed.", "warning"))
	}
	if short > 0 {
		items = append(items, desk.Tick("accept_short", "I accept the explanation for "+ugx(short)+" not returned", false,
			"The amount is recorded with your name, the explanation and who agreed. It cannot be undone."))
	}
	items = append(items, desk.Note("Clearing is blocked while the NetSuite code is missing or IA has not verified the activity.", "info"))
	return desk.Form("Confirm accountability for "+w.OwnerName, under, "Confirm clearance", items...), nil
}

// action saves whichever finance action the drawer opened on.
func (s *Service) action(c *desk.Call) (desk.Answer, error) {
	if !c.May(payAct) {
		return desk.Answer{}, desk.Refuse(unauthorized)
	}
	request := c.Query.Get("request_id")
	switch c.Query.Get("action") {
	case "disburse_advance":
		return desk.Answer{Message: "Advance disbursed. The owner has been asked to confirm receipt."}, payWeek(c, request)
	case "return_correction":
		reason := c.Values.Text("reason")
		if reason == "" {
			return desk.Answer{}, desk.Refuse(noReason)
		}
		if len([]rune(reason)) > 500 {
			return desk.Answer{}, desk.Refuse(longReason)
		}
		w, err := lockedWeek(c, request)
		if err != nil {
			return desk.Answer{}, err
		}
		return desk.Answer{Message: "Weekly advance request returned to its owner for correction."}, s.fromAccounts(c, w, reason)
	case "confirm_accountability":
		return desk.Answer{Message: "Accountability cleared."}, s.clearWeek(c, request)
	case "clear_partner_payment":
		return desk.Answer{Message: "Partner payment recorded."}, s.clearPartner(c, c.Query.Get("activity_id"))
	case "process_reimbursement":
		return desk.Answer{Message: "Reimbursement paid. The claimant has been asked to confirm receipt."}, reimburse(c, c.Query.Get("advance_id"))
	}
	return desk.Answer{}, desk.Refuse("Unknown action.")
}

// eligible is ClosureEligibilityService.is_eligible.
func eligible(c *desk.Call, activityID string) (bool, error) {
	return closurepages.Evaluate(c, c.Tx(), activityID, c.Now)
}
