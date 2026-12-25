//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
)

// A policy goes from its file to its readers' answers in Go: uploaded and
// submitted by HR, reviewed by somebody else, published to its audience
// (a PDF rendition, a Help article, a pending answer and a notice for each),
// read with its time counted, declined and then accepted, and replaced by a
// version everyone must answer again. Nobody outside its audience can tell
// that it exists.
func TestAPolicyGoesFromItsFileToItsReadersAnswers(t *testing.T) {
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := admin.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	clear := func() {
		for _, sql := range []string{
			`DELETE FROM notification WHERE context_type LIKE 'document%'`,
			`DELETE FROM document_comment`, `DELETE FROM document_engagement_session`, `DELETE FROM document_acknowledgement`,
			`UPDATE document_asset SET current_version_id = NULL, help_article_id = NULL WHERE id = 'dl-doc'`,
			`DELETE FROM document_version WHERE document_id = 'dl-doc'`, `DELETE FROM document_audience_rule WHERE document_id = 'dl-doc'`,
			`DELETE FROM document_asset WHERE id = 'dl-doc'`,
			`DELETE FROM help_center_helparticleroleaccess WHERE article_id IN (SELECT id FROM help_center_helparticle WHERE slug LIKE 'doc-dl-travel%')`,
			`DELETE FROM help_center_helparticle WHERE slug LIKE 'doc-dl-travel%'`} {
			if _, err := admin.Exec(ctx, sql); err != nil {
				t.Errorf("%s: %v", sql, err)
			}
		}
	}
	var answers int
	if err := admin.QueryRow(ctx, `SELECT count(*) FROM document_acknowledgement`).Scan(&answers); err != nil || answers != 0 {
		t.Fatalf("the seed has %d answers of its own (%v): this test would remove them", answers, err)
	}
	clear()
	t.Cleanup(clear)

	hr, cd, reader := userIDOf(t, "hr@edify.org"), userIDOf(t, "cd@edify.org"), userIDOf(t, "cceo1@edify.org")
	exec(`INSERT INTO document_asset (id, created_at, updated_at, title, slug, description, document_type, category, owner_id, country,
  confidentiality, status, acknowledgement_required, agreement_required, comment_required, agreement_statement, acknowledgement_reason,
  blocks_application_access, require_reacknowledgement_on_new_version, acknowledgement_due_days, download_allowed, print_allowed,
  help_visible, help_category, help_keywords, created_by, required_reading_minutes)
VALUES ('dl-doc', now(), now(), 'DL Travel Policy', 'dl-travel-policy', 'How we travel.', 'policy', '', $1, '', 'internal', 'draft', true, true,
  false, 'I agree to travel safely.', 'Safety on the road.', true, true, 7, true, true, true, '', '["travel"]', $1, 2)`, hr)
	exec(`INSERT INTO document_audience_rule (id, created_at, updated_at, document_id, role, country, region_id, team_lead_staff_id, partner_id, project_id, user_id)
VALUES ('dl-rule', now(), now(), 'dl-doc', 'CCEO', '', '', '', '', '', '')`)

	hrToken := token(t, hr, "HumanResources", time.Hour)
	cdToken := token(t, cd, "CountryDirector", time.Hour)
	readerToken := token(t, reader, "CCEO", time.Hour)
	outsider := token(t, userIDOf(t, "accountant@edify.org"), "Accountant", time.Hour)
	pages := screensv1connect.NewPageScreenServiceClient(http.DefaultClient, baseURL)
	drawers := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL)
	const viewer, manage = "/documents/dl-travel-policy/", "/documents/dl-travel-policy/manage"
	page := func(bearer, path string) *screensv1.GetPageResponse {
		t.Helper()
		a, err := pages.GetPage(ctx, authed(&screensv1.GetPageRequest{Path: path}, bearer))
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return a.Msg
	}
	refusedPage := func(bearer, path string) {
		t.Helper()
		if a, err := pages.GetPage(ctx, authed(&screensv1.GetPageRequest{Path: path}, bearer)); err == nil {
			t.Fatalf("%s opened: %v", path, a.Msg.GetHeader())
		}
	}
	save := func(bearer, path, form string, values map[string]string) (string, string) {
		t.Helper()
		a, err := drawers.SaveDrawer(ctx, authed(&screensv1.SaveDrawerRequest{Path: path, Form: form, Values: values}, bearer))
		if err != nil {
			t.Fatalf("saving %s %s: %v", path, form, err)
		}
		if a.Msg.GetSaved() {
			return a.Msg.GetMessage(), a.Msg.GetRedirect()
		}
		return "refused: " + a.Msg.GetError(), ""
	}
	want := func(got, wanted string) {
		t.Helper()
		if got != wanted {
			t.Fatalf("got %q, want %q", got, wanted)
		}
	}
	key := func(bearer, action string) string {
		t.Helper()
		for _, b := range page(bearer, manage).GetBlocks() {
			if f := b.GetForm(); strings.HasPrefix(f.GetKey(), "document/"+action) && f.GetCanSave() {
				return f.GetKey()
			}
		}
		t.Fatalf("the Manage page offers no %s", action)
		return ""
	}
	call := func(method, bearer, path string, contentType string, body io.Reader) (int, http.Header, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, baseURL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+bearer)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		got, _ := io.ReadAll(res.Body)
		return res.StatusCode, res.Header, got
	}
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewGray(image.Rect(0, 0, 40, 30))); err != nil {
		t.Fatal(err)
	}
	stage := func(name, mime string, content []byte) string {
		t.Helper()
		var form bytes.Buffer
		w := multipart.NewWriter(&form)
		part, _ := w.CreatePart(textproto.MIMEHeader{"Content-Disposition": {`form-data; name="file"; filename="` + name + `"`}, "Content-Type": {mime}})
		_, _ = part.Write(content)
		_ = w.Close()
		status, _, answer := call("POST", hrToken, "/api/v1/files/stage?for=document", w.FormDataContentType(), &form)
		var staged struct{ ID string }
		if err := json.Unmarshal(answer, &staged); err != nil || status != 200 || staged.ID == "" {
			t.Fatalf("staging %s: %d %s", name, status, answer)
		}
		return staged.ID
	}
	one := func(sql string, args ...any) string {
		t.Helper()
		var v string
		if err := admin.QueryRow(ctx, sql, args...).Scan(&v); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return v
	}

	// A draft reaches nobody, and only those who administer policies see it.
	refusedPage(readerToken, viewer)
	refusedPage(readerToken, manage)
	refusedPage(outsider, viewer)
	said, _ := save(hrToken, manage, "document/submit", nil)
	want(said, "refused: Upload a file before submitting for review.")

	// HR uploads the file and submits it; somebody else must review it.
	version := map[string]string{"file": stage("travel.png", "image/png", picture.Bytes()), "effective_date": "2026-12-01", "material_change": "on"}
	said, _ = save(hrToken, manage, "document/new-version", version)
	want(said, "Version 1 uploaded. Submit it for review when it is ready — the published version stays live until this one is published.")
	said, _ = save(hrToken, manage, "document/new-version", version)
	want(said, "refused: The file you chose is no longer waiting. Choose it again.")
	said, _ = save(readerToken, manage, "document/submit", nil)
	want(said, "refused: You cannot manage documents.")
	said, _ = save(hrToken, manage, key(hrToken, "submit"), nil)
	want(said, "Submitted for review.")
	said, _ = save(hrToken, manage, key(hrToken, "approve"), nil)
	want(said, "refused: You uploaded this version, so someone else must review it.")
	said, _ = save(cdToken, manage, "document/publish", nil)
	want(said, "refused: Cannot publish — still missing: review decision")
	said, _ = save(cdToken, manage, key(cdToken, "approve"), map[string]string{"note": "Clear."})
	want(said, "Approved — ready to publish.")
	said, _ = save(cdToken, manage, key(cdToken, "publish"), nil)
	want(said, "Published.")
	want(one(`SELECT d.status || ' ' || v.preview_status || ' ' || v.page_count FROM document_asset d JOIN document_version v ON v.id = d.current_version_id WHERE d.id = 'dl-doc'`), "published ready 1")
	want(one(`SELECT string_agg(r.role, ',') FROM help_center_helparticleroleaccess r JOIN help_center_helparticle a ON a.id = r.article_id
  JOIN document_asset d ON d.help_article_id = a.id WHERE d.id = 'dl-doc' AND a.state = 'published' AND a.slug = 'doc-dl-travel-policy'`), "CCEO")
	want(one(`SELECT (count(*) = (SELECT count(*) FROM "user" WHERE active_role = 'CCEO' AND is_active AND deleted_at IS NULL))::text
  FROM document_acknowledgement WHERE document_id = 'dl-doc' AND state = 'pending' AND due_date IS NOT NULL`), "true")
	want(one(`SELECT (count(*) > 0)::text FROM notification WHERE recipient_id = $1 AND source_event_type = 'documents.policy_published'`, reader), "true")

	// Its reader opens it; its time is counted, and no more than has passed.
	r := page(readerToken, viewer).GetBlocks()[1].GetReader()
	if !r.GetRequired() || r.GetPreviewHref() != "/api/documents/dl-travel-policy/preview" || r.GetRequiredSeconds() != 120 || !strings.HasPrefix(r.GetReason(), "Safety on the road. Due ") {
		t.Fatalf("the reader's page: %v", r)
	}
	refusedPage(outsider, viewer)
	for _, path := range []string{"preview", "download"} {
		if status, _, _ := call("GET", outsider, "/api/v1/documents/dl-travel-policy/"+path, "", nil); status != 404 {
			t.Fatalf("an outsider's %s: %d", path, status)
		}
	}
	status, header, body := call("GET", readerToken, "/api/v1/documents/dl-travel-policy/preview", "", nil)
	if status != 200 || header.Get("Content-Type") != "application/pdf" || !bytes.HasPrefix(body, []byte("%PDF-")) {
		t.Fatalf("the preview: %d %v", status, header)
	}
	status, header, body = call("GET", readerToken, "/api/v1/documents/dl-travel-policy/download", "", nil)
	if status != 200 || !strings.Contains(header.Get("Content-Disposition"), "travel.png") || !bytes.Equal(body, picture.Bytes()) {
		t.Fatalf("the download: %d %v", status, header)
	}
	if status, _, _ := call("POST", readerToken, "/api/v1/documents/dl-travel-policy/print", "", nil); status != 200 {
		t.Fatalf("the print: %d", status)
	}
	beat := func(bearer string, claimed string) (int, int) {
		t.Helper()
		status, _, answer := call("POST", bearer, "/api/v1/document-engagement/"+r.GetVersionId(), "application/json",
			strings.NewReader(`{"page": 1, "active_delta_seconds": `+claimed+`}`))
		var got struct {
			Active int `json:"active_seconds"`
		}
		_ = json.Unmarshal(answer, &got)
		return status, got.Active
	}
	if status, _ := beat(outsider, "5"); status != 404 {
		t.Fatalf("an outsider's heartbeat: %d", status)
	}
	beat(readerToken, "0")
	if _, active := beat(readerToken, "9999"); active < 1 || active > 4 {
		t.Fatalf("a claim of hours credited %d seconds", active)
	}
	exec(`UPDATE document_engagement_session SET last_heartbeat_at = now() - interval '100 seconds' WHERE user_id = $1`, reader)
	if _, active := beat(readerToken, "9999"); active < 21 || active > 24 {
		t.Fatalf("one heartbeat credited more than its interval: %d", active)
	}
	want(one(`SELECT download_initiated::text || print_initiated::text || viewer_completed::text || (active_reading_seconds > 20)::text
  FROM document_acknowledgement WHERE document_id = 'dl-doc' AND user_id = $1`, reader), "truetruetruetrue")

	// Declining needs a reason and tells HR; the answer may then be changed.
	mine := "/api/documents/acknowledge/" + one(`SELECT id FROM document_acknowledgement WHERE document_id = 'dl-doc' AND user_id = $1`, reader)
	said, _ = save(hrToken, "/policy-agreement", mine, map[string]string{"choice": "agree"})
	want(said, "refused: You can only answer your own acknowledgement.")
	said, _ = save(readerToken, "/policy-agreement", mine, map[string]string{"choice": "disagree"})
	want(said, "refused: Please tell us why you disagree.")
	said, next := save(readerToken, "/policy-agreement", mine, map[string]string{"choice": "disagree", "comment": "Night travel is unclear."})
	want(said, "Your disagreement has been recorded and sent to HR. You can change your answer at any time.")
	want(next, "/policy-agreement/restricted")
	want(one(`SELECT string_agg(DISTINCT source_event_type, ',') FROM notification WHERE recipient_id = $1`+
		` AND context_type IN ('document_comment', 'document_acknowledgement')`, hr), "documents.comment_submitted,documents.policy_disagreed")
	var change *screensv1.PageForm
	for _, b := range page(readerToken, "/policy-agreement/restricted").GetBlocks() {
		if f := b.GetForm(); f.GetKey() == mine && f.GetCanSave() {
			change = f
		}
	}
	if change == nil {
		t.Fatal("the policy response page offers no way to change the answer")
	}
	said, next = save(readerToken, "/policy-agreement/restricted", mine, map[string]string{"comment": "Thank you, clear now."})
	want(said, "Thank you — “DL Travel Policy” is recorded.")
	// The two onboarding agreements became theirs to answer, in order.
	want(next, "/documents/edify-safeguarding-policy/")
	want(one(`SELECT state || ' ' || statement FROM document_acknowledgement WHERE document_id = 'dl-doc' AND user_id = $1`, reader), "agreed I agree to travel safely.")

	// The Policy Agreement Center opens the first of them; both are accepted.
	if to := page(readerToken, "/policy-agreement").GetRedirect(); to != "/documents/edify-safeguarding-policy/" {
		t.Fatalf("the Policy Agreement Center leads to %q", to)
	}
	accept := func(path string) string {
		t.Helper()
		for _, b := range page(readerToken, path).GetBlocks() {
			if f := b.GetForm(); strings.HasSuffix(f.GetKey(), "/agree") {
				_, next := save(readerToken, path, f.GetKey(), nil)
				return next
			}
		}
		t.Fatalf("%s asks for no answer", path)
		return ""
	}
	want(accept("/documents/edify-safeguarding-policy/"), "/documents/edify-apostles-creed/")
	want(accept("/documents/edify-apostles-creed/"), "/home")

	// A material second version supersedes the answer and asks again.
	said, _ = save(hrToken, manage, "document/new-version", map[string]string{"file": stage("deck.pptx",
		"application/vnd.openxmlformats-officedocument.presentationml.presentation", []byte("PK\x03\x04 deck")), "effective_date": "2026-12-20", "material_change": "on"})
	want(said, "Version 2 uploaded. Submit it for review when it is ready — the published version stays live until this one is published.")
	want(one(`SELECT v.version_number::text FROM document_asset d JOIN document_version v ON v.id = d.current_version_id WHERE d.id = 'dl-doc'`), "1")
	said, _ = save(cdToken, manage, key(cdToken, "approve"), nil)
	want(said, "Approved — ready to publish.")
	said, _ = save(cdToken, manage, key(cdToken, "publish"), nil)
	want(said, "Published.")
	want(one(`SELECT string_agg(v.version_number || a.state, ' ' ORDER BY v.version_number) FROM document_acknowledgement a JOIN document_version v ON v.id = a.version_id
  WHERE a.document_id = 'dl-doc' AND a.user_id = $1`, reader), "1superseded 2pending")
	want(one(`SELECT a.version::text || ' ' || (SELECT count(*) FROM help_center_helparticle WHERE slug LIKE 'doc-dl-travel%') FROM help_center_helparticle a WHERE a.slug = 'doc-dl-travel-policy'`), "2 1")
	attest := "/api/documents/attest/" + one(`SELECT a.id FROM document_acknowledgement a JOIN document_asset d ON d.current_version_id = a.version_id WHERE d.id = 'dl-doc' AND a.user_id = $1`, reader)
	said, _ = save(readerToken, "/policy-agreement", attest, map[string]string{"note": "Read a printed copy."})
	want(said, "Recorded that you reviewed this outside the viewer.")
	want(one(`SELECT string_agg(DISTINCT action, ' ') FROM audit_log WHERE action IN ('documents.opened', 'documents.policy_disagreed', 'documents.policy_agreed',
  'documents.published', 'documents.review_completed', 'documents.version_uploaded', 'documents.download_initiated', 'documents.print_initiated')`),
		"documents.download_initiated documents.opened documents.policy_agreed documents.policy_disagreed documents.print_initiated documents.published documents.review_completed documents.version_uploaded")
}
