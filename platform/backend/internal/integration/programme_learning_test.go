//go:build integration

package integration

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

const learning = "/ia/learning"

// stageLearning is twenty-four schools read in both years: twelve had a
// verified leadership visit between their readings and moved by 2, twelve
// had none and moved by 0.2.
func stageLearning(t *testing.T) (fy string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	fy = operationalYear(now)
	year, _ := strconv.Atoi(fy)
	var district, region, staff string
	if err := admin.QueryRow(ctx, `SELECT d.id, d.region_id, (SELECT sp.id FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE u.email = 'cceo@edify.org')
FROM district d JOIN region r ON r.id = d.region_id WHERE r.country = 'Uganda' ORDER BY d.id LIMIT 1`).Scan(&district, &region, &staff); err != nil {
		t.Fatal(err)
	}
	for i := range 24 {
		school := stage(t, "school", map[string]any{"school_id": fmt.Sprintf("LRN-%03d", i), "name": fmt.Sprintf("Learning school %d", i), "district_id": district, "region_id": region,
			"school_type": "client", "operational_status": "active", "account_owner_id": staff, "current_fy_ssa_status": "done"})
		visited := i < 12
		for _, reading := range []struct {
			fy    int
			on    time.Time
			score float64
		}{{year - 1, now.AddDate(0, 0, -200), 4}, {year, now.AddDate(0, 0, -2), map[bool]float64{true: 6, false: 4.2}[visited] + float64(i%12)*0.01}} {
			record := stage(t, "ssa_record", map[string]any{"school_id": school, "fy": strconv.Itoa(reading.fy), "quarter": "Q1", "date_of_ssa": reading.on,
				"average_score": reading.score, "verification_status": "confirmed", "collector_type": "staff"})
			stage(t, "ssa_score", map[string]any{"ssa_record_id": record, "intervention": "leadership", "score": reading.score})
		}
		if visited {
			stage(t, "activity", map[string]any{"school_id": school, "activity_type": "school_visit", "fy": fy, "quarter": "Q1", "delivery_type": "staff", "status": "ia_verified",
				"responsible_staff_id": staff, "planned_date": now.AddDate(0, 0, -100), "focus_intervention": "leadership"})
		}
	}
	t.Cleanup(func() {
		for _, sql := range []string{
			`DELETE FROM ssa_score WHERE ssa_record_id IN (SELECT r.id FROM ssa_record r JOIN school s ON s.id = r.school_id WHERE s.school_id LIKE 'LRN-%')`,
			`DELETE FROM ssa_record WHERE school_id IN (SELECT id FROM school WHERE school_id LIKE 'LRN-%')`,
			`DELETE FROM activity WHERE school_id IN (SELECT id FROM school WHERE school_id LIKE 'LRN-%')`,
			`DELETE FROM school WHERE school_id LIKE 'LRN-%'`,
			`DELETE FROM notification WHERE context_type = 'ImpactFinding'`,
			`DELETE FROM impact_finding`,
		} {
			if _, err := admin.Exec(ctx, sql); err != nil {
				t.Errorf("clearing up: %v", err)
			}
		}
	})
	return fy
}

