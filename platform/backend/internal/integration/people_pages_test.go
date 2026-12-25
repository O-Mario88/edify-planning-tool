//go:build integration

package integration

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// One user's page, delivery health, a frozen conversation, a pulse survey's
// answer page and a Core School's plan
// (docs/migration/200-uploads-and-people-in-go.md).

func openPeople(t *testing.T) recordPages {
	t.Helper()
	runSQL(t, "testdata/people_clear.sql")
	runSQL(t, "testdata/people.sql")
	t.Cleanup(func() { runSQL(t, "testdata/people_clear.sql") })
	return asPeople(t)
}

func TestOneUsersPageManagesTheirAccount(t *testing.T) {
	r := openPeople(t)
	const one, two = "/admin-panel/users/upuser1", "/admin-panel/users/upuser2"
	r.shows("admin", one, "Up One", "Action Required: Placeholder Email Profile", "Send Invitation Link", "Activate User Account", "Inactive (Pending invited)", "!Unlock Account")
	r.shows("admin", two, "Up Two", "Unlock Account", "This account is locked.", "Failed Attempts", "Deactivate User Account", "!Send Invitation Link", "Secondary District Assignments")
	r.refuses(one, "ia", "cd", "pl1", "cceo")
	r.refuses("/admin-panel/users/nobody", "admin")
	r.refused(r.press("cd", two+"/unlock", "", nil), "do not have permission")
	r.is(`SELECT (locked_until IS NOT NULL)::text FROM "user" WHERE id = 'upuser2'`, "true")

	// A placeholder address is put right before the invitation goes.
	r.opensDrawer("admin", one+"/invite", "Please update the placeholder email")
	r.refused(r.press("admin", one+"/invite", "", nil), "Please update the placeholder email")
	profile := func(name, email, role, others, home, districts string) map[string]string {
		return map[string]string{"name": name, "email": email, "phone": "+256700000009", "role": role, "additional_roles": others, "primary_district": home, "additional_districts": districts}
	}
	d := strings.Split(r.one(`SELECT string_agg(id, ',' ORDER BY name) FROM (SELECT id, name FROM district ORDER BY name LIMIT 3) x`), ",")
	r.refused(r.press("admin", one, "edit", profile("", "up.one@edify.org", "CCEO", "", "", "")), "required")
	r.refused(r.press("admin", one, "edit", profile("Up One", "cceo@edify.org", "CCEO", "", "", "")), "A user with this email already exists.")
	r.refused(r.press("admin", one, "edit", profile("Up One", "up.one@edify.org", "King", "", "", "")), "is not a role this account can hold")
	r.refused(r.press("admin", one, "edit", profile("Up One", "up.one@edify.org", "CCEO", "", "nowhere", "")), "no longer available")
	r.kept(r.press("admin", one, "edit", profile("Up One Renamed", "up.one@edify.org", "Program Lead", "CCEO", d[0], d[1]+","+d[2])), "updated successfully")
	r.is(`SELECT u.name || '|' || u.email || '|' || u.phone || '|' || u.active_role || '|' || array_to_string(ARRAY(SELECT x FROM unnest(u.roles) x ORDER BY x), '+') || '|' || p.primary_district_id || '|' ||
 (SELECT count(*) FROM staff_geography_assignment g WHERE g.staff_id = p.id) FROM "user" u JOIN staff_profile p ON p.user_id = u.id WHERE u.id = 'upuser1'`,
		"Up One Renamed|up.one@edify.org|+256700000009|Program Lead|CCEO+Program Lead|"+d[0]+"|3")
	r.kept(r.press("admin", one, "edit", profile("Up One Renamed", "up.one@edify.org", "Program Lead", "CCEO", d[0], d[1])), "updated successfully")
	r.is(`SELECT count(*)::text FROM staff_geography_assignment g JOIN staff_profile p ON p.id = g.staff_id WHERE p.user_id = 'upuser1'`, "2")
	r.opensDrawer("admin", one+"/invite", "up.one@edify.org")
	r.kept(r.press("admin", one+"/invite", "", nil), "Invitation successfully sent to up.one@edify.org.")
	r.is(`SELECT count(*)::text FROM user_invitation WHERE user_id = 'upuser1'`, "1")

	// The Program Lead's team, on both people's pages.
	r.shows("admin", one, "People Managed (0)", "Up Two", "Save managed people")
	r.kept(r.press("admin", one, "configure_managed_people", map[string]string{"managed_staff_ids": "upstaff2"}), "1 staff member assigned.")
	r.shows("admin", one, "People Managed (1)")
	r.is(`SELECT u.name FROM staff_supervisor_assignment a JOIN staff_profile p ON p.id = a.supervisor_id JOIN "user" u ON u.id = p.user_id WHERE a.supervisee_id = 'upstaff2'`, "Up One Renamed")
	r.refused(r.press("admin", one, "configure_managed_people", map[string]string{"managed_staff_ids": "nobody"}), "can only manage CCEOs")
	r.kept(r.press("admin", one, "configure_managed_people", map[string]string{"managed_staff_ids": ""}), "0 staff members assigned.")

	r.opensDrawer("admin", two+"/unlock", "Unlock Up Two")
	r.kept(r.press("admin", two+"/unlock", "", nil), "has been unlocked")
	r.is(`SELECT (locked_until IS NULL)::text || failed_login_count FROM "user" WHERE id = 'upuser2'`, "true0")
	r.kept(r.press("admin", two+"/deactivate", "", nil), "")
	r.shows("admin", two, "Activate User Account", "Inactive")
	r.kept(r.press("admin", two+"/activate", "", nil), "")
	r.opensDrawer("admin", two+"/delete", "Delete Up Two?")
	r.kept(r.press("admin", two+"/delete", "", nil), "deleted")
	r.is(`SELECT (deleted_at IS NOT NULL)::text || is_active FROM "user" WHERE id = 'upuser2'`, "truefalse")
	r.refuses(two, "admin")
	me := r.one(`SELECT id FROM "user" WHERE email = 'admin@edify.org'`)
	r.shows("admin", "/admin-panel/users/"+me, "!Delete User", "!Deactivate User Account")
	r.refused(r.press("admin", "/admin-panel/users/"+me+"/delete", "", nil), "You cannot delete your own account.")

	// A Country Director's team is everyone in the country; a partner's login has none.
	r.shows("admin", "/admin-panel/users/"+r.one(`SELECT id FROM "user" WHERE email = 'cd@edify.org'`), "Country Directors automatically manage", "!Save managed people")
	r.shows("admin", "/admin-panel/users/"+r.one(`SELECT id FROM "user" WHERE email = 'partner@edify.org'`), "Partner login", "!People Managed", "!Primary District Assignment")
}

