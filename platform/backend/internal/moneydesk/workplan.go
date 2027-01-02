package moneydesk

import (
	"encoding/json"
	"fmt"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"net/url"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workplan"
)

// The year's Work Plan sent to the RVP and decided
// (apps.planning.work_plan_approval and monthly_work_plan.services.
// rvp_annual_decide). The country's annual budget is its envelope.

const (
	workPlan   = "/work-plan"
	annual     = "CountryAnnualBudget"
	noAnnual   = "Annual budget not found."
	notWaiting = "Only a submitted annual budget can be decided."
)

func (s *Service) submitPlanDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	fy := c.Query.Get("fy")
	return desk.Confirm("Submit completed plan to RVP", "FY "+fy,
		"The plan's activities, schools and costs are counted as they stand now and sent to the Regional Vice President to approve.", "Submit to RVP")(c)
}

// submitPlan is submit_to_rvp.
func (s *Service) submitPlan(c *desk.Call) (desk.Answer, error) {
	const refused = "Only the Country Director can submit the Work Plan."
	fy := strings.TrimSpace(c.Query.Get("fy"))
	if !c.May("countryBudget.submit") || !c.Is(director, "Admin") {
		return desk.Answer{}, desk.Refuse(refused)
	}
	a, err := workplan.Approval(c, c.Q, c.Person.Country, c.Person.ActiveRole, fy)
	if err != nil {
		return desk.Answer{}, err
	}
	if len(a.Issues) > 0 {
		return desk.Answer{}, desk.Refuse("%s", "Work Plan is not ready: "+strings.Join(a.Issues, " "))
	}
	var schools, count, staff, partner, clusters int
	if _, err := c.One(`SELECT count(DISTINCT NULLIF(a.school_id, '')) + COALESCE(sum(a.planned_school_count) FILTER (WHERE COALESCE(a.school_id, '') = ''), 0),
  count(*), count(*) FILTER (WHERE a.delivery_type = 'staff'), count(*) FILTER (WHERE a.delivery_type = 'partner'),
  count(*) FILTER (WHERE COALESCE(a.cluster_id, '') <> '' OR a.programme_delivery_mode = 'cluster')
 FROM activity a WHERE `+planned, []any{fy}, &schools, &count, &staff, &partner, &clusters); err != nil {
		return desk.Answer{}, err
	}
	costs, err := desk.Rows[struct {
		Month int
		Total int64
	}](c, `SELECT l.month, sum(l.amount)::bigint FROM activity_schedule_cost_line l JOIN activity a ON a.id = l.activity_id
 WHERE l.month BETWEEN 1 AND 12 AND `+planned+` GROUP BY l.month`, fy)
	if err != nil {
		return desk.Answer{}, err
	}
	months, quarters := make([]int64, 12), make([]int64, 4)
	for _, x := range costs {
		at := (x.Month + 2) % 12 // the year opens in October
		months[at] = x.Total
		quarters[at/3] += x.Total
	}
	if quarters[0]+quarters[1]+quarters[2]+quarters[3] <= 0 {
		return desk.Answer{}, desk.Refuse("The Work Plan costs %s 0. Plan costed work before you send it.", homecountry.Currency)
	}
	monthly, err := json.Marshal(months)
	if err != nil {
		return desk.Answer{}, err
	}
	quarterly, err := json.Marshal(quarters)
	if err != nil {
		return desk.Answer{}, err
	}
	country, _ := home(c)
	var id string
	if _, err := c.One(`SELECT COALESCE(gateway_money_desk.submit_annual($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11), '')`,
		[]any{country, fy, schools, count, staff, partner, clusters, monthly, quarterly, c.Person.UserID, c.Now}, &id); err != nil {
		return desk.Answer{}, err
	}
	if id == "" {
		return desk.Answer{}, desk.Refuse("This Work Plan is already approved and its annual baseline is locked.")
	}
	if err := c.Settle("annual_budget_returned", annual, id); err != nil {
		return desk.Answer{}, err
	}
	leads, err := desk.Column[string](c, `SELECT id FROM "user" WHERE active_role = $1 AND is_active`, regional)
	if err != nil {
		return desk.Answer{}, err
	}
	tell(c, annual, id, "annual_budget_submitted", "FY "+fy+" Work Plan ready for approval", "The Country Director submitted the completed Work Plan.", leads...)
	return desk.Answer{Message: "FY " + fy + " Work Plan submitted to the RVP for approval."}, nil
}

// planned are the activities the year's plan counts.
const planned = `a.deleted_at IS NULL AND a.fy = $1 AND COALESCE(a.status, '') NOT IN ('cancelled', 'rejected', 'deferred')`

