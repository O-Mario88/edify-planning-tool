package partneroversight

// The withdrawal drawer's save (oversight_views.partner_withdrawal_submit_view
// over withdrawal_service.withdraw and _perform), for a hand-over the
// partner has not dated, and for one whose dated work is recalled while its
// money has not moved: the withdrawal recorded, the work cancelled
// (_recall_activity), the hand-over returned to staff with what its
// disposition decided, and, after commit, the audit row and the partner and
// the managing officer told. A request to the Programme Lead is
// withdraw_request.go's. A recall with money moved (its budget amendment), a
// hold, a replacement partner, Partner work with no hand-over, project work
// and a Core school's package slot stay the existing application's.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/audit"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationcenter"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/visitgate"
)

// Recaller cancels the recalled work inside the withdrawal's transaction
// (internal/activities.Service).
type Recaller interface {
	PrepareRecall(ctx context.Context, p auth.Principal, activityID, partnerID, reason string, origin activities.Origin) (*activities.Recall, error)
	RecallInTx(ctx context.Context, tx pgx.Tx, r *activities.Recall) error
	AfterRecall(ctx context.Context, r *activities.Recall)
	HoldInTx(ctx context.Context, tx pgx.Tx, activityID, kindLabel string, at time.Time) error
	PrepareReplacement(ctx context.Context, p auth.Principal, assignmentID, partnerID string) (*activities.Replacement, error)
	ReplaceInTx(ctx context.Context, tx pgx.Tx, r *activities.Replacement, now time.Time) (string, error)
	AfterReplacement(ctx context.Context, p auth.Principal, r *activities.Replacement)
	SyncPartnerReview(ctx context.Context, schoolID string)
}

const (
	withdrawUnscheduled = "withdraw_unscheduled"
	recallScheduled     = "recall_scheduled"
	drawerNotAvailable  = "This drawer is not available."
	withdrawBlocked     = "This work can no longer be withdrawn. Paid and closed activities are settled through a dispute or a reopening, not a withdrawal."
	withdrawPermission  = "partnerAssignment.withdraw"
	reassignPartner     = "reassign_partner"
	returnToPlanning    = "return_to_planning"
	escalateDisposition = "escalate"
)

// WithdrawForm is the drawer's fields.
type WithdrawForm struct {
	AssignmentID, ActivityID                               string
	ReasonCategory, Explanation, InternalNote, Disposition string
	ReplacementPartnerID                                   string
}

// WithdrawSave saves the withdrawal drawer and answers the view's message.
// A refusal is a *SendError; ErrDetailHandOn is a save Go does not make.
func (s *Service) WithdrawSave(ctx context.Context, pool *pgxpool.Pool, notices *notificationcenter.Writer, logger *slog.Logger,
	recaller Recaller, p auth.Principal, f WithdrawForm) (string, error) {
	if !pageaccess.CanOpen(p.ActiveRole, false, WithdrawPath) {
		return "", ErrDetailHandOn
	}
	role, ok := rules.Roles[p.ActiveRole]
	if !ok || p.Acting != nil || p.InActingAppointment || (p.Country != nil && p.Country.FromRegistry()) ||
		p.ActiveRole == "ProjectCoordinator" {
		return "", ErrDetailHandOn
	}
	now := s.now()
	it, err := s.workInScope(ctx, p, role, strings.TrimSpace(f.AssignmentID), strings.TrimSpace(f.ActivityID), now)
	if err != nil {
		return "", err
	}
	if it == nil {
		// The drawer the save is posted from is not drawn for work outside
		// the reader's lens (DrawerFeedView).
		return "", refused("%s", drawerNotAvailable)
	}
	if it.projectID != "" && !directsProjects(p) {
		name, err := s.projectNamed(ctx, it)
		if err != nil {
			return "", err
		}
		return "", projectRefusal(name)
	}
	return s.withdrawWork(ctx, pool, notices, logger, recaller, p, it, f, now)
}

