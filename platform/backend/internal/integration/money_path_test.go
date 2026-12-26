//go:build integration

package integration

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
)

// funded is an officer's approved work, on a week and on a month plan.
type funded struct {
	officer, week, month string
	work, lines, advance []string
}

// fund stages one visit for each amount, its cost line and its approved
// advance, on one weekly request and one monthly plan waiting for payment.
func fund(t *testing.T, amounts ...int64) funded {
	t.Helper()
	ctx := context.Background()
	var source, staff string
	f := funded{week: cuid.New(), month: cuid.New()}
	if err := admin.QueryRow(ctx, `SELECT a.id, sp.id, u.id FROM activity a, staff_profile sp JOIN "user" u ON u.id = sp.user_id
WHERE u.email = 'cceo@edify.org' AND a.deleted_at IS NULL AND a.activity_type = 'school_visit' AND a.delivery_type = 'staff'
  AND a.project_id IS NULL ORDER BY a.id LIMIT 1`).Scan(&source, &staff, &f.officer); err != nil {
		t.Skipf("no staff visit in this seed: %v", err)
	}
	var total int64
	for range amounts {
		f.work = append(f.work, copyWork(t, source, `'status', 'scheduled', 'responsible_staff_id', $6::text`, staff))
		f.lines, f.advance = append(f.lines, cuid.New()), append(f.advance, cuid.New())
	}
	for _, a := range amounts {
		total += a
	}
	put := func(q string, args ...any) {
		t.Helper()
		if _, err := admin.Exec(ctx, q, args...); err != nil {
			t.Fatalf("staging the money: %v", err)
		}
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM disbursement WHERE activity_id = ANY($1)`,
			`DELETE FROM fund_request_item WHERE activity_id = ANY($1)`,
			`DELETE FROM weekly_fund_request_line WHERE activity_budget_line_id IN (SELECT id FROM activity_schedule_cost_line WHERE activity_id = ANY($1))`,
			`DELETE FROM advance_request WHERE activity_id = ANY($1)`,
			`DELETE FROM activity_schedule_cost_line WHERE activity_id = ANY($1)`,
		} {
			_, _ = admin.Exec(ctx, q, f.work)
		}
		_, _ = admin.Exec(ctx, `DELETE FROM fund_request WHERE id = $1`, f.month)
		_, _ = admin.Exec(ctx, `DELETE FROM weekly_fund_request WHERE id = $1`, f.week)
	})
	// A week far ahead, so no request of the seed's is the same week.
	monday := time.Date(2091, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, 7*int(time.Now().UnixNano()%2000))
	put(`INSERT INTO weekly_fund_request (created_at, updated_at, id, fy, week_start_date, week_end_date, responsible_user, total_amount, status, return_reason, funding_source)
VALUES (now(), now(), $1, '2091', $2, $2::date + 6, $3, $4, 'confirmed_for_advance', '', '')`, f.week, monday, f.officer, total)
	put(`INSERT INTO fund_request (created_at, updated_at, id, fy, period, period_key, scope, submitted_by_user_id, submitted_by_role, total_amount, activity_count, status)
VALUES (now(), now(), $1, '2091', 'monthly', '2091-M1', 'own', $2, 'CCEO', $3, $4, 'sent_to_accountant')`, f.month, f.officer, total, len(amounts))
	for n, amount := range amounts {
		put(`INSERT INTO activity_schedule_cost_line (created_at, updated_at, id, cost_setting_key, label, unit_cost, quantity, amount, cost_setting_version, activity_id, currency, vendor_paid)
VALUES (now(), now(), $1, 'lunch', 'Lunch', $2, 1, $2, 1, $3, 'UGX', false)`, f.lines[n], amount, f.work[n])
		put(`INSERT INTO advance_request (created_at, updated_at, id, fy, quarter, amount, status, advance_type, activity_id, budget_line_id, responsible_user_id)
VALUES (now(), now(), $1, '2091', 'Q1', $2, 'confirmed_for_advance', 'advance', $3, $4, $5)`, f.advance[n], amount, f.work[n], f.lines[n], f.officer)
		put(`INSERT INTO weekly_fund_request_line (created_at, updated_at, id, line_item_type, description, quantity, unit_cost, total_cost, currency, activity_budget_line_id, weekly_fund_request_id)
VALUES (now(), now(), $1, 'lunch', 'Lunch', 1, $2, $2, 'UGX', $3, $4)`, cuid.New(), amount, f.lines[n], f.week)
		put(`INSERT INTO fund_request_item (created_at, updated_at, id, activity_id, activity_schedule_cost_line_id, amount, period, period_key, added_after_generation, fund_request_id)
VALUES (now(), now(), $1, $2, $3, $4, 'monthly', '2091-M1', false, $5)`, cuid.New(), f.work[n], f.lines[n], amount, f.month)
	}
	return f
}

func (f funded) payWeek() string {
	return "/finance/actions/drawer?action=disburse_advance&request_id=" + f.week
}
func (f funded) payMonth() string {
	return "/disbursements/drawer?type=disburse&fy=2091&month=1&item=fr:" + f.month
}

// saves presses Save on each path at the same moment and counts what saved.
func saves(t *testing.T, token string, values map[string]string, paths ...string) (saved int, said []string) {
	t.Helper()
	drawers := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL)
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, path := range paths {
		wg.Go(func() {
			answer, err := drawers.SaveDrawer(context.Background(), authed(&screensv1.SaveDrawerRequest{Path: path, Values: values}, token))
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err != nil:
				said = append(said, err.Error())
			case answer.Msg.GetSaved():
				saved++
			default:
				said = append(said, answer.Msg.GetError())
			}
		})
	}
	wg.Wait()
	return saved, said
}

func times(path string, n int) (out []string) {
	for range n {
		out = append(out, path)
	}
	return out
}

func amountOf(t *testing.T, query string, args ...any) (n int64) {
	t.Helper()
	if err := admin.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("reading the money: %v", err)
	}
	return n
}

const advanced = `SELECT COALESCE(sum(disbursed_amount), 0)::bigint FROM advance_request WHERE id = ANY($1) AND status = 'disbursed'`

// A cost line is on its week and on its month plan. Whichever is paid first,
// and however many times both are pressed, it is paid once.
func TestALineIsPaidOnceFromItsWeekOrItsMonth(t *testing.T) {
	f := fund(t, 12000, 7000, 5001)
	borrowAccount(t, "accountant@edify.org")
	token := sessionOf(t, "accountant@edify.org", seededPassword).GetAccessToken()
	paths := append(times(f.payWeek(), 6), times(f.payMonth(), 6)...)
	saved, said := saves(t, token, map[string]string{"amount": "24001", "method": "cash", "reference": "R1"}, paths...)
	if saved != 1 {
		t.Fatalf("%d payments were made: %v", saved, said)
	}
	out := amountOf(t, `SELECT COALESCE((SELECT disbursed_amount FROM weekly_fund_request WHERE id = $1), 0)
  + COALESCE((SELECT disbursed_amount FROM fund_request WHERE id = $2), 0)`, f.week, f.month)
	if got := amountOf(t, advanced, f.advance); got != 24001 || out != 24001 {
		t.Fatalf("the advances hold %d and the requests %d, of 24001", got, out)
	}
}

// Part of a month plan is paid: each officer's advance is its share, and the
// advances and the disbursement records both add to what was paid.
func TestAPartPaidMonthAddsToWhatWasPaid(t *testing.T) {
	f := fund(t, 10000, 10000, 10000)
	borrowAccount(t, "accountant@edify.org")
	token := sessionOf(t, "accountant@edify.org", seededPassword).GetAccessToken()
	if saved, said := saves(t, token, map[string]string{"amount": "20000", "method": "cash", "reference": "R2"}, f.payMonth()); saved != 1 {
		t.Fatalf("the month was not paid: %v", said)
	}
	records := amountOf(t, `SELECT COALESCE(sum(amount_disbursed), 0)::bigint FROM disbursement WHERE fund_request_id = $1`, f.month)
	if got := amountOf(t, advanced, f.advance); got != 20000 || records != 20000 {
		t.Fatalf("20000 was paid; the advances hold %d and the records %d", got, records)
	}
}

// The accounts of a paid visit: a refusal keeps the receipt for the corrected
// form, someone else's are refused in words, and a week whose last
// reimbursement is received is settled.
func TestAccountsAreCorrectedReimbursedAndClosed(t *testing.T) {
	f := fund(t, 12000)
	ctx := context.Background()
	for _, who := range []string{"cceo@edify.org", "cceo1@edify.org"} {
		borrowAccount(t, who)
	}
	mine := sessionOf(t, "cceo@edify.org", seededPassword).GetAccessToken()
	if _, err := admin.Exec(ctx, `UPDATE advance_request SET status = 'disbursed', disbursed_amount = amount WHERE id = $1`, f.advance[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, `UPDATE weekly_fund_request SET status = 'disbursed', disbursed_amount = total_amount, receipt_confirmed_at = now() WHERE id = $1`, f.week); err != nil {
		t.Fatal(err)
	}
	path := "/my-plan/" + f.work[0] + "/accountability"
	receipt := stageFile(t, mine, "receipt.pdf", "application/pdf", []byte("%PDF-1.4\n%%EOF\n"))
	form := func(spent string) map[string]string {
		return map[string]string{"amount_spent": spent, "amount_returned": "0", "netsuite_code": "EXP-" + f.week, "receipt_file": receipt}
	}
	if saved, _ := saves(t, mine, form("9000"), path); saved != 0 {
		t.Fatal("an unexplained shortfall was accepted")
	}
	if saved, said := saves(t, mine, form("14000"), path); saved != 1 {
		t.Fatalf("the corrected accounts were refused: %v", said)
	}
	other := sessionOf(t, "cceo1@edify.org", seededPassword).GetAccessToken()
	if _, said := saves(t, other, form("12000"), path); fmt.Sprint(said) != "[Only the responsible user can submit accountability.]" {
		t.Errorf("someone else's accounts: %v", said)
	}
	if _, err := admin.Exec(ctx, `UPDATE advance_request SET status = 'reimbursement_disbursed', reimbursed_amount = 2000, reimbursed_at = now() WHERE id = $1`, f.advance[0]); err != nil {
		t.Fatal(err)
	}
	received := "/my-plan/" + f.work[0] + "/confirm-reimbursement-receipt"
	if saved, said := saves(t, mine, map[string]string{"amount": "2000"}, times(received, 5)...); saved != 1 {
		t.Fatalf("%d receipts were confirmed: %v", saved, said)
	}
	var status string
	if err := admin.QueryRow(ctx, `SELECT status FROM weekly_fund_request WHERE id = $1`, f.week).Scan(&status); err != nil || status != "accounted" {
		t.Errorf("the settled week is %q: %v", status, err)
	}
}

// Money neither spent nor given back is cleared only when the officer has
// explained it, the lead has agreed and the accountant accepts it by a tick
// (the owner's rule, 2026-12-26), and the record says all three.
func TestExplainedUnderSpendingIsClearedByTheAccountantAfterTheLeadAgrees(t *testing.T) {
	f := fund(t, 12000)
	r := asPeople(t)
	put := func(q string, args ...any) {
		t.Helper()
		if _, err := admin.Exec(context.Background(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	advance := f.advance[0]
	put(`UPDATE advance_request SET status = 'accountability_pl_pending', disbursed_amount = amount, accounted_amount = 9000, returned_amount = 0,
  accountability_netsuite_id = 'EXP-' || id, last_note = '' WHERE id = $1`, advance)
	put(`UPDATE weekly_fund_request SET status = 'disbursed', disbursed_amount = total_amount, receipt_confirmed_at = now() WHERE id = $1`, f.week)
	put(`UPDATE activity SET status = 'ia_verified', ia_verification_status = 'confirmed' WHERE id = $1`, f.work[0])
	const accept = "accept_short"
	clear := "/finance/actions/drawer?action=confirm_accountability&request_id=" + f.week
	approve := "/fund-requests/advances/" + advance + "/pl-approve"
	const lead = "pl1"

	r.refused(r.press("accountant", clear, "", map[string]string{accept: "true"}), "No submitted accountability")
	// A record that reached the accountant another way, unexplained or unagreed.
	put(`UPDATE advance_request SET status = 'accountability_pending' WHERE id = $1`, advance)
	r.refused(r.press("accountant", clear, "", map[string]string{accept: "true"}), "nobody has explained it")
	put(`UPDATE advance_request SET last_note = 'The bus fare had no receipt' WHERE id = $1`, advance)
	r.refused(r.press("accountant", clear, "", map[string]string{accept: "true"}), "Program Lead has not agreed")
	put(`UPDATE advance_request SET status = 'accountability_pl_pending' WHERE id = $1`, advance)
	r.opensDrawer(lead, approve, "3,000", "was neither spent nor returned", "The bus fare had no receipt")
	r.kept(r.press(lead, approve, "", nil), "sent to the Accountant")
	r.opensDrawer("accountant", clear, "The bus fare had no receipt", "I accept the explanation", "agreed.")
	r.refused(r.press("accountant", clear, "", nil), "Tick that you accept")
	r.kept(r.press("accountant", clear, "", map[string]string{accept: "true"}), "cleared")
	r.is(`SELECT status || ' ' || accounted_amount || ' ' || COALESCE(returned_amount, 0) FROM advance_request WHERE id = '`+advance+`'`, "accounted 9000 0")
	r.is(`SELECT status FROM weekly_fund_request WHERE id = '`+f.week+`'`, "accounted")
	r.is(`SELECT count(*)::text FROM notification WHERE recipient_id = '`+f.officer+`' AND context_id = '`+f.week+`' AND body LIKE '%explanation for the other%3,000 was accepted%'`, "1")
	r.is(`SELECT count(*)::text FROM audit_log WHERE action = 'advance_request.approve_accountability' AND subject_id = '`+advance+`'
  AND payload::text LIKE '%bus fare%' AND payload::text LIKE '%3000%' AND payload::text LIKE '%agreed_by%'`, "1")
}
