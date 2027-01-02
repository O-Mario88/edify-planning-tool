// Package workcount is which activities a page counts as planned, done,
// approved or called off, and which are visits, trainings and meetings.
//
// The lists are the programme's own policy (apps/planning/country_oversight/
// policy.py and apps/activities/completion_columns.py), exported to rules.json
// by `manage.py export_work_count_rules`; apps/planning/
// test_work_count_rules_export.py fails when the two differ. A page that
// needs one of these counts asks here and does not keep a list of its own.
//
//   - Planned: a date, and a scheduled or later state. Work handed to a
//     partner who has not dated it is assigned, not planned; so is work that
//     waits for its owner's approval, was sent back to planning or called off.
//   - HandedIn: the officer finished it, whether or not anyone approved it.
//   - Completed: the work a page shows as completed: approved, or completed
//     before approvals were kept.
//   - Approved: verified. The only work a target may be credited with.
package workcount

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

//go:embed rules.json
var rulesJSON []byte

// Rules are the lists.
var Rules = func() (r struct {
	Approved  []string `json:"approved_statuses"`
	CalledOff []string `json:"called_off_statuses"`
	Completed []string `json:"completed_statuses"`
	HandedIn  []string `json:"handed_in_statuses"`
	Meetings  []string `json:"meeting_types"`
	Planned   []string `json:"planned_statuses"`
	Trainings []string `json:"training_types"`
	Visits    []string `json:"visit_types"`
}) {
	if err := json.Unmarshal(rulesJSON, &r); err != nil {
		panic(fmt.Sprintf("workcount: the embedded rules are unreadable: %v", err))
	}
	for _, list := range [][]string{r.Approved, r.CalledOff, r.Completed, r.HandedIn, r.Meetings, r.Planned, r.Trainings, r.Visits} {
		if len(list) == 0 {
			panic("workcount: a list of the embedded rules is empty")
		}
		for _, s := range list {
			if strings.Trim(s, "abcdefghijklmnopqrstuvwxyz_") != "" {
				panic("workcount: the embedded rules hold " + s)
			}
		}
	}
	return r
}()

// column names column of the activity called alias; "" is the bare column.
func column(alias, name string) string {
	if alias == "" {
		return name
	}
	return alias + "." + name
}

func among(alias, name string, list []string) string {
	return column(alias, name) + " IN ('" + strings.Join(list, "', '") + "')"
}

// Dated is SQL: the activity called alias carries a date.
func Dated(alias string) string {
	return "(" + column(alias, "planned_date") + " IS NOT NULL OR " + column(alias, "scheduled_date") + " IS NOT NULL)"
}

// Status is SQL: the state of the activity called alias, for a read that
// tells planned work by its state alone. Work with no date reads as not
// planned; work called off stays what it is.
func Status(alias string) string {
	return "CASE WHEN " + Dated(alias) + " OR " + among(alias, "status", Rules.CalledOff) + " THEN " + column(alias, "status") + " ELSE 'not_planned' END"
}

// PlannedStatus is SQL: a scheduled or later state, for a statement that
// checks the date itself.
func PlannedStatus(alias string) string { return among(alias, "status", Rules.Planned) }

// Planned is SQL: the activity called alias is planned.
func Planned(alias string) string {
	return "(" + PlannedStatus(alias) + " AND " + Dated(alias) + ")"
}

// Completed, HandedIn and Approved are SQL on the state of the activity
// called alias.
func Completed(alias string) string { return among(alias, "status", Rules.Completed) }
func HandedIn(alias string) string  { return among(alias, "status", Rules.HandedIn) }
func Approved(alias string) string  { return among(alias, "status", Rules.Approved) }

// Asked is SQL: the advance called alias is money somebody asks for. One that
// was called off, or whose activity asks for no money, is not.
func Asked(alias string) string {
	return column(alias, "status") + " NOT IN ('cancelled', 'not_requested')"
}

// Unfinished is SQL: work somebody still has to do, neither called off nor
// handed in.
func Unfinished(alias string) string {
	return "NOT (" + among(alias, "status", slices.Concat(Rules.HandedIn, Rules.CalledOff)) + ")"
}

// Standing is SQL: work not called off, whose planned cost still counts.
func Standing(alias string) string {
	return "NOT (" + among(alias, "status", Rules.CalledOff) + ")"
}

// IsCalledOff is the opposite of Standing for a row already read.
func IsCalledOff(status string) bool { return slices.Contains(Rules.CalledOff, status) }

// Visit, Training and Meeting are SQL on the kind of the activity called
// alias. A meeting is never a training.
func Visit(alias string) string    { return among(alias, "activity_type", Rules.Visits) }
func Training(alias string) string { return among(alias, "activity_type", Rules.Trainings) }
func Meeting(alias string) string  { return among(alias, "activity_type", Rules.Meetings) }

// IsPlanned is Planned for a row already read.
func IsPlanned(status string, dated bool) bool {
	return dated && slices.Contains(Rules.Planned, status)
}

// Trained is SQL: the ids of the schools a training in one of the states of
// done reached. A training at the school reached it; one held for a cluster
// reached the schools its register marks as present, however many trainings
// each attended. from is a FROM list naming the activities a, with its WHERE.
func Trained(from string, done string) string {
	return `SELECT a.school_id FROM ` + from + ` AND a.school_id IS NOT NULL AND ` + Training("a") + ` AND ` + done + `
 UNION SELECT t.school_id FROM cluster_activity_attendance t WHERE t.attended AND t.activity_id IN (SELECT a.id FROM ` + from + ` AND ` + Training("a") + ` AND ` + done + `)`
}
