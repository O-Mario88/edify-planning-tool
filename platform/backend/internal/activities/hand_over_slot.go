package activities

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/visitgate"
)

// A Core school handed over from anywhere but the Core Schools form names no
// slot: the partner's half of the package is checked at the door
// (_assert_partner_half_open), and the next open slot is held for the
// partner while they choose a day (package_credit.reserve_for_assignment).

func (s *Service) unnamedSlotKind(ctx context.Context, q Querier, h *handOver, sc school, universal bool) (string, error) {
	if sc.Type != "core" {
		return "", nil
	}
	return visitgate.HandOverKind(ctx, q, schoolprofile.GateRules(), h.kind, h.purpose, h.projectID, universal)
}

// partnerHalfOpen refuses a third partner visit or training of a package.
func (s *Service) partnerHalfOpen(ctx context.Context, h *handOver, sc school, universal bool) error {
	kind, err := s.unnamedSlotKind(ctx, s.db, h, sc, universal)
	if err != nil || kind == "" {
		return err
	}
	fy := schooldirectory.OperationalFY(s.now())
	split, err := visitgate.SplitOf(ctx, s.db, schoolprofile.GateRules(),
		visitgate.School{ID: sc.ID, Code: sc.Code, Name: sc.Name, Type: sc.Type}, fy, fy)
	if err != nil {
		return fmt.Errorf("activities: reading the package's split: %w", err)
	}
	used := split.PartnerHeldVisits()
	if kind == coreSlotTraining {
		used = split.PartnerHeldTrainings()
	}
	if split.HasPackage && used >= coreSideCap {
		return refuse("%s", corePartnerSideRefusal(sc.Name, kind, used))
	}
	return nil
}

// holdNextSlot holds the running year's next open slot for the hand-over
// just written. A school with no package, or none open, holds none: the work
// is counted when the partner dates it.
func (s *Service) holdNextSlot(ctx context.Context, tx pgx.Tx, h *handOver, sc school, universal bool, now time.Time) error {
	kind, err := s.unnamedSlotKind(ctx, tx, h, sc, universal)
	if err != nil || kind == "" {
		return err
	}
	_, err = holdOpenSlot(ctx, tx, h, sc.Code, kind, now)
	return err
}

// holdOpenSlot marks the package's next open slot of a kind as the
// partner's, and answers its number, or 0 when none is open.
func holdOpenSlot(ctx context.Context, tx pgx.Tx, h *handOver, schoolCode, kind string, now time.Time) (int, error) {
	var plan string
	err := tx.QueryRow(ctx, `SELECT id FROM core_plan WHERE school_id = $1 AND fy = $2 ORDER BY id LIMIT 1`, schoolCode,
		schooldirectory.OperationalFY(now)).Scan(&plan)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("activities: reading the school's package: %w", err)
	}
	slots, err := readCoreSlots(ctx, tx, plan, kind, " FOR UPDATE")
	if err != nil {
		return 0, err
	}
	slot := openCoreSlot(slots, coreSlotTaken)
	if slot == nil {
		return 0, nil
	}
	if err := holdSlot(ctx, tx, slot.ID, h, now); err != nil {
		return 0, err
	}
	return slot.Sequence, resyncPlanCompletion(ctx, tx, plan, now)
}

