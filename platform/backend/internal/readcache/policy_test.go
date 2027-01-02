package readcache

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
)

// What somebody pays, approves, checks or is judged by is never kept.
func TestMoneyApprovalsAndRightsAreNeverKept(t *testing.T) {
	for _, path := range []string{
		"/fund-approvals", "/fund-requests", "/disbursements", "/budget", "/budget/lines", "/accountability", "/accounts/partner-payments/",
		"/ia/verification/", "/ssa/verification/", "/approvals", "/leave", "/loans", "/ed-tech", "/settings", "/admin-panel/users",
		"/planning/visit-requests", "/planning/recent-changes", "/priorities/approvals", "/projects/capacity", "/calendar/events", "/platform-health",
	} {
		if p := policyOf(path); p.Keep != 0 {
			t.Errorf("%s is kept for %s", path, p.Keep)
		}
	}
	if policyOf("/my-plan").Keep == 0 || policyOf("/dashboard").Keep == 0 {
		t.Error("the pages people open most are not kept")
	}
}

// Every part of who is asking is in a copy's key.
func TestACopyIsForOnePersonInOneCapacity(t *testing.T) {
	c := &Cache{prefix: "edify:test:UG:", opts: Options{Release: "1", Now: func() time.Time { return time.Date(2027, 1, 5, 7, 0, 0, 0, time.UTC) }}}
	k := kinds[screensv1connect.PageScreenServiceGetPageProcedure]
	key := func(p auth.Principal, path string) string {
		t.Helper()
		got, err := c.key(context.Background(), p, k, connect.NewRequest(&screensv1.GetPageRequest{Path: path}))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	me := auth.Principal{UserID: "u1", ActiveRole: "CCEO"}
	mine := key(me, "/my-plan")
	if !strings.HasPrefix(mine, "edify:test:UG:FY") || !strings.Contains(mine, ":person:u1:") {
		t.Errorf("the key %s says neither the country nor the person", mine)
	}
	other, lead := me, me
	other.UserID, lead.ActiveRole = "u2", "ProgramLead"
	for name, got := range map[string]string{"another person": key(other, "/my-plan"), "another role": key(lead, "/my-plan"), "another page": key(me, "/my-plan?week=2")} {
		if got == mine {
			t.Errorf("%s has the same copy", name)
		}
	}
	// The same numbers in another country are another key.
	away := &Cache{prefix: "edify:test:RW:", opts: c.opts}
	if got, _ := away.key(context.Background(), me, k, connect.NewRequest(&screensv1.GetPageRequest{Path: "/my-plan"})); got == mine {
		t.Error("another country has the same copy")
	}
}
