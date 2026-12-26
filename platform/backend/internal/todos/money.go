package todos

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// What the money asks of the people who approve and pay it. Each row names
// one request, advance or payment of the reader's own team or country.

// approvalsShown is how many waiting requests, and claims, an approver's
// list names.
const approvalsShown = 15

// approvalTodos is the approver's part of _fund_request_todos: the weekly
// requests at the reader's desk (a Programme Lead's own team's, a Country
// Director's own country's) and the accountabilities to confirm.
func approvalTodos(ctx context.Context, s *Service, r *reader, status string) ([]todo, error) {
	lead := r.role == leadRole
	from := func(user string) (string, any) { return personHeld(user, 2), r.heldBy() }
	if lead {
		team, err := s.supervisees(ctx, r)
		if err != nil || len(team) == 0 {
			return nil, err
		}
		from = func(user string) (string, any) { return user + " = ANY($2::text[])", team }
	}
	where, of := from("w.responsible_user")
	out, err := rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
		var id, owner string
		var start, end time.Time
		if err := row.Scan(&id, &owner, &start, &end); err != nil {
			return todo{}, err
		}
		whose, url := "Fund request ", "/fund-requests/weekly/"+id
		if lead {
			url = "/fund-approvals"
			if owner != "" {
				whose = owner + "'s week of "
			}
		}
		t := asked("wfr-appr-"+id, "Approve Fund Request", whose+monthDay(start)+"–"+monthDay(end)+" awaits your approval", "Approval", "high",
			"Weekly Fund Request · "+monthDay(start), "Review", url)
		t.DueLabel, t.Due = "Week of "+dayMonth(start), dateOf(start)
		return t, nil
	}, `SELECT w.id, COALESCE(u.name, ''), w.week_start_date, w.week_end_date FROM weekly_fund_request w LEFT JOIN "user" u ON u.id = w.responsible_user
WHERE w.status = $1 AND `+where+` ORDER BY w.week_start_date DESC, w.id LIMIT $3`, status, of, approvalsShown)
	if err != nil {
		return nil, err
	}
	where, of = from("a.responsible_user_id")
	claims, err := rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
		var id, status, week string
		var spent int64
		if err := row.Scan(&id, &status, &spent, &week); err != nil {
			return todo{}, err
		}
		title, what := "Approve Fund Accountability", "accountability"
		if status == claimStatus {
			title, what = "Approve Reimbursement Claim", "self-funded claim"
		}
		url := "/fund-requests/weekly"
		switch {
		case week != "":
			url = "/fund-requests/weekly/" + week
		case lead:
			url = "/fund-approvals"
		}
		return asked("adv-plakt-"+id, title, money(spent)+" "+what+" awaits your confirmation that the money is accounted for.", "Approval", "medium",
			"Fund Accountability", "Review", url), nil
	}, `SELECT a.id, a.status, COALESCE(a.accounted_amount, 0)::bigint, COALESCE((SELECT l.weekly_fund_request_id FROM weekly_fund_request_line l
  WHERE l.activity_budget_line_id = a.budget_line_id ORDER BY l.created_at DESC, l.id LIMIT 1), '')
FROM advance_request a WHERE a.status = ANY($1) AND `+where+` ORDER BY a.accountability_submitted_at DESC NULLS FIRST, a.id LIMIT $3`,
		rules.Lead.AdvanceApproverPendingStatuses, of, approvalsShown)
	return append(out, claims...), err
}

// cutPair splits two words a query joined with a new line.
func cutPair(s string) (string, string) {
	a, b, _ := strings.Cut(s, "\n")
	return a, b
}

// claimStatus is an over-spend or self-funded claim waiting on its approver.
const claimStatus = "reimbursement_pl_pending"

const (
	// accountantShown is how many rows the Accountant's list holds.
	accountantShown = 20
	// staleAdvanceDays is how long money may be out before its missing
	// accountability is chased.
	staleAdvanceDays = 14
)

