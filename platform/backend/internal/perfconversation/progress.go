package perfconversation

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/allocations"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

// Subject is the person whose priorities are measured.
type Subject struct {
	ID, UserID, Role, Country, FY string
}

// Measure is what a priority is measured by: its metric and agreed number.
type Measure struct {
	Key    string
	Target *int
}

// Progress is live_progress: the verified figure and its share of the target.
// Actual is nil when the priority has no metric.
type Progress struct{ Actual, Pct *int }

// Milestone is one figure of a priority's breakdown (milestone_metrics).
type Milestone struct {
	Label string
	Value *int
	Kind  string
}

// verified are the statuses verified work is in (IA_VERIFIED_STATUSES).
var verified = []string{"ia_verified", "closed", "accountant_confirmed"}

// reached is live_progress's percentage; share is core.metrics.percentage,
// which divides first and so may round a half the other way.
func reached(actual int, target *int) *int {
	if target == nil || *target == 0 {
		return nil
	}
	v := int(math.RoundToEven(float64(100*actual) / float64(*target)))
	return &v
}

func share(actual int, target *int) *int {
	if target == nil || *target == 0 {
		return nil
	}
	v := int(math.RoundToEven(float64(actual) / float64(*target) * 100))
	return &v
}

// yearStart is the first day of a year's work, in the application's zone.
func yearStart(fy string) (time.Time, error) {
	n, err := strconv.Atoi(fy)
	if err != nil {
		return time.Time{}, fmt.Errorf("perfconversation: the year %q: %w", fy, err)
	}
	return time.Date(n-1, time.October, 1, 0, 0, 0, 0, zone), nil
}

// Gauge measures a person's priorities, reading who and where they work once.
type Gauge struct {
	db      schooldirectory.Querier
	who     Subject
	owners  []string
	since   time.Time
	country bool
	// assigned are the person's own schools; portfolio adds a Programme
	// Lead's team's, and is unused for a country role.
	assigned, portfolio []string
	// delivery limits activity `a` to work credited to the person, given
	// deliveryArg at $1.
	delivery    string
	deliveryArg any
}

// NewGauge reads the person's schools and the ids their work is under.
func NewGauge(ctx context.Context, db schooldirectory.Querier, who Subject) (*Gauge, error) {
	g := &Gauge{db: db, who: who, owners: []string{who.ID}, assigned: []string{}, portfolio: []string{}}
	if who.UserID != "" {
		g.owners = append(g.owners, who.UserID)
	}
	var err error
	if g.since, err = yearStart(who.FY); err != nil {
		return nil, err
	}
	if err := db.QueryRow(ctx, `
SELECT COALESCE(array_agg(school_id) FILTER (WHERE staff_id = $1), '{}'), COALESCE(array_agg(DISTINCT school_id), '{}')
FROM staff_school_assignment WHERE staff_id = $1 OR ($2 AND staff_id IN (SELECT supervisee_id FROM staff_supervisor_assignment WHERE supervisor_id = $1))`,
		who.ID, who.Role == "Program Lead").Scan(&g.assigned, &g.portfolio); err != nil {
		return nil, fmt.Errorf("perfconversation: reading the portfolio: %w", err)
	}
	g.country = who.Role == "CountryDirector" || who.Role == "RegionalVicePresident"
	if g.country {
		g.delivery, g.deliveryArg = "TRUE", nil
		if who.Country != "" {
			g.delivery, g.deliveryArg = allocations.CountryActivityClause("$1"), who.Country
		}
		return g, nil
	}
	ids, err := allocations.OwnerIDs(ctx, db, who.ID, who.Role == "Program Lead")
	if err != nil {
		return nil, err
	}
	g.delivery, g.deliveryArg = `((a.responsible_staff_id = ANY($1) AND a.delivery_type IS DISTINCT FROM 'partner') OR (a.delivery_type = 'partner' AND a.monitored_by_staff_id = ANY($1)))`, ids
	return g, nil
}

func (g *Gauge) count(ctx context.Context, sql string, args ...any) (int, error) {
	var n int
	if err := g.db.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("perfconversation: measuring a priority: %w", err)
	}
	return n, nil
}

// delivered counts the verified work of these types credited to the person.
func (g *Gauge) delivered(ctx context.Context, types ...string) (int, error) {
	where, arg := g.delivery, g.deliveryArg
	if arg == nil {
		where, arg = "$1::text IS NULL", nil
	}
	return g.count(ctx, `SELECT count(*) FROM activity a WHERE a.fy = $2 AND a.deleted_at IS NULL AND a.status = ANY($3) AND a.activity_type = ANY($4) AND `+where,
		arg, g.who.FY, verified, types)
}

