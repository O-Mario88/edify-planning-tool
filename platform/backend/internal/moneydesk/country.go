package moneydesk

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/budgetpage"
	registry "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/fundapprovals"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

const (
	countryGate = "/country-budget/"

	regional = "RegionalVicePresident"
	noBudget = "Country monthly budget not found."
)

var homeCountry = homecountry.Name

var budgetReasons = listed("Budget too high", "Unplanned activity included", "Admin budget unclear", "Missing plan source",
	"Cost Catalogue issue", "Partner activity not scheduled", "Cluster training count unclear", "Daily Visit Batch issue",
	"Duplicate budget line", "Wrong month", "Other")

// budgetColumns are the General Budget's activity columns, in its order.
var budgetColumns = []string{"staff_visits", "partner_visits", "ssa", "cluster_training", "partner_in_school_training", "special_project"}

// costed is one priced line of the month's plan, by position.
type costed struct {
	ID, Activity                     string
	Label                            string
	Amount                           int64
	Owner, OwnerName                 string
	Catalogue                        string
	Version                          *int
	Setting, Item                    string
	Project                          bool
	Planned                          *time.Time
	Kind, Delivery, Status           string
	Dated                            bool
	School, SchoolName               string
	WholeReference, WholeOperational *int64
	ReferenceParts, OperationalParts []byte
}

type part struct {
	Key    string   `json:"key"`
	Amount *float64 `json:"amount"`
}

func parts(raw []byte) map[string]int64 {
	var list []part
	_ = json.Unmarshal(raw, &list)
	out := map[string]int64{}
	for _, p := range list {
		if p.Key != "" && p.Amount != nil {
			out[p.Key] = int64(*p.Amount)
		} else if p.Key != "" {
			out[p.Key] = 0
		}
	}
	return out
}

// share is Python's round(whole * piece / of).
func share(whole, piece, of int64) int64 {
	return int64(math.RoundToEven(float64(whole*piece) / float64(of)))
}

// column is _page_category.
func (l costed) column() string {
	switch {
	case l.Project:
		return "special_project"
	case fundapprovals.IsSSAVisit(l.Kind):
		return "ssa"
	case fundapprovals.IsVisit(l.Kind):
		if l.Delivery == "partner" {
			return "partner_visits"
		}
		return "staff_visits"
	case l.Delivery == "partner" && fundapprovals.IsTraining(l.Kind):
		return "partner_in_school_training"
	}
	return "cluster_training"
}

// left is a line _validate_line leaves out of the budget: a partner's work
// with no day.
func (l costed) left() bool { return l.Catalogue != "" && l.Delivery == "partner" && !l.Dated }

// country is the country the month's budget is kept under, and the ids its
// work is kept to.
func home(c *desk.Call) (string, []string) {
	if c.Person.Country == nil {
		return homeCountry, nil
	}
	return registry.SettingsName(c.Person.Country, homeCountry), []string{c.Person.Country.ID}
}

// askedMonth is the drawer's year and month.
func askedMonth(c *desk.Call) (fy, month int, err error) {
	fy, err = strconv.Atoi(c.Query.Get("fy"))
	if err == nil {
		month, err = strconv.Atoi(c.Query.Get("month"))
	}
	if err != nil || month < 1 || month > 12 || fy < 2000 || fy > 2200 {
		return 0, 0, desk.Refuse(noBudget)
	}
	return fy, month, nil
}

