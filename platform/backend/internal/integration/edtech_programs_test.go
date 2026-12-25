//go:build integration

package integration

import (
	"strings"
	"sync"
	"testing"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

const (
	addPath    = "/edtech/programs/add"
	limitsPath = "/edtech/programs/limits/set"
)

const clearPrograms = `DO $$ DECLARE made varchar[]; BEGIN
 made := ARRAY(SELECT id FROM project WHERE code LIKE 'EDTECH-%');
 DELETE FROM partner_assignment WHERE project_id = ANY(made);
 DELETE FROM project_school_enrollment_history WHERE project_id = ANY(made);
 DELETE FROM project_school_assignment WHERE project_id = ANY(made);
END $$`

type enrolling struct {
	*technology
	// project is each program's, by its code; mine are open schools the
	// CCEO holds that are in no project, and codes their School IDs.
	project     map[string]string
	mine, codes []string
	staff       string
}

// startPrograms sets up Uganda's Foundations and Integration programs.
func startPrograms(t *testing.T) *enrolling {
	r := &enrolling{technology: startTechnology(t), project: map[string]string{}}
	var items []string
	t.Cleanup(func() {
		r.exec(clearPrograms)
		r.exec(`DELETE FROM activity_project_mapping WHERE project_id = ANY($1)`, items)
		r.exec(`DELETE FROM project WHERE id = ANY($1)`, items)
	})
	rows, err := admin.Query(r.ctx, `SELECT s.id, s.school_id FROM school s JOIN staff_profile o ON o.id = s.account_owner_id WHERE o.user_id = $1 AND s.deleted_at IS NULL AND s.closed_at IS NULL AND NOT EXISTS (SELECT 1 FROM project_school_assignment a WHERE a.school_id = s.id) ORDER BY s.id LIMIT 12`, r.ids["cceo"])
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id, code string
		if err := rows.Scan(&id, &code); err != nil {
			t.Fatal(err)
		}
		r.mine, r.codes = append(r.mine, id), append(r.codes, code)
	}
	if len(r.mine) < 12 {
		t.Fatal("too few schools")
	}
	r.staff = r.text(`SELECT id FROM staff_profile WHERE user_id = $1`, r.ids["cceo"])
	r.hides("cceo", addPath)
	r.refuses("cceo", addPath, nil, "No EdTech program is set up")
	r.shows("pc", "/edtech/programs", "No EdTech program is set up yet", "Set up a program")
	r.refuses("cceo", "/edtech/programs/new", nil, "")
	for _, code := range []string{"eft", "eit"} {
		r.saves("pc", "/edtech/programs/new", f("code", code))
		id := r.text(`SELECT project_id FROM edtech.program WHERE code = $1 AND ended_at IS NULL`, code)
		r.project[code], items = id, append(items, id)
	}
	return r
}

func (r *enrolling) add(who, program, schools string, more ...string) {
	r.t.Helper()
	r.saves(who, addPath+"?school_ids="+schools, f(append([]string{"programs", r.project[program], "reason", "asked"}, more...)...))
}

// waiting is the request that waits for a school in a program.
func (r *enrolling) waiting(program, school string) string {
	r.t.Helper()
	return r.text(`SELECT id::text FROM edtech.request WHERE project_id = $1 AND school_id = $2 AND status = 'waiting'`, r.project[program], school)
}

func (r *enrolling) counts(what, want, sql string, args ...any) {
	r.t.Helper()
	if got := r.text(sql, args...); got != want {
		r.t.Errorf("%s: %s, not %s", what, got, want)
	}
}

const enrolled = `SELECT count(*)::text FROM project_school_assignment WHERE project_id = $1 AND school_id = ANY($2)`

