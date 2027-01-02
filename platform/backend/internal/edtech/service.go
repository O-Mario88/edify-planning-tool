package edtech

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/navigation"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationcenter"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partneroversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Service answers the EdTech pages and makes their saves.
type Service struct {
	db    schooldirectory.Querier
	now   func() time.Time
	Files desk.Files
	// Plans hands schools to partners, and Partners and Notices tell of one
	// taken back; a reader of the pages has none of them.
	Plans    *activities.Service
	Partners *partneroversight.Service
	Notices  *notificationcenter.Writer
	// region counts what the pages show, the same way the region's do.
	region *regional.Service
	// Others gives what the other countries' copies sent last; nil where this
	// copy holds every country.
	Others Others
	// Tasks is a person's whole To-Do list, for the Home.
	Tasks Tasks
}

// NewService is the pages over db; region is the region's own pages, whose
// figures these share.
func NewService(db schooldirectory.Querier, now func() time.Time, region *regional.Service) *Service {
	return &Service{db: db, now: now, region: region}
}

// Routes are the EdTech saves.
func (s *Service) Routes() []desk.Route {
	out := []desk.Route{}
	for _, a := range slices.Concat(planForms(), documentForms(), targetForms(), schoolForms(), partnerForms(), reviewForms(), peopleForms(), settingForms(), programForms(), partnerWorkForms(), deliveryForms(), loanForms(), followForms(), onlineForms(), innovationForms(), exhibitionForms(), askForms()) {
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
	// allowed are the countries the page's figures may cover, countries
	// those chosen among them.
	allowed, countries []place
	country, tab, fy   string
	// part is the section of the tab that an old address asked for.
	part string
	// sold are the countries with a solution approved, as far as asked.
	sold map[string]bool
}

type page struct {
	// reads admits a country to the page's figures; opens is a page that
	// opens without one.
	reads func(*reader, string) bool
	opens func(*reader) bool
	tabs  [][2]string
	// parts are old tabs that are now a part of another, which their address
	// still opens.
	parts map[string]string
	// shows, when set, is whether the reader has a tab.
	shows func(*view, string) bool
	build func(*view, []string) (*screensv1.GetPageResponse, error)
}

var pages map[string]page

func init() {
	watches, trades, meets := (*reader).watches, (*reader).trades, (*reader).meets
	approves := func(r *reader) bool { return len(r.approves) > 0 }
	signedIn := func(r *reader) bool { return r.p.UserID != "" && !r.p.InActingAppointment } // The page itself decides.
	pages = map[string]page{
		"workspace": {reads: (*reader).attends, opens: approves, build: (*view).workspace},
		"strategy":  {reads: watches, tabs: [][2]string{{"strategy", "Strategy"}, {"plans", "Country Plans"}, {"priorities", "Priorities"}, {"milestones", "Milestones"}}, build: (*view).strategy},
		"documents": {reads: watches, opens: approves, build: (*view).document},
		"oversight": {reads: watches, tabs: [][2]string{{"countries", "Countries"}, {"core", "Core Schools"}, {"schools", "Schools"}, {"training", "Training"}, {"results", "Results"}, {"quality", "Data Quality"}}, build: (*view).oversight},
		"content":   {reads: func(r *reader, c string) bool { return r.watches(c) || r.runsOnline(c) }, build: (*view).content},
		"schools":   {reads: watches, opens: signedIn, tabs: schoolTabs, build: (*view).schools},
		"countries": {reads: watches, build: (*view).countriesPage},
		"followups": {reads: meets, opens: signedIn, build: (*view).followups},
		"results":   {reads: watches, build: (*view).resultsPage},
		"quality":   {reads: watches, build: (*view).qualityPage},
		"partners": {reads: func(r *reader, c string) bool { return r.trades(c) || r.lends(c) }, tabs: [][2]string{{plansTab, "Partner Plans"}, {"vendors", "Vendors"}, {"solutions", "Solutions and Agreements"}, {"financing", "Financing"}, {"events", "Events"}},
			parts: map[string]string{"agreements": "solutions", "purchases": "financing", "loans": "financing", "equipment": "financing"},
			// A country's Business Transformation Officer has the money's part.
			shows: func(v *view, tab string) bool {
				if tab == plansTab {
					return slices.ContainsFunc(v.allowed, func(p place) bool { return v.watches(p.ID) })
				}
				return tab == "financing" || v.tradesOnly()
			}, build: (*view).partners},
		"vendors":     {reads: trades, build: (*view).vendor},
		"purchases":   {reads: trades, build: (*view).purchase},
		"loans":       {opens: signedIn, build: (*view).loan},
		"events":      {reads: trades, build: (*view).event},
		"innovations": {opens: signedIn, build: (*view).innovation},
		"reviews":     {reads: meets, opens: func(r *reader) bool { return r.approves[approvesStories] }, tabs: [][2]string{{"reviews", "Country Reviews"}, {"tasks", "Tasks"}, {"stories", "Stories"}}, build: (*view).reviews},
		"stories":     {reads: meets, opens: func(r *reader) bool { return r.approves[approvesStories] }, build: (*view).story},
		"reports":     {reads: func(r *reader, c string) bool { return r.leadsIn(c) || r.vpIn(c) || r.is(c, roleCD) }, tabs: [][2]string{{"due", "Due"}, {"submitted", "Submitted"}}, build: (*view).reports},
		"programs": {reads: (*reader).follows, tabs: programTabs(),
			// The table of every program is for the two regional offices.
			shows: func(v *view, tab string) bool {
				return tab != everyTab || v.may(func(c string) bool { return v.leadsIn(c) || v.vpIn(c) })
			}, build: (*view).programsPage},
		"settings": {opens: func(r *reader) bool { return r.Admin }, build: (*view).settings},
	}
}

// Build answers /edtech/…; every other path is another page's.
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
	out, err := pg.build(v, parts[1:])
	if err != nil {
		return nil, true, err
	}
	if out.WebPath == "" {
		out.WebPath = v.path
	}
	if len(parts) == 1 {
		for _, t := range v.tabsOf(pg) {
			out.Tabs = append(out.Tabs, &screensv1.PageTab{Key: t[0], Label: t[1], Active: t[0] == v.tab})
		}
	}
	return out, true, nil
}

