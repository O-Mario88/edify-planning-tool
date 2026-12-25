package activities

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/visitgate"
)

// A visit at a Core school is package work wherever it is scheduled from
// (apps.core_schools.visit_routing).
const (
	coreVisitKind       = "core_visit"
	inheritMappingMode  = "inherit_from_source_activity"
	coreSideCap         = 2
	activePlanStatus    = "Active"
	noCoreVisitCosting  = "No approved Catalogue Activity costs a Core School visit. Ask the Country Director to configure one."
	followUpNeedsTarget = "Choose the Training or support Activity being followed up, or select one current unresolved SSA intervention."
)

// corePlanningTypes are the work `_create` files under core planning.
var corePlanningTypes = []string{coreVisitKind, "core_training", "core_assessment_visit"}

// The package's slot kinds.
const (
	coreSlotVisit    = "visit"
	coreSlotTraining = "training"
)

// coreDoneStatuses are CORE_SLOT_DONE_STATUSES.
var coreDoneStatuses = []string{"completed", "closed", "ia_verified", "accountant_confirmed"}

// coreRoute is how a purpose meets a Core school's package.
type coreRoute int

const (
	// coreOutsidePackage: donor, story, invitation and social visits.
	coreOutsidePackage coreRoute = iota
	// corePackageVisit: booked as a core_visit into a locked slot.
	corePackageVisit
	// coreCreditedVisit: staff SSA Support, saved as itself and credited to a
	// slot once it commits.
	coreCreditedVisit
	// corePackageTraining: the Core training form's one priced training, in
	// a locked slot.
	corePackageTraining
)

func coreRouteFor(purpose string) coreRoute {
	switch purpose {
	case followUpPurpose:
		return corePackageVisit
	case "ssa_support":
		return coreCreditedVisit
	}
	return coreOutsidePackage
}

// coreSlot is one of a package's slots.
type coreSlot struct {
	ID, Status string
	Sequence   int
}

// coreBooking is the package a save counts against.
type coreBooking struct {
	planID string
	route  coreRoute
	// preferred is the slot the planner chose; slotNumber the one it took.
	preferred, slotNumber int
	// course is the training a corePackageTraining delivers.
	course *course
}

// slotKind is the kind of slot the booking takes inside the save.
func (b coreBooking) slotKind() string {
	if b.route == corePackageTraining {
		return coreSlotTraining
	}
	return coreSlotVisit
}

// coreVisit is the Core School follow-up item.
func (it item) coreVisit() bool {
	return !it.StandardSupport && it.WorkflowKind == coreVisitKind && !it.IsTrainingCourse &&
		!it.CountsTowardClientVisit && (it.ParticipantMode == "" || it.ParticipantMode == "none") &&
		len(it.Modes) == 1 && it.Modes[0] == inheritMappingMode
}

// openCoreSlot is _free_slot's answer: the lowest slot not spoken for.
func openCoreSlot(slots []coreSlot, taken func(string) bool) *coreSlot {
	for i := range slots {
		if !taken(slots[i].Status) {
			return &slots[i]
		}
	}
	return nil
}

// coreStaffSideRefusal is PackageSplit.refusal for the staff half's visits.
func coreStaffSideRefusal(school string, used int) string {
	return fmt.Sprintf("%s already has its %d staff core visits (%d/%d). A Core package is %d staff and %d partner visits, so the next visit here is the partner's.",
		school, coreSideCap, used, coreSideCap, coreSideCap, coreSideCap)
}

// coreStaffTrainingRefusal is PackageSplit.refusal for the staff half's trainings.
func coreStaffTrainingRefusal(school string, used int) string {
	return fmt.Sprintf("%s already has its %d staff core trainings (%d/%d). A Core package is %d staff and %d partner trainings, so the next training here is the partner's.",
		school, coreSideCap, used, coreSideCap, coreSideCap, coreSideCap)
}

func coreSlotTaken(status string) bool {
	return schoolprofile.GateRules().Core.SlotTaken(status)
}

