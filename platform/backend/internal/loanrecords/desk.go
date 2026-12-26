// Package loanrecords is the Loans page's saves
// (apps.business_transformation.services and loan_tracking): a lending
// partner's loan record and repayment snapshot, Business Transformation's
// Salesforce confirmation, Impact Assessment's validation and the follow-up
// of a school's application, with the drawers they open from. Each save
// commits with its status history, audit row and notices, or not at all.
// The governed ledger (disbursements, repayments) is internal/loans'; nothing
// here posts to it.
package loanrecords

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/audit"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pydecimal"
)

// LoansPath is the page the saves belong to.
const LoansPath = "/loans"

const (
	permLoanWrite      = "businessTransformation.loan.write"
	permRepaymentWrite = "businessTransformation.repayment.write"
	permConfirm        = "businessTransformation.salesforce.confirm"
	permValidate       = "businessTransformation.ia.validate"

	roleOfficer   = "MfiLoanOfficer"
	roleBTO       = "BusinessTransformationOfficer"
	roleCD        = "CountryDirector"
	roleIA        = "ImpactAssessment"
	statusDefault = "defaulted"
)

// Refused is a save the existing application refuses, in its words. Nothing
// was written.
type Refused struct{ Message string }

func (r *Refused) Error() string { return r.Message }

func refuse(format string, args ...any) error { return &Refused{Message: fmt.Sprintf(format, args...)} }

// Desk makes the saves.
type Desk struct {
	DB     *pgxpool.Pool
	Push   activities.NoticePush
	Logger *slog.Logger
	Now    func() time.Time
	// SalesforceSync is SALESFORCE_SYNC_ENABLED: a confirmed loan's
	// reference is checked against Salesforce.
	SalesforceSync bool
}

// save is one save in progress.
type save struct {
	Desk
	tx     pgx.Tx
	p      auth.Principal
	origin activities.Origin
	now    time.Time
}

func (d Desk) run(ctx context.Context, p auth.Principal, origin activities.Origin, work func(*save) error) error {
	tx, err := d.DB.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return fmt.Errorf("loanrecords: opening the save: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := work(&save{Desk: d, tx: tx, p: p, origin: origin, now: d.Now().UTC().Truncate(time.Microsecond)}); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("loanrecords: committing the save: %w", err)
	}
	return nil
}

func (s *save) today() time.Time {
	l := s.now.In(btportfolio.Zone())
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
}

// history is _record_status_change.
func (s *save) history(ctx context.Context, loan, dimension, before, after, reason string) error {
	if before == after {
		return nil
	}
	if _, err := s.tx.Exec(ctx, `INSERT INTO bt_loan_status_history (id, created_at, updated_at, loan_id, dimension, previous_value,
  new_value, reason, changed_by, effective_at) VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8, $2)`,
		cuid.New(), s.now, loan, dimension, before, after, reason, s.p.UserID); err != nil {
		return fmt.Errorf("loanrecords: recording the status change: %w", err)
	}
	return nil
}

// auditLoan is _audit_loan_event.
func (s *save) auditLoan(ctx context.Context, action, loan string, payload map[string]any) error {
	cover, err := audit.CoverageStamp(ctx, s.tx, s.p.UserID, s.now)
	if err != nil {
		return err
	}
	role := s.p.ActiveRole
	if _, err := audit.Append(ctx, s.tx, audit.Entry{Action: action, SubjectKind: audit.Text("MfiLoan"), SubjectID: audit.Text(loan),
		ActorID: audit.Text(s.p.UserID), ActorRole: &role, Success: true, Payload: audit.WithStamps(payload, cover),
		IPAddress: audit.Text(s.origin.IP), UserAgent: audit.Text(s.origin.UserAgent), CorrelationID: audit.Text(s.origin.CorrelationID)},
		s.now); err != nil {
		return fmt.Errorf("loanrecords: auditing %s: %w", action, err)
	}
	return nil
}

// route is NotificationLinkResolver.resolve for the loan events.
func route(role string) (string, string) {
	if strings.EqualFold(role, "Program Lead") {
		return "/schools", "Open School Support"
	}
	return "/business-transformation", "Open " + homecountry.Name + " Portfolio"
}

// tell sends the notice to the active accounts working in roles and, with
// mfi, to that lending partner's members.
func (s *save) tell(ctx context.Context, loan, mfi string, roles []string, n activities.Notice) error {
	rows, err := s.tx.Query(ctx, `SELECT id, COALESCE(active_role, '') FROM "user" u WHERE u.is_active AND u.deleted_at IS NULL
  AND (u.active_role = ANY($1) OR ($2 <> '' AND u.id IN (SELECT user_id FROM bt_mfi_membership WHERE mfi_id = $2 AND active)))
ORDER BY u.created_at DESC`, roles, mfi)
	if err != nil {
		return fmt.Errorf("loanrecords: reading who is told: %w", err)
	}
	to, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (activities.NoticeTo, error) {
		var x activities.NoticeTo
		var role string
		err := r.Scan(&x.UserID, &role)
		x.Route, x.Label = route(role)
		return x, err
	})
	if err != nil {
		return fmt.Errorf("loanrecords: reading who is told: %w", err)
	}
	n.Category, n.ContextType = "business_transformation", "MfiLoan"
	_, err = activities.NotifyInTxFrom(ctx, s.tx, s.Push, s.Logger, s.now, loan, s.origin, n, to)
	return err
}

