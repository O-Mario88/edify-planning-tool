// Package regional is the region's side of the platform: what the Regional
// Vice President reads and asks for, and the workspace of each of the seven
// positions that report to them (docs/migration/192-rvp-direct-reports.md).
//
// One page serves both: the RVP reads /regional/edtech over the region, and
// the Regional Education Technology Lead works on the same page. Who opens
// what, and over which countries, is orgstructure.Resolve's answer on every
// request. Figures are the existing records'; nothing is counted here that
// another page counts differently.
package regional

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	_ "time/tzdata" // days are Kampala's wherever the gateway runs

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/frontdoor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/tablepager"
)

// Root is where the regional pages live.
const Root = "/regional"

var zone = func() *time.Location {
	z, err := time.LoadLocation(homecountry.ZoneName)
	if err != nil {
		panic("regional: " + err.Error())
	}
	return z
}()

// Service answers the regional pages from the existing database and the
// regional organization's schema.
type Service struct {
	db   schooldirectory.Querier
	now  func() time.Time
	memo *memo
	// Elsewhere says whether a country, by its code, keeps its records in a
	// copy of its own: its figures are not in this database, so they are
	// left blank and never drawn as zero. Nil where one database holds every
	// country.
	Elsewhere func(code string) bool
	// LoansAbroad reads what those countries sent about their loans, by code.
	LoansAbroad func(context.Context) (map[string]Abroad, error)
	// Waiting is what a reader's To-Do holds for their own decision. Nil
	// leaves Home with the warnings alone.
	Waiting func(context.Context, auth.Principal) ([]Matter, error)
	// TechnologyAbroad reads what they sent about education technology.
	TechnologyAbroad func(context.Context) (map[string]Abroad, error)
}

// Abroad is what a country kept in its own copy sent about its loans or its
// education technology, or why it sent nothing.
type Abroad struct {
	Lending            *frontdoor.Lending
	EdTech             *frontdoor.EdTech
	Currency, Standing string
}

func (s *Service) elsewhere(c orgstructure.Country) bool {
	return s.Elsewhere != nil && s.Elsewhere(c.Code)
}

const (
	ownCopy  = "Kept in its own copy"
	ownWords = " keeps its records in its own copy of the app, so they are not held here. A blank here is not a zero."
)

// blank is a country's line with nothing held here: its name, why, and a dash
// under every other heading.
func blank(first *screensv1.PageCell, columns int) *screensv1.PageRow {
	r := row(first, cell(ownCopy))
	for len(r.Cells) < columns {
		r.Cells = append(r.Cells, cell("—"))
	}
	return r
}

// NewService is the pages over db.
func NewService(db schooldirectory.Querier, now func() time.Time) *Service {
	return &Service{db: db, now: now, memo: &memo{}}
}

