package detailpages

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/navigation"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// workspace is a regional officer's own page (internal/regional).
const workspace = "/regional/workspace"

// Where /dashboard takes a role whose day starts on another page
// (dashboard_views.dashboard_view).
var homes = map[string]string{
	"Accountant": "/disbursements", "ImpactAssessment": "/ia/dashboard/", "CountryDirector": "/country-planning-oversight/",
	"PartnerAdmin": "/partner/assigned-schools", "PartnerFieldOfficer": "/partner/assigned-schools", "AssociateCountryDirector": workspace,
	"RegionalEducationTechnologyLead": workspace, "OnlineTrainingCoordinator": workspace,
	"BusinessTransformationOfficer": "/business-transformation/overview", "MfiPartnerAdmin": "/mfi-portal/dashboard", "MfiLoanOfficer": "/mfi-portal/dashboard",
}

var kampala = homecountry.Zone()

const regionalVP = "RegionalVicePresident"

// WithRegion adds the region to its leaders' dashboard: overview is the top
// of the Regional Vice President's, for one who leads a region.
func (s *Service) WithRegion(overview func(context.Context, auth.Principal, url.Values) ([]*screensv1.PageBlock, bool, error)) *Service {
	s.region = overview
	return s
}

// WithMenu tells which regional pages a reader's appointment opens.
func (s *Service) WithMenu(menu func(context.Context, auth.Principal) ([]navigation.Extra, error)) *Service {
	s.menu = menu
	return s
}

// unappointed is the dashboard of a regional officer nobody has appointed to
// a region yet: their role alone gives them none.
func unappointed() *screensv1.GetPageResponse {
	return &screensv1.GetPageResponse{WebPath: "/dashboard",
		Header: &screensv1.PageHeader{Eyebrow: "Dashboard", Title: "My Workspace"},
		Blocks: []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: "You have not been appointed to a region yet",
			Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Text{
				Text: "Your workspace opens once an administrator appoints you to your region or countries. Ask your administrator to add your appointment."}}}}}}}}
}

// RoleHome draws one role's own dashboard (internal/rolehome).
type RoleHome = func(context.Context, auth.Principal, url.Values) (*screensv1.GetPageResponse, error)

// WithRoleHomes adds the dashboards of the roles that have their own.
func (s *Service) WithRoleHomes(homes map[string]RoleHome) *Service {
	s.roleHomes = homes
	return s
}

func (s *Service) home(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	if to := homes[p.ActiveRole]; to != "" {
		if to == workspace && s.menu != nil {
			opened, err := s.menu(ctx, p)
			if err != nil {
				return nil, true, err
			}
			if len(opened) == 0 {
				return unappointed(), true, nil
			}
		}
		return &screensv1.GetPageResponse{Redirect: to}, true, nil
	}
	if draw := s.roleHomes[p.ActiveRole]; draw != nil {
		page, err := draw(ctx, p, query)
		return page, true, err
	}
	switch p.ActiveRole {
	case regionalVP:
		page, served, err := s.regionalHome(ctx, query)
		if err != nil || s.region == nil {
			return page, served, err
		}
		top, leads, err := s.region(ctx, p, query)
		if err != nil {
			return nil, true, err
		}
		if leads {
			page.Blocks = append(top, page.Blocks...)
		}
		return page, true, nil
	case "Admin":
		return s.executiveDashboard(ctx, p, query)
	}
	return nil, true, pagegate.ErrNotAvailable
}

var projectStages = map[string][2]string{"proposed": {"Proposed", "neutral"}, "active": {"Active", "success"}, "under_review": {"Under Review", "warning"},
	"paused": {"Paused", "warning"}, "scaling": {"Scaling", "success"}, "closed": {"Closed", "neutral"}}

var annualStates = map[string][2]string{"draft": {"Draft", "neutral"}, "submitted_to_rvp": {"Submitted to RVP", "warning"},
	"approved_by_rvp": {"RVP Approved", "success"}, "returned_by_rvp": {"Returned by RVP", "danger"}}