// holdSlotAgain is hold_slot_again: a hand-over whose date was undone waits
// again, and holds a place in its Core school's package as it did before the
// partner dated it. One that names its slot is renumbered to the slot it
// takes.
func (s *Service) holdSlotAgain(ctx context.Context, tx pgx.Tx, id string, now time.Time) error {
	var h handOver
	var sc school
	var universal bool
	if err := tx.QueryRow(ctx, `SELECT h.partner_id, COALESCE(p.name, ''), COALESCE(h.expected_activity_type, ''), COALESCE(h.purpose_of_visit, ''),
  COALESCE(h.project_id, ''), lower(btrim(COALESCE(h.support_type, ''))), COALESCE(h.visit_number, ''), COALESCE(h.training_number, ''),
  s.id, s.school_id, COALESCE(s.school_type, ''), COALESCE(c.is_training_course AND c.universal_training, false)
FROM partner_assignment h JOIN partner p ON p.id = h.partner_id JOIN school s ON s.id = h.school_id
  LEFT JOIN activity_catalogue_item c ON c.id = h.training_course_id WHERE h.id = $1`, id).Scan(&h.partnerID, &h.partnerName, &h.kind, &h.purpose,
		&h.projectID, &h.supportType, &h.visitNumber, &h.trainingNumber, &sc.ID, &sc.Code, &sc.Type, &universal); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("activities: reading the hand-over waiting again: %w", err)
	}
	kind, err := s.unnamedSlotKind(ctx, tx, &h, sc, universal)
	if err != nil || sc.Type != "core" {
		return err
	}
	named := h.supportType != "" || h.visitNumber != "" || h.trainingNumber != ""
	switch {
	case !named || universal:
	case h.supportType == coreSlotVisit || h.supportType == coreSlotTraining:
		kind = h.supportType
	case h.visitNumber != "":
		kind = coreSlotVisit
	case h.trainingNumber != "":
		kind = coreSlotTraining
	}
	if kind == "" {
		return nil
	}
	seq, err := holdOpenSlot(ctx, tx, &h, sc.Code, kind, now)
	if err != nil || seq == 0 || !named {
		return err
	}
	column := map[string]string{coreSlotVisit: "visit_number", coreSlotTraining: "training_number"}[kind]
	if _, err := tx.Exec(ctx, `UPDATE partner_assignment SET `+column+` = $2, updated_at = $3 WHERE id = $1 AND `+column+` IS DISTINCT FROM $2`,
		id, strconv.Itoa(seq), now); err != nil {
		return fmt.Errorf("activities: renumbering the hand-over's slot: %w", err)
	}
	return nil
}

func holdSlot(ctx context.Context, tx pgx.Tx, slot string, h *handOver, now time.Time) error {
	if _, err := tx.Exec(ctx, `UPDATE core_activity_slot SET status = 'Assigned', assigned_partner_id = $2,
  assigned_partner_name = $3, owner = 'partner', updated_at = $4 WHERE id = $1`, slot, h.partnerID, h.partnerName, now); err != nil {
		return fmt.Errorf("activities: reserving the package slot: %w", err)
	}
	return nil
}

// takesAnotherPartner is assert_school_accepts_another_partner: a school
// more than one partner already supports takes no further one until a manager
// says which of them does.
func takesAnotherPartner(ctx context.Context, q Querier, school, partner string, now time.Time) error {
	if !partnerReviewEnabled() {
		return nil
	}
	var name string
	var partners int
	var theirs bool
	err := q.QueryRow(ctx, `SELECT s.name, count(DISTINCT pa.partner_id), COALESCE(bool_or(pa.partner_id = $2), false)
FROM school s LEFT JOIN (partner_assignment pa LEFT JOIN activity sa ON sa.id = pa.scheduled_activity_id)
  ON pa.school_id = s.id AND pa.status IS DISTINCT FROM 'returned_to_staff'
    AND (pa.scheduled_activity_id IS NULL OR (sa.deleted_at IS NULL AND NOT COALESCE(sa.status = ANY($3), false) AND sa.fy >= $4))
WHERE s.id = $1 GROUP BY s.name`, school, partner, rules.ClosedHandoverActivityStatuses, schooldirectory.OperationalFY(now)).Scan(&name, &partners, &theirs)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("activities: reading the school's partners: %w", err)
	}
	if partners > 1 && !theirs {
		return refuse("%s already has more than one Partner holding its support. Resolve the Multiple Partners review on Partner Monitoring before assigning another.", name)
	}
	return nil
}

// heldPartner is assert_partner_accepts_new_work.
func heldPartner(ctx context.Context, q Querier, partner string) error {
	var name string
	var until *time.Time
	err := q.QueryRow(ctx, `SELECT p.name, h.review_on FROM partner_hold h JOIN partner p ON p.id = h.partner_id
WHERE h.partner_id = $1 AND h.lifted_at IS NULL ORDER BY h.id LIMIT 1`, partner).Scan(&name, &until)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("activities: reading the partner's hold: %w", err)
	}
	if until == nil {
		return refuse("%s is on hold for new assignments. Their existing work is unaffected.", name)
	}
	return refuse("%s is on hold for new assignments until %s. Their existing work is unaffected.", name, until.Format("2 Jan 2006"))
}
