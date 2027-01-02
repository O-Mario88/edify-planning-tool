// Package teacherlearning is teacher online learning: the courses and their
// cohorts, who registered, their TalentLMS onboarding and progress, and what
// it changed in their classroom
// (docs/migration/210-teacher-online-learning-manager.md).
//
// Edify is not connected to TalentLMS. What these pages say of a teacher's
// account or progress is what a person confirmed or a file said, always with
// the day it said it.
package teacherlearning

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/meetings"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/navigation"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/tablepager"
)

// Root is where the pages are, and FileNamespace where their files are kept.
const (
	Root          = "/teacher-learning"
	FileNamespace = "teacher-learning-files"
)

// Service draws the pages and makes their saves.
type Service struct {
	DB  schooldirectory.Querier
	Now func() time.Time
	// Files keeps what is sent in, and Meetings invites who joins a cohort;
	// a reader of the pages has neither.
	Files    desk.Files
	Meetings *meetings.Service
	// BaseURL is where a link sent to a teacher leads, and Key signs it.
	BaseURL string
	Key     []byte
	// Trends is the analytics worker, when there is one.
	Trends Forecaster
	// Email and SMS are whether the server can send either.
	Email, SMS bool
}

func fail(what string, err error) error { return fmt.Errorf("teacher learning: %s: %w", what, err) }

// The country staff who read these pages: the first over their whole
// country, the others over the schools they answer for.
var (
	overCountry = []string{"CountryDirector", "ImpactAssessment", "ProjectCoordinator"}
	overSchools = []string{"CCEO", "Program Lead"}
)

// place is a country the reader has a part in.
type place struct {
	orgstructure.Country
	Region string
}

// reader is one signed-in person's part in teacher online learning.
type reader struct {
	p      auth.Principal
	access *orgstructure.Access
	role   string
	// region are the countries of a regional position that follows teacher
	// online learning, and home those of a country's own staff.
	region, home []place
}

func open(ctx context.Context, q orgstructure.Querier, p auth.Principal, today time.Time) (*reader, error) {
	access, err := orgstructure.Resolve(ctx, q, p, today)
	if err != nil {
		return nil, err
	}
	r := &reader{p: p, access: access, role: p.RoleKey()}
	if p.UserID == "" {
		return r, nil
	}
	for _, reg := range access.Regions(orgstructure.OnlineTraining) {
		for _, c := range access.Countries(reg.ID, orgstructure.OnlineTraining) {
			r.region = append(r.region, place{c, reg.ID})
		}
	}
	if slices.Contains(overCountry, r.role) || slices.Contains(overSchools, r.role) {
		rows, err := q.Query(ctx, `SELECT c.id::text, c.code, c.name FROM country_registry.country c WHERE `+country.AccountIn("$1", "c.id::text")+` ORDER BY c.name`, p.UserID)
		if err != nil {
			return nil, fail("reading a person's country", err)
		}
		var x place
		if _, err := pgx.ForEachRow(rows, []any{&x.ID, &x.Code, &x.Name}, func() error { r.home = append(r.home, x); return nil }); err != nil {
			return nil, fail("reading a person's country", err)
		}
	}
	return r, nil
}

func in(list []place, id string) bool {
	return slices.ContainsFunc(list, func(p place) bool { return p.ID == id })
}

func ids(list []place) []string {
	out := make([]string, 0, len(list))
	for _, p := range list {
		out = append(out, p.ID)
	}
	return out
}

func named(list []place) desk.Choices {
	out := desk.Choices{}
	for _, p := range list {
		out = append(out, [2]string{p.ID, p.Name})
	}
	return out
}

// managed are the countries whose courses, registrations and progress the
// person runs.
func (r *reader) managed() []place {
	out := []place{}
	for _, p := range r.region {
		if _, held := r.access.Position(p.Region); held && slices.Contains(orgstructure.IDs(r.access.Countries(p.Region, orgstructure.OnlineManage)), p.ID) {
			out = append(out, p)
		}
	}
	return out
}

// is is whether the person has a role in a country.
func (r *reader) is(id string, roles ...string) bool {
	return in(r.home, id) && slices.Contains(roles, r.role)
}

