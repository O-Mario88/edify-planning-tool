package meetings

import (
	"slices"
	"strings"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

// The regional roles that plan share these pages and keep their own work
// apart: each plans its own activities and sees its own meetings, and only
// teacher online learning's people reach the teachers' directory from here.

// learns is whether teachers, courses and cohorts are offered to somebody:
// those with teacher online learning, and the country staff who look after a
// meeting among their own people.
func learns(a *orgstructure.Access) bool {
	return len(a.Held) == 0 || len(a.Regions(orgstructure.OnlineTraining)) > 0
}

func trainings(a *orgstructure.Access) string {
	if learns(a) {
		return "online training"
	}
	return "training"
}

// groupsFor are the groups somebody may invite.
func groupsFor(a *orgstructure.Access) desk.Choices {
	if learns(a) {
		return Groups()
	}
	return slices.DeleteFunc(Groups(), func(g [2]string) bool {
		return g[0] == groupTeachers || g[0] == groupMentors || strings.HasPrefix(g[0], "is_")
	})
}

// staffOnly refuses teachers and their courses to somebody they are not
// offered to.
func staffOnly(a *orgstructure.Access, v desk.Values) error {
	if learns(a) {
		return nil
	}
	for _, name := range []string{"course", "cohort", "teachers", "find", "subject", "grade", "ready"} {
		if v.Text(name) != "" {
			return desk.Refuse("Teachers and their courses are the Teacher Online Learning Manager's to invite.")
		}
	}
	return nil
}

// mineOf is the SQL of the meetings s of the regions that somebody may see:
// all of them for the Regional Vice President, and for everybody else those
// of their own position and those they are invited to or owe something from.
func mineOf(a *orgstructure.Access, regions []orgstructure.Region) string {
	posts := []string{}
	for _, r := range regions {
		posts = append(posts, a.Posts(r.ID, orgstructure.Meetings)...)
		posts = append(posts, a.Posts(r.ID, orgstructure.OnlineTraining)...)
	}
	if slices.Contains(posts, orgstructure.RVP) {
		return "true"
	}
	if slices.Contains(posts, orgstructure.OTC) {
		posts = append(posts, "") // kept before a meeting named its organizer's position
	}
	who := literal(a.Person.UserID)
	for i, p := range posts {
		posts[i] = literal(p)
	}
	return `(s.owner_position IN (` + strings.Join(append(posts, `'-'`), ", ") + `) OR s.owner_user_id = ` + who + ` OR EXISTS (SELECT 1 FROM org_structure.meeting_person mp WHERE mp.session_id = s.id AND mp.removed_at IS NULL AND mp.user_id = ` + who + `)
 OR EXISTS (SELECT 1 FROM org_structure.meeting_action ma WHERE ma.session_id = s.id AND ma.assigned_to = ` + who + `))`
}

func literal(text string) string { return "'" + strings.ReplaceAll(text, "'", "''") + "'" }
