package allocations

import (
	"context"
	"fmt"
	"math/big"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pydecimal"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// MasterPlanProgress is milestone_plan_progress(milestones, fy=fy) over
// every live activity: each milestone with an active rule, its planned,
// completed and verified figures against its own target (targets, by
// milestone id; nil when it has none).
func MasterPlanProgress(ctx context.Context, db schooldirectory.Querier, milestones []string, fy string,
	targets map[string]*big.Rat, today time.Time) (map[string]*Progress, error) {
	rulesOf, err := readRules(ctx, db, milestones)
	if err != nil {
		return nil, err
	}
	return planProgress(ctx, db, milestones, nil, rulesOf, fy, "a.deleted_at IS NULL", nil, targets, today)
}

// HolderActual is range_actual for one allocation over [start, end]: the
// verified figure its holder's work (a Programme Lead's team when team is
// set, else the person's own) earned towards the milestone's active rules.
func HolderActual(ctx context.Context, db schooldirectory.Querier, milestone, holderStaffID string, team bool,
	start, end time.Time) (pydecimal.Decimal, error) {
	owners, err := ownerIDs(ctx, db, holderStaffID, team)
	if err != nil {
		return pydecimal.Zero(), err
	}
	bases, err := basesOf(ctx, db, milestone)
	if err != nil {
		return pydecimal.Zero(), err
	}
	return rangeActual(ctx, db, milestone, bases, owners, []periodRow{{start: start, end: end}})
}

// PlannedOutput is planned_output for one person's allocation: what their
// scheduled work of the year promises towards the milestone's active rules,
// in the unit the rules count. It rises when work is scheduled and falls
// back when it is cancelled.
func PlannedOutput(ctx context.Context, db schooldirectory.Querier, milestone, staffID, fy string) (int64, error) {
	rulesOf, err := readRules(ctx, db, []string{milestone})
	if err != nil {
		return 0, err
	}
	rs := rulesOf[milestone]
	if len(rs) == 0 || staffID == "" {
		return 0, nil
	}
	owners, err := ownerIDs(ctx, db, staffID, false)
	if err != nil {
		return 0, err
	}
	args := []any{owners, rules.PlannedStatuses}
	match := matchOf(rs, fy, &args)
	bases := map[string]bool{}
	for _, r := range rs {
		bases[r.basis] = true
	}
	count := "COUNT(*)"
	switch {
	case anyIn(bases, rules.SchoolBases):
		count = "COUNT(DISTINCT a.school_id)"
	case anyIn(bases, rules.TeacherBases) || anyIn(bases, rules.LeaderBases):
		count = "COALESCE(SUM(a.expected_participants), 0)"
	}
	var planned int64
	if err := db.QueryRow(ctx, `SELECT `+count+` FROM activity a WHERE a.deleted_at IS NULL AND a.status = ANY($2) AND (`+match+`)
 AND ((a.responsible_staff_id = ANY($1) AND a.delivery_type IS DISTINCT FROM 'partner') OR (a.delivery_type = 'partner' AND a.monitored_by_staff_id = ANY($1)))`,
		args...).Scan(&planned); err != nil {
		return 0, fmt.Errorf("allocations: reading a person's planned output: %w", err)
	}
	return planned, nil
}

// SharedActual is HolderActual for what a project holds, or, with no
// project, what the milestone's whole country does.
func SharedActual(ctx context.Context, db schooldirectory.Querier, milestone, project string, start, end time.Time) (pydecimal.Decimal, error) {
	bases, err := basesOf(ctx, db, milestone)
	if err != nil {
		return pydecimal.Zero(), err
	}
	span := []periodRow{{start: start, end: end}}
	if project != "" {
		return scopedActual(ctx, db, milestone, bases, "a.project_id = $1", project, span)
	}
	var country string
	if err := db.QueryRow(ctx, `SELECT COALESCE(p.country_id, '') FROM hr_priority_milestone m
  JOIN hr_strategic_priority p ON p.id = m.priority_id WHERE m.id = $1`, milestone).Scan(&country); err != nil {
		return pydecimal.Zero(), fmt.Errorf("allocations: reading the milestone's country: %w", err)
	}
	whose := "$1::text = ''"
	if country != "" {
		whose = CountryActivityClause("$1")
	}
	return scopedActual(ctx, db, milestone, bases, whose, country, span)
}

func basesOf(ctx context.Context, db schooldirectory.Querier, milestone string) (map[string]bool, error) {
	rulesOf, err := readRules(ctx, db, []string{milestone})
	if err != nil {
		return nil, err
	}
	bases := map[string]bool{}
	for _, r := range rulesOf[milestone] {
		bases[r.basis] = true
	}
	return bases, nil
}

// MeterValue is components/meter.html's value (meta=False) as the feed reads
// it: "—" with no rule, "Not started" or "Nothing planned" with no work, the
// share completed, or the counts when there is no target.
func MeterValue(p *Progress) string {
	switch {
	case p == nil:
		return "—"
	case !p.HasWork && p.Completed == 0 && p.Planned == 0:
		if !p.Started {
			return "Not started"
		}
		return "Nothing planned"
	case p.Pct != nil:
		return FloatFormatFloat(*p.Pct, 0) + "%"
	}
	return fmt.Sprintf("%d done · %d planned", p.Completed, p.Planned)
}
