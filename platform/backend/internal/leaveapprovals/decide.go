package leaveapprovals

import (
	"context"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Policy is one leave type's rules.
type Policy struct {
	Kind, Label    string
	Entitlement    int
	NeedsDocument  bool
	Approver       string
	CountsWeekends bool
	CountsHolidays bool
}

// DefaultPolicies are the leave types a new platform starts with
// (LeaveBalanceService.seed_default_policies).
func DefaultPolicies() []Policy {
	return []Policy{
		{Kind: "personal_time_off", Label: "Personal Time Off", Entitlement: 21, Approver: "Program Lead"},
		{Kind: "sick_leave", Label: "Sick Leave", Entitlement: 14, NeedsDocument: true, Approver: "Program Lead"},
		{Kind: "maternity_leave", Label: "Maternity Leave", Entitlement: 60, NeedsDocument: true, Approver: "CountryDirector"},
		{Kind: "paternity_leave", Label: "Paternity Leave", Entitlement: 5, Approver: "Program Lead"},
		{Kind: "bereavement_leave", Label: "Bereavement Leave", Entitlement: 7, Approver: "Program Lead"},
	}
}

// MayDecide is LeaveApprovalService.is_authorized_approver for one leave:
// the permanent reporting line decides, so an acting appointment never does.
func MayDecide(ctx context.Context, db schooldirectory.Querier, p auth.Principal, now time.Time, id string) (may, found bool, err error) {
	rows, err := (&Service{db: db}).leaves(ctx, "l.id = $1", "l.id", id)
	if err != nil || len(rows) == 0 {
		return false, false, err
	}
	if p.ActsForLeader() {
		return false, true, nil
	}
	rev, err := loadReviewer(ctx, db, p, now)
	if err != nil {
		return false, true, err
	}
	return rev.authorized(rows[0]), true, nil
}

// Decidable are the leaves, of ids, the person may decide (MayDecide).
func Decidable(ctx context.Context, db schooldirectory.Querier, p auth.Principal, now time.Time, ids []string) ([]string, error) {
	if len(ids) == 0 || p.ActsForLeader() {
		return nil, nil
	}
	rows, err := (&Service{db: db}).leaves(ctx, "l.id = ANY($1)", "l.id", ids)
	if err != nil {
		return nil, err
	}
	rev, err := loadReviewer(ctx, db, p, now)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, l := range rows {
		if rev.authorized(l) {
			out = append(out, l.id)
		}
	}
	return out, nil
}

// Cover is who may stand in for a person of that role between two dates:
// each profile and "name (role)".
func Cover(ctx context.Context, db schooldirectory.Querier, staffID, role, start, end string) ([][2]string, error) {
	people, err := eligibleCover(ctx, db, leave{staffID: staffID, staffRole: role, start: start, end: end})
	if err != nil {
		return nil, err
	}
	out := make([][2]string, 0, len(people))
	for _, x := range people {
		out = append(out, [2]string{x.id, x.name + " (" + x.role + ")"})
	}
	return out, nil
}

// Conflicts counts what a leave would clash with: booked work, holidays,
// blocked days, conferences and the cover's own absence or workload.
func Conflicts(ctx context.Context, db schooldirectory.Querier, staffID, start, end, cover string) (int, error) {
	found, err := detect(ctx, db, leave{staffID: staffID, start: start, end: end, coverID: cover}, true)
	return len(found), err
}