// view is one reading of a page.
type view struct {
	*reader
	ctx   context.Context
	s     *Service
	path  string
	query url.Values
	now   time.Time
	// allowed are the countries the page covers, places those chosen.
	allowed, places []place
	country, tab    string
	fy              string
	// owned is set for staff who see only the schools they answer for.
	owned bool
}

type page struct {
	// roles are the country staff it opens for, beside the region's.
	roles []string
	// open is a page that decides record by record.
	tabs  [][2]string
	build func(*view, []string) (*screensv1.GetPageResponse, error)
}

var pages map[string]page

func init() {
	everyone := append(slices.Clone(overCountry), overSchools...)
	pages = map[string]page{
		"courses":       {roles: overCountry, tabs: [][2]string{{"courses", "Courses"}, {"cohorts", "Cohorts"}}, build: (*view).coursesPage},
		"cohorts":       {roles: overCountry, build: (*view).cohortPage},
		"registrations": {roles: []string{"CountryDirector"}, tabs: [][2]string{{"registrations", "Registrations"}, {"onboarding", "TalentLMS Onboarding"}, {"progress", "Learning Progress"}}, build: (*view).registrationsPage},
		"teachers":      {roles: everyone, build: (*view).teachersPage},
		"schools":       {roles: everyone, tabs: [][2]string{{"schools", "Schools"}, {"prospects", "Prospective Schools"}}, build: (*view).schoolsPage},
		"prospects":     {roles: everyone, build: (*view).prospectPage},
		"dashboard":     {roles: overCountry, build: (*view).dashboard},
		"uploads":       {build: (*view).uploadsPage},
		"monitoring":    {roles: everyone, tabs: [][2]string{{"implementation", "Implementation"}, {"classroom", "Classroom Application"}, {"feedback", "Feedback"}, {"recommendations", "Recommendations"}}, build: (*view).monitoringPage},
		"resources":     {roles: everyone, tabs: [][2]string{{"digital", "Digital Resources"}, {"material", "Training Materials"}}, build: (*view).resourcesPage},
		"analytics":     {roles: overCountry, tabs: [][2]string{{"impact", "Learning Impact"}, {"courses", "Course Performance"}, {"countries", "Country Performance"}}, build: (*view).analyticsPage},
		"reports":       {tabs: periodTabs, build: (*view).reportsPage},
	}
}

// Build answers /teacher-learning/…
func (s *Service) Build(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	path = strings.TrimSuffix(path, "/")
	rest, ours := strings.CutPrefix(path, Root+"/")
	if !ours {
		return nil, false, nil
	}
	parts := strings.Split(rest, "/")
	pg, known := pages[parts[0]]
	if !known || len(parts) > 2 {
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
		out.WebPath = path
	}
	if len(parts) == 1 && len(out.Tabs) == 0 {
		for _, t := range pg.tabs {
			out.Tabs = append(out.Tabs, &screensv1.PageTab{Key: t[0], Label: t[1], Active: t[0] == v.tab})
		}
	}
	if a := v.download(out, parts); a != nil {
		out.Header.Actions = append(out.Header.Actions, a)
	}
	return out, true, nil
}