// A CCEO puts schools forward, the Project Coordinator answers each way, and
// the places follow.
func TestSchoolsJoinAnEdTechProgramWhenTheCoordinatorAccepts(t *testing.T) {
	r := startPrograms(t)
	one := addPath + "?school_ids=" + r.mine[0]
	began := r.text(`SELECT clock_timestamp()::text`)

	// Everybody else keeps out.
	for _, who := range []string{"retl", "ia", "cd", "rvp", "hrd"} {
		if got := r.send(who, one, f("programs", r.project["eft"], "reason", "asked")); got.GetSaved() {
			t.Errorf("%s added a school", who)
		}
	}
	r.refuses("cceo", limitsPath, f("project", r.project["eft"], "staff", r.staff, "fy", r.fy, "most", "900"), "")
	r.refuses("cceo", one, f("programs", r.project["eft"], "reason", "other"), "Say why")

	// Two places: the third school is refused, and nothing is half saved.
	r.saves("pc", limitsPath, f("project", r.project["eft"], "staff", r.staff, "fy", r.fy, "most", "2"))
	r.told("cceo", "Your places in EdTech Foundation Training")
	three := addPath + "?school_ids=" + strings.Join(r.mine[:3], ",")
	r.refuses("cceo", three, f("programs", r.project["eft"], "reason", "asked"), "2 places left in EdTech Foundation Training, and 3 chosen")
	r.counts("kept after a refusal", "0", `SELECT count(*)::text FROM edtech.request`)
	r.add("cceo", "eft", strings.Join(r.mine[:2], ","))
	r.told("pc", "Schools are waiting for an EdTech program")
	r.counts("enrolled before the answer", "0", enrolled, r.project["eft"], r.mine)
	r.refuses("cceo", addPath+"?school_ids="+r.mine[2], f("programs", r.project["eft"], "reason", "asked"), "0 places left")
	r.refuses("cceo", one, f("programs", r.project["eft"], "reason", "asked"), "Nothing was added")

	// A second message the same day would only be noise.
	r.add("cceo", "eit", r.mine[2])
	r.counts("messages to the Project Coordinator", "1", `SELECT count(*)::text FROM notification WHERE recipient_id = $1 AND title = 'Schools are waiting for an EdTech program' AND created_at >= $2::text::timestamptz`, r.ids["pc"], began)

	// The answer is the Project Coordinator's alone.
	first := r.waiting("eft", r.mine[0])
	for _, who := range []string{"cceo", "pl", "retl", "cd", "ia"} {
		if got := r.send(who, "/edtech/programs/accept?ids="+first, nil); got.GetSaved() {
			t.Errorf("%s accepted a school", who)
		}
	}
	r.shows("pc", "/edtech/programs", r.codes[0], r.codes[2], "The school asked", "schools selected")
	r.shows("cceo", "/edtech/programs", "My EdTech schools", r.codes[0], "Withdraw")
	r.lacks("cceo", "/edtech/programs", "Move to another program")

	// Returned: told why, and the place is free.
	r.refuses("pc", "/edtech/programs/return?ids="+first, nil, "")
	r.saves("pc", "/edtech/programs/return?ids="+first, f("note", "No power yet. Try next year."))
	r.told("cceo", "Schools returned from EdTech")
	r.shows("cceo", "/edtech/programs", "No power yet")
	r.shows("cceo", "/edtech/schools/"+r.mine[0], "Returned", "No power yet")
	r.refuses("pc", "/edtech/programs/accept?ids="+first, nil, "answered already")
	r.add("cceo", "eft", r.mine[3])

	// Accepted: it is in the program's project, using the CCEO's place.
	second := r.waiting("eft", r.mine[1])
	r.saves("pc", "/edtech/programs/accept?ids="+second, nil)
	r.told("cceo", "Schools accepted into EdTech")
	r.counts("whose place", r.staff, `SELECT assigned_staff_id FROM project_school_assignment WHERE project_id = $1 AND school_id = $2`, r.project["eft"], r.mine[1])
	r.refuses("cceo", addPath+"?school_ids="+r.mine[4], f("programs", r.project["eft"], "reason", "asked"), "0 places left")
	r.shows("pc", "/edtech/programs?tab=eft", r.codes[1], "Assign it to a partner, or plan it", "Assign to partner")
	r.shows("retl", "/edtech/programs?tab=eft", r.codes[1])
	r.lacks("retl", "/edtech/programs?tab=eft", "Assign to partner")

	// Moved: it joins the other program at once, and the CCEO is told.
	third := r.waiting("eft", r.mine[3])
	r.saves("pc", "/edtech/programs/move?ids="+third, f("to", r.project["eit"], "note", "It had Foundations"))
	r.told("cceo", "Schools moved to EdTech Integration Training")
	r.counts("moved in", "1", enrolled, r.project["eit"], []string{r.mine[3]})
	r.counts("the first request", "moved", `SELECT status::text FROM edtech.request WHERE id = $1::uuid`, third)

	// Withdrawn by the CCEO, waiting and accepted.
	r.saves("cceo", "/edtech/programs/withdraw?ids="+r.waiting("eit", r.mine[2]), nil)
	member := r.text(`SELECT id FROM project_school_assignment WHERE project_id = $1 AND school_id = $2`, r.project["eft"], r.mine[1])
	leave := "/edtech/programs/members/" + member + "/withdraw"
	if got := r.send("ia", leave, f("reason", "other", "note", "x")); got.GetSaved() {
		t.Error("ia withdrew a school")
	}
	form, err := r.drawers.GetDrawer(r.ctx, authed(&screensv1.GetDrawerRequest{Path: leave}, r.tokens["cceo"]))
	if err != nil || form.Msg.GetRefusal() != "" {
		t.Fatalf("the way out: %v %s", err, form.Msg.GetRefusal())
	}
	reason := ""
	for _, i := range form.Msg.GetDrawer().GetItems() {
		if i.GetField().GetName() == "reason" {
			reason = i.GetField().GetOptions()[1].GetValue()
		}
	}
	r.saves("cceo", leave, f("reason", reason, "note", "Closed for works"))
	r.counts("left", "0", enrolled, r.project["eft"], []string{r.mine[1]})
	r.counts("its history", "withdrawn", `SELECT status::text FROM edtech.request WHERE id = $1::uuid`, second)
	r.add("cceo", "eft", r.mine[4]+","+r.mine[5])

	// An accepted school is planned and handed to a partner where every
	// project's schools are.
	r.saves("pc", "/edtech/programs/accept?ids="+r.waiting("eft", r.mine[5]), nil)
	r.shows("pc", "/projects/planning?project="+r.project["eft"], r.codes[5])
	handed := r.text(`SELECT id FROM project_school_assignment WHERE project_id = $1 AND school_id = $2`, r.project["eft"], r.mine[5])
	r.saves("pc", "/projects/planning/bulk-partner?assignments="+handed, f("partner_id", r.text(`SELECT id FROM partner ORDER BY id LIMIT 1`), "purpose_of_visit", "training_follow_up", "override_reason", "Nearest"))
	r.shows("pc", "/edtech/programs?tab=eft&step=2", r.codes[5], "sets the day")
	r.refuses("cceo", "/edtech/programs/members/"+handed+"/withdraw", f("reason", reason), "")

	// Many at once, by School ID, and by the Project Coordinator directly.
	r.saves("pc", "/edtech/programs/accept?ids="+r.waiting("eft", r.mine[4]), nil)
	r.saves("pc", addPath, f("codes", r.codes[6]+", "+r.codes[7]+"\n"+r.codes[8], "programs", r.project["eft"], "reason", "core"))
	r.counts("in the program", "5", enrolled, r.project["eft"], r.mine)
	r.refuses("pc", addPath, f("codes", "NO-SUCH", "programs", r.project["eft"], "reason", "core"), "NO-SUCH")
	r.counts("the CCEO's accepted places", "2", `SELECT count(*)::text FROM project_school_assignment WHERE project_id = $1 AND assigned_staff_id = $2`, r.project["eft"], r.staff)

	// Below what is used, a limit is refused; asking and giving more works.
	r.refuses("pc", limitsPath, f("project", r.project["eft"], "staff", r.staff, "fy", r.fy, "most", "1"), "at least that many")
	r.saves("cceo", "/edtech/programs/limits/ask", f("project", r.project["eft"], "more", "3", "why", "Six more schools have power"))
	r.told("pc", "More places are asked for")
	r.refuses("cceo", "/edtech/programs/limits/ask", f("project", r.project["eft"], "more", "3", "why", "Again"), "asked for this program already")
	r.shows("pc", "/edtech/programs?tab=limits", "Six more schools have power", "Decline")
	r.saves("pc", "/edtech/programs/asks/"+r.text(`SELECT id::text FROM edtech.place_ask`)+"/decline", f("note", "Not this year"))
	r.told("cceo", "No more places in EdTech Foundation Training")
	r.saves("cceo", "/edtech/programs/limits/ask", f("project", r.project["eft"], "more", "3", "why", "Please"))
	r.saves("pc", limitsPath, f("project", r.project["eft"], "staff", r.staff, "fy", r.fy, "most", "5"))
	r.counts("the ask", "given", `SELECT status::text FROM edtech.place_ask WHERE why = 'Please'`)
	r.add("cceo", "eft", r.mine[9])

	// A Program Lead's team school uses the place of the CCEO who has it.
	r.add("pl", "eft", r.mine[10])
	r.counts("the officer's place", r.staff, `SELECT staff_id FROM edtech.request WHERE school_id = $1 AND status = 'waiting'`, r.mine[10])

	if status, body := r.download("pc", "/edtech/programs/export?tab=eft"); status != 200 || !strings.HasPrefix(body, "PK") {
		t.Errorf("the workbook: %d", status)
	}
	r.counts("saves on the record", "true", `SELECT (count(*) >= 10)::text FROM audit_log WHERE action LIKE 'edtech.school_%' AND created_at > now() - interval '5 minutes'`)
}

