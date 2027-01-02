package regional

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

// Fair and Low are the shares under which a country's state is Attention and
// At risk, on every regional page.
const Fair, Low = 80.0, 50.0

// Bands are how a region rates an achievement (the owner, 30 December 2026).
type Bands struct {
	// MetSome is where Met Some Targets begins. Above Far is Far Exceeded: more
	// than 30% over what was expected (the owner, 31 December 2026).
	MetSome, Far float64
	// Credit is the most one priority counts towards a total. What was
	// achieved always shows whole; the limit is only on the total, so that one
	// priority far ahead does not hide another far behind.
	Credit float64
}

// UsualBands are used until the region sets its own.
var UsualBands = Bands{MetSome: 90, Far: 130, Credit: 100}

// ReadBands are a region's.
func ReadBands(ctx context.Context, q orgstructure.Querier, regionID string) (Bands, error) {
	b := UsualBands
	err := q.QueryRow(ctx, `SELECT met_some::float8, far::float8, credit::float8 FROM org_structure.rating_band WHERE region_id::text = $1`, regionID).Scan(&b.MetSome, &b.Far, &b.Credit)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return b, fmt.Errorf("regional: reading the rating bands: %w", err)
	}
	return b, nil
}

// Rate is an achievement in the region's words.
func (b Bands) Rate(pct *float64) (label, tone string) {
	if pct == nil {
		return "Not measured", "neutral"
	}
	switch v := math.Round(*pct*100) / 100; {
	case v < b.MetSome:
		return "Not Met", "danger"
	case v < 100:
		return "Met Some Targets", "warning"
	case v == 100:
		return "Met Target", "success"
	case v <= b.Far:
		return "Exceeded", "success"
	}
	return "Far Exceeded", "info"
}

// Words say the bands under a table that uses them.
func (b Bands) Words() string {
	return fmt.Sprintf("Rated against what should be done by today: under %s Not Met, up to 99.99%% Met Some Targets, 100%% Met Target, above it Exceeded, above %s Far Exceeded. One priority counts at most %s towards a total.",
		percent(&b.MetSome), percent(&b.Far), percent(&b.Credit))
}

// against is an achievement against what should be done by now.
func against(pct, expected *float64) *float64 {
	if pct == nil || expected == nil || *expected <= 0 {
		return nil
	}
	return ptr(*pct / *expected * 100)
}

// GoalState is one regional priority: what was achieved of the year's
// target, and what should be by today.
type GoalState struct {
	Goal
	Measured measure
	Standing
	Expected           *float64
	Reported, Waiting  float64
	Given              float64
	Holders            []Share
	Milestones, Missed int
}

// Against is its achievement against today's part of the target.
func (g GoalState) Against() *float64 { return against(g.Pct, g.Expected) }

// Forecast is where it ends the year at the pace so far; nil in the first
// weeks, when a pace says nothing, and for a level, which has none.
func (g GoalState) Forecast(today time.Time) *float64 {
	past := gone(g.FY, 0, today)
	if g.Pct == nil || past < early || g.Measured.Rate {
		return nil
	}
	return ptr(*g.Pct / past)
}

// early is the part of a year in which no pace is read yet: seven weeks.
const early = 0.13

// How an achievement is known.
func (g GoalState) known() (label, tone string) {
	switch {
	case g.Measured.read != nil:
		return "Counted by the platform", "info"
	case g.Waiting > 0:
		return "Evidence to accept", "warning"
	case g.Reported > 0:
		return "Accepted by the RVP", "success"
	}
	return "Reported with evidence", "neutral"
}

// goalStates are a region's priorities this year.
func (v *view) goalStates() ([]GoalState, error) {
	goals, err := readGoals(v.ctx, v.s.db, v.region.ID, v.fy)
	if err != nil {
		return nil, err
	}
	shares, err := readShares(v.ctx, v.s.db, v.region.ID, v.fy)
	if err != nil {
		return nil, err
	}
	out := []GoalState{}
	for _, g := range goals {
		x := GoalState{Goal: g}
		x.Measured, _ = measureOf(g.Measure)
		for _, h := range shares {
			if h.GoalID == g.ID {
				x.Given, x.Reported, x.Waiting = x.Given+h.Target, x.Reported+h.Reported, x.Waiting+h.Waiting
				x.Holders = append(x.Holders, h)
			}
		}
		if x.Standing, err = v.s.stand(v.ctx, x.Measured, v.region.Countries, x.Reported, g.Target, v.fy, v.today); err != nil {
			return nil, err
		}
		each := g.Target / 4
		if due := (Share{Q1: each, Q2: each, Q3: each, Q4: each, Target: g.Target}).expected(x.Measured.Rate, v.fy, v.today); g.Target > 0 {
			x.Expected = ptr(due / g.Target * 100)
		}
		out = append(out, x)
	}
	return out, nil
}

// achieved is the priorities' average achievement of the year's targets, and
// what it should be by today.
func achieved(list []GoalState, b Bands) (pct, expected *float64, onCourse, measured int) {
	sum, due := 0.0, 0.0
	for _, g := range list {
		if g.Pct == nil || g.Expected == nil {
			continue
		}
		measured++
		sum += math.Min(*g.Pct, b.Credit)
		due += *g.Expected
		if a := g.Against(); a != nil && *a >= b.MetSome {
			onCourse++
		}
	}
	if measured == 0 {
		return nil, nil, 0, 0
	}
	return ptr(sum / float64(measured)), ptr(due / float64(measured)), onCourse, measured
}
