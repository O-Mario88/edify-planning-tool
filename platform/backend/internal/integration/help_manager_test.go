//go:build integration

package integration

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// The Help manager, the article editor and the manuals
// (docs/migration/201-review-help-dashboards-in-go.md).

func openHelp(t *testing.T) recordPages {
	t.Helper()
	clear := func() {
		for _, sql := range []string{
			`DELETE FROM help_center_helparticleversion WHERE article_id IN (SELECT id FROM help_center_helparticle WHERE slug LIKE 'hm-%')`,
			`DELETE FROM help_center_helparticleroleaccess WHERE article_id IN (SELECT id FROM help_center_helparticle WHERE slug LIKE 'hm-%')`,
			`DELETE FROM help_center_helparticleroutecontext WHERE article_id IN (SELECT id FROM help_center_helparticle WHERE slug LIKE 'hm-%')`,
			`DELETE FROM help_center_helparticle WHERE slug LIKE 'hm-%'`,
			`DELETE FROM help_center_helpcategory WHERE id = 'hm-area'`,
		} {
			if _, err := admin.Exec(context.Background(), sql); err != nil {
				t.Fatal(err)
			}
		}
	}
	clear()
	t.Cleanup(clear)
	if _, err := admin.Exec(context.Background(), `INSERT INTO help_center_helpcategory (id, created_at, updated_at, slug, name, description, icon, sort_order)
VALUES ('hm-area', now(), now(), 'hm-area', 'Quagga area', '', '', 1)`); err != nil {
		t.Fatal(err)
	}
	return asPeople(t)
}

func (r recordPages) manual(who, target string) (int, string, string) {
	r.Helper()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+"/api/v1/quick-export?"+url.Values{"target": {target}}.Encode(), nil)
	req.Header.Set("Authorization", "Bearer "+r.tokens[who])
	answer, err := http.DefaultClient.Do(req)
	if err != nil {
		r.Fatal(err)
	}
	defer func() { _ = answer.Body.Close() }()
	body, _ := io.ReadAll(answer.Body)
	return answer.StatusCode, answer.Header.Get("Content-Disposition"), string(body)
}

func TestAnArticleIsWrittenReviewedPublishedAndRevised(t *testing.T) {
	r := openHelp(t)
	const manage = "/help/manage"
	r.shows("admin", manage, "Knowledge Center governance", "Coverage", "Create draft", "A manual for each role", "/help/export/role/program-lead")
	r.shows("admin", manage+"/new", "Quagga area", "Who can read it", `"canSave":true`)
	for _, path := range []string{manage, manage + "/new"} {
		r.refuses(path, "cd", "cceo", "pl1", "partner", "rvp", "hr")
	}

	draft := map[string]string{"title": "HM Quagga counts", "slug": "", "summary": "How to count quaggas.", "category": "hm-area", "roles": "CCEO,Program Lead",
		"content": "# Before you begin\nFind the herd.\n- Bring water\n- Bring a <hat>\n\n# Count\nOne by one.", "route_patterns": "/schools\nmy-plan/<str:activity_id>\nschools",
		"keywords": "quagga\nherd", "source_paths": "apps/schools/models.py", "feature": "", "workflow": "", "estimated_reading_minutes": "4"}
	with := func(name, value string) map[string]string {
		out := map[string]string{}
		for k, v := range draft {
			out[k] = v
		}
		out[name] = value
		return out
	}
	r.refused(r.press("cceo", manage+"/new", "article", draft), "Only help managers")
	r.refused(r.press("admin", manage+"/new", "article", with("content", "No heading")), "heading")
	r.refused(r.press("admin", manage+"/new", "article", with("category", "")), "category")
	r.refused(r.press("admin", manage+"/new", "article", with("roles", "Pirate")), "roles")
	r.refused(r.press("admin", manage+"/new", "article", with("title", "")), "title")
	r.refused(r.press("admin", manage+"/new", "article", with("slug", "two words")), "hyphens")
	r.kept(r.press("admin", manage+"/new", "article", draft), "/help/manage/hm-quagga-counts")
	r.refused(r.press("admin", manage+"/new", "article", draft), "already has the address")

	const page = manage + "/hm-quagga-counts"
	r.is(`SELECT string_agg(route_pattern, ' ' ORDER BY route_pattern) FROM help_center_helparticleroutecontext x JOIN help_center_helparticle a ON a.id = x.article_id WHERE a.slug = 'hm-quagga-counts'`,
		"my-plan/<str:activity_id> schools")
	r.is(`SELECT content->0->'items'->>1 FROM help_center_helparticle WHERE slug = 'hm-quagga-counts'`, "Bring a <hat>")
	r.shows("admin", page, "Edit draft: HM Quagga counts", "# Before you begin", "- Bring water", page+"/submit")
	r.refuses("/help/articles/hm-quagga-counts", "cceo")
	changed := with("summary", "How to count every quagga.")
	changed["slug"], changed["roles"] = "hm-quagga-counts", "CCEO"
	r.kept(r.press("admin", page, "article", changed), page)
	r.is(`SELECT string_agg(role, ',') FROM help_center_helparticleroleaccess x JOIN help_center_helparticle a ON a.id = x.article_id WHERE a.slug = 'hm-quagga-counts'`, "CCEO")

	// Nobody publishes past the two reviews.
	r.refused(r.press("admin", page+"/publish", "", nil), "Cannot publish an article in draft")
	r.refused(r.press("cceo", page+"/submit", "", nil), "Only help managers")
	r.opensDrawer("admin", page+"/submit", "technical review")
	r.kept(r.press("admin", page+"/submit", "", map[string]string{"change_summary": "First words"}), page)
	r.refused(r.press("admin", page, "article", changed), "immutable")
	r.shows("admin", page, "Technical review", "First words", "immutable", page+"/technical_review", page+"/return", "!"+page+"/revision")
	r.kept(r.press("admin", page+"/return", "", nil), page)
	for _, step := range []string{"submit", "technical_review", "product_review", "publish"} {
		r.kept(r.press("admin", page+"/"+step, "", nil), page)
	}
	r.shows("cceo", "/help/articles/hm-quagga-counts", "HM Quagga counts", "Bring water")
	r.refuses("/help/articles/hm-quagga-counts", "accountant")
	r.is(`SELECT state || ' ' || version || ' ' || (review_due_at::date - published_at::date) FROM help_center_helparticle WHERE slug = 'hm-quagga-counts'`, "published 6 180")
	r.is(`SELECT snapshot->>'state' || ' ' || (snapshot->>'version') || ' ' || (snapshot->>'category') FROM help_center_helparticleversion v JOIN help_center_helparticle a ON a.id = v.article_id
 WHERE a.slug = 'hm-quagga-counts' ORDER BY v.version DESC LIMIT 1`, "published 6 hm-area")
	// "Help for this page" opens the article filed for it, for whoever reads it.
	r.shows("cceo", "/help/context?for=/schools", "HM Quagga counts", "/help/articles/hm-quagga-counts")
	r.shows("accountant", "/help/context?for=/schools", "!HM Quagga counts", "/help/articles/")

	r.opensDrawer("admin", page+"/revision", "separate draft")
	r.kept(r.press("admin", page+"/revision", "", nil), page+"-revision-1")
	r.kept(r.press("admin", page+"/revision", "", nil), page+"-revision-2")
	r.shows("admin", page+"-revision-1", "Edit draft: HM Quagga counts (revision)", "schools")
	r.shows("cceo", "/help/articles/hm-quagga-counts", "HM Quagga counts")
	r.kept(r.press("admin", page+"/review_due", "", nil), page)
	r.shows("cceo", "/help/articles/hm-quagga-counts", "HM Quagga counts")
	r.kept(r.press("admin", page+"/archive", "", nil), page)
	r.refuses("/help/articles/hm-quagga-counts", "cceo")
	r.refuses(manage+"/hm-nothing", "admin")
}

