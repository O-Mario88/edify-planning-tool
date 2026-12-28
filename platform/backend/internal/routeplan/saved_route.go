package routeplan

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// A saved route reopened as it was saved. The visiting order is the field
// day's (field_day.school_ids): every save writes it, from the web or the
// phone, and starting the day fixes it. How the route was set up (start, end,
// hours, visit length, vehicle, what was left out) is the route plan's.

// Why a school the reader has planned is not on their saved route.
const (
	leftByChoice = "left_out"              // taken off the route before it was saved
	leftForHours = "exceeds_working_hours" // did not fit the working day when saved
	leftNoRoad   = "road_access_unverified"
	leftGPSAdded = "gps_added"           // had no usable point when saved, has one now
	leftSince    = "planned_since_saved" // planned after the route was saved
)

// leftOut is a planned school a saved route goes without, and why.
type leftOut struct {
	SchoolID   string `json:"school_id"`
	ReasonCode string `json:"reason_code"`
}

// routeSettings is what a saved route was worked out with and has no column
// of its own; it is kept in route_plan.routing_metadata.
type routeSettings struct {
	WorkStart    string    `json:"work_start"`
	WorkEnd      string    `json:"work_end"`
	VisitMinutes int       `json:"visit_minutes"`
	Locked       []string  `json:"locked_school_ids"`
	LeftOut      []leftOut `json:"left_out"`
}

// readSettings is the settings a route was saved with, nil for a route saved
// before they were kept.
func readSettings(raw []byte) *routeSettings {
	var st routeSettings
	if json.Unmarshal(raw, &st) != nil || st.WorkStart == "" {
		return nil
	}
	return &st
}

// settingsOf is what to keep of a save. A planned school that is not a stop
// is kept as left out when the person's page knew of it (known) or when it
// has no usable point; any other was planned meanwhile, and stays news.
func settingsOf(req saveRouteHTTPRequest, planned []school) routeSettings {
	start := parseHHMM(req.WorkStart, startMinutes())
	end := parseHHMM(req.WorkEnd, workEndMinutes(start))
	st := routeSettings{WorkStart: clock(start), WorkEnd: clock(end), VisitMinutes: req.VisitLength, Locked: []string{}, LeftOut: []leftOut{}}
	if st.VisitMinutes <= 0 {
		st.VisitMinutes = Rules.Day.VisitMinutes
	}
	stops, known := map[string]bool{}, map[string]string{}
	for _, x := range req.Stops {
		stops[x.SchoolID] = true
	}
	for _, x := range req.LeftOut {
		known[x.SchoolID] = x.ReasonCode
	}
	for _, id := range req.LockedIDs {
		if stops[id] {
			st.Locked = append(st.Locked, id)
		}
	}
	for _, sc := range planned {
		id := sc.pin.SchoolId
		code, told := known[id]
		switch {
		case stops[id]:
			continue
		case !sc.placed():
			code = "missing_gps"
		case !told:
			continue
		case code != leftForHours && code != leftNoRoad:
			code = leftByChoice
		}
		st.LeftOut = append(st.LeftOut, leftOut{SchoolID: id, ReasonCode: code})
	}
	return st
}

// savedOrder is the saved visiting order, nil when nothing is saved.
func savedOrder(d fieldDay, plan *SavedRouteSummary) []string {
	if len(d.order) > 0 {
		return d.order
	}
	if plan != nil {
		return plan.SchoolIDs
	}
	return nil
}

