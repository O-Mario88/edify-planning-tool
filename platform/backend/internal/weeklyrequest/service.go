package weeklyrequest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Path is the page this package answers.
const Path = "/fund-requests/weekly"

// kampala is the page's local day (Uganda keeps no summer time).
var kampala = homecountry.Zone()

// Service builds the page.
type Service struct {
	db  schooldirectory.Querier
	now func() time.Time
	// ownerButtons draws the owner's Send for Approval, Self Fund, No
	// Advance and Fund Received, which only Go's drawers save (Django absent).
	ownerButtons bool
}

// WithOwnerButtons draws the owner's buttons, as drawers at each save's path.
func (s *Service) WithOwnerButtons(on bool) *Service {
	s.ownerButtons = on
	return s
}

// NewService is the page over db.
func NewService(db schooldirectory.Querier, now func() time.Time) *Service {
	return &Service{db: db, now: now}
}

// errPassOn is a request the existing page answers.
var errPassOn = errors.New("weeklyrequest: handed on")

// The query keys the week reads; any other is handed on.
var known = map[string]bool{"fy": true, "quarter": true, "month": true, "week": true, "district": true,
	"staff": true, "status": true, "request_type": true, "period_tab": true, "budget_scope": true}

// ask is the request as the page reads it.
type ask struct {
	fy, quarter, monthName, week, district, staff, status, requestType string
	everyone                                                           bool
	query                                                              url.Values
}

func day(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }

func monday(d time.Time) time.Time { return d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7)) }

// pageFY is _page_fy: the year asked, else the year of the named week's
// Monday, else the running year.
func pageFY(query url.Values, today time.Time) (string, error) {
	if fy := strings.TrimSpace(query.Get("fy")); fy != "" {
		return fy, nil
	}
	if w := strings.TrimSpace(query.Get("week")); w != "" {
		d, err := time.Parse(time.DateOnly, w)
		if err != nil {
			return "", errPassOn
		}
		return schooldirectory.OperationalFY(monday(d)), nil
	}
	return schooldirectory.OperationalFY(today), nil
}

func readAsk(query url.Values, today time.Time) (ask, error) {
	for key, values := range query {
		if !known[key] || len(values) != 1 {
			return ask{}, errPassOn
		}
	}
	if tab := strings.ToLower(strings.TrimSpace(query.Get("period_tab"))); tab != "" && tab != "week" {
		// The Month, Quarter and Annual horizons, and a tab the page does not
		// know (which it reads as the week: handed on rather than guessed).
		return ask{}, errPassOn
	}
	fy, err := pageFY(query, today)
	if err != nil {
		return ask{}, err
	}
	if n, err := strconv.Atoi(fy); err != nil || n < 1000 || n > 9999 {
		return ask{}, errPassOn
	}
	a := ask{
		fy:          fy,
		quarter:     strings.TrimSpace(query.Get("quarter")),
		monthName:   strings.TrimSpace(query.Get("month")),
		week:        strings.TrimSpace(query.Get("week")),
		district:    strings.TrimSpace(query.Get("district")),
		staff:       strings.TrimSpace(query.Get("staff")),
		status:      strings.TrimSpace(query.Get("status")),
		requestType: strings.TrimSpace(query.Get("request_type")),
		query:       query,
	}
	if a.quarter != "" && !in([]string{"Q1", "Q2", "Q3", "Q4"}, a.quarter) {
		return ask{}, errPassOn
	}
	if a.staff == rules.EveryoneStaff {
		a.staff, a.everyone = "", true
	}
	return a, nil
}

// requestPath is one request's page (weekly_fund_request_detail_view).
var requestPath = regexp.MustCompile(`^/fund-requests/weekly/([A-Za-z0-9_-]{1,40})/?$`)

// Build answers /fund-requests/weekly and one request's page; every other
// path is not its own.
func (s *Service) Build(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	if m := requestPath.FindStringSubmatch(path); m != nil {
		return s.requestPage(ctx, p, m[1])
	}
	if path != Path {
		return nil, false, nil
	}
	r, ok := rules.Roles[p.ActiveRole]
	if !ok {
		return nil, false, nil
	}
	if !r.Page {
		return nil, true, pagegate.ErrNotAvailable
	}
	if p.InActingAppointment {
		return nil, false, nil
	}
	if tab := query.Get("period_tab"); pagegate.DjangoAbsent(ctx) && in([]string{"month", "quarter", "fy"}, tab) {
		// The longer horizons are the Budget's (_budget_redirect).
		to := maps.Clone(query)
		to.Set("period", tab)
		return &screensv1.GetPageResponse{Redirect: "/budget?" + to.Encode()}, true, nil
	}
	strip, err := stripOf(r.Strip)
	if err != nil {
		return nil, true, err
	}
	now := s.now()
	query = pagegate.OnlyKnown(ctx, query, func(key string) bool { return known[key] })
	a, err := readAsk(query, now.In(kampala))
	if err != nil {
		return nil, false, nil
	}
	out, err := s.build(ctx, p, r, a, now)
	if errors.Is(err, errPassOn) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	if strip != nil {
		// partials/_section_nav.html: the sidebar entry's other pages, read
		// by the feed before the page's own parts.
		out.Blocks = append([]*screensv1.PageBlock{strip}, out.Blocks...)
	}
	return out, true, nil
}