func (s *Service) today() time.Time {
	y, m, d := s.Now().In(homecountry.Zone()).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func (s *Service) view(ctx context.Context, p auth.Principal, pg page, path string, query url.Values) (*view, error) {
	r, err := open(ctx, s.DB, p, s.today())
	if err != nil {
		return nil, err
	}
	v := &view{reader: r, ctx: ctx, s: s, path: path, query: query, now: s.Now(), allowed: r.region}
	if len(v.allowed) == 0 && slices.Contains(pg.roles, r.role) {
		v.allowed, v.owned = r.home, slices.Contains(overSchools, r.role)
	}
	if len(v.allowed) == 0 || p.InActingAppointment && v.owned {
		return nil, pagegate.ErrNotAvailable
	}
	v.places = v.allowed
	if code := strings.ToUpper(query.Get("country")); code != "" {
		i := slices.IndexFunc(v.allowed, func(x place) bool { return x.Code == code })
		if i < 0 {
			return nil, pagegate.ErrNotAvailable
		}
		v.country, v.places = code, v.allowed[i:i+1]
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

// runs is whether the reader runs teacher online learning somewhere chosen.
func (v *view) runs() bool {
	m := v.managed()
	return slices.ContainsFunc(v.places, func(p place) bool { return in(m, p.ID) })
}

// at is one of these pages' address, keeping the country.
func (v *view) at(path string, more ...string) string {
	q := url.Values{}
	if v.country != "" {
		q.Set("country", v.country)
	}
	for i := 0; i+1 < len(more); i += 2 {
		q.Set(more[i], more[i+1])
	}
	if len(q) == 0 {
		return Root + path
	}
	return Root + path + "?" + q.Encode()
}

// queue is an address of the registrations, for whoever can open them.
func (v *view) queue(more ...string) string {
	if len(v.region) == 0 && v.role != "CountryDirector" {
		return ""
	}
	return v.at("/registrations", more...)
}

// gathering names meetings, as a link for whoever can open them.
func (v *view) gathering(words, at string) *screensv1.PageCell {
	if len(v.region) == 0 {
		return regional.Cell(words)
	}
	return regional.Link(words, meetings.Root+at)
}

func (v *view) filters(more ...*screensv1.PageFilter) *screensv1.PageBlock {
	f := &screensv1.PageFilters{}
	if v.tab != "" {
		f.Hidden = map[string]string{"tab": v.tab}
	}
	if len(v.allowed) > 1 {
		c := &screensv1.PageFilter{Name: "country", Label: "Country", Value: v.country, Options: []*screensv1.PageFilterOption{{Label: "Every country"}}}
		for _, x := range v.allowed {
			c.Options = append(c.Options, &screensv1.PageFilterOption{Value: x.Code, Label: x.Name})
		}
		f.Filters = append(f.Filters, c)
	}
	f.Filters = append(f.Filters, more...)
	if len(f.Filters) == 0 {
		return nil
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Filters{Filters: f}}
}

// span is the chosen fiscal year, from its first moment to the next one's.
func (v *view) span() (time.Time, time.Time) {
	n, err := strconv.Atoi(v.fy)
	if err != nil {
		n = v.now.Year()
	}
	from := time.Date(n-1, time.October, 1, 0, 0, 0, 0, homecountry.Zone())
	return from, from.AddDate(1, 0, 0)
}

func (v *view) year() *screensv1.PageFilter {
	f := &screensv1.PageFilter{Name: "fy", Label: "Fiscal year", Value: v.fy}
	for _, y := range schooldirectory.FYOptions(v.now) {
		f.Options = append(f.Options, &screensv1.PageFilterOption{Value: y, Label: "FY" + y})
	}
	return f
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

// sought is what the reader is looking for, and the words that say so.
func (v *view) sought() (string, *screensv1.PageBlock) {
	q := strings.TrimSpace(v.query.Get("q"))
	if q == "" {
		return "", nil
	}
	return q, facts("", "Looking for", q)
}

// find is the button that looks for one of a list.
func (v *view) find(label, page string) *screensv1.PageAction {
	return desk.Button(label, Root+"/"+page+"/find?tab="+v.tab+"&country="+v.country, false)
}

func (v *view) header(title, about string, actions ...*screensv1.PageAction) *screensv1.PageHeader {
	names := []string{}
	for _, p := range v.places {
		names = append(names, p.Name)
	}
	return &screensv1.PageHeader{Eyebrow: strings.Join(names, ", "), Title: title, Description: about, Actions: actions}
}

func answer(h *screensv1.PageHeader, blocks ...*screensv1.PageBlock) *screensv1.GetPageResponse {
	return &screensv1.GetPageResponse{Header: h, Blocks: slices.DeleteFunc(blocks, func(b *screensv1.PageBlock) bool { return b == nil })}
}

func facts(title string, list ...string) *screensv1.PageBlock {
	f := &screensv1.PageFacts{}
	for i := 0; i+1 < len(list); i += 2 {
		if list[i+1] != "" {
			f.Facts = append(f.Facts, &screensv1.PageFact{Label: list[i], Value: list[i+1]})
		}
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: title, Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Fields{Fields: f}}}}}}
}

