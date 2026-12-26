// Package helpdesk saves what help managers do in the Knowledge Center
// (apps.help_center.views edit_article, create_article_revision and
// transition; services.transition_article and create_revision): a draft, its
// readers and the pages it explains, a revision of a published article, and
// each step of its review. Every step keeps a version of the article as it
// stood.
package helpdesk

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/helpcenter"
)

const (
	mostTitle   = 180
	mostArea    = 96
	mostSummary = 512
	mostPattern = 255
	mostMinutes = 240
	// editorPriority puts a page's own article before the guide that owns
	// its part of Edify.
	editorPriority = 10
	// saveArticles serializes two managers' new addresses.
	saveArticles = `SELECT pg_advisory_xact_lock(hashtext('help_center_article'))`

	saved = "Draft saved. Submit it through technical and product review before publishing."
)

// Service saves the Knowledge Center.
type Service struct{}

// Routes are its saves.
func (Service) Routes() []desk.Route {
	of := func(path, form string, drawer func(*desk.Call) (*screensv1.PageDrawer, error), save func(*desk.Call) (desk.Answer, error)) desk.Route {
		r := desk.Route{Path: helpcenter.ManagePath + path, Form: form, Gate: "/help"}
		if drawer != nil {
			r.Drawer = func(c *desk.Call) (*screensv1.PageDrawer, error) {
				if err := manages(c); err != nil {
					return nil, err
				}
				return drawer(c)
			}
		}
		r.Save = func(c *desk.Call) (desk.Answer, error) {
			if err := manages(c); err != nil {
				return desk.Answer{}, err
			}
			return save(c)
		}
		return r
	}
	const slug = "/([-a-zA-Z0-9_]+)"
	return []desk.Route{
		of("/"+helpcenter.NewArticle, helpcenter.ArticleForm, nil, saveNew),
		of(slug, helpcenter.ArticleForm, nil, saveDraft),
		of(slug+"/revision", "", revisionDrawer, revise),
		of(slug+"/(submit|technical_review|product_review|return|publish|archive|review_due)", "", stepDrawer, step),
	}
}

func manages(c *desk.Call) error {
	staff := false
	if _, err := c.One(`SELECT is_staff FROM "user" WHERE id = $1`, []any{c.Person.UserID}, &staff); err != nil {
		return err
	}
	if !helpcenter.Manages(c.Person.ActiveRole, staff) {
		return desk.Refuse(helpcenter.ManagersOnly)
	}
	return nil
}

// article reads the article the path names, held for the save when lock is set.
func article(c *desk.Call, lock bool) (*helpcenter.Managed, error) {
	m := &helpcenter.Managed{}
	sql := helpcenter.ManagedSQL
	if lock {
		sql += " FOR UPDATE OF a"
	}
	err := m.Scan(c.Q.QueryRow(c, sql, c.Args[0]))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, desk.Refuse("This article no longer exists. Open the list of articles again.")
	}
	return m, err
}

// form is the editor's answers, checked.
type form struct {
	title, slug, summary, category, feature, workflow string
	minutes                                           int
	content                                           []helpcenter.Section
	keywords, sources, roles, routes                  []string
}

var (
	slugged  = regexp.MustCompile(`^[-a-zA-Z0-9_]+$`)
	notSlug  = regexp.MustCompile(`[^a-z0-9]+`)
	revision = regexp.MustCompile(`-revision-\d+$`)
)