func (s *Service) decidePlanDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	fy := "FY " + c.Query.Get("fy")
	if c.Args[0] == "approve" {
		return desk.Confirm("Approve & lock", fy, "The Work Plan is approved and its annual budget baseline is locked. This cannot be undone here.", "Approve & lock")(c)
	}
	return desk.Form("Return Work Plan", fy, "Return", desk.Area("note", "Reason for returning this Work Plan", "", true, 512, "")), nil
}

// decidePlan is rvp_annual_decide.
func (s *Service) decidePlan(c *desk.Call) (desk.Answer, error) {
	if !c.May("countryBudget.approve") || !c.Is(regional, "Admin") {
		return desk.Answer{}, desk.Refuse("Only the RVP can decide this Work Plan.")
	}
	approve := c.Args[0] == "approve"
	fy, err := decideAnnual(c, c.Query.Get("budget_id"), approve)
	if err != nil {
		return desk.Answer{}, err
	}
	if approve {
		return desk.Answer{Message: fmt.Sprintf("FY %s Work Plan approved and baseline locked.", fy)}, nil
	}
	return desk.Answer{Message: fmt.Sprintf("FY %s Work Plan returned to the Country Director.", fy)}, nil
}

// decideAnnual is rvp_annual_decide on one submitted annual budget; it
// answers the budget's year.
func decideAnnual(c *desk.Call, id string, approve bool) (string, error) {
	var fy, country, status, sender string
	if _, err := c.Exec(`SELECT gateway_money_desk.hold_annual($1)`, id); err != nil {
		return "", err
	}
	found, err := c.One(`SELECT fy, COALESCE(country_id, ''), status, COALESCE(submitted_by_user_id, '') FROM country_annual_budget WHERE id = $1`,
		[]any{id}, &fy, &country, &status, &sender)
	place, _ := home(c)
	switch {
	case err != nil:
		return "", err
	case !found:
		return "", desk.Refuse(noAnnual)
	case country != "" && country != place:
		return "", desk.Refuse("This annual budget is outside your region.")
	case status != "submitted_to_rvp":
		return "", desk.Refuse(notWaiting)
	}
	var reason any
	note := strings.TrimSpace(c.Values.Text("note"))
	if !approve {
		if note == "" {
			return "", desk.Refuse("A return reason is required.")
		}
		reason = note
	}
	var said string
	if _, err := c.One(`SELECT gateway_money_desk.decide_annual($1, $2, $3, $4)`, []any{id, c.Person.UserID, reason, c.Now}, &said); err != nil {
		return "", err
	}
	if err := c.Settle("annual_budget_submitted", annual, id); err != nil {
		return "", err
	}
	event, word := "annual_budget_returned", "returned"
	if approve {
		event, word = "annual_budget_approved", "approved"
	}
	if said == "" {
		said = "Annual baseline locked."
	}
	tell(c, annual, id, event, "Annual budget "+word+" by RVP", said, sender)
	return fy, nil
}

// drawPlan puts the submission and the decision on the approval panel.
func (s *Service) drawPlan(c *desk.Call, page *screensv1.GetPageResponse) error {
	if !c.Is(director, regional, "Admin") {
		return nil
	}
	var on *screensv1.PagePanel
	fy := ""
	desk.Blocks(page, func(b *screensv1.PageBlock) {
		if t := b.GetPanel().GetTitle(); strings.HasPrefix(t, "FY ") && strings.HasSuffix(t, " Work Plan approval") {
			on, fy = b.GetPanel(), strings.TrimSuffix(strings.TrimPrefix(t, "FY "), " Work Plan approval")
		}
	})
	if on == nil {
		return nil
	}
	a, err := workplan.Approval(c, c.Q, c.Person.Country, c.Person.ActiveRole, fy)
	if err != nil {
		return err
	}
	var links []*screensv1.PageLink
	if a.CanSubmit && len(a.Issues) == 0 && c.May("countryBudget.submit") {
		links = append(links, &screensv1.PageLink{Text: "Submit completed plan to RVP", Href: workPlan + "/submit-to-rvp?fy=" + url.QueryEscape(fy), Drawer: true})
	}
	if a.CanDecide && c.May("countryBudget.approve") {
		country, _ := home(c)
		id := ""
		if _, err := c.One(`SELECT id FROM country_annual_budget WHERE fy = $1 AND country_id = $2 ORDER BY id LIMIT 1`, []any{fy, country}, &id); err != nil {
			return err
		}
		ask := url.Values{"fy": {fy}, "budget_id": {id}}.Encode()
		links = append(links, &screensv1.PageLink{Text: "Return", Href: workPlan + "/rvp-decision/return?" + ask, Drawer: true},
			&screensv1.PageLink{Text: "Approve & lock", Href: workPlan + "/rvp-decision/approve?" + ask, Drawer: true})
	}
	if len(links) > 0 {
		on.Items = append(on.Items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: links}}})
	}
	return nil
}
