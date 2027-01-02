//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	identityv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/identity/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/acting"
)

// appointed gives who the boss's acting appointment for this month, already
// working in it, and takes it back when the test ends.
func (r recordPages) appointed(boss, who string) (appointment string) {
	r.Helper()
	ctx := context.Background()
	bossUser, _ := staffOf(r.T, boss+"@edify.org")
	user, staff := staffOf(r.T, who+"@edify.org")
	clearAppointments(r.T, bossUser, user)
	this, _, _ := months()
	made, err := actingClient().Appoint(ctx, authed(&identityv1.AppointRequest{AppointeeStaffId: staff, Month: this}, r.tokens[boss]))
	if err != nil {
		r.Fatalf("%s appointing %s: %v", boss, who, err)
	}
	return made.Msg.GetAppointment().GetId()
}

func (r recordPages) capacity(who string, in bool) {
	r.Helper()
	if _, err := actingClient().SetActingCapacity(context.Background(), authed(&identityv1.SetActingCapacityRequest{Acting: in}, r.tokens[who])); err != nil {
		r.Fatalf("%s setting the capacity to %v: %v", who, in, err)
	}
}

// stamped is the acting stamp on the newest audit row of an action.
func (r recordPages) stamped(action, actor string) map[string]any {
	r.Helper()
	var raw []byte
	if err := admin.QueryRow(context.Background(), `SELECT payload FROM audit_log WHERE action = $1 AND actor_id = $2 ORDER BY seq DESC LIMIT 1`,
		action, actor).Scan(&raw); err != nil {
		r.Fatalf("no %s row by %s: %v", action, actor, err)
	}
	var payload map[string]any
	_ = json.Unmarshal(raw, &payload)
	stamp, _ := payload["acting"].(map[string]any)
	return stamp
}

// withheldTo is what a person acting is told about work left with the leader.
const withheldTo = "This is not part of your "

