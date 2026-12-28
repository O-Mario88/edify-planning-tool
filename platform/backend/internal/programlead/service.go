package programlead

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/extrawork"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/navigation"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Service answers the Regional Program Lead's pages and makes their saves.
type Service struct {
	db    schooldirectory.Querier
	now   func() time.Time
	Files desk.Files
	// Work moves a follow-up through the one task engine; a reader of the
	// pages has none.
	Work *extrawork.Service
	// region is the region's own pages, whose figures these share.
	region *regional.Service
	memo   *memo
	// Engine recommends what to do; without one nothing new is recommended
	// and every page still opens.
	Engine Engine
	// Others gives the totals of the countries kept in copies of their own;
	// nil where this copy holds every country.
	Others Others
}

// NewService is the pages over db.
func NewService(db schooldirectory.Querier, now func() time.Time, region *regional.Service) *Service {
	return &Service{db: db, now: now, region: region, memo: &memo{}}
}

// Saving is the same service with what a save needs, sharing its readings:
// a save that changes the figures shows on the next page opened.
func (s *Service) Saving(files desk.Files, work *extrawork.Service, engine Engine) *Service {
	x := *s
	x.Files, x.Work, x.Engine = files, work, engine
	return &x
}

// Routes are the saves.
func (s *Service) Routes() []desk.Route {
	out := []desk.Route{}
	for _, a := range slices.Concat(followForms(), ruleForms(), qualityForms(), reviewForms(), peopleForms(), practiceForms(), reportForms(), adviceForms(), performanceForms()) {
		out = append(out, s.route(a))
	}
	return out
}

// view is one reading of a page.
type view struct {
	*reader
	ctx   context.Context
	s     *Service
	path  string
	query url.Values
	now   time.Time
	// allowed are the countries the page may cover, countries those chosen.
	allowed, countries []place
	// away are the chosen countries whose records are in another copy.
	away             []away
	country, tab, fy string
	sieve            *sieve
}

type page struct {
	// reads admits a country to the page; opens is a page that opens
	// without one.
	reads func(*reader, string) bool
	opens func(*reader) bool
	tabs  [][2]string
	// totals is a page that also shows the totals of countries kept
	// elsewhere; the others list records, which are only here.
	totals bool
	build  func(*view, []string) (*screensv1.GetPageResponse, error)
}

var pages map[string]page

func init() {
	// A country's own program staff read what is shared with them.
	shared := func(r *reader, country string) bool {
		return r.reviewsWork(country) || r.works(country, roleLead, roleCCEO)
	}
	signedIn := func(r *reader) bool { return r.p.UserID != "" && !r.p.InActingAppointment } // The page itself decides.
	pages = map[string]page{
		"figures":     {reads: (*reader).watches, totals: true, build: (*view).figures},
		"gaps":        {reads: (*reader).watches, build: (*view).gapPage},
		"records":     {reads: (*reader).watches, build: (*view).record},
		"oversight":   {reads: (*reader).watches, tabs: oversightTabs, build: (*view).oversight},
		"quality":     {reads: (*reader).reviewsWork, tabs: qualityTabs, build: (*view).quality},
		"reviews":     {reads: (*reader).reviewsWork, build: (*view).reviews},
		"people":      {opens: signedIn, reads: func(r *reader, c string) bool { return shared(r, c) || r.employs(c) }, tabs: peopleTabs, build: (*view).peoples},
		"practices":   {reads: shared, build: (*view).practices},
		"reports":     {reads: (*reader).reviewsWork, build: (*view).reports},
		"advice":      {reads: (*reader).reviewsWork, build: (*view).advices},
		"performance": {reads: (*reader).judges, build: (*view).performance},
		"follow-ups":  {opens: signedIn, reads: (*reader).watches, build: (*view).followUps},
	}
}

// Build answers /regional/program/…; every other path is another page's.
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
	v, err := s.view(ctx, p, pg, path, query)
	if err != nil {
		return nil, true, err
	}
	if len(v.countries) == 0 && len(v.away) > 0 {
		return v.keptAway(), true, nil
	}
	out, err := pg.build(v, parts[1:])
	if err != nil {
		return nil, true, err
	}
	if out.WebPath == "" {
		out.WebPath = v.path
	}
	if len(parts) == 1 {
		for _, t := range pg.tabs {
			out.Tabs = append(out.Tabs, &screensv1.PageTab{Key: t[0], Label: t[1], Active: t[0] == v.tab})
		}
	}
	return out, true, nil
}

