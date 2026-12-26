// Package installation keeps a copy of Edify on its own country's database
// (owner, 2026-12-26: one database per country, each country running its own
// copy). A country's database is sealed to it when it is made
// (internal/countrybuild): country_registry.installation holds the country
// and its settings. Every process that opens a database checks the seal
// before it serves or writes anything, and stops when they disagree.
package installation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// ErrWrongDatabase is returned when a copy and the database it opened are
// not the same country's. The process must stop.
var ErrWrongDatabase = errors.New("installation: this copy and its database are not the same country's")

// Querier is what the check reads through.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Sealed is the country the database is sealed to; ok is false for the
// existing database, which has no seal.
func Sealed(ctx context.Context, q Querier) (s homecountry.Settings, ok bool, err error) {
	var exists bool
	if err := q.QueryRow(ctx, `SELECT to_regclass('country_registry.installation') IS NOT NULL`).Scan(&exists); err != nil {
		return s, false, fmt.Errorf("installation: looking for the seal: %w", err)
	}
	if !exists {
		return s, false, nil
	}
	var raw []byte
	err = q.QueryRow(ctx, `SELECT settings FROM country_registry.installation`).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, false, nil
	}
	if err != nil {
		return s, false, fmt.Errorf("installation: reading the seal: %w", err)
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, false, fmt.Errorf("installation: the seal is unreadable: %w", err)
	}
	return s, true, nil
}

// Verify stops a copy that opened another country's database: a copy told
// its country opens only a database sealed to it with the same settings, and
// a copy told none (Uganda's) only a database with no seal.
func Verify(ctx context.Context, q Querier) error {
	if err := homecountry.Err(); err != nil {
		return err
	}
	sealed, ok, err := Sealed(ctx, q)
	if err != nil {
		return err
	}
	return compare(homecountry.Set(), homecountry.Current(), sealed, ok)
}

func compare(told bool, copyOf, sealed homecountry.Settings, isSealed bool) error {
	switch {
	case !told && !isSealed:
		return nil
	case !told:
		return fmt.Errorf("%w: the database is %s's and this copy was told no country (%s)", ErrWrongDatabase, sealed.Name, homecountry.Env)
	case !isSealed:
		return fmt.Errorf("%w: this copy is %s's and the database is not sealed to any country", ErrWrongDatabase, copyOf.Name)
	case copyOf.Code != sealed.Code:
		return fmt.Errorf("%w: this copy is %s's and the database is %s's", ErrWrongDatabase, copyOf.Name, sealed.Name)
	case !reflect.DeepEqual(copyOf, sealed):
		return fmt.Errorf("%w: %s's settings differ between this copy and its database", ErrWrongDatabase, sealed.Name)
	}
	return nil
}

// Matches says whether the database is sealed to want, with the same
// settings: what the country setup checks before it uses one already made.
func Matches(ctx context.Context, q Querier, want homecountry.Settings) error {
	sealed, ok, err := Sealed(ctx, q)
	if err != nil {
		return err
	}
	return compare(true, want, sealed, ok)
}
