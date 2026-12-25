package activities

import (
	"context"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Recovery is one school of an approved catch-up plan
// (targets.team_targets.PLCatchUpPlanService.approve): work the officer's own
// Planning gets, dated and priced when the plan named a day.
type Recovery struct {
	// SchoolCode is the school's own code, as the plan lists it.
	SchoolCode, ActivityType, Purpose string
	// Kind is why the work is planned: recovery work unless it says else.
	Kind string
	// CollectSSA is whether the visit collects this year's assessment.
	CollectSSA bool
	// Date is the planned day; blank leaves the work in Planning for Period.
	Date   string
	Period RecoveryPeriod
}

// RecoveryPeriod is the year, quarter and month recovery work is planned for.
type RecoveryPeriod struct {
	FY, Quarter string
	Month       int
}

const recoveryPurpose = "target_recovery"

// WeeklyPlan is the kind of a prepared week's visit (apps.autopilot).
const WeeklyPlan = "weekly_plan"

// Recover puts one recovery visit into the officer's plan, and answers its
// id. The officer is the principal: it is their own work.
func (s *Service) Recover(ctx context.Context, officer auth.Principal, r Recovery, origin Origin) (string, error) {
	now := s.now()
	today := dateOnly(now.In(s.kampala))
	day := today
	target := visitTarget{responsible: officer.StaffProfileID, recovery: true, collects: r.CollectSSA}
	if date := strings.TrimSpace(r.Date); date != "" {
		parsed, err := time.ParseInLocation(time.DateOnly, date, s.kampala)
		if err != nil {
			return "", refuse("That scheduled date is not a valid calendar date.")
		}
		day = parsed
	} else {
		target.undated = &r.Period
	}
	sc, err := schoolByIDOrCode(ctx, s.db, strings.TrimSpace(r.SchoolCode))
	if err != nil {
		return "", err
	}
	if sc == nil || sc.Code != strings.TrimSpace(r.SchoolCode) {
		return "", refuse("School %s not in directory", r.SchoolCode)
	}
	scope, err := schooldirectory.ResolveScope(ctx, s.db, officer, now)
	if err != nil {
		return "", err
	}
	if reach, err := schooldirectory.InReach(ctx, s.db, scope, sc.ID); err != nil || !reach {
		if err == nil {
			err = refuse("Selected school is outside your permitted scope.")
		}
		return "", err
	}
	if sc.closed() {
		return "", refuse("%s", rules.ClosedSchoolMessage)
	}
	target.school = *sc
	it, err := resolveForKind(ctx, s.db, r.ActivityType, today)
	if err != nil {
		return "", err
	}
	if it == nil {
		return "", refuse("No single approved Catalogue Activity covers this work.")
	}
	kind := r.Kind
	if kind == "" {
		kind = recoveryPurpose
	}
	pl, err := s.create(ctx, officer, Request{Goal: r.Purpose}, origin, now, today, day, target, it.ID, "", kind, r.ActivityType)
	if err != nil {
		return "", err
	}
	rowID, err := s.write(ctx, pl)
	if err != nil {
		return "", err
	}
	s.afterCommit(ctx, pl, rowID)
	return pl.row.id, nil
}