// dropped is the schools of a saved order whose visit was cancelled or moved
// to another day since. A school the person added themselves, with no visit
// planned, is not one; nor is a school they have already arrived at.
func (s *Service) dropped(ctx context.Context, p auth.Principal, day time.Time, planned []school, d fieldDay, plan *SavedRouteSummary) (map[string]bool, error) {
	onPlan := map[string]bool{}
	for _, sc := range planned {
		onPlan[sc.pin.SchoolId] = true
	}
	out, ask := map[string]bool{}, []string{}
	for _, id := range savedOrder(d, plan) {
		if _, arrived := d.stops[id]; onPlan[id] || arrived {
			continue
		}
		if plan != nil {
			if visit, ok := plan.visits[id]; ok {
				out[id] = visit != ""
				continue
			}
		}
		ask = append(ask, id)
	}
	if len(ask) > 0 && d.saved != nil {
		// Saved from the phone, which keeps schools and not their visits: the
		// schedule's own trail says which left the day after the save.
		gone, err := leftTheDay(ctx, s.db, owners(p), day, ask, *d.saved)
		if err != nil {
			return nil, err
		}
		for _, id := range gone {
			out[id] = true
		}
	}
	for id, is := range out {
		if !is {
			delete(out, id)
		}
	}
	return out, nil
}

