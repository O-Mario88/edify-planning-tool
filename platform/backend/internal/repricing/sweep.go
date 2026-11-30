package repricing

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pricing"
)

const (
	// sweepSeconds is how long a sweep starts new plans (the existing job's
	// minute), so a country's worth is worked through over a few runs.
	sweepSeconds = time.Minute
	// refusedFor is REFUSED_FOR_SECONDS: a plan the writer refused is not
	// asked again by the sweep for this long (its week has left draft or its
	// money has moved, and that does not change in ten minutes).
	refusedFor = 6 * time.Hour
)

// Sweep is cost_reprice_sweep's re-pricing: the stale plans for a minute,
// soonest first, without asking again a plan this process was refused on in
// the last six hours.
type Sweep struct {
	mu      sync.Mutex
	refused map[string]time.Time
	now     func() time.Time
}

// NewSweep returns a sweep with nothing refused yet.
func NewSweep(now func() time.Time) *Sweep {
	if now == nil {
		now = time.Now
	}
	return &Sweep{refused: map[string]time.Time{}, now: now}
}

// Run re-prices what it can reach in a minute.
func (s *Sweep) Run(ctx context.Context, db pricing.Querier, r Repricer, logger *slog.Logger) (Result, error) {
	ids, err := StalePlanIDs(ctx, db, 0)
	if err != nil {
		return Result{}, err
	}
	now := s.now()
	s.mu.Lock()
	kept, asked := []string{}, []string{}
	for _, id := range ids {
		if at, ok := s.refused[id]; ok && now.Sub(at) < refusedFor {
			kept = append(kept, id)
			continue
		}
		asked = append(asked, id)
	}
	s.mu.Unlock()
	res, err := RepriceStale(ctx, db, r, logger, asked, now.Add(sweepSeconds))
	if err != nil {
		return Result{}, err
	}
	s.mu.Lock()
	for _, id := range res.Kept {
		s.refused[id] = now
	}
	for _, id := range res.Repriced {
		delete(s.refused, id)
	}
	s.mu.Unlock()
	res.Kept = append(kept, res.Kept...)
	return res, nil
}
