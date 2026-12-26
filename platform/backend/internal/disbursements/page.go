package disbursements

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "time/tzdata" // the page's day is Nairobi's wherever the gateway runs

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/budgetpage"
	registry "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	fw "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/fundworkspace"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// PagePath is the dashboard's path.
const PagePath = "/disbursements"

// ownQuery is what the view reads (_disb_filters).
var ownQuery = []string{"fy", "month", "status", "q", "item"}

var (
	plainYear  = regexp.MustCompile(`^\d{4}$`)
	plainMonth = regexp.MustCompile(`^\d{1,2}$`)
)

var zone = func() *time.Location {
	z, err := time.LoadLocation(homecountry.ZoneName)
	if err != nil {
		panic("disbursements: " + err.Error())
	}
	return z
}()

// Service builds the dashboard.
type Service struct {
	db  schooldirectory.Querier
	now func() time.Time
}

// NewService returns the dashboard's builder.
func NewService(db schooldirectory.Querier, now func() time.Time) *Service {
	return &Service{db: db, now: now}
}

type ask struct {
	fy, status, search, selected string
	month                        int
	monthAsked                   bool
}

// Build answers /disbursements and the Finance Command Center (command.go).
func (s *Service) Build(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	if strings.TrimSuffix(path, "/") == CommandPath {
		page, err := s.command(ctx, p, query)
		return page, true, err
	}
	if path != PagePath {
		return nil, false, nil
	}
	doors, known := rules.Doors[p.ActiveRole]
	if !known || !doors.Page {
		return nil, true, pagegate.ErrNotAvailable
	}
	v, err := s.view(ctx, p, query)
	if err != nil {
		return nil, true, err
	}
	if v == nil {
		return nil, false, nil
	}
	a, q, all, visible, now, today := v.ask, v.queue, v.all, v.visible, v.now, v.today
	code := budgetpage.CurrencyCode(p.Country)

	f, err := s.figures(ctx, a, q, all, today)
	if err != nil {
		return nil, true, err
	}
	blocks := []*screensv1.PageBlock{filterBlock(a, now), f.strip()}
	tabs := []*screensv1.PageLink{}
	for _, it := range visible {
		tabs = append(tabs, &screensv1.PageLink{Text: it.name,
			Href: fmt.Sprintf("/disbursements/detail?item=%s&fy=%s&month=%d", it.key, a.fy, a.month)})
	}
	blocks = append(blocks, fw.Queue("Consolidated Fund Queue", tabs,
		"No fund items match your filters", "Change the month or status, or clear the search.")...)
	if len(visible) > 0 {
		sel := visible[0]
		for _, it := range visible {
			if it.key == a.selected {
				sel = it
				break
			}
		}
		detail, ok, err := detailTable(ctx, s.db, sel, code)
		if err != nil {
			return nil, true, err
		}
		if !ok {
			return nil, false, nil
		}
		blocks = append(blocks, detail)
	}
	m, err := mixOf(ctx, s.db, all)
	if err != nil {
		return nil, true, err
	}
	recent, err := s.recent(ctx, q)
	if err != nil {
		return nil, true, err
	}
	blocks = append(blocks, f.side(a, all),
		fw.Mix(fmt.Sprintf("Disbursement Mix (%s)", rules.Months[a.month]), code, m.labels, m.totals),
		fw.Recent("Recent Disbursement Activity", recent, "/accounts/audit-log"))

	h := &screensv1.PageHeader{
		Title:       "Fund Disbursement Dashboard",
		Description: "Monitor approved funds, disbursements, balances and reconciliation across every fund type.",
	}
	if doors.Export {
		h.Actions = []*screensv1.PageAction{{Key: "export", Label: "Export", Enabled: true, Download: true,
			Href: fmt.Sprintf("/disbursements?export=csv&fy=%s&month=%d", a.fy, a.month)}}
	}
	return &screensv1.GetPageResponse{Header: h, Blocks: blocks, WebPath: PagePath}, true, nil
}

// view is one reading of the queue: what was asked, everything in it and
// what the filters leave.
type view struct {
	ask          ask
	queue        *queue
	all, visible []item
	now, today   time.Time
}

