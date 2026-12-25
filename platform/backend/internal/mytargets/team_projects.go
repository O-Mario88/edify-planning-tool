package mytargets

import (
	"context"
	"strings"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// TeamProject is a Project assigned to a team member as a priority, as the
// Team Targets table writes it (team_project_priorities).
type TeamProject struct {
	ID, Name, Role, Interventions, Breakdown, Status, PlanningURL string
	Schools, Activities, Completed                                int
}

// ProjectsOf are one person's assigned Projects of the year.
func ProjectsOf(ctx context.Context, db schooldirectory.Querier, userID, staffID, fy string) ([]TeamProject, error) {
	rows, err := assignedProjects(ctx, db, &page{p: auth.Principal{Account: auth.Account{UserID: userID, StaffProfileID: staffID}}, fy: fy})
	if err != nil {
		return nil, err
	}
	out := make([]TeamProject, 0, len(rows))
	for _, r := range rows {
		out = append(out, TeamProject{ID: r.id, Name: r.name, Role: r.role(), Interventions: strings.Join(r.interventions, " · "),
			Breakdown: r.breakdown(), Status: r.status(), PlanningURL: r.planningURL,
			Schools: r.schools, Activities: r.activities, Completed: r.completed})
	}
	return out, nil
}
