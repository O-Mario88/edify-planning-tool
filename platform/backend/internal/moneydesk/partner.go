package moneydesk

import (
	"fmt"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/plreview"
)

// invoice is a partner's invoice as its decisions read it.
type invoice struct {
	ID, Status, Type, PartnerID, Partner, PartnerUser, Kind string
	Payable                                                 int64
	Start, End                                              time.Time
	Lead, LeadUser                                          string
}

func (i *invoice) typeName() string {
	if i.Type == "advance" {
		return "50% Advance Invoice"
	}
	return "Completed Work Invoice"
}

// period is period_label.
func (i *invoice) period() string {
	switch i.Kind {
	case "week":
		return "Week of " + i.Start.Format("02 Jan") + " – " + i.End.Format("02 Jan 2006")
	case "month":
		return i.Start.Format("January 2006")
	}
	return i.Start.Format("02 Jan") + " – " + i.End.Format("02 Jan 2006")
}

func (i *invoice) tellPartner(c *desk.Call, event, title, body string) {
	tell(c, "PartnerInvoice", i.ID, event, title, body, i.PartnerUser)
}

func readInvoice(c *desk.Call, locked bool) (*invoice, error) {
	if locked {
		if err := hold(c, "invoice", c.Args[0]); err != nil {
			return nil, err
		}
	}
	i, err := one[invoice](c, `SELECT i.id, i.status, i.invoice_type, i.partner_id, COALESCE(NULLIF(p.name, ''), i.partner_id), COALESCE(p.user_id, ''),
  i.period_kind, i.payable_amount, i.period_start, i.period_end, COALESCE(i.program_lead_staff_id, ''), COALESCE(sp.user_id, '')
  FROM partner_invoice i LEFT JOIN partner p ON p.id = i.partner_id LEFT JOIN staff_profile sp ON sp.id = i.program_lead_staff_id WHERE i.id = $1`, c.Args[0])
	if err == nil && i == nil {
		err = missing("Invoice")
	}
	return i, err
}

// reviewer is the PL stage's gate: the state, then _pl_may_act.
func (s *Service) reviewer(c *desk.Call, i *invoice) error {
	var leads map[string][]string
	if c.Is(lead) && i.Lead == "" {
		var err error
		if leads, err = s.visits.InvoiceLeads(c, i.ID); err != nil {
			return err
		}
	}
	return i.reviewed(c, leads[i.ID])
}

// reviewed is reviewer with the Leads of the invoice's schools at hand, for
// one that names no Lead of its own.
func (i *invoice) reviewed(c *desk.Call, leads []string) error {
	if i.Status != "submitted_to_pl" {
		return desk.Refuse("This invoice is not awaiting PL confirmation.")
	}
	if i.Lead != "" {
		leads = []string{i.LeadUser}
	}
	if c.Is(accountant, director, "Admin") || c.Is(lead) && desk.Among(c.Person.UserID, leads...) {
		return nil
	}
	return desk.Refuse("This invoice belongs to another Program Lead's team.")
}

// confirmInvoice is partner_invoices.confirm_invoice.
func (s *Service) confirmInvoice(c *desk.Call) (desk.Answer, error) {
	i, err := readInvoice(c, true)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := s.reviewer(c, i); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`SELECT gateway_money_desk.review_invoice($1, $2, NULL, $3)`, i.ID, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Invoice confirmed and sent to the Accountant."},
		tellAccountants(c, "PartnerInvoice", i.ID, "partner_invoice_confirmed", "PL-confirmed partner invoice — ready to pay",
			"A "+i.typeName()+" for "+ugx(i.Payable)+" was confirmed by the Program Lead. Download it from Partner Payments and disburse.")
}

func (s *Service) returnInvoiceDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	i, err := readInvoice(c, false)
	if err != nil {
		return nil, err
	}
	return desk.Form("Return Invoice", i.Partner+" · "+i.period(), "Return Invoice",
		desk.Area("reason", "Return reason", "", true, 512, "What the partner should correct…")), nil
}

