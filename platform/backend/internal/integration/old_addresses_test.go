//go:build integration

package integration

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"connectrpc.com/connect"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
)

// leadsTo is where an address sends who, or the empty string.
func (r recordPages) leadsTo(who, address string) string {
	r.Helper()
	u, err := url.Parse(address)
	if err != nil {
		r.Fatal(err)
	}
	query := map[string]string{}
	for key := range u.Query() {
		query[key] = u.Query().Get(key)
	}
	got, err := screensv1connect.NewPageScreenServiceClient(http.DefaultClient, baseURL).GetPage(context.Background(),
		authed(&screensv1.GetPageRequest{Path: u.Path, Query: query, Desktop: true}, r.tokens[who]))
	if err != nil {
		if code := connect.CodeOf(err); code == connect.CodePermissionDenied || code == connect.CodeNotFound {
			return "refused"
		}
		r.Fatalf("%s opening %s: %v", who, address, err)
	}
	return got.Msg.GetRedirect()
}

// An address the application no longer draws takes each role to the page
// that holds its reading now, and the page it leads to opens.
func TestAnOldAddressLeadsToAPageThatOpens(t *testing.T) {
	r := asPeople(t)
	lead, _ := staffOf(t, "pl1@edify.org")
	for _, c := range []struct{ who, address, to string }{
		{"cceo", "/analytics", "/cluster-oversight/"},
		{"pl1", "/analytics", "/staff/" + lead},
		{"cd", "/analytics/", "/country-profile"},
		{"accountant", "/analytics", "/budget"},
		{"coordinator", "/analytics", "/projects/analytics"},
		{"hr", "/analytics", "/dashboard"},
		{"hr", "/analytics/people", "/hr-analytics"},
		{"pl1", "/ssa", "/staff/" + lead + "?tab=ssa"},
		{"cd", "/declining-schools", "/country-profile?tab=schools&show=declined"},
		{"pl1", "/cluster-management/ssa?fy=2026", "/cluster-oversight/ssa?fy=2026"},
		{"cd", "/budgets/monthly?fy=2026", "/budget?fy=2026&period=month"},
		{"accountant", "/accounts/reimbursements", "/disbursements?queue=reimbursements"},
		{"cceo", "/leave-requests", "/personal-time-off/"},
		{"cceo", "/trainings", "/my-plan"},
		{"cceo", "/evidence/returned", "/evidence/?tab=returned"},
		{"cceo", "/analytics/school-closures", "refused"},
		{"partner", "/partner/today", "/partner/assigned-schools"},
		{"cceo", "/partners/create", "/partners"},
		{"mfi-admin", "/mfi-portal", "/mfi-portal/dashboard"},
		{"rvp", "/rvp/approvals", "/budget"},
	} {
		if got := r.leadsTo(c.who, c.address); got != c.to {
			t.Errorf("%s at %s is sent to %q; want %q", c.who, c.address, got, c.to)
			continue
		}
		if c.to != "refused" && r.leadsTo(c.who, c.to) == "refused" {
			t.Errorf("%s is sent from %s to %s, which refuses them", c.who, c.address, c.to)
		}
	}
}

// A To-Do or a notification names a record: its page opens with the record
// on top, and only for a reader who may open it.
func TestALinkToARecordOpensItOnItsPage(t *testing.T) {
	r := asPeople(t)
	_, officer := staffOf(t, "cceo@edify.org")
	if got := r.leadsTo("pl1", "/team/coaching?open=new&cceo="+officer+"&kind=one_to_one"); !strings.HasPrefix(got, "/team/coaching?cceo="+officer+"#drawer=") {
		t.Errorf("the lead's link to log coaching leads to %q", got)
	}
	if got := r.leadsTo("cd", "/team/coaching?open=new"); got != "" {
		t.Errorf("a reader who logs no coaching is offered the form: %q", got)
	}
	partner := r.one(`SELECT id FROM partner WHERE deleted_at IS NULL ORDER BY name LIMIT 1`)
	if got := r.leadsTo("pl1", "/partners/"+partner+"?record=1"); !strings.HasPrefix(got, "/partners/"+partner+"#drawer=") {
		t.Errorf("the link to record an engagement leads to %q", got)
	}
}

// A staff profile opens to the people whose reach holds it: a Programme Lead
// reads their own team, whole, and not another lead's.
func TestAStaffProfileKeepsToItsReadersReach(t *testing.T) {
	r := asPeople(t)
	lead, _ := staffOf(t, "pl1@edify.org")
	officer, _ := staffOf(t, "cceo@edify.org")
	other, _ := staffOf(t, "cceo1@edify.org") // another lead's
	name := r.one(`SELECT name FROM "user" WHERE id = '` + officer + `'`)
	r.shows("pl1", "/staff/"+lead, "Program Lead 1", "Team")
	r.shows("pl1", "/staff/"+lead+"?tab=staff", name)
	r.shows("pl1", "/staff/"+officer, name, "You line-manage "+name)
	r.shows("cd", "/staff/"+officer, name)
	r.shows("cceo", "/staff/"+officer, name)
	for who, page := range map[string]string{"pl2": "/staff/" + officer, "pl1": "/staff/" + other, "cceo": "/staff/" + other} {
		if got := r.leadsTo(who, page); got != "refused" {
			t.Errorf("%s opens %s, a person outside their reach", who, page)
		}
	}
}
