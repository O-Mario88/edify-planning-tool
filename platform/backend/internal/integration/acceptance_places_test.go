//go:build integration

package integration

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
)

// A school changes hands, cluster and state, and keeps its history each time.
// Only the people whose school it is, or who oversee it, do each step.
func TestASchoolChangesHandsClustersAndState(t *testing.T) {
	r := asPeople(t)
	ctx := context.Background()
	school := r.newSchool("cceo", "JRN-401", "Changing Hands Primary School")
	at := "/schools/" + school
	owner := func(who string) {
		t.Helper()
		r.is(`SELECT split_part(u.email, '@', 1) FROM school s JOIN staff_profile sp ON sp.id = s.account_owner_id JOIN "user" u ON u.id = sp.user_id WHERE s.id = '`+school+`'`, who)
	}

	// Handed over by the impact office, one and many.
	owner("cceo")
	hand := map[string]string{"new_owner_id": r.staffOf("cceo2"), "reason": "The officer moved to another district", "confirm": "on", "open_activity_decision": "transfer"}
	r.declined(r.press("pl1", at+"/transfer-owner", "", hand))
	r.declined(r.fills("ia", at+"/transfer-owner", map[string]string{"new_owner_id": r.staffOf("cceo2"), "reason": "x"}))
	r.kept(r.fills("ia", at+"/transfer-owner", hand), "")
	owner("cceo2")
	hand["new_owner_id"] = r.staffOf("cceo")
	r.kept(r.fills("ia", "/schools/bulk-transfer-owner?school_ids="+school, hand), "")
	owner("cceo")
	r.is(`SELECT count(*) FROM audit_log WHERE subject_id = '`+school+`' AND action = 'school.owner_transferred'`, "2")

	// Moved between the officer's clusters.
	was := r.one(`SELECT cluster_id FROM school WHERE id = '` + school + `'`)
	other := r.one(`SELECT id FROM cluster WHERE deleted_at IS NULL AND status = 'active' AND responsible_staff_id = '` + r.staffOf("cceo") + `' AND id <> '` + was + `' ORDER BY id LIMIT 1`)
	move := map[string]string{"cluster_action_type": "existing", "existing_cluster_id": other, "reason": "Nearer to the meeting place", "confirm_change": "on"}
	r.declined(r.fills("cceo", at+"/add-to-cluster", map[string]string{"cluster_action_type": "existing", "existing_cluster_id": other}))
	r.kept(r.fills("cceo", at+"/add-to-cluster", move), "")
	r.is(`SELECT cluster_id FROM school WHERE id = '`+school+`'`, other)
	schools := screensv1connect.NewSchoolActionServiceClient(http.DefaultClient, baseURL)
	together := func() *screensv1.BulkAssignClusterResponse {
		t.Helper()
		said, err := schools.BulkAssignCluster(ctx, authed(&screensv1.BulkAssignClusterRequest{SchoolIds: []string{school}, ClusterId: was}, r.tokens["cceo"]))
		if err != nil {
			t.Fatalf("the ticked schools were not moved: %v", err)
		}
		return said.Msg
	}
	if said := together(); said.GetResult().GetSaved() {
		t.Errorf("a school in a cluster was moved by the ticked-schools form: %v", said)
	}
	r.declined(r.press("cceo2", "/clusters/"+other+"/schools/"+school+"/remove", "", map[string]string{"reason": "Not theirs"}))
	r.kept(r.fills("cceo", "/clusters/"+other+"/schools/"+school+"/remove", map[string]string{"reason": "It meets with another group", "confirm": "on"}), "")
	if said := together(); !said.GetResult().GetSaved() {
		t.Errorf("a school with no cluster was not added: %v", said)
	}
	r.is(`SELECT cluster_id FROM school WHERE id = '`+school+`'`, was)
	project := r.one(`SELECT project_id FROM project_school_assignment ORDER BY project_id LIMIT 1`)
	enrol := &screensv1.BulkAssignProjectRequest{SchoolIds: []string{school}, ProjectId: project}
	if said, err := schools.BulkAssignProject(ctx, authed(enrol, r.tokens["cd"])); err != nil || !said.Msg.GetResult().GetSaved() {
		t.Errorf("the school did not join the project: %v %v", said, err)
	}
	r.is(`SELECT count(*) FROM project_school_assignment WHERE school_id = '`+school+`' AND project_id = '`+project+`'`, "1")

	// Its cluster is renamed by its officer, and one of another's is not.
	edit := "/clusters/" + was + "/edit-drawer"
	name := r.one(`SELECT name FROM cluster WHERE id = '` + was + `'`)
	r.declined(r.press("cceo2", edit, "", map[string]string{"name": "Taken"}))
	r.kept(r.fills("cceo", edit, map[string]string{"name": name + " North"}), "")
	r.is(`SELECT name FROM cluster WHERE id = '`+was+`'`, name+" North")
	r.kept(r.fills("cceo", edit, map[string]string{"name": name}), "")
	r.is(`SELECT cluster_id FROM school WHERE id = '`+school+`'`, was)

	// Closed and opened again; its work is cancelled, not deleted.
	end := map[string]string{"closure_type": "temporary", "reason_category": "financial", "reason": "The owner closed the school for two terms"}
	r.declined(r.press("cceo2", at+"/close-drawer", "", end))
	r.refused(r.fills("cceo", at+"/close-drawer", map[string]string{"closure_type": "temporary", "reason_category": "financial", "reason": "Closed"}), "at least 20 characters")
	r.kept(r.fills("cceo", at+"/close-drawer", end), "is closed")
	r.lacks("cceo", "/planning", "Changing Hands Primary School")
	r.refused(r.fills("cceo", at+"/reopen", map[string]string{"enrollment": "310", "reason": "Open"}), "at least 20 characters")
	r.refused(r.fills("cceo", at+"/reopen", map[string]string{"enrollment": "many", "reason": "The owner opened the school again"}), "as a number")
	r.kept(r.fills("cceo", at+"/reopen", map[string]string{"enrollment": "310", "reason": "The owner opened the school again"}), "")
	r.refused(r.press("cceo", at+"/reopen", "", map[string]string{"enrollment": "310", "reason": "The owner opened the school again"}), "not closed")
	r.is(`SELECT count(*) FROM school WHERE id = '`+school+`' AND deleted_at IS NULL`, "1")

	// A cluster with schools is kept; an empty one goes.
	r.declined(r.press("cceo", "/clusters/"+was+"/delete", "", nil))
	where := map[string]string{"name": "Journey Empty Cluster", "district_id": r.one(`SELECT district_id FROM cluster WHERE id = '` + was + `'`),
		"sub_county_ids": r.one(`SELECT COALESCE(sub_county_id, '') FROM cluster WHERE id = '` + was + `'`), "cluster_type": "mixed"}
	r.kept(r.fills("cceo", "/clusters/create-drawer", where), "")
	empty := r.newest("cluster", `name = 'Journey Empty Cluster'`)
	r.declined(r.press("cceo2", "/clusters/"+empty+"/delete", "", nil))
	r.kept(r.press("cceo", "/clusters/"+empty+"/delete", "", map[string]string{"reason": "Made by mistake", "confirm": "on"}), "")

	// A school nobody holds is taken by the officer who will.
	if _, err := admin.Exec(ctx, `UPDATE school SET account_owner_id = NULL WHERE id = $1`, school); err != nil {
		t.Fatal(err)
	}
	r.refused(r.press("cceo3", at+"/take", "", nil), "already has a responsible staff member")
	if _, err := admin.Exec(ctx, `DELETE FROM staff_school_assignment WHERE school_id = $1`, school); err != nil {
		t.Fatal(err)
	}
	r.kept(r.press("cceo", at+"/take", "", nil), "")
	owner("cceo")
	r.declined(r.press("cceo3", at+"/take", "", nil))
}

