package targets

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// "Country priorities are agreed by CD and RVP" (owner, 30 December 2026):
// the Country Director confirms and publishes a year's priorities, and the
// Regional Vice President agrees them first. What the Vice President answered
// is kept on the audit log against the exact figures they read, so a figure
// changed afterwards is asked about again. apps/hr/priority_services.py
// writes and reads the same.
const (
	PrioritiesKind     = "CountryPriorities"
	PrioritiesAgreed   = "hr.country_priorities_agreed"
	PrioritiesReturned = "hr.country_priorities_returned"
)

// Agreement is where a year's country priorities stand with the Vice President.
type Agreement struct {
	// Figures names the milestones and their versions as they are now.
	Figures   string
	Open      int // source figures still to be confirmed
	Published bool
	Action    string // the Vice President's answer to these figures, if any
	By        string
	On        *time.Time
}

// Agreed is whether the Vice President agreed the figures as they stand.
func (a *Agreement) Agreed() bool { return a.Action == PrioritiesAgreed }

// Waits is whether the Vice President has still to answer.
func (a *Agreement) Waits() bool { return !a.Published && a.Open == 0 && a.Action == "" }

type queryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// ReadAgreement is a year's agreement, nil when the country has no priorities
// for that year.
func ReadAgreement(ctx context.Context, db queryRower, fy string) (*Agreement, error) {
	a := &Agreement{}
	err := db.QueryRow(ctx, `WITH now AS (SELECT $1::text || ':' || md5(string_agg(m.id || ':' || m.version, ',' ORDER BY m.id COLLATE "C")) AS figures,
   count(*) FILTER (WHERE m.needs_confirmation AND m.allocation_method <> 'non_scoreable') AS open, bool_and(p.status = 'published') AS published
  FROM hr_priority_milestone m JOIN hr_strategic_priority p ON p.id = m.priority_id
  WHERE p.fy = $1 AND p.level = 'country' AND p.country_id = $2 AND p.cycle_id IS NOT NULL HAVING count(*) > 0)
 SELECT now.figures, now.open, now.published, COALESCE(l.action, ''), COALESCE(u.name, ''), l.created_at FROM now
 LEFT JOIN LATERAL (SELECT action, actor_id, created_at FROM audit_log WHERE subject_kind = $3 AND subject_id = now.figures AND action IN ($4, $5)
  ORDER BY created_at DESC LIMIT 1) l ON true LEFT JOIN "user" u ON u.id = l.actor_id`,
		fy, homecountry.Name, PrioritiesKind, PrioritiesAgreed, PrioritiesReturned).
		Scan(&a.Figures, &a.Open, &a.Published, &a.Action, &a.By, &a.On)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("targets: reading the agreement on the year's priorities: %w", err)
	}
	return a, nil
}
