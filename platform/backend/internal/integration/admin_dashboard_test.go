//go:build integration

package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
)

// The Admin's dashboard puts the platform's own work first: a critical item
// leads to its incident, and the business overview counts today's work.
func TestTheAdminDashboardStartsWithPlatformWork(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	incident := stage(t, "admin_system_incident", map[string]any{"reference": "INC-990001", "title": "Sign-in is failing", "severity": "critical",
		"status": "open", "category": "security", "last_detected_at": now, "occurrence_count": 3})
	stage(t, "admin_ops_work_item", map[string]any{"reference": "OPS-990001", "title": "Restore sign-in", "severity": "critical", "status": "backlog",
		"category": "security", "incident_id": incident, "next_action": "Acknowledge Incident", "due_date": now.AddDate(0, 0, -2)})
	stage(t, "activity", map[string]any{"activity_type": "school_visit", "fy": operationalYear(now), "quarter": "Q1", "delivery_type": "staff",
		"status": "scheduled", "planned_date": now, "scheduled_date": now})

	pages := screensv1connect.NewPageScreenServiceClient(http.DefaultClient, baseURL)
	open := func(who string, query map[string]string) *screensv1.GetPageResponse {
		t.Helper()
		req := connect.NewRequest(&screensv1.GetPageRequest{Path: "/dashboard", Query: query})
		req.Header().Set("Authorization", "Bearer "+sessionOf(t, who, seededPassword).GetAccessToken())
		got, err := pages.GetPage(ctx, req)
		if err != nil {
			t.Fatalf("%s: %v", who, err)
		}
		return got.Msg
	}
	page := open("admin@edify.org", nil)
	figures := map[string]string{}
	for _, b := range page.GetBlocks() {
		for _, m := range b.GetStrip().GetMetrics() {
			figures[b.GetStrip().GetTitle()+"/"+m.GetLabel()] = m.GetValue()
		}
	}
	for _, label := range []string{"Critical Incidents", "Open Security Alerts", "Overdue Admin Work"} {
		if v := figures["Platform operations summary/"+label]; v == "" || v == "0" {
			t.Errorf("%s reads %q", label, v)
		}
	}
	if v := figures["Execution Summary/This Week"]; v == "" || v == "0" {
		t.Errorf("this week's work reads %q", v)
	}
	words := wordsOf(page)
	for _, want := range []string{"OPS-990001 · Restore sign-in", "/admin-ops/incidents/" + incident, "Acknowledge Incident", "3×", "Priority Schools",
		"Cluster Performance", "SSA Performance Snapshot", "Next Recommended Action", "Resolve critical platform work"} {
		if !strings.Contains(words, want) {
			t.Errorf("the dashboard does not say %q", want)
		}
	}
	if words := wordsOf(open("admin@edify.org", map[string]string{"progress_period": "fy"})); !strings.Contains(words, "FY "+operationalYear(now)) {
		t.Errorf("Planning Progress by year does not name the year")
	}
	if strings.Contains(wordsOf(open("cceo@edify.org", nil)), "OPS-990001") {
		t.Errorf("a CCEO's dashboard shows the platform's work")
	}
}
