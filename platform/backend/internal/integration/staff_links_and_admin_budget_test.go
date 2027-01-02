//go:build integration

package integration

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
)

// Fund Allocation's Admin Budget Breakdown: the month's active lines, planned
// until the plan is approved and allocated after, and only for the roles the
// page is for.
func TestTheAdminBudgetBreakdownOpens(t *testing.T) {
	ctx := context.Background()
	plan := cuid.New()
	put := func(q string, args ...any) {
		t.Helper()
		if _, err := admin.Exec(ctx, q, args...); err != nil {
			t.Fatalf("staging the plan: %v", err)
		}
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(ctx, `DELETE FROM admin_budget_line WHERE monthly_budget_id = $1`, plan)
		_, _ = admin.Exec(ctx, `DELETE FROM monthly_work_plan_budget WHERE id = $1`, plan)
	})
	put(`INSERT INTO monthly_work_plan_budget (created_at, updated_at, id, fy, month_key, generated_at, status, program_total, admin_total,
  total_amount, activity_count, submission_version, country_funding_shortfall, deferred_amount, operational_activity_requirement,
  reference_configuration_missing_count, regional_standard_ceiling, strategic_reserve_requested)
VALUES (now(), now(), $1, '2031', '2030-12', now(), 'draft_generated', 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0)`, plan)
	for _, l := range [][3]any{{"Office rent", "active", 900000}, {"Old generator", "removed", 50000}} {
		put(`INSERT INTO admin_budget_line (created_at, updated_at, id, cost_category, description, quantity, unit_cost, total_cost, justification,
  created_by_user_id, status, monthly_budget_id)
SELECT now(), now(), $1, 'office_costs', $2, 1.5, 600000, $3, 'Lease signed', id, $4, $5 FROM "user" WHERE email = 'cd@edify.org'`,
			cuid.New(), l[0], l[2], l[1], plan)
	}
	drawers := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL)
	open := func(who string) *screensv1.GetDrawerResponse {
		t.Helper()
		req := connect.NewRequest(&screensv1.GetDrawerRequest{Path: "/finance/fund-allocation/admin-budget-drilldown?fy=2031&month=December"})
		req.Header().Set("Authorization", "Bearer "+sessionOf(t, who, seededPassword).GetAccessToken())
		got, err := drawers.GetDrawer(ctx, req)
		if err != nil {
			t.Fatalf("%s: %v", who, err)
		}
		return got.Msg
	}
	figures := func(d *screensv1.PageDrawer) (planned, allocated string) {
		facts := d.GetItems()[0].GetFacts().GetFacts()
		return facts[0].GetValue(), facts[1].GetValue()
	}
	d := open("cd@edify.org").GetDrawer()
	if d.GetTitle() != "Admin budget breakdown for December 2031" {
		t.Fatalf("the drawer is %q", d.GetTitle())
	}
	planned, allocated := figures(d)
	if !strings.HasSuffix(planned, " 900,000") || !strings.HasSuffix(allocated, " 0") {
		t.Errorf("a draft plan reads %q planned, %q allocated", planned, allocated)
	}
	rows := d.GetItems()[1].GetBlock().GetTable().GetRows()
	if len(rows) != 1 || rows[0].GetCells()[0].GetText() != "Office rent · Justification: Lease signed" || rows[0].GetCells()[1].GetText() != "Office Costs" {
		t.Errorf("the lines are %v", rows)
	}
	put(`UPDATE monthly_work_plan_budget SET status = 'approved_by_rvp' WHERE id = $1`, plan)
	if planned, allocated := figures(open("cd@edify.org").GetDrawer()); allocated != planned {
		t.Errorf("an approved plan reads %q planned, %q allocated", planned, allocated)
	}
	if got := open("cceo@edify.org"); got.GetDrawer() != nil || got.GetRefusal() == "" {
		t.Errorf("a CCEO was shown the country's admin budget: %v", got)
	}
}

var staffLink = regexp.MustCompile(`"href":\s*"(/staff/[0-9A-Za-z_-]+)`)

// A Programme Lead's Core Schools names colleagues; the names it links are
// the ones whose profile opens for that lead.
func TestAStaffNameIsLinkedOnlyWhereTheProfileOpens(t *testing.T) {
	ctx := context.Background()
	pages := screensv1connect.NewPageScreenServiceClient(http.DefaultClient, baseURL)
	links := 0
	for _, who := range []string{"pl1@edify.org", "cceo@edify.org", "cd@edify.org"} {
		token := sessionOf(t, who, seededPassword).GetAccessToken()
		get := func(path string) (*screensv1.GetPageResponse, error) {
			req := connect.NewRequest(&screensv1.GetPageRequest{Path: path, Desktop: true})
			req.Header().Set("Authorization", "Bearer "+token)
			got, err := pages.GetPage(ctx, req)
			if err != nil {
				return nil, err
			}
			return got.Msg, nil
		}
		page, err := get("/core-schools")
		if connect.CodeOf(err) == connect.CodeNotFound || connect.CodeOf(err) == connect.CodePermissionDenied {
			continue
		} else if err != nil {
			t.Fatalf("%s: %v", who, err)
		}
		raw, err := protojson.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		var seen []string
		for _, m := range staffLink.FindAllStringSubmatch(string(raw), -1) {
			if slices.Contains(seen, m[1]) {
				continue
			}
			seen, links = append(seen, m[1]), links+1
			if _, err := get(m[1]); err != nil {
				t.Errorf("%s is linked to %s and refused: %v", who, m[1], err)
			}
		}
	}
	t.Logf("%d staff links opened", links)
}
