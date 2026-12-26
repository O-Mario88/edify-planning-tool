package helpcenter

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/peopledirectory"
)

const (
	// ManagePath is the help manager; an article's own page and the editor
	// are under it.
	ManagePath = "/help/manage"
	// NewArticle is the editor's address for an article not yet saved.
	NewArticle = "new"
	// ArticleForm is the editor's form.
	ArticleForm = "article"

	managerTitle = "Knowledge Center governance"
	// Immutable is why only a draft may be edited.
	Immutable = "Published and in-review articles are immutable. Create a revision draft so the live manual stays available during review."
	// ManagersOnly refuses everyone else.
	ManagersOnly = "Only help managers can change the Knowledge Center."

	// problemsShown is how many names the health card lists of each kind.
	problemsShown = 12
	mostTitle     = 180
	mostArea      = 96
)

// The states an article moves through.
const (
	Draft           = "draft"
	TechnicalReview = "technical_review"
	ProductReview   = "product_review"
	Approved        = "approved"
	Published       = "published"
	ReviewDue       = "review_due"
	Archived        = "archived"
)

// stateNames are HelpArticleState's words, the colour each is drawn in within
// a table and the tone it takes beside a title.
var stateNames = map[string][3]string{
	Draft: {"Draft", "slate", "plain"}, TechnicalReview: {"Technical review", "amber", "caution"}, ProductReview: {"Product review", "amber", "caution"},
	Approved: {"Approved", "blue", "info"}, Published: {"Published", "green", "good"}, ReviewDue: {"Review due", "rose", "alert"}, Archived: {"Archived", "slate", "plain"},
}

// StateName is a state in words.
func StateName(state string) string {
	if n, ok := stateNames[state]; ok {
		return n[0]
	}
	return state
}

// Step is one move an article can make.
type Step struct{ Action, To, Label string }

// steps are services.TRANSITIONS, the forward step first.
var steps = map[string][]Step{
	Draft:           {{"submit", TechnicalReview, "Submit for review"}},
	TechnicalReview: {{"technical_review", ProductReview, "Approve technical review"}, {"return", Draft, "Return to draft"}},
	ProductReview:   {{"product_review", Approved, "Approve product review"}, {"return", Draft, "Return to draft"}},
	Approved:        {{"publish", Published, "Publish"}, {"return", Draft, "Return to draft"}},
	Published:       {{"review_due", ReviewDue, "Mark review due"}, {"archive", Archived, "Archive"}},
	ReviewDue:       {{"publish", Published, "Publish again"}, {"archive", Archived, "Archive"}},
}

// StepOf is the move an action makes from a state.
func StepOf(state, action string) (Step, bool) {
	for _, s := range steps[state] {
		if s.Action == action {
			return s, true
		}
	}
	return Step{}, false
}

// Manages is _manager_required: an administrator's account, or a person
// working as Admin.
func Manages(role string, staff bool) bool { return staff || role == "Admin" }

// revisable is whether an article is changed through a separate draft.
func revisable(state string) bool {
	return state == Published || state == ReviewDue || state == Archived
}

// Roles are the roles an article can be kept for, value then name.
func Roles() [][2]string {
	out := [][2]string{}
	for role := range rules.Roles {
		out = append(out, [2]string{role, roleName(role)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i][1] < out[j][1] })
	return out
}

var inner = regexp.MustCompile(`([a-z])([A-Z])`)

// roleName is a role in words; one the directory has no words for is its own,
// spaced.
func roleName(role string) string {
	if name := peopledirectory.RoleLabel(role); name != role {
		return name
	}
	return inner.ReplaceAllString(role, "$1 $2")
}

// managed answers the manager's pages for a manager, or their refusal.
func (r *reader) managed(at page, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	manager, err := r.manager()
	if err != nil {
		return nil, true, err
	}
	if !manager {
		return nil, true, pagegate.ErrForbidden
	}
	var resp *screensv1.GetPageResponse
	switch {
	case at.slug == "":
		resp, err = r.manage(query)
	case at.slug == NewArticle:
		resp, err = r.editor(nil)
	default:
		resp, err = r.managedArticle(at.slug)
	}
	return resp, true, err
}

func (r *reader) manager() (bool, error) {
	staff := false
	if err := r.s.db.QueryRow(r.ctx, `SELECT COALESCE((SELECT is_staff FROM "user" WHERE id = $1), false)`, r.p.UserID).Scan(&staff); err != nil {
		return false, fmt.Errorf("helpcenter: reading the reader: %w", err)
	}
	return Manages(r.role, staff), nil
}

