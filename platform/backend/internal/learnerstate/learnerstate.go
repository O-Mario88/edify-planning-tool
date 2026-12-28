// Package learnerstate says once what each word about a teacher's online
// learning means, so that a list, a count and a meeting's invitations always
// agree (docs/migration/210-teacher-online-learning-manager.md).
package learnerstate

import "strings"

// Fresh is how many days a progress report speaks for the present: after
// that a teacher's activity is not known, which is not the same as inactive.
// Idle is how many days without any learning, before the report's own day,
// make a teacher inactive.
const Fresh, Idle = "30", "30"

// State is one of them: SQL is its condition on teacher_learning.application
// aliased a.
type State struct{ Key, Label, SQL string }

const (
	onboarded = `a.onboarding IN ('enrolled', 'invited', 'activated')`
	waiting   = `a.status = 'approved' AND a.onboarding IN ('awaiting', 'exported', 'created', 'existing', 'correction')`
	live      = `a.last_active_on IS NOT NULL AND a.last_active_on >= a.progress_as_of - ` + Idle
	reported  = `a.progress_as_of >= current_date - ` + Fresh
)

// States are in the order a teacher passes through them.
var States = []State{
	{"registered", "Registered", `a.status NOT IN ('declined', 'withdrawn')`},
	{"approved", "Approved", `a.status = 'approved'`},
	{"waiting", "Awaiting TalentLMS onboarding", waiting},
	{"onboarded", "Onboarded", onboarded},
	{"activation", "Awaiting activation", `a.onboarding IN ('enrolled', 'invited')`},
	{"started", "Started", `a.started_on IS NOT NULL OR a.percent > 0 OR a.completed_on IS NOT NULL`},
	{"active", "Active", onboarded + ` AND a.completed_on IS NULL AND ` + reported + ` AND ` + live},
	{"inactive", "Inactive, confirmed by a current report", onboarded + ` AND a.completed_on IS NULL AND ` + reported + ` AND NOT COALESCE(` + live + `, false)`},
	{"unknown", "No recent learning data", onboarded + ` AND a.completed_on IS NULL AND NOT COALESCE(` + reported + `, false)`},
	{"completed", "Completed the course", `a.completed_on IS NOT NULL`},
	{"certified", "Certified", `a.certified_on IS NOT NULL`},
	{"support", "Needs support", `a.onboarding IN ('correction', 'failed') OR EXISTS (SELECT 1 FROM teacher_learning.observation ls_o WHERE ls_o.application_id = a.id AND ls_o.state = 'done' AND ls_o.rating <= 2)
  OR EXISTS (SELECT 1 FROM org_structure.meeting_person ls_m WHERE ls_m.teacher_id = a.teacher_id AND ls_m.needs_support AND ls_m.removed_at IS NULL)`},
}

// Of is a state's condition in brackets, or false for a word that is none.
func Of(key string) string {
	for _, s := range States {
		if s.Key == key {
			return "(" + s.SQL + ")"
		}
	}
	return "false"
}

// Any is whether any of the states holds; every application, for none.
func Any(keys []string) string {
	if len(keys) == 0 {
		return "true"
	}
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = Of(k)
	}
	return "(" + strings.Join(out, " OR ") + ")"
}

// Label is a state's words.
func Label(key string) string {
	for _, s := range States {
		if s.Key == key {
			return s.Label
		}
	}
	return key
}

// Choices are the states as a form's options.
func Choices() [][2]string {
	out := make([][2]string, len(States))
	for i, s := range States {
		out[i] = [2]string{s.Key, s.Label}
	}
	return out
}

// Ready is how a teacher can learn online: their own words of what they have.
var Ready = [][2]string{{"computer", "Has a computer"}, {"smartphone", "Has a smartphone"}, {"offline", "No device or no internet"}}

// ReadySQL is one of Ready as a condition on teacher_learning.teacher
// aliased t.
func ReadySQL(key string) string {
	switch key {
	case "computer":
		return "t.computer"
	case "smartphone":
		return "t.smartphone"
	case "offline":
		return "(NOT t.computer AND NOT t.smartphone OR t.internet = 'none')"
	}
	return "true"
}
