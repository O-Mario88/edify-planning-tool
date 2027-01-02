//go:build integration

package integration

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
)

// A file sent with a message is read by the people of the conversation and
// the Admin, and nobody else; each keeps their own star and their own filing.
func TestAMessagesFileIsReadByItsPeople(t *testing.T) {
	r := asPeople(t)
	const subject = "The signed register"
	lead := userIDOf(t, "pl1@edify.org")
	clear(t, `DELETE FROM messaging_messageattachment WHERE message_id IN (SELECT m.id FROM message m JOIN messaging_messagethread h ON h.id = m.thread_id WHERE h.subject = '`+subject+`')`,
		`DELETE FROM message WHERE thread_id IN (SELECT id FROM messaging_messagethread WHERE subject = '`+subject+`')`)
	sent := paperPDF("register")
	r.kept(r.fills("cceo", "/messages/new?context_type=school&context_id="+r.one(`SELECT id FROM school WHERE deleted_at IS NULL ORDER BY school_id LIMIT 1`), map[string]string{"recipient_ids": lead, "subject": subject, "body": "Please see the register.",
		"attachments": stageFile(t, r.tokens["cceo"], "register.pdf", "application/pdf", sent)}), "")
	id := r.one(`SELECT id FROM messaging_messageattachment WHERE file_name = 'register.pdf' ORDER BY created_at DESC LIMIT 1`)
	thread := r.one(`SELECT m.thread_id FROM messaging_messageattachment a JOIN message m ON m.id = a.message_id WHERE a.id = '` + id + `'`)
	for who, want := range map[string]int{"cceo": http.StatusOK, "pl1": http.StatusOK, "pl2": http.StatusNotFound, "cceo1": http.StatusNotFound, "admin": http.StatusOK} {
		status, _, raw := r.bytes(who, "/messages/attachments/"+id)
		if status != want && (want == http.StatusOK || status == http.StatusOK) {
			t.Errorf("%s asking for the file: %d, want %d", who, status, want)
		}
		if want == http.StatusOK && !bytes.Equal(raw, sent) {
			t.Errorf("%s was given another file", who)
		}
	}
	state := func(who, action string) int {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, baseURL+"/api/v1/messages/threads/"+thread+"/state", strings.NewReader(`{"action": "`+action+`"}`))
		req.Header.Set("Authorization", "Bearer "+r.tokens[who])
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	if state("pl1", "star") != http.StatusOK || state("pl1", "archive") != http.StatusOK || state("pl2", "star") == http.StatusOK {
		t.Error("a conversation is starred and filed by its own people only")
	}
	r.is(`SELECT string_agg(u.email || ' ' || p.starred || ' ' || (p.archived_at IS NOT NULL), ', ' ORDER BY u.email) FROM messaging_messageparticipant p JOIN "user" u ON u.id = p.user_id WHERE p.thread_id = '`+thread+`'`,
		"cceo@edify.org false false, pl1@edify.org true true")
}

func (r recordPages) bytes(who, target string) (int, http.Header, []byte) {
	r.Helper()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+"/api/v1/quick-export?"+url.Values{"target": {target}}.Encode(), nil)
	req.Header.Set("Authorization", "Bearer "+r.tokens[who])
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		r.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var raw bytes.Buffer
	_, _ = raw.ReadFrom(res.Body)
	return res.StatusCode, res.Header, raw.Bytes()
}

// The paper behind a leave is the employee's, their approver's and Human
// Resources' to open.
func TestALeavesPaperIsForThoseWhoDecideIt(t *testing.T) {
	r := asPeople(t)
	const ask = "/personal-time-off/request"
	cover := ""
	for _, item := range r.drawer("cceo", ask).GetItems() {
		if f := item.GetField(); f.GetName() == "covering_staff" {
			for _, o := range f.GetOptions() {
				if cover == "" {
					cover = o.GetValue()
				}
			}
		}
	}
	form := map[string]string{"type": "sick_leave", "start_date": nextWorkday(30), "end_date": nextWorkday(30), "covering_staff": cover, "coverage_notes": "One visit", "emergency_contact": "0700 000000"}
	r.refused(r.fills("cceo", ask, form), "supporting attachment")
	form["attachment"] = stageFile(t, r.tokens["cceo"], "doctor note.pdf", "application/pdf", paperPDF("note"))
	r.kept(r.fills("cceo", ask, form), "")
	leave := r.newest("leave", "attachment <> ''")
	clear(t, `DELETE FROM leave WHERE id = '`+leave+`'`)
	for who, opens := range map[string]bool{"cceo": true, "hr": true, "pl1": true, "pl2": false, "cceo1": false, "accountant": false} {
		if status, _, _ := r.bytes(who, "/leave/"+leave+"/attachment"); (status == http.StatusOK) != opens {
			t.Errorf("%s opening the doctor's note: %d", who, status)
		}
	}
}

