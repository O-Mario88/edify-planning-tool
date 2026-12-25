// Package projectprofile is a Special Project's own page (/projects/<id>),
// its drawers and their saves: its delivery, budget and latest leadership
// decision, the schools in it with where each one's planning has reached,
// its work, its staff priorities, and the shared profile sections over its
// schools (apps.frontend.views.extended_views.project_detail_view and
// pages/projects/detail.html).
//
// A reader opens the projects apps.projects.scoping.scoped_projects gives
// them. The doors and names are exported to rules.json by
// `manage.py export_project_profile_rules`;
// apps/projects/test_project_profile_rules_export.py fails when the two
// differ.
package projectprofile

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

//go:embed rules.json
var rulesJSON []byte

type choices [][2]string

var rules = func() (r struct {
	Roles map[string]struct {
		Page      bool `json:"page"`
		CanExport bool `json:"can_export"`
	} `json:"roles"`
	Statuses         choices  `json:"statuses"`
	Categories       choices  `json:"categories"`
	SchoolFocuses    choices  `json:"school_focuses"`
	SSAInterventions choices  `json:"ssa_interventions"`
	Interventions    choices  `json:"interventions"`
	Responsibilities choices  `json:"responsibilities"`
	MetricLabels     []string `json:"metric_labels"`
}) {
	if err := json.Unmarshal(rulesJSON, &r); err != nil {
		panic(fmt.Sprintf("projectprofile: reading rules.json: %v", err))
	}
	if len(r.Roles) == 0 || len(r.Statuses) == 0 || len(r.Interventions) == 0 || len(r.MetricLabels) != 2 {
		panic("projectprofile: rules.json lacks the doors, the names or the figures' labels")
	}
	return r
}()

func (c choices) has(value string) bool {
	return slices.ContainsFunc(c, func(x [2]string) bool { return x[0] == value })
}

// label is a value's name, or the value itself when it has none.
func (c choices) label(value string) string {
	for _, x := range c {
		if x[0] == value {
			return x[1]
		}
	}
	return value
}

// interventionLabel is a target's name, or its code read as words.
func interventionLabel(code string) string {
	if rules.Interventions.has(code) {
		return rules.Interventions.label(code)
	}
	return title(strings.ReplaceAll(code, "_", " "))
}

// title is Python's str.title() for the plain words these codes hold.
func title(s string) string {
	words := strings.Split(strings.ToLower(s), " ")
	for i, w := range words {
		if w != "" {
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return strings.Join(words, " ")
}

// Vocabulary is what a project's form offers: its categories, school
// focuses and target interventions.
func Vocabulary() (categories, focuses, interventions [][2]string) {
	return rules.Categories, rules.SchoolFocuses, rules.Interventions
}