func TestDeliveryHealthSendsATest(t *testing.T) {
	r := openPeople(t)
	const page = "/system-health/notifications"
	r.shows("admin", page, "Delivery health", "In the app", "Phone and desktop", "Email copies this week", "Recent email problems", "Send me a test notification")
	r.refuses(page, "ia", "cd", "cceo", "partner")
	r.opensDrawer("admin", page+"/test", "Send me a test notification")
	const sent = `SELECT count(*)::text FROM notification WHERE title = 'Test notification' AND recipient_id = (SELECT id FROM "user" WHERE email = 'admin@edify.org')`
	before := r.one(sent)
	r.kept(r.press("admin", page+"/test", "", nil), "A test notification is on its way to your bell")
	r.kept(r.press("admin", page+"/test", "", nil), "A test notification is on its way to your bell")
	if after := r.one(sent); len(after) == len(before) && after <= before {
		t.Errorf("the tests were not sent: %s then %s", before, after)
	}
	r.refused(r.press("ia", page+"/test", "", nil), "do not have permission")
}

func TestAPulseSurveyIsAnsweredOnceWithNoName(t *testing.T) {
	r := openPeople(t)
	const page = "/pulse/uppulse1"
	all := map[string]string{"purpose": "5", "support": "4", "workload": "3", "recognition": "2", "growth": "1", "comment": " More radios "}
	r.shows("cceo", page, "December pulse", "Your answers are anonymous", "Submit anonymously", "Anything else HR should hear?")
	r.shows("cceo", "/pulse/uppulse2", "It may have closed", "!Submit anonymously")
	r.shows("cceo", "/pulse/uppulse3", "for another country", "!Submit anonymously")
	r.refuses("/pulse/uppulse9", "cceo")
	r.refused(r.press("cceo", page, "answer", map[string]string{"purpose": "5"}), "Answer every statement from 1 to 5.")
	r.refused(r.press("cceo", page, "answer", map[string]string{"purpose": "6", "support": "4", "workload": "3", "recognition": "2", "growth": "1"}), "Answer every statement")
	r.refused(r.press("cceo", "/pulse/uppulse2", "answer", all), "not open to you")
	r.kept(r.press("cceo", page, "answer", all), "recorded anonymously")
	r.refused(r.press("cceo", page, "answer", all), "already answered")
	r.shows("cceo", page, "You have answered this survey.", "!Submit anonymously")
	r.kept(r.press("pl1", page, "answer", all), "recorded anonymously")
	r.is(`SELECT count(*) || '|' || count(DISTINCT respondent_key) || '|' || min(comment) || '|' || min(country) || '|' || min(scores->>'purpose') FROM hr_pulse_response WHERE survey_id = 'uppulse1'`, "2|2|More radios|Uganda|5")
	r.is(`SELECT count(*)::text FROM hr_pulse_response x, "user" u WHERE x.survey_id = 'uppulse1' AND x::text LIKE '%' || u.id || '%'`, "0")
}