// returnInvoice is partner_invoices.return_invoice.
func (s *Service) returnInvoice(c *desk.Call) (desk.Answer, error) {
	reason := c.Values.Text("reason")
	if reason == "" {
		return desk.Answer{}, desk.Refuse(noReason)
	}
	i, err := readInvoice(c, true)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := s.reviewer(c, i); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`SELECT gateway_money_desk.review_invoice($1, $2, $3, $4)`, i.ID, c.Person.UserID, cut(reason, 512), c.Now); err != nil {
		return desk.Answer{}, err
	}
	i.tellPartner(c, "partner_invoice_returned", "Your invoice was returned",
		"Your "+i.typeName()+" for "+i.period()+" was returned by the Program Lead: "+reason+". Correct and resubmit.")
	return desk.Answer{Message: "Invoice returned to the partner."}, nil
}

func (s *Service) payInvoiceDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	i, err := readInvoice(c, false)
	if err != nil {
		return nil, err
	}
	return desk.Form("Pay Invoice", i.Partner+" · "+i.period(), "Record Payment", desk.Facts("Invoice", i.typeName(), "Payable", ugx(i.Payable)),
		desk.Select("payment_method", "Payment method", "Bank Transfer", true, listed("Bank Transfer", "Mobile Money", "Cheque").Options("")),
		desk.Input("text", "payment_reference", "Payment reference", "", true)), nil
}

const invoiceFailed = "Invoice payment failed: "

// payInvoice is partner_invoices.pay_invoice: every activity on it paid, or
// none.
func (s *Service) payInvoice(c *desk.Call) (desk.Answer, error) {
	if !c.May(payAct) {
		return desk.Answer{}, desk.Refuse(unauthorized)
	}
	i, err := readInvoice(c, true)
	if err != nil {
		return desk.Answer{}, err
	}
	method, reference := c.Values.Text("payment_method"), c.Values.Text("payment_reference")
	if method == "" {
		method = "Bank Transfer"
	}
	switch {
	case i.Status == "paid":
		return desk.Answer{}, desk.Refuse(invoiceFailed + "This invoice is already paid.")
	case i.Status != "confirmed_by_pl":
		return desk.Answer{}, desk.Refuse(invoiceFailed + "The Program Lead must confirm this invoice before it is paid.")
	case reference == "":
		return desk.Answer{}, desk.Refuse(invoiceFailed + "Enter the payment reference for this transfer.")
	}
	items, err := desk.Rows[struct {
		ID, Activity, Instalment string
		Payable                  int64
	}](c, `SELECT id, activity_id, instalment, payable_amount FROM partner_invoice_item WHERE invoice_id = $1 ORDER BY created_at, id`, i.ID)
	if err != nil {
		return desk.Answer{}, err
	}
	var total int64
	for n, it := range items {
		id, err := s.payPartner(c, payment{Activity: it.Activity, Partner: i.Partner, Type: it.Instalment, Amount: it.Payable,
			Method: method, Reference: reference, Notes: fmt.Sprintf("Invoice %s · item %d", i.ID, n+1), Quiet: true})
		if said, ok := desk.Said(err); ok {
			return desk.Answer{}, desk.Refuse("%s", invoiceFailed+said)
		}
		if err != nil {
			return desk.Answer{}, err
		}
		if _, err := c.Exec(`SELECT gateway_money_desk.settle_invoice_item($1, $2, $3)`, it.ID, id, c.Now); err != nil {
			return desk.Answer{}, err
		}
		total += it.Payable
	}
	if _, err := c.Exec(`SELECT gateway_money_desk.settle_invoice($1, $2)`, i.ID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	i.tellPartner(c, "partner_invoice_paid", "Your invoice has been paid",
		ugx(total)+" was paid against your invoice for "+i.period()+". Check your account.")
	return desk.Answer{Message: fmt.Sprintf("Invoice paid — %d "+homecountry.Currency+" to the partner.", total)}, nil
}

// calledOff are the pieces of a confirmed invoice's work that were cancelled
// or rejected after it was sent, and how many pieces it has.
func (i *invoice) calledOff(c *desk.Call) (off []string, all int, err error) {
	rows, err := desk.Rows[struct {
		Name string
		Off  bool
	}](c, `SELECT COALESCE(NULLIF(a.activity_name_snapshot, ''), REPLACE(a.activity_type, '_', ' ')) || COALESCE(' · ' || sc.name, ''),
  a.status IN ('cancelled', 'rejected') OR a.deleted_at IS NOT NULL
  FROM partner_invoice_item it JOIN activity a ON a.id = it.activity_id LEFT JOIN school sc ON sc.id = a.school_id
  WHERE it.invoice_id = $1 ORDER BY it.created_at, it.id`, i.ID)
	for _, r := range rows {
		if r.Off {
			off = append(off, r.Name)
		}
	}
	return off, len(rows), err
}

// voidable is why an invoice may not be voided, or its cancelled work.
func (i *invoice) voidable(c *desk.Call) (off []string, all int, err error) {
	if !c.May(payAct) {
		return nil, 0, desk.Refuse(unauthorized)
	}
	if i.Status != "confirmed_by_pl" {
		return nil, 0, desk.Refuse("Only an invoice waiting to be paid can be voided.")
	}
	if off, all, err = i.calledOff(c); err == nil && len(off) == 0 {
		err = desk.Refuse("None of this invoice's work was cancelled. Pay it, or ask the Program Lead about it.")
	}
	return off, all, err
}

func (s *Service) voidInvoiceDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	i, err := readInvoice(c, false)
	if err != nil {
		return nil, err
	}
	off, all, err := i.voidable(c)
	if err != nil {
		return nil, err
	}
	said := "This invoice's work was cancelled: " + strings.Join(off, "; ") + "."
	if len(off) < all {
		said += fmt.Sprintf(" The other %d can go on a new invoice from the partner.", all-len(off))
	}
	return desk.Form("Void Invoice", i.Partner+" · "+i.period(), "Void Invoice", desk.Facts("Invoice", i.typeName(), "Payable", ugx(i.Payable)),
		desk.Note(said+" Nothing is paid. The partner is told why, and this cannot be undone.", "warning"),
		desk.Area("reason", "Reason", "", true, 512, "What the partner should know…")), nil
}

