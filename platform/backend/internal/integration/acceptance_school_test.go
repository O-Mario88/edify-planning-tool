//go:build integration

package integration

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// drawer opens a drawer as who, failing when it is refused.
func (r recordPages) drawer(who, path string) *screensv1.PageDrawer {
	r.Helper()
	answer, err := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL).GetDrawer(context.Background(),
		authed(&screensv1.GetDrawerRequest{Path: path}, r.tokens[who]))
	if err != nil || answer.Msg.GetDrawer() == nil {
		r.Fatalf("%s as %s did not open: %v %v", path, who, answer, err)
	}
	return answer.Msg.GetDrawer()
}

// fills opens a drawer, changes the named fields and saves what it then
// holds, as the app does.
func (r recordPages) fills(who, path string, changed map[string]string) *screensv1.SaveDrawerResponse {
	r.Helper()
	values := map[string]string{}
	for _, item := range r.drawer(who, path).GetItems() {
		if f := item.GetField(); f.GetName() != "" && f.GetValue() != "" {
			values[f.GetName()] = f.GetValue()
		}
	}
	for name, value := range changed {
		values[name] = value
	}
	return r.press(who, path, "", values)
}

// link is the address on who's page that holds every part.
func (r recordPages) link(who, path string, parts ...string) string {
	r.Helper()
	page, err := r.get(who, path)
	if err != nil {
		r.Fatalf("%s as %s: %v", path, who, err)
	}
next:
	for _, piece := range strings.Split(page, `"href":"`)[1:] {
		href, _, _ := strings.Cut(piece, `"`)
		for _, part := range parts {
			if !strings.Contains(href, part) {
				continue next
			}
		}
		return href
	}
	r.Fatalf("%s as %s holds no link with %v:\n%s", path, who, parts, shorten(page))
	return ""
}

// newSchool puts a client school in the officer's own cluster, through the
// Add School drawer.
func (r recordPages) newSchool(who, code, name string) (id string) {
	r.Helper()
	cluster := r.one(`SELECT c.id FROM cluster c JOIN "user" u ON u.email = '` + who + `@edify.org' JOIN staff_profile sp ON sp.user_id = u.id
 WHERE c.deleted_at IS NULL AND c.status = 'active' AND c.responsible_staff_id = sp.id ORDER BY c.id LIMIT 1`)
	r.kept(r.fills(who, "/schools/create-drawer", map[string]string{"school_id": code, "salesforce_account_id": "001" + code, "name": name,
		"district_id": r.one(`SELECT district_id FROM cluster WHERE id = '` + cluster + `'`), "sub_county_id": r.one(`SELECT COALESCE(sub_county_id, '') FROM cluster WHERE id = '` + cluster + `'`),
		"school_type": "client", "enrollment": "320", "cluster_id": cluster}), "was added to the directory")
	// Its work leaves the officer's weeks with the test, so that no other
	// test's week carries it.
	r.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), `UPDATE activity SET deleted_at = now() WHERE school_id = (SELECT id FROM school WHERE school_id = $1)`, code)
	})
	return r.one(`SELECT id FROM school WHERE school_id = '` + code + `'`)
}

func (r recordPages) scores(who, school string, scores map[string]string) *screensv1.SaveDrawerResponse {
	r.Helper()
	all := map[string]string{"score_christlike_behaviour": "7", "score_exposure_to_word_of_god": "6", "score_financial_health": "2", "score_leadership": "4",
		"score_government_requirement": "6", "score_learning_environment": "5", "score_teaching_environment": "6", "score_enrolment": "7"}
	for name, score := range scores {
		all["score_"+name] = score
	}
	return r.fills(who, "/schools/"+school+"/ssa-entry", all)
}