// monthPlan is _program_source: every valid priced line of the month's plan.
func monthPlan(c *desk.Call, fy, month int, countries []string) ([]costed, error) {
	start := budgetpage.MonthStart(fy, month)
	return desk.Rows[costed](c, `SELECT l.id, l.activity_id, l.label, l.amount, COALESCE(l.responsible_user, ''), COALESCE(u.name, ''),
       COALESCE(l.catalogue_id, ''), l.catalogue_version, l.cost_setting_key, COALESCE(l.line_item_type, ''),
       COALESCE(a.project_id, '') <> '' OR COALESCE(l.project_id, '') <> '', l.planned_date::timestamptz, a.activity_type, COALESCE(a.delivery_type, ''),
       COALESCE(a.status, ''), a.planned_date IS NOT NULL, COALESCE(a.school_id, ''), COALESCE(s.name, ''),
       n.reference_cost, n.operational_cost, n.reference_breakdown, n.operational_breakdown
  FROM activity_schedule_cost_line l JOIN activity a ON a.id = l.activity_id
  LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster cl ON cl.id = a.cluster_id
  LEFT JOIN "user" u ON u.id = l.responsible_user
  LEFT JOIN activity_cost_snapshot n ON n.activity_id = a.id AND n.is_current
 WHERE a.deleted_at IS NULL AND l.fiscal_year = $1 AND ($5::text[] IS NULL OR `+registry.ActivityHeldIn("a", "s", "cl", "$5")+`)
   AND (a.scheduled_date IS NOT NULL OR a.planned_date IS NOT NULL) AND (a.status IS NULL OR NOT (a.status = ANY($2)))
   AND (l.planned_date BETWEEN $3 AND $4 OR (l.planned_date IS NULL AND l.month = $6))`,
		strconv.Itoa(fy), budgetpage.NonFundable(), start, start.AddDate(0, 1, -1), countries, month)
}

// envelope is _envelope_from_source: the month's planned cost against the
// regional ceiling the same work is allowed.
type envelope struct {
	Program   int64 `json:"program"`
	Work      int   `json:"activities"`
	Ceiling   int64 `json:"ceiling"`
	Deferred  int64 `json:"deferred"`
	Shortfall int64 `json:"shortfall"`
	Missing   int   `json:"missing"`
}

func price(lines []costed) envelope {
	var e envelope
	work, monthly, first := map[string]bool{}, map[string]int64{}, map[string]costed{}
	for _, l := range lines {
		e.Program += l.Amount
		work[l.Activity] = true
		if !l.left() {
			monthly[l.Activity] += l.Amount
			first[l.Activity] = l
		}
	}
	e.Work = len(work)
	for id, cost := range monthly {
		l := first[id]
		switch whole := pick(l.WholeOperational, 0); {
		case l.WholeReference == nil:
			e.Missing++
		case whole <= 0 && cost > 0:
			e.Missing++
		case whole <= 0 && cost == 0:
			e.Ceiling += *l.WholeReference
		case whole > 0:
			e.Ceiling += share(*l.WholeReference, cost, whole)
		}
	}
	if e.Missing == 0 {
		e.Deferred, e.Shortfall = max(0, e.Ceiling-e.Program), max(0, e.Program-e.Ceiling)
	}
	return e
}

// references is _reference_amounts_for_lines: what the regional card allows
// for each line; a line it cannot price has none.
func references(lines []costed) map[string]int64 {
	byWork, order := map[string][]costed{}, []string{}
	for _, l := range lines {
		if l.left() {
			continue
		}
		if byWork[l.Activity] == nil {
			order = append(order, l.Activity)
		}
		byWork[l.Activity] = append(byWork[l.Activity], l)
	}
	out := map[string]int64{}
	for _, id := range order {
		list := byWork[id]
		if list[0].WholeReference == nil {
			continue
		}
		whole := pick(list[0].WholeOperational, 0)
		if whole <= 0 {
			for _, l := range list {
				out[l.ID] = 0
			}
			continue
		}
		var chosen int64
		for _, l := range list {
			chosen += l.Amount
		}
		target := share(*list[0].WholeReference, chosen, whole)
		ref, op := parts(list[0].ReferenceParts), parts(list[0].OperationalParts)
		rest, largest := target, 0
		for i, l := range list {
			switch known, ok := ref[l.Setting]; {
			case ok && op[l.Setting] > 0:
				out[l.ID] = share(known, l.Amount, op[l.Setting])
			case chosen != 0:
				out[l.ID] = share(target, l.Amount, chosen)
			default:
				out[l.ID] = 0
			}
			rest -= out[l.ID]
			if l.Amount > list[largest].Amount {
				largest = i
			}
		}
		out[list[largest].ID] += rest
	}
	return out
}

