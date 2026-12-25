//go:build integration

package integration

import (
	"context"
	"net/http"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
)

// The accountant's decision on a budget amendment is Go's: an approval moves
// the activity and the cost lines it already has, never an amount; a
// decision is made once; nobody else may make it.
func TestTheAccountantReviewsABudgetAmendmentInGo(t *testing.T) {
	ctx := context.Background()
	const id = "go-amendment-test"
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := admin.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	var activity string
	var before int64
	if err := admin.QueryRow(ctx, `INSERT INTO activity SELECT (jsonb_populate_record(a, jsonb_build_object('id', $1::text,
    'daily_visit_batch_id', NULL, 'status', 'completed', 'planned_date', '2027-01-13'))).* FROM activity a
  WHERE a.deleted_at IS NULL AND EXISTS (SELECT 1 FROM activity_schedule_cost_line l WHERE l.activity_id = a.id) ORDER BY a.id LIMIT 1
  RETURNING id`, id).Scan(&activity); err != nil {
		t.Fatalf("an activity: %v", err)
	}
	t.Cleanup(func() {
		for _, sql := range []string{`DELETE FROM budget_amendment WHERE activity_id = $1`, `DELETE FROM activity_schedule_change WHERE activity_id = $1`,
			`DELETE FROM activity_schedule_cost_line WHERE activity_id = $1`, `DELETE FROM activity WHERE id = $1`} {
			if _, err := admin.Exec(ctx, sql, id); err != nil {
				t.Errorf("cleaning up: %v", err)
			}
		}
	})
	exec(`INSERT INTO activity_schedule_cost_line SELECT (jsonb_populate_record(l, jsonb_build_object('id', $1::text, 'activity_id', $1::text,
  'responsible_user', '', 'planned_date', '2027-01-13'))).* FROM activity_schedule_cost_line l ORDER BY l.id LIMIT 1`, id)
	if err := admin.QueryRow(ctx, `SELECT amount FROM activity_schedule_cost_line WHERE id = $1`, id).Scan(&before); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO budget_amendment (id, created_at, updated_at, activity_id, original_date, new_date, original_amount, original_fy,
  original_quarter, new_fy, new_quarter, reason, requested_by, status)
  VALUES ($1, now(), now(), $1, '2027-01-13', '2027-04-07', 0, '2027', 'Q2', '2027', 'Q3', 'The road is closed', 'someone', 'submitted')`, id)

	drawers := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL)
	save := func(email, verb string) *screensv1.SaveDrawerResponse {
		t.Helper()
		token := sessionOf(t, email, seededPassword).GetAccessToken()
		answer, err := drawers.SaveDrawer(ctx, authed(&screensv1.SaveDrawerRequest{Path: "/accounts/budget-amendments/" + id + "/" + verb,
			Values: map[string]string{"note": "Agreed"}}, token))
		if err != nil {
			return &screensv1.SaveDrawerResponse{Error: err.Error()}
		}
		return answer.Msg
	}
	borrowAccount(t, "cceo@edify.org")
	if r := save("cceo@edify.org", "approve"); r.GetSaved() {
		t.Fatal("an officer approved an amendment")
	}
	borrowAccount(t, "accountant@edify.org")
	if r := save("accountant@edify.org", "approve"); !r.GetSaved() || r.GetMessage() != "Amendment approved and applied." {
		t.Fatalf("approving: %+v", r)
	}
	var planned, linePlanned, week time.Time
	var quarter, status, reviewed string
	var amount int64
	if err := admin.QueryRow(ctx, `SELECT a.planned_date, a.quarter, l.planned_date, l.week_start_date, l.amount, m.status, m.reviewed_by
  FROM activity a JOIN activity_schedule_cost_line l ON l.activity_id = a.id JOIN budget_amendment m ON m.activity_id = a.id WHERE a.id = $1`,
		id).Scan(&planned, &quarter, &linePlanned, &week, &amount, &status, &reviewed); err != nil {
		t.Fatal(err)
	}
	want := time.Date(2027, 4, 7, 0, 0, 0, 0, time.UTC)
	if !planned.Equal(want) || !linePlanned.Equal(want) || !week.Equal(want.AddDate(0, 0, -2)) || quarter != "Q3" || amount != before ||
		status != "applied" || reviewed == "" {
		t.Errorf("after: %v %v %v %s %d (was %d) %s %q", planned, linePlanned, week, quarter, amount, before, status, reviewed)
	}
	if r := save("accountant@edify.org", "reject"); r.GetSaved() || r.GetError() != "An amendment in status 'applied' can no longer be reviewed." {
		t.Errorf("deciding twice: %+v", r)
	}
}