// voidInvoice takes an invoice whose work was cancelled off the payable list
// (the owner's rule, 2026-12-26: the accountant does it, with a reason).
func (s *Service) voidInvoice(c *desk.Call) (desk.Answer, error) {
	reason := c.Values.Text("reason")
	if reason == "" {
		return desk.Answer{}, desk.Refuse(noReason)
	}
	i, err := readInvoice(c, true)
	if err != nil {
		return desk.Answer{}, err
	}
	off, all, err := i.voidable(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`SELECT gateway_money_desk.void_invoice($1, $2, $3)`, i.ID, cut(reason, 512), c.Now); err != nil {
		return desk.Answer{}, err
	}
	if err := c.Audit("partner_invoice.void", "PartnerInvoice", i.ID,
		map[string]any{"reason": reason, "payable_amount": i.Payable, "cancelled_work": len(off), "work": all}); err != nil {
		return desk.Answer{}, err
	}
	next := ""
	if len(off) < all {
		next = " Send a new invoice for the work that was done."
	}
	i.tellPartner(c, "partner_invoice_voided", "Your invoice was voided",
		"Your "+i.typeName()+" for "+i.period()+" was voided because its work was cancelled: "+strings.TrimRight(reason, ". ")+"."+next)
	return desk.Answer{Message: "Invoice voided. The partner was told why."}, nil
}

// work is an activity as its partner's payment reads it.
type work struct {
	ID, Kind, Status, Delivery, PaymentStatus, Salesforce, RecordType string
	Partner, PartnerName, PartnerUser                                 string
	Facilitated, Evidence, Lines, PartnerLines, Clash                 bool
	Planned, Paid                                                     int64
	Advanced, Cleared                                                 bool
}