func (s *Service) today() time.Time {
	y, m, d := s.now().In(zone).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// view is one reading: who, the region they read, the countries they may
// read there for the page's permission, and what they filtered to.
type view struct {
	*orgstructure.Access
	ctx    context.Context
	s      *Service
	path   string
	query  url.Values
	region orgstructure.Region
	// regions are those this page opens in for the reader.
	regions []orgstructure.Region
	// allowed are the countries the permission covers; countries those
	// chosen among them.
	allowed, countries []orgstructure.Country
	country            string
	fy                 string
	today              time.Time
}

func (v *view) ids() []string { return orgstructure.IDs(v.countries) }

// leads is whether the reader is the region's RVP.
func (v *view) leads() bool { return v.Leads(v.region.ID) }

func (v *view) may(permission string) bool { return v.May(v.region.ID, permission) }

// page is one regional page.
type page struct {
	permission string
	// anyone opens the page to every position holder too: their own
	// workspace, tasks and targets.
	anyone bool
	build  func(*view, []string) (*screensv1.GetPageResponse, error)
}

// pages are set in init: a page's builder reads the list for the reports.
var pages map[string]page

func init() {
	pages = map[string]page{
		"direct-reports":          {permission: orgstructure.DirectReports, build: (*view).directReports},
		"countries":               {permission: orgstructure.Countries, build: (*view).countryPages},
		"priorities":              {permission: orgstructure.Priorities, anyone: true, build: (*view).priorities},
		"work-plan":               {permission: orgstructure.WorkPlan, build: (*view).workPlan},
		"performance":             {permission: orgstructure.Performance, build: (*view).performancePage},
		"programs":                {permission: orgstructure.Programs, build: (*view).programs},
		"hr":                      {permission: orgstructure.HumanResources, build: (*view).humanResources},
		"business-transformation": {permission: orgstructure.Business, build: (*view).business},
		"edtech":                  {permission: orgstructure.EdTech, build: (*view).edtech},
		"online-training":         {permission: orgstructure.OnlineTraining, build: (*view).onlineTraining},
		"budget":                  {permission: orgstructure.Budget, build: (*view).budget},
		"reports":                 {permission: orgstructure.Reports, build: (*view).reports},
		"structure":               {permission: orgstructure.StructureView, build: (*view).structure},
		"tasks":                   {anyone: true, build: (*view).tasks},
		"warnings":                {permission: orgstructure.DirectReports, build: (*view).warnings},
		"impact":                  {permission: orgstructure.Countries, build: (*view).impact},
		"numbers":                 {permission: orgstructure.Countries, build: (*view).numbersPage},
		"briefings":               {anyone: true, build: (*view).briefings},
		"workspace":               {anyone: true, build: (*view).workspace},
	}
}

// Build answers /regional/…; every other path is another page's.
func (s *Service) Build(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	rest, ours := strings.CutPrefix(strings.TrimSuffix(path, "/"), Root+"/")
	if !ours {
		return nil, false, nil
	}
	parts := strings.Split(rest, "/")
	pg, known := pages[parts[0]]
	if !known {
		return nil, true, pagegate.ErrNotAvailable
	}
	v, err := s.open(ctx, p, pg, path, query)
	if err != nil {
		return nil, true, err
	}
	out, err := pg.build(v, parts[1:])
	if err != nil {
		return nil, true, err
	}
	if more := v.further(); more != nil && len(parts) == 1 {
		out.Blocks = append(out.Blocks, more)
	}
	if out.WebPath == "" {
		out.WebPath = strings.TrimSuffix(path, "/")
	}
	return out, true, nil
}

// open is a reader's view of a page, or the refusal.
func (s *Service) open(ctx context.Context, p auth.Principal, pg page, path string, query url.Values) (*view, error) {
	today := s.today()
	access, err := orgstructure.Resolve(ctx, s.db, p, today)
	if err != nil {
		return nil, err
	}
	v := &view{Access: access, ctx: ctx, s: s, path: strings.TrimSuffix(path, "/"), query: query, today: today}
	switch {
	case pg.anyone:
		for _, r := range access.Structure.Regions {
			if _, held := access.Position(r.ID); held || pg.permission != "" && access.May(r.ID, pg.permission) {
				v.regions = append(v.regions, r)
			}
		}
	case pg.permission == orgstructure.StructureView && access.Admin:
		// The administrator's page opens before any region exists.
		v.regions = access.Structure.Regions
	default:
		v.regions = access.Regions(pg.permission)
	}
	if len(v.regions) == 0 && !(pg.permission == orgstructure.StructureView && access.Admin) {
		return nil, pagegate.ErrNotAvailable
	}
	if len(v.regions) > 0 {
		v.region = v.regions[0]
	}
	for _, r := range v.regions {
		if r.ID == query.Get("region") {
			v.region = r
		}
	}
	switch at, held := access.Position(v.region.ID); {
	case pg.anyone && held:
		v.allowed = at.Countries
	case pg.permission == orgstructure.StructureView:
		v.allowed = v.region.Countries
	default:
		v.allowed = access.Countries(v.region.ID, pg.permission)
	}
	v.countries = v.allowed
	if code := strings.ToUpper(query.Get("country")); code != "" {
		i := slices.IndexFunc(v.allowed, func(c orgstructure.Country) bool { return c.Code == code })
		if i < 0 {
			// Never the whole region in place of a country refused.
			return nil, pagegate.ErrNotAvailable
		}
		v.country, v.countries = code, v.allowed[i:i+1]
	}
	v.fy = strings.TrimSpace(query.Get("fy"))
	if !slices.Contains(schooldirectory.FYOptions(s.now()), v.fy) {
		v.fy = schooldirectory.OperationalFY(s.now())
	}
	return v, nil
}

// at is a regional page's address, keeping the year, region and country.
func (v *view) at(path string, more ...string) string {
	q := url.Values{}
	if v.fy != schooldirectory.OperationalFY(v.s.now()) {
		q.Set("fy", v.fy)
	}
	if len(v.regions) > 1 {
		q.Set("region", v.region.ID)
	}
	if v.country != "" {
		q.Set("country", v.country)
	}
	if part := v.query.Get("part"); part != "" && path == v.path {
		q.Set("part", part)
	}
	for i := 0; i+1 < len(more); i += 2 {
		q.Set(more[i], more[i+1])
	}
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

// filters are the year, the region when there are several and the country.
func (v *view) filters(country bool, more ...*screensv1.PageFilter) *screensv1.PageBlock {
	f := &screensv1.PageFilters{Hidden: map[string]string{}}
	for _, k := range []string{"tab", "part"} {
		if x := v.query.Get(k); x != "" {
			f.Hidden[k] = x // the tab stays when a filter changes
		}
	}
	year := &screensv1.PageFilter{Name: "fy", Label: "Fiscal year", Value: v.fy}
	for _, y := range schooldirectory.FYOptions(v.s.now()) {
		year.Options = append(year.Options, &screensv1.PageFilterOption{Value: y, Label: "FY" + y})
	}
	f.Filters = append(f.Filters, year)
	if len(v.regions) > 1 {
		r := &screensv1.PageFilter{Name: "region", Label: "Region", Value: v.region.ID}
		for _, x := range v.regions {
			r.Options = append(r.Options, &screensv1.PageFilterOption{Value: x.ID, Label: x.Name})
		}
		f.Filters = append(f.Filters, r)
	}
	if country && len(v.allowed) > 0 {
		c := &screensv1.PageFilter{Name: "country", Label: "Country", Value: v.country, Options: []*screensv1.PageFilterOption{{Label: "Every country"}}}
		for _, x := range v.allowed {
			c.Options = append(c.Options, &screensv1.PageFilterOption{Value: x.Code, Label: x.Name})
		}
		f.Filters = append(f.Filters, c)
	}
	f.Filters = append(f.Filters, more...)
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Filters{Filters: f}}
}

// part is one tab of a page that answers several questions.
type part struct {
	key, label string
	blocks     []*screensv1.PageBlock
}

// parts are a page's tabs and the open one's blocks. A download takes every
// tab's tables.
func (v *view) parts(list ...part) []*screensv1.PageBlock {
	if v.query.Get(wholeTables) != "" {
		out := []*screensv1.PageBlock{}
		for _, p := range list {
			out = append(out, p.blocks...)
		}
		return out
	}
	open := max(0, slices.IndexFunc(list, func(p part) bool { return p.key == v.query.Get("part") }))
	links := &screensv1.PageLinkTabs{Scrolls: true}
	for i, p := range list {
		links.Tabs = append(links.Tabs, &screensv1.PageLinkTab{Label: p.label, Href: v.at(v.path, "part", p.key), Active: i == open})
	}
	return append([]*screensv1.PageBlock{{Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: links}}}, list[open].blocks...)
}