func opens(label, href string, primary bool) *screensv1.PageAction {
	return &screensv1.PageAction{Key: "button", Label: label, Href: href, Enabled: true, Primary: primary}
}

func drawer(label, href string, primary bool) *screensv1.PageAction {
	a := opens(label, href, primary)
	a.Drawer = true
	return a
}

// moves are the buttons of what can happen next to an article.
func moves(slug, state string) []*screensv1.PageAction {
	out := []*screensv1.PageAction{}
	for i, s := range steps[state] {
		out = append(out, drawer(s.Label, ManagePath+"/"+slug+"/"+s.Action, i == 0 && state != Published))
	}
	if revisable(state) {
		out = append(out, drawer("Create revision", ManagePath+"/"+slug+"/revision", state == Published))
	}
	return out
}

// manage is views.manage: the manual's health, every article and where it
// stands, and each role's manual to download.
func (r *reader) manage(query url.Values) (*screensv1.GetPageResponse, error) {
	health, err := r.health()
	if err != nil {
		return nil, err
	}
	table := pagedraw.Table("Articles", "No article has been written yet.", "Article", "Category", "State", "Version", "Next review", "")
	rows, err := r.s.db.Query(r.ctx, `SELECT a.slug, a.title, c.name, a.state, a.version, a.review_due_at`+articleFrom+`
 ORDER BY (a.state = 'published'), (a.state = 'archived'), a.title, a.id`)
	if err != nil {
		return nil, fmt.Errorf("helpcenter: reading the articles: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var slug, title, category, state string
		var version int
		var due *time.Time
		if err := rows.Scan(&slug, &title, &category, &state, &version, &due); err != nil {
			return nil, fmt.Errorf("helpcenter: reading the articles: %w", err)
		}
		row := pagedraw.Row(title, category, StateName(state), strconv.Itoa(version), day(due), "")
		row.Cells[0].Href, row.Cells[0].Strong = ManagePath+"/"+slug, true
		row.Cells[2].Badge, row.Cells[2].Tone = true, stateNames[state][1]
		if due != nil && due.Before(r.s.now()) && slices.Contains(rules.ReadableStates, state) {
			row.Cells[4].Tone = "danger"
		}
		open := "Open"
		if state == Draft {
			open = "Edit"
		}
		row.Cells[5].Actions = []*screensv1.PageAction{opens(open, ManagePath+"/"+slug, false)}
		for _, a := range moves(slug, state) {
			a.Key, a.Primary = "menu", false
			row.Cells[5].Actions = append(row.Cells[5].Actions, a)
		}
		table.Rows = append(table.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("helpcenter: reading the articles: %w", err)
	}
	manuals := []string{}
	for _, role := range Roles() {
		manuals = append(manuals, role[1], ManualPath(role[0]))
	}
	complete := opens("Download the complete manual", CompleteManualPath, false)
	complete.Download = true
	return pagedraw.Page(ManagePath, &screensv1.PageHeader{Eyebrow: "Support", Title: managerTitle, BackLabel: "Knowledge Center", BackHref: "/help",
		Description: "Publish only after technical and product review. Current content is never edited in place without a version record.",
		Actions:     []*screensv1.PageAction{opens("Create draft", ManagePath+"/"+NewArticle, true), complete}},
		append(health, pagedraw.Paged(table, query, "articles_page"),
			pagedraw.Card("A manual for each role", "The published guides that role may read, as one file to print or send.", pagedraw.Links(manuals...)))...), nil
}

// health is documentation_drift_report: how much of Edify the manual covers.
func (r *reader) health() ([]*screensv1.PageBlock, error) {
	column := func(sql string, args ...any) (map[string]bool, error) {
		rows, err := r.s.db.Query(r.ctx, sql, args...)
		if err != nil {
			return nil, fmt.Errorf("helpcenter: reading the manual's health: %w", err)
		}
		list, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return nil, fmt.Errorf("helpcenter: reading the manual's health: %w", err)
		}
		out := map[string]bool{}
		for _, v := range list {
			out[v] = true
		}
		return out, nil
	}
	mapped, err := column(`SELECT DISTINCT route_pattern FROM help_center_helparticleroutecontext`)
	if err != nil {
		return nil, err
	}
	published, err := column(`SELECT slug FROM help_center_helparticle WHERE state = ANY($1)`, rules.ReadableStates)
	if err != nil {
		return nil, err
	}
	terms, err := column(`SELECT term FROM help_center_helpglossaryterm`)
	if err != nil {
		return nil, err
	}
	late, err := column(`SELECT title FROM help_center_helparticle WHERE state = ANY($1) AND review_due_at < $2`, rules.ReadableStates, r.s.now())
	if err != nil {
		return nil, err
	}
	missing, statuses := []string{}, []string{}
	for _, route := range known.Routes {
		// A page is covered by the article filed for it, or by the guide
		// that owns its part of Edify.
		if !mapped[route.Pattern] && !published[route.Article] {
			missing = append(missing, "/"+route.Pattern)
		}
	}
	for _, s := range known.Statuses {
		if !terms[s] {
			statuses = append(statuses, s)
		}
	}
	overdue := []string{}
	for title := range late {
		overdue = append(overdue, title)
	}
	sort.Strings(overdue)
	total := len(known.Routes)
	covered := total - len(missing)
	tone := func(n int, bad string) string {
		if n > 0 {
			return bad
		}
		return "good"
	}
	blocks := []*screensv1.PageBlock{pagedraw.Strip("",
		pagedraw.Metric("Coverage", strconv.FormatFloat(100*float64(covered)/float64(total), 'f', 1, 64)+"%", tone(len(missing), "caution")),
		pagedraw.Metric("Pages with a guide", strconv.Itoa(covered)+"/"+strconv.Itoa(total), ""),
		pagedraw.Metric("Statuses not explained", strconv.Itoa(len(statuses)), tone(len(statuses), "caution")),
		pagedraw.Metric("Overdue review", strconv.Itoa(len(overdue)), tone(len(overdue), "alert")),
		pagedraw.Metric("Published articles", strconv.Itoa(len(published)), ""))}
	facts := []string{}
	for _, p := range []struct {
		label string
		names []string
	}{{"Pages without a guide", missing}, {"Statuses the glossary does not explain", statuses}, {"Articles past their review", overdue}} {
		if len(p.names) > 0 {
			facts = append(facts, p.label, some(p.names))
		}
	}
	if len(facts) > 0 {
		blocks = append(blocks, pagedraw.Card("What the manual still needs", "", pagedraw.Facts(facts...)))
	}
	return blocks, nil
}

// some is the first few names, and how many more there are.
func some(names []string) string {
	if len(names) <= problemsShown {
		return strings.Join(names, ", ")
	}
	return strings.Join(names[:problemsShown], ", ") + " and " + strconv.Itoa(len(names)-problemsShown) + " more"
}

// Managed is an article as its managers see it.
type Managed struct {
	ID, Slug, Title, Summary, Category, CategoryID, Feature, Workflow, State string
	Version, Minutes                                                         int
	Reviewer                                                                 string
	Reviewed, Published, Due                                                 *time.Time
	Keywords, Sources, Roles, Routes                                         []string
	Content                                                                  []Section
}

// ManagedSQL reads one article by its slug ($1); Scan takes its row.
const ManagedSQL = `SELECT a.id, a.slug, a.title, a.summary, c.name, a.category_id, a.feature, a.workflow, a.state, a.version, a.estimated_reading_minutes,
  a.reviewer_name, a.last_reviewed_at, a.published_at, a.review_due_at, a.keywords, a.source_paths, a.content,
  COALESCE((SELECT array_agg(x.role::text ORDER BY x.role) FROM help_center_helparticleroleaccess x WHERE x.article_id = a.id), '{}'),
  COALESCE((SELECT array_agg(x.route_pattern::text ORDER BY x.priority, x.id) FROM help_center_helparticleroutecontext x WHERE x.article_id = a.id), '{}')` +
	articleFrom + ` WHERE a.slug = $1`

// Scan reads ManagedSQL's row.
func (m *Managed) Scan(row pgx.Row) error {
	var keywords, sources, content []byte
	if err := row.Scan(&m.ID, &m.Slug, &m.Title, &m.Summary, &m.Category, &m.CategoryID, &m.Feature, &m.Workflow, &m.State, &m.Version, &m.Minutes,
		&m.Reviewer, &m.Reviewed, &m.Published, &m.Due, &keywords, &sources, &content, &m.Roles, &m.Routes); err != nil {
		return err
	}
	for _, x := range []struct {
		raw  []byte
		into any
	}{{keywords, &m.Keywords}, {sources, &m.Sources}, {content, &m.Content}} {
		if err := json.Unmarshal(x.raw, x.into); err != nil {
			return fmt.Errorf("helpcenter: the lists of %s: %w", m.Slug, err)
		}
	}
	return nil
}

// managedArticle is the editor for a draft, and the article as it stands,
// with what can happen next, for any other.
func (r *reader) managedArticle(slug string) (*screensv1.GetPageResponse, error) {
	m := &Managed{}
	if err := m.Scan(r.s.db.QueryRow(r.ctx, ManagedSQL, slug)); err == pgx.ErrNoRows {
		return nil, pagegate.ErrNotAvailable
	} else if err != nil {
		return nil, err
	}
	if m.State == Draft {
		return r.editor(m)
	}
	header := &screensv1.PageHeader{Eyebrow: managerTitle, Title: m.Title, Description: m.Summary, BackLabel: "All articles", BackHref: ManagePath,
		Badges: []*screensv1.PageBadge{{Text: StateName(m.State), Tone: stateNames[m.State][2]}}, Actions: moves(m.Slug, m.State)}
	reads := false
	if slices.Contains(rules.ReadableStates, m.State) {
		own := &reader{s: r.s, ctx: r.ctx, p: r.p, role: r.role}
		visible := own.visible()
		var err error
		if reads, err = own.exists(`SELECT 1`+articleFrom+` WHERE `+visible+` AND a.slug = `+own.arg(slug), own.args...); err != nil {
			return nil, err
		}
	}
	if reads { // An article for other roles is read here, not in the manager's own manual.
		header.Actions = append(header.Actions, opens("Read it in the manual", "/help/articles/"+m.Slug, false))
	}
	names := []string{}
	for _, role := range m.Roles {
		names = append(names, roleName(role))
	}
	readers := strings.Join(names, ", ")
	if readers == "" {
		readers = "Every role"
	}
	blocks := []*screensv1.PageBlock{
		pagedraw.Card("", "", pagedraw.Text(Immutable, "info")),
		pagedraw.Card("About this article", "", pagedraw.Facts("Category", m.Category, "Read by", readers, "Opens as help on", strings.Join(m.Routes, ", "),
			"Feature", m.Feature, "Workflow", m.Workflow, "Search words", strings.Join(m.Keywords, ", "), "Checked against", strings.Join(m.Sources, ", "),
			"Reading time", strconv.Itoa(m.Minutes)+" min", "Reviewer", m.Reviewer, "Last reviewed", day(m.Reviewed), "Published", day(m.Published), "Next review", day(m.Due))),
	}
	items := []*screensv1.PagePanelItem{}
	for _, s := range m.Content {
		items = append(items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Heading{Heading: s.Heading}})
		if s.Body != "" {
			items = append(items, pagedraw.Text(s.Body, ""))
		}
		for _, item := range s.Items {
			items = append(items, pagedraw.Text("• "+item, ""))
		}
	}
	history, err := r.history(m.ID)
	if err != nil {
		return nil, err
	}
	return pagedraw.Page(ManagePath+"/"+m.Slug, header, append(blocks, pagedraw.Card("The article", "", items...), history)...), nil
}

