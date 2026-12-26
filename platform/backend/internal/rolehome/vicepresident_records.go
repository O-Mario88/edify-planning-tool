package rolehome

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
)

// The Regional Vice President's own records: budgets to approve, the
// decisions taken and the strategy notes (apps.monthly_work_plan).

var annualStates = map[string][2]string{"draft": {"Draft", "neutral"}, "submitted_to_rvp": {"Submitted to RVP", "warning"},
	"approved_by_rvp": {"RVP Approved", "success"}, "returned_by_rvp": {"Returned by RVP", "danger"}}

func column(label string) *screensv1.PageColumn { return &screensv1.PageColumn{Label: label} }

func figures(label string) *screensv1.PageColumn {
	return &screensv1.PageColumn{Label: label, Numeric: true}
}

// board is a titled table, or its empty words.
func board(title, none string, columns []*screensv1.PageColumn, rows []*screensv1.PageRow) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: &screensv1.PageTable{Title: title, Columns: columns, Rows: rows, EmptyMessage: none}}}
}

func plainRow(texts ...string) *screensv1.PageRow {
	row := &screensv1.PageRow{}
	for _, t := range texts {
		row.Cells = append(row.Cells, &screensv1.PageCell{Text: t})
	}
	return row
}

func stateBadge(state map[string][2]string, key string) *screensv1.PageCell {
	s, known := state[key]
	if !known {
		s = [2]string{key, "neutral"}
	}
	return &screensv1.PageCell{Text: s[0], Tone: s[1], Badge: true}
}

func money(n int64) string { return homecountry.Currency + " " + commas(n) }

// inRegion are the budgets of the one country the deployment runs, a budget
// without a country included (_rvp_country_scope).
var inRegion = `(b.country_id = '` + homecountry.SQLName + `' OR COALESCE(b.country_id, '') = '')`

// ownCountry are the budgets that name that country.
var ownCountry = `b.country_id = '` + homecountry.SQLName + `'`

func (v VicePresident) budgetsWaiting(ctx context.Context, fy string) (*screensv1.PageBlock, error) {
	rows, err := v.DB.Query(ctx, `SELECT b.id, b.month_key, b.activity_count, b.program_total, b.admin_total, b.total_amount FROM monthly_work_plan_budget b
 WHERE b.fy = $1 AND b.status = 'submitted_to_rvp' AND `+inRegion+` ORDER BY b.month_key, b.id`, fy)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*screensv1.PageRow
	for rows.Next() {
		var id, month string
		var activities int
		var program, admin, total int64
		if err := rows.Scan(&id, &month, &activities, &program, &admin, &total); err != nil {
			return nil, err
		}
		row := plainRow(month, count(activities), compact(program), compact(admin), money(total))
		if at, err := time.Parse("2006-01", month); err == nil {
			row.Cells[0].Text = at.Format("January 2006")
			ask := url.Values{"fy": {fy}, "month": {fmt.Sprint(int(at.Month()))}, "budget_id": {id}}.Encode()
			desk.Act(row, desk.Button("Approve", "/country-budget/approve?"+ask, true), desk.Button("Return", "/country-budget/return?"+ask, false))
		}
		out = append(out, row)
	}
	return board("Pending RVP Approvals: General Budgets", "Nothing awaiting your approval.",
		[]*screensv1.PageColumn{column("Month"), figures("Planned activities"), figures("Programme"), figures("Administration"), figures("Total")}, out), rows.Err()
}