// frozen is _create_snapshot's copy of the month: a row for each person and
// a row for each line.
func frozen(lines []costed) (staff, items []map[string]any) {
	refs := references(lines)
	type cell struct {
		work, schools    map[string]bool
		total, reference int64
	}
	type person struct {
		id, name string
		cells    map[string]*cell
		work     map[string]bool
		unpriced bool
		total    int64
	}
	people, order := map[string]*person{}, []*person{}
	money := budgetpage.UGXCompact
	items = []map[string]any{}
	for _, l := range lines {
		if l.left() {
			continue
		}
		who, name := l.Owner, l.OwnerName
		if who == "" {
			who = "unassigned"
		}
		if name == "" {
			name = "Unassigned"
		}
		p := people[who]
		if p == nil {
			p = &person{id: who, name: name, cells: map[string]*cell{}, work: map[string]bool{}}
			for _, k := range budgetColumns {
				p.cells[k] = &cell{work: map[string]bool{}, schools: map[string]bool{}}
			}
			people[who], order = p, append(order, p)
		}
		column := l.column()
		x := p.cells[column]
		x.work[l.Activity] = true
		if l.School != "" {
			x.schools[l.School] = true
		}
		x.total += l.Amount
		p.total += l.Amount
		p.work[l.Activity] = true
		item := map[string]any{"activity_id": l.Activity, "label": l.Label, "category": column, "amount": l.Amount,
			"amount_fmt": money(l.Amount), "operational_amount": l.Amount, "operational_amount_fmt": money(l.Amount),
			"reference_amount": nil, "reference_amount_fmt": "—", "difference": nil, "difference_fmt": "—", "staff": name,
			"planned_date": nil, "delivery_type": l.Delivery, "school_id": orNone(l.School), "school": orNone(l.SchoolName)}
		if l.Planned != nil {
			item["planned_date"] = l.Planned.Format(time.DateOnly)
		}
		if ref, ok := refs[l.ID]; ok {
			x.reference += ref
			item["reference_amount"], item["reference_amount_fmt"] = ref, money(ref)
			item["difference"], item["difference_fmt"] = ref-l.Amount, money(ref-l.Amount)
		} else {
			p.unpriced = true
		}
		items = append(items, item)
	}
	slices.SortStableFunc(order, func(a, b *person) int { return int(max(-1, min(1, b.total-a.total))) })
	staff = []map[string]any{}
	for _, p := range order {
		cells, reference := map[string]any{}, int64(0)
		for _, k := range budgetColumns {
			x := p.cells[k]
			n, unit := len(x.work), "—"
			if k == "partner_in_school_training" {
				n = len(x.schools)
			}
			if n > 0 {
				unit = money(share(x.total, 1, int64(n)))
			}
			cells[k] = map[string]any{"qty": n, "unit_cost": unit, "total": money(x.total), "reference_total": money(x.reference)}
			reference += x.reference
		}
		row := map[string]any{"user_id": p.id, "name": p.name, "cats": cells, "total": p.total, "total_fmt": money(p.total),
			"reference_total": reference, "reference_total_fmt": money(reference), "activity_count": len(p.work)}
		if p.unpriced {
			row["reference_total"], row["reference_total_fmt"] = nil, "—"
		}
		staff = append(staff, row)
	}
	return staff, items
}

// budgetFault is the first of _integrity_checks a submission fails on.
func budgetFault(c *desk.Call, fy, month int, lines []costed, program int64) (string, error) {
	seen := map[[3]string]bool{}
	unpriced, twice := false, false
	for _, l := range lines {
		if l.left() {
			continue
		}
		key := [3]string{l.Activity, l.Setting, l.Item}
		unpriced, twice = unpriced || l.Catalogue == "", twice || seen[key]
		seen[key] = true
	}
	if unpriced {
		return "All activity costs linked to planned activities", nil
	}
	var clean int64
	var orphans, cancelled, early bool
	const off = `a.status IN ('cancelled', 'rejected', 'deferred')`
	if _, err := c.One(`SELECT COALESCE(sum(l.amount) FILTER (WHERE a.deleted_at IS NULL AND NOT `+off+` AND NOT (a.delivery_type = 'partner' AND a.planned_date IS NULL)), 0)::bigint,
       COALESCE(bool_or(a.deleted_at IS NOT NULL), false), COALESCE(bool_or(a.deleted_at IS NULL AND `+off+`), false),
       COALESCE(bool_or(a.deleted_at IS NULL AND a.delivery_type = 'partner' AND a.status = 'assigned_to_partner' AND a.planned_date IS NOT NULL), false)
  FROM activity_schedule_cost_line l JOIN activity a ON a.id = l.activity_id WHERE l.month = $1 AND (a.fy = $2 OR l.fiscal_year = $2)`,
		[]any{month, strconv.Itoa(fy)}, &clean, &orphans, &cancelled, &early); err != nil {
		return "", err
	}
	switch over := program > clean; {
	case orphans && over:
		return "No orphan budget lines", nil
	case cancelled && over:
		return "No cancelled activities included", nil
	case twice:
		return "No duplicate ActivityBudgetLines", nil
	case early:
		return "Partner activities are scheduled before included", nil
	}
	return "", nil
}

