package activities

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Work a Partner handed back, given to another Partner
// (partners.services.resolve_returned_assignment, "reassigned"): the same
// support, slot and school through create_assignment's doors, with no date
// and no cost until the new Partner schedules.

const chooseActivePartner = "Choose an active Partner to take this work."

// Reassigned is the hand-over made in the place of a returned one.
type Reassigned struct {
	h *handOver
	// ID is the new hand-over's.
	ID string
}

// ReassignReturned writes the replacement of the returned hand-over id
// inside the caller's transaction. A refusal is a *Refusal.
func (s *Service) ReassignReturned(ctx context.Context, tx pgx.Tx, p auth.Principal, id, partnerID, note string) (*Reassigned, error) {
	now := s.now()
	h := &handOver{id: cuid.New(), staff: p.StaffProfileID}
	if h.staff == "" {
		h.staff = p.UserID
	}
	var sc school
	var from, course, courseName, monitor, code, projectName, projectStatus string
	var universal, training bool
	err := tx.QueryRow(ctx, `SELECT COALESCE(h.partner_id, ''), COALESCE(h.expected_activity_type, ''), COALESCE(h.purpose_of_visit, ''),
  COALESCE(h.project_id, ''), COALESCE(h.support_type, ''), COALESCE(h.visit_number, ''), COALESCE(h.training_number, ''),
  COALESCE(NULLIF(h.monitoring_staff_id, ''), h.assigning_staff_id, ''), COALESCE(s.id, ''), COALESCE(s.name, ''), COALESCE(s.school_id, ''),
  COALESCE(s.school_type, ''), COALESCE(s.operational_status, ''), COALESCE(c.id, ''), COALESCE(NULLIF(c.display_name, ''), c.source_name, ''),
  COALESCE(c.stable_code, ''), COALESCE(c.is_training_course, false), COALESCE(c.is_training_course AND c.universal_training, false),
  COALESCE(pr.name, ''), COALESCE(pr.status, '')
FROM partner_assignment h LEFT JOIN school s ON s.id = h.school_id LEFT JOIN project pr ON pr.id = h.project_id
  LEFT JOIN activity_catalogue_item c ON c.id = COALESCE(h.training_course_id, h.catalogue_item_id)
WHERE h.id = $1`, id).Scan(&from, &h.kind, &h.purpose, &h.projectID, &h.supportType, &h.visitNumber, &h.trainingNumber, &monitor,
		&sc.ID, &sc.Name, &sc.Code, &sc.Type, &sc.Status, &course, &courseName, &code, &training, &universal, &projectName, &projectStatus)
	if err != nil {
		return nil, fmt.Errorf("activities: reading the returned hand-over: %w", err)
	}
	partner, err := readAssignablePartner(ctx, tx, partnerID)
	switch {
	case err != nil:
		return nil, err
	case partner == nil:
		return nil, refuse(chooseActivePartner)
	case partner.ID == from:
		return nil, refuse("%s returned this work. Choose another Partner.", partner.Name)
	case projectStatus == "paused" || projectStatus == "closed":
		return nil, refuse(projectClosed, projectName, projectStatus)
	}
	h.school, h.schoolName, h.partnerID, h.partnerName = sc.ID, sc.Name, partner.ID, partner.Name
	h.partnerUser, h.partnerRole = partner.UserID, partner.UserRole
	h.isDataCollection = h.purpose == ssaSupportPurpose
	if err := s.programRoom(ctx, tx, h, id); err != nil {
		return nil, err
	}
	if sc.ID != "" {
		if err := s.returnedDoors(ctx, tx, p, h, sc, *partner, now, returnedCourse{id: course, name: courseName, code: code, training: training,
			universal: universal, staff: monitor}); err != nil {
			return nil, err
		}
	}
	if err := heldPartner(ctx, tx, partner.ID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO partner_assignment (id, created_at, updated_at, school_id, cluster_id, partner_id, assigning_staff_id,
  monitoring_staff_id, assignment_mode, catalogue_item_id, training_course_id, source_ssa_id, source_activity_id, project_id, purpose,
  focus_intervention, purpose_of_visit, expected_activity_type, support_type, visit_number, training_number, catalogue_snapshot,
  status, replaces_assignment_id, reassignment_sequence, override_reason, recommendation_reason, resolution, resolution_note,
  outside_ssa)
SELECT $2, $3, $3, school_id, cluster_id, $4, $5, COALESCE(NULLIF(monitoring_staff_id, ''), assigning_staff_id), assignment_mode,
  catalogue_item_id, training_course_id, source_ssa_id, source_activity_id, project_id, purpose, focus_intervention, purpose_of_visit,
  expected_activity_type, support_type, visit_number, training_number, catalogue_snapshot, $6, id,
  COALESCE(reassignment_sequence, 0) + 1, $7, '', '', '', false
FROM partner_assignment WHERE id = $1`, id, h.id, now, partner.ID, h.staff, handOverOpenStatus, note); err != nil {
		return nil, fmt.Errorf("activities: writing the new hand-over: %w", err)
	}
	if sc.ID != "" && h.supportType == "" && h.visitNumber == "" && h.trainingNumber == "" {
		if err := s.holdNextSlot(ctx, tx, h, sc, universal, now); err != nil {
			return nil, err
		}
	}
	if err := followProgram(ctx, tx, id, h.id, p.UserID, now); err != nil {
		return nil, err
	}
	return &Reassigned{h: h, ID: h.id}, nil
}

type returnedCourse struct {
	id, name, code, staff string
	training, universal   bool
}

// returnedDoors are create_assignment's checks on a school's hand-over. A
// project's goes past the school rules (handover_policy.past_school_rules).
func (s *Service) returnedDoors(ctx context.Context, tx pgx.Tx, p auth.Principal, h *handOver, sc school, partner assignPartner,
	now time.Time, course returnedCourse) error {
	if _, err := tx.Exec(ctx, `SELECT gateway_lock.lock_school($1)`, sc.ID); err != nil {
		return fmt.Errorf("activities: locking the school: %w", err)
	}
	if sc.closed() {
		return refuse("%s", rules.ClosedSchoolMessage)
	}
	if h.projectID == "" || rules.ProjectHandOversKeepSchoolRules {
		if in(rules.Gate.OutreachOnlyTypes, sc.Type) {
			return refuse("%s", programmeSchoolPartnerRefusal(sc.Name, sc.Type))
		}
		if err := s.partnerHalfOpen(ctx, h, sc, course.universal); err != nil {
			return err
		}
		if course.training && !partnerDelivers(partner.Codes, course.code) {
			return refuse("%s", clientCourseNotDelivered(partner.Name, course.name))
		}
		years, err := s.handOverYears(ctx, p)
		if err != nil {
			return err
		}
		fy := schooldirectory.OperationalFY(now)
		if err := s.assertClientRoom(ctx, tx, &clientHandOver{h: h, sc: sc, fy: fy, years: years,
			commitment: handOverCommitment(h.kind, h.purpose, course.universal)}); err != nil {
			return err
		}
		if course.training && course.staff != "" && h.projectID == "" {
			if err := reserveCeiling(ctx, tx, course.staff, course.id, fy, []string{sc.ID}, now); err != nil {
				return err
			}
		}
		if !h.isDataCollection {
			if err := takesAnotherPartner(ctx, tx, h.school, h.partnerID, now); err != nil {
				return err
			}
		}
	}
	return s.assertNoOpenHandOver(ctx, tx, h, sc)
}

// AnnounceReassigned is the new hand-over's post_save: the school's Partner
// review, its audit row and the Partner's queue notice.
func (s *Service) AnnounceReassigned(ctx context.Context, p auth.Principal, r *Reassigned, origin Origin) {
	s.announceHandOver(ctx, p, r.h, origin)
}

// IsRefusal is the refusal an error carries, in the words to show.
func IsRefusal(err error) (string, bool) {
	var no *Refusal
	if errors.As(err, &no) {
		return no.Message, true
	}
	return "", false
}