// withdrawWork withdraws one piece of work the reader may decide on.
func (s *Service) withdrawWork(ctx context.Context, pool *pgxpool.Pool, notices *notificationcenter.Writer, logger *slog.Logger,
	recaller Recaller, p auth.Principal, it *item, f WithdrawForm, now time.Time) (string, error) {
	pv, err := s.previewOf(ctx, it)
	if err != nil {
		return "", err
	}
	if !pv.available {
		return "", refused("%s", withdrawBlocked)
	}
	// The drawer's own must_request input decides between a request to the
	// Programme Lead and a withdrawal; what the client posts as intent does
	// not (drawer_blocks.form_values sends the form's hidden values).
	if mustRequest(p.ActiveRole, pv) {
		return s.requestWithdrawal(ctx, pool, notices, logger, p, it, pv, f, now)
	}
	if err := withdrawable(it, pv, recaller); err != nil {
		return "", err
	}
	rec, err := s.prepareWithdrawal(ctx, p, recaller, it, pv, f)
	if err != nil {
		return "", err
	}
	return s.commitWithdrawal(ctx, pool, notices, logger, recaller, p, rec, pv.kindLabel, now)
}

// withdrawable is whether Go makes this withdrawal at all: the kinds and
// shapes it carries out, before any form is read.
func withdrawable(it *item, pv preview, recaller Recaller) error {
	if it.assignmentID == "" && it.activityID == "" {
		return ErrDetailHandOn
	}
	switch {
	case pv.kind == withdrawUnscheduled && it.activityID == "":
	// A recall with money moved is the same recall: the amendment
	// _request_amendment asks for is never written (it passes new_date where
	// request_amendment reads newDate, and the KeyError is swallowed).
	case pv.kind == recallScheduled && it.activityID != "" && recaller != nil:
	case isHold(pv.kind) && it.activityID != "" && recaller != nil:
	default:
		return ErrDetailHandOn
	}
	return nil
}

// prepareWithdrawal is withdraw's checks before its transaction: the form,
// the replacement partner, and the recall's cancel. A refusal is a
// *SendError; ErrDetailHandOn is a withdrawal Go does not make.
func (s *Service) prepareWithdrawal(ctx context.Context, p auth.Principal, recaller Recaller, it *item, pv preview,
	f WithdrawForm) (*withdrawal, error) {
	reason, explanation, disposition, note, err := validateWithdrawal(f)
	if err != nil {
		return nil, err
	}
	replacement := strings.TrimSpace(f.ReplacementPartnerID)
	if disposition == reassignPartner && replacement == "" {
		return nil, refused("Choose the partner this support is going to.")
	}
	if it.assignmentID == "" && replacement != "" {
		// A replacement for work whose hand-over is written by the
		// withdrawal itself: the existing application's.
		return nil, ErrDetailHandOn
	}
	if p.ActiveRole != "Admin" && !rbac.Grants(p.ActiveRole, withdrawPermission) {
		return nil, refused("Your role cannot withdraw partner assignments.")
	}
	// _assert_replacement_eligible, whenever a partner is named; only a
	// withdrawal that releases the work hands it to them (a hold keeps it).
	var successor *activities.Replacement
	if replacement != "" {
		if successor, err = recaller.PrepareReplacement(ctx, p, it.assignmentID, replacement); err != nil {
			var refusal *activities.Refusal
			switch {
			case errors.Is(err, activities.ErrHandOn):
				return nil, ErrDetailHandOn
			case errors.As(err, &refusal):
				return nil, refused("%s", refusal.Message)
			}
			return nil, err
		}
	}
	w := rules.Work.Withdrawal
	sv := w.Save
	rec := withdrawal{id: cuid.New(), assignment: it.assignmentID, reason: reason, told: partnerFacingText(reason, explanation), note: note,
		disposition: disposition, attribution: sv.ReasonAttribution[reason], state: stateFor(disposition), kind: pv.kind,
		activity: it.activityID, financial: "unlocked"}
	if disposition == reassignPartner && !isHold(pv.kind) {
		rec.replacement = successor
	}
	if isHold(pv.kind) {
		// _initial_state: a hold opens a review and stays open.
		rec.state, rec.cost, rec.actState = suspendedState, pv.plannedCost, it.activityStatus
		if pv.locked {
			rec.financial = "locked"
		}
	}
	if pv.kind == recallScheduled {
		rec.cost = pv.plannedCost
		if pv.locked {
			rec.financial = "locked"
		}
		// _recall_activity's reason for the cancel.
		rec.recall, err = recaller.PrepareRecall(ctx, p, it.activityID, it.partnerID,
			"Partner withdrawal: "+first(w.ReasonLabels[reason], reason), activities.Origin{})
		if errors.Is(err, activities.ErrHandOn) {
			return nil, ErrDetailHandOn
		}
		var no *activities.Refusal
		if errors.As(err, &no) {
			return nil, refused("%s", no.Message)
		}
		if err != nil {
			return nil, err
		}
	}
	return &rec, nil
}