func TestEachRoleDownloadsItsOwnManual(t *testing.T) {
	r := openHelp(t)
	if _, err := admin.Exec(context.Background(), `WITH a AS (INSERT INTO help_center_helparticle (id, created_at, updated_at, slug, title, summary, content, search_document,
  category_id, feature, workflow, keywords, source_paths, state, version, reviewer_name, last_reviewed_at, review_due_at, estimated_reading_minutes)
VALUES ('hm-manual', now(), now(), 'hm-manual', 'HM Okapi <b>rules</b>', 'For country directors.', '[{"heading":"One","body":"Watch the okapi.","items":["Quietly"]}]', '',
  'hm-area', '', '', '[]', '[]', 'published', 1, 'Edify', now(), now(), 2) RETURNING id)
INSERT INTO help_center_helparticleroleaccess (id, created_at, updated_at, article_id, role) SELECT 'hm-manual', now(), now(), id, 'CountryDirector' FROM a`); err != nil {
		t.Fatal(err)
	}
	r.shows("cd", "/help", "Download my role's manual", "/help/export/role/countrydirector", "!/help/manage")
	r.shows("admin", "/help", `"href":"/help/manage"`)
	const own = "/help/export/role/countrydirector"
	for _, target := range []string{own, "/help/export/role/country-director"} {
		status, name, body := r.manual("cd", target)
		if status != http.StatusOK || !strings.Contains(name, "attachment") || !strings.Contains(name, "-manual.html") || !strings.Contains(body, "Country Director Manual") ||
			!strings.Contains(body, "Watch the okapi.") || !strings.Contains(body, "HM Okapi &lt;b&gt;rules&lt;/b&gt;") {
			t.Errorf("%s: %d %s\n%s", target, status, name, shorten(body))
		}
	}
	for who, want := range map[string]int{"cceo": http.StatusForbidden, "admin": http.StatusOK} {
		if status, _, body := r.manual(who, own); status != want {
			t.Errorf("the Country Director's manual as %s: %d %s", who, status, shorten(body))
		}
	}
	if _, _, body := r.manual("cceo", "/help/export/role/cceo"); strings.Contains(body, "Okapi") || !strings.Contains(body, "CCEO Manual") {
		t.Error("a CCEO's manual holds a guide kept for Country Directors, or is not theirs")
	}
	if status, name, body := r.manual("admin", "/help/export/complete"); status != http.StatusOK || !strings.Contains(name, "edify-authorised-manual.html") || !strings.Contains(body, "Watch the okapi.") {
		t.Errorf("the complete manual: %d %s", status, name)
	}
	if status, _, _ := r.manual("cd", "/help/export/complete"); status != http.StatusForbidden {
		t.Errorf("a Country Director's complete manual answered %d", status)
	}
}