// view reads the queue the query asks for; nil for a query Go does not read.
func (s *Service) view(ctx context.Context, p auth.Principal, query url.Values) (*view, error) {
	for key := range query {
		if !pagegate.DjangoAbsent(ctx) && !slices.Contains(ownQuery, key) {
			return nil, nil
		}
	}
	now := s.now()
	today := now.In(zone)
	a := ask{
		fy: query.Get("fy"), status: query.Get("status"),
		search:   strings.ToLower(strings.TrimSpace(query.Get("q"))),
		selected: query.Get("item"), month: int(today.Month()),
	}
	if a.fy == "" {
		a.fy = schooldirectory.OperationalFY(now)
	} else if !plainYear.MatchString(a.fy) {
		return nil, nil
	}
	if m := query.Get("month"); m != "" {
		n, err := strconv.Atoi(m)
		if !plainMonth.MatchString(m) || err != nil || n < 1 || n > 12 {
			return nil, nil
		}
		a.month, a.monthAsked = n, true
	}

	// The request's country's money only (docs/migration/80, §19); the
	// Admin and the regional roles read the country they work in.
	q := &queue{db: s.db, names: map[string]string{}}
	if p.Country != nil {
		q.countryID, q.countryIDs = p.Country.ID, []string{p.Country.ID}
	}
	all, err := q.read(ctx, a.fy, a.month)
	if err != nil {
		return nil, err
	}
	if len(all) == 0 && !a.monthAsked {
		m, err := busiestMonth(ctx, s.db, a.fy, q.countryID)
		if err != nil {
			return nil, err
		}
		if m != 0 && m != a.month {
			if m < 1 || m > 12 {
				return nil, nil
			}
			a.month = m
			if all, err = q.read(ctx, a.fy, a.month); err != nil {
				return nil, err
			}
		}
	}
	visible := []item{}
	for _, it := range all {
		if a.status != "" && it.status != a.status {
			continue
		}
		if a.search != "" && !strings.Contains(strings.ToLower(it.name), a.search) &&
			!strings.Contains(strings.ToLower(it.kindLabel), a.search) &&
			!strings.Contains(strings.ToLower(it.subtitle), a.search) {
			continue
		}
		visible = append(visible, it)
	}
	return &view{ask: a, queue: q, all: all, visible: visible, now: now, today: today}, nil
}

func filterBlock(a ask, now time.Time) *screensv1.PageBlock {
	status := &screensv1.PageFilter{Name: "status", Label: "Status", Caption: "Fund Status",
		Options: []*screensv1.PageFilterOption{{Value: "", Label: "All Statuses"}}}
	for _, o := range rules.StatusOptions {
		status.Options = append(status.Options, &screensv1.PageFilterOption{Value: o, Label: o})
		if o == a.status {
			status.Value = o
		}
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Filters{Filters: &screensv1.PageFilters{
		Filters: []*screensv1.PageFilter{fw.YearFilter(schooldirectory.FYOptions(now), a.fy),
			fw.MonthFilter(rules.Months, a.month), status}}}}
}

// figures is what the strip and the month's panel read.
type figures struct {
	total, pendingDisb, awaiting, heldAmt, disbToday int64
	items, pendingCount, awaitingCount               int
	allocation, disbursedMonth                       int64
	currency                                         string
}