// plansTraining books an In-school Training and its visit from the Schedule
// drawer, on the first day the calendar takes, and answers the pair.
func (r recordPages) plansTraining(who, code, intervention string) (training, visit string) {
	r.Helper()
	client := screensv1connect.NewPlanningDrawerServiceClient(http.DefaultClient, baseURL)
	opened, err := client.GetPlanningDrawer(context.Background(), authed(&screensv1.GetPlanningDrawerRequest{SchoolId: code, Kind: "schedule"}, r.tokens[who]))
	if err != nil {
		r.Fatal(err)
	}
	d := opened.Msg.GetDrawer()
	course := ""
	for _, t := range d.GetTrainings() {
		if t.GetSsaIntervention() == intervention {
			course = t.GetId()
			break
		}
	}
	said := ""
	for day := time.Now().AddDate(0, 0, 3); said != "yes" && day.Before(time.Now().AddDate(0, 0, 20)); day = day.AddDate(0, 0, 1) {
		saved, err := client.SavePlanningDrawer(context.Background(), authed(&screensv1.SavePlanningDrawerRequest{SchoolId: code, Kind: "schedule", Values: map[string]string{
			"purpose_of_visit": "in_school_training", "activity_type": "in_school_training", "recommendation_reason": d.GetRecommendationReason(),
			"scheduled_date": day.Format(time.DateOnly), "executor_type": "staff", "delivery_type": "staff", "activity_purpose_text": "Keep a budget",
			"catalogue_item_id": course, "facilitating_partner_id": ""}}, r.tokens[who]))
		if err != nil {
			r.Fatal(err)
		}
		if said = saved.Msg.GetError(); saved.Msg.GetSaved() {
			said = "yes"
		}
	}
	if said != "yes" {
		r.Fatalf("no day took the training: %s", said)
	}
	of := `SELECT id FROM activity WHERE school_id = (SELECT id FROM school WHERE school_id = '` + code + `') AND deleted_at IS NULL AND activity_type = `
	const newest = ` ORDER BY created_at DESC LIMIT 1`
	return r.one(of + `'in_school_training'` + newest), r.one(of + `'school_visit'` + newest)
}

// plansVisit books a donor's visit from the Schedule drawer on the first day
// the calendar takes.
func (r recordPages) plansVisit(who, code string) string {
	r.Helper()
	client, said := screensv1connect.NewPlanningDrawerServiceClient(http.DefaultClient, baseURL), ""
	for day := time.Now().AddDate(0, 0, 3); day.Before(time.Now().AddDate(0, 0, 20)); day = day.AddDate(0, 0, 1) {
		saved, err := client.SavePlanningDrawer(context.Background(), authed(&screensv1.SavePlanningDrawerRequest{SchoolId: code, Kind: "schedule", Values: map[string]string{
			"purpose_of_visit": "donor_visit", "activity_type": "school_visit", "scheduled_date": day.Format(time.DateOnly), "executor_type": "staff",
			"delivery_type": "staff", "activity_purpose_text": "Show the donor the school"}}, r.tokens[who]))
		if err != nil {
			r.Fatal(err)
		}
		if saved.Msg.GetSaved() {
			return r.one(`SELECT id FROM activity WHERE school_id = (SELECT id FROM school WHERE school_id = '` + code + `') AND deleted_at IS NULL ORDER BY created_at DESC LIMIT 1`)
		}
		said = saved.Msg.GetError()
	}
	r.Fatalf("no day took the visit: %s", said)
	return ""
}

// comesDue makes planned work due today, as if its day had come.
func (r recordPages) comesDue(activities ...string) {
	r.Helper()
	if _, err := admin.Exec(context.Background(), `UPDATE activity SET planned_date = current_date, scheduled_date = now() WHERE id = ANY($1)`, activities); err != nil {
		r.Fatal(err)
	}
}

