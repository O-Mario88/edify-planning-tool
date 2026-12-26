// Package programroom is how many schools a partner may hold in an EdTech
// program in a year (docs/migration/195-edtech-partner-work.md). Every way of
// handing a school to a partner asks it, inside its own transaction, so that
// a full partner stops them all. It reads the edtech schema and nothing else
// of that package, which depends on the packages that call this one.
package programroom

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// Querier reads.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// NotHeld are the states of an activity that no longer stands, as the
// regional figures leave it out (regional.NotInPlanStatuses).
var NotHeld = []string{"cancelled", "deferred", "not_planned", "rejected"}

// fyOf is the fiscal year of a moment, which starts in October.
var fyOf = `to_char((h.created_at AT TIME ZONE '` + homecountry.ZoneName + `') + interval '3 months', 'YYYY')`

// Held are the hand-overs that take a partner's place: one line for each,
// so a school with two counts once when its lines are put together. It takes
// the projects ($1) and the states above ($2).
var Held = `SELECT h.id, h.project_id, h.partner_id, h.school_id, COALESCE(x.fy, ` + fyOf + `) AS fy,
  COALESCE(x.quarter, extract(quarter FROM (h.created_at AT TIME ZONE '` + homecountry.ZoneName + `') + interval '3 months')::int) AS quarter, h.scheduled_activity_id, a.status AS activity_status
 FROM partner_assignment h LEFT JOIN edtech.assignment x ON x.assignment_id = h.id LEFT JOIN activity a ON a.id = h.scheduled_activity_id
 WHERE h.project_id = ANY($1) AND h.school_id IS NOT NULL AND h.status NOT IN ('returned_to_staff', 'returned', 'cancelled')
  AND (a.id IS NULL OR a.deleted_at IS NULL AND NOT a.status = ANY($2::text[]))`

// Room is a partner's room in a program for a year.
type Room struct {
	// Most is nil where no limit was set, which stops nothing.
	Most *int
	// Held are the schools the partner has already.
	Held []string
}

// Takes is whether these schools fit; more is how many places they need.
func (r Room) Takes(schools []string) (ok bool, more int) {
	news := map[string]bool{}
	for _, s := range schools {
		if !slices.Contains(r.Held, s) {
			news[s] = true
		}
	}
	return r.Most == nil || len(news) == 0 || len(r.Held)+len(news) <= *r.Most, len(news)
}

// Of reads the room. A limit stands until a later year has its own.
func Of(ctx context.Context, q Querier, project, partner, fy string) (Room, error) {
	var r Room
	if err := q.QueryRow(ctx, `SELECT (SELECT most FROM edtech.partner_limit WHERE project_id = $3 AND partner_id = $4 AND fy <= $5 ORDER BY fy DESC LIMIT 1),
 ARRAY(SELECT DISTINCT k.school_id::text FROM (`+Held+`) k WHERE k.partner_id = $4 AND k.fy = $5)`, []string{project}, NotHeld, project, partner, fy).Scan(&r.Most, &r.Held); err != nil {
		return r, fmt.Errorf("programroom: reading the partner's room: %w", err)
	}
	return r, nil
}

// FullMessage says that a partner takes no more.
const FullMessage = "%s is full in %s for FY%s: %d of %d schools. The Project Coordinator can raise the limit on the EdTech Programs page, with a reason, or choose another partner."

// Check keeps the program to this transaction and says why the partner
// cannot take the school, or nothing. A project that is no EdTech program
// has no such limit. Ask it before the school is locked: a program is always
// locked first. before is the hand-over it takes the place of, whose year it
// keeps; empty for new work.
func Check(ctx context.Context, tx Querier, project, partner, partnerName, school, before string, now time.Time) (string, error) {
	if project == "" || school == "" {
		return "", nil
	}
	var name string
	err := tx.QueryRow(ctx, `SELECT j.name FROM edtech.program g JOIN project j ON j.id = g.project_id WHERE g.project_id = $1 AND g.ended_at IS NULL FOR UPDATE OF g`, project).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("programroom: keeping the program: %w", err)
	}
	var fy string
	if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT fy FROM edtech.assignment WHERE assignment_id = $1), $2)`, before, Year(now)).Scan(&fy); err != nil {
		return "", fmt.Errorf("programroom: reading the hand-over's year: %w", err)
	}
	r, err := Of(ctx, tx, project, partner, fy)
	if err != nil {
		return "", err
	}
	if ok, _ := r.Takes([]string{school}); !ok {
		return fmt.Sprintf(FullMessage, partnerName, name, fy, len(r.Held), *r.Most), nil
	}
	return "", nil
}

// Year is the fiscal year of a moment, as the hand-overs' own.
func Year(now time.Time) string {
	return now.In(homecountry.Zone()).AddDate(0, 3, 0).Format("2006")
}

// Online is whether the hand-over's training is given online, which is free.
func Online(ctx context.Context, q Querier, assignment string) (bool, error) {
	var online bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM edtech.assignment WHERE assignment_id = $1 AND online)`, assignment).Scan(&online); err != nil {
		return false, fmt.Errorf("programroom: reading how the work is given: %w", err)
	}
	return online, nil
}
