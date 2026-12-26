package budgetpage

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/tablepager"
)

// AdminBudgetPath is Consolidated Fund Allocation's Admin Budget Breakdown drawer.
const AdminBudgetPath = FundAllocationPath + "/admin-budget-drilldown"

// AdminBudget is admin_budget_drilldown_view over get_admin_budget_allocation:
// the active lines of the month's plan, what they add to, and what of it is
// allocated (all of it once the plan is approved).
func AdminBudget(ctx context.Context, db schooldirectory.Querier, p auth.Principal, query url.Values, now time.Time) (*screensv1.GetDrawerResponse, bool, error) {
	if !pageaccess.CanOpen(p.RoleKey(), false, AdminBudgetPath) {
		return nil, true, pagegate.ErrNotAvailable
	}
	name, fy := strings.TrimSpace(query.Get("month")), strings.TrimSpace(query.Get("fy"))
	if fy == "" {
		fy = schooldirectory.OperationalFY(now)
	}
	if !plainYear.MatchString(fy) {
		return nil, false, nil
	}
	month := time.April // What the existing drawer shows for a month it can't read.
	for m := time.January; m <= time.December; m++ {
		if strings.EqualFold(m.String(), name) {
			month = m
		}
	}
	year, err := strconv.Atoi(fy)
	if err != nil {
		return nil, false, nil
	}
	var plan, status string
	badge := "No Plan Found"
	switch err := db.QueryRow(ctx, `SELECT id, status::text FROM monthly_work_plan_budget WHERE fy = $1 AND month_key = $2 ORDER BY id LIMIT 1`,
		fy, monthKey(year, int(month))).Scan(&plan, &status); {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return nil, true, fmt.Errorf("budgetpage: reading the month's plan: %w", err)
	default:
		badge = workflow{status: status}.approvalStatus()
	}
	rows, err := db.Query(ctx, `
		SELECT COALESCE(description, ''), COALESCE(justification, ''), replace(COALESCE(cost_category, ''), '_', ' '),
		       COALESCE(quantity, 0)::float8, COALESCE(unit_cost, 0), COALESCE(total_cost, 0)
		FROM admin_budget_line WHERE monthly_budget_id = $1 AND status = 'active' ORDER BY id`, plan)
	if err != nil {
		return nil, true, fmt.Errorf("budgetpage: reading the month's admin budget: %w", err)
	}
	defer rows.Close()
	table := &screensv1.PageTable{Title: "Plan line items", Columns: []*screensv1.PageColumn{{Label: "Item description"}, {Label: "Category"},
		{Label: "Qty", Numeric: true}, {Label: "Unit (" + homecountry.Currency + ")", Numeric: true}, {Label: "Total (" + homecountry.Currency + ")", Numeric: true}}}
	var planned, allocated int64
	for rows.Next() {
		var description, reason, category string
		var quantity float64
		var unit, total int64
		if err := rows.Scan(&description, &reason, &category, &quantity, &unit, &total); err != nil {
			return nil, true, fmt.Errorf("budgetpage: reading the month's admin budget: %w", err)
		}
		planned += total
		if reason != "" && reason != "None" {
			description += " · Justification: " + reason
		}
		table.Rows = append(table.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: description}, {Text: titleWords(category)},
			{Text: strconv.FormatFloat(quantity, 'f', 2, 64)}, {Text: ugx(unit)}, {Text: ugx(total)}}})
	}
	if err := rows.Err(); err != nil {
		return nil, true, fmt.Errorf("budgetpage: reading the month's admin budget: %w", err)
	}
	if in(approvedPlans, status) {
		allocated = planned
	}
	if len(table.Rows) == 0 {
		table.EmptyMessage = "No administrative budget lines exist for this month."
		table.Rows = []*screensv1.PageRow{{Cells: []*screensv1.PageCell{{Text: table.EmptyMessage}}}}
	} else {
		pg := tablepager.Paginate(len(table.Rows), groupsPageSize, query, "admin_data_lines_page")
		table.Rows = table.Rows[pg.Start:pg.End]
		if pg.Pager != nil {
			table.Pager, table.Footnote = pg.Pager, pg.Pager.Summary
		}
	}
	return &screensv1.GetDrawerResponse{Drawer: &screensv1.PageDrawer{
		Title: "Admin budget breakdown for " + month.String() + " " + fy, Subtitle: badge,
		Items: []*screensv1.DrawerItem{
			{Kind: &screensv1.DrawerItem_Facts{Facts: &screensv1.PageFacts{Facts: []*screensv1.PageFact{
				{Label: "Total planned", Value: ugx(planned)}, {Label: "Total allocated", Value: ugx(allocated)}}}}},
			{Kind: &screensv1.DrawerItem_Block{Block: &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: table}}}},
		},
		CancelLabel: "Close",
	}}, true, nil
}