// lines are a box's lines, blanks and repeats dropped.
func lines(s string) []string {
	out := []string{}
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" && !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

func read(c *desk.Call) (*form, error) {
	v := c.Values
	f := &form{title: v.Text("title"), slug: v.Text("slug"), summary: v.Text("summary"), category: v.Text("category"),
		feature: v.Text("feature"), workflow: v.Text("workflow"), keywords: lines(v["keywords"]), sources: lines(v["source_paths"]), roles: v.List("roles")}
	switch {
	case f.title == "":
		return nil, desk.Refuse("Give the article a title.")
	case len([]rune(f.title)) > mostTitle:
		return nil, desk.Refuse("Keep the title to %d characters.", mostTitle)
	case f.summary == "":
		return nil, desk.Refuse("Write a summary of the article.")
	case len([]rune(f.feature)) > mostArea || len([]rune(f.workflow)) > mostArea:
		return nil, desk.Refuse("Keep the feature and the workflow to %d characters each.", mostArea)
	}
	if f.slug == "" {
		f.slug = strings.Trim(notSlug.ReplaceAllString(strings.ToLower(f.title), "-"), "-")
		if len(f.slug) > mostTitle {
			f.slug = strings.TrimRight(f.slug[:mostTitle], "-")
		}
	}
	switch {
	case !slugged.MatchString(f.slug) || len(f.slug) > mostTitle:
		return nil, desk.Refuse("Write the address with letters, numbers and hyphens only.")
	case f.slug == helpcenter.NewArticle:
		return nil, desk.Refuse("“%s” is the address of this form. Choose another.", helpcenter.NewArticle)
	}
	var err error
	if f.content, err = helpcenter.Read(v["content"]); err != nil {
		return nil, desk.Refuse("%s", err.Error())
	}
	if f.minutes, err = strconv.Atoi(v.Text("estimated_reading_minutes")); err != nil || f.minutes < 1 || f.minutes > mostMinutes {
		return nil, desk.Refuse("Give the reading time as a number of minutes, from 1 to %d.", mostMinutes)
	}
	if found, err := c.One(`SELECT id FROM help_center_helpcategory WHERE id = $1`, []any{f.category}, &f.category); err != nil {
		return nil, err
	} else if !found {
		return nil, desk.Refuse("Choose a category.")
	}
	offered := helpcenter.Roles()
	for _, r := range f.roles {
		if !slices.ContainsFunc(offered, func(o [2]string) bool { return o[0] == r }) {
			return nil, desk.Refuse("One of the roles is not a role in Edify. Choose from the list.")
		}
	}
	for _, r := range lines(v["route_patterns"]) {
		r = strings.TrimPrefix(r, "/")
		if len([]rune(r)) > mostPattern {
			return nil, desk.Refuse("Keep each page address to %d characters.", mostPattern)
		}
		if r != "" && !slices.Contains(f.routes, r) {
			f.routes = append(f.routes, r)
		}
	}
	return f, nil
}

func jsonOf(v any) []byte {
	b, _ := json.Marshal(v) // lists of plain text: nothing here can fail
	return b
}

// taken refuses an address another article has.
func taken(c *desk.Call, slug, but string) error {
	if _, err := c.Exec(saveArticles); err != nil {
		return err
	}
	var id string
	found, err := c.One(`SELECT id FROM help_center_helparticle WHERE slug = $1 AND id <> $2`, []any{slug, but}, &id)
	if err == nil && found {
		return desk.Refuse("Another article already has the address “%s”. Choose a different one.", slug)
	}
	return err
}

func edits(slug string) string { return helpcenter.ManagePath + "/" + slug }

func saveNew(c *desk.Call) (desk.Answer, error) {
	f, err := read(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := taken(c, f.slug, ""); err != nil {
		return desk.Answer{}, err
	}
	id := cuid.New()
	if err := insert(c, id, f); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: saved, Redirect: edits(f.slug)}, nil
}

// insert files a new draft of the person's.
func insert(c *desk.Call, id string, f *form) error {
	if _, err := c.Exec(`INSERT INTO help_center_helparticle (id, created_at, updated_at, title, slug, summary, content, search_document, category_id,
  feature, workflow, keywords, source_paths, state, version, author_id, reviewer_name, estimated_reading_minutes)
 VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, 1, $14, '', $15)`,
		id, c.Now, f.title, f.slug, f.summary, jsonOf(f.content), f.searched(), f.category, f.feature, f.workflow, jsonOf(f.keywords), jsonOf(f.sources),
		helpcenter.Draft, c.Person.UserID, f.minutes); err != nil {
		return err
	}
	return audience(c, id, f.roles, f.routes, editorPriority)
}

func (f *form) searched() string {
	return helpcenter.SearchText(f.title, f.summary, f.feature, f.workflow, f.keywords, f.content)
}

// audience files who reads an article and the pages it explains.
func audience(c *desk.Call, id string, roles, routes []string, priority int) error {
	for _, r := range roles {
		if _, err := c.Exec(`INSERT INTO help_center_helparticleroleaccess (id, created_at, updated_at, article_id, role) VALUES ($1, $2, $2, $3, $4)`,
			cuid.New(), c.Now, id, r); err != nil {
			return err
		}
	}
	for _, r := range routes {
		if _, err := c.Exec(`INSERT INTO help_center_helparticleroutecontext (id, created_at, updated_at, article_id, route_pattern, route_name, workflow_status, priority)
 VALUES ($1, $2, $2, $3, $4, '', '', $5)`, cuid.New(), c.Now, id, r, priority); err != nil {
			return err
		}
	}
	return nil
}

func saveDraft(c *desk.Call) (desk.Answer, error) {
	m, err := article(c, true)
	if err != nil {
		return desk.Answer{}, err
	}
	if m.State != helpcenter.Draft {
		return desk.Answer{}, desk.Refuse(helpcenter.Immutable)
	}
	f, err := read(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := taken(c, f.slug, m.ID); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE help_center_helparticle SET title = $2, slug = $3, summary = $4, content = $5, search_document = $6, category_id = $7,
  feature = $8, workflow = $9, keywords = $10, source_paths = $11, estimated_reading_minutes = $12, updated_at = $13 WHERE id = $1`,
		m.ID, f.title, f.slug, f.summary, jsonOf(f.content), f.searched(), f.category, f.feature, f.workflow, jsonOf(f.keywords), jsonOf(f.sources),
		f.minutes, c.Now); err != nil {
		return desk.Answer{}, err
	}
	// The form's lists are the whole of both.
	if _, err := c.Exec(`DELETE FROM help_center_helparticleroleaccess WHERE article_id = $1`, m.ID); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`DELETE FROM help_center_helparticleroutecontext WHERE article_id = $1`, m.ID); err != nil {
		return desk.Answer{}, err
	}
	if err := audience(c, m.ID, f.roles, f.routes, editorPriority); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: saved, Redirect: edits(f.slug)}, nil
}

func revisionDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, err := article(c, false)
	if err != nil {
		return nil, err
	}
	return desk.Form("Create a revision", m.Title, "Create revision draft",
		desk.Line("This copies the article into a separate draft you can edit. The live article stays as it is until you archive it.")), nil
}

func revise(c *desk.Call) (desk.Answer, error) {
	m, err := article(c, false)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(saveArticles); err != nil {
		return desk.Answer{}, err
	}
	// The longest number keeps the address within its column.
	const room = len("-revision-9999")
	base := m.Slug
	if len(base) > mostTitle-room {
		base = base[:mostTitle-room]
	}
	base += "-revision-"
	used, err := desk.Column[string](c, `SELECT slug FROM help_center_helparticle WHERE left(slug, $2) = $1`, base, len(base))
	if err != nil {
		return desk.Answer{}, err
	}
	n := 1
	for slices.Contains(used, base+strconv.Itoa(n)) {
		n++
	}
	const suffix = " (revision)"
	title := []rune(m.Title)
	if len(title) > mostTitle-len(suffix) {
		title = title[:mostTitle-len(suffix)]
	}
	f := &form{title: string(title) + suffix, slug: base + strconv.Itoa(n), summary: m.Summary, category: m.CategoryID, feature: m.Feature, workflow: m.Workflow,
		minutes: m.Minutes, content: m.Content, keywords: m.Keywords, sources: m.Sources, roles: m.Roles}
	id := cuid.New()
	if err := insert(c, id, f); err != nil {
		return desk.Answer{}, err
	}
	// The pages it explains, each as the published article holds it.
	held, err := desk.Rows[struct {
		Pattern, Name, Status string
		Priority              int
	}](c, `SELECT route_pattern, route_name, workflow_status, priority FROM help_center_helparticleroutecontext WHERE article_id = $1`, m.ID)
	if err != nil {
		return desk.Answer{}, err
	}
	for _, r := range held {
		if _, err := c.Exec(`INSERT INTO help_center_helparticleroutecontext (id, created_at, updated_at, article_id, route_pattern, route_name, workflow_status, priority)
 VALUES ($1, $2, $2, $3, $4, $5, $6, $7)`, cuid.New(), c.Now, id, r.Pattern, r.Name, r.Status, r.Priority); err != nil {
			return desk.Answer{}, err
		}
	}
	return desk.Answer{Message: "Revision draft created. The live article has not changed.", Redirect: edits(f.slug)}, nil
}

// does is what each step does, as its drawer says it.
var does = map[string]string{
	"submit":           "This sends the draft to technical review. It cannot be edited while it is in review.",
	"technical_review": "This records you as the technical reviewer: the article matches how Edify works. Product review is next.",
	"product_review":   "This records you as the product reviewer: the article is clear and complete. It can then be published.",
	"publish":          "Everyone who may read this article will see it in the Knowledge Center.",
	"return":           "This opens the article for editing again. It starts its review from the beginning.",
	"archive":          "This takes the article out of the Knowledge Center. A revision can still be made from it.",
	"review_due":       "This marks the article for a new review. People can still read it.",
}

func next(m *helpcenter.Managed, action string) (helpcenter.Step, error) {
	s, ok := helpcenter.StepOf(m.State, action)
	if !ok {
		return s, desk.Refuse("Cannot %s an article in %s.", strings.ReplaceAll(action, "_", " "), strings.ToLower(helpcenter.StateName(m.State)))
	}
	return s, nil
}

func stepDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, err := article(c, false)
	if err != nil {
		return nil, err
	}
	s, err := next(m, c.Args[1])
	if err != nil {
		return nil, err
	}
	items := []*desk.Item{desk.Line(does[s.Action])}
	if s.Action == "publish" && revision.MatchString(m.Slug) {
		items = append(items, desk.Note("This is a revision. The article it was made from stays live too, until you archive it.", "warning"))
	}
	return desk.Form(s.Label, m.Title, s.Label, append(items,
		desk.Area("change_summary", "What changed", "", false, mostSummary, "Kept in the article's version history"))...), nil
}

// step is services.transition_article.
func step(c *desk.Call) (desk.Answer, error) {
	m, err := article(c, true)
	if err != nil {
		return desk.Answer{}, err
	}
	s, err := next(m, c.Args[1])
	if err != nil {
		return desk.Answer{}, err
	}
	summary := c.Values.Text("change_summary")
	if summary == "" {
		summary = desk.Upper1(strings.ReplaceAll(s.Action, "_", " "))
	}
	if len([]rune(summary)) > mostSummary {
		return desk.Answer{}, desk.Refuse("Keep what changed to %d characters.", mostSummary)
	}
	var version int
	if _, err := c.One(`SELECT COALESCE(max(version), 0) + 1 FROM help_center_helparticleversion WHERE article_id = $1`, []any{m.ID}, &version); err != nil {
		return desk.Answer{}, err
	}
	if desk.Among(s.Action, "technical_review", "product_review", "publish") {
		if _, err := c.Exec(`UPDATE help_center_helparticle SET reviewer_id = $2, reviewer_name = $3, last_reviewed_at = $4 WHERE id = $1`,
			m.ID, c.Person.UserID, c.Person.Name, c.Now); err != nil {
			return desk.Answer{}, err
		}
		m.Reviewer, m.Reviewed = c.Person.Name, &c.Now
	}
	if s.Action == "publish" {
		if _, err := c.Exec(`UPDATE help_center_helparticle SET published_at = $2, review_due_at = $3, version = $4 WHERE id = $1`,
			m.ID, c.Now, c.Now.Add(helpcenter.ReviewInterval()), version); err != nil {
			return desk.Answer{}, err
		}
		m.Version = version
	}
	if _, err := c.Exec(`UPDATE help_center_helparticle SET state = $2, search_document = $3, updated_at = $4 WHERE id = $1`, m.ID, s.To,
		helpcenter.SearchText(m.Title, m.Summary, m.Feature, m.Workflow, m.Keywords, m.Content), c.Now); err != nil {
		return desk.Answer{}, err
	}
	m.State = s.To
	var category string
	if _, err := c.One(`SELECT slug FROM help_center_helpcategory WHERE id = $1`, []any{m.CategoryID}, &category); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`INSERT INTO help_center_helparticleversion (id, created_at, updated_at, article_id, version, state, snapshot, change_summary,
  author_id, reviewer_id, reviewer_name, reviewed_at)
 SELECT $1, $2, $2, a.id, $3, $4, $5, $6, a.author_id, a.reviewer_id, a.reviewer_name, a.last_reviewed_at FROM help_center_helparticle a WHERE a.id = $7`,
		cuid.New(), c.Now, version, m.State, jsonOf(snapshot(m, category)), summary, m.ID); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "“" + m.Title + "” is now " + strings.ToLower(helpcenter.StateName(m.State)) + ". The step is kept in its version history.",
		Redirect: edits(m.Slug)}, nil
}

// snapshot is models.article_snapshot.
func snapshot(m *helpcenter.Managed, category string) map[string]any {
	var reviewed any
	if m.Reviewed != nil {
		reviewed = m.Reviewed.UTC().Format("2006-01-02T15:04:05.000000-07:00")
	}
	return map[string]any{"title": m.Title, "slug": m.Slug, "summary": m.Summary, "content": m.Content, "keywords": m.Keywords, "source_paths": m.Sources,
		"category": category, "feature": m.Feature, "workflow": m.Workflow, "state": m.State, "version": m.Version, "reviewed_at": reviewed}
}
