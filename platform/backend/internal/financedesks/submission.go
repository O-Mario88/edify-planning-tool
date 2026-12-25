package financedesks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/budgetpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/closedschools"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
)

// One submitted month (/country-budget/history/{id}:
// country_budget_submission_detail_view over
// country_budget_service.get_submission_detail). It is read from the
// month's latest snapshot, never from live cost lines, so it cannot drift
// from what was submitted.

var submissionPath = regexp.MustCompile(`^` + historyPath + `/([a-z0-9][a-z0-9_-]*)$`)

// frozenStaff, frozenLine and frozenAdmin are the snapshot's rows, their
// amounts already written out when the month was submitted.
type frozenStaff struct {
	Name           string `json:"name"`
	ActivityCount  int    `json:"activity_count"`
	ReferenceTotal string `json:"reference_total_fmt"`
	Total          string `json:"total_fmt"`
}

type frozenLine struct {
	Label       string  `json:"label"`
	Category    string  `json:"category"`
	Staff       string  `json:"staff"`
	SchoolID    *string `json:"school_id"`
	School      *string `json:"school"`
	PlannedDate *string `json:"planned_date"`
	Reference   string  `json:"reference_amount_fmt"`
	Operational string  `json:"operational_amount_fmt"`
	Difference  string  `json:"difference_fmt"`
}

type frozenAdmin struct {
	Description string      `json:"description"`
	Category    string      `json:"category"`
	Quantity    json.Number `json:"quantity"`
	UnitCost    json.Number `json:"unit_cost"`
	Total       string      `json:"total_cost_fmt"`
}

// planCategories is country_budget_service.CATEGORY_META: the snapshot keeps
// each line's category by its key.
var planCategories = map[string]string{
	"staff_visits":               "Staff Visits",
	"partner_visits":             "Partner Visits",
	"ssa":                        "SSA",
	"cluster_training":           "Cluster Training",
	"partner_in_school_training": "Partner In-School Training",
	"special_project":            "Special Projects",
}

// envelope is the submitted month's funding layers.
type envelope struct {
	ceiling, operational, reserve, deferred, shortfall, admin, total int64
}

// monthLabel names a month key's month ("2026-05" is May).
func monthLabel(key string) string {
	n, err := strconv.Atoi(key[strings.LastIndex(key, "-")+1:])
	if err != nil {
		return key
	}
	if n < 1 || n > 12 {
		return strconv.Itoa(n)
	}
	return calendarMonths[n]
}

func budgetStatus(status string) string {
	if l, ok := overviewRules.BudgetStatusLabels[status]; ok {
		return l
	}
	return status
}

