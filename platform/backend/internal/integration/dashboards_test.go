//go:build integration

package integration

import (
	"archive/zip"
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// The dashboards of the Regional Lead, the Project Coordinator and the
// Regional HR Director (docs/migration/201-review-help-dashboards-in-go.md).

func openDashboards(t *testing.T) recordPages {
	t.Helper()
	runSQL(t, "testdata/dashboards_clear.sql")
	runSQL(t, "testdata/dashboards.sql")
	t.Cleanup(func() { runSQL(t, "testdata/dashboards_clear.sql") })
	return asPeople(t)
}

func (r recordPages) lacks(who, path string, texts ...string) {
	r.Helper()
	page, err := r.get(who, path)
	if err != nil {
		r.Fatalf("%s as %s: %v", path, who, err)
	}
	for _, text := range texts {
		if strings.Contains(page, text) {
			r.Errorf("%s as %s shows %q", path, who, text)
		}
	}
}

// report downloads the dashboard's report.
func (r recordPages) report(who string, query url.Values) (int, string, []byte) {
	r.Helper()
	query.Set("target", "/dashboard")
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+"/api/v1/quick-export?"+query.Encode(), nil)
	req.Header.Set("Authorization", "Bearer "+r.tokens[who])
	answer, err := http.DefaultClient.Do(req)
	if err != nil {
		r.Fatal(err)
	}
	defer func() { _ = answer.Body.Close() }()
	body, _ := io.ReadAll(answer.Body)
	return answer.StatusCode, answer.Header.Get("Content-Disposition"), body
}

func TestTheHRDashboardCountsEachRegisterOnce(t *testing.T) {
	r := openDashboards(t)
	staff := r.one(`SELECT count(*)::text FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.deleted_at IS NULL AND u.deleted_at IS NULL AND u.is_active AND sp.onboarding_state <> 'exited'`)
	r.shows("hr", "/dashboard", "Regional HR Director Dashboard", " · "+staff+" staff", "Leadership attention required", "1 serious safety incident open",
		"1 case awaiting triage", "Low staff morale in Uganda", "employment-law obligations unmet", "Start a programme action", "/recruitment/new", "/dashboard?export=xlsx")
	r.shows("hr", "/dashboard?view=staffing", "Staffing by country", "1 replacement", "median 20 days to hire", "1 left, 1 voluntary", "Workforce through the year")
	r.shows("hr", "/dashboard?view=talent", "Review cycle", "1 formal · 1 informal", "Professional development", "0 to sign off")
	r.shows("hr", "/dashboard?view=wellbeing", "Quagga pulse · 5 anonymous answers", "2.4 of 5", "My workload is manageable. · 1.0", "4 answers so far",
		"1 disciplinary · 1 grievance or dispute · 1 high or critical", "1 near miss reported")
	answered := r.one(`SELECT count(*) FILTER (WHERE a.state = 'agreed') || ' of ' || count(*) || ' asked' FROM document_acknowledgement a
JOIN document_asset d ON d.current_version_id = a.version_id JOIN "user" u ON u.id = a.user_id WHERE d.document_type IN ('policy', 'manual') AND u.is_active`)
	r.shows("hr", "/dashboard?view=compliance", "Quagga permit", "Policies", answered)
	r.shows("hr", "/dashboard?view=rewards", "2 days of approved leave", "Coverage clashes", "Sick leave", "1 in HR review", "Headcount by role")
	r.shows("hr", "/dashboard?view=map", "Delivery by sub-region", "Average SSA")
	// A figure never names the person, the case or the pay behind it, and a
	// survey under five answers shows no score.
	r.lacks("hr", "/dashboard", "Quagga secret", "Quagga comment", "987654321", "Quagga new pulse", "Quagga One")
	// A filter outside the reader's reach is ignored, not obeyed.
	r.shows("hr", "/dashboard?country=Atlantis&department=Nowhere&view=nonsense", " · "+staff+" staff", "Staffing by country")
}

func TestTheHRReportHoldsCountsAndOnlyHRMayTakeIt(t *testing.T) {
	r := openDashboards(t)
	status, name, body := r.report("hr", url.Values{"export": {"csv"}})
	if status != http.StatusOK || !strings.Contains(name, "hr_director_dashboard_fy") || !strings.Contains(name, ".csv") {
		t.Fatalf("the report answered %d as %q", status, name)
	}
	for _, line := range []string{"Section,Metric,Value,Context", "Staffing by country,Voluntary exits this FY,1,", "Recruitment pipeline,Hired this FY,1,",
		"Wellbeing by country,Morale score (of 5),2.4,", "Employment compliance,Quagga permit: expired,1,"} {
		if !strings.Contains(string(body), line) {
			t.Errorf("the report lacks %q", line)
		}
	}
	for _, person := range []string{"Quagga One", "Quagga secret", "987654321"} {
		if strings.Contains(string(body), person) {
			t.Errorf("the report names %q", person)
		}
	}
	status, name, body = r.report("hr", url.Values{"export": {"xlsx"}})
	if status != http.StatusOK || !strings.Contains(name, ".xlsx") {
		t.Fatalf("the workbook answered %d as %q", status, name)
	}
	if _, err := zip.NewReader(strings.NewReader(string(body)), int64(len(body))); err != nil {
		t.Errorf("the workbook does not open: %v", err)
	}
	for _, who := range []string{"cceo", "cd", "coordinator", "regional-lead", "partner"} {
		if status, _, _ := r.report(who, url.Values{"export": {"xlsx"}}); status == http.StatusOK {
			t.Errorf("%s took the HR report", who)
		}
	}
}

func TestTheCoordinatorsDashboardQueuesTheirProjectsWork(t *testing.T) {
	r := openDashboards(t)
	r.shows("coordinator", "/dashboard", "Project Delivery", "Active projects", "Waiting on you", "Day completion", "/dashboard?view=operations", "Your next activity", "School Visit")
	r.lacks("coordinator", "/dashboard", "school_visit")
	r.shows("coordinator", "/dashboard?view=operations", "What needs my attention today?", "Returned for correction", "/my-plan/dbback", "Overdue activity", "/my-plan/dblate",
		"Quagga urgent", "Next milestone", "Go to Planning", "Quagga purpose", "Your projects")
	// Two notices leading to one place are one thing to do; finished work and
	// another person's work are nobody's to do here.
	r.lacks("coordinator", "/dashboard?view=operations", "Quagga twice", "/my-plan/dbdone", "/my-plan/dbclash")
	r.shows("coordinator", "/dashboard?view=map", "Delivery by sub-region")
}

func TestTheRegionalLeadsDashboardReadsTheirRegion(t *testing.T) {
	r := openDashboards(t)
	r.shows("regional-lead", "/dashboard", "Regional pulse", "Programme Lead", "SSA needs by country", "Regional priorities")
	r.shows("regional-lead", "/dashboard?view=coaching", "Coaching")
	r.shows("regional-lead", "/dashboard?view=programmes", "Trainings by SSA need", "School networks and PLCs")
	r.shows("regional-lead", "/dashboard?view=reporting", "report")
	// The workspace opens only to someone appointed to a region.
	appointed := r.one(`SELECT EXISTS (SELECT 1 FROM org_structure.appointment a JOIN "user" u ON u.id = a.user_id WHERE u.email = 'regional-lead@edify.org')::text`)
	if appointed == "false" {
		r.lacks("regional-lead", "/dashboard", "/regional/workspace")
	}
}
