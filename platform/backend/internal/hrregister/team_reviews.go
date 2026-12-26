package hrregister

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/closedschools"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/reviewteam"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const annualAgreement = "annual_priorities"

var (
	// beforeConversation are the stages a conversation cannot be held in yet.
	beforeConversation = []string{"not_started", "priorities_draft", "priorities_manager_review"}
	// conversationWindows are the windows a conversation is held in.
	conversationWindows = []string{"q1", "mid_year", "q3", "year_end"}
	// reviewClosed are the older statuses that also end a review.
	reviewClosed = []string{"Completed", "Closed"}
)

// teamReviews is _team_performance_reviews: the officers a Programme Lead
// reviews, where each one's agreement stands, what is saved in the open
// window's conversation, and a link into it.
func teamReviews(ctx context.Context, in input) (register, error) {
	fy := closedschools.StripSpace(in.query.Get("fy"))
	if !isYear(fy) {
		fy = schooldirectory.OperationalFY(in.now)
	}
	people, reviews, window, err := reviewteam.Team(ctx, in.db, reviewteam.Reader{Role: in.principal.ActiveRole, StaffID: in.principal.StaffProfileID,
		Reviewable: rules.Reviews[in.principal.ActiveRole], LiveStates: rules.LiveStates}, fy)
	if err != nil {
		return register{}, err
	}
	open := window != "none"
	reg := register{
		path: "/performance-reviews", title: "Performance Reviews", eyebrow: "Team performance", teamView: true,
		description: "FY " + fy + ": the officers you review — where each agreement stands, what is saved in the open window's conversation, " +
			"and what is left before you sign it off.",
		columns:    []string{"CCEO", "Agreement", "Open window", "Manager columns", "Reflection", "Signed off", "Reviewer"},
		emptyTitle: "Nobody to review",
		emptyBody:  "The officers you supervise appear here once they are assigned to you as their reporting manager.",
	}
	if len(people) > 0 && !open {
		reg.notice = "No conversation window is open. HR opens each quarter's window; until then the conversations are read-only."
	}
	waiting, overdue, completed := 0, 0, 0
	for _, person := range people {
		row := teamRow{window: window}
		for i, v := range reviews {
			if v.StaffID != person.StaffID {
				continue
			}
			if v.Type == annualAgreement && row.review == nil {
				row.review = &reviews[i]
			}
			row.overdue = row.overdue || v.Due != nil && v.Due.Before(in.today) && !slices.Contains(reviewDone, v.Stage) && !slices.Contains(reviewClosed, v.Status)
		}
		if row.waiting() {
			waiting++
		}
		if row.overdue {
			overdue++
		}
		if row.review != nil && slices.Contains(reviewDone, row.review.Stage) {
			completed++
		}
		name := person.StaffID
		if person.Name != nil {
			name = *person.Name
		}
		if !strings.Contains(strings.ToLower(name), strings.ToLower(in.search)) {
			continue
		}
		reviewer := "No reviewer recorded"
		if person.Reviewer != nil {
			reviewer = *person.Reviewer
		}
		reg.rows = append(reg.rows, append(append([]string{name}, row.cells()...), reviewer))
		reg.rowActions = append(reg.rowActions, []action{{label: "Open conversation", href: "/performance-conversation?staff=" + person.StaffID}})
	}
	reg.metrics = []metric{
		{"Officers you review", count(len(people)), "on your team this FY", "info"},
		{"Waiting on you as reviewer", count(waiting), "priorities to agree or conversations to hold", "warning"},
		{"Reviews past due", count(overdue), "past the review due date", "danger"},
		{"Agreements completed", count(completed), "acknowledged or archived", "success"},
	}
	return reg, nil
}

// teamRow is one officer: their agreement of the year, if they have one, and
// whether any review of theirs is past its due day.
type teamRow struct {
	window  string
	review  *reviewteam.TeamReview
	overdue bool
}

// waiting is agreement_waiting or hold_needed.
func (r teamRow) waiting() bool {
	v := r.review
	if v == nil {
		return false
	}
	return v.Stage == "priorities_manager_review" ||
		slices.Contains(conversationWindows, r.window) && v.Frozen && v.SignedOff == nil && !slices.Contains(beforeConversation, v.Stage)
}

// cells are the agreement, the window, the manager's columns, the reflection
// and the sign-off.
func (r teamRow) cells() []string {
	stage, window, columns, reflection, signed := "No agreement", "None open", "—", "—", "—"
	open := r.window != "none"
	if label := rules.ReviewWindows[r.window]; open && label != "" {
		window = strings.ToUpper(label[:1]) + label[1:]
	}
	if v := r.review; v != nil {
		stage = labelOf(rules.ReviewStages, v.Stage)
		columns, reflection = fmt.Sprintf("%d of %d", v.Rated, v.Priorities), "Not yet"
		if v.Reflected {
			reflection = "Saved"
		}
		switch {
		case v.SignedOff != nil:
			signed = v.SignedOff.In(time.UTC).Format("2 Jan 2006")
		case !open:
			signed = "No window open"
		case !v.Frozen:
			// Agreed after HR froze this window's figures: there is no record
			// for this window to sign.
			signed = "Not in this window"
		default:
			signed = "Not yet"
		}
	}
	if r.overdue {
		stage = "Overdue"
	}
	return []string{stage, window, columns, reflection, signed}
}

// isYear is _requested_fy's reading of an asked year.
func isYear(raw string) bool {
	return len(raw) == 4 && raw >= "2000" && raw <= "2100" && strings.Trim(raw, "0123456789") == ""
}