// The week's request an advance is paid from, and the week it starts.
const (
	weekLine = `FROM weekly_fund_request_line l JOIN weekly_fund_request w ON w.id = l.weekly_fund_request_id
  WHERE l.activity_budget_line_id = a.budget_line_id ORDER BY l.created_at DESC, l.id LIMIT 1`
	weekOf   = `COALESCE((SELECT w.id ` + weekLine + `), '')`
	weekFrom = `(SELECT w.week_start_date ` + weekLine + `)`
)

// accountantTodos is _accountant_todos: what is ready to pay out in the
// reader's country, the accountabilities to clear, and the settlements that
// stayed open.
func accountantTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if r.role != "Accountant" && r.role != adminRole {
		return nil, nil
	}
	at, held := rules.Admin.AccountantQueueStatuses, r.heldBy()
	ready := func(id, title, description, linked, label, url string) todo {
		t := asked(id, title, description, "Finance", "high", linked, label, url)
		t.Due = &r.today
		return t
	}
	owed := func(id, title, description, url string) todo {
		t := asked(id, title, description, "Finance", "high", truncateRunes(description, 60), "Open", url)
		return t
	}
	// deskOn is the disbursement desk with a week's request open, or the desk.
	deskOn := func(request string, week *time.Time) string {
		if request == "" || week == nil {
			return "/disbursements"
		}
		return "/disbursements?" + url.Values{"fy": {schooldirectory.OperationalFY(*week)}, "month": {strconv.Itoa(int(week.Month()))},
			"item": {"wfr:" + request}}.Encode()
	}
	const desk, partners = "/disbursements", "/accounts/partner-payments/"
	stale := r.today.AddDate(0, 0, -staleAdvanceDays)
	var out []todo
	for _, q := range []struct {
		row  func(id, words string, amount int64, day *time.Time) todo
		sql  string
		args []any
	}{
		{func(id, who string, _ int64, _ *time.Time) todo {
			var period string
			who, period = cutPair(who)
			return ready("disb-fr-"+id, "Disburse "+who+" Fund Plan", period+" plan approved by the PL — ready for disbursement", "Fund Plan · "+period, "Disburse", desk)
		}, `SELECT f.id, COALESCE(NULLIF(u.name, ''), 'CCEO') || E'\n' || COALESCE(f.period_key, ''), 0::bigint, NULL::date FROM fund_request f LEFT JOIN "user" u ON u.id = f.submitted_by_user_id
WHERE f.period = 'monthly' AND f.status = $1 AND ` + personHeld("f.submitted_by_user_id", 2) + ` ORDER BY f.reviewed_at DESC NULLS FIRST, f.id LIMIT 10`, []any{at["monthly_request"], held}},
		{func(id, _ string, _ int64, _ *time.Time) todo {
			return ready("partner-clear-"+id, "Clear Partner Balance", "IA verified the partner's work — the 50% MOU advance is out and the remaining balance is ready to clear",
				"Partner Activity · #"+truncateRunes(id, 8), "Clear Balance", partners)
		}, `SELECT a.id, '', 0::bigint, NULL::date FROM activity a WHERE a.deleted_at IS NULL AND a.delivery_type = 'partner' AND a.status = $1 AND ` + workHeld("a.id", 2) + `
  AND EXISTS (SELECT 1 FROM partner_payment p WHERE p.activity_id = a.id AND p.payment_type = 'advance')
  AND NOT EXISTS (SELECT 1 FROM partner_payment p WHERE p.activity_id = a.id AND p.payment_type = 'clearance') ORDER BY a.updated_at, a.id LIMIT 10`, []any{at["partner_clearance"], held}},
		{func(id, _ string, _ int64, week *time.Time) todo {
			return ready("disb-wfr-"+id, "Disburse Weekly Advance", "Confirmed advance for week "+monthDay(*week)+" awaits disbursement", "Weekly Advance · "+monthDay(*week), "Disburse", deskOn(id, week))
		}, `SELECT w.id, '', 0::bigint, w.week_start_date FROM weekly_fund_request w WHERE w.status = $1 AND ` + personHeld("w.responsible_user", 2) + `
ORDER BY w.week_start_date DESC, w.id LIMIT 10`, []any{at["weekly_request"], held}},
		{func(id, words string, spent int64, week *time.Time) todo {
			activity, words := cutPair(words)
			receipt, request := cutPair(words)
			return ready("acct-review-"+id, "Review Accountability", "Accountability submitted (NetSuite "+receipt+", "+money(spent)+" spent) awaits your clearance", "Advance · "+activity, "Review", deskOn(request, week))
		}, `SELECT a.id, a.activity_id || E'\n' || COALESCE(NULLIF(a.accountability_netsuite_id, ''), '—') || E'\n' || ` + weekOf + `, COALESCE(a.accounted_amount, 0)::bigint, ` + weekFrom + ` FROM advance_request a
WHERE a.status = $1 AND ` + workHeld("a.activity_id", 2) + ` ORDER BY a.accountability_submitted_at NULLS LAST, a.id LIMIT 8`, []any{at["accountability"], held}},
		{func(id, request string, amount int64, week *time.Time) todo {
			t := owed("reimb-"+id, "Process Reimbursement", money(amount)+" owed on an advance-funded over-spend", deskOn(request, week))
			t.Priority = "critical"
			return t
		}, `SELECT a.id, ` + weekOf + `, COALESCE(NULLIF(a.reimbursed_amount, 0), a.accounted_amount, 0)::bigint, ` + weekFrom + ` FROM advance_request a
WHERE a.status = $1 AND ` + workHeld("a.activity_id", 2) + ` ORDER BY a.created_at, a.id LIMIT 5`, []any{at["reimbursement"], held}},
		{func(id, request string, amount int64, week *time.Time) todo {
			return owed("return-"+id, "Verify Returned Cash", money(amount)+" returned and awaiting your verification", deskOn(request, week))
		}, `SELECT a.id, ` + weekOf + `, a.returned_amount::bigint, ` + weekFrom + ` FROM advance_request a
WHERE a.returned_amount > $1 AND a.return_verified_at IS NULL AND ` + workHeld("a.activity_id", 2) + ` ORDER BY a.created_at, a.id LIMIT 5`, []any{0, held}},
		{func(id, who string, _ int64, _ *time.Time) todo {
			return owed("ppay-"+id, "Pay Partner", who+" has IA-verified work awaiting payment", partners)
		}, `SELECT a.id, COALESCE(NULLIF(p.name, ''), 'A partner'), 0::bigint, NULL::date FROM activity a LEFT JOIN partner p ON p.id = a.assigned_partner_id
WHERE a.deleted_at IS NULL AND a.delivery_type = 'partner' AND a.payment_status = $1 AND ` + workHeld("a.id", 2) + ` ORDER BY a.created_at, a.id LIMIT 5`, []any{at["partner_payable"], held}},
		{func(id, request string, amount int64, week *time.Time) todo {
			t := owed("stale-"+id, "Chase Overdue Accountability", money(amount)+" disbursed over 14 days ago with no accountability submitted", deskOn(request, week))
			t.Priority, t.StatusKey, t.StatusLabel, t.StatusTone = "critical", "overdue", "Overdue", "danger"
			t.DueLabel, t.DueTone, t.Due = "Overdue", "danger", &stale
			return t
		}, `SELECT a.id, ` + weekOf + `, COALESCE(a.disbursed_amount, 0)::bigint, ` + weekFrom + ` FROM advance_request a WHERE a.status = $1 AND ` + workHeld("a.activity_id", 2) + `
  AND (a.disbursed_at AT TIME ZONE $3)::date < $4 ORDER BY a.created_at, a.id LIMIT 5`, []any{at["disbursed"], held, zone.String(), stale}},
	} {
		got, err := rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
			var id, words string
			var amount int64
			var day *time.Time
			if err := row.Scan(&id, &words, &amount, &day); err != nil {
				return todo{}, err
			}
			return q.row(id, words, amount, day), nil
		}, q.sql, q.args...)
		if err != nil {
			return nil, fmt.Errorf("todos: reading the accountant's queue: %w", err)
		}
		out = append(out, got...)
	}
	return out[:min(len(out), accountantShown)], nil
}