func TestProgrammeLearningComparesSchoolsAndKeepsReviewedFindings(t *testing.T) {
	fy := stageLearning(t)
	r := asPeople(t)

	for _, who := range []string{"ia", "cd", "admin"} {
		r.shows(who, learning+"?view=visits", "Programme Learning", "Leadership", "significant", "Association, not proof", "Focused verified visits")
		for _, view := range []string{"training", "lending", "edtech", "findings"} {
			r.shows(who, learning+"?view="+view, "Programme Learning")
		}
	}
	r.shows("ia", learning+"?view=visits", "Record finding")
	r.shows("cd", learning+"?view=visits", "!Record finding")
	r.refuses(learning, "cceo", "partner", "accountant")

	// The figures come from the row, not the form.
	create := learning + "/findings/new?" + url.Values{"row": {"visits:leadership"}, "fy": {fy}}.Encode()
	r.opensDrawer("ia", create, "Association", "What the evidence shows")
	words := map[string]string{"row": "visits:leadership", "fy": fy, "programme": "visits", "intervention": "leadership", "statement": "Schools with a leadership visit improved more.",
		"exposed_n": "9999", "metric_snapshot": `{"exposed_n": 9999}`}
	save := learning + "/findings/new"
	r.refused(r.press("cd", save, "", words), "Only Impact Assessment records impact findings.")
	words["recommendation"] = "Plan one leadership visit a term."
	r.refused(r.press("ia", save, "", words), "Say who should act on the recommendation.")
	words["action_owner_role"], words["submit_now"] = "CountryDirector", "true"
	r.refused(r.press("ia", save, "", words), "State the limitations before submitting")
	if n := r.one(`SELECT count(*)::text FROM impact_finding`); n != "0" {
		t.Fatalf("a refused finding was kept: %s", n)
	}
	delete(words, "submit_now")
	r.kept(r.press("ia", save, "", words), "Finding saved as a draft.")
	id := r.one(`SELECT id FROM impact_finding`)
	if n, _ := strconv.Atoi(r.one(`SELECT metric_snapshot->>'exposed_n' FROM impact_finding`)); n < 12 || n == 9999 {
		t.Fatalf("the finding keeps %d schools", n)
	}
	if v := r.one(`SELECT concat_ws('|', metric_snapshot->>'verdict', metric_snapshot->>'row_key', cohort_filters->>'fy', country, status) FROM impact_finding`); v != "significant|visits:leadership|"+fy+"|Uganda|draft" {
		t.Fatalf("the finding keeps %s", v)
	}

	// Another country's finding is not there.
	other := stage(t, "impact_finding", map[string]any{"country": "Kenya", "author_id": "x", "author_role": "ImpactAssessment", "programme": "visits", "statement": "Kenya's own words",
		"status": "in_review", "metric_snapshot": "{}", "cohort_filters": "{}"})
	r.shows("ia", learning+"?view=findings", "Schools with a leadership visit", "!Kenya's own words", "Edit")
	r.shows("cd", learning+"?view=findings", "!Kenya's own words")
	r.shows("admin", learning+"?view=findings", "Kenya's own words")
	r.opensDrawer("cd", learning+"/findings/"+other, "not in your country")
	r.refused(r.press("cd", learning+"/findings/"+other, "", map[string]string{"decision": "approve"}), "not in your country")

	// The author sends it; only a second reader decides.
	path := learning + "/findings/" + id
	words["limitations"], words["submit_now"] = "One year, two readings.", "true"
	r.refused(r.press("cd", path, "", words), "Only Impact Assessment records impact findings.")
	r.kept(r.press("ia", path, "", words), "Finding submitted for review.")
	r.refused(r.press("ia", path, "", words), "revise it to change what it says")
	r.refused(r.press("ia", path, "", map[string]string{"decision": "approve"}), "You wrote this")
	r.refused(r.press("admin", path, "", map[string]string{"decision": "approve"}), "Only a second Impact Assessment officer")
	if n := r.one(`SELECT count(*)::text FROM notification n JOIN "user" u ON u.id = n.recipient_id WHERE n.context_id = '` + id + `' AND n.source_event_type = 'ia.finding.review_requested' AND u.email = 'cd@edify.org'`); n != "1" {
		t.Fatalf("the Country Director was told %s times", n)
	}
	r.opensDrawer("cd", path, "Review impact finding", "Save decision")
	r.refused(r.press("cd", path, "", map[string]string{"decision": "return"}), "Say what the author needs to change.")
	r.kept(r.press("cd", path, "", map[string]string{"decision": "return", "note": "Name the comparison schools."}), "Finding returned to its author.")
	r.shows("ia", learning+"?view=findings", "Returned: Name the comparison schools.")
	r.kept(r.press("ia", path, "", words), "Finding submitted for review.")

	// Ten presses at once decide it once.
	var wg sync.WaitGroup
	answers := make([]*screensv1.SaveDrawerResponse, 10)
	for i := range answers {
		wg.Go(func() { answers[i] = r.press("cd", path, "", map[string]string{"decision": "approve"}) })
	}
	wg.Wait()
	decided := 0
	for _, a := range answers {
		if a.GetSaved() {
			decided++
		} else if !strings.Contains(a.String(), "not in review") {
			t.Errorf("a late press said %s", a)
		}
	}
	if n := r.one(`SELECT count(*)::text FROM audit_log WHERE subject_id = '` + id + `' AND action = 'ia.finding.approved'`); decided != 1 || n != "1" {
		t.Fatalf("approved %d times, %s recorded", decided, n)
	}
	if v := r.one(`SELECT review_basis FROM impact_finding WHERE id = '` + id + `'`); v != "cd_fallback" {
		t.Fatalf("reviewed as %q", v)
	}

	// The approved finding stands until its revision is approved.
	r.kept(r.press("ia", path, "", map[string]string{"revise": "1"}), "Revision started as a draft.")
	r.refused(r.press("ia", path, "", map[string]string{"revise": "1"}), "A revision of this finding is already open.")
	next := r.one(`SELECT id FROM impact_finding WHERE metric_snapshot->>'supersedes_finding_id' = '` + id + `'`)
	r.kept(r.press("ia", learning+"/findings/"+next, "", words), "Finding submitted for review.")
	if v := r.one(`SELECT status FROM impact_finding WHERE id = '` + id + `'`); v != "approved" {
		t.Fatalf("the approved finding is %q while its revision waits", v)
	}
	r.kept(r.press("cd", learning+"/findings/"+next, "", map[string]string{"decision": "approve"}), "Finding approved.")
	if v := r.one(`SELECT status FROM impact_finding WHERE id = '` + id + `'`); v != "superseded" {
		t.Fatalf("the earlier finding is %q", v)
	}
}