func (s *Service) submitBudgetDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	fy, month, err := askedMonth(c)
	if err != nil {
		return nil, err
	}
	_, ids := home(c)
	lines, err := monthPlan(c, fy, month, ids)
	if err != nil {
		return nil, err
	}
	e := price(lines)
	name := budgetpage.MonthName(month)
	return desk.Form("Submit "+name+" budget to RVP", "FY "+strconv.Itoa(fy), "Submit to RVP",
		desk.Facts("Country operational request", ugx(e.Program), "Planned activities", strconv.Itoa(e.Work)),
		desk.Note("The month is locked as it stands until the RVP decides.", "info")), nil
}

// submitBudget is country_budget_service.send_to_rvp.
func (s *Service) submitBudget(c *desk.Call) (desk.Answer, error) {
	if !c.May("countryBudget.submit") && !c.Is(director) {
		return desk.Answer{}, desk.Refuse("Only the Country Director can submit the monthly budget to the RVP.")
	}
	fy, month, err := askedMonth(c)
	if err != nil {
		return desk.Answer{}, err
	}
	country, ids := home(c)
	key := budgetpage.MonthKey(fy, month)
	var id, status string
	if _, err := c.One(`SELECT gateway_money_desk.open_budget($1, $2, $3, $4)`, []any{country, key, strconv.Itoa(fy), c.Now}, &id); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.One(`SELECT status FROM monthly_work_plan_budget WHERE id = $1`, []any{id}, &status); err != nil {
		return desk.Answer{}, err
	}
	if !desk.Among(status, "draft_generated", "cd_review", "admin_plan_added", "returned_by_rvp") {
		return desk.Answer{}, desk.Refuse("This budget has already been submitted.")
	}
	lines, err := monthPlan(c, fy, month, ids)
	if err != nil {
		return desk.Answer{}, err
	}
	e := price(lines)
	fault, err := budgetFault(c, fy, month, lines, e.Program)
	if err != nil {
		return desk.Answer{}, err
	}
	if fault == "" && e.Program <= 0 {
		return desk.Answer{}, desk.Refuse("This budget is %s 0. Plan costed work for the month before you send it.", homecountry.Currency)
	}
	if fault != "" {
		return desk.Answer{}, desk.Refuse("%s", "Cannot submit — validation failed: "+fault)
	}
	staff, items := frozen(lines)
	var version int
	if _, err := c.One(`SELECT gateway_money_desk.submit_budget($1, $2, $3, $4, $5, $6)`,
		[]any{id, e, staff, items, c.Person.UserID, c.Now}, &version); err != nil {
		return desk.Answer{}, err
	}
	figures := map[string]any{"total": e.Program, "version": version, "regional_standard_ceiling": e.Ceiling,
		"operational_activity_requirement": e.Program, "strategic_reserve_requested": 0, "deferred_amount": e.Deferred}
	if err := budgetAudit(c, "country_budget.submit_to_rvp", id, key, "", with(figures, "country_funding_shortfall", e.Shortfall)); err != nil {
		return desk.Answer{}, err
	}
	name, year := budgetpage.MonthName(month), strconv.Itoa(fy)
	if err := tellRole(c, regional, id, "country_budget_submitted", "Monthly Fund Request ready for approval",
		homecountry.Name+" "+name+" "+year+" Monthly Fund Request ("+budgetpage.UGXCompact(e.Program)+") is ready for your approval."); err != nil {
		return desk.Answer{}, err
	}
	if err := budgetAudit(c, "country_budget.submitted_to_rvp", id, key, year, figures); err != nil {
		return desk.Answer{}, err
	}
	// The month after it is made ready; a failure leaves the submission.
	if err := c.Try(func() error { return nextMonth(c, country, key, fy, month) }); err != nil {
		if err := budgetAudit(c, "country_budget.preparation_failed", id, key, year, map[string]any{"previous_month_key": key}); err != nil {
			return desk.Answer{}, err
		}
	}
	return desk.Answer{Message: key + " Monthly Fund Request sent to the RVP for approval."}, nil
}