// where builds a query's conditions and their arguments.
type where struct {
	list []string
	args []any
}

// and adds a condition; each %s in it is the next value's own place.
func (w *where) and(sql string, values ...any) {
	marks := []any{}
	for _, x := range values {
		w.args = append(w.args, x)
		marks = append(marks, fmt.Sprintf("$%d", len(w.args)))
	}
	w.list = append(w.list, "("+fmt.Sprintf(sql, marks...)+")")
}

func (w *where) sql() string {
	if len(w.list) == 0 {
		return "true"
	}
	return strings.Join(w.list, " AND ")
}

// pairsOf reads values and the words for them, each an array of two.
func pairsOf(ctx context.Context, q orgstructure.Querier, what, sql string, args ...any) (desk.Choices, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fail(what, err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) ([2]string, error) {
		var x []string
		if err := row.Scan(&x); err != nil {
			return [2]string{}, err
		}
		return [2]string{x[0], x[1]}, nil
	})
	if err != nil {
		return nil, fail(what, err)
	}
	return out, nil
}

func rowsOf[T any](ctx context.Context, q orgstructure.Querier, what, sql string, args ...any) ([]T, error) {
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

const perPage = 25

// wholeRows is the most rows a download holds.
const wholeRows = 100_000

// window reads one page of a list the database cuts, and how many there are
// in all: a directory of many thousands is never read whole to show 25.
func window[T any](v *view, what, param, columns, from string, w where, order string) ([]T, *screensv1.PagePager, int, error) {
	total := 0
	if err := v.s.DB.QueryRow(v.ctx, `SELECT count(*) FROM `+from+` WHERE `+w.sql(), w.args...).Scan(&total); err != nil {
		return nil, nil, 0, fail(what, err)
	}
	if total == 0 {
		return nil, nil, 0, nil
	}
	limit, offset := wholeRows, 0
	var pager *screensv1.PagePager
	if !regional.Whole(v.query) {
		shown := tablepager.Paginate(total, perPage, v.query, param)
		limit, offset, pager = shown.End-shown.Start, shown.Start, shown.Pager
	}
	list, err := rowsOf[T](v.ctx, v.s.DB, what, fmt.Sprintf(`SELECT %s FROM %s WHERE %s ORDER BY %s LIMIT %d OFFSET %d`, columns, from, w.sql(), order, limit, offset), w.args...)
	return list, pager, total, err
}

// tableOf is a table of a window.
func tableOf(title, none string, pager *screensv1.PagePager, total int, columns []*screensv1.PageColumn, rows []*screensv1.PageRow) *screensv1.PageBlock {
	b := regional.Table(title, none, columns, rows)
	b.GetTable().Pager, b.GetTable().Count = pager, regional.Count(total)
	return b
}

func cols(list ...string) []*screensv1.PageColumn {
	out := []*screensv1.PageColumn{}
	for _, l := range list {
		if name, number := strings.CutPrefix(l, "#"); number {
			out = append(out, regional.Num(name))
		} else {
			out = append(out, regional.Col(l))
		}
	}
	return out
}

func like(text string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.TrimSpace(text)) + "%"
}

func day(t *time.Time) string {
	if t == nil {
		return regional.None
	}
	return t.Format("2 Jan 2006")
}

// sections are the pages of teacher online learning, in the menu's order,
// each in the group its manager's menu has it in.
var sections = []struct{ page, label, icon, group string }{
	{"dashboard", "Teacher Learning Dashboard", "dashboard", ""}, {"courses", "Courses and Cohorts", "projects", learningGroup}, {"registrations", "Teacher Registrations", "my_actions", learningGroup},
	{"teachers", "Teachers", "team", peopleGroup}, {"schools", "Participating Schools", "schools", peopleGroup}, {"monitoring", "Learning Monitoring", "projects", resultsGroup}, {"resources", "Learning Resources", "help", resultsGroup},
	{"analytics", "Learning Analytics", "analytics", resultsGroup}, {"reports", "Learning Reports", "reports", resultsGroup},
}

const (
	learningGroup = "ONLINE LEARNING"
	peopleGroup   = "PARTICIPANTS"
	resultsGroup  = "LEARNING RESULTS"
)

