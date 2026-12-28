//go:build integration

package integration

import (
	"strings"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

const meetingRoot = "/regional/meetings"

// plan is a meeting form's values, with the changes given.
func (r *regionalRun) plan(day time.Time, more ...string) map[string]string {
	v := map[string]string{"kind": "meeting", "item": r.text(`SELECT id FROM activity_catalogue_item WHERE stable_code = 'REGIONAL_CCEO_MEETING'`), "title": "Term planning", "purpose": "Agree the term's work", "day": day.Format(time.DateOnly), "time": "10:00", "minutes": "60",
		"zone": homecountry.ZoneName, "mode": "online", "link": "https://meet.example.test/abc", "countries": r.text(`SELECT id::text FROM country_registry.country WHERE code = 'UG'`), "reminders": "1440,60", "groups": "directors", "guests": "Ada Guest, ada.guest@example.test\nBen Guest, 0700111222"}
	for i := 0; i < len(more); i += 2 {
		v[more[i]] = more[i+1]
	}
	return v
}

func (r *regionalRun) newest() string {
	return r.text(`SELECT id::text FROM org_structure.online_session WHERE region_id::text = $1 ORDER BY created_at DESC, series_place LIMIT 1`, r.region)
}

func (r *regionalRun) is(want, sql string, args ...any) {
	r.t.Helper()
	if got := r.text(sql, args...); got != want {
		r.t.Errorf("got %q, want %q: %s", got, want, sql)
	}
}

// dropsMeetingWork takes the activities the test's meetings planned away
// again, once it is over.
func (r *regionalRun) dropsMeetingWork() {
	r.t.Cleanup(func() {
		ids := []string{}
		if err := admin.QueryRow(r.ctx, `SELECT COALESCE(array_agg(activity_id), '{}')::text[] FROM org_structure.online_session WHERE region_id::text = $1 AND activity_id IS NOT NULL`, r.region).Scan(&ids); err != nil {
			r.t.Error(err)
		}
		for _, table := range []string{"activity_schedule_cost_line", "activity_cost_snapshot", "activity_schedule_change", "activity_completion_verification"} {
			r.exec(`DELETE FROM `+table+` WHERE activity_id = ANY($1)`, ids)
		}
		r.exec(`UPDATE org_structure.online_session SET activity_id = NULL WHERE activity_id = ANY($1)`, ids)
		r.exec(`DELETE FROM activity WHERE id = ANY($1)`, ids)
		r.exec(`DELETE FROM notification WHERE title LIKE '%Term planning%'`)
	})
}

// A meeting is planned once, reaches the plan, invites people, moves, is
// held and leaves follow-ups.
func TestAMeetingFromPlanToFollowUp(t *testing.T) {
	r := startRegion(t)
	r.dropsMeetingWork()
	day := openDay(time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 21))
	for _, who := range []string{"cceo", "cd"} {
		r.hides(who, meetingRoot+"/x")
		r.refuses(who, meetingRoot+"/plan", r.plan(day), "")
	}
	r.refuses("otc", meetingRoot+"/plan", r.plan(day, "countries", ""), "at least one country")
	r.refuses("otc", meetingRoot+"/plan", r.plan(day, "link", "http://x"), "https://")
	r.refuses("otc", meetingRoot+"/plan", r.plan(day, "mode", "physical"), "where people meet")
	r.saves("otc", meetingRoot+"/plan", r.plan(day))
	id := r.newest()
	at := meetingRoot + "/" + id
	activity := r.text(`SELECT activity_id FROM org_structure.online_session WHERE id::text = $1`, id)
	r.is(day.Format(time.DateOnly), `SELECT COALESCE(planned_date, (scheduled_date AT TIME ZONE 'Africa/Nairobi')::date)::text FROM activity WHERE id = $1`, activity)
	r.is("2", `SELECT count(*)::text FROM org_structure.meeting_person WHERE session_id::text = $1 AND kind = 'guest'`, id)
	r.is("+256700111222", `SELECT phone FROM org_structure.meeting_person WHERE session_id::text = $1 AND name = 'Ben Guest'`, id)
	r.is("0", `SELECT count(*)::text FROM org_structure.meeting_message m JOIN org_structure.meeting_person p ON p.id = m.person_id WHERE p.session_id::text = $1`, id)
	r.shows("otc", meetingRoot, "Term planning", "Not sent")
	r.shows("otc", at, "Ada Guest", "By country", "Uganda", "Send invitations")
	r.shows("rvp", at, "Ada Guest")
	if strings.Contains(r.page("rvp", at), "ada.guest@example.test") {
		t.Error("someone who does not run the meeting reads a guest's address")
	}
	r.shows("otc", "/my-plan", "Meetings and orientations", "Term planning")
	r.shows("otc", "/my-plan/"+activity, "Open “Term planning”")
	r.shows("otc", "/planning", "Schedule orientation")
	r.shows("otc", "/calendar?year="+day.Format("2006")+"&month="+day.Format("1"), "CCEO")
	// The same hour cannot be planned twice.
	r.refuses("otc", meetingRoot+"/plan", r.plan(day, "title", "Another", "time", "10:30"), "is already in")

	r.saves("otc", at+"/send", nil)
	r.saves("otc", at+"/send", nil)
	r.is("1", `SELECT count(*)::text FROM org_structure.meeting_message m JOIN org_structure.meeting_person p ON p.id = m.person_id WHERE p.session_id::text = $1 AND p.name = 'Ada Guest'`, id)
	if n := r.text(`SELECT count(*)::text FROM notification WHERE recipient_id = $1 AND title LIKE 'You are invited: Term planning%'`, r.ids["cd"]); n != "1" {
		t.Errorf("the Country Director has %s invitations", n)
	}

	next := day.AddDate(0, 0, 1)
	for next.Weekday() == time.Sunday || next.Weekday() == time.Saturday {
		next = next.AddDate(0, 0, 1)
	}
	r.refuses("otc", at+"/move", map[string]string{"day": next.Format(time.DateOnly), "time": "11:00", "minutes": "45"}, "why it moves")
	r.saves("otc", at+"/move", map[string]string{"day": next.Format(time.DateOnly), "time": "11:00", "minutes": "45", "reason": "A clash"})
	r.is(activity, `SELECT activity_id FROM org_structure.online_session WHERE id::text = $1`, id)
	r.is(next.Format(time.DateOnly), `SELECT COALESCE(planned_date, (scheduled_date AT TIME ZONE 'Africa/Nairobi')::date)::text FROM activity WHERE id = $1`, activity)
	r.is("2", `SELECT count(*)::text FROM org_structure.meeting_message m JOIN org_structure.meeting_person p ON p.id = m.person_id WHERE p.session_id::text = $1 AND p.name = 'Ada Guest'`, id)

	// It cannot be completed before it starts; it is held today instead.
	r.refuses("otc", at+"/complete", map[string]string{"day": time.Now().Format(time.DateOnly), "from": "10:00", "to": "11:00", "topics": "a", "achieved": "b"}, "not started")
	r.saves("otc", at+"/start", nil)
	ada := r.text(`SELECT id::text FROM org_structure.meeting_person WHERE session_id::text = $1 AND name = 'Ada Guest'`, id)
	r.refuses("otc", at+"/complete", map[string]string{"day": time.Now().Format(time.DateOnly), "from": "10:00", "to": "11:00", "topics": "a", "achieved": "b"}, "Mark who came")
	r.saves("otc", at+"/attendance", map[string]string{"ids": ada, "state": "present"})
	r.saves("otc", at+"/person/"+ada, map[string]string{"attendance": "partial", "trouble": "No sound", "support": "true"})
	r.saves("otc", at+"/came", map[string]string{"guests": "Cara Late, cara@example.test", "country": r.text(`SELECT id::text FROM country_registry.country WHERE code = 'UG'`)})
	today := time.Now().In(mustNairobi(t)).Format(time.DateOnly)
	held := map[string]string{"day": today, "from": "08:00", "to": "08:45", "topics": "Plans", "achieved": "All agreed", "actions": "Share the plan", "what": "Send the plan to schools", "to_whom": r.ids["cd"], "due": today}
	r.saves("otc", at+"/complete", held)
	// A phone that lost the answer sends the same form again: one record.
	r.saves("otc", at+"/complete", held)
	r.is("1", `SELECT count(*)::text FROM org_structure.meeting_action WHERE session_id::text = $1`, id)
	r.refuses("otc", at+"/complete", map[string]string{"day": today, "from": "08:00", "to": "08:45", "topics": "Other", "achieved": "Other"}, "")
	r.is("completed", `SELECT status FROM org_structure.online_session WHERE id::text = $1`, id)
	r.is("true", `SELECT (status NOT IN ('scheduled', 'planned', 'in_progress'))::text FROM activity WHERE id = $1`, activity)
	r.is("absent", `SELECT attendance FROM org_structure.meeting_person WHERE session_id::text = $1 AND name = 'Ben Guest'`, id)
	r.shows("otc", at, "What happened", "All agreed", "Send the plan to schools", "No sound")
	r.shows("cd", "/todos", "Send the plan to schools")
	action := r.text(`SELECT id::text FROM org_structure.meeting_action WHERE session_id::text = $1`, id)
	r.refuses("cceo", meetingRoot+"/actions/"+action+"/done", map[string]string{"note": "x"}, "not yours")
	r.saves("cd", meetingRoot+"/actions/"+action+"/done", map[string]string{"note": "Sent to all"})
	r.shows("otc", meetingRoot+"?tab=followups", "Sent to all")
}

