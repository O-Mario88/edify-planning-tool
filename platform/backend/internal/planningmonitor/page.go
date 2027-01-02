package planningmonitor

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workplan"
)

// PagePath is the Planning Monitor on its own (oversight_views.
// planning_monitor_view).
const PagePath = monitorPath

// dashboardSection is where a Programme Lead reads the monitor.
const dashboardSection = "/dashboard#planning-monitor"

// nairobi is the platform's time zone (TIME_ZONE), for the planning year.
var nairobi = func() *time.Location {
	z, err := time.LoadLocation(homecountry.ZoneName)
	if err != nil {
		return homecountry.Zone()
	}
	return z
}()

// Page answers /planning-monitor/.
type Page struct {
	db  schooldirectory.Querier
	now func() time.Time
}

// NewPage is the page over db.
func NewPage(db schooldirectory.Querier, now func() time.Time) *Page { return &Page{db: db, now: now} }

// Build answers the page: both tabs for a country or regional reader, each on
// the Lead, gap, person and list picked. A Programme Lead is sent to their
// dashboard's section and IA to the same tab of Planning Oversight, on the
// same picks. The path without its slash is not a page.
func (pg *Page) Build(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	if path == strings.TrimSuffix(PagePath, "/") {
		return nil, true, pagegate.ErrNotAvailable
	}
	if path != PagePath {
		return nil, false, nil
	}
	page := rules.Page
	if !slices.Contains(page.Roles, p.ActiveRole) {
		return nil, true, pagegate.ErrNotAvailable
	}
	if p.InActingAppointment {
		return nil, false, nil
	}
	if _, data := query["format"]; data && !pagegate.DjangoAbsent(ctx) {
		return nil, false, nil // the figures as data are the existing page's
	}
	if p.ActiveRole == page.DashboardRole {
		return &screensv1.GetPageResponse{Redirect: toDashboard(query)}, true, nil
	}
	if slices.Contains(page.OversightRoles, p.ActiveRole) {
		return &screensv1.GetPageResponse{Redirect: page.OversightPath + "?" + withView(query, "monitor")}, true, nil
	}
	answer, served, err := Tab(ctx, pg.db, p, Place{Base: PagePath}, wantsExecution(query), query, pg.now())
	if answer != nil {
		answer.WebPath = PagePath
	}
	return answer, served, err
}

func wantsExecution(query url.Values) bool {
	return strings.ToLower(strings.TrimSpace(query.Get("view"))) == "execution"
}

// toDashboard is dashboard_embed.to_dashboard: the section, on the page's own
// query carried in one parameter, its year the dashboard's.
func toDashboard(query url.Values) string {
	if len(query) == 0 {
		return dashboardSection
	}
	to := "/dashboard?"
	if fy := strings.TrimSpace(query.Get("fy")); fy != "" {
		to += "fy=" + url.QueryEscape(fy) + "&"
	}
	return to + "pm=" + url.QueryEscape(query.Encode()) + "#planning-monitor"
}

// withView is _to_planning_monitor's query: the request's own, its view the
// tab's. The keys are in key order, which is all the page's query keeps.
func withView(query url.Values, planning string) string {
	out := url.Values{}
	for key, values := range query {
		out[key] = values
	}
	out.Set("view", planning)
	if wantsExecution(query) {
		out.Set("view", "execution")
	}
	return out.Encode()
}

// Tab draws one of the monitor's two tabs for a country or regional reader on
// the page at place: Planning, or with execution Execution & Completion.
func Tab(ctx context.Context, db schooldirectory.Querier, p auth.Principal, place Place, execution bool, query url.Values,
	now time.Time) (*screensv1.GetPageResponse, bool, error) {
	page := rules.Page
	region := slices.Contains(page.RegionLensRoles, p.ActiveRole)
	if !region && !slices.Contains(page.CountryLensRoles, p.ActiveRole) {
		return nil, false, nil
	}
	countryReader := slices.Contains(page.CountryRoles, p.ActiveRole)
	if !countryReader {
		// A superuser is a country reader whatever their role.
		if err := db.QueryRow(ctx, `SELECT COALESCE(is_superuser, FALSE) FROM "user" WHERE id = $1`, p.UserID).Scan(&countryReader); err != nil {
			return nil, true, fmt.Errorf("planningmonitor: reading the reader: %w", err)
		}
		if countryReader && region {
			return nil, false, nil
		}
	}
	years := schooldirectory.FYOptions(now)
	fy, err := tabYear(ctx, db, p, strings.TrimSpace(query.Get("fy")), execution, years, now)
	if err != nil {
		return nil, true, err
	}
	pick := PickOf(query)
	read := ReadCountry
	if region {
		read = ReadRegion
	}
	m, err := read(ctx, db, p, fy, now)
	if errors.Is(err, ErrNotDrawn) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	if execution {
		t := now.In(nairobi)
		x, err := readExecution(ctx, db, m, fy, time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC), region, pick)
		if err != nil {
			return nil, true, err
		}
		return &screensv1.GetPageResponse{Header: &screensv1.PageHeader{Title: "Planning Monitor",
			Description: "Each Programme Lead's and CCEO's plan as it is delivered, completed with its Salesforce ID and form, and verified — and what is past its date."},
			Blocks: executionBlocks(x, fy, years, countryReader, place, pick, x.listBlock(pick))}, true, nil
	}
	ledger, err := m.Ledger(ctx, db)
	if err != nil {
		return nil, true, err
	}
	list, err := GapList(ctx, db, p, m, pick, now)
	if err != nil {
		return nil, true, err
	}
	header := &screensv1.PageHeader{Title: "Planning Monitor",
		Description: "Each Programme Lead's and CCEO's year against the visits it should hold — 280 and 560 — their partner work, " +
			"the schools planned for training, and the schools nobody has planned for yet."}
	return &screensv1.GetPageResponse{Header: header, Blocks: CountryBlocks(m, ledger, years, countryReader, place, pick, list)}, true, nil
}

// tabYear is the year a tab reads: the one asked for when the page offers it;
// else the running year for Execution, and for Planning the next year once it
// is open for planning.
func tabYear(ctx context.Context, db schooldirectory.Querier, p auth.Principal, asked string, execution bool, years []string, now time.Time) (string, error) {
	if slices.Contains(years, asked) {
		return asked, nil
	}
	if !execution {
		next, err := workplan.NextOpenFY(ctx, db, p.Country, now.In(nairobi), nairobi)
		if err != nil {
			return "", err
		}
		if next != "" {
			return next, nil
		}
	}
	return schooldirectory.OperationalFY(now), nil
}
