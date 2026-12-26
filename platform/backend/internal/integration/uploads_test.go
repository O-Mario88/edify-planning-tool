//go:build integration

package integration

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolimport"
)

// The upload pages (docs/migration/200-uploads-and-people-in-go.md): a file
// sent, its preview, its confirming and what it wrote, with nothing of the
// existing application behind the gateway.

// eastAfrica is Kampala's clock, as the gateway's own dates are read.
var eastAfrica = time.FixedZone("EAT", 3*60*60)

func openUploads(t *testing.T) recordPages {
	t.Helper()
	runSQL(t, "testdata/uploads_clear.sql")
	runSQL(t, "testdata/uploads.sql")
	t.Cleanup(func() { runSQL(t, "testdata/uploads_clear.sql") })
	return asPeople(t)
}

// send stages a CSV and presses the page form's button; the answer is what
// the page is told.
func (r recordPages) send(who, path, form, field, name string, rows [][]string, more ...string) *screensv1.SaveDrawerResponse {
	r.Helper()
	var sheet bytes.Buffer
	w := csv.NewWriter(&sheet)
	if err := w.WriteAll(rows); err != nil {
		r.Fatal(err)
	}
	return r.sendFile(who, path, form, field, name, "text/csv", sheet.Bytes(), more...)
}

func (r recordPages) sendFile(who, path, form, field, name, kind string, content []byte, more ...string) *screensv1.SaveDrawerResponse {
	r.Helper()
	values := map[string]string{field: stageFile(r.T, r.tokens[who], name, kind, content)}
	for i := 0; i+1 < len(more); i += 2 {
		values[more[i]] = more[i+1]
	}
	return r.press(who, path, form, values)
}

// press saves without expecting it to be kept.
func (r recordPages) press(who, path, form string, values map[string]string) *screensv1.SaveDrawerResponse {
	r.Helper()
	answer, err := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL).SaveDrawer(context.Background(),
		authed(&screensv1.SaveDrawerRequest{Path: path, Form: form, Values: values}, r.tokens[who]))
	if err != nil {
		return &screensv1.SaveDrawerResponse{Message: connect.CodeOf(err).String() + ": " + err.Error()}
	}
	return answer.Msg
}

func (r recordPages) refused(said *screensv1.SaveDrawerResponse, words string) {
	r.Helper()
	if words == "" {
		r.Errorf("which refusal? got %s", said)
	}
	if said.GetSaved() || !strings.Contains(said.String(), words) {
		r.Errorf("expected the refusal %q, got %s", words, said)
	}
}

func (r recordPages) kept(said *screensv1.SaveDrawerResponse, words string) string {
	r.Helper()
	if !said.GetSaved() || !strings.Contains(said.String(), words) {
		r.Fatalf("expected %q kept, got %s", words, said)
	}
	return said.GetRedirect()
}

func (r recordPages) opensDrawer(who, path string, words ...string) {
	r.Helper()
	answer, err := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL).GetDrawer(context.Background(),
		authed(&screensv1.GetDrawerRequest{Path: path}, r.tokens[who]))
	if err != nil {
		r.Errorf("%s as %s: %v", path, who, err)
		return
	}
	for _, word := range words {
		if !strings.Contains(answer.Msg.String(), word) {
			r.Errorf("%s as %s lacks %q: %s", path, who, word, answer.Msg)
		}
	}
}

// file downloads a workbook and reads a sheet's rows, the first sheet's when
// name is "".
func (r recordPages) file(who, target string) (int, [][]string, []byte) {
	r.Helper()
	at, more, _ := strings.Cut(target, "?")
	q, _ := url.ParseQuery(more)
	q.Set("target", at)
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+"/api/v1/quick-export?"+q.Encode(), nil)
	req.Header.Set("Authorization", "Bearer "+r.tokens[who])
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		r.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK {
		return res.StatusCode, nil, raw
	}
	name := "file.xlsx"
	if !bytes.HasPrefix(raw, []byte("PK")) {
		name = "file.csv"
	}
	rows, err := schoolimport.Records(name, raw)
	if err != nil {
		r.Fatalf("%s: %v", target, err)
	}
	return res.StatusCode, rows, raw
}