func (s *Service) view(ctx context.Context, p auth.Principal, pg page, path string, query url.Values) (*view, error) {
	r, err := open(ctx, s.db, p, s.region.Today())
	if err != nil {
		return nil, err
	}
	v := &view{reader: r, ctx: ctx, s: s, path: strings.TrimSuffix(path, "/"), query: query, now: s.now()}
	if p.InActingAppointment {
		return nil, pagegate.ErrNotAvailable
	}
	if pg.reads != nil {
		v.allowed = r.places(func(c string) bool { return pg.reads(r, c) })
	}
	if len(v.allowed) == 0 && (pg.opens == nil || !pg.opens(r)) {
		return nil, pagegate.ErrNotAvailable
	}
	v.countries = v.allowed
	if code := strings.ToUpper(query.Get("country")); code != "" && pg.reads != nil {
		i := slices.IndexFunc(v.allowed, func(x place) bool { return x.Code == code })
		if i < 0 {
			return nil, pagegate.ErrNotAvailable
		}
		v.country, v.countries = code, v.allowed[i:i+1]
	}
	v.fy = strings.TrimSpace(query.Get("fy"))
	if !slices.Contains(schooldirectory.FYOptions(v.now), v.fy) {
		v.fy = schooldirectory.OperationalFY(v.now)
	}
	if tabs := v.tabsOf(pg); len(tabs) > 0 {
		v.tab = tabs[0][0]
		asked := query.Get("tab")
		if whole, ok := pg.parts[asked]; ok {
			v.part, asked = asked, whole
		}
		for _, t := range tabs {
			if t[0] == asked {
				v.tab = t[0]
			}
		}
	}
	return v, nil
}

// tradesOnly is whether the reader works with technology's suppliers in every
// country they see here, and is not there for the money alone.
func (v *view) tradesOnly() bool {
	return !slices.ContainsFunc(v.allowed, func(p place) bool { return !v.trades(p.ID) })
}

// tabsOf are a page's tabs that the reader has.
func (v *view) tabsOf(pg page) [][2]string {
	if pg.shows == nil {
		return pg.tabs
	}
	return slices.DeleteFunc(slices.Clone(pg.tabs), func(t [2]string) bool { return !pg.shows(v, t[0]) })
}

func (v *view) ids() []string { return idsOf(v.countries) }

// may is whether the reader passes a test in any country chosen.
func (v *view) may(test func(string) bool) bool {
	return slices.ContainsFunc(v.countries, func(p place) bool { return test(p.ID) })
}