func (v VicePresident) annualBudgets(ctx context.Context, fy string) (*screensv1.PageBlock, error) {
	rows, err := v.DB.Query(ctx, `SELECT b.id, b.fy, b.status, b.program_total, b.admin_total, b.special_project_total, b.total_amount FROM country_annual_budget b WHERE b.fy = $1 AND `+ownCountry+` ORDER BY b.id`, fy)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*screensv1.PageRow
	for rows.Next() {
		var id, year, status string
		var program, admin, projects, total int64
		if err := rows.Scan(&id, &year, &status, &program, &admin, &projects, &total); err != nil {
			return nil, err
		}
		row := plainRow("FY "+year, compact(program), compact(admin), compact(projects), money(total))
		row.Cells = append(row.Cells, stateBadge(annualStates, status))
		if status == "submitted_to_rvp" {
			at := "/rvp/annual/" + url.PathEscape(id)
			desk.Act(row, desk.Button("Approve", at+"/approve", true), desk.Button("Return", at+"/return", false))
		}
		out = append(out, row)
	}
	return board("Annual Country Budgets", "No annual budget has been prepared for this year.",
		[]*screensv1.PageColumn{column("Year"), figures("Programme"), figures("Administration"), figures("Special projects"), figures("Total"), column("Status")}, out), rows.Err()
}

var noteStates = map[string][2]string{"open": {"Open", "warning"}, "in_progress": {"In Progress", "info"}, "done": {"Done", "success"}}

// strategyNotes are the four newest notes that still stand, and how many of
// them are open.
func (v VicePresident) strategyNotes(ctx context.Context) (*screensv1.PageBlock, int, error) {
	rows, err := v.DB.Query(ctx, `SELECT priority_label, scope, instruction, deadline, status FROM rvp_strategy_note
 WHERE status <> 'cancelled' ORDER BY created_at DESC, id LIMIT 4`)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	list := &screensv1.PageList{Title: "Strategy Notes", Empty: "No strategy notes yet. Guidance recorded here creates an accountable Country Director To-Do."}
	open := 0
	for rows.Next() {
		var priority, scope, text, status string
		var due *time.Time
		if err := rows.Scan(&priority, &scope, &text, &due, &status); err != nil {
			return nil, 0, err
		}
		if status == "open" {
			open++
		}
		if due != nil {
			scope += " · due " + due.Format("02 Jan 2006")
		}
		if r := []rune(text); len(r) > 140 {
			text = string(r[:139]) + "…"
		}
		state := noteStates[status]
		list.Items = append(list.Items, &screensv1.PageListItem{Title: priority, Lines: []string{text, scope},
			Badges: []*screensv1.PageBadge{{Text: state[0], Tone: state[1]}}})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: list}}, open, rows.Err()
}

// decisionHistory are the last five approvals, returns and project decisions.
func (v VicePresident) decisionHistory(ctx context.Context) (*screensv1.PageBlock, error) {
	rows, err := v.DB.Query(ctx, `SELECT created_at, subject_label, action, COALESCE(reason, ''), amount FROM rvp_approval_decision ORDER BY created_at DESC, id LIMIT 5`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	table := pagedraw.Table("Recent approval actions", "No RVP decisions recorded yet.", "When", "Subject", "Decision", "Reason", "Amount")
	for rows.Next() {
		var at time.Time
		var subject, action, reason string
		var amount int64
		if err := rows.Scan(&at, &subject, &action, &reason, &amount); err != nil {
			return nil, err
		}
		worth := "—"
		if amount != 0 {
			worth = compact(amount)
		}
		table.Rows = append(table.Rows, pagedraw.Row(at.In(zone).Format("02 Jan 2006 15:04"), subject,
			desk.Upper1(strings.ReplaceAll(action, "_", " ")), reason, worth))
	}
	return pagedraw.Block(table), rows.Err()
}

// compact is _ugx_compact: an amount shortened to thousands, millions or
// billions.
func compact(n int64) string {
	word := ""
	switch v := float64(n); {
	case n >= 1_000_000_000:
		word = strconv.FormatFloat(v/1e9, 'f', 2, 64) + "B"
	case n >= 1_000_000:
		word = strconv.FormatFloat(v/1e6, 'f', 1, 64) + "M"
	case n >= 1_000:
		word = strconv.FormatFloat(v/1e3, 'f', 0, 64) + "K"
	default:
		word = commas(n)
	}
	return homecountry.Currency + " " + word
}