// history is every step an article has taken, newest first.
func (r *reader) history(article string) (*screensv1.PageBlock, error) {
	table := pagedraw.Table("Version history", "No version has been recorded yet. The first is kept when the draft is submitted.",
		"Version", "Moved to", "What changed", "Reviewer", "When")
	rows, err := r.s.db.Query(r.ctx, `SELECT version, state, change_summary, reviewer_name, created_at FROM help_center_helparticleversion
 WHERE article_id = $1 ORDER BY version DESC`, article)
	if err != nil {
		return nil, fmt.Errorf("helpcenter: reading the versions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var version int
		var state, summary, reviewer string
		var at time.Time
		if err := rows.Scan(&version, &state, &summary, &reviewer, &at); err != nil {
			return nil, fmt.Errorf("helpcenter: reading the versions: %w", err)
		}
		table.Rows = append(table.Rows, pagedraw.Row(strconv.Itoa(version), StateName(state), summary, reviewer, at.In(zone).Format("2 Jan 2006, 15:04")))
	}
	return pagedraw.Block(table), rows.Err()
}

// editor is pages/help/edit_article.html: the form of a new article (nil) or
// of a draft.
func (r *reader) editor(m *Managed) (*screensv1.GetPageResponse, error) {
	cats, err := r.s.db.Query(r.ctx, `SELECT id, name FROM help_center_helpcategory ORDER BY sort_order, name`)
	if err != nil {
		return nil, fmt.Errorf("helpcenter: reading the categories: %w", err)
	}
	defer cats.Close()
	options := []*screensv1.DrawerOption{{Label: "Choose…"}}
	for cats.Next() {
		o := &screensv1.DrawerOption{}
		if err := cats.Scan(&o.Value, &o.Label); err != nil {
			return nil, fmt.Errorf("helpcenter: reading the categories: %w", err)
		}
		options = append(options, o)
	}
	if err := cats.Err(); err != nil {
		return nil, fmt.Errorf("helpcenter: reading the categories: %w", err)
	}
	header := &screensv1.PageHeader{Eyebrow: managerTitle, Title: "Create Knowledge Center draft", BackLabel: "All articles", BackHref: ManagePath,
		Description: "Content must be technically checked against the listed source files before it can be published."}
	path := ManagePath + "/" + NewArticle
	blocks := []*screensv1.PageBlock{}
	if m != nil {
		path = ManagePath + "/" + m.Slug
		header.Title, header.Badges, header.Actions = "Edit draft: "+m.Title, []*screensv1.PageBadge{{Text: StateName(m.State), Tone: stateNames[m.State][2]}}, moves(m.Slug, m.State)
		for _, a := range header.Actions {
			a.Primary = false // Save draft is the page's own button
		}
	} else {
		m = &Managed{Minutes: 3}
	}
	roles := []*screensv1.DrawerOption{}
	for _, role := range Roles() {
		roles = append(roles, &screensv1.DrawerOption{Value: role[0], Label: role[1]})
	}
	field := func(kind, name, label, value, help string, most int32, required bool) *screensv1.PageFormItem {
		f := &screensv1.DrawerField{Kind: kind, Name: name, Label: label, Value: value, Help: help, Required: required}
		if most > 0 {
			f.MaxLength = &most
		}
		return pagedraw.Field(f)
	}
	minutes := field("number", "estimated_reading_minutes", "Reading time in minutes", strconv.Itoa(m.Minutes), "", 0, true)
	least, most := 1.0, 240.0
	minutes.GetField().Min, minutes.GetField().Max = &least, &most
	category := field("select", "category", "Category", m.CategoryID, "", 0, true)
	category.GetField().Options = options
	readers := field("checklist", "roles", "Who can read it", strings.Join(m.Roles, ","), "Leave every box empty only for an article every role should read.", 0, false)
	readers.GetField().Options = roles
	content := ""
	if len(m.Content) > 0 {
		content = Words(m.Content)
	}
	blocks = append(blocks, pagedraw.Form(&screensv1.PageForm{Title: "The article", Key: ArticleForm, SubmitLabel: "Save draft", Items: []*screensv1.PageFormItem{
		field("text", "title", "Title", m.Title, "", mostTitle, true),
		field("text", "slug", "Address", m.Slug, "The end of its web address: letters, numbers and hyphens. Leave it empty to make it from the title.", mostTitle, false),
		field("textarea", "summary", "Summary", m.Summary, "One or two sentences, shown in lists and search results.", 0, true),
		field("textarea", "content", "Article", content,
			"Start each section with “# ” and its heading. Start each list item with “- ”. Any other line is the section's text.", 0, true),
		category,
		readers,
		field("textarea", "route_patterns", "Pages it explains", strings.Join(m.Routes, "\n"),
			"One page address on each line, for example schools or my-plan/<str:activity_id>. “Help for this page” opens this article there.", 0, false),
		field("textarea", "keywords", "Search words", strings.Join(m.Keywords, "\n"), "One on each line.", 0, false),
		field("textarea", "source_paths", "Source files it was checked against", strings.Join(m.Sources, "\n"), "One on each line.", 0, false),
		field("text", "feature", "Feature", m.Feature, "", mostArea, false),
		field("text", "workflow", "Workflow", m.Workflow, "", mostArea, false),
		minutes,
	}}))
	if m.ID != "" {
		history, err := r.history(m.ID)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, history)
	}
	return pagedraw.Page(path, header, blocks...), nil
}