// covered are the schools a coverage metric counts over, as a condition on
// the column given, reading $1.
func (g *Gauge) covered(column string) (string, any) {
	if g.country {
		return column + ` IN (SELECT s.id FROM school s JOIN region r ON r.id = s.region_id WHERE s.deleted_at IS NULL AND r.country = $1)`, g.who.Country
	}
	return column + ` = ANY($1)`, g.portfolio
}

// Live is live_progress for one measure.
func (g *Gauge) Live(ctx context.Context, m Measure) (Progress, error) {
	if m.Key == "" {
		return Progress{}, nil
	}
	n := 0
	var err error
	switch m.Key {
	case "ssa_coverage", "team_ssa_coverage":
		where, arg := g.covered("school_id")
		n, err = g.count(ctx, `SELECT count(DISTINCT school_id) FROM ssa_record WHERE fy = $2 AND verification_status = 'confirmed' AND deleted_at IS NULL AND `+where, arg, g.who.FY)
	case "ssa_verification_sla":
		n, err = g.count(ctx, `SELECT count(*) FROM ssa_record WHERE verified_by_user_id = ANY($1) AND fy = $2 AND verification_status = 'confirmed' AND deleted_at IS NULL`, g.owners, g.who.FY)
	case "direct_visits":
		n, err = g.delivered(ctx, workcount.Rules.Visits...)
	case "trainings":
		n, err = g.delivered(ctx, workcount.Rules.Trainings...)
	case "cluster_meetings":
		n, err = g.delivered(ctx, workcount.Rules.Meetings...)
	case "core_slots":
		where, arg := g.covered("sc.id")
		n, err = g.count(ctx, `SELECT count(*) FROM core_activity_slot cs JOIN core_plan cp ON cp.id = cs.core_plan_id
WHERE cp.fy = $2 AND cs.status = 'Completed' AND cp.school_id IN (SELECT sc.school_id FROM school sc WHERE `+where+`)`, arg, g.who.FY)
	case "partner_supported_schools":
		n, err = g.partnered(ctx)
	case "new_schools":
		n, err = g.count(ctx, `SELECT count(*) FROM school WHERE account_owner_id = ANY($1) AND created_at >= $2 AND deleted_at IS NULL`, g.owners, g.since)
	case "accountability_quality":
		var cleared, returned int
		err = g.db.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE status = 'accounted'), count(*) FILTER (WHERE status IN ('accountability_returned', 'returned'))
FROM advance_request WHERE responsible_user_id = ANY($1) AND fy = $2`, g.owners, g.who.FY).Scan(&cleared, &returned)
		if total := cleared + returned; total > 0 {
			n = *reached(cleared, &total)
		}
	case "mscs":
		n, err = g.stories(ctx)
	}
	if err != nil {
		return Progress{}, err
	}
	return Progress{Actual: &n, Pct: reached(n, m.Target)}, nil
}

func (g *Gauge) partnered(ctx context.Context) (int, error) {
	return g.count(ctx, `SELECT count(DISTINCT school_id) FROM activity WHERE monitored_by_staff_id = ANY($1) AND delivery_type = 'partner'
 AND status = ANY($2) AND fy = $3 AND deleted_at IS NULL`, g.owners, verified, g.who.FY)
}

func (g *Gauge) stories(ctx context.Context) (int, error) {
	return g.count(ctx, `SELECT count(*) FROM mscs_story WHERE user_id = $1 AND status = 'approved' AND story_date >= $2::date AND story_date < ($2::date + interval '1 year')`,
		g.who.UserID, g.since.Format(time.DateOnly))
}

// Milestones is milestone_metrics: the breakdown under one priority.
func (g *Gauge) Milestones(ctx context.Context, m Measure) ([]Milestone, error) {
	auto := func(label string, n int) Milestone { return Milestone{label, &n, "auto"} }
	target := func(label string) Milestone { return Milestone{label, m.Target, "target"} }
	switch m.Key {
	case "new_schools":
		var all, core, active int
		if err := g.db.QueryRow(ctx, `
SELECT count(*), count(*) FILTER (WHERE school_type = 'core'),
  (SELECT count(DISTINCT a.school_id) FROM activity a WHERE a.responsible_staff_id = ANY($1) AND a.status = ANY($3) AND a.fy = $4 AND a.deleted_at IS NULL AND a.school_id = ANY($5))
FROM school WHERE account_owner_id = ANY($1) AND created_at >= $2 AND deleted_at IS NULL`, g.owners, g.since, verified, g.who.FY, g.assigned).
			Scan(&all, &core, &active); err != nil {
			return nil, fmt.Errorf("perfconversation: reading a priority's milestones: %w", err)
		}
		return []Milestone{auto("New schools recruited", all), auto("New Core Schools recruited", core), auto("Schools activated", active)}, nil
	case "partner_supported_schools":
		n, err := g.partnered(ctx)
		return []Milestone{auto("Schools supported through managed partners", n)}, err
	case "direct_visits":
		var done, core, client, supervised int
		if err := g.db.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE own), count(*) FILTER (WHERE own AND school_type = 'core'), count(*) FILTER (WHERE own AND school_type = 'client'), count(*) FILTER (WHERE partnered)
FROM (SELECT a.responsible_staff_id = ANY($1) AND a.delivery_type IS DISTINCT FROM 'partner' AS own, a.monitored_by_staff_id = ANY($1) AND a.delivery_type = 'partner' AS partnered, s.school_type
      FROM activity a LEFT JOIN school s ON s.id = a.school_id AND s.id = ANY($5)
      WHERE a.activity_type = ANY($2) AND a.status = ANY($3) AND a.fy = $4 AND a.deleted_at IS NULL AND (a.responsible_staff_id = ANY($1) OR a.monitored_by_staff_id = ANY($1))) x`,
			g.owners, schoolprofile.VisitTypes(), verified, g.who.FY, g.assigned).Scan(&done, &core, &client, &supervised); err != nil {
			return nil, fmt.Errorf("perfconversation: reading a priority's milestones: %w", err)
		}
		return []Milestone{target("Direct Visit target"), auto("Direct Visits completed", done), auto("Core School Visits", core), auto("Client School Visits", client),
			auto("Partner Visits supervised", supervised), {"Visit completion", share(done, m.Target), "calc"}}, nil
	case "trainings":
		var done, core, client, cluster, teachers, leaders int
		if err := g.db.QueryRow(ctx, `
SELECT count(*), count(*) FILTER (WHERE kind = 'core'), count(*) FILTER (WHERE kind = 'client'), count(*) FILTER (WHERE kind = 'cluster'),
  COALESCE(sum(teachers_attended), 0), COALESCE(sum(leaders_attended), 0)
FROM (SELECT CASE WHEN a.activity_type IN ('cluster_training', 'cluster_training_ssa_collection') THEN 'cluster'
                  WHEN a.activity_type = 'core_training' OR s.school_type = 'core' THEN 'core' WHEN s.school_type = 'client' THEN 'client' END AS kind,
        a.teachers_attended, a.leaders_attended
      FROM activity a LEFT JOIN school s ON s.id = a.school_id AND s.id = ANY($5)
      WHERE a.activity_type = ANY($2) AND a.status = ANY($3) AND a.fy = $4 AND a.deleted_at IS NULL AND a.responsible_staff_id = ANY($1) AND a.delivery_type IS DISTINCT FROM 'partner') x`,
			g.owners, schoolprofile.TrainingTypes(), verified, g.who.FY, g.assigned).Scan(&done, &core, &client, &cluster, &teachers, &leaders); err != nil {
			return nil, fmt.Errorf("perfconversation: reading a priority's milestones: %w", err)
		}
		return []Milestone{target("Trainings planned"), auto("Trainings completed", done), auto("Core trainings", core), auto("Client trainings", client),
			auto("Cluster trainings", cluster), auto("Teachers trained", teachers), auto("School leaders trained", leaders)}, nil
	case "ssa_coverage":
		var done, core int
		if err := g.db.QueryRow(ctx, `
SELECT count(*), count(*) FILTER (WHERE s.school_type = 'core') FROM school s
WHERE s.id = ANY($1) AND EXISTS (SELECT 1 FROM ssa_record r WHERE r.school_id = s.id AND r.fy = $2 AND r.verification_status = 'confirmed' AND r.deleted_at IS NULL)`,
			g.assigned, g.who.FY).Scan(&done, &core); err != nil {
			return nil, fmt.Errorf("perfconversation: reading a priority's milestones: %w", err)
		}
		all := len(g.assigned)
		return []Milestone{{"Schools allocated for SSA", &all, "target"}, auto("Verified SSA completed", done), {"SSA coverage", share(done, &all), "calc"},
			auto("Missing SSA", max(0, all-done)), auto("Core Assessments", core)}, nil
	case "mscs":
		n, err := g.stories(ctx)
		return []Milestone{target("MSCS target"), auto("Approved MSCS", n)}, err
	}
	return nil, nil
}