// Journeys 3 and 4 of the acceptance list: a school is added, assessed and
// verified, the training its weakest score asks for is planned, its money
// asked for, approved, paid, received and accounted for, and the training is
// held, returned once, sent again and verified.
func TestANewSchoolGoesFromTheRegisterToClearedAccounts(t *testing.T) {
	r := asPeople(t)
	const code, name = "JRN-001", "Journey Hope Primary School"
	school := r.newSchool("cceo", code, name)
	status := func(id string) string { return r.one(`SELECT status FROM activity WHERE id = '` + id + `'`) }

	r.refused(r.fills("cceo", "/schools/create-drawer", map[string]string{"school_id": code, "salesforce_account_id": "001" + code + "B", "name": name + " Annex",
		"district_id": r.one(`SELECT district_id FROM school WHERE id = '` + school + `'`), "school_type": "client"}), "already")
	r.shows("cceo", "/clusters/"+r.one(`SELECT cluster_id FROM school WHERE id = '`+school+`'`), name)

	// The score: refused past 10, taken once, verified by another.
	r.refused(r.scores("cceo", school, map[string]string{"leadership": "14"}), "Enter a score from 0 to 10")
	r.kept(r.scores("cceo", school, nil), "SSA score saved")
	r.refused(r.press("cceo", "/schools/"+school+"/ssa-entry", "", map[string]string{"date_of_ssa": time.Now().Format(time.DateOnly), "score_christlike_behaviour": "1",
		"score_exposure_to_word_of_god": "1", "score_financial_health": "1", "score_leadership": "1", "score_government_requirement": "1",
		"score_learning_environment": "1", "score_teaching_environment": "1", "score_enrolment": "1"}), "SSA already exists")
	r.kept(r.fills("ia", "/ssa/verification/"+r.one(`SELECT id FROM ssa_record WHERE school_id = '`+school+`'`)+"/verify", nil), "verified")

	training, visit := r.plansTraining("cceo", code, "financial_health")
	r.shows("cceo", "/my-plan", name)

	// The week's money, taken from the plan.
	week := r.one(`SELECT l.weekly_fund_request_id FROM weekly_fund_request_line l JOIN activity_schedule_cost_line c ON c.id = l.activity_budget_line_id WHERE c.activity_id = '` + visit + `' LIMIT 1`)
	starts, err := time.Parse(time.DateOnly, r.one(`SELECT week_start_date::text FROM weekly_fund_request WHERE id = '`+week+`'`))
	if err != nil {
		t.Fatal(err)
	}
	fy, month := schooldirectory.OperationalFY(starts), starts.Format("1")
	asked := func() string { return r.one(`SELECT status FROM weekly_fund_request WHERE id = '` + week + `'`) }
	owner := r.one(`SELECT id FROM "user" WHERE email = 'cceo@edify.org'`)
	tail := "?" + url.Values{"fy": {fy}, "week": {starts.Format(time.DateOnly)}, "staff": {""}, "period_tab": {"week"}}.Encode()
	send, theWeek := "/fund-requests/weekly/"+week+"/confirm"+tail, url.Values{"cceo": {owner}, "fy": {fy}, "month": {month}, "week": {starts.Format(time.DateOnly)}}.Encode()
	r.kept(r.fills("cceo", send, nil), "submitted for supervisor approval")

	// Journey 24: each decision reaches the person waiting for it, and a
	// notice is gone once what it asked for is done.
	r.told("pl1", "weekly_fund_request_submitted", week, 1)
	r.told("pl2", "weekly_fund_request_submitted", week, 0)
	r.refused(r.press("pl1", "/fund-approvals/return?"+theWeek, "", nil), "reason")
	r.kept(r.fills("pl1", "/fund-approvals/return?"+theWeek, map[string]string{"reason": "Add the second visit"}), "returned")
	r.told("cceo", "weekly_fund_request_returned", week, 1)
	r.told("pl1", "weekly_fund_request_submitted", week, 0)
	r.kept(r.fills("cceo", send, nil), "submitted for supervisor approval")
	r.told("cceo", "weekly_fund_request_returned", week, 0)
	back := "/fund-requests/weekly/" + week + "/return-drawer" + tail
	r.declined(r.press("pl2", back, "", map[string]string{"reason": "Not my team"}))
	r.kept(r.fills("pl1", back, map[string]string{"reason": "Check the day"}), "returned to its owner")
	r.is(`SELECT status FROM weekly_fund_request WHERE id = '`+week+`'`, "returned_by_pl")
	r.kept(r.fills("cceo", send, nil), "submitted for supervisor approval")
	r.told("pl1", "weekly_fund_request_submitted", week, 1)
	approve := "/fund-approvals/approve?" + theWeek
	r.kept(r.fills("pl1", approve, nil), "approved and sent to the Accountant")
	r.told("pl1", "weekly_fund_request_submitted", week, 0)
	r.told("cceo", "weekly_fund_request_approved", week, 1)
	r.told("accountant", "weekly_fund_request_ready", week, 1)
	r.refused(r.press("pl1", approve, "", nil), "not awaiting your approval")
	desk := r.link("accountant", "/todos", "/disbursements?", week)
	pay := r.link("accountant", desk, "action=disburse_advance", week)
	r.kept(r.fills("accountant", pay, map[string]string{"reference": "MM-778899"}), "Advance disbursed")
	r.told("accountant", "weekly_fund_request_ready", week, 0)
	r.told("cceo", "weekly_fund_request_disbursed", week, 1)
	r.refused(r.press("accountant", pay, "", map[string]string{"reference": "MM-778899", "method": "mobile_money"}), "Only a confirmed request")
	receipt := "/fund-requests/weekly/" + week + "/confirm-receipt" + tail
	r.refused(r.press("cceo", receipt, "", nil), "Confirm only after receiving the bank message")
	r.kept(r.fills("cceo", receipt, map[string]string{"bank_message_received": "yes"}), "Receipt confirmed")
	r.told("cceo", "weekly_fund_request_disbursed", week, 0)

	// The day comes: the pair is handed in together.
	r.comesDue(training, visit)
	complete := "/my-plan/" + visit + "/complete-drawer"
	done := map[string]string{"ssa_collected": "no", "salesforce_id": "TS-700001", "visit_salesforce_id": "SV-700001",
		"teachers_attended": "6", "leaders_attended": "2", "actual_outcome": "A term budget was drafted", "actual_delivery_date": time.Now().Format(time.DateOnly)}
	r.kept(r.fills("cceo", complete, done), "")
	// A phone whose first answer was lost sends the same form again
	// (journey 17): it is one completion, and nobody else's.
	rows := r.one(`SELECT count(*) FROM audit_log WHERE subject_id IN ('` + training + `', '` + visit + `')`)
	r.kept(r.press("cceo", complete, "", done), "saved already")
	r.is(`SELECT count(*) FROM audit_log WHERE subject_id IN ('`+training+`', '`+visit+`')`, rows)
	if again := r.press("cceo1", complete, "", done); again.GetSaved() {
		t.Errorf("another officer's repeat was taken: %s", again)
	}
	r.leads("pl1", "/dashboard?view=execution", "/pl/review-queue/"+visit+"/drawer")

	// The lead returns only the visit; the officer sends it again by itself.
	r.kept(r.fills("pl1", "/pl/review-queue/"+visit+"/return-drawer", map[string]string{"reason": "Say what was agreed"}), "returned to CCEO")
	r.kept(r.fills("pl1", "/pl/review-queue/"+training+"/drawer", nil), "verified")
	again := r.drawer("cceo", complete)
	if text := again.String(); strings.Contains(text, "Training ID") || !strings.Contains(text, "Say what was agreed") {
		t.Errorf("the returned visit's drawer: %.600s", text)
	}
	r.kept(r.fills("cceo", complete, map[string]string{"actual_outcome": "The head teacher agreed to keep the budget"}), "")
	if got := status(training) + " " + status(visit); got != "ia_verified submitted_to_pl" {
		t.Errorf("the pair after the visit was sent again: %s", got)
	}
	r.kept(r.fills("pl1", "/pl/review-queue/"+visit+"/drawer", nil), "verified")
	if got := status(training) + " " + status(visit); got != "ia_verified ia_verified" {
		t.Errorf("the pair in the end: %s", got)
	}

	// The accounts: a shortfall is explained, the lead agrees, the accountant clears.
	accounts := "/my-plan/" + visit + "/accountability"
	paid := r.one(`SELECT disbursed_amount::text FROM weekly_fund_request WHERE id = '` + week + `'`)
	file := stageFile(t, r.tokens["cceo"], "receipt.pdf", "application/pdf", []byte("%PDF-1.4\n%%EOF\n"))
	r.refused(r.fills("cceo", accounts, map[string]string{"amount_spent": "9000", "amount_returned": "0", "netsuite_code": "EXP-1", "receipt_file": file}), "less than the disbursed amount")
	r.kept(r.fills("cceo", accounts, map[string]string{"amount_spent": "9000", "amount_returned": r.one(`SELECT (` + paid + ` - 9000)::text`), "netsuite_code": "EXP-1", "receipt_file": file,
		"variance_note": "Lunch was cheaper"}), "")
	advance := r.one(`SELECT id FROM advance_request WHERE activity_id = '` + visit + `'`)
	r.refused(r.press("cceo", "/fund-requests/advances/"+advance+"/pl-approve"+tail, "", nil), "cannot approve your own")
	r.refused(r.press("pl2", "/fund-requests/advances/"+advance+"/pl-approve"+tail, "", nil), "another Program Lead's team")
	r.told("pl1", "advance_accountability_submitted", advance, 1)
	redo := "/fund-requests/advances/" + advance + "/pl-return" + tail
	r.declined(r.press("pl2", redo, "", map[string]string{"reason": "Not my team"}))
	r.kept(r.fills("pl1", redo, map[string]string{"reason": "The receipt is blurred"}), "returned for correction")
	r.told("cceo", "accountability_pl_returned", advance, 1)
	file = stageFile(t, r.tokens["cceo"], "clear receipt.pdf", "application/pdf", []byte("%PDF-1.4\n%%EOF\n"))
	r.kept(r.fills("cceo", accounts, map[string]string{"amount_spent": "9000", "amount_returned": r.one(`SELECT (` + paid + ` - 9000)::text`), "netsuite_code": "EXP-1", "receipt_file": file,
		"variance_note": "Lunch was cheaper"}), "")
	r.kept(r.press("pl1", "/fund-requests/advances/"+advance+"/pl-approve"+tail, "", nil), "sent to the Accountant")
	r.told("pl1", "advance_accountability_submitted", advance, 0)
	r.told("accountant", "advance_accountability_ready", advance, 1)
	clear := r.link("accountant", r.link("accountant", "/todos", "/disbursements?", week), "action=confirm_accountability", week)
	r.kept(r.fills("accountant", clear, nil), "Accountability cleared")
	r.told("accountant", "advance_accountability_ready", advance, 0)
	r.refused(r.press("accountant", clear, "", nil), "No submitted accountability")
	// Every notice of the money opens the week it is about.
	r.is(`SELECT count(*)::text FROM notification n JOIN "user" u ON u.id = n.recipient_id WHERE n.category = 'finance' AND n.context_type IN ('WeeklyFundRequest', 'AdvanceRequest')
  AND (n.context_id = '`+week+`' OR n.context_id = '`+advance+`') AND n.target_route NOT LIKE '%`+week+`%'`, "0")
	r.is(`SELECT n.title || ' ' || n.target_route FROM notification n WHERE n.recipient_id = '`+owner+`' AND n.source_event_type = 'accountability_cleared' AND n.context_id = '`+week+`'`,
		"Accountability cleared /fund-requests/weekly/"+week)
	if got := asked() + " " + r.one(`SELECT accounted_amount::text || ' ' || (accounted_amount + returned_amount = disbursed_amount)::text FROM weekly_fund_request WHERE id = '`+week+`'`); got != "accounted 9000 true" {
		t.Errorf("the week in the end: %s", got)
	}

	// A year on the school is assessed again, and what the training was for
	// has moved. The year is made to pass by dating the first score back.
	if _, err := admin.Exec(context.Background(), `UPDATE ssa_record SET fy = (fy::int - 1)::text, date_of_ssa = date_of_ssa - interval '1 year' WHERE school_id = $1`, school); err != nil {
		t.Fatal(err)
	}
	r.kept(r.scores("cceo", school, map[string]string{"financial_health": "6"}), "SSA score saved")
	assessed := func() string {
		profile, err := profileClient().GetSchoolProfile(context.Background(), authed(&screensv1.GetSchoolProfileRequest{SchoolId: school, Tab: "ssa"}, r.tokens["cceo"]))
		if err != nil {
			t.Fatal(err)
		}
		return profile.Msg.String()
	}
	r.kept(r.fills("ia", "/ssa/verification/"+r.one(`SELECT id FROM ssa_record WHERE school_id = '`+school+`' ORDER BY date_of_ssa DESC LIMIT 1`)+"/verify", nil), "verified")
	if text := assessed(); !strings.Contains(text, "+4") {
		t.Errorf("the profile does not show the gain of four: %.4000s", text)
	}
}