// What the engines flag for the country is decided once by someone who may.
func TestACountrysFlagsAreDecided(t *testing.T) {
	r := asPeople(t)
	clear(t, `DELETE FROM leadership_decision_insight`, `DELETE FROM budget_intelligence_insight`)
	const at = "/country-profile/decisions"
	r.kept(r.fills("cd", at+"/rescan", nil), "")
	r.declined(r.press("cceo", at+"/rescan", "", nil))
	r.put(`INSERT INTO leadership_decision_insight (id, created_at, updated_at, generated_at, fy, scope_type, scope_id, scope_name, recommendation, reason, risk_level, confidence_level,
 confidence_score, suggested_action, risk_flags, metrics, financial_implication, status, decision_type, quarter)
VALUES ('rest-flag', now(), now(), now(), '` + fyNow() + `', 'country', 'auto:rest', 'Uganda', 'Hire one officer', 'Too many schools each', 'high', 'high', 0.9, 'Open a post', '{}', '{}', '', 'new', 'recruitment', 'Q1')`)
	decide := at + "/leadership/rest-flag"
	r.opensDrawer("cd", decide, "Too many schools each")
	r.refused(r.press("cd", decide, "", nil), "decision")
	r.declined(r.press("cceo", decide, "", map[string]string{"status": "accepted"}))
	r.kept(r.fills("cd", decide, map[string]string{"status": "accepted", "note": "From January"}), "")
	r.is(`SELECT status || ' ' || review_note FROM leadership_decision_insight WHERE id = 'rest-flag'`, "accepted From January")
	r.kept(r.fills("cd", at+"/rescan", nil), "")
	r.is(`SELECT status FROM leadership_decision_insight WHERE id = 'rest-flag'`, "accepted")
}

// Lists and small forms the pages open: each reads for those whose page
// offers it.
func TestListsBehindAFigureOpen(t *testing.T) {
	r := asPeople(t)
	fy := fyNow()
	for _, c := range []struct{ who, path string }{
		{"pl1", "/programme-rollout/schools?list=not_trained&fy=" + fy}, {"pl1", "/programme-rollout/schools?list=ssa_not_planned&fy=" + fy},
		{"cceo", "/planning/bulk-schedule-drawer?school_ids=" + strings.Join(strings.Split(r.one(`SELECT string_agg(school_id, ',') FROM (SELECT school_id FROM school WHERE deleted_at IS NULL ORDER BY school_id LIMIT 2) s`), ","), ",")},
		{"cd", "/country-budget/plan-sources?fy=" + fy + "&month=" + fmt.Sprint(monthOfFY())},
	} {
		if d := r.drawer(c.who, c.path); d == nil || d.GetTitle() == "" || len(d.GetItems()) == 0 {
			t.Errorf("%s opening %s: nothing in it", c.who, c.path)
		}
	}
	for _, c := range []struct{ who, path string }{{"pl1", "/team-targets/export"}, {"cd", "/partner-oversight/export"}} {
		status, _, raw := r.bytes(c.who, c.path)
		if status != http.StatusOK || bytes.Count(raw, []byte("\n")) < 2 {
			t.Errorf("%s taking %s: %d %.60q", c.who, c.path, status, raw)
		}
		if status, _, _ := r.bytes("partner", c.path); status == http.StatusOK {
			t.Errorf("a partner takes %s", c.path)
		}
	}
}

// The pages no journey passes through open for the people they are for, with
// their own heading, and not for others.
func TestThePagesOffTheJourneysOpen(t *testing.T) {
	r := asPeople(t)
	// A partner's calendar holds no one else's leave.
	r.lacks("partner", "/leave/calendar", r.one(`SELECT u.name FROM "user" u WHERE u.email = 'cceo@edify.org'`), r.one(`SELECT u.name FROM "user" u WHERE u.email = 'pl1@edify.org'`))
	for _, c := range []struct{ who, path, says, not string }{
		{"admin", "/admin-panel/page-access-matrix", "Page & Feature Access Matrix", "cceo"},
		{"admin", "/admin-panel/workflow-rules", "Workflow & Automation Rules", "cceo"},
		{"cceo", "/search", "Search", ""},
		{"cceo", "/fy", "Fiscal Year Overview", ""},
		{"cd", "/map", "School Map", "partner"},
		{"cceo", "/help/getting-started", "Getting Started with Edify", ""},
		{"cceo", "/help/features/my-plan", "My Plan", ""},
		{"cceo", "/help/roles/cceo", "CCEO Guide", ""},
		{"hr", "/culture-engagement", "Culture & Engagement", "cceo"},
		{"hr", "/leave/calendar", "Team Availability Calendar", ""},
		{"hr", "/payroll-readiness", "Payroll Readiness", "cceo"},
		{"hr", "/succession-planning", "Succession Planning", "cceo"},
		{"hr", "/wellness", "Staff Wellness & Support", "partner"},
		{"cceo", "/activities/closure/blocked", "Blocked Closures Directory", "partner"},
		{"cceo", "/completed-activities", "Completed Activities", "partner"},
		{"cceo", "/visits", "School Visits", ""},
	} {
		r.shows(c.who, c.path, c.says)
		if c.not != "" {
			if got := r.leadsTo(c.not, c.path); got == "" {
				t.Errorf("%s opens %s", c.not, c.path)
			}
		}
	}
}

