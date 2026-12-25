package activities

// A school's closing (apps.schools.lifecycle_service._stop_future_work):
// the cancels it makes, inside the closure's own transaction, so a school
// closes with its future work stopped or not at all.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

const (
	teamReadOnly = "You can see this activity but not change it: a team member's scheduled " +
		"work is edited, rescheduled or cancelled by the person responsible for it."
	closureMoneyStands = "This school has work in a weekly fund request that has already been sent. Have that request returned, then close the school."
)

// ClosureWork is one piece of future work the closure stops.
type ClosureWork struct {
	pl      *cancelPlan
	w       *partnerWork
	rowID   int64
	outcome string
}

// PrepareClosure decides the cancel of one future activity of a school that
// closes, for the person closing it: their own work, or anyone's for a role
// that runs the country's.
func (s *Service) PrepareClosure(ctx context.Context, p auth.Principal, activityID, reason string, origin Origin) (*ClosureWork, error) {
	var a moved
	var delivery, partner, monitor string
	var scheduled *time.Time
	err := s.db.QueryRow(ctx, `
SELECT id, activity_type, status, COALESCE(purpose_type, ''), COALESCE(school_id, ''), COALESCE(responsible_staff_id, ''),
       COALESCE(daily_visit_batch_id, ''), planned_date, scheduled_date, COALESCE(delivery_type, ''),
       COALESCE(assigned_partner_id, ''), COALESCE(monitored_by_staff_id, '')
  FROM activity WHERE id = $1 AND deleted_at IS NULL`, activityID).Scan(&a.id, &a.activityType, &a.status, &a.purpose, &a.schoolID,
		&a.responsible, &a.batchID, &a.plannedDate, &scheduled, &delivery, &partner, &monitor)
	if err != nil {
		return nil, fmt.Errorf("activities: reading the closing school's work: %w", err)
	}
	if scheduled != nil {
		a.scheduled = *scheduled
	}
	if p.ActiveRole == "CountryDirector" && !ownsVisit(p, a.responsible) && !ownsVisit(p, monitor) {
		return nil, &Refusal{Message: teamReadOnly}
	}
	if delivery == "partner" && partner != "" {
		w, err := readPartnerWork(ctx, s.db, a.id, []string{partner})
		if err != nil {
			return nil, err
		}
		if w != nil {
			pl, err := s.partnerCancelChecks(ctx, p, w, PartnerCancelRequest{ActivityID: a.id, Reason: reason}, origin)
			if err != nil {
				return nil, closureRefusal(err)
			}
			return &ClosureWork{pl: pl, w: w}, nil
		}
	}
	pl, err := s.cancelChecks(ctx, p, &a, CancelRequest{ActivityID: a.id, Reason: reason}, origin, s.now())
	if err != nil {
		return nil, closureRefusal(err)
	}
	return &ClosureWork{pl: pl}, nil
}

// closureRefusal words a cancel no Go save makes: money already asked for.
func closureRefusal(err error) error {
	if errors.Is(err, ErrHandOn) {
		return &Refusal{Message: closureMoneyStands}
	}
	return err
}

// StopInTx writes the cancel inside the closure's transaction.
func (s *Service) StopInTx(ctx context.Context, tx pgx.Tx, c *ClosureWork) (err error) {
	if err := s.cancelInTx(ctx, tx, c.pl); err != nil {
		return closureRefusal(err)
	}
	if c.w != nil {
		if c.outcome, err = s.undoHandOverScheduling(ctx, tx, c.pl, c.w); err != nil {
			return closureRefusal(err)
		}
	}
	c.rowID, err = keepCancelCosts(ctx, tx, c.pl)
	return err
}

// AfterStop is what follows the closure's commit: the partner told, the
// ledger marked and the money settled. The closure writes its own audit row.
func (s *Service) AfterStop(ctx context.Context, c *ClosureWork) {
	if c.w != nil {
		s.tellPartnerOfCancel(ctx, c.pl, c.w, c.outcome)
	}
	if in(rules.LedgerCreditedTypes, c.pl.a.activityType) {
		if err := s.markOwnerYears(ctx, c.pl.a.responsible, c.pl.a.plannedDate); err != nil {
			s.logger.Warn("activities: the target ledger was not marked", "activity", c.pl.a.id, "err", err)
		}
	}
	if c.rowID == 0 {
		return
	}
	if err := s.pricing.Settle(ctx, []int64{c.rowID}, c.pl.a.id); err != nil {
		s.logger.Warn("activities: the costs to follow were not settled; the sweep takes them", "activity", c.pl.a.id, "err", err)
	}
}

// RepriceSession prices a session again after its invitations changed, best
// effort as the existing one is.
func (s *Service) RepriceSession(ctx context.Context, activityID string) {
	pricer, ok := s.pricing.(interface {
		Reprice(ctx context.Context, id string) (RepriceResult, error)
	})
	if !ok {
		return
	}
	if _, err := pricer.Reprice(ctx, activityID); err != nil {
		s.logger.Warn("activities: the session was not priced again", "activity", activityID, "err", err)
	}
}

// RepriceDay prices a day's visits again, best effort: the split its money
// was planned on went stale while its week was locked.
func (s *Service) RepriceDay(ctx context.Context, batchID string) {
	var visit string
	err := s.db.QueryRow(ctx, `SELECT id FROM activity WHERE daily_visit_batch_id = $1 AND deleted_at IS NULL
  AND NOT (status = ANY (gateway_day_money.not_fundable())) ORDER BY id LIMIT 1`, batchID).Scan(&visit)
	if err != nil {
		s.logger.Warn("activities: the day was not priced again", "day", batchID, "err", err)
		return
	}
	s.RepriceSession(ctx, visit)
}