func (s *Service) view(ctx context.Context, p auth.Principal, pg page, path string, query url.Values) (*view, error) {
	r, err := s.open(ctx, s.db, p)
	if err != nil {
		return nil, err
	}
	v := &view{reader: r, ctx: ctx, s: s, path: strings.TrimSuffix(path, "/"), query: query, now: s.now(), sieve: chosen(query)}
	if p.InActingAppointment {
		return nil, pagegate.ErrNotAvailable
	}
	if pg.reads != nil {
		wide := *r
		wide.elsewhere = nil
		v.allowed = wide.places(func(c string) bool { return pg.reads(&wide, c) })
	}
	if len(v.allowed) == 0 && (pg.opens == nil || !pg.opens(r)) {
		return nil, pagegate.ErrNotAvailable
	}
	v.countries = v.allowed
	if code := strings.ToUpper(query.Get("country")); code != "" && len(v.allowed) > 0 {
		i := slices.IndexFunc(v.allowed, func(x place) bool { return x.Code == code })
		if i < 0 {
			return nil, pagegate.ErrNotAvailable
		}
		v.country, v.countries = code, v.allowed[i:i+1]
	}
	if !pg.totals {
		for _, x := range v.countries {
			if s.elsewhere(x) {
				v.away = append(v.away, away{at: x})
			}
		}
		if v.countries = s.here(v.countries); len(v.countries) > 0 || v.country == "" {
			v.allowed = s.here(v.allowed)
		}
	}
	v.fy = strings.TrimSpace(query.Get("fy"))
	if !slices.Contains(schooldirectory.FYOptions(v.now), v.fy) {
		v.fy = schooldirectory.OperationalFY(v.now)
	}
	if len(pg.tabs) > 0 {
		v.tab = pg.tabs[0][0]
		for _, t := range pg.tabs {
			if t[0] == query.Get("tab") {
				v.tab = t[0]
			}
		}
	}
	return v, nil
}

// may is whether the reader passes a test in any country chosen.
func (v *view) may(test func(string) bool) bool {
	return slices.ContainsFunc(v.countries, func(p place) bool { return test(p.ID) })
}

// carried are the choices a link keeps, so that a figure and the page behind
// it are of the same records.
var carried = []string{"fy", "country", "quarter", "month", "week", "from", "to", "sub_region", "district", "lead", "owner", "cluster", "kind", "department", "intervention", "priority", "course", "project", "partner"}

// at is an address of these pages with every choice kept.
func (v *view) at(path string, more ...string) string {
	q := url.Values{}
	for _, k := range carried {
		if x := v.query.Get(k); x != "" {
			q.Set(k, x)
		}
	}
	for i := 0; i+1 < len(more); i += 2 {
		if more[i+1] == "" {
			q.Del(more[i])
			continue
		}
		q.Set(more[i], more[i+1])
	}
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

func (v *view) header(title, description string, actions ...*screensv1.PageAction) *screensv1.PageHeader {
	where := []string{}
	for _, p := range v.countries {
		if !slices.Contains(where, p.Region.Name) {
			where = append(where, p.Region.Name)
		}
	}
	return &screensv1.PageHeader{Eyebrow: strings.Join(where, ", "), Title: title, Description: description, Actions: actions}
}

func answer(h *screensv1.PageHeader, blocks ...*screensv1.PageBlock) *screensv1.GetPageResponse {
	return &screensv1.GetPageResponse{Header: h, Blocks: slices.DeleteFunc(blocks, func(b *screensv1.PageBlock) bool { return b == nil })}
}

func panel(title, subtitle string, items ...*screensv1.PagePanelItem) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: title, Subtitle: subtitle, Items: items}}}
}

func words(text string) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Text{Text: text}}
}

func heading(text string) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Heading{Heading: text}}
}

// said is a heading and its words; nothing when there are none.
func said(title, text string) []*screensv1.PagePanelItem {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return []*screensv1.PagePanelItem{heading(title), words(text)}
}

func factsOf(list ...string) *screensv1.PageFacts {
	f := &screensv1.PageFacts{}
	for i := 0; i+1 < len(list); i += 2 {
		f.Facts = append(f.Facts, &screensv1.PageFact{Label: list[i], Value: regional.OrNone(list[i+1])})
	}
	return f
}

func factBlock(list ...string) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Facts{Facts: factsOf(list...)}}
}

func factItem(list ...string) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Fields{Fields: factsOf(list...)}}
}

func pick(name, label, all, value string, options desk.Choices) *screensv1.PageFilter {
	f := &screensv1.PageFilter{Name: name, Label: label, Options: []*screensv1.PageFilterOption{{Label: all}}}
	for _, x := range options {
		f.Options = append(f.Options, &screensv1.PageFilterOption{Value: x[0], Label: x[1]})
	}
	if options.Has(value) {
		f.Value = value
	}
	return f
}