// coreSlotStatus is core_slot_status: the status a slot takes from the
// activity that fills it. A slot's "Planned" means open, so work still
// "planned" must not be copied across as it is.
func coreSlotStatus(activityStatus string) string {
	if strings.EqualFold(strings.TrimSpace(activityStatus), "planned") {
		return "Scheduled"
	}
	return activityStatus
}

// errPackageToMake is a year with no package yet at a school that has had
// one: the year's is made from the newest (ensure_core_plan).
var errPackageToMake = errors.New("activities: the year's Core package is still to be made")

// readCorePlan is the year's package, "" for a school with none and for a
// year whose package is closed.
func readCorePlan(ctx context.Context, q Querier, code, fy string) (string, error) {
	var id, status string
	err := q.QueryRow(ctx, `SELECT id, COALESCE(status, '') FROM core_plan WHERE school_id = $1 AND fy = $2 ORDER BY id LIMIT 1`,
		code, fy).Scan(&id, &status)
	if err == nil {
		if slices.Contains(creditRules.CorePlanClosedStatuses, status) {
			return "", nil
		}
		return id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("activities: reading the Core package: %w", err)
	}
	var earlier bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM core_plan WHERE school_id = $1 AND NOT (COALESCE(status, '') = ANY($2)))`,
		code, creditRules.CorePlanClosedStatuses).Scan(&earlier); err != nil {
		return "", fmt.Errorf("activities: reading the school's packages: %w", err)
	}
	if earlier {
		return "", errPackageToMake
	}
	return "", nil
}

// corePlanFor is core_plan_for_visit: the year's package, made the first
// time work is planned into the year. It stays made when the work is then
// refused, as the Core Schools page makes it for the running year.
func (s *Service) corePlanFor(ctx context.Context, code, fy string, now time.Time) (string, error) {
	id, err := readCorePlan(ctx, s.db, code, fy)
	if !errors.Is(err, errPackageToMake) {
		return id, err
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return "", fmt.Errorf("activities: opening the year's Core package: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if id, err = makeCorePackage(ctx, tx, code, fy, s.kampala, now); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("activities: committing the year's Core package: %w", err)
	}
	return id, nil
}

// makeCorePackage is package_year.ensure_plan inside a save: the package it
// made, "" for a school that never had one.
func makeCorePackage(ctx context.Context, tx pgx.Tx, code, fy string, kampala *time.Location, now time.Time) (string, error) {
	var id string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(gateway_desk.ensure_core_package($1, $2, $3, $4), '')`, code, fy,
		schooldirectory.OperationalFY(now.In(kampala)), now).Scan(&id); err != nil {
		return "", fmt.Errorf("activities: making the year's Core package: %w", err)
	}
	return id, nil
}

// addCoreSlot is _free_slot past the package's last slot: a slot says which
// visit or training this is, and is never what refuses one.
func addCoreSlot(ctx context.Context, tx pgx.Tx, planID, kind string, now time.Time) (*coreSlot, error) {
	letter := map[string]string{coreSlotVisit: "v", coreSlotTraining: "t"}[kind]
	slot := coreSlot{Status: "Planned"}
	if err := tx.QueryRow(ctx, `INSERT INTO core_activity_slot (id, created_at, updated_at, core_plan_id, school_id, intervention,
  activity_type, sequence_number, status, owner)
SELECT 'cslot-' || p.school_id || CASE WHEN p.fy = $5 THEN '' ELSE '-' || p.fy END || '-' || $3::text || n.next, $4, $4, p.id, p.school_id,
       CASE WHEN jsonb_typeof(p.interventions) = 'array' THEN COALESCE(p.interventions ->> 0, 'christlike_behaviour') ELSE 'christlike_behaviour' END,
       $2, n.next, 'Planned', 'unassigned'
FROM core_plan p CROSS JOIN LATERAL (SELECT COALESCE(max(x.sequence_number), 0) + 1 AS next FROM core_activity_slot x
  WHERE x.core_plan_id = p.id AND x.activity_type = $2) n
WHERE p.id = $1 RETURNING id, sequence_number`, planID, kind, letter, now, creditRules.LegacyFY).Scan(&slot.ID, &slot.Sequence); err != nil {
		return nil, fmt.Errorf("activities: adding a package slot: %w", err)
	}
	return &slot, nil
}