func (v *view) header(title, description string, actions ...*screensv1.PageAction) *screensv1.PageHeader {
	return &screensv1.PageHeader{Eyebrow: v.region.Name, Title: title, Description: description, Actions: actions}
}

func (v *view) answer(h *screensv1.PageHeader, blocks ...*screensv1.PageBlock) *screensv1.GetPageResponse {
	kept := []*screensv1.PageBlock{}
	for _, b := range blocks {
		if b != nil {
			kept = append(kept, b)
		}
	}
	if len(v.allowed) == 0 {
		kept = append([]*screensv1.PageBlock{note("No country is in this region for you yet. An administrator adds countries in Organization Structure.")}, kept...)
	}
	return &screensv1.GetPageResponse{Header: h, Blocks: kept}
}

// The blocks' drawings.

func note(text string) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Empty{Empty: text}}
}

func strip(title string, metrics ...*screensv1.PageMetric) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Strip{Strip: &screensv1.PageStrip{Title: title, Metrics: metrics}}}
}

func metric(label, value, helper, href string) *screensv1.PageMetric {
	return &screensv1.PageMetric{Label: label, Value: value, Helper: helper, Href: href}
}

func col(label string) *screensv1.PageColumn { return &screensv1.PageColumn{Label: label} }

func num(label string) *screensv1.PageColumn {
	return &screensv1.PageColumn{Label: label, Numeric: true}
}

func cell(text string) *screensv1.PageCell { return &screensv1.PageCell{Text: text} }

func link(text, href string) *screensv1.PageCell {
	return &screensv1.PageCell{Text: text, Href: href, Strong: true}
}

