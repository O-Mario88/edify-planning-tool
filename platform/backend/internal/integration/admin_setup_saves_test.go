//go:build integration

package integration

import (
	"context"
	"net/http"
	"testing"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
)

// The actions of User Management, Geographical Location Setup, the duplicate
// queue and the Unmatched SSA queue are Go's: each saves, says what Django
// says, and refuses what Django refuses.
func TestTheAdminSetupPagesSaveInGo(t *testing.T) {
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := admin.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	text := func(sql string, args ...any) string {
		t.Helper()
		var out string
		if err := admin.QueryRow(ctx, sql, args...).Scan(&out); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return out
	}
	const mine = "go-setup-test"
	t.Cleanup(func() {
		for _, sql := range []string{
			`DELETE FROM ssa_score WHERE ssa_record_id IN (SELECT r.id FROM ssa_record r JOIN school s ON s.id = r.school_id WHERE s.school_id = '990077001')`,
			`DELETE FROM ssa_record WHERE school_id IN (SELECT id FROM school WHERE school_id = '990077001')`,
			`DELETE FROM data_quality_issue WHERE school_id IN (SELECT id FROM school WHERE school_id IN ('990077001', '990077002'))`,
			`DELETE FROM school WHERE school_id IN ('990077001', '990077002')`,
			`DELETE FROM unmatched_ssa_record WHERE id LIKE 'go-setup-test%'`,
			`DELETE FROM secondary_district_group_member WHERE group_id IN (SELECT id FROM secondary_district_group WHERE name = 'Go Setup Route')`,
			`DELETE FROM secondary_district_group WHERE name = 'Go Setup Route'`,
			`DELETE FROM district WHERE name = 'Go Setup District'`,
			`DELETE FROM partner_member WHERE partner_id = 'go-setup-test'`,
			`DELETE FROM partner WHERE id = 'go-setup-test'`,
		} {
			if _, err := admin.Exec(ctx, sql); err != nil {
				t.Errorf("cleaning up: %v", err)
			}
		}
	})
	drawers := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL)
	borrowAccount(t, "admin@edify.org")
	borrowAccount(t, "cceo@edify.org")
	borrowAccount(t, "cd@edify.org")
	token := sessionOf(t, "admin@edify.org", seededPassword).GetAccessToken()
	send := func(token, path, form string, values map[string]string) *screensv1.SaveDrawerResponse {
		answer, err := drawers.SaveDrawer(ctx, authed(&screensv1.SaveDrawerRequest{Path: path, Form: form, Values: values}, token))
		if err != nil {
			return &screensv1.SaveDrawerResponse{Error: err.Error()}
		}
		return answer.Msg
	}
	saves := func(path, form string, values map[string]string, message string) {
		t.Helper()
		if r := send(token, path, form, values); !r.GetSaved() || r.GetMessage() != message {
			t.Fatalf("%s: saved %v, %q %q; want %q", path, r.GetSaved(), r.GetMessage(), r.GetError(), message)
		}
	}
	refuses := func(path string, values map[string]string, words string) {
		t.Helper()
		if r := send(token, path, "", values); r.GetSaved() || r.GetError() != words {
			t.Fatalf("%s: saved %v, %q; want the refusal %q", path, r.GetSaved(), r.GetError(), words)
		}
	}

	// An account closed is signed out, and opens again.
	const users = "/admin-panel/users/"
	officer, me := text(`SELECT id FROM "user" WHERE email = 'cd@edify.org'`), text(`SELECT id FROM "user" WHERE email = 'admin@edify.org'`)
	name := text(`SELECT name FROM "user" WHERE id = $1`, officer)
	t.Cleanup(func() {
		if _, err := admin.Exec(ctx, `UPDATE "user" SET status = 'active', is_active = TRUE WHERE id = $1`, officer); err != nil {
			t.Error(err)
		}
	})
	sessionOf(t, "cd@edify.org", seededPassword)
	if r := send(sessionOf(t, "cceo@edify.org", seededPassword).GetAccessToken(), users+officer+"/deactivate", "", nil); r.GetSaved() {
		t.Fatal("an officer closed an account")
	}
	saves(users+officer+"/deactivate", "", nil, "User '"+name+"' deactivated.")
	if open := text(`SELECT count(*)::text FROM refresh_token WHERE user_id = $1 AND revoked_at IS NULL`, officer); open != "0" {
		t.Errorf("%s sessions outlive the closed account", open)
	}
	saves(users+officer+"/activate", "", nil, "User '"+name+"' activated.")
	refuses(users+me+"/deactivate", nil, "You cannot deactivate the account you are signed in with.")

	// Only an organisation never given work is deleted.
	exec(`INSERT INTO partner SELECT (jsonb_populate_record(p, jsonb_build_object('id', $1::text, 'name', 'Go Setup Partner', 'user_id', NULL,
  'loan_lender_id', NULL))).* FROM partner p ORDER BY p.id LIMIT 1`, mine)
	exec(`INSERT INTO partner_member (id, created_at, updated_at, partner_id, name, role, title, phone, email, active)
 VALUES ($1, now(), now(), $1, 'Jo', 'staff', '', '', '', TRUE)`, mine)
	saves(users+"partner-organisations/"+mine+"/delete", "", nil, "Partner organisation 'Go Setup Partner' deleted permanently.")
	if left := text(`SELECT count(*)::text FROM partner_member WHERE partner_id = $1`, mine); left != "0" {
		t.Errorf("%s of its roster is left", left)
	}
	worked := text(`SELECT partner_id FROM partner_assignment ORDER BY id LIMIT 1`)
	if r := send(token, users+"partner-organisations/"+worked+"/delete", "", nil); r.GetSaved() {
		t.Fatal("a partner with history was deleted")
	}

	// A district is added and classified, then grouped.
	const at = "/admin-panel/region-district-setup"
	region := text(`SELECT g.id FROM region g WHERE g.country = 'Uganda' ORDER BY g.name LIMIT 1`)
	saves(at, "/admin/region-district-setup", map[string]string{"district_name": "Go Setup District", "region_id": region},
		"Successfully created district 'Go Setup District' inside region '"+text(`SELECT name FROM region WHERE id = $1`, region)+"'.")
	district := text(`SELECT id FROM district WHERE name = 'Go Setup District'`)
	saves(at, "create_group", map[string]string{"group_name": "Go Setup Route"}, "Secondary District Group 'Go Setup Route' created.")
	group := at + "/groups/" + text(`SELECT id FROM secondary_district_group WHERE name = 'Go Setup Route'`)
	refuses(group+"/approve", nil, "Add at least one secondary district before approval.")
	refuses(group+"/add", map[string]string{"district_id": district}, "'Go Setup District' is not classified as secondary. Classify it first.")
	saves(at+"/districts/"+district+"/classify", "", map[string]string{"district_type": "secondary"}, "'Go Setup District' classified as secondary.")
	saves(group+"/add", "", map[string]string{"district_id": district}, "Added 'Go Setup District' to 'Go Setup Route'.")
	saves(group+"/approve", "", nil, "'Go Setup Route' approved.")
	refuses(group+"/approve", nil, "This secondary district group is already approved.")
	saves(group+"/remove", "", map[string]string{"member_id": text(`SELECT id FROM secondary_district_group_member WHERE district_id = $1`, district)},
		"Removed 'Go Setup District' from 'Go Setup Route'.")

	// An imported row makes the school it names and records its scores.
	row := func(n, code, district string) {
		exec(`INSERT INTO unmatched_ssa_record (id, created_at, updated_at, school_id, school_name_raw, district_raw, date_of_ssa, scores, reason, status)
 VALUES ($1, now(), now(), $2, 'Go Setup School', $3, '2025-02-03', '{"christlike_behaviour": 6, "exposure_to_word_of_god": 7, "financial_health": 5,
  "leadership": 6, "government_requirement": 7, "learning_environment": 5, "teaching_environment": 6, "enrolment": 4, "_fy": "2025"}', 'x', 'pending')`,
			mine+n, code, district)
	}
	const queue = "/ssa/unmatched/" + mine
	row("1", "UG-990077001", "Go Setup District")
	row("2", "none", "Go Setup District")
	saves(queue+"1/hold", "", nil, "Unmatched SSA record held for review.")
	saves(queue+"1/create-school", "", nil, "Successfully created school 'Go Setup School' and matched SSA.")
	if got := text(`SELECT r.fy || ' ' || r.average_score || ' ' || r.verification_status || ' ' || u.status || ' ' || (SELECT count(*) FROM ssa_score x WHERE x.ssa_record_id = r.id)
 FROM ssa_record r JOIN school s ON s.id = r.school_id, unmatched_ssa_record u WHERE s.school_id = '990077001' AND u.id = $1`, mine+"1"); got != "2025 5.8 pending matched 8" {
		t.Errorf("the record is %q", got)
	}
	refuses(queue+"2/create-school", nil, "Cannot create school: raw school ID must contain numeric digits.")
	saves(queue+"2/ignore", "", nil, "Unmatched SSA record marked as ignored.")
	refuses(queue+"2/hold", nil, "This SSA record is already ignored.")

	// A suspected copy is a school of its own.
	school := text(`SELECT id FROM school WHERE school_id = '990077001'`)
	exec(`UPDATE school SET duplicate_status = 'potential' WHERE id = $1`, school)
	exec(`INSERT INTO data_quality_issue (id, created_at, updated_at, school_id, issue_type, severity, status, field_name, suggested_fix)
 VALUES ($1, now(), now(), $2, 'duplicate_risk', 'warning', 'open', 'duplicate_status', 'Review')`, mine, school)
	saves("/data-quality/duplicates/"+mine+"/unique", "", nil, "School 'Go Setup School' marked as unique. Duplicate issue resolved.")
	if got := text(`SELECT s.duplicate_status || ' ' || i.status FROM school s JOIN data_quality_issue i ON i.school_id = s.id WHERE i.id = $1`, mine); got != "not_duplicate resolved" {
		t.Errorf("the school is %q", got)
	}
}
