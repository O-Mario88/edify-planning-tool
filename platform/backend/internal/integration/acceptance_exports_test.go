//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// listed asks for one of the lists that has its own Export buttons, as the
// web does, and returns the file's rows above its description, without the
// headings.
func (r recordPages) listed(who, kind string, filters map[string]string) (headings []string, rows [][]string, about string) {
	r.Helper()
	res := r.asksFor(who, kind, filters)
	defer func() { _ = res.Body.Close() }()
	file, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK {
		r.Fatalf("%s as %s: %d %s", kind, who, res.StatusCode, shorten(string(file)))
	}
	list, described, _ := strings.Cut(string(file), "\r\n\r\nAbout this file")
	all, err := csv.NewReader(strings.NewReader(list)).ReadAll()
	if err != nil || len(all) == 0 {
		r.Fatalf("%s as %s is not a list: %v\n%s", kind, who, err, shorten(list))
	}
	return all[0], all[1:], described
}

func (r recordPages) asksFor(who, kind string, filters map[string]string) *http.Response {
	r.Helper()
	body, _ := json.Marshal(map[string]any{"kind": kind, "format": "csv", "filters": filters, "inline": true})
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, baseURL+"/api/v1/exports", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+r.tokens[who])
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		r.Fatal(err)
	}
	return res
}

func column(headings []string, rows [][]string, name string) []string {
	at := slices.Index(headings, name)
	out := []string{}
	for _, row := range rows {
		if at >= 0 {
			out = append(out, row[at])
		}
	}
	slices.Sort(out)
	return out
}

