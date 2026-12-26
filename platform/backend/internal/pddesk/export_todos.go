package pddesk

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Asked is a course request waiting on somebody.
type Asked struct {
	ID, Status, Course, Staff string
	Updated                   time.Time
}

// reads is a database a page only reads, as the desk's calls take it.
type reads struct{ schooldirectory.Querier }

func (reads) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("pddesk: a page's read may not write")
}

// Reviewing are the requests whose present step p decides, by the rule their
// buttons use (reviews): nobody's own.
func Reviewing(ctx context.Context, db schooldirectory.Querier, p auth.Principal, now time.Time) ([]Asked, error) {
	rows, err := db.Query(ctx, `SELECT id, status, staff_id, COALESCE(country, ''), COALESCE(course_name, ''), COALESCE(staff_name, ''), updated_at
FROM pd_request WHERE staff_id <> $1 AND status = ANY($2) ORDER BY created_at, id`, p.StaffProfileID,
		[]string{toSupervisor, toHR, exception, toDirector, pendingFunding, accountabilityIn, awaitingSignOff})
	if err != nil {
		return nil, fmt.Errorf("pddesk: reading the requests waiting: %w", err)
	}
	type waiting struct {
		Asked
		staff, country string
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (waiting, error) {
		var w waiting
		return w, row.Scan(&w.ID, &w.Status, &w.staff, &w.country, &w.Course, &w.Staff, &w.Updated)
	})
	if err != nil {
		return nil, fmt.Errorf("pddesk: reading the requests waiting: %w", err)
	}
	c := &desk.Call{Context: ctx, Person: p, Now: now, Q: reads{db}}
	var out []Asked
	// Who may review turns on the stage and whose request it is, so each such
	// pair is asked once however many requests wait at it.
	answered := map[[3]string]bool{}
	for _, w := range all {
		pair := [3]string{w.Status, w.staff, w.country}
		may, known := answered[pair]
		if !known {
			if may, err = (&request{ID: w.ID, Status: w.Status, Staff: w.staff, Country: w.country}).reviews(c); err != nil {
				return nil, err
			}
			answered[pair] = may
		}
		if may {
			out = append(out, w.Asked)
		}
	}
	return out, nil
}
