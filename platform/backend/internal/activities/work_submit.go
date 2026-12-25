package activities

// The staged way through a completion, for the staff work the first saves
// hand on: Start (my_plan_views.start_activity_action), the Salesforce ID
// drawer (salesforce_id_action over services.hand_in_with_id) and Submit for
// review (submit_for_review_action).

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
)

const (
	idNotEntered     = "Enter the Salesforce Activity ID before submitting."
	idSavedOnly      = "The Salesforce ID is saved. To complete the activity: "
	sentToLead       = "Saved and sent to your Programme Lead to approve. They will see what is still missing: "
	ssaDone          = "done"
	noSuchActivity   = "This activity is no longer there."
	completedStagedQ = "completed"
)

// ssaReadinessKinds are the types submit_for_review_drawer_view asks an SSA
// of; headcountKinds the ones it, or submit_drawer.html, asks a count of.
var (
	ssaReadinessKinds = []string{"baseline_ssa_visit", "school_visit_ssa_collection", "partner_ssa_collection", "cluster_training_ssa_collection"}
	headcountGated    = []string{"training", "in_school_training", "cluster_training", "cluster_meeting", "core_training"}
	headcountShown    = []string{"training", "cluster_training", "cluster_meeting", "core_training"}
)

func (s *Service) staffWork(ctx context.Context, p auth.Principal, id string) (*work, error) {
	w, err := readWork(ctx, s.db, strings.TrimSpace(id))
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, refuse(noSuchActivity)
	}
	return w, s.mayComplete(ctx, p, w)
}

// workWithID is the work whose Salesforce ID p opens or saves. Entering the ID
// on work already handed in is not acting on it (hand_in_with_id), so whoever
// may see it may correct it; before that the ID hands the work in, which is
// its officer's to do.
func (s *Service) workWithID(ctx context.Context, p auth.Principal, id string) (*work, error) {
	w, err := readWork(ctx, s.db, strings.TrimSpace(id))
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, refuse(noSuchActivity)
	}
	if w.delivery == "partner" || w.handsInWithID() {
		return w, s.mayComplete(ctx, p, w)
	}
	if p.InActingAppointment {
		return nil, handOn("an acting appointment")
	}
	visible, err := s.seesWork(ctx, p, w.id)
	if err != nil {
		return nil, err
	}
	if !visible {
		return nil, &Refusal{Message: mayNotComplete, Forbidden: true}
	}
	return w, nil
}

// seesWork is can_view_record for a member of staff and one activity.
func (s *Service) seesWork(ctx context.Context, p auth.Principal, id string) (bool, error) {
	access, err := myplan.ReadActivityAccess(ctx, s.db, p, id, s.now())
	switch {
	case err != nil:
		return false, err
	case access.Decided:
		return access.Visible, nil
	case p.ActiveRole == "CountryDirector" || p.ActiveRole == "RegionalVicePresident":
		return myplan.ActivityVisible(ctx, s.db, p, id, s.now())
	}
	return false, handOn("work the reader's access is not decided for")
}

func (s *Service) startWork(ctx context.Context, p auth.Principal, activityID, notes string, origin Origin) (Answer, error) {
	w, err := s.staffWork(ctx, p, activityID)
	if err != nil {
		return Answer{}, err
	}
	if !in(startableStatuses, w.status) {
		return Answer{}, refuse(notStartable)
	}
	pl := &workPlan{p: p, now: s.now()}
	if err := s.inWriteTx(ctx, func(tx pgx.Tx) error {
		if err := startInTx(ctx, tx, pl, w, false); err != nil {
			return err
		}
		return MirrorSlots(ctx, tx, w.id, s.kampala, pl.now)
	}); err != nil {
		return Answer{}, err
	}
	if in(rules.LedgerCreditedTypes, w.activityType) {
		if err := s.markOwnerYears(ctx, w.responsible, w.plannedDate); err != nil {
			s.logger.Warn("activities: the start's ledger mark was not written", "activity", w.id, "err", err)
		}
	}
	if err := s.auditStarted(ctx, p, w.id, strings.TrimSpace(notes), origin); err != nil {
		s.logger.Warn("activities: the start's audit row was not written", "activity", w.id, "err", err)
	}
	return Answer{ActivityID: w.id, Status: startedStatus, Message: rules.Move.SavedMessage}, nil
}