func TestAFrozenConversationIsReadAndDownloaded(t *testing.T) {
	r := openPeople(t)
	const review = "upreview1"
	page := "/performance-conversation/" + review + "/document/mid_year"
	for _, who := range []string{"cceo", "pl1", "cd"} {
		r.shows(who, page, "Conversation Record", "Mid-Year Performance Conversation", "Frozen outcome", "77.5%", "Schools visited", "75.0% verified achievement", "Good pace", "In progress", "!Live wording")
	}
	r.refuses(page, "cceo1", "pl2", "partner", "accountant")
	get := func(who, target string) (int, string) {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+"/api/v1/quick-export?"+url.Values{"target": {target}, "format": {"docx"}}.Encode(), nil)
		req.Header.Set("Authorization", "Bearer "+r.tokens[who])
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		raw, _ := io.ReadAll(res.Body)
		return res.StatusCode, res.Header.Get("Content-Type") + res.Header.Get("Content-Disposition") + string(raw)
	}
	status, body := get("cceo", page)
	if status != http.StatusOK || !strings.Contains(body, "application/msword") || !strings.Contains(body, "We reached &lt;b&gt;most&lt;/b&gt; schools") || !strings.Contains(body, "Frozen outcome") {
		t.Errorf("the Word document: %d %s", status, body)
	}
	if status, _ := get("cceo1", page); status == http.StatusOK {
		t.Error("a colleague downloaded the record")
	}
	r.is(`SELECT (count(*) >= 4)::text FROM audit_log WHERE action = 'hr.performance_document_downloaded' AND subject_id = '`+review+`' AND created_at > now() - interval '2 minutes'`, "true")
}

func TestACoreSchoolsPlanShowsItsSlots(t *testing.T) {
	r := openPeople(t)
	const page = "/core-schools/upplan1"
	school := r.one(`SELECT s.name FROM school s JOIN core_plan p ON p.school_id = s.school_id WHERE p.id = 'upplan1'`)
	for _, who := range []string{"admin", "ia", "cd", "cceo", "pl1"} {
		r.shows(who, page, "Core School Plan", "Plan: upplan1", school, "Activity Slots", "Visit", "Training", "Assessment")
	}
	r.refuses(page, "cceo11", "partner")
	r.refuses("/core-schools/nosuchplan", "admin")
}