// commitWithdrawal writes a prepared withdrawal and what follows its
// commit, and answers "<label> — <state>."
func (s *Service) commitWithdrawal(ctx context.Context, pool *pgxpool.Pool, notices *notificationcenter.Writer,
	logger *slog.Logger, recaller Recaller, p auth.Principal, prepared *withdrawal, label string, now time.Time) (string, error) {
	rec := *prepared
	sv := rules.Work.Withdrawal.Save
	if err := s.writeWithdrawal(ctx, pool, recaller, p, &rec, now); err != nil {
		return "", err
	}
	if rec.reused {
		return fmt.Sprintf("%s — %s.", label, first(sv.StateLabels[rec.state], rec.state)), nil
	}
	// The hand-over's status moved (and a replacement's was made): the
	// school's multiple-Partner review follows on commit.
	if !isHold(rec.kind) {
		recaller.SyncPartnerReview(ctx, rec.school)
	}
	if rec.recall != nil {
		recaller.AfterRecall(ctx, rec.recall)
	}
	if rec.replacement != nil {
		recaller.AfterReplacement(ctx, p, rec.replacement)
	}
	// A hold stops work and opens a review; nothing is released and nobody
	// is told the assignment has gone, because it has not.
	if !isHold(rec.kind) {
		s.announceWithdrawal(ctx, pool, notices, logger, p, &rec, now)
	}
	return fmt.Sprintf("%s — %s.", label, first(sv.StateLabels[rec.state], rec.state)), nil
}

// withdrawal is the record written, and what it tells.
type withdrawal struct {
	id, assignment, reason, told, note, disposition, attribution, state string
	partner, partnerName, school, schoolName, cceo, assignmentState     string
	// kind is withdraw_unscheduled or recall_scheduled; a recall names its
	// activity, its planned cost and the cancel it makes.
	kind, activity string
	cost           int64
	recall         *activities.Recall
	// A request names the supervising Lead and the activity's status; an
	// approved one, who asked for it.
	supervisor, actState, requestedBy, requestedRole string
	// financial is the money's state as the withdrawal found it; reused is
	// an open withdrawal answered with itself.
	financial string
	reused    bool
	// replacement is the hand-over the support passes to, and its id once
	// written.
	replacement   *activities.Replacement
	replacementID string
}

// validateWithdrawal is _validate, in its order.
func validateWithdrawal(f WithdrawForm) (reason, explanation, disposition, note string, err error) {
	sv := rules.Work.Withdrawal.Save
	reason = strings.TrimSpace(f.ReasonCategory)
	if _, ok := sv.ReasonAttribution[reason]; !ok {
		return "", "", "", "", refused("Choose a reason category.")
	}
	explanation = strings.TrimSpace(f.Explanation)
	if utf8.RuneCountInString(explanation) < sv.ReasonMinLength {
		return "", "", "", "", refused("Explain briefly why this work is being withdrawn and what should happen next (at least %d characters).",
			sv.ReasonMinLength)
	}
	if utf8.RuneCountInString(explanation) > sv.ReasonMaxLength {
		return "", "", "", "", refused("Keep the explanation under %d characters.", sv.ReasonMaxLength)
	}
	disposition = strings.TrimSpace(f.Disposition)
	if _, ok := rules.Work.Withdrawal.DispositionLabels[disposition]; !ok {
		return "", "", "", "", refused("Choose what happens to this support next.")
	}
	return reason, explanation, disposition, strings.TrimSpace(f.InternalNote), nil
}

// stateFor is _perform's state for a withdrawal that takes effect.
func stateFor(disposition string) string {
	switch disposition {
	case reassignPartner:
		return "reassigned"
	case returnToPlanning:
		return "returned_to_planning"
	case escalateDisposition:
		return "escalated"
	}
	return "effective"
}

