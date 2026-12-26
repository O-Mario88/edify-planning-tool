package partneroversight

import (
	"context"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// What a Partner's own profile (internal/partnerprofile) shares with the
// oversight page: who reads which engagements, a follow-up's words, and the
// Regional Lead observations waiting on the Partner.

// EngagementsVisible is engagements_visible_to as a condition on engagement
// e, its argument (if it has one) numbered placeholder ("$3").
func EngagementsVisible(ctx context.Context, db schooldirectory.Querier, p auth.Principal, placeholder string) (string, []any, error) {
	where, args, err := engagementsVisible(ctx, db, p)
	return strings.ReplaceAll(where, "{arg}", placeholder), args, err
}

// FollowUpState is follow_up_state's words and tone.
func FollowUpState(due *time.Time, done bool, today time.Time) (words, tone string) {
	words = engagement{due: due, done: done}.followUpState(today)
	switch {
	case due == nil:
		return words, "neutral"
	case done:
		return words, "success"
	case due.Before(today):
		return words, "danger"
	case due.Equal(today):
		return words, "warning"
	}
	return words, "info"
}

// OpenObservation is a Regional Lead observation waiting on the Partner.
type OpenObservation struct {
	ID, Partner, PartnerName, Label string
	// Recommendation is what it asks, in words; Said the feedback given, or
	// else what the observation was about.
	Recommendation, Said string
	Held                 time.Time
}

// OpenObservations is open_observation_follow_ups for one Partner ("" for
// every Partner): a Programme Lead's, and nobody else's.
func OpenObservations(ctx context.Context, db schooldirectory.Querier, p auth.Principal, partner string) ([]OpenObservation, error) {
	if p.ActiveRole != rules.PlanningLeadRole {
		return nil, nil
	}
	list, err := readObservations(ctx, db, p, partner)
	out := make([]OpenObservation, len(list))
	for i, o := range list {
		out[i] = OpenObservation{o.id, o.partner, o.partnerName, o.label, o.recommendation, o.said, o.held}
	}
	return out, err
}