// submitGates is submit_for_review's checks, in its order.
func submitGates(ctx context.Context, q Querier, w *work) error {
	if !in(completableStatuses, w.status) && w.status != completedStagedQ {
		return refuse(notSubmittable)
	}
	if w.awaitsTraining() {
		return refuse(trainingNotOnVisit)
	}
	kind := w.kind()
	if kind != "" && w.salesforceID == "" {
		return refuse(idNotEntered)
	}
	if kind == "training" && w.teachers <= 0 && w.leaders <= 0 {
		return refuse(trainingAttendanceAsked)
	}
	_, err := followedUp(ctx, q, w, "")
	return err
}

func submitInTx(ctx context.Context, tx pgx.Tx, p auth.Principal, w *work, next string, now time.Time) error {
	var answer string
	if err := tx.QueryRow(ctx, `SELECT gateway_completion.submit_work($1, $2, $3, $4, $5)`, w.id, next, p.UserID, now, cuid.New()).Scan(&answer); err != nil {
		return fmt.Errorf("activities: submitting the work: %w", err)
	}
	if answer != "" {
		return refuse(notSubmittable)
	}
	return nil
}

// handInStaged is submit_for_review with its commit and what follows it.
func (s *Service) handInStaged(ctx context.Context, p auth.Principal, w *work, origin Origin) (string, error) {
	if err := submitGates(ctx, s.db, w); err != nil {
		return "", err
	}
	next, err := nextReviewer(ctx, s.db, p, w)
	if err != nil {
		return "", err
	}
	now := s.now()
	if err := s.inWriteTx(ctx, func(tx pgx.Tx) error {
		if err := submitInTx(ctx, tx, p, w, next, now); err != nil {
			return err
		}
		return MirrorSlots(ctx, tx, w.id, s.kampala, now)
	}); err != nil {
		return "", err
	}
	var delivered time.Time
	if w.delivered != nil {
		delivered = *w.delivered
	}
	s.afterHandIn(ctx, p, origin, w, delivered, next)
	return next, nil
}

func (s *Service) submitWork(ctx context.Context, p auth.Principal, activityID string, origin Origin) (Answer, error) {
	w, err := s.staffWork(ctx, p, activityID)
	if err != nil {
		return Answer{}, err
	}
	next, err := s.handInStaged(ctx, p, w, origin)
	if err != nil {
		return Answer{}, err
	}
	if err := s.auditSubmitted(ctx, p, w.id, origin); err != nil {
		s.logger.Warn("activities: the submission's audit row was not written", "activity", w.id, "err", err)
	}
	return Answer{ActivityID: w.id, Status: next, Message: rules.Move.SavedMessage}, nil
}

// handsInWithID is _hands_in_with_id for staff work.
func (w *work) handsInWithID() bool {
	return w.delivery != "partner" && (in(startableStatuses, w.status) || in(completableStatuses, w.status) || w.status == completedStagedQ)
}