// writeWithdrawal is withdraw's transaction for an unscheduled hand-over:
// the lock, the record, the hand-over returned, the record's state.
func (s *Service) writeWithdrawal(ctx context.Context, pool *pgxpool.Pool, recaller Recaller, p auth.Principal, rec *withdrawal,
	now time.Time) error {
	sv := rules.Work.Withdrawal.Save
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return fmt.Errorf("partneroversight: opening the withdrawal: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// withdraw_activity: Partner work with no hand-over record gets one,
	// in this transaction, so a refused withdrawal leaves none behind.
	if rec.assignment == "" {
		if rec.assignment, err = adoptHandOver(ctx, tx, rec.activity, p, now); err != nil {
			return err
		}
	}
	var scheduled *string
	err = tx.QueryRow(ctx, `SELECT h.status, h.scheduled_activity_id, COALESCE(h.partner_id, ''), COALESCE(pa.name, ''),
  COALESCE(h.school_id, ''), COALESCE(sc.name, ''), COALESCE(NULLIF(h.monitoring_staff_id, ''), h.assigning_staff_id, '')
FROM partner_assignment h LEFT JOIN partner pa ON pa.id = h.partner_id LEFT JOIN school sc ON sc.id = h.school_id
WHERE h.id = $1 FOR UPDATE OF h`, rec.assignment).Scan(&rec.assignmentState, &scheduled, &rec.partner, &rec.partnerName,
		&rec.school, &rec.schoolName, &rec.cceo)
	if errors.Is(err, pgx.ErrNoRows) {
		return refused("Assignment not found.")
	}
	if err != nil {
		return fmt.Errorf("partneroversight: locking the hand-over: %w", err)
	}
	// An open withdrawal is answered with itself: nothing is written and
	// nobody is told again.
	var openState string
	err = tx.QueryRow(ctx, `SELECT state FROM partner_assignment_withdrawal WHERE assignment_id = $1 AND state = ANY($2)
ORDER BY requested_at DESC, id LIMIT 1`, rec.assignment, sv.OpenStates).Scan(&openState)
	switch {
	case err == nil:
		rec.state, rec.reused = openState, true
		return nil
	case !errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("partneroversight: reading the open withdrawals: %w", err)
	}
	// Work dated or undated since the drawer opened is another kind: the
	// existing application's.
	if (scheduled == nil) != (rec.activity == "") || (scheduled != nil && *scheduled != rec.activity) {
		return ErrDetailHandOn
	}
	if rec.assignmentState == sv.ReturnedToStaff {
		return refused("%s", withdrawBlocked)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO partner_assignment_withdrawal (created_at, updated_at, id, requested_by, requested_by_role, requested_at,
  responsible_cceo_id, kind, state, reason_category, partner_facing_reason, internal_note, attribution, disposition,
  assignment_state_at_withdrawal, activity_state_at_withdrawal, financial_state_at_withdrawal, original_planned_cost,
  partner_response, assignment_id, partner_id, school_id, linked_activity_id)
VALUES ($1, $1, $2, $3, $4, $1, NULLIF($5, ''), $6, $19, $7, $8, $9, $10, $11, $12, $13, $20, $14, '', $15, $16,
  NULLIF($17, ''), NULLIF($18, ''))`, now, rec.id, p.UserID, p.ActiveRole, rec.cceo, rec.kind, rec.reason, rec.told, rec.note,
		rec.attribution, rec.disposition, rec.assignmentState, activityState(rec), rec.cost, rec.assignment, rec.partner, rec.school,
		rec.activity, initialState(rec.kind), rec.financial); err != nil {
		return fmt.Errorf("partneroversight: recording the withdrawal: %w", err)
	}
	if isHold(rec.kind) {
		// _hold: further work stopped, the slot and the money untouched.
		if err := recaller.HoldInTx(ctx, tx, rec.activity, first(rules.Work.Withdrawal.Labels[rec.kind], rec.kind), now); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	if err := performInTx(ctx, tx, recaller, p, rec, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// performInTx is _perform for a withdrawal Go carries out: the recall's
// cancel, the hand-over returned to staff with what its disposition decided,
// and the withdrawal's state. The caller holds the hand-over's lock.
func performInTx(ctx context.Context, tx pgx.Tx, recaller Recaller, p auth.Principal, rec *withdrawal, now time.Time) error {
	sv := rules.Work.Withdrawal.Save
	if rec.recall != nil {
		if err := recaller.RecallInTx(ctx, tx, rec.recall); err != nil {
			if errors.Is(err, activities.ErrHandOn) {
				return ErrDetailHandOn
			}
			return err
		}
	}
	// The package slot an undated hand-over holds, read while it holds it.
	held, err := visitgate.HeldSlots(ctx, tx, schoolprofile.GateRules(), []string{rec.assignment})
	if err != nil {
		return err
	}
	decided := sv.Decisions[rec.disposition]
	label := rules.Work.Withdrawal.DispositionLabels[rec.disposition]
	if _, err := tx.Exec(ctx, `UPDATE partner_assignment SET status = $2, return_reason_category = $3, return_reason = $4,
  returned_at = $5, returned_by = $6, updated_at = $5 WHERE id = $1`, rec.assignment, sv.ReturnedToStaff,
		sv.ReturnReasons[rec.reason], rec.told, now, p.UserID); err != nil {
		return fmt.Errorf("partneroversight: returning the hand-over: %w", err)
	}
	// What the disposition already decided; a hold or an escalation decides
	// nothing and leaves the hand-over's decision open.
	if decided != "" {
		if _, err := tx.Exec(ctx, `UPDATE partner_assignment SET resolution = $2, resolution_note = $3, resolved_at = $4,
  resolved_by = $5 WHERE id = $1`, rec.assignment, decided, "Decided at withdrawal: "+label+".", now, optional(p.UserID)); err != nil {
			return fmt.Errorf("partneroversight: recording the hand-over's decision: %w", err)
		}
	}
	if rec.replacement != nil {
		id, err := recaller.ReplaceInTx(ctx, tx, rec.replacement, now)
		if errors.Is(err, activities.ErrHandOn) {
			return ErrDetailHandOn
		}
		var refusal *activities.Refusal
		if errors.As(err, &refusal) {
			return refused("%s", refusal.Message)
		}
		if err != nil {
			return err
		}
		rec.replacementID = id
	}
	if slot, ok := held[rec.assignment]; ok && rec.activity == "" {
		if err := visitgate.ReleaseSlot(ctx, tx, rec.assignment, slot, rec.replacementID, now); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE partner_assignment_withdrawal SET state = $2, effective_at = $3, updated_at = $3,
  replacement_assignment_id = NULLIF($4, '') WHERE id = $1`, rec.id, rec.state, now, rec.replacementID); err != nil {
		return fmt.Errorf("partneroversight: the withdrawal's state: %w", err)
	}
	return nil
}

// announceWithdrawal is _announce, after commit: the audit row, then the
// partner and the managing officer told. None of it can undo the save.
func (s *Service) announceWithdrawal(ctx context.Context, pool *pgxpool.Pool, notices *notificationcenter.Writer, logger *slog.Logger,
	p auth.Principal, rec *withdrawal, now time.Time) {
	w := rules.Work.Withdrawal
	warn := func(what string, err error) {
		if logger != nil {
			logger.WarnContext(ctx, "partneroversight: "+what, slog.String("withdrawal", rec.id), slog.String("error", err.Error()))
		}
	}
	if tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite}); err == nil {
		// The one who asked for the withdrawal, whoever approved it.
		role := first(rec.requestedRole, p.ActiveRole)
		_, err = audit.Append(ctx, tx, audit.Entry{Action: "partner.assignment_withdrawn",
			SubjectKind: audit.Text("PartnerAssignmentWithdrawal"), SubjectID: audit.Text(rec.id),
			ActorID:   audit.Text(first(rec.requestedBy, p.UserID, "unknown")),
			ActorRole: &role, Success: true, Payload: map[string]any{
				"assignment_id": rec.assignment, "activity_id": nilIfBlank(rec.activity), "partner_id": rec.partner,
				"school_id": nilIfBlank(rec.school), "kind": rec.kind, "reason_category": rec.reason, "attribution": rec.attribution,
				"disposition": rec.disposition, "original_planned_cost": rec.cost, "replacement_assignment_id": nilIfBlank(rec.replacementID),
				"financial_state": rec.financial,
			}}, now)
		if err == nil {
			err = tx.Commit(ctx)
		}
		_ = tx.Rollback(ctx)
		if err != nil {
			warn("the withdrawal's audit row was not written", err)
		}
	}
	if notices == nil {
		return
	}
	kindLabel := w.Labels[rec.kind]
	var partnerUser string
	_ = pool.QueryRow(ctx, `SELECT COALESCE(user_id, '') FROM partner WHERE id = $1`, rec.partner).Scan(&partnerUser)
	if partnerUser != "" {
		if _, err := notices.Deliver(ctx, notificationcenter.Delivery{RecipientID: partnerUser,
			Title: kindLabel + " — " + first(rec.schoolName, "an assigned school"),
			Body:  rec.told + "\n\nPlease stop further work on this assignment.", Category: "planning",
			ContextType: "PartnerAssignmentWithdrawal", ContextID: rec.id, TargetRoute: "/partner/assignments",
			ActionLabel: "View assignment", Priority: "high", SourceEventType: "partner_withdrawal." + rec.kind,
			RecipientRole: "Partner"}); err != nil {
			warn("the partner was not told of the withdrawal", err)
		}
	}
	s.tellOfficer(ctx, pool, notices, warn, rec)
	if rec.replacementID != "" {
		s.tellReplacement(ctx, pool, notices, warn, rec)
	}
}

