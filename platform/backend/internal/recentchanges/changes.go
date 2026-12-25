// Package recentchanges is the Planning page's Recent changes drawer in Go
// with Django absent (undo_views.recent_changes_drawer_view and
// apps.planning.undo.recent_changes): the reader's own partner hand-overs,
// project enrolments and cluster moves from the last week, each with what
// Undo would do or why it no longer can.
//
// schooldesk draws the drawer from this list and undoes what is ticked.
package recentchanges

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// window is UNDO_WINDOW.
const window = 7 * 24 * time.Hour

// Change is one row of the list.
type Change struct {
	Kind, ID                 string
	MadeAt                   time.Time
	Summary, Effect, Blocked string
}

// Querier reads the changes: a pool, or the save that undoes one.
type Querier = schooldirectory.Querier

// Service reads the list.
type Service struct {
	db  Querier
	now func() time.Time
}

// New makes the service.
func New(db Querier, now func() time.Time) *Service { return &Service{db: db, now: now} }

func plural(n int64, unit string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", unit)
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// timesince is django.utils.timesince to two adjacent units, for the ages a
// week's window holds (weeks, days, hours, minutes).
func timesince(d, now time.Time) string {
	seconds := int64(now.Sub(d) / time.Second)
	if seconds < 60 {
		return "0 minutes"
	}
	chunks := []struct {
		size int64
		unit string
	}{{7 * 86400, "week"}, {86400, "day"}, {3600, "hour"}, {60, "minute"}}
	parts := make([]int64, len(chunks))
	for i, c := range chunks {
		parts[i] = seconds / c.size
		seconds -= parts[i] * c.size
	}
	first := 0
	for first < len(parts) && parts[first] == 0 {
		first++
	}
	out := []string{plural(parts[first], chunks[first].unit)}
	if next := first + 1; next < len(parts) && parts[next] != 0 {
		out = append(out, plural(parts[next], chunks[next].unit))
	}
	return strings.Join(out, ", ")
}

// Window is how long a change stays undoable, in days.
const Window = int(window / (24 * time.Hour))

// Recent is the reader's changes in the window, newest first.
func (s *Service) Recent(ctx context.Context, p auth.Principal) ([]Change, error) {
	return s.recent(ctx, p, s.now())
}

// Age is when a change was made, in the list's words.
func (s *Service) Age(c Change) string { return timesince(c.MadeAt, s.now()) + " ago" }

// ActorIDs is undo.actor_ids: every id a change may carry for this person.
func ActorIDs(p auth.Principal) []string {
	ids := []string{}
	for _, id := range []string{p.StaffProfileID, p.UserID} {
		if id != "" && (len(ids) == 0 || ids[0] != id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// recent is undo.recent_changes: partner, project and cluster changes from
// the window, newest first (a stable sort, as Python's is).
func (s *Service) recent(ctx context.Context, p auth.Principal, now time.Time) ([]Change, error) {
	ids := ActorIDs(p)
	if len(ids) == 0 {
		return nil, nil
	}
	since := now.Add(-window)
	partners, err := s.partnerChanges(ctx, ids, since)
	if err != nil {
		return nil, err
	}
	projects, err := s.projectChanges(ctx, ids, since)
	if err != nil {
		return nil, err
	}
	clusters, err := s.clusterChanges(ctx, p, ids, since)
	if err != nil {
		return nil, err
	}
	all := append(append(partners, projects...), clusters...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].MadeAt.After(all[j].MadeAt) })
	return all, nil
}