// enterWorkID saves the ID and hands the work in with it. The ID stays saved
// when the hand-in finds something missing; completed work a lead approves
// reaches the lead even then.
func (s *Service) enterWorkID(ctx context.Context, p auth.Principal, activityID string, form url.Values, origin Origin) (CompleteAnswer, error) {
	raw := pyStrip(form.Get("salesforce_id"))
	if raw == "" {
		return CompleteAnswer{}, refuse(salesforceIDMissing)
	}
	w, err := s.workWithID(ctx, p, activityID)
	if err != nil {
		return CompleteAnswer{}, err
	}
	if w.verification == confirmedVerification {
		return CompleteAnswer{}, refuse("Error: " + idLocked)
	}
	pl := &workPlan{p: p, origin: origin, now: s.now()}
	hands := w.handsInWithID()
	if hands {
		if pl.form.delivered, err = s.dayDone(form.Get("actual_delivery_date")); err != nil {
			return CompleteAnswer{}, err
		}
	}
	if err := s.inWriteTx(ctx, func(tx pgx.Tx) error {
		if err := s.reserveID(ctx, tx, pl, w.id, raw, salesforceKindOf("", w.activityType), staffSelfEntry); err != nil {
			return err
		}
		return MirrorSlots(ctx, tx, w.id, s.kampala, pl.now)
	}); err != nil {
		return CompleteAnswer{}, err
	}
	answer := CompleteAnswer{ActivityID: w.id, Status: w.status, Message: rules.Move.SavedMessage}
	if !hands {
		if in(rules.LedgerCreditedTypes, w.activityType) {
			if err := s.markOwnerYears(ctx, w.responsible, w.plannedDate); err != nil {
				s.logger.Warn("activities: the ID's ledger mark was not written", "activity", w.id, "err", err)
			}
		}
		return answer, nil
	}
	if err := s.inWriteTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT gateway_completion.set_delivered($1, $2, $3)`, w.id, pl.form.delivered, pl.now); err != nil {
			return fmt.Errorf("activities: keeping the day the work was done: %w", err)
		}
		if in(startableStatuses, w.status) {
			return startInTx(ctx, tx, pl, w, false)
		}
		return nil
	}); err != nil {
		return answer, err
	}
	if w, err = readWork(ctx, s.db, w.id); err != nil || w == nil {
		return answer, err
	}
	next, err := s.handInStaged(ctx, p, w, origin)
	var refusal *Refusal
	if !errors.As(err, &refusal) {
		answer.Status = next
		return answer, err
	}
	sent, sendErr := s.sendToLead(ctx, w)
	if sendErr != nil {
		return answer, sendErr
	}
	if !sent {
		return answer, refuse("%s", idSavedOnly+refusal.Message)
	}
	answer.Status, answer.Message = handedInStatus, sentToLead+refusal.Message
	return answer, nil
}

// sendToLead is hand_in_entered_work for one work: whether a lead approves
// it and it was handed in to them.
func (s *Service) sendToLead(ctx context.Context, w *work) (bool, error) {
	if w.awaitsTraining() || in(returnedStatuses, w.status) {
		return false, nil
	}
	next, err := nextReviewer(ctx, s.db, auth.Principal{}, w)
	if err != nil || next != handedInStatus {
		return false, err
	}
	enteredBy := w.responsible
	if enteredBy == "" {
		enteredBy = "system"
	}
	var sent bool
	if err := s.inWriteTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT gateway_completion.send_to_lead($1, $2, $3, $4)`, w.id, enteredBy, s.now(), cuid.New()).Scan(&sent); err != nil {
			return fmt.Errorf("activities: sending the work to its lead: %w", err)
		}
		return MirrorSlots(ctx, tx, w.id, s.kampala, s.now())
	}); err != nil || !sent {
		return false, err
	}
	// approve_on_hand_in: a lead's own work is approved as it is handed in.
	var lead *string
	if err := s.db.QueryRow(ctx, `SELECT u.id FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id
 WHERE (sp.id = $1 OR sp.user_id = $1) AND u.roles @> ARRAY[$2]::varchar[] LIMIT 1`, w.responsible, programmeLeadRole).Scan(&lead); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return true, nil
		}
		return true, fmt.Errorf("activities: reading the work's lead: %w", err)
	}
	if lead != nil && s.leadApproval != nil {
		if err := s.leadApproval.ApproveLeadsOwn(ctx, w.id, *lead); err != nil {
			s.logger.Warn("activities: the lead's own completion was not approved", "activity", w.id, "err", err)
		}
	}
	return true, nil
}

// lifecycleOfWork is what the three drawers read of any staff work.
func (s *Service) lifecycleOfWork(ctx context.Context, p auth.Principal, activityID string) (LifecycleFacts, error) {
	w, err := s.workWithID(ctx, p, activityID)
	if err != nil {
		return LifecycleFacts{}, err
	}
	f := LifecycleFacts{ActivityType: w.activityType, Status: w.status, SalesforceID: w.salesforceID, Delivered: w.delivered,
		HandsInWithID: w.handsInWithID(), Place: w.planned.school.Name}
	if f.Place == "" && w.clusterID != "" {
		if err := s.db.QueryRow(ctx, `SELECT name FROM cluster WHERE id = $1`, w.clusterID).Scan(&f.Place); err != nil {
			return LifecycleFacts{}, fmt.Errorf("activities: reading the work's cluster: %w", err)
		}
	}
	if in(ssaReadinessKinds, w.activityType) {
		f.SSAAsked = true
		if w.schoolID != "" {
			var status string
			if err := s.db.QueryRow(ctx, `SELECT COALESCE(current_fy_ssa_status, '') FROM school WHERE id = $1`, w.schoolID).Scan(&status); err != nil {
				return LifecycleFacts{}, fmt.Errorf("activities: reading the school's SSA: %w", err)
			}
			f.SSAHeld = status == ssaDone
		}
	}
	if in(headcountGated, w.activityType) {
		f.HeadcountMissing = w.teachers+w.leaders <= 0
	}
	f.HeadcountAsked = in(headcountShown, w.activityType)
	return f, nil
}
