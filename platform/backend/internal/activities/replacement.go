package activities

// A withdrawal's replacement partner (withdrawal_service.
// _assert_replacement_eligible and _create_replacement): whether the partner
// can take the support on, then, inside the withdrawal's transaction, a new
// hand-over for the same support requirement carrying no date and no cost,
// with the model's own checks; after commit its audit row and the partner's
// queue notice (partners.signals.on_partner_assignment_created). Project
// work is the existing application's.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/visitgate"
)

// Replacement is a replacement hand-over decided before the withdrawal's
// transaction.
type Replacement struct {
	old     replaced
	partner assignPartner
	by      string
	id      string
}

// replaced is the hand-over being replaced, as the replacement reads it.
type replaced struct {
	id, partner, school, schoolName, schoolCode, schoolType, cluster string
	support, visit, training, purposeOfVisit, expected, project      *string
	scheduled                                                        *string
	universal                                                        bool
}

// PartnerName is the replacement partner's name.
func (r *Replacement) PartnerName() string { return r.partner.Name }

// PrepareReplacement is _assert_replacement_eligible: a refusal is a
// *Refusal in the existing words; ErrHandOn is a replacement Go does not
// make.
func (s *Service) PrepareReplacement(ctx context.Context, p auth.Principal, assignmentID, partnerID string) (*Replacement, error) {
	var o replaced
	err := s.db.QueryRow(ctx, `SELECT h.id, h.partner_id, COALESCE(h.school_id, ''), COALESCE(sc.name, ''), COALESCE(sc.school_id, ''),
  COALESCE(sc.school_type, ''), COALESCE(h.cluster_id, ''), h.support_type, h.visit_number, h.training_number, h.purpose_of_visit,
  h.expected_activity_type, h.project_id, h.scheduled_activity_id,
  COALESCE(ci.is_training_course AND ci.universal_training, false)
FROM partner_assignment h LEFT JOIN school sc ON sc.id = h.school_id
LEFT JOIN activity_catalogue_item ci ON ci.id = h.training_course_id
WHERE h.id = $1`, assignmentID).Scan(&o.id, &o.partner, &o.school, &o.schoolName, &o.schoolCode, &o.schoolType, &o.cluster,
		&o.support, &o.visit, &o.training, &o.purposeOfVisit, &o.expected, &o.project, &o.scheduled, &o.universal)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, handOn("no such hand-over")
	}
	if err != nil {
		return nil, fmt.Errorf("activities: reading the hand-over to replace: %w", err)
	}
	if partnerID == o.partner {
		return nil, refuse("That is the partner this work is being taken from. Choose another, or return the support to planning.")
	}
	var partner assignPartner
	var active bool
	var user, role *string
	err = s.db.QueryRow(ctx, `SELECT p.id, p.name, p.active_status, p.user_id, u.active_role FROM partner p
LEFT JOIN "user" u ON u.id = p.user_id WHERE p.id = $1 AND p.deleted_at IS NULL`, partnerID).
		Scan(&partner.ID, &partner.Name, &active, &user, &role)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, refuse("That partner no longer exists.")
	}
	if err != nil {
		return nil, fmt.Errorf("activities: reading the replacement partner: %w", err)
	}
	if !active {
		return nil, refuse("%s is not currently active.", partner.Name)
	}
	if o.project != nil {
		var name, status string
		if err := s.db.QueryRow(ctx, `SELECT name, status FROM project WHERE id = $1`, *o.project).Scan(&name, &status); err != nil {
			return nil, fmt.Errorf("activities: reading the hand-over's project: %w", err)
		}
		if status == "paused" || status == "closed" {
			return nil, refuse(projectClosed, name, status)
		}
	}
	partner.UserID, partner.UserRole = deref(user), deref(role)
	var clash bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM partner_assignment WHERE school_id IS NOT DISTINCT FROM NULLIF($1, '')
  AND partner_id = $2 AND support_type IS NOT DISTINCT FROM $3 AND visit_number IS NOT DISTINCT FROM $4
  AND training_number IS NOT DISTINCT FROM $5 AND status <> $6 AND id <> $7)`, o.school, partnerID, o.support, o.visit,
		o.training, handOverReturned, o.id).Scan(&clash); err != nil {
		return nil, fmt.Errorf("activities: reading the support slot: %w", err)
	}
	if clash {
		return nil, refuse("%s already holds this support slot at this school.", partner.Name)
	}
	// A project's hand-over goes past the school's rules (past_school_rules).
	if o.school != "" && (o.project == nil || rules.ProjectHandOversKeepSchoolRules) {
		if err := s.assertReplacementRoom(ctx, p, o); err != nil {
			return nil, err
		}
	}
	return &Replacement{old: o, partner: partner, by: p.UserID}, nil
}

// assertReplacementRoom is assert_handover_eligible for the replacement,
// the hand-over being replaced and its activity left out of the count.
func (s *Service) assertReplacementRoom(ctx context.Context, p auth.Principal, o replaced) error {
	gate := schoolprofile.GateRules()
	sc := visitgate.School{ID: o.school, Code: o.schoolCode, Name: o.schoolName, Type: o.schoolType}
	ex := visitgate.Exclude{Assignment: o.id, Activity: deref(o.scheduled)}
	operational := schooldirectory.OperationalFY(s.now())
	of := func(fy string) (visitgate.Gate, error) {
		g, err := visitgate.OfExcluding(ctx, s.db, gate, sc, fy, operational, ex)
		if err != nil {
			return g, fmt.Errorf("activities: reading the school's gate: %w", err)
		}
		return g, nil
	}
	if slices.Contains(gate.DataCollectionTypes, deref(o.expected)) || slices.Contains(gate.DataCollectionPurposes, deref(o.purposeOfVisit)) {
		g, err := of(operational)
		if err != nil {
			return err
		}
		if !g.CanAssignSSA {
			return &Refusal{Message: g.AssignSSAReason, Label: reasonLabels[g.AssignSSACode]}
		}
		return nil
	}
	if o.universal || !in(oneCommitmentTypes, o.schoolType) {
		return nil
	}
	years, err := s.handOverYears(ctx, p)
	if err != nil {
		return err
	}
	var first *visitgate.Gate
	for _, year := range years {
		g, err := of(year)
		if err != nil {
			return err
		}
		if first == nil {
			first = &g
		}
		if g.CanAssignVisit {
			return nil
		}
	}
	return &Refusal{Message: first.AssignVisitReason, Label: reasonLabels[first.AssignVisitCode]}
}

// ReplaceInTx is _create_replacement inside the withdrawal's transaction,
// after the old hand-over has been returned: the model's checks (a partner
// on hold, a school another partner holds, an open duplicate), then the new
// hand-over. It answers the new hand-over's id.
func (s *Service) ReplaceInTx(ctx context.Context, tx pgx.Tx, r *Replacement, now time.Time) (string, error) {
	if err := heldPartner(ctx, tx, r.partner.ID); err != nil {
		return "", err
	}
	gate := schoolprofile.GateRules()
	dataCollection := slices.Contains(gate.DataCollectionTypes, deref(r.old.expected)) ||
		slices.Contains(gate.DataCollectionPurposes, deref(r.old.purposeOfVisit))
	h := &handOver{school: r.old.school, partnerID: r.partner.ID, partnerName: r.partner.Name, isDataCollection: dataCollection,
		supportType: deref(r.old.support), visitNumber: deref(r.old.visit), trainingNumber: deref(r.old.training)}
	h.projectID = deref(r.old.project)
	if err := s.programRoom(ctx, tx, h, r.old.id); err != nil {
		return "", err
	}
	if r.old.school != "" {
		if !dataCollection && (r.old.project == nil || rules.ProjectHandOversKeepSchoolRules) {
			if err := takesAnotherPartner(ctx, tx, h.school, h.partnerID, now); err != nil {
				return "", err
			}
		}
		if err := s.assertNoOpenHandOver(ctx, tx, h, school{ID: r.old.school, Name: r.old.schoolName}); err != nil {
			return "", err
		}
	}
	r.id = cuid.New()
	if _, err := tx.Exec(ctx, `