// The general Add to Project cannot go round the Project Coordinator.
func TestAnEdTechProgramIsJoinedOnlyByItsOwnForm(t *testing.T) {
	r := startPrograms(t)
	r.exec(`UPDATE project SET status = 'active' WHERE id = $1`, r.project["eft"])
	got := r.send("cceo", "/schools/"+r.mine[0]+"/assign-to-project", f("project_id", r.project["eft"]))
	if got.GetSaved() {
		t.Error("Add to Project put a school in an EdTech program")
	}
	got = r.send("cceo", "/schools/bulk-assign-project-drawer?school_ids="+r.codes[0], f("project_id", r.project["eft"]))
	if got.GetSaved() {
		t.Error("bulk Add to Project put a school in an EdTech program")
	}
	r.counts("enrolled", "0", enrolled, r.project["eft"], r.mine)
	for path, want := range map[string]string{"/schools/" + r.mine[0] + "/assign-to-project": r.mine[0], "/schools/bulk-assign-project-drawer?school_ids=" + r.codes[0]: r.codes[0]} {
		form, err := r.drawers.GetDrawer(r.ctx, authed(&screensv1.GetDrawerRequest{Path: path}, r.tokens["cceo"]))
		if err != nil {
			t.Fatal(err)
		}
		text := form.Msg.String()
		if !strings.Contains(text, addPath+"?school_ids="+want) {
			t.Errorf("%s does not lead to the EdTech programs", path)
		}
		if strings.Contains(text, r.project["eft"]) {
			t.Errorf("%s offers the program as a project", path)
		}
		form, err = r.drawers.GetDrawer(r.ctx, authed(&screensv1.GetDrawerRequest{Path: addPath + "?school_ids=" + want}, r.tokens["cceo"]))
		if err != nil || form.Msg.GetRefusal() != "" || !strings.Contains(form.Msg.String(), "Suggested: EdTech Foundation Training") {
			t.Errorf("the form for %s: %v %s", want, err, form.Msg.GetRefusal())
		}
	}
}

