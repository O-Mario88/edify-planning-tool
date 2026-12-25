//go:build integration

package integration

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
)

// TestTheWeeklyReportIsGeneratedSignedAndSent walks a week through Go: the
// Lead's first visit drafts it, signing locks it, the PDF downloads and the
// email is recorded once; then the Director's country report takes it in, and
// the Regional Vice President reads that only once it is signed.
func TestTheWeeklyReportIsGeneratedSignedAndSent(t *testing.T) {
	ctx := context.Background()
	// A week no seeded debrief falls in, so nothing of the seed is replaced.
	const week = "2024-01-15"
	path := "/debriefs/weekly-report"
	clear := func() {
		for _, sql := range []string{
			`DELETE FROM weekly_debrief_report_distribution WHERE report_id IN (SELECT id FROM weekly_debrief_report WHERE week_start = $1::date)`,
			`DELETE FROM weekly_debrief_report WHERE week_start = $1::date`,
		} {
			if _, err := admin.Exec(ctx, sql, week); err != nil {
				t.Error(err)
			}
		}
		if _, err := admin.Exec(ctx, `DELETE FROM daily_debrief WHERE id = 'weekly-act-1'`); err != nil {
			t.Error(err)
		}
	}
	clear()
	t.Cleanup(clear)

	lead, director, vice := "pl1@edify.org", "cd@edify.org", "rvp@edify.org"
	leadID := userIDOf(t, lead)
	pages := screensv1connect.NewPageScreenServiceClient(http.DefaultClient, baseURL)
	drawers := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL)
	tokens := map[string]string{}
	for email, role := range map[string]string{lead: "Program Lead", director: "CountryDirector", vice: "RegionalVicePresident"} {
		tokens[email] = token(t, userIDOf(t, email), role, time.Hour)
	}
	if _, err := admin.Exec(ctx, `INSERT INTO daily_debrief (id, created_at, updated_at, submitted_at, fy, date, submitted_by_user_id,
  submitted_by_role, debrief_type, status, kind, blockers, linked_school_ids, linked_cluster_ids, linked_partner_ids,
  linked_project_ids, linked_activity_ids, environment, source, intervention_tags, is_restricted_incident, potential_champion_flag,
  potential_mscs_flag, potential_partner_success_flag, recommendation_status, risk_level, title, challenges_faced)
VALUES ('weekly-act-1', now(), now(), now(), '2024', '2024-01-16T09:00:00Z', $1, 'Program Lead', 'field', 'submitted', 'daily',
  '{}', '{}', '{}', '{}', '{}', '{}', 'office', 'web', '{}', false, false, false, false, 'none', 'low', 'Day',
  'The road was impassable and transport was late.')`, leadID); err != nil {
		t.Fatal(err)
	}

	save := func(user, form string, values map[string]string) *screensv1.SaveDrawerResponse {
		t.Helper()
		answer, err := drawers.SaveDrawer(ctx, authed(&screensv1.SaveDrawerRequest{Path: path, Form: form + "/" + week, Values: values}, tokens[user]))
		if err != nil {
			t.Fatalf("%s: %v", form, err)
		}
		return answer.Msg
	}
	forms := func(user string) []string {
		t.Helper()
		answer, err := pages.GetPage(ctx, authed(&screensv1.GetPageRequest{Path: path, Query: map[string]string{"week": week}}, tokens[user]))
		if err != nil {
			t.Fatal(err)
		}
		keys := []string{}
		for _, b := range answer.Msg.GetBlocks() {
			if f := b.GetForm(); f != nil {
				keys = append(keys, strings.TrimSuffix(f.GetKey(), "/"+week))
			}
		}
		return keys
	}
	want := func(user, name string, keys ...string) {
		t.Helper()
		if got := forms(user); strings.Join(got, ",") != strings.Join(keys, ",") {
			t.Errorf("%s: forms = %v, want %v", name, got, keys)
		}
	}

	want(lead, "the lead's first visit", "weekly-report-generate", "weekly-report-sign")
	if got := save(vice, "weekly-report-generate", nil); got.GetSaved() || got.GetError() != "Your role cannot generate reports." {
		t.Errorf("the Vice President generated: %v", got)
	}
	if got := save(lead, "weekly-report-email", map[string]string{"to": "a@example.test"}); !got.GetSaved() {
		t.Errorf("emailing the draft: %v", got) // the existing service sends a draft too
	}
	if got := save(lead, "weekly-report-sign", map[string]string{"commentary": "Roads first."}); !got.GetSaved() {
		t.Fatalf("signing: %v", got)
	}
	if got := save(lead, "weekly-report-sign", nil); got.GetError() != "This report is already finalized." {
		t.Errorf("signing twice: %v", got)
	}
	want(lead, "the signed report", "weekly-report-email")
	to := map[string]string{"to": "one@example.test, two@example.test"}
	if got := save(lead, "weekly-report-email", to); !got.GetSaved() {
		t.Errorf("emailing: %v", got)
	}
	if got := save(lead, "weekly-report-email", to); got.GetError() != "This report was just sent to those recipients." {
		t.Errorf("emailing twice: %v", got)
	}
	if got := save(lead, "weekly-report-email", map[string]string{"to": " , "}); got.GetError() != "Add at least one recipient." {
		t.Errorf("emailing nobody: %v", got)
	}

	download, _ := http.NewRequestWithContext(ctx, http.MethodGet,
		baseURL+"/api/v1/quick-export?target=/debriefs/weekly-report/pdf&week="+week, nil)
	download.Header.Set("Authorization", "Bearer "+tokens[lead])
	res, err := http.DefaultClient.Do(download)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK || !bytes.HasPrefix(body, []byte("%PDF")) {
		t.Errorf("the PDF answered %d: %.80s", res.StatusCode, body)
	}
	var checked bool
	if err := admin.QueryRow(ctx, `SELECT pdf_checksum <> '' AND signed_at IS NOT NULL AND commentary = 'Roads first.'
FROM weekly_debrief_report WHERE week_start = $1::date AND scope_id = $2`, week, leadID).Scan(&checked); err != nil || !checked {
		t.Errorf("the signed report is not as signed: %v %v", checked, err)
	}

	want(vice, "before the country report")
	want(director, "the Director's first visit", "weekly-report-generate", "weekly-report-sign")
	var included, clusters int
	if err := admin.QueryRow(ctx, `SELECT (snapshot->'totals'->>'pl_reports_included')::int, jsonb_array_length(snapshot->'clusters')
FROM weekly_debrief_report WHERE week_start = $1::date AND scope_kind = 'country'`, week).Scan(&included, &clusters); err != nil {
		t.Fatal(err)
	}
	if included != 1 || clusters == 0 {
		t.Errorf("the country report has %d lead reports and %d themes", included, clusters)
	}
	want(vice, "while it is a draft")
	if got := save(director, "weekly-report-sign", nil); !got.GetSaved() {
		t.Fatalf("the Director signing: %v", got)
	}
	want(vice, "once signed", "weekly-report-email")
}