// at is an EdTech page's address, keeping the year and the country.
func (v *view) at(path string, more ...string) string {
	q := url.Values{}
	if v.fy != schooldirectory.OperationalFY(v.now) {
		q.Set("fy", v.fy)
	}
	if v.country != "" {
		q.Set("country", v.country)
	}
	for i := 0; i+1 < len(more); i += 2 {
		q.Set(more[i], more[i+1])
	}
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

func (v *view) filters(more ...*screensv1.PageFilter) *screensv1.PageBlock {
	f := &screensv1.PageFilters{}
	if v.tab != "" {
		f.Hidden = map[string]string{"tab": cmp.Or(v.part, v.tab)}
	}
	year := &screensv1.PageFilter{Name: "fy", Label: "Fiscal year", Value: v.fy}
	for _, y := range schooldirectory.FYOptions(v.now) {
		year.Options = append(year.Options, &screensv1.PageFilterOption{Value: y, Label: "FY" + y})
	}
	f.Filters = append(f.Filters, year)
	if len(v.allowed) > 1 {
		c := &screensv1.PageFilter{Name: "country", Label: "Country", Value: v.country, Options: []*screensv1.PageFilterOption{{Label: "Every country"}}}
		for _, x := range v.allowed {
			c.Options = append(c.Options, &screensv1.PageFilterOption{Value: x.Code, Label: x.Name})
		}
		f.Filters = append(f.Filters, c)
	}
	f.Filters = append(f.Filters, more...)
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Filters{Filters: f}}
}

func (v *view) filter(name, label, all string, options desk.Choices) *screensv1.PageFilter {
	f := &screensv1.PageFilter{Name: name, Label: label, Options: []*screensv1.PageFilterOption{{Label: all}}}
	for _, x := range options {
		f.Options = append(f.Options, &screensv1.PageFilterOption{Value: x[0], Label: x[1]})
	}
	if options.Has(v.query.Get(name)) {
		f.Value = v.query.Get(name)
	}
	return f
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

func facts(list ...string) *screensv1.PagePanelItem {
	f := &screensv1.PageFacts{}
	for i := 0; i+1 < len(list); i += 2 {
		f.Facts = append(f.Facts, &screensv1.PageFact{Label: list[i], Value: regional.OrNone(list[i+1])})
	}
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Fields{Fields: f}}
}

func links(list ...*screensv1.PageLink) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: list}}}
}

// file is the link to a kept file.
func file(text, kind, id string) *screensv1.PageLink {
	return &screensv1.PageLink{Text: text, Href: Root + "/files/" + kind + "/" + id}
}

// Menu is what a reader's part in EdTech opens, decided as the pages decide
// it. The Regional EdTech Lead's workspace is the region's own.
func (s *Service) Menu(ctx context.Context, p auth.Principal) ([]navigation.Extra, error) {
	if p.InActingAppointment || p.UserID == "" {
		return nil, nil
	}
	r, err := open(ctx, s.db, p, s.region.Today())
	if err != nil {
		return nil, err
	}
	out := []navigation.Extra{}
	for _, m := range []struct{ page, label, icon string }{
		{"workspace", "EdTech Workspace", "dashboard"}, {"strategy", "EdTech Strategy and Plans", "priorities_master"}, {"programs", "EdTech Programs", "projects"}, {"oversight", "EdTech Oversight", "projects"},
		{"partners", "EdTech Partners", "partners"}, {"reviews", "EdTech Reviews and Tasks", "my_actions"}, {"reports", "EdTech Reports", "reports"}, {"content", "EdTech Training Content", "my_actions"}, {"settings", "EdTech Settings", "settings"},
	} {
		pg := pages[m.page]
		if pg.opens != nil && pg.opens(r) || pg.reads != nil && r.anywhere(func(c string) bool { return pg.reads(r, c) }) {
			if m.page == "content" && r.anywhere(r.watches) {
				continue // Oversight's Training tab has it.
			}
			if m.page == "programs" {
				if in, err := r.joins(ctx); err != nil {
					return nil, err
				} else if !in {
					continue
				}
			}
			out = append(out, navigation.Extra{Label: m.label, URL: Root + "/" + m.page, Icon: m.icon, Key: "edtech_" + m.page})
		}
	}
	return out, nil
}

// names are people's names by account.
func (v *view) names(ids ...string) (map[string]string, error) {
	rows, err := v.s.db.Query(v.ctx, `SELECT id, COALESCE(name, '') FROM "user" WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, fail("reading people's names", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

// regionsOf are the regions of the countries chosen.
func (v *view) regionsOf() []orgstructure.Region {
	out := []orgstructure.Region{}
	for _, p := range v.countries {
		if !slices.ContainsFunc(out, func(r orgstructure.Region) bool { return r.ID == p.Region.ID }) {
			out = append(out, p.Region)
		}
	}
	return out
}

func (v *view) nameOfCountry(id string) string {
	p, _ := v.placeOf(id)
	return p.Name
}