func (s *Service) figures(ctx context.Context, a ask, q *queue, all []item, today time.Time) (figures, error) {
	f := figures{items: len(all), currency: budgetpage.CurrencyFrom(ctx)}
	for _, it := range all {
		f.total += it.amount
		switch it.status {
		case pendingDisbursement:
			f.pendingDisb += it.amount
			f.pendingCount++
		case pendingApproval:
			f.awaiting += it.amount
			f.awaitingCount++
		case held:
			f.heldAmt += it.amount
		}
	}
	day := today.Format(time.DateOnly)
	err := s.db.QueryRow(ctx, `
		SELECT COALESCE((SELECT SUM(COALESCE(NULLIF(disbursed_amount, 0), total_amount)) FROM fund_request
		                 WHERE period = 'monthly' AND (disbursed_at AT TIME ZONE '`+homecountry.ZoneName+`')::date = $1::date
		                   AND ($6::text IS NULL OR `+registry.AccountIn("submitted_by_user_id", "$6")+`)), 0)
		     + COALESCE((SELECT SUM(COALESCE(NULLIF(disbursed_amount, 0), total_amount)) FROM weekly_fund_request
		                 WHERE (disbursed_at AT TIME ZONE '`+homecountry.ZoneName+`')::date = $1::date
		                   AND ($6::text IS NULL OR `+registry.AccountIn("responsible_user", "$6")+`)), 0),
		       COALESCE((SELECT SUM(disbursed_amount) FROM advance_request
		                 WHERE fy = $2 AND month = $3 AND status = ANY($4)
		                   AND ($7::text[] IS NULL OR `+registry.ActivityRowIn("activity_id", "$7")+`)), 0),
		       COALESCE((SELECT SUM(l.amount) FROM activity_schedule_cost_line l JOIN activity a ON a.id = l.activity_id
		                 WHERE a.fy = $2 AND l.month = $3 AND a.deleted_at IS NULL
		                   AND (a.status IS NULL OR NOT (a.status = ANY($5)))
		                   AND ($7::text[] IS NULL OR `+registry.ActivityRowIn("a.id", "$7")+`)), 0)`,
		day, a.fy, a.month, rules.MoneyMovedAdvanceStatuses, rules.NonFundableStatuses, q.countryID, q.countryIDs).
		Scan(&f.disbToday, &f.disbursedMonth, &f.allocation)
	if err != nil {
		return f, fmt.Errorf("disbursements: reading the month's money: %w", err)
	}
	return f, nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func (f figures) strip() *screensv1.PageBlock {
	ugx := func(n int64) string { return budgetpage.CompactIn(f.currency, n) }
	return fw.Strip("Disbursement context", rules.MetricLabels,
		[]string{ugx(f.total), ugx(f.pendingDisb), ugx(f.disbToday), ugx(f.awaiting)},
		[]string{plural(f.items, "item", "items"), plural(f.pendingCount, "request", "requests"),
			"Released today", fmt.Sprintf("%d in approval chain", f.awaitingCount)})
}

// pyRound is Python's round() to a whole number: a half to the even one.
func pyRound(x float64) int64 { return int64(math.RoundToEven(x)) }

// side is the month's panel: the allocation and its use, then the
// disbursement rate over the whole queue.
func (f figures) side(a ask, all []item) *screensv1.PageBlock {
	ugx := func(n int64) string { return budgetpage.CompactIn(f.currency, n) }
	committed := f.pendingDisb + f.heldAmt
	available := max(0, f.allocation-f.disbursedMonth-committed)
	var pct int64
	if f.allocation != 0 {
		pct = pyRound(float64(f.disbursedMonth) / float64(f.allocation) * 100)
	}
	state := "On Track"
	if pct > 100 {
		state = "Over plan"
	}
	counts := map[string]int64{}
	for _, it := range all {
		counts[it.status]++
	}
	return fw.Side("All Fund Types This Month",
		fw.Progress{
			Title: rules.Months[a.month] + " Allocation & Utilization", Status: state, Allocation: ugx(f.allocation),
			Caption:  fmt.Sprintf("Utilized · committed %s · available %s", ugx(committed), ugx(available)),
			Approved: ugx(f.disbursedMonth), Pct: pct, Link: "/budgets/overview", LinkLabel: "View budget overview",
		},
		fw.Rate{
			Title: "Disbursement Rate This Month", Subline: "Disbursed", Empty: "No fund items this month yet.",
			Approved: counts[disbursed] + counts[awaitingRecon] + counts[closed],
			Returned: counts[returned],
			Pending:  counts[pendingDisbursement] + counts[held] + counts[pendingApproval],
		})
}

type event struct {
	who, what, action, amount string
	at                        time.Time
}

// recent is _recent: the latest disbursements, partner payments and
// returned plans, newest first, six at most, by the names the queue
// learned.
func (s *Service) recent(ctx context.Context, q *queue) ([]string, error) {
	events := []event{}
	read := func(sql string, each func(r pgx.Rows) (event, bool, error), args ...any) error {
		rows, err := s.db.Query(ctx, sql, args...)
		if err != nil {
			return fmt.Errorf("disbursements: reading the recent activity: %w", err)
		}
		return forEach(rows, func(r pgx.Rows) error {
			e, keep, err := each(r)
			if keep {
				events = append(events, e)
			}
			return err
		})
	}
	code := budgetpage.CurrencyFrom(ctx)
	money := func(disbursed *int64, total int64) string {
		if disbursed != nil && *disbursed != 0 {
			return budgetpage.CompactIn(code, *disbursed)
		}
		return budgetpage.CompactIn(code, total)
	}
	err := read(`SELECT COALESCE(submitted_by_user_id, ''), period_key, disbursed_amount, total_amount, disbursed_at
		FROM fund_request WHERE period = 'monthly' AND disbursed_at IS NOT NULL
		  AND ($1::text IS NULL OR `+registry.AccountIn("submitted_by_user_id", "$1")+`) ORDER BY disbursed_at DESC LIMIT 6`,
		func(r pgx.Rows) (event, bool, error) {
			var owner, key string
			var amount *int64
			var total int64
			var at time.Time
			err := r.Scan(&owner, &key, &amount, &total, &at)
			return event{q.name(owner, "CCEO"), key + " Fund Plan", "Disbursed", money(amount, total), at}, err == nil, err
		}, q.countryID)
	if err == nil {
		err = read(`SELECT COALESCE(responsible_user, ''), week_start_date, disbursed_amount, total_amount, disbursed_at
			FROM weekly_fund_request WHERE disbursed_at IS NOT NULL
			  AND ($1::text IS NULL OR `+registry.AccountIn("responsible_user", "$1")+`) ORDER BY disbursed_at DESC LIMIT 6`,
			func(r pgx.Rows) (event, bool, error) {
				var owner string
				var start, at time.Time
				var amount *int64
				var total int64
				err := r.Scan(&owner, &start, &amount, &total, &at)
				return event{q.name(owner, "Staff"), "Weekly Advance " + shortDay(start), "Disbursed", money(amount, total), at}, err == nil, err
			}, q.countryID)
	}
	if err == nil {
		err = read(`SELECT partner_name, amount_paid, payment_date FROM partner_payment
			WHERE ($1::text[] IS NULL OR `+registry.ActivityRowIn("activity_id", "$1")+`) ORDER BY payment_date DESC LIMIT 4`,
			func(r pgx.Rows) (event, bool, error) {
				var e event
				var paid int64
				err := r.Scan(&e.who, &paid, &e.at)
				e.what, e.action, e.amount = "Partner Payment", "Paid", budgetpage.CompactIn(code, paid)
				return e, err == nil, err
			}, q.countryIDs)
	}
	if err == nil {
		err = read(`SELECT COALESCE(submitted_by_user_id, ''), period_key, total_amount, reviewed_at
			FROM fund_request WHERE period = 'monthly' AND status = 'returned_by_accountant'
			  AND ($1::text IS NULL OR `+registry.AccountIn("submitted_by_user_id", "$1")+`)
			ORDER BY reviewed_at DESC LIMIT 3`,
			func(r pgx.Rows) (event, bool, error) {
				var owner, key string
				var total int64
				var at *time.Time
				if err := r.Scan(&owner, &key, &total, &at); err != nil || at == nil {
					return event{}, false, err
				}
				return event{q.name(owner, "CCEO"), key + " Fund Plan", "Returned", budgetpage.CompactIn(code, total), *at}, true, nil
			}, q.countryID)
	}
	if err != nil {
		return nil, err
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].at.After(events[j].at) })
	lines := []string{}
	for i, e := range events {
		if i == 6 {
			break
		}
		lines = append(lines, fmt.Sprintf("%s — %s %s %s %s", e.who, e.what,
			strings.ToLower(e.action), e.amount, e.at.UTC().Format("Jan 2, 3:04 PM")))
	}
	return lines, nil
}