func nextMonth(c *desk.Call, country, before string, fy, month int) error {
	month++
	switch month {
	case 10:
		fy++
	case 13:
		month = 1
	}
	key, id := budgetpage.MonthKey(fy, month), ""
	if _, err := c.One(`SELECT gateway_money_desk.open_budget($1, $2, $3, $4)`, []any{country, key, strconv.Itoa(fy), c.Now}, &id); err != nil {
		return err
	}
	return budgetAudit(c, "country_budget.next_month_prepared", id, key, strconv.Itoa(fy), map[string]any{"previous_month_key": before})
}

func with(m map[string]any, key string, value any) map[string]any {
	out := map[string]any{key: value}
	for k, v := range m {
		out[k] = v
	}
	return out
}

func budgetAudit(c *desk.Call, action, id, key, fy string, payload map[string]any) error {
	payload = with(payload, "month_key", key)
	if fy != "" {
		payload["fy"] = fy
	}
	return c.Audit(action, "MonthlyWorkPlanBudget", id, payload)
}

// tellRole tells everyone working in the role.
func tellRole(c *desk.Call, role, id, event, title, body string) error {
	ids, err := desk.Column[string](c, `SELECT id FROM "user" WHERE active_role = $1 AND is_active`, role)
	if err != nil {
		return err
	}
	tell(c, "MonthlyWorkPlanBudget", id, event, title, body, ids...)
	return nil
}

// submitted is the month the RVP decides on, locked.
type submitted struct {
	ID, Key, FY, Country, Status string
	Total, Reserve               int64
}

func budgetToDecide(c *desk.Call, verb string) (*submitted, error) {
	if !c.May("countryBudget.approve") && !c.Is(regional) {
		return nil, desk.Refuse("Only the Regional Vice President can approve or return this budget.")
	}
	id := c.Query.Get("budget_id")
	if err := hold(c, "budget", id); err != nil {
		return nil, err
	}
	b, err := one[submitted](c, `SELECT id, month_key, fy, COALESCE(country_id, ''), status, total_amount, strategic_reserve_requested FROM monthly_work_plan_budget WHERE id = $1`, id)
	if err != nil {
		return nil, err
	}
	mine, _ := home(c)
	switch {
	case b == nil:
		return nil, desk.Refuse(noBudget)
	case b.Country != "" && b.Country != mine && b.Country != homeCountry:
		return nil, desk.Refuse("This budget belongs to a country outside your region.")
	case b.Status != "submitted_to_rvp":
		return nil, desk.Refuse("%s", "Only a submitted budget can be "+verb+".")
	}
	return b, nil
}

func (b submitted) month() string {
	n, _ := strconv.Atoi(b.Key[max(0, len(b.Key)-2):])
	return budgetpage.MonthName(n)
}

func budgetName(c *desk.Call) string {
	n, _ := strconv.Atoi(c.Query.Get("month"))
	return budgetpage.MonthName(n) + " " + c.Query.Get("fy")
}

func (s *Service) approveBudgetDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	return desk.Form("Approve "+budgetName(c)+" general budget", "", "Approve",
		desk.Line("The Accountant is told it is ready to prepare for disbursement, and the Country Director that you approved it.")), nil
}

// approveBudget is country_budget_service.approve.
func (s *Service) approveBudget(c *desk.Call) (desk.Answer, error) {
	b, err := budgetToDecide(c, "approved")
	if err != nil {
		return desk.Answer{}, err
	}
	var reserve, refused *string
	if _, err := c.One(`SELECT reserve, refused FROM gateway_money_desk.decide_budget($1, $2, NULL, NULL, $3)`,
		[]any{b.ID, c.Person.UserID, c.Now}, &reserve, &refused); err != nil {
		return desk.Answer{}, err
	}
	if refused != nil {
		return desk.Answer{}, desk.Refuse("%s", *refused)
	}
	if reserve != nil {
		if err := c.Audit("strategic_reserve.approved_from_country_envelope", "CountryStrategicActivityReserve", *reserve,
			map[string]any{"monthlyBudgetId": b.ID, "monthKey": b.Key, "amount": b.Reserve}); err != nil {
			return desk.Answer{}, err
		}
	}
	total := map[string]any{"total": b.Total}
	if err := budgetAudit(c, "country_budget.approve", b.ID, b.Key, "", total); err != nil {
		return desk.Answer{}, err
	}
	name := b.month() + " " + b.FY
	if err := tellRole(c, director, b.ID, "country_budget_approved", "General Budget approved by RVP", name+" General Budget was approved by the RVP."); err != nil {
		return desk.Answer{}, err
	}
	if err := tellRole(c, accountant, b.ID, "country_budget_approved", "General Budget ready for disbursement",
		name+" General Budget ("+budgetpage.UGXCompact(b.Total)+") was approved and is ready to prepare for disbursement."); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: b.Key + " Monthly Fund Request approved."},
		budgetAudit(c, "country_budget.approved_by_rvp", b.ID, b.Key, b.FY, total)
}

