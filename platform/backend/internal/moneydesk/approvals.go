package moneydesk

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/closurepages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/fundapprovals"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerpayments"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const (
	badWeek      = "A valid week is required."
	partnerQueue = "Partner Invoices — Confirm Against the Plan"
)

var planReasons = listed("Cost mismatch", "Unplanned activity included", "Partner visit not linked to planned school",
	"Cluster participant count missing", "Training cost unclear", "Duplicate budget line", "Activity date outside selected period",
	"School not assigned to this CCEO", "Needs plan correction", "Other")

// approver is _require_pl_action.
func approver(c *desk.Call) error {
	if err := withheld(c, "Deciding a team fund plan"); err != nil {
		return err
	}
	if !c.Is(lead, director) {
		return desk.Refuse("Only a Program Lead or the Country Director can act on fund plans.")
	}
	return nil
}

// plans are the week's plans of the approver's team.
func plans(c *desk.Call) ([]fundapprovals.Plan, error) {
	week, err := time.Parse(time.DateOnly, cut(c.Query.Get("week"), 10))
	if err != nil {
		return nil, desk.Refuse(badWeek)
	}
	scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
	if err != nil {
		return nil, err
	}
	return fundapprovals.Week(c, c.Pool, scope, week)
}

// theirs is _weekly_for_action: the officer's request for the week.
func theirs(c *desk.Call) (*fundapprovals.Plan, error) {
	if err := approver(c); err != nil {
		return nil, err
	}
	all, err := plans(c)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].UserID == c.Query.Get("cceo") && all[i].UserID != "" {
			if all[i].RequestID == "" {
				return nil, desk.Refuse("No weekly fund request exists for that week.")
			}
			return &all[i], nil
		}
	}
	return nil, desk.Refuse("That CCEO is not on your supervised team.")
}

func (s *Service) approvePlanDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	p, err := theirs(c)
	if err != nil {
		return nil, err
	}
	w, err := week(c, p.RequestID)
	if err != nil {
		return nil, err
	}
	return desk.Form("Approve "+p.Name+"'s fund plan", w.span(), "Approve", desk.Facts("Requested", ugx(w.Total)),
		desk.Note("It goes to the Accountant to disburse.", "info")), nil
}

// approvePlan is pl_approval_service.approve.
func (s *Service) approvePlan(c *desk.Call) (desk.Answer, error) {
	p, err := theirs(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if p.Status != fundapprovals.Awaiting(c.Person.ActiveRole) {
		return desk.Answer{}, desk.Refuse("%s", "This request is not awaiting your approval ("+p.Label()+").")
	}
	if len(p.Issues) > 0 {
		return desk.Answer{}, desk.Refuse("%s", "Cannot approve — request needs review: "+p.Issues[0])
	}
	return desk.Answer{Message: p.Name + "'s fund plan was approved and sent to the Accountant."}, approveWeek(c, p.RequestID)
}

func (s *Service) returnPlanDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	p, err := theirs(c)
	if err != nil {
		return nil, err
	}
	return desk.Form("Return "+p.Name+"'s fund plan", "", "Return for review", desk.Line("The CCEO is notified and receives a correction To-Do."),
		desk.Select("reason", "Reason", "", true, planReasons.Options("Select a reason…")),
		desk.Area("comment", "Items to correct (optional)", "", false, 400, "What the CCEO should correct…")), nil
}

// returnPlan is pl_approval_service.return_request.
func (s *Service) returnPlan(c *desk.Call) (desk.Answer, error) {
	p, err := theirs(c)
	if err != nil {
		return desk.Answer{}, err
	}
	reason := c.Values.Text("reason")
	if reason == "" {
		return desk.Answer{}, desk.Refuse(noReason)
	}
	if comment := c.Values.Text("comment"); comment != "" {
		reason += " — " + comment
	}
	return desk.Answer{Message: p.Name + "'s fund plan was returned for correction."}, s.sendBack(c, p.RequestID, reason)
}

// approveAll is approve_all_valid: the plans that wait on this approver and
// pass their checks. One that cannot be approved is left as it is.
func (s *Service) approveAll(c *desk.Call) (desk.Answer, error) {
	if err := approver(c); err != nil {
		return desk.Answer{}, err
	}
	all, err := plans(c)
	if err != nil {
		return desk.Answer{}, err
	}
	approved := 0
	for _, p := range all {
		if p.RequestID == "" || p.Status != fundapprovals.Awaiting(c.Person.ActiveRole) || len(p.Issues) > 0 {
			continue
		}
		err := c.Try(func() error { return approveWeek(c, p.RequestID) })
		if _, refused := desk.Said(err); refused {
			continue
		}
		if err != nil {
			return desk.Answer{}, err
		}
		approved++
	}
	word := "requests"
	if approved == 1 {
		word = "request"
	}
	return desk.Answer{Message: fmt.Sprintf("%d %s approved and sent to the Accountant.", approved, word)}, nil
}