// The other half: the training comes back and is sent again without its visit.
func TestAReturnedTrainingIsSentAgainWithoutItsVisit(t *testing.T) {
	r := asPeople(t)
	const code = "JRN-002"
	school := r.newSchool("cceo", code, "Kalungi Faith Academy")
	r.kept(r.scores("cceo", school, nil), "SSA score saved")
	training, visit := r.plansTraining("cceo", code, "financial_health")
	r.comesDue(training, visit)
	complete := "/my-plan/" + training + "/complete-drawer"
	r.kept(r.fills("cceo", complete, map[string]string{"ssa_collected": "no", "salesforce_id": "TS-700002", "visit_salesforce_id": "SV-700002", "teachers_attended": "6"}), "")
	r.kept(r.fills("pl1", "/pl/review-queue/"+training+"/return-drawer", map[string]string{"reason": "Count the teachers again"}), "returned to CCEO")
	if text := r.drawer("cceo", complete).String(); strings.Contains(text, "School visit ID") || !strings.Contains(text, "Teachers attended") {
		t.Errorf("the returned training's drawer: %.600s", text)
	}
	r.kept(r.fills("cceo", complete, map[string]string{"teachers_attended": "9"}), "")
	r.is(`SELECT status || ' ' || teachers_attended FROM activity WHERE id = '`+training+`'`, "submitted_to_pl 9")
	r.is(`SELECT status || ' ' || salesforce_activity_id FROM activity WHERE id = '`+visit+`'`, "submitted_to_pl SV-700002")
}

