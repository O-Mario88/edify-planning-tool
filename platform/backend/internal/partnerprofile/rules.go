// Package partnerprofile is a partner organisation's profile
// (/partners/<id>), its drawers and their saves, and the partner engagement
// log's drawers (/partner-engagements/…): who the organisation is, what it
// has done and has been given to do, the schools it supports, its
// engagements with Edify, its staff and volunteers, and the shared profile
// sections over its schools
// (apps.frontend.views.partner_views.partner_detail_view,
// pages/partners/detail.html, partner_engagement_views,
// apps.partners.profile_lists and engagement_services).
//
// Every role with the page reads any organisation; a Partner's own login
// reads its own, and a team member's none. The names and statuses are
// exported to rules.json by `manage.py export_partner_profile_rules`;
// apps/partners/test_partner_profile_rules_export.py fails when the two
// differ.
package partnerprofile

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
	PageRoles               []string             `json:"page_roles"`
	PartnerRoles            choices              `json:"partner_roles"`
	SetupStatuses           choices              `json:"setup_statuses"`
	MemberRoles             choices              `json:"member_roles"`
	Interventions           choices              `json:"interventions"`
	CapabilityGroups        choices              `json:"capability_groups"`
	SSAStatuses             choices              `json:"ssa_statuses"`
	Purposes                choices              `json:"purposes"`
	ActivityTypes           choices              `json:"activity_types"`
	VisitTypes              []string             `json:"visit_types"`
	TrainingTypes           []string             `json:"training_types"`
	MeetingTypes            []string             `json:"meeting_types"`
	SSATypes                []string             `json:"ssa_types"`
	Completed               []string             `json:"completed_statuses"`
	Incomplete              []string             `json:"incomplete_statuses"`
	NotInPlan               []string             `json:"not_in_plan_statuses"`
	Released                []string             `json:"released_statuses"`
	Operating               []string             `json:"operating_statuses"`
	Stages                  map[string][2]string `json:"stages"`
	StageWaiting            [2]string            `json:"stage_waiting"`
	StageScheduled          [2]string            `json:"stage_scheduled"`
	EngagementKinds         choices              `json:"engagement_kinds"`
	EngagementRecorders     []string             `json:"engagement_recorders"`
	ObservationOptionsLimit int                  `json:"observation_options_limit"`
	EngagementSharedEvent   string               `json:"engagement_shared_event"`
}) {
	if err := json.Unmarshal(rulesJSON, &r); err != nil {
		panic(fmt.Sprintf("partnerprofile: reading rules.json: %v", err))
	}
	if len(r.PageRoles) == 0 || len(r.PartnerRoles) == 0 || len(r.Stages) == 0 || len(r.EngagementKinds) == 0 || r.EngagementSharedEvent == "" {
		panic("partnerprofile: rules.json lacks the doors, the names or the stages")
	}
	return r
}()

func (c choices) has(value string) bool {
	return slices.ContainsFunc(c, func(x [2]string) bool { return x[0] == value })
}

// label is a value's name, or fallback when it has none.
func (c choices) label(value, fallback string) string {
	for _, x := range c {
		if x[0] == value {
			return x[1]
		}
	}
	return fallback
}

// words is a code read as words: Python's
// code.replace("_", " ").title() for the plain words these codes hold.
func words(code string) string { return title(strings.ReplaceAll(code, "_", " ")) }

func title(s string) string {
	list := strings.Split(strings.ToLower(s), " ")
	for i, w := range list {
		if w != "" {
			list[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return strings.Join(list, " ")
}

func capabilityLabel(key string) string {
	return rules.Interventions.label(key, rules.CapabilityGroups.label(key, words(key)))
}