// Draw puts the approver's and the accountant's controls on their pages.
func (s *Service) Draw(d *desk.Desk) {
	d.Draw(approvalsGate, s.drawApprovals)
	d.Draw("/budget", s.drawBudget)
	d.Draw(workPlan, s.drawPlan)
	d.Draw(desksGate, drawDesk)
	d.Draw(strings.TrimSuffix(partnersGate, "/"), drawPartners)
	d.Draw(partnerpayments.InvoicePath, s.drawInvoice)
	d.Draw(closureQueue, drawClosure)
	d.Draw(closurepages.CompletedPath, drawCompleted)
}

// chosen is the queue's selected entry: the one asked for, else the first.
// It points the entries at the page, which opens on the one asked for.
func chosen(page *screensv1.GetPageResponse, key, asked string) url.Values {
	var first, found url.Values
	desk.Blocks(page, func(b *screensv1.PageBlock) {
		for _, item := range b.GetPanel().GetItems() {
			for _, l := range item.GetLinks().GetLinks() {
				u, err := url.Parse(l.GetHref())
				if err != nil || !strings.HasSuffix(u.Path, "/detail") || !u.Query().Has(key) {
					continue
				}
				q := u.Query()
				l.Href = strings.TrimSuffix(u.Path, "/detail") + "?" + u.RawQuery
				if first == nil {
					first = q
				}
				if q.Get(key) == asked {
					found = q
				}
			}
		}
	})
	if found != nil {
		return found
	}
	return first
}

// controls stands the selected entry's buttons over its ledger, in place of
// their words.
func controls(page *screensv1.GetPageResponse, buttons []*screensv1.PageAction, note string) {
	for i, b := range page.GetBlocks() {
		t := b.GetTable()
		if t == nil || !strings.Contains(t.GetTitle(), " — ") {
			continue
		}
		record := &screensv1.PageRecord{Title: t.GetTitle(), Subtitle: note, Actions: buttons}
		t.Title, t.Subtitle = "", ""
		block := &screensv1.PageBlock{Kind: &screensv1.PageBlock_Record{Record: record}}
		page.Blocks = append(page.Blocks[:i], append([]*screensv1.PageBlock{block}, page.Blocks[i:]...)...)
		return
	}
}

func (s *Service) drawApprovals(c *desk.Call, page *screensv1.GetPageResponse) error {
	if err := s.drawInvoices(c, page); err != nil {
		return err
	}
	at := chosen(page, "cceo", c.Query.Get("cceo"))
	if at == nil {
		return nil
	}
	c.Query = at
	where := "?" + url.Values{"cceo": {at.Get("cceo")}, "fy": {at.Get("fy")}, "month": {at.Get("month")}, "week": {at.Get("week")}}.Encode()
	for _, a := range page.GetHeader().GetActions() {
		if a.GetKey() == "approve_all_valid" {
			a.Href, a.Drawer = "/fund-approvals/approve-all"+where, true
			if approver(c) != nil {
				a.Enabled, a.Reason = false, "Only a Program Lead or the Country Director can act on fund plans."
			}
		}
	}
	all, err := plans(c)
	if err != nil {
		return err
	}
	for _, p := range all {
		if p.UserID != at.Get("cceo") {
			continue
		}
		buttons, note := []*screensv1.PageAction{}, fundapprovals.Hint(p.Status)
		if p.Status == fundapprovals.Awaiting(c.Person.ActiveRole) {
			note = strings.Join(p.Issues, " ")
			if approver(c) == nil {
				approve := desk.Button("Approve", "/fund-approvals/approve"+where, true)
				if len(p.Issues) > 0 {
					approve.Enabled, approve.Reason = false, p.Issues[0]
				}
				buttons = append(buttons, approve, desk.Button("Return", "/fund-approvals/return"+where, false))
			}
		}
		controls(page, buttons, note)
	}
	return nil
}

