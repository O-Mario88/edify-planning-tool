package trainingsummary

import (
	"context"
	"fmt"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Reserve is training_ceilings.reserve for a new plan: why these schools
// cannot join the training under the officer's ceiling for it, or nothing.
// A school the officer already committed to the training takes no new place.
func Reserve(ctx context.Context, q schooldirectory.Querier, staffID, courseID, fy string, schools []string, now time.Time) (string, error) {
	if staffID == "" || courseID == "" || len(schools) == 0 {
		return "", nil
	}
	officer, err := ownProfile(ctx, q, staffID)
	if err != nil || officer == nil {
		return "", err
	}
	limits, err := staffCeilings(ctx, q, []string{officer.id}, fy)
	if err != nil {
		return "", err
	}
	limit, set := limits[[2]string{officer.id, courseID}]
	if !set {
		return "", nil
	}
	projects, err := projectTrainingIDs(ctx, q)
	if err != nil || in(projects, courseID) {
		return "", err
	}
	found, err := commitments(ctx, q, []string{officer.id, officer.userID}, fy, now, func(_, course string) (string, bool) { return course, course == courseID })
	if err != nil {
		return "", err
	}
	held := found[courseID]
	if held == nil {
		held = newRoutes()
	}
	before := held.covered()
	for _, id := range schools {
		held.group[id] = true
	}
	after := held.covered()
	if after <= before || after <= limit.value {
		return "", nil
	}
	courses, err := catalogueItems(ctx, q, []string{courseID})
	if err != nil {
		return "", err
	}
	name := ""
	if len(courses) > 0 {
		name = courses[0].name
	}
	return ceilingRefusal(name, officer.name, limit.value, before, after-before, fy), nil
}

func ceilingRefusal(training, staff string, ceiling, scheduled, requested int, fy string) string {
	word := func(n int, one, many string) string {
		if n == 1 {
			return one
		}
		return many
	}
	if staff == "" {
		staff = "This staff member"
	}
	left := max(ceiling-scheduled, 0)
	head := fmt.Sprintf("Training ceiling reached. %s may schedule %d %s for %s in FY %s, and %d %s already covered "+
		"(planned by staff, assigned to a partner or on a group training)", staff, ceiling, word(ceiling, "school", "schools"), training, fy,
		scheduled, word(scheduled, "is", "are"))
	if left == 0 {
		return head + ", so no more schools can be added."
	}
	return fmt.Sprintf("%s, so only %d more %s can be added and %d %s selected. Untick %d and save again.", head, left, word(left, "school", "schools"),
		requested, word(requested, "was", "were"), requested-left)
}

// Held is the schools committed to one training, by route: Covered counts
// each school once.
type Held struct{ Group, InSchool, Partner, PartnerScheduled, Covered int }

// Awaiting is the schools with a partner that has not dated them.
func (h Held) Awaiting() int { return max(h.Partner-h.PartnerScheduled, 0) }

func heldBy(ctx context.Context, q schooldirectory.Querier, owners []string, training, fy string, now time.Time) (Held, error) {
	found, err := commitments(ctx, q, owners, fy, now, func(_, course string) (string, bool) { return "", course == training })
	r := found[""]
	if err != nil || r == nil {
		return Held{}, err
	}
	return Held{Group: counted(r.group), InSchool: counted(r.inSchool), Partner: counted(r.partner),
		PartnerScheduled: counted(r.partnerScheduled), Covered: r.covered()}, nil
}

// HeldByStaff is training_ceilings.capacity's figures for one person.
func HeldByStaff(ctx context.Context, q schooldirectory.Querier, staffID, userID, training, fy string, now time.Time) (Held, error) {
	owners := []string{staffID}
	if userID != "" && userID != staffID {
		owners = append(owners, userID)
	}
	return heldBy(ctx, q, owners, training, fy, now)
}

// HeldInCountry is training_ceilings.country_capacity's figures.
func HeldInCountry(ctx context.Context, q schooldirectory.Querier, country, training, fy string, now time.Time) (Held, error) {
	owners, err := countryIdentities(ctx, q, place{name: country})
	if err != nil {
		return Held{}, err
	}
	return heldBy(ctx, q, owners, training, fy, now)
}

// CountryOf is training_ceilings.country_of: the reader's profile's country,
// else the platform's.
func CountryOf(ctx context.Context, q schooldirectory.Querier, userID string) (string, error) {
	return readerCountry(ctx, q, userID)
}

// ProjectOf is training_ceilings.project_of_training: the live project that
// delivers a training, "" for none.
func ProjectOf(ctx context.Context, q schooldirectory.Querier, training string) (string, error) {
	maps, err := projectMappings(ctx, q)
	if err != nil {
		return "", err
	}
	for _, m := range maps {
		if m.training.id == training {
			return m.projectName, nil
		}
	}
	return "", nil
}

// ProjectTrainings are the trainings live projects deliver.
func ProjectTrainings(ctx context.Context, q schooldirectory.Querier) ([]string, error) {
	return projectTrainingIDs(ctx, q)
}