func TestAnActingProgramLeadWorksInTheLeadsSeat(t *testing.T) {
	r := asPeople(t)
	const who, mate = "cceo", "cceo4" // both report to pl1
	user, staff := staffOf(t, who+"@edify.org")
	mateUser, mateStaff := staffOf(t, mate+"@edify.org")
	leadUser, leadStaff := staffOf(t, "pl1@edify.org")
	mateName := r.one(`SELECT name FROM "user" WHERE id = '` + mateUser + `'`)

	r.refuses("/my-team", who)
	r.refuses("/pl/review-queue", who)
	id := r.appointed("pl1", who)

	// The lead's pages open, on the lead's team, and never on the person
	// themselves as one of it.
	r.shows(who, "/my-team", mateName)
	r.shows(who, "/pl/review-queue")
	r.shows(who, "/team-planning-oversight/", mateName)
	r.shows(who, "/team/coaching", mateName)
	r.shows(who, "/staff-activity", "/dashboard#staff-activity") // a lead's is on their dashboard
	r.shows(who, "/my-plan")

	// Money, leave and people decisions stay with the lead, in those words.
	for _, path := range []string{"/fund-approvals", "/leave/approvals", "/budget", "/my-performance", "/priorities"} {
		if _, err := r.get(who, path); err == nil || !strings.Contains(err.Error(), withheldTo+"Acting Program Lead appointment. It stays with ") {
			t.Errorf("%s while acting: %v", path, err)
		}
	}

	// A change the appointment covers is made, and its record says in what
	// capacity.
	follow := "/staff-activity/people/" + mateUser + "/follow-up"
	due := acting.Today(time.Now()).AddDate(0, 0, 3).Format(time.DateOnly)
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), `DELETE FROM staff_usage_follow_up WHERE created_by_id = $1`, user)
	})
	r.saves(who, follow, map[string]string{"trigger": "other", "note": "Written while acting for the lead.", "priority": "normal", "due_date": due})
	stamp := r.stamped("staff_activity.follow_up_sent", user)
	seat, _ := stamp["acting_for"].(map[string]any)
	if stamp["acting_role"] != "Program Lead" || stamp["permanent_role"] != "CCEO" || stamp["assignment_id"] != id || seat["user_id"] != leadUser ||
		seat["staff_profile_id"] != leadStaff {
		t.Errorf("the follow-up's audit row is stamped %v", stamp)
	}

	// The lead's own decision on a team member's visit, and never on one's
	// own.
	visit := func(owner string) string {
		v := r.one(`INSERT INTO activity SELECT (jsonb_populate_record(NULL::activity, to_jsonb(a) || jsonb_build_object('id', 'zact' || substr(md5(random()::text), 1, 20),
 'status', 'submitted_to_pl', 'responsible_staff_id', '` + owner + `', 'monitored_by_staff_id', NULL, 'delivery_type', 'staff', 'project_id', NULL,
 'salesforce_activity_id', NULL, 'actual_delivery_date', now()))).* FROM activity a
 WHERE deleted_at IS NULL AND school_id IS NOT NULL AND activity_type = 'school_visit' ORDER BY id LIMIT 1 RETURNING id`)
		t.Cleanup(func() { _, _ = admin.Exec(context.Background(), `DELETE FROM activity WHERE id = $1`, v) })
		return v
	}
	theirs, own := visit(mateStaff), visit(staff)
	r.refused(r.press(who, "/pl/review-queue/"+own+"/confirm", "", nil), "permission_denied")
	r.kept(r.press(who, "/pl/review-queue/"+theirs+"/return", "", map[string]string{"reason": "Add the attendance sheet before this is confirmed."}), "returned")
	r.is(`SELECT status FROM activity WHERE id = '`+theirs+`'`, "returned_by_pl")

	// What the policy names as the leader's is refused, and recorded.
	before := r.one(`SELECT count(*)::text FROM audit_log WHERE action = 'acting_capacity.write_refused' AND actor_id = '` + user + `'`)
	r.refused(r.press(who, "/training-ceilings/country/set", "", map[string]string{"limit": "9"}), withheldTo)
	r.refused(r.press(who, "/fund-approvals/approve-all", "", nil), withheldTo)
	r.refused(r.press(who, "/edtech/programs/add", "", nil), withheldTo) // only Go has it: no policy delegates it
	after := r.one(`SELECT count(*)::text FROM audit_log WHERE action = 'acting_capacity.write_refused' AND actor_id = '` + user + `'`)
	if before == after {
		t.Error("the refusals were not recorded")
	}
	r.is(`SELECT actor_role || ' ' || success FROM audit_log WHERE action = 'acting_capacity.write_refused' AND actor_id = '`+user+`' ORDER BY seq DESC LIMIT 1`, "CCEO false")

	// Files follow their page.
	if code, _, _ := r.file(who, "/team-planning-oversight/export"); code != http.StatusOK {
		t.Errorf("the team's plan as a file: %d", code)
	}
	if code, _, raw := r.file(who, "/budget/export"); code != http.StatusForbidden || !strings.Contains(string(raw), withheldTo) {
		t.Errorf("the budget as a file: %d %s", code, raw)
	}

	// Back in their own role, with the appointment still standing, they are
	// the officer they were: their own pages and saves, and none of the lead's.
	r.capacity(who, false)
	r.refuses("/my-team", who)
	r.refuses("/pl/review-queue", who)
	r.shows(who, "/my-plan")
	r.shows(who, "/priorities")
	if said := r.press(who, follow, "", map[string]string{"trigger": "other", "note": "Not while in one's own role.", "priority": "normal", "due_date": due}); said.GetSaved() {
		t.Error("an officer in their own role sent a lead's follow-up")
	}
	r.capacity(who, true)
	r.shows(who, "/my-team", mateName)
}

func (r recordPages) lapses(who, page, what, change, back string) {
	r.Helper()
	ctx := context.Background()
	if _, err := admin.Exec(ctx, change); err != nil {
		r.Fatal(err)
	}
	defer func() { _, _ = admin.Exec(ctx, back) }()
	if _, err := r.get(who, page); err == nil {
		r.Errorf("%s still opens %s when %s", who, page, what)
	}
}

