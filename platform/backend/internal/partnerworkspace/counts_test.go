package partnerworkspace

import (
	"testing"
	"time"
)

// 500 schools handed to a Partner who has scheduled none are no scheduled
// work; each of the 200 the Partner then dates is, and the other 300 still
// wait. A hand-over that also has its undated activity is one, not two.
func TestAHandOverIsScheduledOnlyOnceThePartnerGivesADay(t *testing.T) {
	today := civil(time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC))
	at := func(n int) target {
		return target{hasSchool: true, schoolID: string(rune('a'+n%26)) + time.Duration(n).String()}
	}
	count := func(dated int) workspace {
		var acts []activity
		var asked []assignment
		for n := range 500 {
			a := activity{partnerID: "p", activityType: "school_visit", status: "assigned_to_partner", target: at(n)}
			h := assignment{partnerID: "p", target: at(n)}
			if n < dated {
				d := today.t.AddDate(0, 0, 1+n%60)
				a.status, a.planned, h.scheduled = "partner_scheduled", &d, &d
			}
			acts, asked = append(acts, a), append(asked, h)
		}
		return build([]partner{{id: "p"}}, acts, asked, filters{}, today)
	}
	for _, c := range []struct{ dated, waiting int }{{0, 500}, {200, 300}, {500, 0}} {
		w := count(c.dated)
		if len(w.scheduled) != c.dated || len(w.pending) != c.waiting || w.schools != 500 || len(w.overdue) != 0 {
			t.Errorf("%d dated: scheduled %d, waiting %d, late %d, schools %d", c.dated, len(w.scheduled), len(w.pending), len(w.overdue), w.schools)
		}
	}
	// The undated activity of a hand-over that was not kept still waits.
	w := build([]partner{{id: "p"}}, []activity{{partnerID: "p", activityType: "school_visit", status: "assigned_to_partner", target: at(1)}}, nil, filters{}, today)
	if len(w.scheduled) != 0 || len(w.pending) != 1 {
		t.Errorf("an undated activity alone: scheduled %d, waiting %d", len(w.scheduled), len(w.pending))
	}
}

// Work the Partner finished is never late, whoever still has to check it.
func TestFinishedPartnerWorkIsNotLate(t *testing.T) {
	today := civil(time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC))
	past := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	for status, want := range map[string]string{
		"accountant_confirmed": "Completed", "ia_verified": "Completed", "closed": "Completed", "completed": "Completed",
		"awaiting_ia_verification": "Awaiting verification", "submitted_to_pl": "Awaiting verification",
		"partner_scheduled": "Overdue", "in_progress": "Overdue", "returned_by_ia": "Overdue",
	} {
		r := activityRow(activity{status: status, planned: &past}, today)
		if r.status != want || r.overdue != (want == "Overdue") {
			t.Errorf("%s reads %q, late %v; want %q", status, r.status, r.overdue, want)
		}
	}
}