// filters is a page's own short row: the year, the country and more.
func (v *view) filters(more ...*screensv1.PageFilter) *screensv1.PageBlock {
	f := &screensv1.PageFilters{}
	if v.tab != "" {
		f.Hidden = map[string]string{"tab": v.tab}
	}
	year := &screensv1.PageFilter{Name: "fy", Label: "Fiscal year", Value: v.fy}
	for _, y := range schooldirectory.FYOptions(v.now) {
		year.Options = append(year.Options, &screensv1.PageFilterOption{Value: y, Label: "FY" + y})
	}
	f.Filters = append(f.Filters, year)
	if len(v.allowed) > 1 {
		list := desk.Choices{}
		for _, x := range v.allowed {
			list = append(list, [2]string{x.Code, x.Name})
		}
		f.Filters = append(f.Filters, pick("country", "Country", "Every country", v.country, list))
	}
	f.Filters = append(f.Filters, more...)
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Filters{Filters: f}}
}

// menu is the pages in the Regional Program Lead's menu. What the shared
// pages already hold (Direct Reports, Budget Oversight, To-Do) is not
// repeated here.
var menu = []struct{ page, label, icon string }{
	{"oversight", "Program Oversight", "team_planning_oversight"},
	{"reviews", "Country Reviews", "performance_reviews"},
	{"quality", "Quality Assurance", "quality_checks"},
	{"people", "Coaching and Development", "team_coaching"},
	{"practices", "Good Practices", "recognition"},
	{"reports", "Program Reports", "reports"},
	{"follow-ups", "Follow-ups", "my_actions"},
}

// Folded are the pages the Regional Program Lead's menu leaves out because
// one of these pages, or a tab of the dashboard, opens them: the menu stays
// short and nothing is out of reach.
var Folded = []string{
	regional.Root + "/workspace", regional.Root + "/programs", regional.Root + "/business-transformation", regional.Root + "/online-training", regional.Root + "/budget",
	regional.Root + "/reports", regional.Root + "/tasks", "/edtech/workspace", "/edtech/strategy", "/edtech/programs", "/edtech/partners", "/edtech/reviews",
}

// related are the pages kept elsewhere that belong with this one, shown to
// the Regional Program Lead, whose menu does not name them.
func (v *view) related(links ...*screensv1.PageLink) []*screensv1.PageBlock {
	if !v.may(v.leads) {
		return nil
	}
	list := &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: links}}}
	return []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: "Related pages", Items: []*screensv1.PagePanelItem{list}}}}}
}

// touched is whether a page holds something of a person who oversees no
// country: what they were asked, how they are coached, what was shared.
var touched = map[string]string{
	"follow-ups": `SELECT EXISTS (SELECT 1 FROM program_lead.follow_up f JOIN hr_extra_assignment x ON x.id = f.task_id WHERE x.assignee_id = $1 OR x.assigner_id = $1)`,
	"people":     `SELECT EXISTS (SELECT 1 FROM program_lead.need WHERE supervisor_id = $1 OR staff_user_id = $1 AND status <> 'recommended') OR EXISTS (SELECT 1 FROM program_lead.coaching_person WHERE user_id = $1)`,
}

// Menu is what a reader's part in these pages opens, decided as the pages
// decide it.
func (s *Service) Menu(ctx context.Context, p auth.Principal) ([]navigation.Extra, error) {
	if p.InActingAppointment || p.UserID == "" {
		return nil, nil
	}
	r, err := s.open(ctx, s.db, p)
	if err != nil {
		return nil, err
	}
	out := []navigation.Extra{}
	for _, m := range menu {
		pg := pages[m.page]
		shown := r.anywhere(func(c string) bool { return pg.reads(r, c) && (r.reviewsWork(c) || m.page == "practices") })
		if sql := touched[m.page]; sql != "" && !shown {
			if err := s.db.QueryRow(ctx, sql, p.UserID).Scan(&shown); err != nil {
				return nil, fail("reading whether a page holds something of theirs", err)
			}
		}
		if m.page == "practices" && shown && !r.anywhere(r.watches) {
			if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM program_lead.practice WHERE shared = 'countries' AND withdrawn_at IS NULL AND region_id::text = $1)`, r.home.Region.ID).Scan(&shown); err != nil {
				return nil, fail("reading whether a practice is shared", err)
			}
		}
		if shown {
			out = append(out, navigation.Extra{Label: m.label, URL: Root + "/" + m.page, Icon: m.icon, Key: "program_" + m.page})
		}
	}
	return out, nil
}

// collect reads rows into structs, field by field in order.
func collect[T any](ctx context.Context, q orgstructure.Querier, what, sql string, args ...any) ([]T, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fail(what, err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[T])
	if err != nil {
		return nil, fail(what, err)
	}
	return out, nil
}

// pairs reads a list of choices.
func pairs(ctx context.Context, q orgstructure.Querier, what, sql string, args ...any) (desk.Choices, error) {
	type two struct{ ID, Name string }
	list, err := collect[two](ctx, q, what, sql, args...)
	out := desk.Choices{}
	for _, x := range list {
		out = append(out, [2]string{x.ID, x.Name})
	}
	return out, err
}

func whole(n int) string { return strconv.Itoa(n) }
