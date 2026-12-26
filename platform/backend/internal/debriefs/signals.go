package debriefs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Signals is what the field debriefs a reader may see have raised lately.
type Signals struct {
	Filed, Critical, ActionRequired, Escalated int
	// TopChallenge is the challenge named most, empty when none is.
	TopChallenge      string
	TopChallengeCount int
}

// SignalDays is how far back Signals looks.
const SignalDays = 30

// SignalsOf reads the debriefs of the last SignalDays in p's scope; known is
// false for a reader whose scope Go does not work out.
func SignalsOf(ctx context.Context, db schooldirectory.Querier, p auth.Principal, now time.Time) (s Signals, known bool, err error) {
	sc, err := readScope(ctx, db, p, now)
	if errors.Is(err, errHandOn) {
		return s, false, nil
	}
	if err != nil {
		return s, false, err
	}
	since := day(now.In(zone)).AddDate(0, 0, -SignalDays)
	where := sc.where + " AND d.deleted_at IS NULL AND (d.date AT TIME ZONE '" + homecountry.ZoneName + "')::date >= " + sc.arg(since) + "::date"
	if err := db.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE d.risk_level = 'critical'), count(*) FILTER (WHERE d.status = 'action_required'),
  count(*) FILTER (WHERE d.status = 'escalated') FROM daily_debrief d WHERE `+where, sc.args...).
		Scan(&s.Filed, &s.Critical, &s.ActionRequired, &s.Escalated); err != nil {
		return s, false, fmt.Errorf("debriefs: counting the recent debriefs: %w", err)
	}
	var kind string
	rows, err := db.Query(ctx, `SELECT c.challenge_type, count(*) FROM daily_debrief_challenge c JOIN daily_debrief d ON d.id = c.debrief_id WHERE `+where+
		` GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 1`, sc.args...)
	if err != nil {
		return s, false, fmt.Errorf("debriefs: reading the challenge raised most: %w", err)
	}
	defer rows.Close()
	if rows.Next() {
		if err := rows.Scan(&kind, &s.TopChallengeCount); err != nil {
			return s, false, fmt.Errorf("debriefs: reading the challenge raised most: %w", err)
		}
		s.TopChallenge = challengeLabel(kind)
	}
	return s, true, rows.Err()
}