// leftTheDay is the schools among ids with a visit of the owners' that was
// cancelled on, or moved away from, day after since.
func leftTheDay(ctx context.Context, db schooldirectory.Querier, owners []string, day time.Time, ids []string, since time.Time) ([]string, error) {
	rows, err := db.Query(ctx, `SELECT DISTINCT a.school_id
FROM activity a JOIN activity_schedule_change c ON c.activity_id = a.id
WHERE a.school_id = ANY($1) AND a.responsible_staff_id = ANY($2) AND a.activity_type = ANY($3)
  AND c.from_day = $4::date AND c.changed_at > $5`, ids, owners, Rules.VisitTypes, day.Format(time.DateOnly), since)
	if err != nil {
		return nil, fmt.Errorf("routeplan: reading the visits that left the day: %w", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("routeplan: reading the visits that left the day: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// reopened is a saved route against today's plan.
type reopened struct {
	stops   []school  // in the saved order
	left    []leftOut // planned, not on the route
	gone    []string  // names of the schools whose visit left the day
	goneIDs []string
	since   []school // planned after the save
}

// reopen reads the saved order back; ok is false when nothing is saved.
func (s *Service) reopen(ctx context.Context, p auth.Principal, day time.Time, planned []school, d fieldDay, plan *SavedRouteSummary) (out reopened, ok bool, err error) {
	order := savedOrder(d, plan)
	if len(order) == 0 {
		return out, false, nil
	}
	gone, err := s.dropped(ctx, p, day, planned, d, plan)
	if err != nil {
		return out, false, err
	}
	t, err := s.savedTrip(ctx, p, s.now(), planned, order, nil)
	if err != nil {
		return out, false, err
	}
	for _, sc := range t.schools {
		switch id := sc.pin.SchoolId; {
		case gone[id]:
			out.gone, out.goneIDs = append(out.gone, sc.pin.Name), append(out.goneIDs, id)
		case slices.Contains(order, id):
			out.stops = append(out.stops, sc)
		}
	}
	var st *routeSettings
	if plan != nil {
		st = plan.Settings
	}
	out.left, out.since = againstPlan(order, planned, st)
	return out, true, nil
}

// againstPlan sorts the planned schools that are not in order into those the
// save left out, and those planned since (which are left out too).
func againstPlan(order []string, planned []school, st *routeSettings) (left []leftOut, since []school) {
	why := map[string]string{}
	if st != nil {
		for _, x := range st.LeftOut {
			why[x.SchoolID] = x.ReasonCode
		}
	}
	for _, sc := range planned {
		id := sc.pin.SchoolId
		if slices.Contains(order, id) {
			continue
		}
		code, told := why[id]
		switch {
		case !told && st == nil && !sc.placed():
			// Saved by the phone, which says nothing of schools it cannot place.
			code = "missing_gps"
		case !told:
			code = leftSince
			since = append(since, sc)
		case code == "missing_gps" && sc.placed():
			code = leftGPSAdded
		}
		left = append(left, leftOut{SchoolID: id, ReasonCode: code})
	}
	return left, since
}

// leftReason is the words for a planned school the saved route goes without.
func leftReason(code string, started bool) string {
	switch code {
	case leftForHours:
		return "Left out when this route was saved: it did not fit the working day."
	case leftNoRoad:
		return "Left out when this route was saved: no drivable road to it was found."
	case leftGPSAdded:
		if started {
			return "It had no usable GPS when this route was saved. The field day has started, so its order is kept."
		}
		return "It had no usable GPS when this route was saved. Press Optimize to add it."
	case leftSince:
		if started {
			return "Planned after this route was saved. The field day has started, so its order is kept."
		}
		return "Planned after this route was saved. Press Optimize to add it."
	default:
		return "Left out when this route was saved."
	}
}

// addLeft lists the planned schools the saved route goes without. A school
// with no usable point is already listed, by the optimizer.
func (r *SmartRouteResult) addLeft(left []leftOut, planned []school, prios map[string]SchoolPriority, started bool) {
	for _, x := range left {
		for _, sc := range planned {
			if sc.pin.SchoolId != x.SchoolID || !sc.placed() {
				continue
			}
			r.exclude(sc, x.ReasonCode, leftReason(x.ReasonCode, started), prios[x.SchoolID])
		}
	}
}

func (r *SmartRouteResult) exclude(sc school, code, reason string, priority SchoolPriority) {
	r.Excluded = append(r.Excluded, ExcludedSchool{SchoolID: sc.pin.SchoolId, SchoolCode: sc.pin.Code, SchoolName: sc.pin.Name,
		District: sc.pin.District, PlannedActivityID: sc.pin.ActivityId, LocationStatus: sc.pin.LocationStatus,
		ReasonCode: code, Reason: reason, Priority: priority})
	r.Totals.SchoolsExcluded = len(r.Excluded)
}

// stillLeftReason is the words for a planned school the route on screen was
// already without when the person changed it: changing the order brings none
// of them back, and hides none.
func stillLeftReason(code string) string {
	switch code {
	case leftForHours:
		return "It did not fit the working day. Press Optimize to try it again."
	case leftNoRoad:
		return "No drivable road to it was found."
	case leftByChoice:
		return "You took this school off the route."
	default:
		return leftReason(code, false)
	}
}

// planChanges is what My Plan changed since the route was saved, in words.
func (r reopened) planChanges() []string {
	out := []string{}
	for _, name := range r.gone {
		out = append(out, name+" was cancelled or moved to another day in My Plan.")
	}
	for _, sc := range r.since {
		out = append(out, "New planned visit added in My Plan: "+sc.pin.Name+".")
	}
	return out
}

// ownVisits is which of the visit ids are the owners' own, by id, with the
// school each is to: what a page says a stop was planned as is checked here.
func ownVisits(ctx context.Context, db schooldirectory.Querier, owners, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := db.Query(ctx, `SELECT id, COALESCE(school_id, '') FROM activity WHERE id = ANY($1) AND responsible_staff_id = ANY($2)`, ids, owners)
	if err != nil {
		return nil, fmt.Errorf("routeplan: reading the stops' visits: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, school string
		if err := rows.Scan(&id, &school); err != nil {
			return nil, fmt.Errorf("routeplan: reading the stops' visits: %w", err)
		}
		out[id] = school
	}
	return out, rows.Err()
}

// setVisits gives each stop the visit it was planned as: today's for a school
// on the plan; for one no longer on it, the visit the page last knew, so that
// the route says it left the day; and none otherwise.
func (s *Service) setVisits(ctx context.Context, p auth.Principal, planned []school, stops []SmartStopOutput) error {
	now, ask := map[string]string{}, []string{}
	for _, sc := range planned {
		now[sc.pin.SchoolId] = sc.pin.ActivityId
	}
	for _, st := range stops {
		if _, ok := now[st.SchoolID]; !ok && st.PlannedActivityID != "" {
			ask = append(ask, st.PlannedActivityID)
		}
	}
	own, err := ownVisits(ctx, s.db, owners(p), ask)
	if err != nil {
		return err
	}
	for i, st := range stops {
		if visit, ok := now[st.SchoolID]; ok {
			stops[i].PlannedActivityID = visit
		} else if own[st.PlannedActivityID] != st.SchoolID {
			stops[i].PlannedActivityID = ""
		}
	}
	return nil
}