// drawInvoices is the partner invoices the approver confirms against the
// plan (pl_invoice_queue).
func (s *Service) drawInvoices(c *desk.Call, page *screensv1.GetPageResponse) error {
	if !c.Is(lead, director, accountant, "Admin") {
		return nil
	}
	list, err := desk.Rows[struct {
		invoice
		Raised  time.Time
		Summary string
		Stored  bool
	}](c, `SELECT i.id, i.status, i.invoice_type, i.partner_id, COALESCE(NULLIF(p.name, ''), i.partner_id), COALESCE(p.user_id, ''), i.period_kind,
  i.payable_amount, i.period_start, i.period_end, COALESCE(i.program_lead_staff_id, ''), COALESCE(sp.user_id, ''), i.created_at,
  COALESCE((SELECT string_agg(g.category || ' ' || trim(to_char(g.total, 'FM999,999,999,999')), ' · ' ORDER BY g.first) FROM
    (SELECT category, sum(payable_amount) AS total, min(created_at) AS first FROM partner_invoice_item WHERE invoice_id = i.id GROUP BY category) g), ''),
  COALESCE(i.stored_name, '') <> ''
  FROM partner_invoice i LEFT JOIN partner p ON p.id = i.partner_id LEFT JOIN staff_profile sp ON sp.id = i.program_lead_staff_id
  WHERE i.status = 'submitted_to_pl' ORDER BY i.created_at, i.id`)
	if err != nil {
		return err
	}
	var leads map[string][]string
	if c.Is(lead) {
		var unnamed []string
		for i := range list {
			if list[i].Lead == "" {
				unnamed = append(unnamed, list[i].ID)
			}
		}
		if leads, err = s.visits.InvoiceLeads(c, unnamed...); err != nil {
			return err
		}
	}
	t := &screensv1.PageTable{Title: partnerQueue,
		Subtitle: "Each invoice is written from the plan for the schools you and your officers hold. Open it, check the work, then send it to the accountant or return it.",
		Columns:  []*screensv1.PageColumn{{Label: "Invoice"}, {Label: "Period"}, {Label: "Work"}, {Label: "Payable (" + homecountry.Currency + ")", Numeric: true}, {Label: "Actions", Numeric: true}}}
	for i := range list {
		v := &list[i]
		if v.reviewed(c, leads[v.ID]) != nil {
			continue
		}
		path := "/fund-approvals/invoices/" + v.ID
		actions := []*screensv1.PageAction{{Key: "menu", Label: "Open Invoice", Enabled: true, Href: "/partner-invoices/" + v.ID}}
		if v.Stored {
			actions = append(actions, &screensv1.PageAction{Key: "menu", Label: "Partner's Document", Enabled: true, Download: true, Href: path + "/download"})
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{
			{Text: v.Partner + " · " + v.typeName() + " · INV-" + v.Raised.In(c.Zone).Format("200601") + "-" + strings.ToUpper(v.ID[max(len(v.ID)-6, 0):])},
			{Text: v.period()}, {Text: v.Summary}, {Text: desk.Thousands(v.Payable)},
			{Actions: append(actions, desk.Menu("Confirm", path+"/confirm"), desk.Menu("Return", path+"/return"))}}})
	}
	if len(t.Rows) > 0 {
		page.Blocks = append([]*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Table{Table: t}}}, page.Blocks...)
	}
	return nil
}