// regionalHome is the Regional Vice President's dashboard: what waits on
// their decision and what they decided. The regional performance charts, the
// Country Directors' and partners' tables stay with the existing page.
func (s *Service) regionalHome(ctx context.Context, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	fy := strings.TrimSpace(query.Get("fy"))
	if fy == "" {
		fy = schooldirectory.OperationalFY(s.now())
	}
	waiting, months, err := s.budgetsWaiting(ctx, fy)
	if err != nil {
		return nil, true, err
	}
	annual, years, err := s.annualBudgets(ctx, fy)
	if err != nil {
		return nil, true, err
	}
	projects, err := s.projectDecisions(ctx, fy)
	if err != nil {
		return nil, true, err
	}
	notes, open, err := s.strategyNotes(ctx)
	if err != nil {
		return nil, true, err
	}
	history, err := s.decisionHistory(ctx)
	if err != nil {
		return nil, true, err
	}
	strip := &screensv1.PageBlock{Kind: &screensv1.PageBlock_Strip{Strip: &screensv1.PageStrip{Title: "Waiting on you (FY " + fy + ")",
		Metrics: []*screensv1.PageMetric{
			{Label: "General Budgets", Value: fmt.Sprint(months), Note: "submitted for approval", Href: "/country-budget/"},
			{Label: "Annual budgets", Value: fmt.Sprint(years), Note: "submitted for approval"},
			{Label: "Strategy notes", Value: fmt.Sprint(open), Note: "still open"},
		}}}}
	actions := []*screensv1.PageAction{desk.Button("New strategy note", "/rvp/strategy-note", true),
		{Key: "budget", Label: "General Budget", Enabled: true, Href: "/country-budget/"},
		{Key: "country", Label: "Country Profile", Enabled: true, Href: "/country-profile?fy=" + url.QueryEscape(fy)}}
	return &screensv1.GetPageResponse{
		Header: &screensv1.PageHeader{Eyebrow: "Regional Vice President", Title: "Executive Dashboard",
			Description: "Budgets to approve, Special Projects to decide and the guidance you have given.", Actions: actions},
		Blocks:  []*screensv1.PageBlock{strip, waiting, annual, projects, notes, history},
		WebPath: "/dashboard",
	}, true, nil
}

func column(label string) *screensv1.PageColumn { return &screensv1.PageColumn{Label: label} }

func figures(label string) *screensv1.PageColumn {
	return &screensv1.PageColumn{Label: label, Numeric: true}
}

// board is a titled table, or its empty words.
func board(title, none string, columns []*screensv1.PageColumn, rows []*screensv1.PageRow) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: &screensv1.PageTable{Title: title, Columns: columns, Rows: rows, EmptyMessage: none}}}
}

func cells(texts ...string) *screensv1.PageRow {
	row := &screensv1.PageRow{}
	for _, t := range texts {
		row.Cells = append(row.Cells, &screensv1.PageCell{Text: t})
	}
	return row
}

func badge(state map[string][2]string, key string) *screensv1.PageCell {
	s, known := state[key]
	if !known {
		s = [2]string{key, "neutral"}
	}
	return &screensv1.PageCell{Text: s[0], Tone: s[1], Badge: true}
}

func money(n int64) string { return homecountry.Currency + " " + commaInt(n) }

// inRegion are the budgets of the one country the deployment runs, a budget
// without a country included (_rvp_country_scope).
var inRegion = `(b.country_id = '` + homecountry.SQLName + `' OR COALESCE(b.country_id, '') = '')`

func (s *Service) budgetsWaiting(ctx context.Context, fy string) (*screensv1.PageBlock, int, error) {
	rows, err := s.db.Query(ctx, `SELECT b.id, b.month_key, b.activity_count, b.total_amount FROM monthly_work_plan_budget b
 WHERE b.fy = $1 AND b.status = 'submitted_to_rvp' AND `+inRegion+` ORDER BY b.month_key, b.id`, fy)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*screensv1.PageRow
	for rows.Next() {
		var id, month string
		var count int
		var total int64
		if err := rows.Scan(&id, &month, &count, &total); err != nil {
			return nil, 0, err
		}
		row := cells(month, fmt.Sprint(count), money(total))
		if at, err := time.Parse("2006-01", month); err == nil {
			row.Cells[0].Text = at.Format("January 2006")
			ask := url.Values{"fy": {fy}, "month": {fmt.Sprint(int(at.Month()))}, "budget_id": {id}}.Encode()
			desk.Act(row, desk.Button("Approve", "/country-budget/approve?"+ask, true), desk.Button("Return", "/country-budget/return?"+ask, false))
		}
		out = append(out, row)
	}
	return board("General Budgets awaiting approval", "Nothing awaiting your approval.",
		[]*screensv1.PageColumn{column("Month"), figures("Activities"), figures("Total")}, out), len(out), rows.Err()
}