// tellOfficer is _notify_staff: the managing officer, who now owns a school
// with support to re-arrange.
func (s *Service) tellOfficer(ctx context.Context, pool *pgxpool.Pool, notices *notificationcenter.Writer,
	warn func(string, error), rec *withdrawal) {
	w := rules.Work.Withdrawal
	kindLabel := w.Labels[rec.kind]
	if rec.cceo == "" {
		return
	}
	var staffUser string
	_ = pool.QueryRow(ctx, `SELECT COALESCE((SELECT user_id FROM staff_profile WHERE id = $1),
  (SELECT user_id FROM staff_profile WHERE user_id = $1), '')`, rec.cceo).Scan(&staffUser)
	if staffUser == "" {
		return
	}
	school := first(rec.schoolName, "a school")
	onward := w.DispositionLabels[rec.disposition]
	if _, err := notices.Deliver(ctx, notificationcenter.Delivery{RecipientID: staffUser,
		Title: "Partner work withdrawn — " + school,
		Body:  kindLabel + " for " + school + ". " + rec.told + "\n\nNext: " + onward + ".", Category: "planning",
		ContextType: "PartnerAssignmentWithdrawal", ContextID: rec.id, TargetRoute: "/partner-oversight/",
		ActionLabel: onward, ActionRequired: rec.disposition == returnToPlanning, Priority: "normal",
		SourceEventType: "partner_withdrawal_staff." + rec.kind, RecipientRole: "CCEO"}); err != nil {
		warn("the officer was not told of the withdrawal", err)
	}
}

