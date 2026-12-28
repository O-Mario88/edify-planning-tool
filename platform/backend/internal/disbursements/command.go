package disbursements

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/budgetpage"
	registry "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	fw "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/fundworkspace"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/tablepager"
)

// The Finance Command Center (/accounts: finance_operating_views.
// accountant_dashboard_view): the year's money in four figures, the weekly
// advances as a queue with the chosen one laid out beside it, the month's
// position, the year's budget mix and the latest decisions.

// CommandPath is the Finance Command Center.
const CommandPath = "/accounts"

const (
	commandPage     = "advances_page"
	commandPageSize = 50
	noDistrict      = "—"
)

// Statuses of an advance_request that the year's money is summed over
// (A_PRE_APPROVAL and A_APPROVED_UNDISBURSED).
var (
	advancesAwaiting = []string{"draft_from_schedule", "pending_responsible_confirmation"}
	advancesApproved = []string{"confirmed_for_advance", "submitted_to_accountant", "self_funded_pending_reimbursement"}
)

// weeklyLabels is pl_approval_service.WEEKLY_STATUS_LABELS.
var weeklyLabels = map[string]string{
	"not_requested": "Not Requested", "pending_responsible_confirmation": "Awaiting CCEO Send",
	"submitted_to_pl": "Awaiting Approval", "submitted_to_cd": "Awaiting CD", "submitted_to_rvp": "Awaiting RVP", "confirmed_for_advance": "At Accountant",
	"disbursed": "Disbursed", "self_funded": "Self-funded",
	"returned_by_pl": "Returned", "returned_by_cd": "Returned", "returned_by_accountant": "Returned",
}

// lineLabels is fund_workspace.LINE_TYPE_LABELS.
var lineLabels = map[string]string{
	"transport": "Transport", "accommodation": "Accommodation", "meals": "Meals", "participant_meals": "Participant Meals",
	"materials": "Materials", "venue": "Venue", "airtime": "Airtime", "per_diem": "Per Diem",
}

func words(status string) string { return budgetpage.PyTitle(strings.ReplaceAll(status, "_", " ")) }

// weeklyAdvance is one weekly request as the queue lists it.
type weeklyAdvance struct {
	ID, Status, Name, Role, District string
	Start, End                       time.Time
	Total, Disbursed                 int64
	DisbursedAt                      *time.Time
	Submitted, Reviewed, Pending     bool
	Lines                            int
}

// state is the status in full, which the page filters by.
func (w weeklyAdvance) state() string { return words(w.Status) }

// pill is the shorter word the queue shows for it.
func (w weeklyAdvance) pill() string {
	if l, ok := weeklyLabels[w.Status]; ok {
		return l
	}
	return w.state()
}

func (w weeklyAdvance) stage() string {
	return weeklyStatus(w.Status, w.Pending, w.Submitted, w.Reviewed)
}

func (w weeklyAdvance) paid() bool { return w.Status == "disbursed" || w.Status == "accounted" }

func (w weeklyAdvance) tone() string {
	switch {
	case w.Status == "accounted", w.Status == "disbursed":
		return "success"
	case strings.HasPrefix(w.Status, "returned"):
		return "danger"
	case w.Status == "confirmed_for_advance":
		return "info"
	}
	return "warning"
}

// commandAsk is what the reader asked the page for.
type commandAsk struct{ fy, search, status, district, sort, selected string }

func askCommand(query url.Values, now time.Time) commandAsk {
	a := commandAsk{fy: strings.TrimSpace(query.Get("fy")), search: strings.ToLower(strings.TrimSpace(query.Get("q"))),
		status: strings.TrimSpace(query.Get("status")), district: strings.TrimSpace(query.Get("district")),
		sort: query.Get("sort"), selected: query.Get("selected")}
	if !slices.Contains(schooldirectory.FYOptions(now), a.fy) {
		a.fy = schooldirectory.OperationalFY(now)
	}
	if a.sort != "amount" && a.sort != "name" {
		a.sort = "week"
	}
	return a
}