// drawDesk is partials/disbursements/_actions.html for the selected item.
func drawDesk(c *desk.Call, page *screensv1.GetPageResponse) error {
	at := chosen(page, "item", c.Query.Get("item"))
	if at == nil {
		return nil
	}
	kind, id, _ := strings.Cut(at.Get("item"), ":")
	pays := c.May(payAct)
	buttons := []*screensv1.PageAction{}
	add := func(label, path string, primary bool) {
		b := desk.Button(label, path, primary)
		if !pays {
			b.Enabled, b.Reason = false, onlyAccountant
		}
		buttons = append(buttons, b)
	}
	note := ""
	switch kind {
	case "fr":
		var status string
		if _, err := c.One(`SELECT status FROM fund_request WHERE id = $1`, []any{id}, &status); err != nil {
			return err
		}
		where := "&" + at.Encode()
		if status == "sent_to_accountant" {
			add("Disburse", "/disbursements/drawer?type=disburse"+where, true)
		}
		if status == "sent_to_accountant" || status == "held" {
			add("Return", "/disbursements/drawer?type=return"+where, false)
		}
		if status == "sent_to_accountant" {
			add("Hold", "/disbursements/drawer?type=hold"+where, false)
		}
		if status == "held" {
			add("Release Hold", "/disbursements/drawer?type=release"+where, false)
		}
		if len(buttons) == 0 && status != "disbursed" && !strings.HasPrefix(status, "returned") {
			note = "Disbursement unlocks once the approval chain is complete."
		}
	case "wfr":
		var status string
		var pending bool
		if _, err := c.One(`SELECT w.status, EXISTS (SELECT 1 FROM weekly_fund_request_line l JOIN advance_request r ON r.budget_line_id = l.activity_budget_line_id
  WHERE l.weekly_fund_request_id = w.id AND r.status = 'accountability_pending') FROM weekly_fund_request w WHERE w.id = $1`, []any{id}, &status, &pending); err != nil {
			return err
		}
		if pending {
			add("Review Accountability", "/finance/actions/drawer?action=confirm_accountability&request_id="+id, true)
		}
		if status == "confirmed_for_advance" {
			add("Disburse Advance", "/finance/actions/drawer?action=disburse_advance&request_id="+id, true)
			add("Return", "/finance/actions/drawer?action=return_correction&request_id="+id, false)
		}
		if desk.Among(status, "pending_responsible_confirmation", "submitted_to_pl", "submitted_to_cd", orgstructure.WithVicePresident) {
			note = "Disbursement unlocks once the approval chain is complete."
		}
	case "act":
		add("Pay Partner", "/finance/actions/drawer?action=clear_partner_payment&activity_id="+id, true)
	case "adv":
		add("Process Reimbursement", "/finance/actions/drawer?action=process_reimbursement&advance_id="+id, true)
	}
	if c.Opens("/disbursements?export=voucher") {
		buttons = append(buttons, &screensv1.PageAction{Key: "voucher", Label: "Download Voucher", Enabled: true, Download: true,
			Href: "/disbursements?export=voucher&" + at.Encode()})
	}
	controls(page, buttons, note)
	return nil
}

// drawInvoice adds what its reader may do with one invoice to its page.
func (s *Service) drawInvoice(c *desk.Call, page *screensv1.GetPageResponse) error {
	i, err := readInvoice(c, false)
	if err != nil {
		return err
	}
	h := page.GetHeader()
	switch {
	case i.Status == "confirmed_by_pl" && c.May(payAct):
		off, _, err := i.calledOff(c)
		if err != nil {
			return err
		}
		if len(off) > 0 {
			h.Badges = append(h.Badges, &screensv1.PageBadge{Text: "Work cancelled", Tone: "alert"})
			h.Actions = append([]*screensv1.PageAction{desk.Button("Void Invoice", "/accounts/partner-invoices/"+i.ID+"/void", true)}, h.Actions...)
			break
		}
		h.Actions = append([]*screensv1.PageAction{desk.Button("Pay Invoice", "/accounts/partner-invoices/"+i.ID+"/pay", true)}, h.Actions...)
	case s.reviewer(c, i) == nil && c.Opens(approvalsGate):
		path := "/fund-approvals/invoices/" + i.ID
		h.Actions = append([]*screensv1.PageAction{desk.Button("Confirm Invoice", path+"/confirm", true), desk.Button("Return Invoice", path+"/return", false)}, h.Actions...)
	}
	return nil
}

// drawPartners adds Pay to each confirmed invoice.
func drawPartners(c *desk.Call, page *screensv1.GetPageResponse) error {
	if !c.May(payAct) {
		return nil
	}
	voids, err := desk.Column[string](c, `SELECT DISTINCT i.id FROM partner_invoice i JOIN partner_invoice_item it ON it.invoice_id = i.id
  JOIN activity a ON a.id = it.activity_id WHERE i.status = 'confirmed_by_pl' AND (a.status IN ('cancelled', 'rejected') OR a.deleted_at IS NOT NULL)`)
	if err != nil {
		return err
	}
	desk.Tables(page, func(t *screensv1.PageTable) {
		for _, row := range t.GetRows() {
			for _, cell := range row.GetCells() {
				for _, a := range cell.GetActions() {
					if id, ok := strings.CutPrefix(a.GetHref(), "/partner-invoices/"); ok {
						if desk.Among(id, voids...) {
							// It cannot be paid: its row says why, and offers what can be done.
							row.Cells[1].Text += " · WORK CANCELLED"
							cell.Actions = append(cell.Actions, desk.Menu("Void Invoice", "/accounts/partner-invoices/"+id+"/void"))
							break
						}
						cell.Actions = append(cell.Actions, desk.Menu("Pay Invoice", "/accounts/partner-invoices/"+id+"/pay"))
						break
					}
				}
			}
		}
	})
	return nil
}
