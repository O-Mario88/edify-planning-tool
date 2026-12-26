package planningmonitor

import (
	"context"
	"math"
	"slices"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// What the Programme Lead and the Country Director answer a follow-up with
// (country_oversight.followups' acknowledge to cancel) reads here; the saves
// are internal/leaddesk's.

// FollowUpContext is the record type a follow-up's notices and audit rows name.
const FollowUpContext = cexFollowUpContext

// FollowUpAsked is the notice a Lead gets when a follow-up is sent, reminded
// or escalated.
const FollowUpAsked = cexFollowUpEvent

// teamActions are the school actions a Lead sends an officer for one of the
// gap's schools (ISSUES[…].team_action). The other gaps have none.
var teamActions = map[string]string{
	"staff_visit_gap":        "planning_visit_gap",
	"partner_assignment_gap": "planning_partner_gap",
	"training_gap":           "planning_training_gap",
	"unclustered_schools":    "planning_cluster_gap",
	"meeting_gap":            "planning_meeting_gap",
	"school_gap":             "planning_school_gap",
}

// FollowUpIssue is issue_of: the gap's words, and the school action that
// settles it, "" for none.
func FollowUpIssue(key string) (label, action string) {
	if i, ok := cpoIssueOf(key); ok {
		return i.Label, teamActions[key]
	}
	if i, ok := cexIssueOf(key); ok {
		return i.Label, ""
	}
	return "", ""
}

// FollowUpOpen is whether a follow-up in this state is still open.
func FollowUpOpen(status string) bool {
	return slices.Contains(rules.CountryExecution.FollowUps.OpenStates, status)
}

// FollowUpGap is the scope one planning follow-up is about.
type FollowUpGap struct {
	Issue, FY, Period, Country string
	Start                      time.Time
	Lead, Officer, School      string
}

// Schools are the schools still in the gap, worst first; only the school a
// follow-up names, when it names one.
func (g FollowUpGap) Schools(ctx context.Context, db schooldirectory.Querier, now time.Time, limit int) ([]string, error) {
	issue, ok := cpoIssueOf(g.Issue)
	if !ok {
		return nil, nil
	}
	sys, err := sweepScope(ctx, db, g.Country)
	if err != nil {
		return nil, err
	}
	roster, err := cexRosterOf(ctx, db, sys)
	if err != nil {
		return nil, err
	}
	local := now.In(cpoLocation)
	period := sweptFollowUp{fy: g.FY, period: g.Period, start: g.Start}.periodFilters()
	figures, err := cpoEvaluate(ctx, db, sys, cpoFollowScope{filters: period, lead: g.Lead, cceo: g.Officer, school: g.School}, roster,
		date(local.Year(), local.Month(), local.Day()))
	if err != nil {
		return nil, err
	}
	if g.School != "" {
		// A follow-up about one school asks about that school alone.
		schools, _ := figures.affected(issue, math.MaxInt)
		if slices.Contains(schools, g.School) {
			return []string{g.School}, nil
		}
		return nil, nil
	}
	schools, _ := figures.affected(issue, limit)
	return schools, nil
}

// LeadLink is team_oversight_link: where the Lead acts on a follow-up.
func (g FollowUpGap) LeadLink(id string) string {
	ask := fuAsk{fy: g.FY, cceo: g.Officer, w: cpoWindow{period: firstOf(g.Period, "fy"), start: g.Start}}
	return ask.teamOversightLink(id)
}

// FollowUpOpenStates are the states a follow-up is open in.
func FollowUpOpenStates() []string { return rules.CountryExecution.FollowUps.OpenStates }

// FollowUpState is a follow-up's state in words.
func FollowUpState(status string) string {
	return firstOf(rules.CountryOversight.Page.FollowUpStatusLabels[status], status)
}
