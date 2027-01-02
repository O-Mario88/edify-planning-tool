package acting

// Working in an acting appointment (apps/acting/middleware.py and
// services.attach): the request's person is presented to every module in the
// acting role, inside the appointing leader's seat, for what the appointment
// covers, and everything it leaves with the leader is refused before a module
// runs. The rule is the policy's alone: a page is read when the acting role
// opens it and the appointment does not withhold it; a change is sent when
// the policy names the action or leaves its page workable.

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/audit"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
)

// Present is p in the acting role, inside the leader's seat. Anyone who is
// not working in an acting appointment is returned as they are.
func Present(p auth.Principal) auth.Principal {
	if !p.InActingAppointment || p.Acting == nil || p.Acting.ActingRole == "" {
		return p
	}
	p.ActiveRole, p.InActingAppointment, p.Seat = p.Acting.ActingRole, false, p.Acting
	return p
}

// StaysWith is what a person acting is told when something is not part of
// their appointment.
func StaysWith(a *auth.ActingAppointment) string {
	return fmt.Sprintf("This is not part of your %s appointment. It stays with %s; your own work is under your %s role.",
		a.Label, a.SeatName, a.AppointeeRole)
}

func (r Role) list(key string) []string {
	raw, _ := r.Granted[key].([]any)
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if text, ok := item.(string); ok {
			out = append(out, text)
		}
	}
	return out
}

// drawnBy is the page whose own permission an address asks for beside its
// route's: /priorities draws the reader's My Performance.
var drawnBy = map[string]string{"/priorities": "/my-performance"}

// Withheld is whether the appointment leaves the web path with the leader: a
// page the acting role opens in its own right and the appointment does not.
func Withheld(a *auth.ActingAppointment, path string) bool {
	path, _, _ = strings.Cut(path, "?")
	if page := drawnBy[strings.TrimSuffix(path, "/")]; page != "" {
		path = page
	}
	for _, p := range pageaccess.Spellings(path) {
		if pageaccess.CanOpen(a.ActingRole, false, p) && !pageaccess.CanOpen(a.RoleKey, false, p) {
			return true
		}
	}
	return false
}

// mayWrite is ActingRole.may_write.
func (r Role) mayWrite(page string) bool {
	switch {
	case slices.Contains(r.list("withheld_pages"), page):
		return false
	case slices.Contains(document.CommonWritePages, page):
		return true
	case r.FollowUpOnly:
		return false
	case slices.Contains(r.list("delegated_write_pages"), page):
		return true
	case slices.Contains(r.list("delegated_read_pages"), page):
		return false
	}
	return r.KeepsOwnPageWrites
}

// maySend is ActingRole.may_send.
func (r Role) maySend(view string, pages []string) bool {
	if slices.Contains(r.list("withheld_actions"), view) {
		return false
	}
	for _, page := range pages {
		if slices.Contains(r.list("withheld_pages"), page) {
			return false
		}
	}
	if slices.Contains(r.list("follow_up_actions"), view) {
		return true
	}
	return slices.ContainsFunc(pages, r.mayWrite)
}

// MaySend is may_write_route: whether a change may be sent to a web path
// under the appointment. A path only Go has is not one the policy speaks of,
// so it stays with the leader, or waits for the person's own role.
func MaySend(a *auth.ActingAppointment, path string) bool {
	entry, ok := ByKey(a.RoleKey)
	if !ok {
		return false
	}
	view, pages, known := pageaccess.View(path)
	return known && entry.sends(view, pages)
}

// sends is may_write_route: whether a change may be sent to a view gated on
// pages.
func (r Role) sends(view string, pages []string) bool {
	switch {
	case len(pages) > 0:
		return r.maySend(view, pages)
	case slices.Contains(document.PersonalViews, view):
		return true
	}
	return r.KeepsOwnPageWrites
}

// stamp is ActingContext.stamp: what an audit row done under the appointment
// records about it.
func stamp(a *auth.ActingAppointment) map[string]any {
	return map[string]any{
		"assignment_id": a.AppointmentID, "acting_role": a.ActingRole, "acting_label": a.Label,
		"permanent_role": a.AppointeeRole, "scope_type": a.ScopeType,
		"acting_for":   map[string]any{"staff_profile_id": a.SeatStaffID, "user_id": a.SeatUserID, "name": a.SeatName},
		"appointed_by": map[string]any{"user_id": a.AppointedByID, "name": a.AppointedByName},
		"period":       map[string]any{"start": a.StartDate, "end": a.EndDate},
	}
}

// Enter is the request's context and person in the acting capacity: what a
// module that answers for the acting role is given.
func Enter(ctx context.Context, p auth.Principal) (context.Context, auth.Principal) {
	presented := Present(p)
	if presented.Seat == nil {
		return ctx, p
	}
	return audit.WithActing(auth.WithPrincipal(ctx, presented), presented.UserID, stamp(presented.Seat)), presented
}