// opens is whether the reader may open a page.
func (r *reader) opens(name string) bool {
	pg, there := pages[name]
	return there && (len(r.region) > 0 || len(r.home) > 0 && slices.Contains(pg.roles, r.role))
}

// Menu is what teacher online learning adds to a reader's menu. The pages
// are its manager's work, so only the manager's menu lists them; whoever
// else has a part in it finds one entry, and the rest from there.
func (s *Service) Menu(ctx context.Context, p auth.Principal) ([]navigation.Extra, error) {
	if p.InActingAppointment || p.UserID == "" {
		return nil, nil
	}
	r, err := open(ctx, s.DB, p, s.today())
	if err != nil {
		return nil, err
	}
	manages := len(r.managed()) > 0
	out := []navigation.Extra{}
	for _, m := range sections {
		// The manager's own Dashboard is this one.
		if !r.opens(m.page) || manages && m.page == "dashboard" {
			continue
		}
		x := navigation.Extra{Label: m.label, URL: Root + "/" + m.page, Icon: m.icon, Key: "teacher_learning_" + m.page, Section: m.group}
		if manages {
			out = append(out, x)
		} else if m.page == "dashboard" || m.page == "monitoring" && !r.opens("dashboard") {
			x.Section = ""
			if m.page == "dashboard" {
				x.Label = "Teacher Online Learning"
			}
			return []navigation.Extra{x}, nil
		}
	}
	return out, nil
}

// Home is the manager's dashboard, at the address everybody's is.
func (s *Service) Home(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, error) {
	out, _, err := s.Build(ctx, p, Root+"/dashboard", query)
	if err == nil {
		out.WebPath = "/dashboard"
	}
	return out, err
}

// dashboardAt is the dashboard's address for this reader.
func (v *view) dashboardAt() string {
	if len(v.managed()) > 0 {
		return "/dashboard"
	}
	return Root + "/dashboard"
}

// others links to the pages that the reader's menu leaves out.
func (v *view) others() *screensv1.PageBlock {
	title, links := "Teacher learning pages", &screensv1.PageLinks{}
	if len(v.managed()) > 0 {
		title = "With the region"
		links.Links = []*screensv1.PageLink{{Text: "Tasks and Follow-ups", Href: regional.Root + "/tasks"}, {Text: "Regional Priorities", Href: regional.Root + "/priorities"}, {Text: "Regional Reports", Href: regional.Root + "/reports"}}
	} else {
		for _, m := range sections {
			if at := Root + "/" + m.page; v.opens(m.page) && at != v.path {
				links.Links = append(links.Links, &screensv1.PageLink{Text: m.label, Href: at})
			}
		}
	}
	if len(v.region) > 0 {
		links.Links = append(links.Links, &screensv1.PageLink{Text: "Online sessions by school", Href: regional.Root + "/online-training"})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: title, Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Links{Links: links}}}}}}
}

// call is a save's reader, and refuses whoever runs none of it.
func (s *Service) runner(c *desk.Call) (*reader, []place, error) {
	r, err := open(c, c.Q, c.Person, c.Today())
	if err != nil {
		return nil, nil, err
	}
	m := r.managed()
	if len(m) == 0 {
		return nil, nil, desk.Refuse(desk.NoPage)
	}
	return r, m, nil
}

func none(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func first(list ...string) string {
	for _, x := range list {
		if x != "" {
			return x
		}
	}
	return ""
}

func gone() error { return pagegate.ErrNotAvailable }

func countryRef(id string) orgstructure.Country { return orgstructure.Country{ID: id} }

// Routes are the pages' drawers and saves.
func (s *Service) Routes() []desk.Route {
	out := []desk.Route{}
	for _, list := range [][]desk.Route{s.courseRoutes(), s.registrationRoutes(), s.teacherRoutes(), s.prospectRoutes(), s.onboardingRoutes(), s.uploadRoutes(), s.lookRoutes(), s.resourceRoutes(), s.adviceRoutes(), s.reportRoutes()} {
		out = append(out, list...)
	}
	for i := range out {
		out[i].Open = true
	}
	return out
}