func readWork(c *desk.Call, id string) (*work, error) {
	w, err := one[work](c, `SELECT a.id, a.activity_type, a.status, COALESCE(a.delivery_type, ''), COALESCE(a.payment_status, ''),
  TRIM(COALESCE(a.salesforce_activity_id, '')), COALESCE(a.salesforce_record_type_snapshot, ''), COALESCE(p.id, ''), COALESCE(p.name, ''),
  COALESCE(p.user_id, ''), x.fee,
  EXISTS (SELECT 1 FROM evidence_record e WHERE e.activity_id = a.id AND NOT e.quarantined), l.any_line, l.lines > 0,
  EXISTS (SELECT 1 FROM advance_request r LEFT JOIN activity_schedule_cost_line cl ON cl.id = r.budget_line_id WHERE r.activity_id = a.id
     AND (NOT x.fee OR cl.line_item_type = 'facilitation')
     AND r.status IN ('disbursed', 'accountability_pl_pending', 'accountability_pending', 'accounted', 'reimbursement_pl_pending',
                      'reimbursement_submitted', 'reimbursement_disbursed', 'reimbursed')),
  l.planned, COALESCE(pay.paid, 0), COALESCE(pay.advanced, false), COALESCE(pay.cleared, false)
  FROM activity a
  CROSS JOIN LATERAL (SELECT COALESCE(a.delivery_type, '') <> 'partner' AND COALESCE(a.facilitating_partner_id, '') <> '' AS fee) x
  LEFT JOIN partner p ON p.id = CASE WHEN a.delivery_type = 'partner' THEN a.assigned_partner_id ELSE a.facilitating_partner_id END
  CROSS JOIN LATERAL (SELECT count(*) > 0 AS any_line, count(*) FILTER (WHERE NOT x.fee OR s.line_item_type = 'facilitation') AS lines,
     COALESCE(sum(s.amount) FILTER (WHERE NOT x.fee OR s.line_item_type = 'facilitation'), 0)::bigint AS planned
     FROM activity_schedule_cost_line s WHERE s.activity_id = a.id) l
  CROSS JOIN LATERAL (SELECT sum(amount_paid)::bigint AS paid, bool_or(payment_type = 'advance') AS advanced,
     bool_or(payment_type = 'clearance') AS cleared FROM partner_payment y WHERE y.activity_id = a.id) pay
  WHERE a.id = $1`, id)
	if err == nil && w == nil {
		err = missing("Activity")
	}
	return w, err
}

// blocked is FinanceBlockedReasonService.get_blocked_reasons.
func (w *work) blocked() []string {
	out := []string{}
	if !desk.Among(w.Status, "ia_verified", "closed", "accountant_confirmed") {
		out = append(out, "IA Verification Missing")
	}
	if w.Delivery == "partner" && !w.Evidence {
		out = append(out, "Evidence Missing")
	}
	if w.Salesforce == "" && plreview.SalesforceKind(w.RecordType, w.Kind) != "" {
		out = append(out, "Activity SF ID Missing")
	}
	if !w.Lines {
		out = append(out, "Budget Line Missing")
	}
	return out
}

// refusal is every rule _pay_partner_locked holds a payment to.
func (w *work) refusal(p payment) string {
	early := p.Type == "advance"
	reasons := []string{}
	if !early {
		reasons = w.blocked()
	}
	left := w.Planned - w.Paid
	switch {
	case early && desk.Among(w.Status, "cancelled", "rejected", "deferred", "awaiting_owner_approval"):
		return "The MOU advance cannot be paid on cancelled, deferred or rejected work."
	case early && !w.PartnerLines:
		return "The MOU advance needs the activity's costed budget lines — schedule and cost the activity first."
	case len(reasons) > 0:
		return "Partner payment is blocked: " + strings.Join(reasons, ", ")
	case (w.PaymentStatus == "paid" && !w.Facilitated) || w.Cleared:
		return "Partner payment already recorded for this activity — a further payout would double-count the money."
	case early && w.Advanced:
		return "The 50% MOU advance is already recorded for this activity — a second advance would double-count the money."
	case early && w.Planned/2 <= 0:
		return "This activity has no planned budget to advance."
	case early && p.Amount != w.Planned/2:
		return fmt.Sprintf("The MOU advance is exactly 50%% of the planned activity cost — %d "+homecountry.Currency+" for this activity.", w.Planned/2)
	case !early && left <= 0:
		return "Nothing remains to clear on this activity — the planned budget is already fully paid."
	case !early && (p.Amount <= 0 || p.Amount > left):
		return fmt.Sprintf("Partner clearance must be positive and within the remaining balance of %d "+homecountry.Currency+" (planned %d, already paid %d).", left, w.Planned, w.Paid)
	case w.Clash:
		return "This activity already has money released through the advance channel — settle that accountability instead of issuing a " +
			"partner payment for the same cost lines."
	}
	return ""
}