func readCoreSlots(ctx context.Context, q Querier, planID, kind, lock string) ([]coreSlot, error) {
	rows, err := q.Query(ctx, `SELECT id, COALESCE(status, ''), sequence_number FROM core_activity_slot
WHERE core_plan_id = $1 AND activity_type = $2 ORDER BY sequence_number`+lock, planID, kind)
	if err != nil {
		return nil, fmt.Errorf("activities: reading the package's slots: %w", err)
	}
	slots, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (coreSlot, error) {
		var slot coreSlot
		return slot, r.Scan(&slot.ID, &slot.Status, &slot.Sequence)
	})
	if err != nil {
		return nil, fmt.Errorf("activities: reading a package slot: %w", err)
	}
	return slots, nil
}

// routeCoreVisit is schedule_as_core_visit up to the save. A nil booking is
// work outside any package, saved in the ordinary way.
func (s *Service) routeCoreVisit(ctx context.Context, target visitTarget, purpose string, day, now time.Time) (*coreBooking, error) {
	route := coreRouteFor(purpose)
	if route == coreOutsidePackage || !in(rules.Gate.CoreRuleTypes, target.school.Type) {
		return nil, nil
	}
	if target.approvalOwner != "" && route == coreCreditedVisit {
		// A request holds no slot until its owner approves it.
		return nil, nil
	}
	fy := schooldirectory.FYOfDay(day)
	planID, err := s.corePlanFor(ctx, target.school.Code, fy, now)
	if err != nil || planID == "" {
		return nil, err
	}
	if route == corePackageVisit {
		sc := target.school
		split, err := visitgate.SplitOf(ctx, s.db, schoolprofile.GateRules(),
			visitgate.School{ID: sc.ID, Code: sc.Code, Name: sc.Name, Type: sc.Type}, fy, schooldirectory.OperationalFY(now))
		if err != nil {
			return nil, fmt.Errorf("activities: reading the package's split: %w", err)
		}
		if split.HasPackage && split.StaffVisits >= coreSideCap {
			return nil, refuse("%s", coreStaffSideRefusal(sc.Name, split.StaffVisits))
		}
	}
	return &coreBooking{planID: planID, route: route}, nil
}

// routeCorePair is what an In-school Training at a Core school asks of its
// package: the plan its training and visit are credited to, "" when none is.
// A universal training is on top of the package and takes no slot.
func (s *Service) routeCorePair(ctx context.Context, sc school, c course, day, now time.Time, work *projectWork) (string, error) {
	if !in(rules.Gate.CoreRuleTypes, sc.Type) || c.Universal {
		return "", nil
	}
	fy := schooldirectory.FYOfDay(day)
	planID, err := s.corePlanFor(ctx, sc.Code, fy, now)
	if err != nil || planID == "" {
		return "", err
	}
	// The half's limit first, as for a visit.
	if work == nil {
		if err := coreTrainingSideOpen(ctx, s.db, sc, c, fy, now); err != nil {
			return "", err
		}
	}
	return planID, nil
}

// coreTrainingSideOpen is assert_side_open for a staff training: asked before
// the save and again under the school's lock.
func coreTrainingSideOpen(ctx context.Context, q Querier, sc school, c course, fy string, now time.Time) error {
	if !in(rules.Gate.CoreRuleTypes, sc.Type) || c.Universal {
		return nil
	}
	split, err := visitgate.SplitOf(ctx, q, schoolprofile.GateRules(),
		visitgate.School{ID: sc.ID, Code: sc.Code, Name: sc.Name, Type: sc.Type}, fy, schooldirectory.OperationalFY(now))
	if err != nil {
		return fmt.Errorf("activities: reading the package's split: %w", err)
	}
	if split.HasPackage && split.StaffTrainings >= coreSideCap {
		return refuse("%s", coreStaffTrainingRefusal(sc.Name, split.StaffTrainings))
	}
	return nil
}