func TestAnActingAppointmentKeepsToItsCountryAndItsMonth(t *testing.T) {
	r := asPeople(t)
	const who = "cceo"
	_, staff := staffOf(t, who+"@edify.org")
	id := r.appointed("pl1", who)
	r.shows(who, "/my-team")
	r.lapses(who, "/my-team", "their record has moved to another country",
		`UPDATE staff_profile SET country = 'Rwanda' WHERE id = '`+staff+`'`, `UPDATE staff_profile SET country = 'Uganda' WHERE id = '`+staff+`'`)
	r.shows(who, "/my-team")
	was := r.one(`SELECT start_date::text || ' ' || end_date::text FROM acting_assignment WHERE id = '` + id + `'`)
	start, end, _ := strings.Cut(was, " ")
	r.lapses(who, "/my-team", "its month is over",
		`UPDATE acting_assignment SET start_date = (start_date - interval '2 months')::date, end_date = (start_date - interval '1 month')::date - 1 WHERE id = '`+id+`'`,
		`UPDATE acting_assignment SET start_date = '`+start+`', end_date = '`+end+`' WHERE id = '`+id+`'`)
	r.lapses(who, "/my-team", "it has been cancelled",
		`UPDATE acting_assignment SET cancelled_at = now() WHERE id = '`+id+`'`, `UPDATE acting_assignment SET cancelled_at = NULL WHERE id = '`+id+`'`)
	r.shows(who, "/my-team")
}

func TestAnActingCountryDirectorFollowsUpAndDecidesNothing(t *testing.T) {
	r := asPeople(t)
	const who = "pl2"
	user, _ := staffOf(t, who+"@edify.org")
	leadUser, _ := staffOf(t, "pl1@edify.org")
	r.refuses("/country-planning-oversight/", who)
	r.appointed("cd", who)

	r.shows(who, "/country-planning-oversight/", "Program Lead 1")
	r.shows(who, "/country-profile")
	r.shows(who, "/analytics/country-director/drilldown?drill=partner")
	for _, path := range []string{"/country-budget", "/cost-settings", "/leave/approvals", "/my-plan"} {
		if _, err := r.get(who, path); err == nil || !strings.Contains(err.Error(), withheldTo+"Acting Country Director appointment.") {
			t.Errorf("%s while acting: %v", path, err)
		}
	}

	// The named follow-ups are sent; every other change is not theirs.
	due := acting.Today(time.Now()).AddDate(0, 0, 3).Format(time.DateOnly)
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), `DELETE FROM staff_usage_follow_up WHERE created_by_id = $1`, user)
	})
	r.saves(who, "/staff-activity/people/"+leadUser+"/follow-up", map[string]string{"trigger": "other", "note": "Written while acting for the director.", "priority": "normal", "due_date": due})
	if stamp := r.stamped("staff_activity.follow_up_sent", user); stamp["acting_role"] != "CountryDirector" || stamp["permanent_role"] != "Program Lead" {
		t.Errorf("the follow-up's audit row is stamped %v", stamp)
	}
	school := r.one(`SELECT id FROM school WHERE deleted_at IS NULL ORDER BY id LIMIT 1`)
	for path, values := range map[string]map[string]string{
		"/calendar/events":                        {"title": "Staff day"},
		"/country-budget/approve":                 nil,
		"/schools/" + school + "/edit-drawer":     {"name": "Renamed"},
		"/planning/fiscal-years/x/follow-up-rule": nil,
		"/priorities/guidance/new":                {"title": "Guidance"},
	} {
		r.refused(r.press(who, path, "", values), withheldTo)
	}
	// A form they may not send is there to read, without its button.
	if drawn := r.one(`SELECT count(*)::text FROM audit_log WHERE action = 'acting_capacity.write_refused' AND actor_id = '` + user + `'`); drawn == "0" {
		t.Error("the refusals were not recorded")
	}
	r.lacks(who, "/calendar", "/calendar/events")
}
