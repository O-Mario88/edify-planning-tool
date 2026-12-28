// Package moneydesk is what the approver and the accountant do with field
// money, saved through Go: the weekly request's approval, return and payment,
// the monthly plan's, an advance's accountability and reimbursement, the
// partner invoice and payment, and an activity's closure
// (apps.fund_requests and apps.activities.closure_services). What the owner
// does with their own week is internal/daymoney.
package moneydesk

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/moneynotice"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
)

const (
	weeklyGate    = "/fund-requests/weekly"
	approvalsGate = "/fund-approvals"
	desksGate     = "/disbursements"
	partnersGate  = "/accounts/partner-payments/"

	payAct         = "payment.act"
	escalated      = "fundRequest.approveEscalated"
	unauthorized   = "Unauthorized"
	noReason       = "A return reason is required."
	longReason     = "Keep the return reason within 500 characters."
	onlyPays       = "Only a Program Accountant can disburse funds."
	onlyAccountant = "Only a Program Accountant can act on disbursements."
	closureGate    = "/planning"
	badTotal       = "Disbursed amount must be positive and within the approved total."
	accountant     = "Accountant"
	lead           = "Program Lead"
	director       = "CountryDirector"
)

// Service makes the saves.
type Service struct {
	// visits prices a day again once the week that froze it is returned.
	visits *activities.Service
}

// New makes the service.
func New(visits *activities.Service) *Service { return &Service{visits: visits} }

// Routes are the money paths.
func (s *Service) Routes() []desk.Route {
	const week = `/fund-requests/weekly/([^/]+)`
	return []desk.Route{
		{Path: week + "/approve", Gate: weeklyGate, Drawer: s.approveWeekDrawer, Save: s.approveWeek},
		{Path: week + "/(?:return|return-drawer)", Gate: weeklyGate, Drawer: s.returnWeekDrawer, Save: s.returnWeek},
		{Path: "/fund-requests/advances/([^/]+)/pl-approve", Gate: weeklyGate, Save: s.approveAccounts, Drawer: s.approveAccountsDrawer},
		{Path: "/fund-requests/advances/([^/]+)/pl-return", Gate: weeklyGate, Save: s.returnAccounts, Drawer: s.returnAccountsDrawer},
		forVicePresident(weekOwner, desk.Route{Path: "/regional/budget/requests/([^/]+)/approve", Drawer: s.approveWeekDrawer, Save: s.approveWeek}),
		forVicePresident(weekOwner, desk.Route{Path: "/regional/budget/requests/([^/]+)/return", Drawer: s.returnWeekDrawer, Save: s.returnWeek}),
		forVicePresident(accountsOwner, desk.Route{Path: "/regional/budget/accounts/([^/]+)/approve", Drawer: s.approveAccountsDrawer, Save: s.approveAccounts}),
		forVicePresident(accountsOwner, desk.Route{Path: "/regional/budget/accounts/([^/]+)/return", Drawer: s.returnAccountsDrawer, Save: s.returnAccounts}),
		{Path: "/fund-approvals/approve", Gate: approvalsGate, Drawer: s.approvePlanDrawer, Save: s.approvePlan},
		{Path: "/fund-approvals/return", Gate: approvalsGate, Drawer: s.returnPlanDrawer, Save: s.returnPlan},
		{Path: "/fund-approvals/approve-all", Gate: approvalsGate, Save: s.approveAll,
			Drawer: desk.Confirm("Approve All Valid", "", "Every request of this week that waits on you and passes its checks goes to the Accountant. The others stay as they are.", "Approve All Valid")},
		{Path: "/fund-approvals/invoices/([^/]+)/confirm", Gate: approvalsGate, Save: s.confirmInvoice,
			Drawer: desk.Confirm("Confirm Invoice", "", "You confirm the invoice against the plan. It goes to the Accountant to pay.", "Confirm Invoice")},
		{Path: "/fund-approvals/invoices/([^/]+)/return", Gate: approvalsGate, Drawer: s.returnInvoiceDrawer, Save: s.returnInvoice},
		{Path: "/country-budget/submit", Gate: countryGate, Drawer: s.submitBudgetDrawer, Save: s.submitBudget},
		{Path: "/country-budget/approve", Gate: countryGate, Drawer: s.approveBudgetDrawer, Save: s.approveBudget},
		{Path: "/country-budget/return", Gate: countryGate, Drawer: s.returnBudgetDrawer, Save: s.returnBudget},
		{Path: workPlan + "/submit-to-rvp", Gate: workPlan, Drawer: s.submitPlanDrawer, Save: s.submitPlan},
		{Path: workPlan + "/rvp-decision/(approve|return)", Gate: workPlan, Drawer: s.decidePlanDrawer, Save: s.decidePlan},
		{Path: "/rvp/annual/([^/]+)/(approve|return)", Gate: "/rvp/annual/x/action", Roles: executives, Drawer: s.annualDrawer, Save: s.decideYear},
		{Path: "/rvp/project/([^/]+)/decision", Gate: "/rvp/project/x/decision", Roles: executives, Drawer: s.projectDrawer, Save: s.decideProject},
		{Path: "/rvp/strategy-note", Gate: "/rvp/strategy-note", Roles: executives, Drawer: s.noteDrawer, Save: s.addNote},
		{Path: "/cost-settings/initialize-default", Gate: ratesGate, Drawer: s.defaultRatesDrawer, Save: s.defaultRates},
		{Path: "/cost-settings/carry-forward", Gate: ratesGate, Drawer: s.carryRatesDrawer, Save: s.carryRates},
		{Path: "/disbursements/drawer", Gate: desksGate, Drawer: s.monthDrawer, Save: s.month},
		{Path: "/finance/actions/drawer", Gate: desksGate, Drawer: s.actionDrawer, Save: s.action},
		{Path: "/accounts/partner-invoices/([^/]+)/pay", Gate: partnersGate, Drawer: s.payInvoiceDrawer, Save: s.payInvoice},
		{Path: "/accounts/partner-invoices/([^/]+)/void", Gate: partnersGate, Drawer: s.voidInvoiceDrawer, Save: s.voidInvoice},
		{Path: amendmentsPage + "/([^/]+)/(approve|return|reject)", Gate: amendmentsPage, Drawer: s.amendmentDrawer, Save: s.reviewAmendment},
		{Path: "/activities/([^/]+)/closure/close", Gate: closureGate, Save: s.close,
			Drawer: desk.Confirm("Close Activity", "", "The record is locked, its figures are frozen and it moves to Completed Activities.", "Close Activity")},
		{Path: "/activities/([^/]+)/reopen", Gate: closureGate, Drawer: s.reopenDrawer, Save: s.reopen},
	}
}