func (r recordPages) is(sql, want string) {
	r.Helper()
	if got := r.one(sql); got != want {
		r.Errorf("%s\n got %q\nwant %q", sql, got, want)
	}
}

func TestVisitsAreCompletedInBulk(t *testing.T) {
	r := openUploads(t)
	const page = "/uploads/bulk-completion/visit"
	today, yesterday := time.Now().In(eastAfrica).Format(time.DateOnly), time.Now().In(eastAfrica).AddDate(0, 0, -1).Format(time.DateOnly)
	for _, who := range []string{"ia", "admin"} {
		r.shows(who, page, "Bulk Upload — School Visits", "Export planned school visits", "Upload and preview", "No uploads yet.", "!Upload Center structured import")
	}
	r.refuses(page, "cceo", "pl1", "cd", "partner")
	r.refused(r.press("cceo", page, "file", map[string]string{"file": "x"}), "permission")

	status, rows, _ := r.file("ia", page+"/template?period=month")
	if status != http.StatusOK || strings.Join(rows[0], "|") != "Activity ID|School ID|Planned Date|School Visit ID|Completed Date" {
		t.Fatalf("the export: %d %v", status, rows[:min(2, len(rows))])
	}
	lines := map[string][]string{}
	for _, row := range rows[1:] {
		lines[row[0]] = row
	}
	for _, id := range []string{"upv1", "upv2", "upv5", "upv6", "uppart"} {
		if lines[id] == nil {
			t.Fatalf("the export lacks %s: %d lines", id, len(rows))
		}
	}
	if lines["upv3"] != nil || lines["upv4"] != nil {
		t.Fatal("the export offers finished or cancelled work")
	}
	if status, _, body := r.file("ia", page+"/template?period=range&start=2027-01-01&end=2026-01-01"); status != http.StatusBadRequest {
		t.Fatalf("a backward range: %d %s", status, body)
	}
	if status, _, _ := r.file("cceo", page+"/template"); status == http.StatusOK {
		t.Fatal("the export opened for an officer")
	}

	r.refused(r.send("ia", page, "file", "file", "up-none.csv", [][]string{{"Name", "Date"}, {"x", "y"}}), "Missing column(s): Activity ID, School ID, School Visit ID, Completed Date.")
	r.refused(r.send("ia", page, "file", "file", "up-other.csv", [][]string{{"Activity ID", "School ID", "Training ID", "Completed Date"}, {"x", "y", "z", "w"}}), "it belongs in the Trainings upload")
	r.refused(r.send("ia", page, "file", "file", "up-empty.csv", [][]string{{"Activity ID", "School ID", "School Visit ID", "Completed Date"}}), "no lines to complete")

	code := func(id string) string {
		return r.one(`SELECT s.school_id FROM activity a JOIN school s ON s.id = a.school_id WHERE a.id = '` + id + `'`)
	}
	sheet := [][]string{{"Activity ID", "School ID", "Planned Date", "School Visit ID", "Completed Date"},
		{"upv1", code("upv1"), "", "SV-880001", today}, {"upv2", code("upv2"), "", "sve-880002", yesterday},
		{"upv3", code("upv3"), "", "SV-770003", today}, {"upv4", code("upv4"), "", "SV-880004", today}, {"upv5", code("upv5"), "", "", ""},
		{"upv6", code("upv6"), "", "SV-770003", today}, {"upv1", code("upv1"), "", "SV-880001", today}, {"nosuch", "NOPE", "", "SV-880008", today},
		{"upv6", code("upv1"), "", "SV-880009", today}, {"uppart", code("uppart"), "", "SV-880010", today}, {"upv6", code("upv6"), "", "SV-880011", "2099-01-01"}}
	batch := r.kept(r.send("ia", page, "file", "file", "up-visits.csv", sheet), "Nothing is completed until you confirm")
	r.shows("ia", batch, "Preview: up-visits.csv", "Confirm bulk completion (3)", "Already completed with Salesforce ID SV-770003.", "This activity is cancelled.",
		"Left blank", "already belongs to another activity", "Same activity as row 2.", "nosuch is not a planned activity in your country.", "NOPE is not in the School Directory",
		"is not this activity's school", "is in the future", "Download error report")
	r.is(`SELECT string_agg(r.status, ' ' ORDER BY r.row_number) FROM bulk_completion_row r JOIN bulk_completion_batch b ON b.id = r.batch_id WHERE b.file_name = 'up-visits.csv'`,
		"ready ready already_completed invalid not_filled review duplicate invalid review ready invalid")
	r.is(`SELECT string_agg(status, ' ' ORDER BY id) FROM activity WHERE id IN ('upv1', 'upv2', 'uppart')`, "awaiting_ia_verification scheduled scheduled")
	r.shows("admin", batch, "Preview: up-visits.csv")
	r.refuses(batch, "cceo", "cd")

	r.opensDrawer("ia", batch+"/confirm", "Confirm bulk completion", "Complete 3 school visits")
	r.refused(r.press("cceo", batch+"/confirm", "", nil), "permission")
	r.kept(r.press("ia", batch+"/confirm", "", nil), "3 completed, 2 skipped, 5 not completed.")
	r.is(`SELECT string_agg(status || ' ' || salesforce_activity_id, ',' ORDER BY id) FROM activity WHERE id IN ('upv1', 'upv2', 'uppart')`,
		"ia_verified SV-880010,ia_verified SV-880001,ia_verified SVE-880002")
	r.is(`SELECT string_agg(ia_verification_status || ' ' || (actual_delivery_date = CASE id WHEN 'upv2' THEN '`+yesterday+`'::date ELSE '`+today+`'::date END), ',' ORDER BY id) FROM activity WHERE id IN ('upv1', 'upv2')`,
		"confirmed true,confirmed true")
	r.is(`SELECT count(DISTINCT subject_id)::text FROM audit_log WHERE action = 'bulk_completion_auto_approve' AND subject_id IN ('upv1', 'upv2') AND created_at > now() - interval '5 minutes'`, "2")
	r.is(`SELECT count(*)::text FROM notification WHERE context_id IN ('upv1', 'upv2') AND created_at > now() - interval '5 minutes' AND status <> 'resolved'`, "0")
	r.shows("ia", batch, "!Confirm bulk completion", "Completed and approved.", "Not matched")
	r.refused(r.press("ia", batch+"/confirm", "", nil), "already been confirmed")
	r.refused(r.press("ia", batch+"/cancel", "", nil), "already been confirmed")

	status, rows, raw := r.file("ia", batch+"/report")
	if status != http.StatusOK || strings.Join(rows[0][:5], "|") != "Row|Outcome|Status|Reason|Activity ID" || len(rows) != 8 {
		t.Fatalf("the error report: %d %v", status, rows)
	}
	if book, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw))); err != nil || !zipHolds(book, "Missing IDs") {
		t.Fatalf("the error report has no sheet of missing IDs (%v)", err)
	}

	again := r.kept(r.send("ia", page, "file", "file", "up-visits.csv", sheet), "File checked")
	r.shows("ia", again, "This file was uploaded before", "No line can be completed", "!Confirm bulk completion (")
	r.opensDrawer("ia", again+"/cancel", "Cancel this upload?")
	r.kept(r.press("ia", again+"/cancel", "", nil), "Nothing was completed.")
	r.shows("ia", page, "up-visits.csv", "Cancelled", "Completed")
}

