//go:build integration

package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
)

// drawerText is a drawer as who is shown it.
func (r recordPages) drawerText(who, path string) string {
	r.Helper()
	answer, err := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL).GetDrawer(context.Background(),
		authed(&screensv1.GetDrawerRequest{Path: path}, r.tokens[who]))
	if err != nil {
		r.Errorf("%s as %s: %v", path, who, err)
		return ""
	}
	return answer.Msg.String()
}

// leads says who's page links to a page.
func (r recordPages) leads(who, path, to string) {
	r.Helper()
	page, err := r.get(who, path)
	if err != nil {
		r.Errorf("%s opening %s: %v", who, path, err)
		return
	}
	if !strings.Contains(page, `"href":"`+to) && !strings.Contains(page, `"href": "`+to) {
		r.Errorf("%s's %s does not lead to %s", who, path, to)
	}
}

// Every page a role may open has a way in: these are the ones the menu does
// not name for that role, reached only from another page.
func TestPagesTheMenuDoesNotNameAreLedTo(t *testing.T) {
	r := asPeople(t)
	for _, c := range []struct{ who, path, to string }{
		{"accountant", "/disbursements", "/accounts/accountability"},
		{"accountant", "/budget", "/fund-requests/weekly"},
		{"admin", "/admin-panel", "/admin-panel/roles-permissions"},
		{"admin", "/admin-panel", "/admin-panel/school-upload-history"},
		{"admin", "/admin-panel", "/admin-panel/region-district-setup"},
		{"admin", "/strategic-priorities", "/priorities/guidance"},
		{"cd", "/coverage", "/country-profile"},
		{"cd", "/ia/impact-reports", "/analytics/publishing"},
		{"cd", "/ia/samples", "/ssa/verification"},
		{"cceo", "/core-schools/champion-candidates", "/core-schools/champions"},
		{"cceo", "/my-targets", "/priorities"},
		{"cceo", "/debriefs/submit", "/debriefs?restricted=1"},
		{"ia", "/ia/school-evidence", "/ia/school-evidence/learning/template.csv"},
		{"cd", "/partner-oversight", "/partner-oversight/export-drawer"},
		{"pl1", "/partner-oversight", "/partner-engagements/new"},
		{"pl1", "/team-targets", "/team-targets/catchup"},
	} {
		r.leads(c.who, c.path, c.to)
	}
	// A role that cannot open the target is not shown the link.
	if page, err := r.get("pl1", "/coverage"); err == nil && strings.Contains(page, "/projects/analytics") {
		t.Error("a Program Lead is offered the coordinator's Project Analytics")
	}
	r.opensDrawer("pl1", "/team-targets/catchup", "Create catch-up plan")
}

// The lists an export form offers are the reader's own country's.
func TestExportFormsListOnlyTheReadersCountry(t *testing.T) {
	r := asPeople(t)
	_, officer, exec := twoKenyans(t, "expw-")
	const name = "Exported Kenyan"
	var was string
	if err := admin.QueryRow(context.Background(), `SELECT name FROM "user" WHERE id = $1`, officer.user).Scan(&was); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE "user" SET name = $2 WHERE id = $1`, officer.user, name)
	t.Cleanup(func() { exec(`UPDATE "user" SET name = $2 WHERE id = $1`, officer.user, was) })
	exec(`INSERT INTO partner SELECT (jsonb_populate_record(p, jsonb_build_object('id', 'expw-partner', 'name', 'Kenyan Partner', 'user_id', NULL,
  'loan_lender_id', NULL))).* FROM partner p ORDER BY p.id LIMIT 1`)
	exec(`INSERT INTO country_registry.partner_country (partner_id, country_id, effective_from, source, recorded_by)
SELECT 'expw-partner', id, current_date, 'import', 'expw' FROM country_registry.country WHERE code = 'KE'`)
	for path, hidden := range map[string]string{
		"/fund-requests/weekly/export-drawer": name,
		"/partner-oversight/export-drawer":    "Kenyan Partner",
	} {
		drawer := r.drawerText("cd", path)
		if !strings.Contains(drawer, "Everyone") {
			t.Errorf("%s offers the Country Director nobody", path)
		}
		if strings.Contains(drawer, hidden) {
			t.Errorf("%s names %s to Uganda's Country Director", path, hidden)
		}
	}
}

// One leave request whose dates cannot be read is flagged; it does not close
// the queue it stands in.
func TestABadLeaveDateDoesNotCloseTheQueue(t *testing.T) {
	r := asPeople(t)
	_, staff := staffOf(t, "cceo4@edify.org")
	stage(t, "leave", map[string]any{"staff_id": staff, "type": "annual", "start_date": "soon", "end_date": "later",
		"days": 2, "status": "pending"})
	r.shows("pl1", "/leave/approvals", "Leave Approvals", "soon")
}

// A role that plans school visits only is told so when it opens a cluster's
// session, not after it has filled the form; it still plans its visits.
func TestVisitOnlyRolesAreToldBeforeTheyFillASession(t *testing.T) {
	r := asPeople(t)
	cluster := r.one(`SELECT id FROM cluster WHERE deleted_at IS NULL AND status = 'active' ORDER BY id LIMIT 1`)
	school := r.one(`SELECT s.school_id FROM school s WHERE s.deleted_at IS NULL AND s.operational_status = 'active' ORDER BY s.id LIMIT 1`)
	planning := screensv1connect.NewPlanningDrawerServiceClient(http.DefaultClient, baseURL)
	const only = "Your role schedules school visits only."
	for _, who := range []string{"cd", "ia"} {
		for _, path := range []string{
			"/clusters/schedule-training-drawer?cluster_id=" + cluster, "/clusters/schedule-meeting-drawer?cluster_id=" + cluster,
			"/planning/schedule-modal?action=meeting&cluster_id=" + cluster,
		} {
			if text := r.drawerText(who, path); !strings.Contains(text, only) || strings.Contains(text, "drawer:{") {
				t.Errorf("%s opening %s: %.200s", who, path, text)
			}
		}
		visit, err := planning.GetPlanningDrawer(context.Background(), authed(&screensv1.GetPlanningDrawerRequest{SchoolId: school, Kind: "schedule"}, r.tokens[who]))
		if err != nil || visit.Msg.GetDrawer() == nil {
			t.Errorf("%s planning a school visit: %v %v", who, visit, err)
		}
	}
	if text := r.drawerText("cceo", "/clusters/schedule-training-drawer"); !strings.Contains(text, "drawer:{") {
		t.Errorf("the officer's own training: %.200s", text)
	}
}