// tellReplacement is _notify_replacement_partner: the incoming partner,
// who has a school to schedule and no cost yet.
func (s *Service) tellReplacement(ctx context.Context, pool *pgxpool.Pool, notices *notificationcenter.Writer,
	warn func(string, error), rec *withdrawal) {
	var user, school string
	if err := pool.QueryRow(ctx, `SELECT COALESCE(p.user_id, ''), COALESCE(sc.name, '') FROM partner_assignment h
JOIN partner p ON p.id = h.partner_id LEFT JOIN school sc ON sc.id = h.school_id WHERE h.id = $1`, rec.replacementID).
		Scan(&user, &school); err != nil || user == "" {
		return
	}
	school = first(school, "a school")
	if _, err := notices.Deliver(ctx, notificationcenter.Delivery{RecipientID: user, Title: "New assignment — " + school,
		Body:     school + " has been assigned to you. Please set a date; the cost is calculated from your rate when you schedule.",
		Category: "planning", ContextType: "PartnerAssignment", ContextID: rec.replacementID, TargetRoute: "/partner/assignments",
		ActionLabel: "Schedule", ActionRequired: true, Priority: "normal", SourceEventType: "partner_assignment.replacement",
		RecipientRole: "Partner"}); err != nil {
		warn("the replacement partner was not told of the assignment", err)
	}
}

// activityState is the work's status as the withdrawal found it.
func activityState(rec *withdrawal) string {
	if rec.recall == nil {
		return rec.actState
	}
	return rec.recall.ActivityStatus()
}

const suspendedState = "suspended"

// isHold is a kind that stops work and opens a review: suspension, quality
// review and payment hold.
func isHold(kind string) bool {
	return kind == "suspend_in_progress" || kind == "quality_review" || kind == "payment_hold"
}

// initialState is _initial_state: a hold opens a review; a withdrawal takes
// effect immediately.
func initialState(kind string) string {
	if isHold(kind) {
		return suspendedState
	}
	return "approved"
}

func optional(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func nilIfBlank(v string) any {
	if v == "" {
		return nil
	}
	return v
}
