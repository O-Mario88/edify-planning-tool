package projectplanning

import (
	"context"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Project is one project in a reader's scope, for the pages that share
// _scoped_projects.
type Project struct{ ID, Name string }

// ScopedProjects is apps.projects.planning_service._scoped_projects: the one
// project scope rule, by name.
func ScopedProjects(ctx context.Context, db schooldirectory.Querier, p auth.Principal, sc schooldirectory.Scope) ([]Project, error) {
	list, err := projects(ctx, db, p, sc)
	if err != nil {
		return nil, err
	}
	out := make([]Project, len(list))
	for i, pr := range list {
		out[i] = Project{ID: pr.id, Name: pr.name}
	}
	return out, nil
}