func (s *Service) submittedBudget(ctx context.Context, role, id string, query url.Values) (*screensv1.GetPageResponse, error) {
	var key, fy, status, submitter string
	var at *time.Time
	var version int
	var program, admin, total int64
	var env envelope
	var staffJSON, linesJSON, adminJSON []byte
	err := s.db.QueryRow(ctx, `
SELECT b.month_key, b.fy, b.status, COALESCE(b.submitted_by_user_id, ''), b.submitted_at, b.submission_version, b.program_total, b.admin_total, b.total_amount,
  COALESCE(n.regional_standard_ceiling, b.regional_standard_ceiling), COALESCE(n.operational_activity_requirement, b.operational_activity_requirement),
  COALESCE(n.strategic_reserve_requested, b.strategic_reserve_requested), COALESCE(n.deferred_amount, b.deferred_amount),
  COALESCE(n.country_funding_shortfall, b.country_funding_shortfall), COALESCE(n.admin_total, b.admin_total), COALESCE(n.total_amount, b.total_amount),
  COALESCE(n.staff_rows, '[]'), COALESCE(n.line_items, '[]'), COALESCE(n.admin_lines, '[]')
FROM monthly_work_plan_budget b LEFT JOIN LATERAL (
  SELECT x.regional_standard_ceiling, x.operational_activity_requirement, x.strategic_reserve_requested, x.deferred_amount,
    x.country_funding_shortfall, x.admin_total, x.total_amount, x.staff_rows, x.line_items, x.admin_lines
  FROM monthly_budget_submission_snapshot x WHERE x.monthly_budget_id = b.id ORDER BY x.version DESC LIMIT 1) n ON true
WHERE b.id = $1`, id).Scan(&key, &fy, &status, &submitter, &at, &version, &program, &admin, &total,
		&env.ceiling, &env.operational, &env.reserve, &env.deferred, &env.shortfall, &env.admin, &env.total, &staffJSON, &linesJSON, &adminJSON)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, pagegate.ErrNotAvailable
	}
	if err != nil {
		return nil, fmt.Errorf("financedesks: reading the submitted budget: %w", err)
	}
	var staff []frozenStaff
	var lines []frozenLine
	var plan []frozenAdmin
	if err := errors.Join(json.Unmarshal(staffJSON, &staff), json.Unmarshal(linesJSON, &lines), json.Unmarshal(adminJSON, &plan)); err != nil {
		return nil, fmt.Errorf("financedesks: reading the budget's snapshot: %w", err)
	}
	names, err := s.submitterNames(ctx, []string{submitter})
	if err != nil {
		return nil, err
	}
	when := "—"
	if at != nil {
		when = djangoDateTime(local(*at))
	}

	h := header("Submitted budget · immutable", monthLabel(key)+" FY "+fy, fmt.Sprintf("Version %d · %s", version, budgetStatus(status)))
	h.BackLabel, h.BackHref = "Submitted Budgets", historyPath+"?"+url.Values{"fy": {fy}}.Encode()
	blocks := []*screensv1.PageBlock{
		{Kind: &screensv1.PageBlock_Facts{Facts: &screensv1.PageFacts{Facts: []*screensv1.PageFact{
			fact("Submitted amount", budgetpage.UGXCompact(total)), fact("Program total", budgetpage.UGXCompact(program)),
			fact("Admin total", budgetpage.UGXCompact(admin)), fact("Submitted", when), fact("Submitted by", or(or(names[submitter], submitter), "—"))}}}},
		env.table(version),
	}
	reserve := env.reserve != 0
	if len(staff) > 0 {
		blocks = append(blocks, staffTable(staff, reserve, query)...)
	}
	if len(lines) > 0 {
		codes, err := s.schoolCodes(ctx, lines)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, lineTable(rules.Roles[role], lines, codes, reserve, query)...)
	}
	if len(plan) > 0 {
		blocks = append(blocks, adminTable(plan, query)...)
	}
	return page(h, blocks...), nil
}

func (e envelope) table(version int) *screensv1.PageBlock {
	var rows []*screensv1.PageRow
	layer := func(name string, amount int64, shown bool) {
		if shown {
			rows = append(rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{cell(name), cell(budgetpage.UGX(amount))}})
		}
	}
	reserve := e.reserve != 0
	layer("Regional Standard Funding Ceiling", e.ceiling, reserve)
	layer("Operational Activity Allocation", e.operational, true)
	layer("Automatic Strategic Reserve", e.reserve, reserve)
	layer("Unrequested / Deferred Amount", e.deferred, reserve)
	layer("Administrative Fixed Commitments", e.admin, e.admin != 0)
	layer("Country Funding Shortfall", e.shortfall, e.shortfall != 0)
	rows = append(rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: "Total Country Request", Strong: true}, {Text: budgetpage.UGX(e.total), Strong: true}}})
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: &screensv1.PageTable{Title: "Approved country envelope breakdown",
		Columns: columns([]string{"Funding layer", "Amount"}, "Amount"), Rows: rows,
		Footnote: fmt.Sprintf("Frozen with submission version %d. New submissions use planned country operational costs. Historical reserve allocations, if any, remain unchanged.", version)}}}
}

const (
	standardColumn    = "Regional Standard Funding"
	operationalColumn = "Country Operational"
	differenceColumn  = "Reserve Difference"
)

func frozenTable(title, footnote string, blocks []*screensv1.PageBlock) []*screensv1.PageBlock {
	t := blocks[0].GetTable()
	t.Title, t.Footnote = title, footnote
	return blocks
}