func (r recordPages) texts(sql string, args ...any) []string {
	r.Helper()
	rows, err := admin.Query(context.Background(), sql, args...)
	if err != nil {
		r.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			r.Fatal(err)
		}
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

// TestAFileHoldsOnlyWhatItsReaderMayOpen is brief section 23: an export
// matches the records and the access of the person who asked for it, names
// each school by its School ID, and says what it is.
func TestAFileHoldsOnlyWhatItsReaderMayOpen(t *testing.T) {
	r := asPeople(t)
	ctx := context.Background()
	const secret = "JRN restricted incident at another team's school"
	if _, err := admin.Exec(ctx, `INSERT INTO daily_debrief (created_at, updated_at, id, fy, date, submitted_by_user_id, submitted_by_role, staff_id,
  debrief_type, kind, status, summary, title, blockers, linked_school_ids, linked_cluster_ids, linked_partner_ids, linked_project_ids, linked_activity_ids,
  environment, source, intervention_tags, is_restricted_incident, potential_champion_flag, potential_mscs_flag, potential_partner_success_flag, recommendation_status, risk_level,
  schools_planned_count, schools_reached_count, submitted_at)
SELECT now(), now(), 'jrn-restricted', '2027', now(), sp.user_id, 'CCEO', sp.id, 'field', 'daily', 'submitted', $1::text, $1::text, '{}', '{}', '{}', '{}', '{}', '{}',
  '', 'web', '{}', true, false, false, false, 'none', 'high', 0, 0, now()
FROM staff_profile sp JOIN staff_supervisor_assignment a ON a.supervisee_id = sp.id
WHERE a.supervisor_id <> (SELECT id FROM staff_profile WHERE user_id = (SELECT id FROM "user" WHERE email = 'pl1@edify.org')) ORDER BY sp.id LIMIT 1`, secret); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(ctx, `DELETE FROM daily_debrief WHERE id = 'jrn-restricted'`) })
	for who, reads := range map[string]bool{"admin": true, "pl1": false, "ia": false} {
		headings, rows, _ := r.listed(who, "debriefs", nil)
		if got := slices.Contains(column(headings, rows, "Summary"), secret); got != reads {
			t.Errorf("the restricted incident in %s's file: %v, want %v", who, got, reads)
		}
	}

	all := r.texts(`SELECT s.school_id FROM school s WHERE s.deleted_at IS NULL AND s.operational_status IN ('active','reopened')`)
	headings, rows, about := r.listed("ia", "school_directory", nil)
	if got := column(headings, rows, "School ID"); len(all) == 0 || !slices.Equal(got, all) {
		t.Errorf("the directory file holds %d schools, the country %d", len(got), len(all))
	}
	for _, want := range []string{"Report,School Directory", "Period,October 20", "Financial year,FY ", "Country,", "Covers,What ", "Downloaded,", "Records in this file,"} {
		if !strings.Contains(about, want) {
			t.Errorf("the file does not say %q: %s", want, about)
		}
	}
	// The completed work is what the pages show as completed: work the
	// accountant has confirmed or closed is still completed.
	complete := r.texts(`SELECT a.id FROM activity a JOIN school s ON s.id = a.school_id WHERE s.deleted_at IS NULL AND s.operational_status IN ('active','reopened')
  AND a.deleted_at IS NULL AND a.fy = '2027' AND a.status IN ('completed','ia_verified','accountant_confirmed','closed')`)
	headings, rows, _ = r.listed("ia", "completed_visits", map[string]string{"fy": "2027"})
	if got := column(headings, rows, "Activity ID"); !slices.Equal(got, complete) {
		t.Errorf("the completed work file holds %d activities, the records %d", len(got), len(complete))
	}
	// Its filters are the page's: a sub-county or gap the page narrows by
	// narrows the file.
	_, none, _ := r.listed("ia", "school_directory", map[string]string{"q": "no school is called this"})
	if len(none) != 0 {
		t.Errorf("a search with no match still listed %d schools", len(none))
	}

	// Lists of work and clusters take in the team's schools too, and nobody else's.
	reach := r.texts(`SELECT s.school_id FROM school s JOIN staff_profile sp ON sp.id = s.account_owner_id
WHERE sp.user_id = (SELECT id FROM "user" WHERE email = 'pl1@edify.org') OR sp.id IN (SELECT a.supervisee_id FROM staff_supervisor_assignment a
  JOIN staff_profile l ON l.id = a.supervisor_id JOIN "user" u ON u.id = l.user_id WHERE u.email = 'pl1@edify.org')`)
	for _, kind := range []string{"completed_visits", "cluster_schools", "country_map_schools"} {
		headings, rows, _ := r.listed("pl1", kind, nil)
		if len(rows) == 0 {
			t.Errorf("%s gives a Program Lead nothing", kind)
		}
		for _, code := range column(headings, rows, "School ID") {
			if !slices.Contains(reach, code) {
				t.Errorf("%s gives a Program Lead school %s, which is not the team's", kind, code)
				break
			}
		}
	}

	// An officer's rights do not include data export.
	if status := r.asksFor("cceo", "school_directory", nil).StatusCode; status != http.StatusForbidden {
		t.Errorf("an officer's directory export answered %d", status)
	}

	leave := r.texts(`SELECT l.id FROM leave l JOIN staff_profile sp ON sp.id = l.staff_id JOIN "user" u ON u.id = sp.user_id WHERE u.email = 'hr@edify.org'`)
	if _, rows, _ := r.listed("hr", "leave_requests", nil); len(rows) != len(leave) {
		t.Errorf("HR's own Personal Time Off file holds %d requests, HR has %d", len(rows), len(leave))
	}

	team := r.texts(`SELECT DISTINCT u.name FROM "user" u JOIN staff_profile sp ON sp.user_id = u.id LEFT JOIN staff_supervisor_assignment a ON a.supervisee_id = sp.id
WHERE u.email = 'pl1@edify.org' OR a.supervisor_id = (SELECT sp.id FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE u.email = 'pl1@edify.org')`)
	headings, rows, _ = r.listed("pl1", "finance_weekly", nil)
	for _, name := range column(headings, rows, "For") {
		if !slices.Contains(team, name) {
			t.Errorf("a Program Lead's advances name %s, who is not in the team", name)
			break
		}
	}

	if headings, rows, _ := r.listed("pl1", "decision_log", nil); !slices.Contains(headings, "Decision") || slices.Contains(headings, "actor_id") {
		t.Errorf("the decisions file: %v, %d rows", headings, len(rows))
	}
	for who, kinds := range map[string][]string{"cd": {"clusters", "ssa_records", "escalations", "country_map_schools"}, "rvp": {"clusters", "ssa_records"}} {
		for _, kind := range kinds {
			if headings, _, _ := r.listed(who, kind, nil); len(headings) < 4 {
				t.Errorf("%s as %s has headings %v", kind, who, headings)
			}
		}
	}
}
