// Package projectanalytics builds the Special Project Analytics page
// (/projects/analytics) and its two files: each project's delivery, the
// annual SSA movement on the interventions it supports, its verdict and
// recommendation; the same for each partner on each project; and the
// school-by-school adoption, cost and data-quality figures beside them
// (apps.frontend.views.extended_views.special_projects_analytics_view,
// apps.projects.impact_service.get_analytics and
// partials/projects/analytics_workspace.html).
//
// A reader sees the projects apps.projects.planning_service._scoped_projects
// gives them, as on Project Planning. It reads; it never writes. The doors,
// words and thresholds are exported to rules.json by
// `manage.py export_project_analytics_rules`;
// apps/projects/test_project_analytics_rules_export.py fails when the two
// differ.
package projectanalytics

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

//go:embed rules.json
var rulesJSON []byte

type tab struct {
	Label  string `json:"label"`
	Href   string `json:"href"`
	Active bool   `json:"active"`
}

type strip struct {
	Label   string `json:"label"`
	Scrolls bool   `json:"scrolls"`
	Tabs    []tab  `json:"tabs"`
}

var rules = func() (r struct {
	Roles map[string]struct {
		Page      bool   `json:"page"`
		CanExport bool   `json:"can_export"`
		Strip     *strip `json:"strip"`
	} `json:"roles"`
	MetricLabels           []string            `json:"metric_labels"`
	Interventions          [][3]string         `json:"interventions"`
	DeliveredStatuses      []string            `json:"delivered_statuses"`
	MinMeasurableSchools   int                 `json:"min_measurable_schools"`
	MinPartnerActivities   int                 `json:"min_partner_activities"`
	GreatImpactDelta       float64             `json:"great_impact_delta"`
	ClassTones             map[string]string   `json:"class_tones"`
	Recommendations        map[string]string   `json:"recommendations"`
	StatusFilters          map[string][]string `json:"status_filters"`
	PublishedMappingStatus string              `json:"published_mapping_status"`
	FallbackLabel          string              `json:"fallback_label"`
	RuleSentence           string              `json:"rule_sentence"`
}) {
	if err := json.Unmarshal(rulesJSON, &r); err != nil {
		panic(fmt.Sprintf("projectanalytics: reading rules.json: %v", err))
	}
	if len(r.MetricLabels) != 10 || len(r.Roles) == 0 || len(r.Interventions) == 0 || len(r.DeliveredStatuses) == 0 {
		panic("projectanalytics: rules.json lacks the figures' labels, the doors, the interventions or the statuses")
	}
	return r
}()

func interventionLabel(code string) string {
	for _, i := range rules.Interventions {
		if i[0] == code {
			return i[1]
		}
	}
	return code
}

func interventionAbbr(code string) string {
	for _, i := range rules.Interventions {
		if i[0] == code {
			return i[2]
		}
	}
	return code
}

// The six verdicts, in the order the classification lists them.
const (
	greatImpact    = "Great Impact"
	positiveImpact = "Positive Impact"
	noImpact       = "No Measurable Impact"
	negativeImpact = "Negative Impact"
	notMeasurable  = "Not Measurable Yet"
	insufficient   = "Insufficient Data"
)

var classLabels = []string{greatImpact, positiveImpact, noImpact, negativeImpact, notMeasurable, insufficient}

// partnerVerdicts are _classify_partner's, in the order the page lists them.
var partnerVerdicts = []string{"Scale Up", "Keep Active", "Under Review", "Drop / Do Not Renew", insufficient}

// statusOptions is the impact status filter's choices.
var statusOptions = [][2]string{
	{"great", greatImpact}, {"positive", positiveImpact}, {"no_impact", noImpact},
	{"negative", negativeImpact}, {"not_measurable", notMeasurable},
}