// hold takes a row's lock for the rest of the save.
func hold(c *desk.Call, kind, id string) error {
	_, err := c.Exec(`SELECT gateway_money_desk.hold($1, $2)`, kind, id)
	return err
}

// one reads one row by position; nil when there is none.
func one[T any](c *desk.Call, sql string, args ...any) (*T, error) {
	rows, err := desk.Rows[T](c, sql, args...)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// withheld is refuse_withheld for a fund decision: an acting appointment
// leaves it with the leader.
func withheld(c *desk.Call, what string) error {
	if !c.Person.ActsForLeader() || c.Person.Acting == nil {
		return nil
	}
	return desk.Refuse("%s", what+" is not part of an acting appointment. It stays with "+c.Person.Acting.SeatName+".")
}

// supervises is whether the person leads the owner of the money.
func supervises(c *desk.Call, owner string) (yes bool, err error) {
	_, err = c.One(`SELECT EXISTS (SELECT 1 FROM staff_supervisor_assignment a JOIN staff_profile boss ON boss.id = a.supervisor_id
  JOIN staff_profile own ON own.id = a.supervisee_id WHERE boss.user_id = $1 AND own.user_id = $2)`, []any{c.Person.UserID, owner}, &yes)
	return yes, err
}

// Whose money a decision on the regional budget page is about.
const (
	weekOwner     = `SELECT responsible_user FROM weekly_fund_request WHERE id = $1`
	accountsOwner = `SELECT COALESCE(responsible_user_id, '') FROM advance_request WHERE id = $1`
)

// vicePresident refuses everyone but the Regional Vice President of the
// region the owner of the money works in, or whoever stands in for them.
func vicePresident(c *desk.Call, owner string) error {
	leader, err := orgstructure.SpendingApprover(c, c.Q, owner, c.Now)
	if err == nil && (leader == "" || leader != c.Person.UserID) {
		err = desk.Refuse("Only the Regional Vice President can act on this request.")
	}
	return err
}

// forVicePresident keeps a decision on the regional budget page to whoever may take it:
// anyone else is told nothing of the request.
func forVicePresident(owner string, v desk.Route) desk.Route {
	check := func(c *desk.Call) error {
		var of string
		if found, err := c.One(owner, []any{c.Args[0]}, &of); err != nil {
			return err
		} else if !found {
			return desk.Refuse(desk.NoPage)
		}
		err := vicePresident(c, of)
		if _, said := desk.Said(err); said {
			return desk.Refuse(desk.NoPage)
		}
		return err
	}
	drawer, save := v.Drawer, v.Save
	v.Open = true
	v.Drawer = func(c *desk.Call) (*screensv1.PageDrawer, error) {
		if err := check(c); err != nil {
			return nil, err
		}
		return drawer(c)
	}
	v.Save = func(c *desk.Call) (desk.Answer, error) {
		if err := check(c); err != nil {
			return desk.Answer{}, err
		}
		return save(c)
	}
	return v
}

func countryAuthority(c *desk.Call) bool {
	return rbac.Grants(c.Person.RoleKey(), escalated) || c.Is(director)
}

// accountants are who is told money waits on them.
func accountants(c *desk.Call) ([]string, error) {
	return desk.Column[string](c, `SELECT id FROM "user" WHERE active_role = 'Accountant' AND is_active ORDER BY created_at DESC`)
}

// closes takes down the notices a step has answered; the decision stands
// without it.
func closes(c *desk.Call, step, kind, id string) {
	if err := c.Try(func() error { return moneynotice.Close(c, c.Tx(), step, kind, id, c.Now) }); err != nil {
		c.Logger().WarnContext(c, "the notices a money step answered stay open", "step", step, "record", id, "error", err.Error())
	}
}

// tell sends a finance notice and takes down the ones it answers; the
// decision stands without it.
func tell(c *desk.Call, kind, id, event, title, body string, to ...string) {
	people := []string{}
	for _, p := range to {
		if p != "" {
			people = append(people, p)
		}
	}
	closes(c, event, kind, id)
	c.Tells(desk.Notice{Event: event, Category: "finance", Priority: "high", Title: title, Body: body, Kind: kind, ID: id}, people...)
}

func tellAccountants(c *desk.Call, kind, id, event, title, body string) error {
	ids, err := accountants(c)
	if err != nil {
		return err
	}
	tell(c, kind, id, event, title, body, ids...)
	return nil
}

func ugx(n int64) string { return homecountry.Currency + " " + desk.Thousands(n) }

func pick(n *int64, other int64) int64 {
	if n == nil {
		return other
	}
	return *n
}

// cut is Python's text[:n].
func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func strip(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}

func isConstraint(err error, name string) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && strings.Contains(pg.ConstraintName, name)
}

// resplit is resync_stale_batches: the owner's days of a week whose split
// went stale while the week was locked, priced again once it is open.
func (s *Service) resplit(c *desk.Call, owner string, start, end time.Time) error {
	days, err := desk.Column[string](c, `SELECT batch_id FROM gateway_day_money.stale_days($1, $2::date, $3::date)`,
		owner, start.Format(time.DateOnly), end.Format(time.DateOnly))
	if err != nil || len(days) == 0 {
		return err
	}
	c.AfterCommit(func(ctx context.Context) {
		for _, day := range days {
			s.visits.RepriceDay(ctx, day)
		}
	})
	return nil
}

// pages with no row of this name answer what get_object_or_404 does.
func missing(what string) error { return desk.Refuse("%s", what+" not found.") }

// span is "Jan 05 – Jan 11".
func span(start, end time.Time) string {
	return start.Format("Jan 02") + " – " + end.Format("Jan 02")
}

// whole is int(text): given is false for a blank, ok for what is no number.
func whole(text string) (n int64, given, ok bool) {
	if text = strings.TrimSpace(text); text == "" {
		return 0, false, true
	}
	n, err := strconv.ParseInt(text, 10, 64)
	return n, true, err == nil
}