// Capacity on a project: set, changed, and never by someone without the right.
func TestProjectCapacityIsSetAndChanged(t *testing.T) {
	r := asPeople(t)
	project, staff := "", ""
	for _, id := range r.texts(`SELECT id FROM project WHERE deleted_at IS NULL ORDER BY id`) {
		for _, item := range r.drawer("coordinator", "/projects/capacity/set?project_id="+id).GetItems() {
			if f := item.GetField(); f.GetName() == "staff_id" && len(f.GetOptions()) > 1 && staff == "" {
				project, staff = id, f.GetOptions()[1].GetValue()
			}
		}
	}
	if staff == "" {
		t.Fatal("no project offers the coordinator anyone to give schools to")
	}
	held := `SELECT max_schools FROM project_staff_capacity WHERE project_id = '` + project + `' AND staff_id = '` + staff + `'`
	give := map[string]string{"project_id": project, "staff_id": staff, "max_schools": "12"}
	r.declined(r.press("cceo", "/projects/capacity/set", "", give))
	r.declined(r.press("coordinator", "/projects/capacity/set", "", map[string]string{"project_id": project, "staff_id": staff, "max_schools": "-1"}))
	r.kept(r.press("coordinator", "/projects/capacity/set", "", give), "may add 12 schools")
	r.is(held, "12")
	r.refused(r.press("coordinator", "/projects/capacity/set", "", give), "Edit that allocation instead")
	change := "/projects/capacity/" + r.one(`SELECT id FROM project_staff_capacity WHERE project_id = '`+project+`' AND staff_id = '`+staff+`'`) + "/edit"
	r.declined(r.press("cceo", change, "", map[string]string{"max_schools": "3"}))
	r.kept(r.fills("coordinator", change, map[string]string{"max_schools": "20"}), "")
	r.is(held, "20")
}

