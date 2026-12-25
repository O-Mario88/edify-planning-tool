package actionsweep

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const (
	assessmentMissing = "core_assessment_missing"
	packageBehind     = "core_package_behind"
	// assessmentKind is the workflow kind a core assessment is scheduled as.
	assessmentKind = "core_assessment_visit"

	noCorePlan   = "This school has no core plan for the selected year."
	coreComplete = "This core package is complete, so there is nothing to send."
	coreNotAsked = "The only thing outstanding on this core package is the core assessment, and no Activity Catalogue item can schedule one — so there is nothing the recipient could do with this ask. This is a Country Director configuration gap; see Scheduling Health."
)

// CoreAsk is core_oversight_send_action's choice for one core school's year:
// the most blocking thing outstanding that its officer could act on. The
// school is by its id and by its code.
func CoreAsk(ctx context.Context, db schooldirectory.Querier, school, code, fy string, today time.Time) (Ask, error) {
	var plan string
	err := db.QueryRow(ctx, `SELECT id FROM core_plan WHERE school_id = $1 AND fy = $2 ORDER BY id LIMIT 1`, code, fy).Scan(&plan)
	if errors.Is(err, pgx.ErrNoRows) {
		return Ask{}, refuse("%s", noCorePlan)
	}
	if err != nil {
		return Ask{}, fmt.Errorf("actionsweep: the core plan: %w", err)
	}
	outstanding := false
	for _, x := range []Ask{
		{IssueType: assessmentMissing, Severity: "critical", Detail: "The core assessment for this year is not on file."},
		{IssueType: packageBehind, Severity: "warning", Detail: "The 4 visits + 4 trainings core package is not fully allocated."},
	} {
		short, err := coreStillShort(ctx, db, action{school: school, fy: fy, issue: x.IssueType})
		if err != nil {
			return Ask{}, err
		}
		if !short {
			continue
		}
		outstanding = true
		can, err := canBeDone(ctx, db, x.IssueType, today)
		if err != nil {
			return Ask{}, err
		}
		if can {
			x.ConditionKey, x.SchoolID, x.FY = "core|"+x.IssueType+"|school|"+school+"|"+fy, school, fy
			return x, nil
		}
	}
	if outstanding {
		return Ask{}, refuse("%s", coreNotAsked)
	}
	return Ask{}, refuse("%s", coreComplete)
}

// canBeDone is sendable_issue_keys for one issue: a core assessment is asked
// for only while the catalogue can schedule one.
func canBeDone(ctx context.Context, db activities.Querier, issue string, today time.Time) (bool, error) {
	if issue != assessmentMissing {
		return true, nil
	}
	return activities.Plannable(ctx, db, assessmentKind, today)
}

// SchoolOwner is ResponsibleActorService.for_school: the user who holds a
// school, within the staff given (nil for anyone); "" when nobody does.
func SchoolOwner(ctx context.Context, db schooldirectory.Querier, school string, within []string) (string, error) {
	var user string
	err := db.QueryRow(ctx, `SELECT COALESCE(sp.user_id, '') FROM staff_school_assignment a JOIN staff_profile sp ON sp.id = a.staff_id
 WHERE a.school_id = $1 AND ($2::text[] IS NULL OR a.staff_id = ANY($2)) ORDER BY a.created_at LIMIT 1`, school, within).Scan(&user)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("actionsweep: who holds the school: %w", err)
	}
	return user, nil
}

// OpenActions are the active action on each condition, by its key.
func OpenActions(ctx context.Context, db schooldirectory.Querier, keys []string) (map[string]string, error) {
	rows, err := db.Query(ctx, `SELECT condition_key, id FROM team_action WHERE condition_key = ANY($1) AND state = ANY($2) ORDER BY id DESC`,
		keys, rules.ActiveStates)
	if err != nil {
		return nil, fmt.Errorf("actionsweep: the open actions: %w", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var key, id string
		if err := rows.Scan(&key, &id); err != nil {
			return nil, err
		}
		out[key] = id
	}
	return out, rows.Err()
}