func zipHolds(book *zip.Reader, sheet string) bool {
	for _, f := range book.File {
		if f.Name == "xl/workbook.xml" {
			in, err := f.Open()
			if err != nil {
				return false
			}
			raw, _ := io.ReadAll(in)
			return strings.Contains(string(raw), sheet)
		}
	}
	return false
}

func TestATrainingsSchoolsAreJoinedInBulk(t *testing.T) {
	r := openUploads(t)
	const page = "/uploads/bulk-completion/training"
	today := time.Now().In(eastAfrica).Format(time.DateOnly)
	schools := strings.Split(r.one(`SELECT string_agg(s.school_id, ',' ORDER BY s.id) FROM cluster_activity_attendance x JOIN school s ON s.id = x.school_id WHERE x.activity_id = 'uptr1'`), ",")
	guest := r.one(`SELECT school_id FROM school WHERE cluster_id IS DISTINCT FROM (SELECT cluster_id FROM activity WHERE id = 'uptr1') AND deleted_at IS NULL
 AND operational_status = 'active' AND region_id IS NOT NULL ORDER BY id LIMIT 1`)
	_, rows, _ := r.file("admin", page+"/template?period=fy&type=cluster_training")
	found := 0
	for _, row := range rows[1:] {
		if row[0] == "uptr1" {
			found++
		}
	}
	if found != 2 {
		t.Fatalf("the export has %d lines for a training two schools were invited to: %v", found, rows)
	}
	head := []string{"Activity ID", "School ID", "Training ID", "Completed Date", "Teachers Trained", "School Leaders Trained"}
	bad := r.kept(r.send("ia", page, "file", "file", "up-zero.csv", [][]string{head, {"uptr1", schools[0], "TS-990001", today, "0", "0"},
		{"upv1", schools[0], "TS-990002", today, "1", "x"}}), "File checked")
	r.shows("ia", bad, "add up to 0", "must be a whole number", "!Confirm bulk completion (")
	batch := r.kept(r.send("ia", page, "file", "file", "up-trainings.csv", [][]string{head, {"uptr1", schools[0], "TS-990001", today, "3", "1"},
		{"uptr1", schools[1], "", "", "", ""}, {"uptr1", guest, "TS-990001", today, "4", "2"}, {"uptr1", schools[0], "TS-990001", today, "3", "1"}}), "File checked")
	r.shows("ia", batch, "Confirm bulk completion (2)", "Joined to row 2's training.", "already listed for row 2's training")
	r.kept(r.press("ia", batch+"/confirm", "", nil), "2 completed, 1 skipped, 0 not completed.")
	r.is(`SELECT status || ' ' || teachers_attended || ' ' || leaders_attended || ' ' || salesforce_activity_id FROM activity WHERE id = 'uptr1'`, "ia_verified 7 3 TS-990001")
	// A school that was invited and did not come goes back to unplanned, as
	// the Complete form has it.
	r.is(`SELECT string_agg(s.school_id || ' ' || x.attended || ' ' || x.is_guest, ',' ORDER BY x.is_guest, x.attended DESC, s.id) FROM cluster_activity_attendance x JOIN school s ON s.id = x.school_id WHERE x.activity_id = 'uptr1'`,
		fmt.Sprintf("%s true false,%s true true", schools[0], guest))
	r.shows("ia", batch, "Completed with row 2's training.")
}