// Journeys 6 and 7: a cluster is made and filled, a meeting and a training
// are held there, a school that was not invited comes, and each school's
// record and the cluster's figures say so. The training is one Impact
// Assessment has linked to a second intervention, which once could not be
// planned at all.
func TestAClusterMeetsTrainsAndCountsWhoCame(t *testing.T) {
	r := asPeople(t)
	ctx := context.Background()
	district, sub := r.one(`SELECT district_id FROM cluster WHERE name = 'Cluster A'`), r.one(`SELECT sc.id FROM sub_county sc JOIN cluster c ON c.district_id = sc.district_id WHERE c.name = 'Cluster A' ORDER BY sc.name LIMIT 1`)
	officer := r.one(`SELECT id FROM "user" WHERE email = 'cceo@edify.org'`)
	r.kept(r.fills("cceo", "/clusters/create-drawer", map[string]string{"district_id": district, "name": "Journey Cluster", "sub_county_ids": sub,
		"responsible_staff_id": officer, "cluster_leader_name": "Grace N"}), "Successfully created cluster")
	cluster := r.one(`SELECT id FROM cluster WHERE name = 'Journey Cluster'`)
	ids := []string{}
	for code, name := range map[string]string{"JRN-011": "Lakeview Bright Academy", "JRN-012": "Hillside Morning Star", "JRN-013": "Riverbank Seed School"} {
		r.kept(r.fills("cceo", "/schools/create-drawer", map[string]string{"school_id": code, "salesforce_account_id": "001" + code, "name": name,
			"district_id": district, "sub_county_id": sub, "school_type": "client", "enrollment": "200", "cluster_id": ""}), "was added to the directory")
		ids = append(ids, r.one(`SELECT id FROM school WHERE school_id = '`+code+`'`))
	}
	r.kept(r.fills("cceo", "/clusters/"+cluster+"/bulk-assign-drawer", map[string]string{"school_ids": strings.Join(ids, ",")}), "assigned 3 schools")

	course := r.one(`SELECT i.id FROM activity_catalogue_item i WHERE i.display_name = 'Budgeting'`)
	if _, err := admin.Exec(ctx, `INSERT INTO activity_intervention_mapping SELECT (jsonb_populate_record(m, jsonb_build_object('id', 'jrn000001', 'is_primary', false,
  'relationship', 'secondary', 'intervention', 'leadership', 'priority', 99))).* FROM activity_intervention_mapping m WHERE m.catalogue_item_id = $1 AND m.active AND m.is_primary LIMIT 1`, course); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(ctx, `DELETE FROM activity_intervention_mapping WHERE id = 'jrn000001'`); err != nil {
			t.Errorf("removing the test's mapping: %v", err)
		}
	})
	plans := func(path string, values map[string]string) string {
		said := ""
		for day := time.Now().AddDate(0, 0, 3); day.Before(time.Now().AddDate(0, 0, 20)); day = day.AddDate(0, 0, 1) {
			values["scheduled_date"], values["cluster_id"], values["invited_school_ids"], values["facilitating_partner_id"] = day.Format(time.DateOnly), cluster, ids[0]+","+ids[1], "staff"
			saved := r.fills("cceo", path+"?cluster_id="+cluster, values)
			if saved.GetSaved() {
				return r.one(`SELECT id FROM activity WHERE cluster_id = '` + cluster + `' ORDER BY created_at DESC LIMIT 1`)
			}
			said = saved.GetError()
		}
		t.Fatalf("%s: no day took it: %s", path, said)
		return ""
	}
	training := plans("/clusters/schedule-training-drawer", map[string]string{"catalogue_item_id": course})
	r.is(`SELECT focus_intervention FROM activity WHERE id = '`+training+`'`, "financial_health")
	meeting := plans("/clusters/schedule-meeting-drawer", map[string]string{"meeting_kind": "only_meeting", "focus_intervention": "leadership"})
	r.comesDue(training, meeting)

	held := func(id string) string { return "/my-plan/" + id + "/complete-drawer" }
	r.refused(r.fills("cceo", held(training), map[string]string{"salesforce_id": "TS-700011"}), "requires attendance")
	r.kept(r.fills("cceo", held(training), map[string]string{"salesforce_id": "TS-700011", "teachers_attended": "9", "leaders_attended": "3",
		"attended_school_ids": strings.Join(ids, ","), "actual_outcome": "Budgets were drafted"}), "")
	r.refused(r.fills("cceo", held(meeting), map[string]string{"salesforce_id": "TS-700011", "leaders_attended": "4"}), "already used")
	r.kept(r.fills("cceo", held(meeting), map[string]string{"salesforce_id": "TS-700012", "leaders_attended": "4", "attended_school_ids": ids[0]}), "")
	for _, id := range []string{training, meeting} {
		r.kept(r.fills("pl1", "/pl/review-queue/"+id+"/drawer", nil), "verified")
	}

	// A school that came unasked counts as asked, one that stayed away goes
	// back to unplanned (the owner's rule), and the work names who led it.
	register := "/clusters/" + cluster + "?tab=attendance"
	r.shows("cceo", register, `"text":"100%"`, `"label":"Consecutive Misses"`, "Attending")
	leader := r.one(`SELECT name FROM "user" WHERE id = '` + officer + `'`)
	page, err := r.get("cceo", register)
	if err != nil || strings.Count(page, `"text":"`+leader+`"`) < 2 {
		t.Errorf("the two sessions do not name %s (%v)", leader, err)
	}
	r.is(`SELECT string_agg(attended::text, ',' ORDER BY attended) FROM cluster_activity_attendance WHERE activity_id = '`+training+`'`, "true,true,true")
	r.is(`SELECT string_agg(school_id, ',') FROM cluster_activity_attendance WHERE activity_id = '`+meeting+`'`, ids[0])
}
