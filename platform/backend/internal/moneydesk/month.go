package moneydesk

import (
	"strconv"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/budgetpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/moneynotice"
)

func ptr(n float64) *float64 { return &n }
func itoa(n int64) string    { return strconv.FormatInt(n, 10) }

func hinted(item *desk.Item, text string) *desk.Item {
	item.GetField().Placeholder = text
	return item
}

func listed(words ...string) desk.Choices {
	out := desk.Choices{}
	for _, w := range words {
		out = append(out, [2]string{w, w})
	}
	return out
}

var (
	methods     = listed("Mobile Money", "Bank Transfer", "Cash", "Cheque")
	holdReasons = listed("Waiting for approver clarification", "Cash not available", "Bank issue", "Payment verification pending",
		"Policy exception", "High-risk request")
	backReasons = listed("Approval incomplete", "Amount mismatch", "Missing payment details", "Duplicate request", "Budget line issue",
		"Wrong period", "Missing supporting document", "Cost Catalogue mismatch", "Unclear plan", "Other")
)

// statusLabels are FundRequestStatus' words.
var statusLabels = map[string]string{"submitted": "Submitted", "approved": "Approved", "returned": "Returned", "rejected": "Rejected",
	"disbursed": "Disbursed", "draft": "Draft", "submitted_to_pl": "Submitted to PL", "approved_by_pl": "Approved by PL",
	"submitted_to_cd": "Submitted to CD", "approved_by_cd": "Approved by CD", "submitted_to_rvp": "Submitted to RVP",
	"approved_by_rvp": "Approved by RVP", "sent_to_accountant": "Sent to Accountant", "held": "Held", "closed": "Closed",
	"returned_by_pl": "Returned by PL", "returned_by_cd": "Returned by CD", "returned_by_rvp": "Returned by RVP",
	"returned_by_accountant": "Returned by Accountant"}

// plan is a monthly fund plan as the accountant's decisions read it.
type plan struct {
	ID, Status, Key, Owner, OwnerName, Role string
	Total                                   int64
}

func readPlan(c *desk.Call) (*plan, error) {
	id, monthly := strings.CutPrefix(c.Query.Get("item"), "fr:")
	if !monthly {
		return nil, missing("Fund plan")
	}
	p, err := one[plan](c, `SELECT f.id, f.status, f.period_key, COALESCE(f.submitted_by_user_id, ''), COALESCE(NULLIF(u.name, ''), 'CCEO'),
  COALESCE(f.submitted_by_role, ''), f.total_amount FROM fund_request f LEFT JOIN "user" u ON u.id = f.submitted_by_user_id
  WHERE f.id = $1 AND f.period = 'monthly'`, id)
	if err == nil && p == nil {
		err = missing("Fund plan")
	}
	return p, err
}

// monthDrawer is disbursement_drawer_view.
func (s *Service) monthDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	p, err := readPlan(c)
	if err != nil {
		return nil, err
	}
	switch c.Query.Get("type") {
	case "disburse":
		kind := "Team Fund Plan"
		if p.Role == "ProjectCoordinator" {
			kind = "Special Project Fund Plan"
		}
		amount := desk.Input("number", "amount", "Amount ("+homecountry.Currency+")", itoa(p.Total), true)
		amount.GetField().Min, amount.GetField().Max = ptr(1), ptr(float64(p.Total))
		return desk.Form("Disburse "+p.OwnerName, kind+" · "+p.Key+" · Approved "+ugx(p.Total), "Disburse funds", amount,
			desk.Select("method", "Payment method", "", true, methods.Options("Select…")),
			hinted(desk.Input("text", "reference", "Payment reference", "", true), "e.g. TXN-2026-00184"),
			desk.Note("The requester is asked to confirm receipt, and the plan moves into reconciliation.", "info")), nil
	case "hold":
		return desk.Form("Hold "+p.OwnerName, "", "Place on hold", desk.Line("The item stays in your queue but cannot be disbursed until released."),
			desk.Select("reason", "Hold reason", "", true, holdReasons.Options("Select a reason…")),
			desk.Area("comment", "Comment (optional)", "", false, 0, "Context for the hold…")), nil
	case "return":
		return desk.Form("Return "+p.OwnerName, "", "Return for correction", desk.Line("The requester is notified and receives a correction To-Do."),
			desk.Select("reason", "Reason", "", true, backReasons.Options("Select a reason…")),
			desk.Area("comment", "Items to correct (optional)", "", false, 0, "What the requester should correct…")), nil
	case "release":
		return desk.Form("Release Hold", p.OwnerName, "Release Hold",
			desk.Line("Release the hold on "+p.OwnerName+" and return it to the disbursement queue?")), nil
	}
	return nil, desk.Refuse("Unknown action.")
}

