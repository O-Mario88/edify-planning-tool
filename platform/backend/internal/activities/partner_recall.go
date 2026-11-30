package activities

// A withdrawal's recall of the work a partner dated (withdrawal_service.
// _recall_activity over services.cancel with already_authorised): the work
// cancelled and its money withdrawn as the partner's own cancel does it,
// inside the withdrawal's transaction, but its hand-over left to the
// withdrawal (no undo_assignment_scheduling) and no cancel view row. The
// partner is told the booking was cancelled.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

// Recall is a recall decided before the withdrawal's transaction.
type Recall struct {
	pl    *cancelPlan
	w     *partnerWork
	rowID int64
}

// ActivityStatus is the recalled work's status before the recall.
func (r *Recall) ActivityStatus() string { return r.w.status }

// PrepareRecall reads the partner's dated work and asks the cancel's checks,
// or hands it on (ErrHandOn). reason is the cancel's ("Partner withdrawal:
// <reason>").
func (s *Service) PrepareRecall(ctx context.Context, p auth.Principal, activityID, partnerID, reason string, origin Origin) (*Recall, error) {
	if p.InActingAppointment || partnerID == "" {
		return nil, handOn("not a recall Go makes")
	}
	w, err := readPartnerWork(ctx, s.db, strings.TrimSpace(activityID), []string{partnerID})
	if err != nil {
		return nil, err
	}
	if w == nil || w.paired {
		return nil, handOn("not dated partner work at a school, or one half of a pair")
	}
	pl, err := s.partnerCancelChecks(ctx, p, w, PartnerCancelRequest{ActivityID: w.id, Reason: reason}, origin)
	if err != nil {
		// A refusal of the cancel is the existing withdrawal's to answer.
		return nil, handOn("the recall's cancel is refused or handed on: " + err.Error())
	}
	return &Recall{pl: pl, w: w}, nil
}

// RecallInTx writes the recall inside the withdrawal's transaction.
func (s *Service) RecallInTx(ctx context.Context, tx pgx.Tx, r *Recall) error {
	if err := s.cancelInTx(ctx, tx, r.pl); err != nil {
		return err
	}
	rowID, err := keepCancelCosts(ctx, tx, r.pl)
	if err != nil {
		return fmt.Errorf("activities: keeping the recall's costs: %w", err)
	}
	r.rowID = rowID
	return nil
}

// AfterRecall is what follows the withdrawal's commit for its recall: the
// partner told, the ledger's mark, the money settled.
func (s *Service) AfterRecall(ctx context.Context, r *Recall) {
	s.tellPartnerOfCancel(ctx, r.pl, r.w, "")
	pl := r.pl
	if in(rules.LedgerCreditedTypes, pl.a.activityType) {
		if err := s.markOwnerYears(ctx, pl.a.responsible, pl.a.plannedDate); err != nil {
			s.logger.Warn("activities: the target ledger was not marked", "activity", pl.a.id, "err", err)
		}
	}
	if r.rowID == 0 {
		return
	}
	if err := s.pricing.Settle(ctx, []int64{r.rowID}, pl.a.id); err != nil {
		s.logger.Warn("activities: the costs to follow were not settled; the sweep takes them",
			"activity", pl.a.id, "row", r.rowID, "err", err)
	}
}

// HoldInTx is a withdrawal's hold (withdrawal_service._hold) inside its
// transaction: further work stopped by the activity's last reason, the
// slot and the money untouched.
func (s *Service) HoldInTx(ctx context.Context, tx pgx.Tx, activityID, kindLabel string, at time.Time) error {
	if _, err := tx.Exec(ctx, `UPDATE activity SET last_reason = $2, updated_at = $3 WHERE id = $1`, activityID,
		"On hold — "+kindLabel, at); err != nil {
		return fmt.Errorf("activities: putting the work on hold: %w", err)
	}
	return nil
}
