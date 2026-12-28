//go:build integration

package integration

import (
	"slices"
	"strings"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

// The two regional roles that plan keep their work apart: each is offered
// its own activities, sees its own meetings, and the teachers learning
// online are their manager's alone.
func TestTheRegionalPlannersKeepTheirWorkApart(t *testing.T) {
	r := startRegion(t)
	r.dropsMeetingWork()
	r.exec(`INSERT INTO org_structure.position_permission (position_key, permission, granted, set_by, set_at) VALUES ('regional_program_lead', 'regional.meetings', true, $1, now()), ('regional_program_lead', 'regional.online', false, $1, now()) ON CONFLICT (position_key, permission) DO UPDATE SET granted = EXCLUDED.granted`, r.ids["admin"])
	t.Cleanup(func() {
		r.exec(`DELETE FROM org_structure.position_permission WHERE position_key = 'regional_program_lead' AND set_by = $1`, r.ids["admin"])
	})
	day := openDay(time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 21))
	orientation := r.text(`SELECT id FROM activity_catalogue_item WHERE stable_code = 'REGIONAL_ONLINE_ORIENTATION'`)

	form := func(who, at string) string {
		out, err := r.drawers.GetDrawer(r.ctx, authed(&screensv1.GetDrawerRequest{Path: at}, r.tokens[who]))
		if err != nil || out.Msg.GetRefusal() != "" {
			t.Fatalf("%s cannot open %s: %s", who, at, firstOf(out, err))
		}
		return out.Msg.String()
	}
	manager, lead := form("otc", meetingRoot+"/plan"), form("rpl", meetingRoot+"/plan")
	for _, own := range []string{"Online Orientation", "Every teacher in the directory", "Teaches the subject"} {
		if !strings.Contains(manager, own) {
			t.Errorf("the manager's form lacks %q", own)
		}
		if strings.Contains(lead, own) {
			t.Errorf("the Program Lead's form offers %q", own)
		}
	}
	for _, both := range []string{"CCEO Meeting", "Refresher Training"} {
		if !strings.Contains(manager, both) || !strings.Contains(lead, both) {
			t.Errorf("%q is not offered to both", both)
		}
	}
	r.refuses("rpl", meetingRoot+"/plan", r.plan(day, "item", orientation, "kind", "orientation"), "another role's activity")
	r.refuses("rpl", meetingRoot+"/plan", r.plan(day, "groups", "teachers"), "Choose groups from the list")
	r.refuses("rpl", meetingRoot+"/plan", r.plan(day, "course", "ANY"), "Teacher Online Learning Manager")

	r.saves("otc", meetingRoot+"/plan", r.plan(day, "title", "Term planning of leads"))
	leads := r.newest()
	r.exec(`UPDATE org_structure.online_session SET owner_user_id = $2, owner_position = 'regional_program_lead' WHERE id::text = $1`, leads, r.ids["rpl"])
	r.saves("otc", meetingRoot+"/plan", r.plan(day.AddDate(0, 0, 7), "title", "Term planning of teachers", "groups", ""))
	teachers := r.newest()
	r.shows("rpl", meetingRoot, "Term planning of leads")
	r.shows("otc", meetingRoot, "Term planning of teachers")
	r.shows("rvp", meetingRoot, "Term planning of leads", "Term planning of teachers")
	for who, x := range map[string][2]string{"rpl": {"Term planning of teachers", teachers}, "otc": {"Term planning of leads", leads}} {
		if got := r.page(who, meetingRoot); strings.Contains(got, x[0]) {
			t.Errorf("%s lists the other role's meeting", who)
		}
		r.hides(who, meetingRoot+"/"+x[1])
	}
	// Whoever is invited sees it, whichever role planned it.
	r.exec(`INSERT INTO org_structure.meeting_person (session_id, country_id, kind, user_id, name, added_by, added_at) SELECT $1::uuid, id, 'staff', $2, 'Invited', $2, now() FROM country_registry.country WHERE code = 'UG'`, leads, r.ids["otc"])
	r.shows("otc", meetingRoot+"/"+leads, "Term planning of leads")

	for _, p := range []string{"dashboard", "courses", "registrations", "teachers", "schools", "monitoring", "resources", "analytics", "reports"} {
		r.hides("rpl", "/teacher-learning/"+p)
	}
	r.hides("rpl", "/regional/online-training")
	r.shows("otc", "/dashboard", "Teacher Learning Dashboard")
	labels := func(who string) (out []string) {
		menu, err := navigationOf(r.tokens[who])
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range menu.GetSections() {
			for _, x := range s.GetItems() {
				out = append(out, x.GetLabel())
			}
		}
		return out
	}
	own, theirs := labels("otc"), labels("rpl")
	for _, x := range []string{"Dashboard", "Planning", "My Plan", "Completed Activities", "Courses and Cohorts", "Teacher Registrations", "Teachers", "Participating Schools", "Meetings and Orientations"} {
		if !slices.Contains(own, x) {
			t.Errorf("the manager's menu lacks %q: %v", x, own)
		}
	}
	for _, x := range []string{"My Workspace", "Online Training", "Regional Reports", "Tasks and Follow-ups", "Teacher Learning Dashboard", "Teacher Online Learning"} {
		if slices.Contains(own, x) {
			t.Errorf("the manager's menu still has %q", x)
		}
	}
	// The Vice President has it once, under one name.
	if over := labels("rvp"); !slices.Contains(over, "Teacher Online Learning") || slices.Contains(over, "Online Training") {
		t.Errorf("the Vice President's menu: %v", over)
	}
	if i := slices.IndexFunc(theirs, func(x string) bool { return strings.Contains(x, "Teacher") || strings.Contains(x, "Courses") }); i >= 0 {
		t.Errorf("the Program Lead's menu has %q", theirs[i])
	}
}