func TestSchoolsAreAddedAndUpdatedFromAFile(t *testing.T) {
	r := openUploads(t)
	const page = "/schools/upload"
	for _, who := range []string{"ia", "admin"} {
		r.shows(who, page, "School Upload", "Upload and preview", "Update existing school records", "Download Template", "Last Date of Enrolment")
	}
	r.refuses(page, "cceo", "pl1", "cd", "partner")
	if status, rows, _ := r.file("ia", page+"/template"); status != http.StatusOK || rows[0][0] != "School ID" {
		t.Fatalf("the template: %d %v", status, rows)
	}
	place := strings.Split(r.one(`SELECT d.name || '|' || g.name || '|' || c.id FROM cluster c JOIN sub_county g ON g.id = c.sub_county_id JOIN district d ON d.id = g.district_id
 WHERE c.deleted_at IS NULL AND c.status = 'active' AND c.district_id = d.id ORDER BY c.name, c.id LIMIT 1`), "|")
	taken := r.one(`SELECT school_id FROM school WHERE deleted_at IS NULL AND school_type = 'client' ORDER BY id LIMIT 1`)
	head := []string{"School ID", "School Name", "District", "Sub County", "Staff Name", "Current Partner Type", "Enrolment", "Last Date of Enrolment", "Phone", "Primary Contact", "School Shipping Address"}
	row := func(code, name string, more ...string) []string {
		return append([]string{code, name}, append(more, make([]string, 9-len(more))...)...)
	}
	r.refused(r.send("ia", page, "upload", "schools_file", "up-heads.csv", [][]string{{"School ID", "Place"}, {"UPT-1", "x"}}, "country", "UG"), "Missing required column(s): School Name")
	r.refused(r.sendFile("ia", page, "upload", "schools_file", "up-photo.pdf", "application/pdf", []byte("%PDF-1.4\n%%EOF"), "country", "UG"), "CSV")

	// The country comes first, and only this one's schools are taken.
	r.shows("ia", page, "Choose the country", "Uganda")
	one := [][]string{head, row("UPT-9", "Uplands Ninth", place[0])}
	r.refused(r.send("ia", page, "upload", "schools_file", "up-unsaid.csv", one), "Choose the country these schools are in.")
	r.refused(r.send("ia", page, "upload", "schools_file", "up-wrong.csv", one, "country", "KE"), "Choose a country from the list.")
	r.refused(r.send("ia", page, "upload", "schools_file", "up-kenya.csv", [][]string{{"School ID", "School Name", "Country"}, {"UPT-9", "Uplands Ninth", "Uganda"}, {"UPT-8", "Nairobi Hill", "Kenya"}}, "country", "UG"),
		"1 row names a country other than Uganda (Kenya). The first is row 3.")
	r.refused(r.send("ia", page, "upload", "schools_file", "up-elsewhere.csv", [][]string{head, row("UPT-9", "Uplands Ninth", "Kiambuland"), row("UPT-8", "Nairobi Hill", "Nakuruland")}, "country", "UG"),
		"None of its places are in Uganda (Kiambuland, Nakuruland)")
	r.is(`SELECT count(*)::text FROM school_import_batch WHERE file_name IN ('up-unsaid.csv', 'up-wrong.csv', 'up-kenya.csv', 'up-elsewhere.csv')`, "0")

	// A score for a school the directory does not have yet waits for it.
	scores := []string{"8", "7", "6", "5", "4", "3", "2", "1"}
	day := time.Now().In(eastAfrica).AddDate(0, 0, -2).Format(time.DateOnly)
	parked := r.kept(r.send("ia", "/ssa/upload", "form", "file", "up-parked.csv", [][]string{scoreHead, append([]string{"UPT-1", "Uplands Primary Unique", day}, scores...)}), "Checked 1 row.")
	r.kept(r.press("ia", strings.TrimSuffix(parked, "/preview/")+"/confirm", "", nil), "Unmatched School IDs queued: 1.")
	r.shows("ia", "/ssa/unmatched", "UPT-1")

	file := [][]string{head,
		row("UPT-1", "Uplands Primary Unique", place[0], place[1], "Upload Newperson", "Core Trained", "1,240", "05/11/2026", "0700000001", "Head One", "Plot 1"),
		row("UPT-2", "Uplands Secondary Unique", "", "", "Program Lead 1", "Odd"), row("UPT-5", "Uplands Fifth", "Nowhereland"),
		row(taken, "Renamed", place[0]), row("UPT-1", "Again"), row("", "No code"), row("UPT-3", ""), row("UPT-4", "Uplands Fourth", "", "", "", "", "lots", "someday")}
	at := r.kept(r.send("ia", page, "upload", "schools_file", "up-schools.csv", file, "country", "UG"), "Checked 8 rows.")
	r.shows("ia", at, "Confirming adds 3 schools and updates 0", "Uplands Primary Unique", "Confirm & Import", "was not recognised; Client is assumed", "'lots' is not a number of pupils", "'someday' is not a date")
	r.shows("ia", at+"?tab=duplicate", "is already in the directory", "it is on row 2")
	r.shows("ia", at+"?tab=blocked", "Missing School ID", "Missing School Name", "District 'Nowhereland' is not in Uganda")
	r.is(`SELECT count(*)::text FROM school WHERE school_id LIKE 'UPT-%'`, "0")
	r.refuses(at, "cceo", "cd")
	batch := strings.TrimSuffix(at, "/preview")
	r.opensDrawer("ia", batch+"/confirm", "Import these schools?", "New schools")
	r.refused(r.press("cceo", batch+"/confirm", "", nil), "permission")
	result := r.kept(r.press("ia", batch+"/confirm", "", nil), "3 created, 0 updated, 5 not imported.")
	r.refused(r.press("ia", batch+"/confirm", "", nil), "already")
	r.shows("ia", result, "Import Summary", "Created (New)", "Rows not imported", "Missing School ID")
	r.is(`SELECT s.name || '|' || s.school_type || '|' || s.enrollment || '|' || s.last_enrollment_date || '|' || s.school_phone || '|' || s.primary_contact_name || '|' || s.shipping_address || '|' || d.name || '|' || g.name
 || '|' || (s.region_id = d.region_id) || '|' || s.cluster_id FROM school s JOIN district d ON d.id = s.district_id JOIN sub_county g ON g.id = s.sub_county_id WHERE s.school_id = 'UPT-1'`,
		"Uplands Primary Unique|core_trained|1240|2026-11-05|0700000001|Head One|Plot 1|"+place[0]+"|"+place[1]+"|true|"+place[2])
	r.is(`SELECT u.email || '|' || u.status || '|' || u.is_active || '|' || u.active_role FROM "user" u JOIN staff_profile p ON p.user_id = u.id JOIN school s ON s.account_owner_id = p.id WHERE s.school_id = 'UPT-1'`,
		"pending.upload.newperson@edify.org|pending_invited|false|CCEO")
	r.is(`SELECT u.email || '|' || s.school_type || '|' || s.account_owner_status FROM "user" u JOIN staff_profile p ON p.user_id = u.id JOIN school s ON s.account_owner_id = p.id WHERE s.school_id = 'UPT-2'`, "pl1@edify.org|client|matched")
	r.is(`SELECT full_name || '|' || school_count FROM staff_setup_candidate WHERE full_name = 'Upload Newperson'`, "Upload Newperson|1")
	// The waiting score is filed, for someone else to verify.
	r.is(`SELECT x.verification_status || '|' || x.average_score || '|' || x.uploaded_by || '|' || (SELECT count(*) FROM ssa_score WHERE ssa_record_id = x.id)
 FROM ssa_record x JOIN school s ON s.id = x.school_id WHERE s.school_id = 'UPT-1'`, "pending|4.5|"+r.one(`SELECT id FROM "user" WHERE email = 'ia@edify.org'`)+"|8")
	r.shows("ia", "/uploads", "up-schools.csv")

	// The same School IDs again: skipped, or updated when asked, and an empty
	// cell clears nothing.
	again := [][]string{head, row("UPT-1", "Uplands Renamed", "", "", "", "", "1300"), row("UPT-2", "Uplands Secondary Unique", place[0], "", "Nobody Atall Upload Newperson Two")}
	skipped := r.kept(r.send("ia", page, "upload", "schools_file", "up-again.csv", again, "country", "UG"), "Checked 2 rows.")
	r.shows("ia", skipped, "No row can be imported", "!Confirm & Import")
	r.opensDrawer("ia", strings.TrimSuffix(skipped, "/preview")+"/cancel", "Cancel this import?")
	r.kept(r.press("ia", strings.TrimSuffix(skipped, "/preview")+"/cancel", "", nil), "Import cancelled.")
	r.shows("ia", strings.Replace(strings.TrimSuffix(skipped, "/preview"), "/upload/", "/uploads/", 1)+"/result", "Nothing was imported")
	again[2][4] = "Program Lead 2"
	updates := r.kept(r.send("admin", page, "upload", "schools_file", "up-update.csv", again, "country", "UG", "update_existing", "on"), "Checked 2 rows.")
	r.shows("admin", updates+"?tab=update", "Uplands Renamed")
	r.kept(r.press("admin", strings.TrimSuffix(updates, "/preview")+"/confirm", "", nil), "0 created, 2 updated, 0 not imported.")
	r.is(`SELECT name || '|' || enrollment || '|' || school_type || '|' || school_phone || '|' || account_owner_name_raw FROM school WHERE school_id = 'UPT-1'`, "Uplands Renamed|1300|core_trained|0700000001|Upload Newperson")
	r.is(`SELECT u.email || '|' || d.name FROM school s JOIN staff_profile p ON p.id = s.account_owner_id JOIN "user" u ON u.id = p.user_id JOIN district d ON d.id = s.district_id WHERE s.school_id = 'UPT-2'`, "pl2@edify.org|"+place[0])
	r.is(`SELECT string_agg(field_name || ':' || COALESCE(old_value, '') || '>' || new_value, ',' ORDER BY field_name) FROM school_change_log l JOIN school s ON s.id = l.school_id WHERE s.school_id = 'UPT-1'`,
		"enrollment:1240>1300,name:Uplands Primary Unique>Uplands Renamed")
}