// link is the page with the same filters and one advance chosen.
func (a commandAsk) link(id, page string) string {
	q := url.Values{"selected": {id}, "fy": {a.fy}}
	for key, v := range map[string]string{"status": a.status, "q": a.search, "district": a.district, commandPage: page} {
		if v != "" {
			q.Set(key, v)
		}
	}
	if a.sort != "week" {
		q.Set("sort", a.sort)
	}
	return CommandPath + "?" + q.Encode()
}

func (a commandAsk) admits(w weeklyAdvance) bool {
	return (a.status == "" || w.state() == a.status) && (a.district == "" || w.District == a.district) &&
		(a.search == "" || strings.Contains(strings.ToLower(strings.Join([]string{w.Name, w.District, w.Role, w.state()}, " ")), a.search))
}

// pick is the advances the filters leave, in the order asked for.
func (a commandAsk) pick(all []weeklyAdvance) []weeklyAdvance {
	out := []weeklyAdvance{}
	for _, w := range all {
		if a.admits(w) {
			out = append(out, w)
		}
	}
	switch a.sort {
	case "amount":
		sort.SliceStable(out, func(i, j int) bool { return out[i].Total > out[j].Total })
	case "name":
		sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	}
	return out
}

// weeks reads the year's weekly requests, latest week first.
func (s *Service) weeks(ctx context.Context, fy string, countryID any) ([]weeklyAdvance, error) {
	rows, err := s.db.Query(ctx, `
SELECT w.id, w.status, COALESCE(u.name, 'System User'), COALESCE(NULLIF(w.responsible_role, ''), 'CCEO'), COALESCE(d.name, '`+noDistrict+`'),
  w.week_start_date, w.week_end_date, w.total_amount, COALESCE(w.disbursed_amount, 0), w.disbursed_at,
  w.accountability_submitted_at IS NOT NULL, w.accountability_reviewed_at IS NOT NULL,
  EXISTS (SELECT 1 FROM weekly_fund_request_line s JOIN advance_request r ON r.budget_line_id = s.activity_budget_line_id
    WHERE s.weekly_fund_request_id = w.id AND r.status = 'accountability_pending'),
  (SELECT count(*) FROM weekly_fund_request_line l WHERE l.weekly_fund_request_id = w.id)
FROM weekly_fund_request w LEFT JOIN "user" u ON u.id = w.responsible_user
  LEFT JOIN staff_profile sp ON sp.user_id = w.responsible_user LEFT JOIN district d ON d.id = sp.primary_district_id
WHERE w.fy = $1 AND ($2::text IS NULL OR `+registry.AccountIn("w.responsible_user", "$2")+`)
ORDER BY w.week_start_date DESC, u.name, w.id`, fy, countryID)
	if err != nil {
		return nil, fmt.Errorf("disbursements: reading the year's weekly advances: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[weeklyAdvance])
	if err != nil {
		return nil, fmt.Errorf("disbursements: reading the year's weekly advances: %w", err)
	}
	return out, nil
}

// ledger is the advances' money over a year, or one month of it: each
// shilling once, whichever request asked for it.
type ledger struct{ awaiting, pending, moved, disbursed, accounted, returned, reconciled int64 }

func (l ledger) approved() int64 { return l.pending + l.moved }

func (s *Service) ledgerOf(ctx context.Context, fy string, month *int, countryIDs any) (l ledger, err error) {
	err = s.db.QueryRow(ctx, `
SELECT COALESCE(SUM(amount) FILTER (WHERE status = ANY($3)), 0), COALESCE(SUM(amount) FILTER (WHERE status = ANY($4)), 0),
  COALESCE(SUM(amount) FILTER (WHERE status = ANY($5)), 0), COALESCE(SUM(disbursed_amount) FILTER (WHERE status = ANY($5)), 0),
  COALESCE(SUM(accounted_amount), 0), COALESCE(SUM(amount) FILTER (WHERE status = 'returned'), 0),
  COALESCE(SUM(accounted_amount) FILTER (WHERE accountability_reviewed_at IS NOT NULL), 0)
FROM advance_request WHERE fy = $1 AND ($2::int IS NULL OR month = $2)
  AND ($6::text[] IS NULL OR `+registry.ActivityRowIn("activity_id", "$6")+`)`,
		fy, month, advancesAwaiting, advancesApproved, rules.MoneyMovedAdvanceStatuses, countryIDs).
		Scan(&l.awaiting, &l.pending, &l.moved, &l.disbursed, &l.accounted, &l.returned, &l.reconciled)
	if err != nil {
		return l, fmt.Errorf("disbursements: reading the advances' money: %w", err)
	}
	return l, nil
}

// stages counts the year's requests by the stage each has reached: its
// monthly plans and its weekly advances.
func (s *Service) stages(ctx context.Context, fy string, countryID any, weeks []weeklyAdvance) (map[string]int, error) {
	counts := map[string]int{}
	for _, w := range weeks {
		if w.Status != "not_requested" && w.Status != "cancelled" {
			counts[w.stage()]++
		}
	}
	rows, err := s.db.Query(ctx, `SELECT status, accountability_submitted_at IS NOT NULL, accountability_reviewed_at IS NOT NULL FROM fund_request
WHERE period = 'monthly' AND fy = $1 AND status <> 'draft' AND ($2::text IS NULL OR `+registry.AccountIn("submitted_by_user_id", "$2")+`)`, fy, countryID)
	if err != nil {
		return nil, fmt.Errorf("disbursements: reading the year's monthly plans: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var submitted, reviewed bool
		if err := rows.Scan(&status, &submitted, &reviewed); err != nil {
			return nil, fmt.Errorf("disbursements: reading a monthly plan: %w", err)
		}
		counts[monthlyStatus(status, submitted, reviewed)]++
	}
	return counts, rows.Err()
}

// percent is a rate as the figures print it; none of nothing is 0%.
func percent(part, whole int64) int64 {
	if whole == 0 {
		return 0
	}
	return pyRound(float64(part) / float64(whole) * 100)
}

func (s *Service) command(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, error) {
	if doors, known := rules.Doors[p.ActiveRole]; !known || !doors.Page {
		return nil, pagegate.ErrNotAvailable
	}
	now := s.now()
	a := askCommand(query, now)
	var countryID, countryIDs any
	if p.Country != nil {
		countryID, countryIDs = p.Country.ID, []string{p.Country.ID}
	}
	code := budgetpage.CurrencyCode(p.Country)
	compact := func(n int64) string { return budgetpage.CompactIn(code, n) }

	weeks, err := s.weeks(ctx, a.fy, countryID)
	if err != nil {
		return nil, err
	}
	year, err := s.ledgerOf(ctx, a.fy, nil, countryIDs)
	if err != nil {
		return nil, err
	}
	thisMonth := int(now.In(zone).Month())
	month, err := s.ledgerOf(ctx, a.fy, &thisMonth, countryIDs)
	if err != nil {
		return nil, err
	}
	counts, err := s.stages(ctx, a.fy, countryID, weeks)
	if err != nil {
		return nil, err
	}
	picked := a.pick(weeks)
	blocks := []*screensv1.PageBlock{commandFilters(a, weeks, now),
		fw.Strip("Finance headline", []string{"Pending disbursement", "Awaiting approvals", "Reconciliation rate", "Budget utilization"},
			[]string{compact(year.pending), compact(year.awaiting), fmt.Sprintf("%d%%", min(percent(year.accounted, year.disbursed), 100)),
				fmt.Sprintf("%d%%", percent(year.disbursed, year.approved()))},
			[]string{"Requests awaiting payment", "Requests in the approval chain", "Disbursements accounted for", "Approved funds used"}),
	}
	blocks = append(blocks, commandQueue(a, picked, query, compact)...)
	if chosen := chosenWeek(picked, a.selected); chosen != nil {
		detail, err := s.commandDetail(ctx, a.fy, *chosen, code)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, detail...)
	}
	mix, err := s.yearMix(ctx, a.fy, countryID, code)
	if err != nil {
		return nil, err
	}
	recent, err := s.decisions(ctx, a.fy, countryID, weeks, compact)
	if err != nil {
		return nil, err
	}
	pending := counts[pendingDisbursement] + counts[held]
	receipts, sentBack := 0, 0
	for _, w := range weeks {
		if w.Status == "disbursed" || w.Status == "accountability_pending" {
			receipts++
		}
		if strings.HasPrefix(w.Status, "returned") {
			sentBack++
		}
	}
	state := "On Track"
	if pending > 0 {
		state = fmt.Sprintf("%d to disburse", pending)
	}
	blocks = append(blocks, monthPosition(month, receipts, compact),
		fw.Side("The Year So Far", fw.Progress{Title: "FY " + a.fy + " Approved vs Disbursed", Status: state, Allocation: compact(year.approved()),
			Caption: "Disbursed (to date)", Approved: compact(year.disbursed), Pct: percent(year.disbursed, year.approved()),
			Link: PagePath, LinkLabel: "Open the consolidated queue"},
			fw.Rate{Title: "Disbursement Rate This FY", Subline: "Disbursed", Empty: "No fund requests this year yet.",
				Approved: int64(counts[disbursed] + counts[awaitingRecon] + counts[closed]), Returned: int64(sentBack), Pending: int64(pending)}),
		mix, fw.Recent("Recent Disbursement Activity", recent, "/accounts/audit-log"))
	return &screensv1.GetPageResponse{Header: &screensv1.PageHeader{Eyebrow: "Finance", Title: "Finance Command Center",
		Description: "Weekly advances only: the money the Accountant moves. The figures cover every fund type.", Badges: []*screensv1.PageBadge{},
		Actions: []*screensv1.PageAction{{Key: "button", Label: "Create Disbursement", Primary: true, Enabled: true, Href: "/accounts/advances"}}},
		Blocks: blocks, WebPath: CommandPath}, nil
}

func commandFilters(a commandAsk, weeks []weeklyAdvance, now time.Time) *screensv1.PageBlock {
	states, districts := []string{}, []string{}
	for _, w := range weeks {
		if !slices.Contains(states, w.state()) {
			states = append(states, w.state())
		}
		if w.District != noDistrict && !slices.Contains(districts, w.District) {
			districts = append(districts, w.District)
		}
	}
	slices.Sort(states)
	slices.Sort(districts)
	choose := func(name, label, all, value string, from []string) *screensv1.PageFilter {
		f := &screensv1.PageFilter{Name: name, Label: label, Value: value, Options: []*screensv1.PageFilterOption{{Label: all}}}
		for _, v := range from {
			f.Options = append(f.Options, &screensv1.PageFilterOption{Value: v, Label: v})
		}
		return f
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Filters{Filters: &screensv1.PageFilters{Filters: []*screensv1.PageFilter{
		fw.YearFilter(schooldirectory.FYOptions(now), a.fy),
		choose("status", "Status", "All statuses", a.status, states),
		choose("district", "District", "All Districts", a.district, districts),
		{Name: "sort", Label: "Sort by", Value: a.sort, Options: []*screensv1.PageFilterOption{{Value: "week", Label: "Week"},
			{Value: "amount", Label: "Amount"}, {Value: "name", Label: "Name"}}},
	}}}}
}

// commandQueue is the Weekly Advance Queue: each row opens its request below.
func commandQueue(a commandAsk, picked []weeklyAdvance, query url.Values, compact func(int64) string) []*screensv1.PageBlock {
	const title = "Weekly Advance Queue"
	if len(picked) == 0 {
		return []*screensv1.PageBlock{fw.Panel(title, fw.Text("No fund requests match these filters"), fw.Text("Clear the search or choose another workflow status."))}
	}
	t := &screensv1.PageTable{Title: title, Count: strconv.Itoa(len(picked)), Columns: []*screensv1.PageColumn{{Label: "Staff"}, {Label: "District"},
		{Label: "Week"}, {Label: "Cost lines", Numeric: true}, {Label: "Requested", Numeric: true}, {Label: "Status"}}}
	page := tablepager.Paginate(len(picked), commandPageSize, query, commandPage)
	for _, w := range picked[page.Start:page.End] {
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{
			{Text: w.Name, Href: a.link(w.ID, query.Get(commandPage)), Strong: true}, {Text: w.District}, {Text: "Week of " + w.Start.Format("02 Jan 2006")},
			{Text: strconv.Itoa(w.Lines)}, {Text: compact(w.Total)}, {Text: w.pill(), Tone: w.tone(), Badge: true}}})
	}
	blocks := []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Table{Table: t}}}
	if pager := tablepager.Panel(len(picked), commandPageSize, query, commandPage); pager != nil {
		blocks = append(blocks, pager)
	}
	return blocks
}