func (s *Service) returnBudgetDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	return desk.Form("Return "+budgetName(c)+" general budget", "", "Return for correction",
		desk.Line("The CD is notified and receives a correction To-Do."),
		desk.Select("reason", "Reason", "", true, budgetReasons.Options("Select a reason…")),
		desk.Area("comment", "Categories and corrections (optional)", "", false, 400, "What the CD should correct…")), nil
}

// returnBudget is country_budget_service.return_budget.
func (s *Service) returnBudget(c *desk.Call) (desk.Answer, error) {
	reason, note := c.Values.Text("reason"), c.Values.Text("comment")
	if reason == "" {
		return desk.Answer{}, desk.Refuse(noReason)
	}
	b, err := budgetToDecide(c, "returned")
	if err != nil {
		return desk.Answer{}, err
	}
	full := reason
	if note != "" {
		full += " — " + note
	}
	if _, err := c.Exec(`SELECT gateway_money_desk.decide_budget($1, $2, $3, $4, $5)`, b.ID, c.Person.UserID, reason, full, c.Now); err != nil {
		return desk.Answer{}, err
	}
	why := map[string]any{"reason": reason}
	if err := budgetAudit(c, "country_budget.return", b.ID, b.Key, "", why); err != nil {
		return desk.Answer{}, err
	}
	if err := tellRole(c, director, b.ID, "country_budget_returned", "General Budget returned by RVP",
		fmt.Sprintf("%s %s General Budget was returned by the RVP. Reason: %s", b.month(), b.FY, reason)); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: b.Key + " Monthly Fund Request returned for correction."},
		budgetAudit(c, "country_budget.returned_by_rvp", b.ID, b.Key, b.FY, why)
}

// drawBudget offers the month's submission to the Country Director, and its
// approval to the RVP beside the Return the page already has.
func (s *Service) drawBudget(c *desk.Call, page *screensv1.GetPageResponse) error {
	var links *screensv1.PageLinks
	desk.Blocks(page, func(b *screensv1.PageBlock) {
		if b.GetPanel().GetTitle() == "Monthly Budget Approval" {
			links = b.GetPanel().GetItems()[0].GetLinks()
		}
	})
	if links == nil || !c.Is(director, regional) || !c.Opens(countryGate) {
		return nil
	}
	sources, err := url.Parse(links.GetLinks()[0].GetHref())
	if err != nil {
		return err
	}
	ask := sources.Query()
	fy, _ := strconv.Atoi(ask.Get("fy"))
	month, _ := strconv.Atoi(ask.Get("month"))
	country, _ := home(c)
	id, status := "", "draft_generated"
	if _, err := c.One(`SELECT id, status FROM monthly_work_plan_budget WHERE country_id = $1 AND month_key = $2`,
		[]any{country, budgetpage.MonthKey(fy, month)}, &id, &status); err != nil {
		return err
	}
	switch {
	case c.Is(director) && desk.Among(status, "draft_generated", "cd_review", "admin_plan_added", "returned_by_rvp"):
		links.Links = append(links.Links, &screensv1.PageLink{Text: "Submit " + budgetpage.MonthName(month) + " budget to RVP",
			Href: "/country-budget/submit?" + ask.Encode(), Drawer: true})
	case c.Is(regional) && status == "submitted_to_rvp":
		ask.Set("budget_id", id)
		links.Links = slices.Insert(links.Links, len(links.Links)-1,
			&screensv1.PageLink{Text: "Approve", Href: "/country-budget/approve?" + ask.Encode(), Drawer: true})
	}
	return nil
}