var scoreHead = []string{"School ID", "School Name", "Assessment Date", "Christlike Behaviour", "Exposure to the Word of God", "Financial Health", "Leadership", "Learning Environment",
	"Government Requirement", "Teaching Environment", "Enrolment"}

func TestAssessmentsAreUploadedForAVerifier(t *testing.T) {
	r := openUploads(t)
	const page = "/ssa/upload"
	now := time.Now().In(eastAfrica)
	recent, future := now.AddDate(0, 0, -1).Format(time.DateOnly), now.AddDate(0, 0, 3).Format(time.DateOnly)
	lastYear := now.AddDate(-1, 0, 0).Format(time.DateOnly)
	made := r.kept(r.send("ia", "/schools/upload", "upload", "schools_file", "up-base.csv", [][]string{{"School ID", "School Name", "Phone"}, {"UPT-10", "Uplands Ten", "1"}, {"UPT-11", "Uplands Eleven", "1"}, {"UPT-12", "Uplands Twelve", "1"}}, "country", "UG"), "Checked 3 rows.")
	r.kept(r.press("ia", strings.TrimSuffix(made, "/preview")+"/confirm", "", nil), "3 created")
	r.shows("ia", page+"/", "file")
	r.refuses(page+"/", "cceo", "partner")
	line := func(code, name, day string, scores string) []string {
		return append([]string{code, name, day}, strings.Split(scores, ",")...)
	}
	const good = "8,7,6,5,4,3,2,1"
	r.refused(r.send("ia", page, "form", "file", "up-pupils.csv", [][]string{{"School ID", "New Enrolment"}, {"UPT-10", "300"}}), "Pupil enrolment is not part of the SSA upload.")
	r.refused(r.send("ia", page, "form", "file", "up-short.csv", [][]string{{"School ID", "Date"}, {"UPT-10", recent}}), "Missing required column(s): ")
	r.refused(r.send("cceo", page, "form", "file", "up-no.csv", [][]string{scoreHead, line("UPT-10", "", recent, good)}), "Only Impact Assessment and Admin")
	at := r.kept(r.send("ia", page, "form", "file", "up-scores.csv", [][]string{scoreHead,
		line("UPT-10", "", recent, good), line("UPT-10", "", recent, good), line("UPT-11", "", lastYear, "10,10,10,10,10,10,10,9"), line("UPT-11", "", recent, good),
		line("UPT-12", "", future, good), line("UPT-12", "", recent, "11,7,6,5,4,x,2,"), line("UPT-99", "Uplands Tenn", recent, good), line("", "", "", good)}), "Checked 8 rows.")
	r.shows("ia", at, "Confirming adds 3 assessments", "Confirm Import (3 ready)", "4.5 / 10", "9.9 / 10")
	r.shows("ia", at+"?tab=unmatched", "UPT-99", "Goes to the Unmatched SSA queue")
	r.shows("ia", at+"?tab=blocked", "is in the future", "is not between 0 and 10", "is not a number", "Missing score for", "Missing School ID", "Missing Assessment Date")
	r.shows("ia", at+"?tab=duplicate", "Duplicate of row 2 in this file")
	r.refuses(at, "cceo")
	batch := strings.TrimSuffix(at, "/preview/")
	r.opensDrawer("ia", batch+"/confirm", "Import these assessments?")
	result := r.kept(r.press("ia", batch+"/confirm", "", nil), "Rows received: 8. Imported: 3. Skipped, existing SSA: 1. Errors: 3. Unmatched School IDs queued: 1.")
	r.refused(r.press("ia", batch+"/confirm", "", nil), "already")
	r.shows("ia", result, "Import Result Summary", "Rows not imported", "Skipped: SSA already exists")
	r.is(`SELECT string_agg(s.school_id || ' ' || x.average_score || ' ' || x.verification_status || ' ' || x.collector_type || ' ' || (x.date_of_ssa AT TIME ZONE 'Africa/Kampala')::date, ',' ORDER BY s.school_id, x.date_of_ssa)
 FROM ssa_record x JOIN school s ON s.id = x.school_id WHERE s.school_id LIKE 'UPT-%'`, "UPT-10 4.5 pending ia "+recent+",UPT-11 9.9 pending ia "+lastYear+",UPT-11 4.5 pending ia "+recent)
	r.is(`SELECT u.school_name_raw || '|' || s.school_id FROM unmatched_ssa_record u JOIN school s ON s.id = u.suggested_school_id WHERE u.school_id = 'UPT-99'`, "Uplands Tenn|UPT-10")
	r.shows("ia", "/ssa/unmatched", "UPT-99")
	r.shows("ia", "/ssa/upload/history/", "up-scores.csv")
	// The uploaded school has no region, but every school carries its country
	// (country.PlaceSchools), so its uploader sees it and cannot confirm it.
	r.shows("ia", "/ssa/verification/", "Uplands Ten", "Your scores: a different verifier confirms them")
	r.is(`SELECT string_agg(DISTINCT c.code || ' ' || sc.source, ',') FROM country_registry.school_country sc
 JOIN country_registry.country c ON c.id = sc.country_id JOIN school s ON s.id = sc.school_id WHERE s.school_id LIKE 'UPT-%'`, "UG import")
	r.shows("admin", "/ssa/verification/", "Uplands Ten")

	// This year waits for last year's to be confirmed.
	early := r.kept(r.send("admin", page, "form", "file", "up-early.csv", [][]string{scoreHead, line("UPT-12", "", lastYear, good)}), "Checked 1 row.")
	r.kept(r.press("admin", strings.TrimSuffix(early, "/preview/")+"/confirm", "", nil), "Imported: 1.")
	late := r.kept(r.send("ia", page, "form", "file", "up-late.csv", [][]string{scoreHead, line("UPT-12", "", recent, good)}), "Checked 1 row.")
	r.shows("ia", late+"?tab=blocked", "Verify it first.", "No row can be imported")
	r.kept(r.press("ia", strings.TrimSuffix(late, "/preview/")+"/cancel", "", nil), "Import cancelled.")
	r.shows("ia", strings.TrimSuffix(late, "/preview/")+"/result/", "Nothing was imported")
}

// stageFile leaves a file waiting for the form it is sent with.
func stageFile(t *testing.T, token, name, kind string, content []byte) string {
	t.Helper()
	var body bytes.Buffer
	sent := multipart.NewWriter(&body)
	part, _ := sent.CreatePart(textproto.MIMEHeader{"Content-Disposition": {`form-data; name="file"; filename="` + name + `"`}, "Content-Type": {kind}})
	_, _ = part.Write(content)
	_ = sent.Close()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, baseURL+"/api/v1/files/stage", &body)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", sent.FormDataContentType())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, _ := io.ReadAll(res.Body)
	var kept struct {
		ID string `json:"id"`
	}
	if res.StatusCode != http.StatusOK || json.Unmarshal(raw, &kept) != nil || kept.ID == "" {
		t.Fatalf("staging %s: %d %s", name, res.StatusCode, raw)
	}
	return kept.ID
}
