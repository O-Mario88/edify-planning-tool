package schoolprofile

import (
	"slices"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// MayWriteSchool is may_write_school: a country write role, or the school in
// the reader's own portfolio.
func MayWriteSchool(scope schooldirectory.Scope, schoolID string) bool {
	return slices.Contains(rules.CoreTab.CountryWriteRoles, scope.Role) || slices.Contains(scope.OwnSchoolIDs, schoolID)
}

// InterventionName is an SSA intervention's name.
func InterventionName(key string) string { return label(rules.SSAInterventions, key) }

// RecommendationState is a recommendation's state in words.
func RecommendationState(key string) string { return label(rules.CoreTab.RecommendationStates, key) }

// RecommendationLive is whether a recommendation still waits on a decision
// or on the work.
func RecommendationLive(state string) bool {
	return slices.Contains(rules.CoreTab.RecommendationLiveStates, state)
}
