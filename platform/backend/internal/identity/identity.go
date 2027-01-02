// Package identity reads accounts from the existing `user` and
// `staff_profile` tables and serves IdentityService.
package identity

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	identityv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/identity/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/acting"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/apierr"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
)

// Querier is the read the store needs; *pgxpool.Pool satisfies it.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Store loads accounts. It never writes.
type Store struct {
	db  Querier
	now func() time.Time
}

// NewStore returns a Store reading through db.
func NewStore(db Querier) *Store {
	return &Store{db: db, now: time.Now}
}

// The account must be active and not soft-deleted, exactly as the existing
// JWT authentication requires. A soft-deleted staff profile is treated as no
// profile.
//
// The acting appointment is the one active today ($2, the platform's day)
// that still stands on the people it names (apps.acting.services
// .still_valid): the appointee holds the role it was made from and is not an
// Admin; the seat and its leader are live and the leader still holds the
// appointing role; a country seat has a country. The appointee must still work
// in the seat's country: an appointment is for the country it was made in, so
// it lapses for a person who has moved to another. Its labels come from the
// policy (acting.ByKey), so an entry the policy no longer has grants nothing.
const loadAccountSQL = `
SELECT u.id,
       u.email,
       u.name,
       u.roles,
       u.active_role,
       u.status,
       u.must_change_password,
       COALESCE(sp.id, ''),
       COALESCE(a.id, ''),
       COALESCE(a.role_key, ''),
       COALESCE(a.start_date, DATE '0001-01-01'),
       COALESCE(a.seat_id, ''),
       COALESCE(a.seat_name, ''),
       COALESCE(a.country, ''),
       COALESCE(a.in_capacity, false),
       COALESCE(a.seat_user_id, ''),
       COALESCE(a.end_date, DATE '0001-01-01'),
       COALESCE(a.appointed_by_id, ''),
       COALESCE(a.appointed_by_name, ''),
       COALESCE(btrim(sp.country), '')
FROM "user" u
LEFT JOIN staff_profile sp ON sp.user_id = u.id AND sp.deleted_at IS NULL
LEFT JOIN LATERAL (
  SELECT x.id, x.role_key, x.start_date, x.end_date, x.seat_id, x.in_capacity,
         lu.id AS seat_user_id, lu.name AS seat_name, btrim(seat.country) AS country,
         x.appointed_by_id, (SELECT ab.name FROM "user" ab WHERE ab.id = x.appointed_by_id) AS appointed_by_name
  FROM acting_assignment x
  JOIN staff_profile seat ON seat.id = x.seat_id AND seat.deleted_at IS NULL
  JOIN "user" lu ON lu.id = seat.user_id AND lu.deleted_at IS NULL AND lu.is_active
  WHERE x.appointee_id = u.id
    AND x.cancelled_at IS NULL
    AND x.start_date <= $2::date
    AND x.end_date >= $2::date
    AND x.appointee_role = ANY(u.roles)
    AND NOT ('Admin' = ANY(u.roles))
    AND (lu.active_role = x.appointed_by_role OR x.appointed_by_role = ANY(lu.roles))
    AND (x.scope_type <> 'country' OR btrim(seat.country) <> '')
    AND lower(btrim(COALESCE(seat.country, ''))) = lower(btrim(COALESCE(sp.country, '')))
  ORDER BY x.start_date DESC
  LIMIT 1
) a ON true
WHERE u.id = $1
  AND u.is_active
  AND u.deleted_at IS NULL`

// LoadAccount implements auth.AccountLoader.
func (s *Store) LoadAccount(ctx context.Context, userID string) (auth.Account, error) {
	var (
		account auth.Account
		row     struct {
			id, key, seatID, seatName, country string
			profileCountry                     string
			start, end                         time.Time
			inCapacity                         bool
			seatUser, byID, byName             string
		}
	)
	today := acting.Today(s.now()).Format("2006-01-02")
	err := s.db.QueryRow(ctx, loadAccountSQL, userID, today).Scan(
		&account.UserID,
		&account.Email,
		&account.Name,
		&account.Roles,
		&account.ActiveRole,
		&account.Status,
		&account.MustChangePassword,
		&account.StaffProfileID,
		&row.id, &row.key, &row.start, &row.seatID, &row.seatName, &row.country, &row.inCapacity,
		&row.seatUser, &row.end, &row.byID, &row.byName,
		&row.profileCountry,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.Account{}, auth.ErrAccountNotFound
	}
	if err != nil {
		return auth.Account{}, fmt.Errorf("identity: loading account: %w", err)
	}
	if entry, ok := acting.ByKey(row.key); ok && row.id != "" {
		account.Acting = &auth.ActingAppointment{
			AppointmentID: row.id, RoleKey: entry.Key, ActingRole: entry.ActingRole, AppointeeRole: entry.AppointeeRole,
			Label: entry.Label, ShortLabel: entry.ShortLabel, MonthLabel: row.start.Format("January 2006"),
			SeatStaffID: row.seatID, SeatName: row.seatName, ScopeType: entry.ScopeType, Country: row.country,
			InCapacity: row.inCapacity, SeatUserID: row.seatUser,
			StartDate: row.start.Format("2006-01-02"), EndDate: row.end.Format("2006-01-02"),
			AppointedByID: row.byID, AppointedByName: row.byName,
		}
	}
	// Edify Global (docs/migration/80, §12): the country the request is made
	// in, and the roles the account holds there where they come from the
	// registry. auth.Authenticate applies them.
	if account.Country, err = country.Working(ctx, s.db, account.UserID, row.profileCountry); err != nil {
		return auth.Account{}, fmt.Errorf("identity: %w", err)
	}
	return account, nil
}

// Service implements edify.identity.v1.IdentityService.
type Service struct{}

// NewService returns the identity service.
func NewService() *Service {
	return &Service{}
}

// GetSession returns the authenticated caller.
func (s *Service) GetSession(
	ctx context.Context, _ *connect.Request[identityv1.GetSessionRequest],
) (*connect.Response[identityv1.GetSessionResponse], error) {
	principal, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, apierr.New(ctx, connect.CodeUnauthenticated, apierr.ReasonAuthMissing, "Sign in to continue.")
	}
	return connect.NewResponse(&identityv1.GetSessionResponse{
		Session: &identityv1.Session{
			UserId:             principal.UserID,
			Email:              principal.Email,
			Name:               principal.Name,
			Roles:              principal.Roles,
			ActiveRole:         principal.ActiveRole,
			StaffProfileId:     principal.StaffProfileID,
			MustChangePassword: principal.MustChangePassword,
			Acting:             acting.CapacityOf(principal.Acting),
		},
	}), nil
}