// Two people cannot both take the last place.
func TestTheLastEdTechPlaceIsTakenOnce(t *testing.T) {
	r := startPrograms(t)
	r.saves("pc", limitsPath, f("project", r.project["eft"], "staff", r.staff, "fy", r.fy, "most", "1"))
	var done sync.WaitGroup
	for _, school := range r.mine[:6] {
		done.Add(1)
		go func() {
			defer done.Done()
			_, _ = r.drawers.SaveDrawer(r.ctx, authed(&screensv1.SaveDrawerRequest{Path: addPath + "?school_ids=" + school, Values: f("programs", r.project["eft"], "reason", "asked")}, r.tokens["cceo"]))
		}()
	}
	done.Wait()
	r.counts("places taken", "1", `SELECT count(*)::text FROM edtech.request WHERE status = 'waiting'`)
}

// The year, the steps and the places come from the records.
func TestEdTechProgramStepsAndYearsFollowTheRecords(t *testing.T) {
	r := startPrograms(t)
	r.saves("pc", limitsPath, f("project", r.project["eft"], "staff", r.staff, "fy", r.fy, "most", "2"))
	r.add("cceo", "eft", r.mine[0]+","+r.mine[1])
	r.saves("pc", "/edtech/programs/accept?ids="+r.waiting("eft", r.mine[0])+","+r.waiting("eft", r.mine[1]), nil)
	r.taughtAt(r.mine[0], "EDTECH_FOUNDATIONS", r.day(-2), "scheduled")
	const work = `activity_name_snapshot = 'zt-taught' AND school_id = $1`
	was := r.text(`SELECT COALESCE(project_id, '') FROM activity WHERE `+work, r.mine[0])
	id := r.text(`SELECT id FROM activity WHERE `+work, r.mine[0])
	t.Cleanup(func() { r.exec(`UPDATE activity SET project_id = NULLIF($2, '') WHERE id = $1`, id, was) })
	r.exec(`UPDATE activity SET project_id = $2 WHERE id = $1`, id, r.project["eft"])
	const tab = "/edtech/programs?tab=eft"
	r.shows("pc", tab+"&step=3", r.codes[0])
	r.exec(`UPDATE activity SET status = 'awaiting_ia_verification' WHERE id = $1`, id)
	r.shows("pc", tab+"&step=4", r.codes[0], "Impact Assessment verifies it")
	r.exec(`UPDATE activity SET status = 'ia_verified' WHERE id = $1`, id)
	r.shows("pc", tab+"&step=5", r.codes[0])
	r.lacks("pc", tab+"&step=5", r.codes[1])
	r.exec(`UPDATE activity SET status = 'cancelled' WHERE id = $1`, id)
	r.shows("pc", tab+"&step=1", r.codes[0], r.codes[1])

	// Joined and finished last year: out of this year, its place free.
	// Joined last year and not finished: carried over, its place used.
	last := r.text(`SELECT (make_date($1::int - 1, 9, 1))::text`, r.fy)
	before := r.text(`SELECT ($1::int - 1)::text`, r.fy)
	r.exec(`UPDATE project_school_assignment SET created_at = $2::date WHERE project_id = $1`, r.project["eft"], last)
	r.exec(`UPDATE activity SET status = 'ia_verified', fy = $2 WHERE id = $1`, id, before)
	r.lacks("pc", tab, r.codes[0])
	r.shows("pc", tab, r.codes[1])
	r.shows("pc", tab+"&fy="+before, r.codes[0], r.codes[1])
	r.add("cceo", "eft", r.mine[2])
	r.refuses("cceo", addPath+"?school_ids="+r.mine[3], f("programs", r.project["eft"], "reason", "asked"), "0 places left")
}

