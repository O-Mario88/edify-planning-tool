package schooldirectory

import (
	"context"
	"fmt"
	"slices"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

// EdTechProgram is the SQL that a project (aliased pr) is one of the EdTech
// programs, which schools join by their own form (internal/edtech).
const EdTechProgram = `EXISTS (SELECT 1 FROM edtech.program ep WHERE ep.project_id = pr.id AND ep.ended_at IS NULL)`

// ProgramFormPath is the form that adds schools to the EdTech programs.
const ProgramFormPath = "/edtech/programs/add"

// ProgramRoles are the roles that add schools to them.
var ProgramRoles = []string{roleCCEO, roleProgramLead, roleCoordinator}

// ProgramForm is ProgramFormPath for a person who may add schools to a
// program of their country, and empty for everybody else.
func ProgramForm(ctx context.Context, q Querier, p auth.Principal) (string, error) {
	if p.InActingAppointment || !slices.Contains(ProgramRoles, p.ActiveRole) {
		return "", nil
	}
	var open bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM edtech.program g JOIN country_registry.country_alias al ON al.country_id = g.country_id
 JOIN staff_profile sp ON sp.country = al.alias AND sp.deleted_at IS NULL WHERE sp.user_id = $1 AND g.ended_at IS NULL)`, p.UserID).Scan(&open); err != nil {
		return "", fmt.Errorf("schooldirectory: reading the EdTech programs: %w", err)
	}
	if !open {
		return "", nil
	}
	return ProgramFormPath, nil
}