// A school added by mistake is deleted by an Admin only, and never while work
// at it is under way.
func TestAnAdminDeletesASchoolAddedByMistake(t *testing.T) {
	r := asPeople(t)
	work := r.one(`SELECT a.id FROM activity a JOIN school s ON s.id = a.school_id WHERE s.deleted_at IS NULL AND a.deleted_at IS NULL ORDER BY a.id LIMIT 1`)
	busy, was := r.one(`SELECT school_id FROM activity WHERE id = '`+work+`'`), r.one(`SELECT status FROM activity WHERE id = '`+work+`'`)
	r.put(`UPDATE activity SET status = 'scheduled' WHERE id = '` + work + `'`)
	clear(t, `UPDATE activity SET status = '`+was+`' WHERE id = '`+work+`'`)
	r.refused(r.fills("admin", "/schools/"+busy+"/delete", nil), "still in flight")
	school := r.newSchool("cceo", "JRN-499", "Mistaken Primary School")
	at := "/schools/" + school + "/delete"
	for _, who := range []string{"cceo", "cd", "ia"} {
		r.refused(r.press(who, at, "", nil), "Only an Admin")
	}
	for who, offered := range map[string]bool{"admin": true, "cd": false} {
		profile, err := profileClient().GetSchoolProfile(context.Background(), authed(&screensv1.GetSchoolProfileRequest{SchoolId: school}, r.tokens[who]))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(profile.Msg.String(), "/schools/JRN-499/delete") != offered {
			t.Errorf("%s is offered the deletion: %v, want %v", who, !offered, offered)
		}
	}
	r.kept(r.fills("admin", at, nil), "deleted")
	r.logged("admin", school, "admin.school_deleted")
	r.refused(r.press("admin", at, "", nil), "School not found")
	if _, err := profileClient().GetSchoolProfile(context.Background(), authed(&screensv1.GetSchoolProfileRequest{SchoolId: school}, r.tokens["cceo"])); err == nil {
		t.Error("a deleted school still opens")
	}
}

// Choosing a district lists its sub-counties and choosing a sub-county its
// parishes, and nobody else's.
func TestAPlaceListsThePlacesInsideIt(t *testing.T) {
	r := asPeople(t)
	forms := screensv1connect.NewSchoolDrawerServiceClient(http.DefaultClient, baseURL)
	for _, level := range []struct{ source, field, inside, above string }{
		{"/schools/sub-counties", "district_id", "sub_county", "district_id"},
		{"/schools/parishes", "sub_county_id", "parish", "sub_county_id"},
	} {
		place := r.one(`SELECT ` + level.above + ` FROM ` + level.inside + ` GROUP BY 1 ORDER BY count(*) DESC, 1 LIMIT 1`)
		answer, err := forms.GetDrawerOptions(context.Background(), authed(&screensv1.GetDrawerOptionsRequest{Source: level.source, Name: level.field, Value: place}, r.tokens["cceo"]))
		if err != nil {
			t.Fatalf("%s: %v", level.source, err)
		}
		got := []string{}
		for _, o := range answer.Msg.GetOptions() {
			if o.GetValue() != "" {
				got = append(got, o.GetValue())
			}
		}
		want := r.texts(`SELECT id FROM ` + level.inside + ` WHERE ` + level.above + ` = '` + place + `' ORDER BY name`)
		slices.Sort(got)
		slices.Sort(want)
		if len(want) == 0 || !slices.Equal(got, want) {
			t.Errorf("%s offers %d places, and %d are inside", level.source, len(got), len(want))
		}
	}
}