// requestPage is weekly_fund_request_detail_view: the request read as
// get_weekly_request reads it (the reader's own; a supervisee's; any in a
// country reader's country), then the page for its week and person.
func (s *Service) requestPage(ctx context.Context, p auth.Principal, id string) (*screensv1.GetPageResponse, bool, error) {
	r, ok := rules.Roles[p.ActiveRole]
	if !ok {
		return nil, false, nil
	}
	if !r.Page {
		return nil, true, pagegate.ErrNotAvailable
	}
	if p.InActingAppointment {
		return nil, false, nil
	}
	var owner, fy string
	var week time.Time
	err := s.db.QueryRow(ctx, `SELECT COALESCE(responsible_user, ''), COALESCE(fy, ''), week_start_date FROM weekly_fund_request
WHERE id = $1`, id).Scan(&owner, &fy, &week)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, true, pagegate.ErrNotAvailable
	}
	if err != nil {
		return nil, true, fmt.Errorf("weeklyrequest: reading the request: %w", err)
	}
	sc, err := schooldirectory.ResolveScope(ctx, s.db, p, s.now())
	if err != nil {
		return nil, true, fmt.Errorf("weeklyrequest: the reader's scope: %w", err)
	}
	var allowed bool
	switch {
	case owner == p.UserID:
		allowed = true
	case !sc.CountryScope:
		err = s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM staff_profile WHERE id = ANY($1) AND user_id = $2)`,
			sc.SupervisedStaffIDs, owner).Scan(&allowed)
	case p.Country.ID == "":
		allowed = true
	default:
		err = s.db.QueryRow(ctx, `SELECT $2 = ANY(ARRAY`+country.UsersIn("$1")+`)`, p.Country.ID, owner).Scan(&allowed)
	}
	if err != nil {
		return nil, true, fmt.Errorf("weeklyrequest: reading the reader's reach: %w", err)
	}
	if !allowed {
		return nil, true, pagegate.ErrNotAvailable
	}
	target := "/fund-requests/weekly?fy=" + url.QueryEscape(fy) + "&week=" + url.QueryEscape(week.Format(time.DateOnly)) +
		"&staff=" + url.QueryEscape(owner) + "&period_tab=week"
	return &screensv1.GetPageResponse{Redirect: target}, true, nil
}

// stripOf is the role's workspace strip (apps.core.navigation WORKSPACES)
// as the feed reads it, or nil for a role with none.
func stripOf(raw json.RawMessage) (*screensv1.PageBlock, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var st struct {
		Label   string `json:"label"`
		Scrolls bool   `json:"scrolls"`
		Tabs    []struct {
			Label, Href string
			Active      bool
		} `json:"tabs"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("weeklyrequest: reading the role's strip: %w", err)
	}
	tabs := &screensv1.PageLinkTabs{Label: st.Label, Scrolls: st.Scrolls}
	for _, t := range st.Tabs {
		tabs.Tabs = append(tabs.Tabs, &screensv1.PageLinkTab{Label: t.Label, Href: t.Href, Active: t.Active})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: tabs}}, nil
}

// scope is _scoped_base_querysets for one year: whose requests, cost lines
// and activities the page reads, and the staff it is pinned to.
type scope struct {
	fy         string
	country    bool
	owners     []string // the requests' and lines' responsible users; nil is anyone
	actors     []string // the activities' responsible staff ids; nil is anyone
	supervised []string // supervised_user_ids
	staff      string   // the staff filter after pinning
	// countryID and countryIDs keep a country reader to the request's
	// country (docs/migration/80, §19); nil is every country.
	countryID  any
	countryIDs []string
}

func (s *Service) scopeFor(ctx context.Context, p auth.Principal, sc schooldirectory.Scope, a ask, fy string) (scope, error) {
	out := scope{fy: fy, country: sc.CountryScope}
	if sc.CountryScope && p.Country != nil {
		// The Admin and the regional roles read the country they work in, so
		// money is never summed across countries.
		out.countryID, out.countryIDs = p.Country.ID, []string{p.Country.ID}
	}
	if !sc.CountryScope {
		me := p.UserID
		if me == "" {
			me = "__none__"
		}
		out.owners = []string{me}
		if len(sc.SupervisedStaffIDs) > 0 {
			users, err := strs(ctx, s.db, `SELECT user_id FROM staff_profile WHERE id = ANY($1) AND deleted_at IS NULL AND user_id IS NOT NULL`, sc.SupervisedStaffIDs)
			if err != nil {
				return out, err
			}
			out.supervised = users
			out.owners = append(out.owners, users...)
		}
		identities := []string{}
		for _, id := range []string{p.UserID, sc.StaffID} {
			if id != "" {
				identities = append(identities, id)
			}
		}
		if len(identities) == 0 {
			identities = []string{"__none__"}
		}
		out.actors = append(append(identities, out.supervised...), sc.SupervisedStaffIDs...)
	} else {
		users, err := strs(ctx, s.db, `SELECT DISTINCT responsible_user FROM weekly_fund_request
WHERE fy = $1 AND responsible_user IS NOT NULL AND responsible_user <> $2`, fy, p.UserID)
		if err != nil {
			return out, err
		}
		out.supervised = users
	}
	out.staff = a.staff
	if out.staff == "" && len(out.supervised) > 0 && !(a.everyone && sc.CountryScope) {
		out.staff = p.UserID
	}
	return out, nil
}

func strs(ctx context.Context, db schooldirectory.Querier, sql string, args ...any) ([]string, error) {
	rows, err := db.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("weeklyrequest: reading ids: %w", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("weeklyrequest: reading ids: %w", err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