// A series is one form and many meetings, each moved or cancelled alone; a
// change made in My Plan reaches the meeting.
func TestAMeetingSeriesFollowsThePlan(t *testing.T) {
	r := startRegion(t)
	r.dropsMeetingWork()
	day := openDay(time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 21))
	r.saves("otc", meetingRoot+"/plan", r.plan(day, "repeats", "weekly", "times", "3", "guests", ""))
	series := r.text(`SELECT series_id::text FROM org_structure.online_session WHERE id::text = $1`, r.newest())
	r.is("3", `SELECT count(DISTINCT activity_id)::text FROM org_structure.online_session WHERE series_id::text = $1`, series)
	second := r.text(`SELECT id::text FROM org_structure.online_session WHERE series_id::text = $1 AND series_place = 2`, series)
	r.saves("otc", meetingRoot+"/"+second+"/cancel", map[string]string{"reason": "Holiday week"})
	r.is("2", `SELECT count(*)::text FROM org_structure.online_session WHERE series_id::text = $1 AND status = 'planned'`, series)
	r.is("cancelled", `SELECT a.status FROM activity a JOIN org_structure.online_session s ON s.activity_id = a.id WHERE s.id::text = $1`, second)
	r.saves("otc", meetingRoot+"/"+series+"/cancel", map[string]string{"reason": "Not needed", "rest": "true"})
	r.is("0", `SELECT count(*)::text FROM org_structure.online_session WHERE series_id::text = $1 AND status = 'planned'`, series)
}
