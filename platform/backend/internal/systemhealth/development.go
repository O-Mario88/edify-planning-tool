package systemhealth

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
)

const (
	courseName = `q.staff_name || ' — ' || q.course_name`
	courses    = `SELECT ` + courseName + ` AS name, q.created_at FROM pd_request q WHERE `
	// ownAccount is the account of the person whose course it is.
	ownAccount = `(SELECT p.user_id FROM staff_profile p WHERE p.id = q.staff_id AND p.deleted_at IS NULL)`
	untouched  = `floor(extract(epoch FROM @now::timestamptz - q.updated_at) / 86400)::int`
)

// waitingCourses are the courses at a stage untouched for over days.
func waitingCourses(where string, days int) string {
	return fmt.Sprintf(`SELECT %s || ' (' || %s || 'd)' AS name, q.created_at FROM pd_request q WHERE %s AND %s > %d`, courseName, untouched, where, untouched, days)
}

// developmentRules are apps.professional_development.health.pd_health_checks:
// each guards a rule the saves already enforce, so a count means a bug got
// past them. rows reads each fault's name and when its record was made.
var developmentRules = []struct{ label, fix, rows string }{
	{"Closed PD records missing a certificate", "A course cannot be signed off without an uploaded certificate. Investigate how this closed.",
		courses + `q.status = 'completed_closed' AND NOT EXISTS (SELECT 1 FROM pd_certificate c WHERE c.request_id = q.id AND c.status = 'uploaded')`},
	{"Closed funded PD records missing a NetSuite Expense ID", "Enter the NetSuite Expense ID before any funded course can close.",
		courses + `q.status = 'completed_closed' AND q.funding_type = ANY(@funded) AND btrim(COALESCE(q.accountability_netsuite_id, '')) = ''`},
	{"PD records signed off by their own owner", "HR must never sign off their own Professional Development record. Reassign to an independent reviewer.",
		courses + `q.status = 'completed_closed' AND q.signed_off_by = ` + ownAccount},
	{"PD records approved by their own supervisor stage", "No manager may approve their own request. Check the routing assignment.",
		courses + `q.supervisor_reviewed_by = ` + ownAccount},
	{"PD records approved by HR for themselves", "HR must never approve its own staff's request. Route to an independent HR/leadership reviewer.",
		courses + `q.hr_reviewed_by = ` + ownAccount},
	{"PD funds disbursed by the requester's own account", "An Accountant must never disburse their own Professional Development funding.",
		`SELECT ` + courseName + ` AS name, d.created_at FROM pd_disbursement d JOIN pd_fund_request f ON f.id = d.fund_request_id JOIN pd_request q ON q.id = f.request_id
       WHERE d.disbursed_by = ` + ownAccount},
	{"Funded PD requests with no dedicated fund request", "Every approved funded course must have a PD fund request. Funding must never bypass the dedicated PD ledger.",
		courses + `q.funding_type = ANY(@funded) AND q.status IN ('approved_pending_funding', 'disbursed', 'enrollment_pending', 'enrollment_confirmed', 'in_progress', 'ended',
        'marked_complete', 'certificate_uploaded', 'bamboohr_confirmed', 'accountability_submitted', 'awaiting_hr_signoff', 'completed_closed')
        AND NOT EXISTS (SELECT 1 FROM pd_fund_request f WHERE f.request_id = q.id)`},
	{"In-person/hybrid PD requests missing enrollment evidence", "In-person and hybrid courses require an uploaded admission/enrollment letter before submission.",
		courses + `q.course_type IN ('in_person', 'hybrid') AND q.status <> 'draft' AND NOT EXISTS (SELECT 1 FROM pd_evidence e WHERE e.request_id = q.id AND e.status = 'uploaded')`},
	{"Courses ended over 30 days without being marked complete", "Follow up with the employee to mark the course complete and start the closure sequence.",
		`SELECT ` + courseName + ` || ' (' || (@today::date - q.end_date) || 'd)' AS name, q.created_at FROM pd_request q WHERE q.status = 'ended' AND @today::date - q.end_date > 30`},
	{"Certificates uploaded over 14 days without BambooHR confirmation", "Remind the employee to confirm the BambooHR upload.", waitingCourses(`q.status = 'certificate_uploaded'`, 14)},
	{"Funded courses awaiting accountability over 14 days", "Remind the employee to submit accountability and the NetSuite Expense ID.",
		waitingCourses(`q.status = 'bamboohr_confirmed' AND q.funding_type = ANY(@funded)`, 14)},
	{"Records awaiting HR sign-off over 14 days", "HR should clear the sign-off queue. Check the HR Sign-Off Queue.", waitingCourses(`q.status = 'awaiting_hr_signoff'`, 14)},
	{"Calendar blocks left behind by an inactive PD request", "Clear the PD calendar block for rejected/cancelled/withdrawn requests.",
		courses + `q.status IN ('rejected', 'cancelled', 'withdrawn') AND q.calendar_block_id <> ''`},
	{"Draft PD requests untouched over 90 days", "Prompt the employee to submit or cancel the abandoned draft.",
		`SELECT COALESCE(NULLIF(q.staff_name, ''), 'Unnamed') || ' — ' || COALESCE(NULLIF(q.course_name, ''), 'Untitled') || ' (' || ` + untouched + ` || 'd)' AS name, q.created_at
       FROM pd_request q WHERE q.status = 'draft' AND ` + untouched + ` > 90`},
	{"PD allocations with a negative annual amount", "A negative annual allocation is a data-entry error. Correct the allocation record.",
		`SELECT a.staff_id || ' FY' || a.fy AS name, a.created_at FROM pd_allocation a WHERE a.annual_allocation < 0`},
}

// namedFaults is how many of a check's faults are named on the page.
const namedFaults = 5

func (r reading) development(ctx context.Context) (*screensv1.PageBlock, error) {
	parts := make([]string, len(developmentRules))
	for i, c := range developmentRules {
		parts[i] = fmt.Sprintf(`SELECT %d AS n, count(*), COALESCE((array_agg(name ORDER BY created_at DESC, name))[1:%d], '{}') FROM (%s) f`, i, namedFaults, c.rows)
	}
	rows, err := r.db.Query(ctx, strings.Join(parts, "\nUNION ALL\n")+"\nORDER BY n", r.args)
	if err != nil {
		return nil, err
	}
	var out []*screensv1.PageDataRow
	var at int
	var n int64
	var names []string
	if _, err := pgx.ForEachRow(rows, []any{&at, &n, &names}, func() error {
		c := developmentRules[at]
		row := line(c.label, c.fix, "Clean", good)
		if n > 0 {
			row.Value, row.Tone = plural(n, "Item"), bad
			row.Meta += " " + strings.Join(names, "; ")
		}
		out = append(out, row)
		return nil
	}); err != nil {
		return nil, err
	}
	return pagedraw.Card("Professional Development", "", lines(out...)), nil
}