// chosenWeek is the advance laid out: the one asked for, or the queue's
// first. One the filters leave out is not laid out.
func chosenWeek(picked []weeklyAdvance, id string) *weeklyAdvance {
	if id == "" && len(picked) > 0 {
		return &picked[0]
	}
	for i := range picked {
		if picked[i].ID == id {
			return &picked[i]
		}
	}
	return nil
}

func (s *Service) commandDetail(ctx context.Context, fy string, w weeklyAdvance, code string) ([]*screensv1.PageBlock, error) {
	rows, ok, err := budgetpage.WeeklyRequestLedger(ctx, s.db, w.ID)
	if err != nil {
		return nil, err
	}
	tick := func(yes bool) string {
		if yes {
			return "✓"
		}
		return "·"
	}
	payment := "payment pending"
	if w.paid() {
		payment = "payment sent"
	}
	compact := func(n int64) string { return budgetpage.CompactIn(code, n) }
	const day = "02 Jan 2006"
	record := &screensv1.PageRecord{Title: w.Name + " — Weekly Fund Plan", Subtitle: w.District + " · " + w.Role,
		Badges: []*screensv1.PageBadge{{Text: w.pill(), Tone: w.tone()}},
		Facts: []*screensv1.PageFact{{Label: "Week", Value: w.Start.Format(day) + " – " + w.End.Format(day)},
			{Label: "Total Requested", Value: budgetpage.In(code, w.Total)},
			{Label: "Approval chain", Value: "PL ✓ · CD " + tick(w.paid() || w.Status == "approved_by_cd" || w.Status == "sent_to_accountant") +
				" · RVP " + tick(w.paid()) + " · Finance " + tick(w.paid()) + " · " + payment},
			{Label: "Money", Value: "Approved " + compact(w.Total) + " · disbursed " + compact(w.Disbursed) + " · balance " + compact(w.Total-w.Disbursed)}},
		Actions: []*screensv1.PageAction{
			{Key: "button", Label: "Disburse in the Consolidated Queue", Primary: true, Enabled: true, Href: PagePath + "?" + url.Values{
				"fy": {fy}, "month": {strconv.Itoa(int(w.Start.Month()))}, "item": {"wfr:" + w.ID}}.Encode()},
			{Key: "button", Label: "View Weekly Requests", Enabled: true, Href: "/accounts/weekly-requests"},
			{Key: "button", Label: "Returned Items", Enabled: true, Href: "/accounts/returned"},
		}}
	blocks := []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Record{Record: record}}}
	const title = "Funding Breakdown from the Weekly Request"
	if !ok || w.Lines == 0 {
		return append(blocks, fw.Panel(title, fw.Text("No cost lines are attached to this request. Review its source plan before disbursement."))), nil
	}
	return append(blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: &screensv1.PageTable{Title: title, Rows: rows}}}), nil
}