func (s *Service) annualBudgets(ctx context.Context, fy string) (*screensv1.PageBlock, int, error) {
	rows, err := s.db.Query(ctx, `SELECT b.id, b.fy, b.status, b.total_amount FROM country_annual_budget b WHERE b.fy = $1 AND b.country_id = '`+homecountry.SQLName+`' ORDER BY b.id`, fy)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*screensv1.PageRow
	waiting := 0
	for rows.Next() {
		var id, year, status string
		var total int64
		if err := rows.Scan(&id, &year, &status, &total); err != nil {
			return nil, 0, err
		}
		row := cells("FY "+year, money(total))
		row.Cells = append(row.Cells, badge(annualStates, status))
		if status == "submitted_to_rvp" {
			waiting++
			at := "/rvp/annual/" + url.PathEscape(id)
			desk.Act(row, desk.Button("Approve", at+"/approve", true), desk.Button("Return", at+"/return", false))
		}
		out = append(out, row)
	}
	return board("Annual budget", "No annual budget has been prepared for this year.",
		[]*screensv1.PageColumn{column("Year"), figures("Total"), column("Status")}, out), waiting, rows.Err()
}

func (s *Service) projectDecisions(ctx context.Context, fy string) (*screensv1.PageBlock, error) {
	rows, err := s.db.Query(ctx, `SELECT p.id, p.name, COALESCE(p.code, '—'), p.status, COUNT(a.id),
  COUNT(a.id) FILTER (WHERE a.status IN ('completed', 'closed', 'ia_verified', 'accountant_confirmed', 'salesforce_id_required',
  'awaiting_ia_verification', 'submitted_to_pl', 'evidence_accepted'))
  FROM project p LEFT JOIN activity a ON a.project_id = p.id AND a.fy = $1 AND a.deleted_at IS NULL AND a.status <> 'cancelled'
 WHERE p.deleted_at IS NULL GROUP BY p.id, p.name, p.code, p.status ORDER BY p.name, p.id`, fy)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*screensv1.PageRow
	for rows.Next() {
		var id, name, code, status string
		var planned, done int
		if err := rows.Scan(&id, &name, &code, &status, &planned, &done); err != nil {
			return nil, err
		}
		row := cells(name, code, fmt.Sprintf("%d of %d", done, planned))
		row.Cells[0].Href = "/projects/" + url.PathEscape(id)
		row.Cells = append(row.Cells, badge(projectStages, status))
		desk.Act(row, desk.Button("Decide", "/rvp/project/"+url.PathEscape(id)+"/decision", false))
		out = append(out, row)
	}
	return board("Special Projects", "No special projects yet.",
		[]*screensv1.PageColumn{column("Project"), column("Code"), figures("Activities done"), column("Status")}, out), rows.Err()
}

func (s *Service) strategyNotes(ctx context.Context) (*screensv1.PageBlock, int, error) {
	var open int
	if err := s.db.QueryRow(ctx, `SELECT COUNT(*) FROM rvp_strategy_note WHERE status = 'open'`).Scan(&open); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.Query(ctx, `SELECT n.priority_label, n.scope, n.instruction, COALESCE(u.name, '—'), n.deadline, n.status FROM rvp_strategy_note n
  LEFT JOIN "user" u ON u.id = n.responsible_cd_id ORDER BY n.created_at DESC, n.id LIMIT 15`)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*screensv1.PageRow
	for rows.Next() {
		var priority, scope, text, who, status string
		var due *time.Time
		if err := rows.Scan(&priority, &scope, &text, &who, &due, &status); err != nil {
			return nil, 0, err
		}
		by := "—"
		if due != nil {
			by = due.Format("2 Jan 2006")
		}
		out = append(out, cells(priority, scope, text, who, by, strings.ReplaceAll(status, "_", " ")))
	}
	return board("Strategy notes", "No strategy notes yet.", []*screensv1.PageColumn{column("Priority"), column("Scope"), column("Instruction"),
		column("Country Director"), column("Deadline"), column("Status")}, out), open, rows.Err()
}

func (s *Service) decisionHistory(ctx context.Context) (*screensv1.PageBlock, error) {
	rows, err := s.db.Query(ctx, `SELECT created_at, subject_label, action, COALESCE(reason, ''), amount FROM rvp_approval_decision ORDER BY created_at DESC, id LIMIT 15`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*screensv1.PageRow
	for rows.Next() {
		var at time.Time
		var subject, action, reason string
		var amount int64
		if err := rows.Scan(&at, &subject, &action, &reason, &amount); err != nil {
			return nil, err
		}
		worth := "—"
		if amount != 0 {
			worth = money(amount)
		}
		out = append(out, cells(at.In(kampala).Format("2 Jan 2006 15:04"), subject, desk.Upper1(strings.ReplaceAll(action, "_", " ")), reason, worth))
	}
	return board("Decision history", "No decisions recorded yet.",
		[]*screensv1.PageColumn{column("When"), column("Subject"), column("Decision"), column("Reason"), figures("Amount")}, out), rows.Err()
}
