//go:build integration

package integration

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

// Journey 18 of the acceptance list: an officer's planned visit is exported,
// completed from a file by Impact Assessment, matched exactly, and then gone
// from the calendar, done in My Plan, counted once in the officer's targets
// and kept on the school's record.
func TestAFileOfCompletedVisitsReachesTheCalendarAndTheTargets(t *testing.T) {
	r := openUploads(t)
	const code, name, page = "JRN-118", "Papyrus Bend Primary School", "/uploads/bulk-completion/visit"
	today := time.Now().In(eastAfrica).Format(time.DateOnly)
	school := r.newSchool("cceo", code, name)
	r.kept(r.scores("cceo", school, nil), "SSA score saved")
	visit := r.plansVisit("cceo", code)
	r.comesDue(visit)
	calendar := "/calendar?year=" + today[:4] + "&month=" + strings.TrimPrefix(today[5:7], "0")
	r.shows("cceo", calendar, visit)

	_, rows, _ := r.file("ia", page+"/template?period=month")
	line := slices.IndexFunc(rows, func(row []string) bool { return row[0] == visit })
	if line < 0 || rows[line][1] != code {
		t.Fatalf("the export lacks the visit: %d", line)
	}
	// Another school's code is no match, and nothing is guessed.
	head := []string{"Activity ID", "School ID", "Planned Date", "School Visit ID", "Completed Date"}
	other := r.one(`SELECT school_id FROM school WHERE school_id <> '` + code + `' AND deleted_at IS NULL ORDER BY id LIMIT 1`)
	wrong := r.kept(r.send("ia", page, "file", "file", "jrn-wrong.csv", [][]string{head, {visit, other, "", "SV-700118", today}}), "File checked")
	r.shows("ia", wrong, "is not this activity's school", "!Confirm bulk completion (")
	batch := r.kept(r.send("ia", page, "file", "file", "jrn-right.csv", [][]string{head, {visit, code, rows[line][2], "SV-700118", today}}), "Nothing is completed until you confirm")
	r.shows("cceo", calendar, visit)
	r.kept(r.press("ia", batch+"/confirm", "", nil), "1 completed")
	r.is(`SELECT status || ' ' || salesforce_activity_id FROM activity WHERE id = '`+visit+`'`, "ia_verified SV-700118")

	r.lacks("cceo", calendar, visit)
	r.shows("cceo", "/my-plan/"+visit, "SV-700118")
	r.refused(r.press("cceo", "/my-plan/"+visit+"/complete-drawer", "", map[string]string{"salesforce_id": "SV-700119", "actual_outcome": "Again"}), "Submission Error")
	fy := r.one(`SELECT fy FROM activity WHERE id = '` + visit + `'`)
	r.aimsForVisits("cceo", fy)
	tile := r.link("cceo", "/my-targets?fy="+fy+"&month="+monthOfFY(), "/my-targets/area-drawer", "area=school_visits")
	if text := r.drawerText("cceo", tile); strings.Count(text, name) != 1 {
		t.Errorf("the visit is counted %d times: %s", strings.Count(text, name), text)
	}
	profile, err := profileClient().GetSchoolProfile(context.Background(), authed(&screensv1.GetSchoolProfileRequest{SchoolId: school, Tab: "activities"}, r.tokens["ia"]))
	if err != nil || !strings.Contains(profile.Msg.String(), visit) {
		t.Errorf("the school's record lacks the visit: %v", err)
	}
}
