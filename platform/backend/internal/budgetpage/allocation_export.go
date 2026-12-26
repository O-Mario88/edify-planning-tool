package budgetpage

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

// allocationKinds are the workbook's five activity groups, in its order.
var allocationKinds = []string{"staff_visits", "partner_visits", "ssa", "cluster_training", "partner_in_school_training"}

// allocationSQL is MonthlyFundAllocationService's roster with each group's
// activities and money for the month: an activity counts once for every
// person its cost lines name, each with the money of their own lines.
const allocationSQL = `
WITH staff AS (
  SELECT sp.id, sp.user_id, COALESCE(u.name, '') AS name
  FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id
  WHERE sp.deleted_at IS NULL
    AND (NOT $3 OR sp.primary_district_id IN (SELECT id FROM district WHERE region_id = ANY($4::text[])))
    AND ($5 = '' OR sp.primary_district_id = $5)
    AND ($6 = '' OR u.name ILIKE $6 OR u.email ILIKE $6)
    AND ($7 = '' OR sp.primary_district_id IN (SELECT id FROM district WHERE region_id = $7))
), pair AS (
  SELECT l.responsible_user, l.activity_id, SUM(l.amount) AS amount, CASE
      WHEN a.activity_type = 'ssa_activity' THEN 'ssa'
      WHEN a.activity_type IN ('cluster_training', 'training', 'in_school_training', 'school_improvement_training', 'core_training', 'cluster_meeting') THEN 'cluster_training'
      WHEN a.activity_type = 'partner_activity' THEN 'partner_in_school_training'
      WHEN a.delivery_type = 'partner' AND a.activity_type = ANY($8::text[]) THEN 'partner_visits'
      ELSE 'staff_visits' END AS kind
  FROM activity_schedule_cost_line l JOIN activity a ON a.id = l.activity_id
  WHERE l.fiscal_year = $1 AND l.month = $2 AND a.deleted_at IS NULL AND a.status NOT IN ('cancelled', 'rejected', 'deferred')
    AND l.responsible_user IN (SELECT user_id FROM staff)
  GROUP BY 1, 2, 4
)
SELECT s.name, ARRAY(SELECT count(p.activity_id) FROM unnest($9::text[]) WITH ORDINALITY k(kind, n)
    LEFT JOIN pair p ON p.kind = k.kind AND p.responsible_user = s.user_id GROUP BY k.n ORDER BY k.n)::bigint[],
  ARRAY(SELECT COALESCE(sum(p.amount), 0) FROM unnest($9::text[]) WITH ORDINALITY k(kind, n)
    LEFT JOIN pair p ON p.kind = k.kind AND p.responsible_user = s.user_id GROUP BY k.n ORDER BY k.n)::bigint[]
FROM staff s ORDER BY s.name, s.id`

// visitTypes is apps.core.activity_types.VISIT_TYPES.
var visitTypes = []string{"school_visit", "follow_up_visit", "coaching_visit", "in_school_support", "donor_visit", "story_gathering_visit",
	"school_invitation", "social_visit", "training_follow_up_visit", "in_school_coaching_visit", "core_visit", "core_assessment_visit",
	"baseline_ssa_visit", "school_visit_ssa_collection", "partner_ssa_collection"}

// approvedPlans are the monthly plan statuses whose admin lines are money
// allocated, not only planned.
var approvedPlans = []string{"approved_by_rvp", "sent_to_accountant", "disbursed", "closed"}

// AllocationExport answers the Consolidated Fund Allocation's Export
// (fund_allocation_view with export=xlsx).
func AllocationExport(db schooldirectory.Querier, now func() time.Time) func(context.Context, auth.Principal, url.Values) (string, []workbook.Sheet, bool, error) {
	return func(ctx context.Context, p auth.Principal, query url.Values) (string, []workbook.Sheet, bool, error) {
		if !pageaccess.CanOpen(p.ActiveRole, false, FundAllocationPath+"?export=xlsx") {
			return "", nil, true, pagegate.ErrForbidden
		}
		get := func(name string) string { return strings.TrimSpace(query.Get(name)) }
		name, fy := get("month"), get("fy")
		if name == "" {
			name = "April"
		}
		if fy == "" {
			fy = schooldirectory.OperationalFY(now())
		}
		if !plainYear.MatchString(fy) {
			return "", nil, false, nil
		}
		month := 4
		for m := time.January; m <= time.December; m++ {
			if strings.EqualFold(m.String(), name) {
				month = int(m)
			}
		}
		lines, planned, allocated, err := allocationAdmin(ctx, db, fy, month)
		if err != nil {
			return "", nil, true, err
		}
		stem := "consolidated_fund_allocation_" + name + "_" + fy
		if get("export_mode") == "admin_only" {
			return stem, []workbook.Sheet{{Title: "Fund allocation", Rows: lines, Headers: []string{"Line Item Description", "Cost Category", "Quantity",
				"Unit Cost (" + homecountry.Currency + ")", "Total Cost (" + homecountry.Currency + ")", "Status"}}}, true, nil
		}
		rows, err := allocationRows(ctx, db, p, now(), fy, month, get)
		if err != nil {
			return "", nil, true, err
		}
		if get("export_mode") != "field_only" {
			admin := []workbook.Cell{workbook.Text("CD Admin Budget")}
			for range 3 * len(allocationKinds) {
				admin = append(admin, workbook.Int(0))
			}
			rows = append(rows, append(admin, workbook.Int(planned), workbook.Int(allocated), workbook.Int(allocated), workbook.Int(allocated)))
		}
		headers := []string{"Staff"}
		for _, group := range []string{"Staff Visits", "Partner Visits", "SSA", "Cluster Training", "Partner In-School Training"} {
			headers = append(headers, group+" Count", group+" Cost", group+" Total")
		}
		headers = append(headers, "Admin Budget Planned", "Admin Budget Allocated", "Admin Budget Total", "Total Monthly Allocation")
		return stem, []workbook.Sheet{{Title: "Fund allocation", Headers: headers, Rows: rows}}, true, nil
	}
}

