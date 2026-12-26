package iapages

import (
	"context"
	"fmt"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// What the decisions on the lending evidence read of the page's rules.
const (
	ConclusionToPrepare = stateToPrepare
	ConclusionAwaiting  = stateAwaiting
	ConclusionReturned  = stateReturned
	ConclusionVerified  = stateVerified
)

// ImpactLoans is the loans a reader's impact work reaches, as a subquery, its
// arguments appended to args.
func ImpactLoans(ctx context.Context, db schooldirectory.Querier, p auth.Principal, now time.Time, args *[]any) (string, error) {
	scope, err := loanReach(ctx, db, p, now, args)
	return fmt.Sprintf(inScope, scope), err
}

// ConclusionState is conclusion_state: where a loan impact conclusion stands.
func ConclusionState(status string, prepared bool, by string) string {
	switch {
	case status == rules.Lending.IAVerified:
		return stateVerified
	case status == rules.Lending.IAReturned:
		return stateReturned
	case !prepared || by == "" || by == rules.Lending.LegacyPreparer:
		return stateToPrepare
	}
	return stateAwaiting
}

// ConclusionStateLabel, ImpactLabel and SnapshotKind are the page's words.
func ConclusionStateLabel(state string) string { return rules.Lending.StateLabels[state] }

func ImpactLabel(classification string) string {
	return rules.Lending.ClassificationLabels[classification]
}

func SnapshotKind(kind string) string {
	if label := rules.Lending.SnapshotKinds[kind]; label != "" {
		return label
	}
	return kind
}