// settle is resolve_condition: the event's live notices are closed.
func (s *save) settle(ctx context.Context, event, kind, id string) error {
	if _, err := s.tx.Exec(ctx, `SELECT gateway_notifications.resolve_condition($1, $2, $3, $4)`, event, kind, id, s.now); err != nil {
		return fmt.Errorf("loanrecords: closing the %s notices: %w", event, err)
	}
	return nil
}

func (s *save) enqueueReconciliation(ctx context.Context, loan string) error {
	if !s.SalesforceSync {
		return nil
	}
	payload, err := json.Marshal(map[string]string{"loanId": loan})
	if err != nil {
		return fmt.Errorf("loanrecords: encoding the reconciliation: %w", err)
	}
	if _, err := s.tx.Exec(ctx, `SELECT gateway_pl_review.enqueue_event($1, 'integrations.salesforce.school_loan', $2::jsonb, $3, $4)`,
		cuid.New(), string(payload), "sf:school-loan:"+loan, s.now); err != nil {
		return fmt.Errorf("loanrecords: queueing the reconciliation: %w", err)
	}
	return nil
}

// memberOf is _assert_mfi_scope.
func (s *save) memberOf(ctx context.Context, mfi string) error {
	ids, err := btportfolio.MfiIDs(ctx, s.tx, s.p.UserID)
	if err != nil {
		return err
	}
	if !slices.Contains(ids, mfi) {
		return refuse("MFI record not found in your portfolio.")
	}
	return nil
}

// ownLoan is _loan_officer_scope for one loan: an officer's own records
// only; anyone else's role passes.
func (s *save) ownLoan(ctx context.Context, loan string) error {
	if s.p.ActiveRole != roleOfficer {
		return nil
	}
	var mine bool
	if err := s.tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM bt_mfi_loan l WHERE l.id = $1 AND (l.registered_by = $2
  OR l.assigned_officer_reference IN (SELECT officer_reference FROM bt_mfi_membership
    WHERE user_id = $2 AND role = 'loan_officer' AND active AND officer_reference <> '')))`, loan, s.p.UserID).Scan(&mine); err != nil {
		return fmt.Errorf("loanrecords: reading the officer's portfolio: %w", err)
	}
	if !mine {
		return refuse("Loan record not found in your assigned portfolio.")
	}
	return nil
}

func violates(err error, constraint string) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505" && (constraint == "" || pg.ConstraintName == constraint)
}

// ── the forms' values ───────────────────────────────────────────────────────

type values map[string]string

func (v values) text(name string) string { return strings.TrimSpace(v[name]) }

var decimalText = regexp.MustCompile(`^[+-]?([0-9]+\.?[0-9]*|\.[0-9]+)$`)

// money is _decimal and _nonnegative_decimal: nil for an empty value that is
// not required. An amount has at most the column's 16 digits and 2 places.
func (v values) money(name, label string, required, zero bool) (*pydecimal.Decimal, error) {
	raw := v.text(name)
	if raw == "" {
		if required {
			return nil, refuse("%s is required.", label)
		}
		return nil, nil
	}
	if !decimalText.MatchString(raw) {
		return nil, refuse("%s must be numeric.", label)
	}
	d, err := pydecimal.Parse(strings.TrimPrefix(raw, "+"))
	if err != nil {
		return nil, refuse("%s must be numeric.", label)
	}
	switch {
	case !zero && d.Sign() <= 0:
		return nil, refuse("%s must be greater than zero.", label)
	case d.Sign() < 0:
		return nil, refuse("%s cannot be negative.", label)
	}
	d = d.Quantize(-2)
	if len(d.String()) > len("9999999999999999.99") {
		return nil, refuse("%s is too large.", label)
	}
	if !zero && d.Sign() == 0 {
		return nil, refuse("%s must be greater than zero.", label)
	}
	return &d, nil
}

// numeric is an amount as the database takes it.
func numeric(d *pydecimal.Decimal) any {
	if d == nil {
		return nil
	}
	return d.String()
}

// day is _date.
func (v values) day(name, label string, required bool) (*time.Time, error) {
	raw := v.text(name)
	if raw == "" {
		if required {
			return nil, refuse("%s is required.", label)
		}
		return nil, nil
	}
	d, err := time.Parse("2006-1-2", raw)
	if err != nil {
		return nil, refuse("%s must be a valid date.", label)
	}
	return &d, nil
}

// moment is _datetime: a time without a zone is Kampala's.
func (v values) moment(name, label string) (*time.Time, error) {
	raw := v.text(name)
	if raw == "" {
		return nil, nil
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999", "2006-01-02T15:04", "2006-01-02 15:04:05.999999", "2006-01-02 15:04", time.DateOnly} {
		if t, err := time.ParseInLocation(layout, raw, btportfolio.Zone()); err == nil {
			return &t, nil
		}
	}
	return nil, refuse("%s must be a valid date and time.", label)
}

func (v values) whole(name, label string) (*int, error) {
	raw := v.text(name)
	if raw == "" {
		return nil, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return nil, refuse("%s must be a whole number.", label)
	}
	return &n, nil
}

// limited is a value no longer than its column.
func (v values) limited(name, label string, most int) (string, error) {
	x := v.text(name)
	if len([]rune(x)) > most {
		return "", refuse("%s can be at most %d characters.", label, most)
	}
	return x, nil
}

func known(choices [][2]string, value string) bool {
	return slices.ContainsFunc(choices, func(c [2]string) bool { return c[0] == value })
}