func badge(text, tone string) *screensv1.PageCell {
	return &screensv1.PageCell{Text: text, Tone: tone, Badge: true}
}

func row(cells ...*screensv1.PageCell) *screensv1.PageRow { return &screensv1.PageRow{Cells: cells} }

func table(title, none string, columns []*screensv1.PageColumn, rows []*screensv1.PageRow) *screensv1.PageBlock {
	columns = actionsApart(columns, rows)
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: &screensv1.PageTable{Title: title, Columns: columns, Rows: rows, EmptyMessage: none}}}
}

const actionsColumn = "Actions"

// actionsApart gives the rows' controls a column of their own: a cell that
// holds controls is drawn without its words.
func actionsApart(columns []*screensv1.PageColumn, rows []*screensv1.PageRow) []*screensv1.PageColumn {
	acts := func(r *screensv1.PageRow) bool {
		return len(r.Cells) == len(columns) && len(r.Cells) > 0 && len(r.Cells[len(r.Cells)-1].Actions) > 0
	}
	if !slices.ContainsFunc(rows, acts) {
		return columns
	}
	for _, r := range rows {
		own := &screensv1.PageCell{}
		if acts(r) {
			last := r.Cells[len(r.Cells)-1]
			own.Actions, last.Actions = last.Actions, nil
		}
		r.Cells = append(r.Cells, own)
	}
	return append(slices.Clone(columns), num(actionsColumn))
}

const pageSize = 25

// paged is a table a page at a time.
func paged(title, none string, columns []*screensv1.PageColumn, rows []*screensv1.PageRow, query url.Values, param string) *screensv1.PageBlock {
	return pagedBy(title, none, columns, len(rows), func(i int) *screensv1.PageRow { return rows[i] }, query, param)
}

// pagedBy makes only the rows of the page shown: a country's activities are
// too many to draw for the sake of twenty-five.
func pagedBy(title, none string, columns []*screensv1.PageColumn, n int, row func(int) *screensv1.PageRow, query url.Values, param string) *screensv1.PageBlock {
	start, end := 0, n
	var pager *screensv1.PagePager
	whole := query.Has(wholeTables)
	if !whole {
		shown := tablepager.Paginate(n, pageSize, query, param)
		start, end, pager = shown.Start, shown.End, shown.Pager
	}
	rows := make([]*screensv1.PageRow, 0, end-start)
	for i := start; i < end; i++ {
		rows = append(rows, row(i))
	}
	b := table(title, none, columns, rows)
	if !whole {
		b.GetTable().Pager, b.GetTable().Count = pager, strconv.Itoa(n)
	}
	return b
}

func bars(title, subtitle string, categories []string, series ...*screensv1.PageSeries) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Chart{Chart: &screensv1.PageChart{Title: title, Subtitle: subtitle, Categories: categories, Series: series}}}
}

func series(name string, values []float64) *screensv1.PageSeries {
	return &screensv1.PageSeries{Name: name, Values: values}
}

const none = "—"

func count(n int) string { return desk.Thousands(int64(n)) }

func big(n int64) string { return desk.Thousands(n) }

// percent is a share to one place; — when there was nothing to divide by.
func percent(v *float64) string {
	if v == nil {
		return none
	}
	s := strconv.FormatFloat(math.Round(*v*10)/10, 'f', 1, 64)
	return strings.TrimSuffix(s, ".0") + "%"
}

func decimal(v *float64) string {
	if v == nil {
		return none
	}
	return strconv.FormatFloat(*v, 'f', 1, 64)
}

func money(currency string, n int64) string {
	if currency == "" {
		return desk.Thousands(n)
	}
	return currency + " " + desk.Thousands(n)
}

// withPart is what was done, with its part of the plan: "742 (91.6%)".
func withPart(done, planned int) string {
	if planned <= 0 {
		return big(int64(done))
	}
	return big(int64(done)) + " (" + percent(share(done, planned)) + ")"
}

// reachedCell is withPart, coloured by how much of the plan it is.
func reachedCell(done, planned int) *screensv1.PageCell {
	return &screensv1.PageCell{Text: withPart(done, planned), Tone: tone(share(done, planned))}
}

func of(n, total int) string { return fmt.Sprintf("%s of %s", count(n), count(total)) }

func when(t *time.Time) string {
	if t == nil {
		return none
	}
	return t.In(zone).Format("2 Jan 2006")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return count(n) + " " + many
}