type payment struct {
	Activity, Partner, Type, Method, Reference, Notes string
	Amount                                            int64
	// Quiet leaves the partner's notice to the invoice's own.
	Quiet bool
}

// payPartner is PartnerPaymentService.pay_partner, and the closure a final
// payment completes.
func (s *Service) payPartner(c *desk.Call, p payment) (string, error) {
	if p.Type != "advance" && p.Type != "clearance" {
		return "", desk.Refuse("%s", "Unknown partner payment type '"+p.Type+"'.")
	}
	if err := hold(c, "activity", p.Activity); err != nil {
		return "", err
	}
	w, err := readWork(c, p.Activity)
	if err != nil {
		return "", err
	}
	if said := w.refusal(p); said != "" {
		return "", desk.Refuse("%s", said)
	}
	kind := "Clearance"
	if p.Type == "advance" {
		kind = "50% MOU Advance"
	}
	line := fmt.Sprintf("Paid partner %s %d "+homecountry.Currency+" (%s) via %s (Ref: %s).", p.Partner, p.Amount, kind, p.Method, p.Reference)
	var id string
	if _, err := c.One(`SELECT gateway_money_desk.pay_partner($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		[]any{p.Activity, p.Partner, p.Type, p.Amount, p.Method, p.Reference, c.Person.UserID, p.Notes, w.Facilitated, line, c.Now}, &id); err != nil {
		if isConstraint(err, "uniq_partner_payment_per_activity") {
			err = desk.Refuse("This instalment is already recorded for this activity — a second payout would double-count the money.")
		}
		return "", err
	}
	if err := c.AuditRow(desk.Row{Action: "finance.partner_paid", Kind: "Activity", ID: p.Activity,
		Payload: map[string]any{"partner": p.Partner, "amount": p.Amount, "reference": p.Reference}}); err != nil {
		return "", err
	}
	if !w.Facilitated {
		if err := plreview.RaiseSaved(c, c.Tx(), p.Activity, c.Now); err != nil {
			return "", err
		}
		ready, err := eligible(c, p.Activity)
		if err != nil {
			return "", err
		}
		if ready {
			if err := closeActivity(c, p.Activity); err != nil {
				return "", err
			}
		}
	}
	if !p.Quiet && w.PartnerUser != "" {
		tell(c, "Activity", p.Activity, "partner_payment_made", "Payment made to your organisation",
			fmt.Sprintf("%s paid for activity #%s. See Completed & Payments for the reference.", ugx(p.Amount), cut(p.Activity, 8)), w.PartnerUser)
	}
	return id, nil
}

func (s *Service) partnerDrawer(c *desk.Call, id string) (*screensv1.PageDrawer, error) {
	w, err := readWork(c, id)
	if err != nil {
		return nil, err
	}
	return desk.Form("Clear partner payment", w.PartnerName, "Clear payment",
		hinted(desk.Input("text", "netsuite_id", "NetSuite expense or bill ID", "", true), "e.g. EXP-100458"),
		desk.Input("number", "amount", "Amount paid ("+homecountry.Currency+")", itoa(max(w.Planned-w.Paid, 0)), true),
		hinted(desk.Input("text", "reference", "Payment or bank reference", "", true), "e.g. Bank transfer code")), nil
}

// clearPartner is clear_partner_payment_action.
func (s *Service) clearPartner(c *desk.Call, id string) error {
	amount, _, _ := whole(c.Values.Text("amount"))
	var name string
	if _, err := c.One(`SELECT COALESCE(p.name, '') FROM activity a LEFT JOIN partner p ON p.id = a.assigned_partner_id WHERE a.id = $1`,
		[]any{id}, &name); err != nil {
		return err
	}
	_, err := s.payPartner(c, payment{Activity: id, Partner: name, Type: "clearance", Amount: amount, Method: "bank_transfer",
		Reference: c.Values.Text("reference")})
	return err
}