// The older project's schools are sorted into the programs, keeping what
// was done.
func TestAnOlderEdTechProjectIsSortedIntoThePrograms(t *testing.T) {
	r := startPrograms(t)
	r.saves("pc", "/edtech/programs/new", f("code", "olp"))
	olp := r.text(`SELECT project_id FROM edtech.program WHERE code = 'olp'`)
	t.Cleanup(func() { r.exec(`UPDATE project SET status = 'closed' WHERE id = $1`, olp) })
	old := r.text(`SELECT id FROM project WHERE code = 'SP-EDTECH'`)
	var had []string
	r.exec(`INSERT INTO project_school_assignment (created_at, updated_at, id, project_id, school_id, baseline_band, exception_approved_by, exception_reason, exception_status, impact_classification) VALUES (now(), now(), 'zt-old-1', $1, $2, '', '', '', '', ''), (now(), now(), 'zt-old-2', $1, $3, '', '', '', '', '')`, old, r.mine[0], r.mine[1])
	had = append(had, "zt-old-1", "zt-old-2")
	t.Cleanup(func() { r.exec(`DELETE FROM project_school_assignment WHERE id = ANY($1)`, had) })
	r.shows("pc", "/edtech/programs", "Schools still in an older EdTech project")
	path := "/edtech/programs/sort?from=" + old + "&suits=eft"
	if got := r.send("cceo", path, f("to", r.project["eft"], "schools", r.mine[0])); got.GetSaved() {
		t.Error("the CCEO sorted schools")
	}
	r.saves("pc", path, f("to", r.project["eft"], "schools", r.mine[0]))
	r.counts("in the program", "1", enrolled, r.project["eft"], r.mine)
	r.counts("still on the old record", "2", enrolled, old, r.mine[:2])
}