// monthPosition is where this month's money stands, across the fund types
// that belong to a month.
func monthPosition(m ledger, receipts int, compact func(int64) string) *screensv1.PageBlock {
	rows := []*screensv1.PageDataRow{{Label: "Waiting for Approval", Value: compact(m.awaiting), Tone: "warning"},
		{Label: "Returned", Value: compact(m.returned), Tone: "danger"}, {Label: "Approved (Not Disbursed)", Value: compact(m.pending), Tone: "warning"},
		{Label: "Disbursed", Value: compact(m.disbursed), Tone: "success"}, {Label: "Reconciled", Value: compact(m.reconciled), Tone: "success"},
		{Label: "Awaiting receipts (proof)", Value: plural(receipts, "request", "requests"), Tone: "warning"}}
	return fw.Panel("All Fund Types This Month", &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Rows{Rows: &screensv1.PageDataRows{Rows: rows}}},
		fw.Links(&screensv1.PageLink{Text: "View all activity", Href: "/accounts/audit-log"},
			&screensv1.PageLink{Text: "View reconciliation queue", Href: "/accounts/accountability"}))
}

func (s *Service) yearMix(ctx context.Context, fy string, countryID any, code string) (*screensv1.PageBlock, error) {
	rows, err := s.db.Query(ctx, `SELECT COALESCE(l.line_item_type, ''), COALESCE(SUM(l.total_cost), 0)::bigint FROM weekly_fund_request_line l
JOIN weekly_fund_request w ON w.id = l.weekly_fund_request_id
WHERE w.fy = $1 AND ($2::text IS NULL OR `+registry.AccountIn("w.responsible_user", "$2")+`) GROUP BY 1 ORDER BY 2 DESC, 1`, fy, countryID)
	if err != nil {
		return nil, fmt.Errorf("disbursements: reading the year's cost lines: %w", err)
	}
	defer rows.Close()
	m := &mix{totals: map[string]int64{}}
	for rows.Next() {
		var kind string
		var amount int64
		if err := rows.Scan(&kind, &amount); err != nil {
			return nil, fmt.Errorf("disbursements: reading the year's cost lines: %w", err)
		}
		label, ok := lineLabels[kind]
		if !ok {
			if label = words(kind); label == "" {
				label = "Other"
			}
		}
		m.add(label, amount)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return fw.Mix("Budget Mix by Cost Line (FY "+fy+")", code, m.labels, m.totals), nil
}

// decisions are the latest three decisions on the year's weekly requests,
// or, with none on record, the latest four payments.
func (s *Service) decisions(ctx context.Context, fy string, countryID any, weeks []weeklyAdvance, compact func(int64) string) ([]string, error) {
	rows, err := s.db.Query(ctx, `
SELECT l.action, l.created_at, COALESCE(u.name, 'System User'), w.week_start_date, w.total_amount
FROM audit_log l JOIN weekly_fund_request w ON w.id = l.subject_id LEFT JOIN "user" u ON u.id = w.responsible_user
WHERE l.action IN ('weekly_fund_request.disburse', 'weekly_fund_request.return', 'weekly_fund_request.approve') AND w.fy = $1
  AND ($2::text IS NULL OR `+registry.AccountIn("w.responsible_user", "$2")+`)
ORDER BY l.created_at DESC, l.id LIMIT 3`, fy, countryID)
	if err != nil {
		return nil, fmt.Errorf("disbursements: reading the latest decisions: %w", err)
	}
	defer rows.Close()
	verbs := map[string]string{"weekly_fund_request.disburse": "disbursed", "weekly_fund_request.return": "returned",
		"weekly_fund_request.approve": "approved for disbursement"}
	var out []string
	for rows.Next() {
		var action, name string
		var at, week time.Time
		var amount int64
		if err := rows.Scan(&action, &at, &name, &week, &amount); err != nil {
			return nil, fmt.Errorf("disbursements: reading a decision: %w", err)
		}
		out = append(out, fmt.Sprintf("%s — %s Fund Plan %s %s %s", name, week.Format("Jan"), verbs[action], compact(amount), s.when(at)))
	}
	if err := rows.Err(); err != nil || len(out) > 0 {
		return out, err
	}
	var paid []weeklyAdvance
	for _, w := range weeks {
		if w.DisbursedAt != nil {
			paid = append(paid, w)
		}
	}
	sort.SliceStable(paid, func(i, j int) bool { return paid[i].DisbursedAt.After(*paid[j].DisbursedAt) })
	for _, w := range paid[:min(4, len(paid))] {
		out = append(out, fmt.Sprintf("%s — %s disbursed %s %s", w.Name, w.District, compact(w.Disbursed), s.when(*w.DisbursedAt)))
	}
	return out, nil
}

// when is fund_workspace's short time: today and yesterday by name.
func (s *Service) when(at time.Time) string {
	at, today := at.In(zone), s.now().In(zone)
	clock := at.Format("3:04 PM")
	switch at.Format(time.DateOnly) {
	case today.Format(time.DateOnly):
		return "Today, " + clock
	case today.AddDate(0, 0, -1).Format(time.DateOnly):
		return "Yesterday, " + clock
	}
	return at.Format("02 Jan") + ", " + clock
}