func staffTable(staff []frozenStaff, reserve bool, query url.Values) []*screensv1.PageBlock {
	heads := []string{"Staff", "Activities"}
	if reserve {
		heads = append(heads, standardColumn)
	}
	heads = append(heads, operationalColumn)
	var rows []*screensv1.PageRow
	for _, r := range staff {
		cells := []*screensv1.PageCell{{Text: r.Name, Strong: true}, cell(strconv.Itoa(r.ActivityCount))}
		if reserve {
			cells = append(cells, cell(or(r.ReferenceTotal, "—")))
		}
		rows = append(rows, &screensv1.PageRow{Cells: append(cells, cell(r.Total))})
	}
	return frozenTable("Planned activity breakdown (snapshot)",
		"Country Operational is the planned amount submitted for implementation. Any older regional reserve is historical and separate from staff spending authority.",
		table(columns(heads, "Activities", standardColumn, operationalColumn), rows, "", "staff_rows_page", query))
}

func lineTable(d role, lines []frozenLine, codes map[string]string, reserve bool, query url.Values) []*screensv1.PageBlock {
	heads := []string{"Item", "Category", "Staff", "School ID", "School", "Planned date"}
	if reserve {
		heads = append(heads, standardColumn)
	}
	heads = append(heads, operationalColumn)
	if reserve {
		heads = append(heads, differenceColumn)
	}
	text := func(v *string) string {
		if v == nil {
			return ""
		}
		return *v
	}
	var rows []*screensv1.PageRow
	for _, l := range lines {
		id, code, day := text(l.SchoolID), "—", "—"
		if id != "" {
			code = closedschools.SchoolCode(codes[id])
		}
		if t, err := time.Parse(time.DateOnly, text(l.PlannedDate)); err == nil {
			day = t.Format("2 Jan 2006")
		}
		place := cell("—")
		if name := text(l.School); name != "" {
			place = school(d, id, name)
		}
		cells := []*screensv1.PageCell{{Text: l.Label, Strong: true}, cell(or(planCategories[l.Category], l.Category)), cell(l.Staff), cell(code), place, cell(day)}
		if reserve {
			cells = append(cells, cell(or(l.Reference, "—")))
		}
		cells = append(cells, cell(l.Operational))
		if reserve {
			cells = append(cells, cell(or(l.Difference, "—")))
		}
		rows = append(rows, &screensv1.PageRow{Cells: cells})
	}
	return frozenTable("Line items (snapshot)", "The same governed plan inputs costed through both rate cards.",
		table(columns(heads, standardColumn, operationalColumn, differenceColumn), rows, "", "line_items_page", query))
}

func adminTable(plan []frozenAdmin, query url.Values) []*screensv1.PageBlock {
	var rows []*screensv1.PageRow
	for _, l := range plan {
		unit := "—"
		if n, err := l.UnitCost.Float64(); err == nil {
			unit = budgetpage.UGX(int64(n))
		}
		rows = append(rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: l.Description, Strong: true}, cell(l.Category), cell(l.Quantity.String()), cell(unit), cell(l.Total)}})
	}
	return frozenTable("Admin plan (snapshot)", "",
		table(columns([]string{"Item", "Category", "Qty", "Unit cost", "Total"}, "Qty", "Unit cost", "Total"), rows, "", "admin_lines_page", query))
}

// schoolCodes are the School IDs of the lines' schools: the snapshot keeps
// only each school's record.
func (s *Service) schoolCodes(ctx context.Context, lines []frozenLine) (map[string]string, error) {
	var ids []string
	for _, l := range lines {
		if l.SchoolID != nil && *l.SchoolID != "" {
			ids = append(ids, *l.SchoolID)
		}
	}
	rows, err := s.db.Query(ctx, `SELECT id, COALESCE(school_id, '') FROM school WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, fmt.Errorf("financedesks: reading the schools' IDs: %w", err)
	}
	out := map[string]string{}
	var id, code string
	_, err = pgx.ForEachRow(rows, []any{&id, &code}, func() error { out[id] = code; return nil })
	if err != nil {
		return nil, fmt.Errorf("financedesks: reading the schools' IDs: %w", err)
	}
	return out, nil
}