// month is disbursement_action_view: the monthly plan paid, held, released
// or returned (disbursement_dashboard_service).
func (s *Service) month(c *desk.Call) (desk.Answer, error) {
	kind := c.Query.Get("type")
	if !desk.Among(kind, "disburse", "hold", "return", "release") {
		return desk.Answer{}, desk.Refuse("Unknown action.")
	}
	if !c.Is(accountant) {
		return desk.Answer{}, desk.Refuse(onlyAccountant)
	}
	reason, comment := c.Values.Text("reason"), c.Values["comment"]
	if reason == "" && kind == "hold" {
		return desk.Answer{}, desk.Refuse("A hold reason is required.")
	}
	if reason == "" && kind == "return" {
		return desk.Answer{}, desk.Refuse(noReason)
	}
	full := reason
	if comment != "" {
		full += " — " + comment
	}
	if err := hold(c, "month", strings.TrimPrefix(c.Query.Get("item"), "fr:")); err != nil {
		return desk.Answer{}, err
	}
	p, err := readPlan(c)
	if err != nil {
		return desk.Answer{}, err
	}
	from := map[string][]string{"disburse": {"sent_to_accountant"}, "hold": {"sent_to_accountant"}, "release": {"held"},
		"return": {"sent_to_accountant", "held"}}[kind]
	if !desk.Among(p.Status, from...) {
		return desk.Answer{}, desk.Refuse("%s", "This fund plan is not in a state for that action (currently "+statusLabels[p.Status]+").")
	}
	audited := func(action string, more map[string]any) error {
		payload := map[string]any{"period_key": p.Key, "total": p.Total}
		for k, v := range more {
			payload[k] = v
		}
		return c.Audit("fund_request."+action, "FundRequest", p.ID, payload)
	}
	told := func(event, title, body string) { tell(c, "FundRequest", p.ID, event, title, body, p.Owner) }
	switch kind {
	case "disburse":
		amount, _, ok := whole(c.Values.Text("amount"))
		if !ok || amount == 0 {
			amount = p.Total
		}
		if amount <= 0 || amount > p.Total {
			return desk.Answer{}, desk.Refuse(badTotal)
		}
		method, reference := c.Values.Text("method"), c.Values.Text("reference")
		var barred int
		if _, err := c.One(`SELECT gateway_money_desk.pay_month($1, $2, $3, $4, $5, $6)`,
			[]any{p.ID, amount, c.Person.UserID, method, reference, c.Now}, &barred); err != nil {
			return desk.Answer{}, err
		}
		if err := barredLines(barred); err != nil {
			return desk.Answer{}, err
		}
		if err := audited("disburse", map[string]any{"amount": amount, "method": orNone(method), "reference": orNone(reference)}); err != nil {
			return desk.Answer{}, err
		}
		told("fund_request_disbursed", "Funds disbursed — confirm receipt", "Funds for your "+p.Key+" fund plan ("+budgetpage.UGXCompact(amount)+
			") have been disbursed. Check your account and confirm receipt.")
		return desk.Answer{Message: "Funds disbursed for " + p.Key + " — the requester has been asked to confirm receipt."}, nil
	case "hold":
		if _, err := c.Exec(`SELECT gateway_money_desk.pause_month($1, $2, $3)`, p.ID, cut(full, 256), c.Now); err != nil {
			return desk.Answer{}, err
		}
		if err := audited("hold", map[string]any{"reason": reason}); err != nil {
			return desk.Answer{}, err
		}
		told("fund_request_held", "Fund plan on hold", "Your "+p.Key+" fund plan is on hold: "+reason+
			". No correction is needed yet — the Accountant will release or return it.")
		return desk.Answer{Message: p.Key + " placed on hold."}, nil
	case "release":
		if _, err := c.Exec(`SELECT gateway_money_desk.pause_month($1, NULL, $2)`, p.ID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		closes(c, moneynotice.PlanReleased, "FundRequest", p.ID)
		return desk.Answer{Message: p.Key + " released back to the disbursement queue."}, audited("release_hold", nil)
	}
	if _, err := c.Exec(`SELECT gateway_money_desk.return_month($1, $2, $3, $4)`, p.ID, cut(full, 512), c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if err := audited("return_accountant", map[string]any{"reason": reason}); err != nil {
		return desk.Answer{}, err
	}
	told("fund_request_returned", "Fund plan returned by Accountant", "Your "+p.Key+" fund plan was returned by the Accountant. Reason: "+reason)
	return desk.Answer{Message: p.Key + " returned for correction."}, nil
}

func orNone(s string) any {
	if s == "" {
		return nil
	}
	return s
}