// The Accountant ticks the payments a payment file is to hold: the form says
// what they come to, the file holds them and no others, and a payment that
// has left the list, or one of the other kind, stops it.
func TestAPaymentFileHoldsTheTickedPayments(t *testing.T) {
	r := asPeople(t)
	const page = "/accounts/batch-payments"
	clear(t, `DELETE FROM advance_request WHERE id LIKE 'zpay%'`, `DELETE FROM activity_schedule_cost_line WHERE id LIKE 'zpay%'`, `DELETE FROM activity WHERE id LIKE 'zpay%'`)
	copied := func(id, changes string) {
		r.put(`INSERT INTO activity SELECT w.* FROM jsonb_populate_record(NULL::activity, (SELECT to_jsonb(a) FROM activity a WHERE a.deleted_at IS NULL AND a.school_id IS NOT NULL ORDER BY a.id LIMIT 1) || jsonb_build_object('id', '` + id + `', ` + changes + `)) w`)
	}
	for i, id := range []string{"zpay1", "zpay2", "zpay3"} {
		copied(id, fmt.Sprintf(`'delivery_type', 'staff', 'payment_status', 'none', 'est_cost_cents', %d`, 41000+i))
		r.put(`INSERT INTO activity_schedule_cost_line SELECT w.* FROM jsonb_populate_record(NULL::activity_schedule_cost_line, (SELECT to_jsonb(a) FROM activity_schedule_cost_line a ORDER BY a.id LIMIT 1) || jsonb_build_object('id', '` + id + `', 'activity_id', '` + id + `')) w`)
		r.put(`INSERT INTO advance_request SELECT w.* FROM jsonb_populate_record(NULL::advance_request, (SELECT to_jsonb(a) FROM advance_request a ORDER BY a.id LIMIT 1) || jsonb_build_object('id', '` + id + `', 'activity_id', '` + id + `', 'budget_line_id', '` + id + `', 'status', 'confirmed_for_advance')) w`)
	}
	copied("zpay4", `'delivery_type', 'partner', 'status', 'ia_verified', 'payment_status', 'none', 'assigned_partner_id', (SELECT id FROM partner ORDER BY id LIMIT 1)`)
	drawn, err := screensv1connect.NewPageScreenServiceClient(http.DefaultClient, baseURL).GetPage(context.Background(),
		authed(&screensv1.GetPageRequest{Path: page}, r.tokens["accountant"]))
	if err != nil {
		t.Fatal(err)
	}
	answer := drawn.Msg
	if answer.GetSelection() == nil {
		t.Fatal("the payments cannot be ticked")
	}
	ids, words := [][]string{}, ""
	for _, segment := range answer.GetBlocks()[0].GetSegments().GetSegments() {
		of := []string{}
		for _, row := range segment.GetBlocks()[0].GetTable().GetRows() {
			of = append(of, row.GetPickId())
			words += " " + row.GetCells()[2].GetText()
		}
		ids = append(ids, of)
	}
	if len(ids) != 2 || len(ids[0]) < 3 || len(ids[1]) < 1 {
		t.Fatalf("the seed holds too few payments to tick: %v", ids)
	}
	partner := r.one(`SELECT p.name FROM activity a JOIN partner p ON p.id = a.assigned_partner_id WHERE a.id = '` + ids[1][0] + `'`)
	if !strings.Contains(words, partner) {
		t.Errorf("the partner is not named %q in %s", partner, words)
	}
	form := page + "/export-drawer?ids="
	two := ids[0][:2]
	total := r.one(`SELECT to_char(sum(est_cost_cents), 'FM999,999,999,999') FROM activity WHERE id IN ('` + strings.Join(two, "','") + `')`)
	r.opensDrawer("accountant", form+strings.Join(two, ","), "2 payments", total)
	to := r.kept(r.fills("accountant", form+strings.Join(two, ","), nil), "downloading")
	status, _, raw := r.file("accountant", to)
	if status != http.StatusOK || !bytes.Contains(raw, []byte("Records in this file,2")) || !bytes.Contains(raw, []byte(two[0])) ||
		!bytes.Contains(raw, []byte(two[1])) || bytes.Contains(raw, []byte(ids[0][2])) {
		t.Errorf("the file is not the two ticked payments: %d %s", status, raw)
	}
	r.refused(r.press("accountant", form+two[0]+","+ids[1][0], "", nil), "Tick one kind at a time")
	r.refused(r.press("accountant", form+two[0]+",nosuchpayment", "", nil), "no longer eligible")
	r.refused(r.press("accountant", form, "", nil), "Tick at least one payment")
	r.declined(r.press("cceo", form+two[0], "", nil))
}