func allocationRows(ctx context.Context, db schooldirectory.Querier, p auth.Principal, at time.Time, fy string, month int, get func(string) string) ([][]workbook.Cell, error) {
	scope, err := schooldirectory.ResolveScope(ctx, db, p, at)
	if err != nil {
		return nil, fmt.Errorf("budgetpage: resolving the reader's scope: %w", err)
	}
	// A role that reads summaries only sees its own regions' people, and
	// nobody when it holds no region.
	regions := scope.RegionIDs
	if regions == nil {
		regions = []string{}
	}
	search := get("q")
	if search != "" {
		search = "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(search) + "%"
	}
	found, err := db.Query(ctx, allocationSQL, fy, month, scope.SummaryOnly, regions, get("district"), search, get("region"), visitTypes, allocationKinds)
	if err != nil {
		return nil, fmt.Errorf("budgetpage: reading the month's allocation: %w", err)
	}
	defer found.Close()
	rows := [][]workbook.Cell{}
	for found.Next() {
		var name string
		var counts, sums []int64
		if err := found.Scan(&name, &counts, &sums); err != nil {
			return nil, fmt.Errorf("budgetpage: reading the month's allocation: %w", err)
		}
		row, total := []workbook.Cell{workbook.Text(name)}, int64(0)
		for i := range allocationKinds {
			unit := int64(0)
			if counts[i] > 0 {
				unit = sums[i] / counts[i]
			}
			row, total = append(row, workbook.Int(counts[i]), workbook.Int(unit), workbook.Int(sums[i])), total+sums[i]
		}
		rows = append(rows, append(row, workbook.Int(0), workbook.Int(0), workbook.Int(0), workbook.Int(total)))
	}
	return rows, found.Err()
}

// allocationAdmin is AdminBudgetAllocationService.get_admin_budget_allocation:
// the month's active admin lines, their sum, and what of it is allocated
// (all of it once the month's plan is approved).
func allocationAdmin(ctx context.Context, db schooldirectory.Querier, fy string, month int) (lines [][]workbook.Cell, planned, allocated int64, err error) {
	year, _ := strconv.Atoi(fy)
	if month >= 10 {
		year--
	}
	found, err := db.Query(ctx, `
		SELECT COALESCE(l.description, ''), replace(COALESCE(l.cost_category, ''), '_', ' '), COALESCE(l.quantity, 0)::float8,
		       COALESCE(l.unit_cost, 0), COALESCE(l.total_cost, 0), b.status::text = ANY($3::text[])
		FROM admin_budget_line l JOIN (SELECT id, status FROM monthly_work_plan_budget WHERE fy = $1 AND month_key = $2 ORDER BY id LIMIT 1) b
		  ON b.id = l.monthly_budget_id
		WHERE l.status = 'active' ORDER BY l.id`, fy, fmt.Sprintf("%d-%02d", year, month), approvedPlans)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("budgetpage: reading the month's admin budget: %w", err)
	}
	defer found.Close()
	for found.Next() {
		var description, category string
		var quantity float64
		var unit, total int64
		var approved bool
		if err := found.Scan(&description, &category, &quantity, &unit, &total, &approved); err != nil {
			return nil, 0, 0, fmt.Errorf("budgetpage: reading the month's admin budget: %w", err)
		}
		status := "Pending"
		planned += total
		if approved {
			status, allocated = "Approved", allocated+total
		}
		lines = append(lines, []workbook.Cell{workbook.Text(description), workbook.Text(PyTitle(category)), workbook.Number(quantity),
			workbook.Int(unit), workbook.Int(total), workbook.Text(status)})
	}
	return lines, planned, allocated, found.Err()
}