INSERT INTO partner_assignment (id, created_at, updated_at, school_id, cluster_id, partner_id, assigning_staff_id,
  monitoring_staff_id, assignment_mode, catalogue_item_id, source_ssa_id, source_activity_id, project_id, purpose,
  focus_intervention, purpose_of_visit, expected_activity_type, support_type, visit_number, training_number, catalogue_snapshot,
  status, replaces_assignment_id, reassignment_sequence, override_reason, recommendation_reason, resolution, resolution_note,
  outside_ssa)
SELECT $2, $3, $3, school_id, cluster_id, $4, COALESCE(NULLIF($5, ''), assigning_staff_id),
  COALESCE(NULLIF(monitoring_staff_id, ''), assigning_staff_id), assignment_mode, catalogue_item_id, source_ssa_id,
  source_activity_id, project_id, purpose, focus_intervention, purpose_of_visit, expected_activity_type, support_type,
  visit_number, training_number, catalogue_snapshot, $6, id, COALESCE(reassignment_sequence, 0) + 1, '', '', '', '', COALESCE(outside_ssa, false)
FROM partner_assignment WHERE id = $1`, r.old.id, r.id, now, r.partner.ID, r.by, handOverAssigned); err != nil {
		return "", fmt.Errorf("activities: writing the replacement hand-over: %w", err)
	}
	return r.id, followProgram(ctx, tx, r.old.id, r.id, r.by, now)
}

// AfterReplacement is the new hand-over's post_save: its audit row and the
// partner told it is in their planning queue. None of it can undo the
// withdrawal.
func (s *Service) AfterReplacement(ctx context.Context, p auth.Principal, r *Replacement) {
	h := &handOver{id: r.id, school: r.old.school, partnerID: r.partner.ID, partnerUser: r.partner.UserID,
		partnerRole: r.partner.UserRole}
	actor := r.by
	if actor == "" {
		actor = "system"
	}
	if err := s.auditHandOver(ctx, "partner.assigned", actor, "", h, Origin{}, map[string]any{
		"partner_id": r.partner.ID, "school_id": nilIfEmpty(r.old.school), "cluster_id": nilIfEmpty(r.old.cluster),
		"project_id": nilIfEmpty(deref(r.old.project)),
	}); err != nil {
		s.logger.Warn("activities: the replacement's audit row was not written", "assignment", r.id, "err", err)
	}
	if h.partnerUser == "" {
		return
	}
	route, label := partnerQueueLink(h.partnerRole)
	if err := s.sendNotice(ctx, h.id, p.UserID, Origin{}, scheduledNotice{
		title: partnerQueueTitle, body: partnerQueueBody, event: partnerQueueEvent, category: partnerCategory,
		contextType: "partner_assignment", route: route, label: label, recipient: h.partnerUser,
	}); err != nil {
		s.logger.Warn("activities: the replacement partner was not told", "assignment", r.id, "err", err)
	}
}

func deref(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
