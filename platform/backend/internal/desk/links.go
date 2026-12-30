package desk

import (
	"fmt"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Notice is what a save tells people: WorkflowNotificationService.trigger's
// arguments.
type Notice struct {
	Event, Category, Priority, Title, Body, Kind, ID string
	// Sender is the person who asked, when one did.
	Sender string
}

type told struct{ id, role string }

// Trigger tells each recipient (a user, or a staff profile's user) once,
// with the link their role opens for the event.
func (c *Call) Trigger(n Notice, recipients ...string) error {
	if len(recipients) == 0 {
		return nil
	}
	rows, err := c.Q.Query(c, `SELECT x.id, COALESCE(NULLIF(u.active_role, ''), 'Staff'), x.who FROM (
  SELECT DISTINCT ON (r.who) r.who, r.n, COALESCE(u.id, su.id) AS id FROM unnest($1::varchar[]) WITH ORDINALITY AS r (who, n)
    LEFT JOIN "user" u ON u.id = r.who LEFT JOIN staff_profile sp ON sp.id = r.who LEFT JOIN "user" su ON su.id = sp.user_id
   ORDER BY r.who, r.n) x JOIN "user" u ON u.id = x.id ORDER BY x.n`, recipients)
	if err != nil {
		return fmt.Errorf("desk: who is told of %s: %w", n.Event, err)
	}
	seen, people := map[string]bool{}, []told{}
	for rows.Next() {
		var t told
		var who string
		if err := rows.Scan(&t.id, &t.role, &who); err != nil {
			rows.Close()
			return err
		}
		if !seen[t.id] {
			seen[t.id] = true
			people = append(people, t)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	week, err := c.weekOf(n)
	if err != nil {
		return err
	}
	to := make([]activities.NoticeTo, 0, len(people))
	for _, t := range people {
		route, label := LinkFor(n.Event, n.Kind, n.ID, t.role, week.ID, c.Zone)
		if week.ID != "" {
			switch route {
			case disbursements:
				route = DisbursementsOf(week)
			case weeklyRequests:
				route = under(weeklyRequests, week.ID)
			}
		}
		to = append(to, activities.NoticeTo{UserID: t.id, Route: route, Label: label})
	}
	return c.Notify(n.ID, activities.Notice{Title: n.Title, Body: n.Body, Event: n.Event, Category: n.Category, ContextType: n.Kind,
		Priority: n.Priority, Sender: n.Sender}, to...)
}

// The money pages a notice leads to: the Accountant's desk and an officer's
// weekly requests.
const disbursements, weeklyRequests = "/disbursements", "/fund-requests/weekly"

// Week is the weekly request a finance notice is about, and its first day.
type Week struct {
	ID     string
	Starts time.Time
}

// DisbursementsOf is the disbursement desk with the week's request open.
func DisbursementsOf(w Week) string {
	return disbursements + "?" + url.Values{"fy": {schooldirectory.OperationalFY(w.Starts)}, "month": {strconv.Itoa(int(w.Starts.Month()))}, "item": {"wfr:" + w.ID}}.Encode()
}

// weekOf is the weekly request behind a notice about it or about an advance
// it paid; none for any other notice.
func (c *Call) weekOf(n Notice) (w Week, err error) {
	switch n.Kind {
	case "WeeklyFundRequest":
		_, err = c.One(`SELECT id, week_start_date FROM weekly_fund_request WHERE id = $1`, []any{n.ID}, &w.ID, &w.Starts)
	case "AdvanceRequest":
		_, err = c.One(`SELECT w.id, w.week_start_date FROM weekly_fund_request_line l JOIN advance_request a ON a.budget_line_id = l.activity_budget_line_id
 JOIN weekly_fund_request w ON w.id = l.weekly_fund_request_id WHERE a.id = $1 ORDER BY l.created_at DESC LIMIT 1`, []any{n.ID}, &w.ID, &w.Starts)
	}
	return w, err
}

// Tells is Trigger that never undoes the save: the existing calls wrapped
// in a catch-all.
func (c *Call) Tells(n Notice, recipients ...string) {
	if err := c.Try(func() error { return c.Trigger(n, recipients...) }); err != nil {
		c.desk.Logger.WarnContext(c, "a notice was not sent", "event", n.Event, "context", n.ID, "error", err.Error())
	}
}

func under(page, id string) string {
	if id == "" {
		return page
	}
	return page + "/" + id
}

func opening(page, id string) string {
	if id == "" {
		return page
	}
	return page + "?open=" + id
}

// LinkFor is NotificationLinkResolver.resolve: where an event's notice
// leads a person of a role. Weekly is the weekly request an accountability
// notice's advance belongs to, when it has one.
func LinkFor(event, kind, id, role, weekly string, zone *time.Location) (string, string) {
	role = strings.ToLower(role)
	if role == "" {
		role = "staff"
	}
	lower := strings.ToLower(kind)
	is := func(roles ...string) bool { return Among(role, roles...) }
	begins := func(p string) bool { return strings.HasPrefix(event, p) }
	const home, homeLabel = "/dashboard", "View Dashboard"
	switch {
	case event == "push_enabled":
		return "/notifications", "Open Notifications"
	case kind == "PartnerInvoice" && id != "":
		return "/partner-invoices/" + id, "Open Invoice"
	case event == "export.ready" && id != "":
		return "/exports/" + id + "/download", "Download"
	case begins("staff_activity.follow_up"):
		return under("/staff-activity/follow-ups", id), "Open Follow-up"
	case begins("acting."):
		return "/acting-leadership", "Open Acting Leadership"
	case event == "bt.compliance.recorded":
		return "/business-transformation/government-requirements?show=waiting", "Open Requirements"
	case event == "bt.compliance.returned":
		return "/business-transformation/government-requirements?show=unknown", "Open Requirements"
	case event == "bt.requirement.asked":
		return "/business-transformation/government-requirements", "Open Requirements"
	case event == "bt.lending_report.sent" && id != "":
		return "/business-transformation/quarterly-report?quarter=" + id, "Open Report"
	case event == "hr.vacancy_requested", event == "hr.vacancy_decided":
		return "/recruitment", "Open Vacancies"
	case event == "hr.plan_waiting":
		return "/recovery-plans", "Decide the Plan"
	case begins("hr.onboarding."):
		return "/onboarding", "Open Onboarding"
	case event == "hr.own_plan", event == "hr.priorities_returned", event == "hr.priorities_agreed":
		return "/performance-conversation", "Open My Conversation"
	case event == "hr.team_plan" && is("program lead", "humanresources", "admin"):
		return "/recovery-plans", "Open Recovery Plans"
	case (event == "hr.team_plan" || event == "hr.priorities_sent") && id != "":
		return "/performance-conversation?staff=" + id, "Open Conversation"
	case event == "edtech.tasks", event == "bt.school.asked":
		return "/extra-work", "Open Task"
	case event == "edtech.document" && id != "":
		return under("/edtech/documents", orgstructure.LongID(id)), "Open Document"
	case event == "edtech.schools" && id != "":
		return under("/edtech/schools", id), "Open School"
	case event == "edtech.vendors" && id != "":
		return under("/edtech/vendors", orgstructure.LongID(id)), "Open Vendor"
	case event == "edtech.loans" && id != "":
		return under("/edtech/loans", id), "Open Loan"
	case event == "edtech.events" && id != "":
		return under("/edtech/events", orgstructure.LongID(id)), "Open Event"
	case event == "edtech.reviews" && id != "":
		return under("/edtech/reviews", orgstructure.LongID(id)), "Open Review"
	case event == "edtech.stories" && id != "":
		return under("/edtech/stories", orgstructure.LongID(id)), "Open Story"
	case event == "edtech.innovations" && id != "":
		return under("/edtech/innovations", orgstructure.LongID(id)), "Open Project"
	case event == "edtech.innovations":
		return "/edtech/programs?tab=eic", "Open Innovation"
	case event == "edtech.priorities", event == "edtech.milestones":
		return "/edtech/strategy?tab=" + strings.TrimPrefix(event, "edtech."), "Open Strategy"
	case event == "edtech.programs":
		return "/edtech/programs", "Open EdTech Programs"
	case event == "edtech.followups":
		return "/edtech/programs?tab=followup", "Open Follow-up"
	case event == "edtech.online":
		return "/edtech/programs?tab=olp", "Open Online Learning"
	case event == "edtech.assigned":
		return "/partner/assigned-schools", "Open Assigned Schools"
	case event == "edtech.limits":
		return "/edtech/programs?tab=limits", "Open Limits"
	case event == "edtech.content":
		return "/edtech/content", "Open Training Content"
	case event == "edtech.skills":
		return "/edtech/oversight?tab=training", "Open Training"
	case begins("edtech."):
		return "/edtech/workspace", "Open EdTech Workspace"
	case event == "program_lead.follow_up" && id != "":
		return under("/regional/program/follow-ups", id), "Open Follow-up"
	case begins("program_lead."):
		return programLeadLink(strings.TrimPrefix(event, "program_lead."), id)
	case begins("regional_briefing."):
		return under("/regional/briefings", orgstructure.LongID(id)), "Open Report"
	case begins("regional_task."):
		return under("/regional/tasks", id), "Open Task"
	case begins("regional_goal."):
		return under("/regional/priorities", orgstructure.LongID(id)), "Open Priority"
	case event == "regional_advice.sent":
		return under("/regional/direct-reports", id), "Open Direct Report"
	case event == "regional_advice.answered", event == "regional.appointed":
		return "/regional/workspace", "Open My Workspace"
	case event == "regional.authority_lent":
		return "/notifications", "Open Notifications"
	case event == "meeting.action", event == "meeting.action_late":
		return "/todos", "Open To-Do"
	case begins("meeting."):
		return under("/regional/meetings", orgstructure.LongID(id)), "Open Meeting"
	case event == "teacher_learning.prospect_assigned":
		return under("/teacher-learning/prospects", orgstructure.LongID(id)), "Open School"
	case event == "teacher_learning.cohort_created":
		return under("/teacher-learning/cohorts", orgstructure.LongID(id)), "Open Cohort"
	case event == "teacher_learning.schools_unmatched":
		return "/teacher-learning/schools?tab=prospects", "Open Schools"
	case event == "teacher_learning.few_schools":
		return "/teacher-learning/schools", "Open Schools"
	case event == "teacher_learning.look_wanted", event == "teacher_learning.look_late":
		return "/teacher-learning/monitoring?tab=classroom", "Open Classroom Application"
	case event == "teacher_learning.report_sent":
		if period, start, ok := strings.Cut(id, ":"); ok {
			return "/teacher-learning/reports?tab=" + url.QueryEscape(period) + "&start=" + url.QueryEscape(start), "Open Report"
		}
		return "/teacher-learning/reports", "Open Reports"
	case event == "online_training.scheduled":
		return "/calendar", "Open Calendar"
	case event == "daily_plan_today":
		return "/dashboard?view=today", "Open Today"
	case event == "activity_on_day_off":
		day, err := time.Parse(time.DateOnly, strings.TrimPrefix(id, "dayoff-"))
		if err != nil {
			return "/my-plan", "Reschedule in My Plan"
		}
		return fmt.Sprintf("/my-plan?fy=%s&month=%d", schooldirectory.FYOfDay(day.In(zone)), day.Month()), "Reschedule in My Plan"
	case event == "pl_team_daily_monitor":
		return "/team-planning-oversight/", "Monitor Team Plans"
	case event == "field_debrief_reviewed":
		return under("/debriefs", id), "Read Feedback"
	case kind == "MfiLoan" && begins("bt.loan.") && id != "" && event != "bt.loan.impact_prepared" && event != "bt.loan.impact_returned" && role != "program lead":
		return "/loans/" + id, "Open Loan"
	case event == "bt.lender.reminder":
		return "/loans?show=overdue", "Open Late Loans"
	case event == "bt.facility.money_sent":
		return "/mfi-portal/dashboard", "Say Whether It Arrived"
	case kind == "MfiOrganization" && begins("bt.") && id != "" && role != "program lead":
		return "/loans/lenders/" + id, "Open Lending Partner"
	case begins("bt.") && role == "program lead":
		if begins("bt.facility.") {
			return home, homeLabel
		}
		return "/schools", "Open School Support"
	case event == "cceo_coaching_shared":
		return opening("/my-coaching", id), "Acknowledge Coaching"
	case event == "cceo_coaching_acknowledged":
		return opening("/team/coaching", id), "Open Coaching Log"
	case event == "cce_pl_coaching_shared":
		return opening("/cce-leadership/coaching", id), "Acknowledge Coaching"
	case event == "cce_pl_coaching_acknowledged", event == "cce_training_feedback_acknowledged":
		return opening("/cce-leadership/engagements", id), "Open Engagement Log"
	case event == "performance_window_opened":
		if is("program lead", "countrydirector", "humanresources", "admin") {
			return "/performance-reviews", "Open Performance Reviews"
		}
		return "/todos", "Open To-Do"
	case event == "activity_submitted_for_review" && is("program lead", "admin") && lower == "activity" && id != "":
		return opening("/pl/review-queue", id), "Review Completion"
	case event == "completions_awaiting_verification":
		return "/pl/review-queue", "Verify Completions"
	case event == "team_guidance_issued":
		if id == "" {
			return "/priorities", "Acknowledge Guidance"
		}
		return "/priorities?guidance=" + id, "Acknowledge Guidance"
	case event == "team_guidance_acknowledged":
		return opening("/priorities/guidance", id), "Open Team Guidance"
	case event == "cd_flag_acknowledged", event == "cd_flag_resolved":
		return "/quality-checks", "Open Quality Flags"
	case event == "partner_engagement_shared":
		if kind == "Partner" && id != "" {
			return "/partners/" + id, "Read Engagement"
		}
		return "/partners", "Open Partners"
	case event == "partner_facilitation_booked":
		return "/partner/my-plan", "Open Partner Invoices"
	case event == "partner_cluster_facilitation_assigned":
		return "/partner/my-plan", "Open My Plan"
	}
	if role == "impactassessment" {
		switch event {
		case "activity_submitted_for_review", "activity_submitted_for_verification":
			if lower == "partner_activity" && id != "" {
				return "/ia/partner-evidence/" + id + "/", "Review Partner Evidence"
			}
			if lower == "activity" && id != "" {
				return "/ia/verification/" + id + "/", "Verify Activity"
			}
			return "/ia/verification/", "Open Verification Queue"
		case "critical_school_ssa":
			return "/ssa/verification/", "SSA Verification"
		case "evidence_returned":
			return "/ia/returned/", "Open Returned Activities"
		}
	}
	country := is("impactassessment", "countrydirector", "admin")
	switch {
	case event == "ia.framework.review_requested", event == "ia.framework.review_decided":
		if !country {
			return home, homeLabel
		}
		label := "Open Framework"
		if event == "ia.framework.review_requested" {
			label = "Review Definition"
		}
		if tab := map[string]string{"activityinterventionmapping": "rules&open=rule-", "outcomearea": "areas&open=area-",
			"indicatordefinition": "indicators&open=indicator-"}[lower]; tab != "" && id != "" {
			return "/ia/framework/?tab=" + tab + id, label
		}
		return "/ia/framework/", label
	case event == "ssa_returned":
		if lower == "activity" && id != "" {
			return "/my-plan/" + id, "Correct SSA Scores"
		}
		if lower == "school" && id != "" {
			return "/schools/" + id + "#ssa-timeline", "Open School SSA"
		}
		return "/ssa/verification/?status=returned&mine=1", "Open Returned SSA"
	case event == "ia.school_evidence.returned":
		if lower == "onetestactivity" && id != "" {
			return "/my-plan/" + id + "?learning_results=1", "Correct Results"
		}
		if at := map[string][2]string{"learningassessmentresult": {"learning", "learning"}, "discipleshipindicatorrecord": {"discipleship", "discipleship"},
			"edtechdeployment": {"edtech", "edtech"}, "edtechcheck": {"edtech", "check"}}[lower]; at[0] != "" && id != "" {
			return "/ia/school-evidence/?tab=" + at[0] + "&status=returned&open=" + at[1] + "-" + id, "Correct Evidence"
		}
		return "/ia/school-evidence/?status=returned", "Open School Evidence"
	case event == "mscs.story_reviewed":
		return "/my-targets", "Open My Targets"
	case event == "ia.finding.review_requested", event == "ia.finding.review_decided":
		switch {
		case !country:
			return home, homeLabel
		case id == "":
			return "/ia/learning/?view=findings", "Open Findings"
		case event == "ia.finding.review_requested":
			return "/ia/learning/?view=findings&status=in_review&open=" + id, "Review Finding"
		}
		return "/ia/learning/?view=findings&open=" + id, "Open Finding"
	case (event == "bt.loan.impact_prepared" || event == "bt.loan.impact_returned") && (country || role == "businesstransformationofficer"):
		if !country {
			return "/business-transformation/impact-reports", "Open Impact & Reports"
		}
		state, label, open := "returned", "Correct Conclusion", ""
		if event == "bt.loan.impact_prepared" {
			state, label = "awaiting", "Verify Conclusion"
		}
		if id != "" {
			open = "&open=" + id
		}
		return "/ia/lending-evidence/?tab=conclusions&state=" + state + open, label
	case begins("ia.report."):
		if event == "ia.report.school_brief" {
			if id != "" {
				return "/impact-briefs/" + id + "/", "Open School Brief"
			}
			return "/todos", "Open To-Do"
		}
		if !country && role != "regionalvicepresident" {
			return home, homeLabel
		}
		if id != "" && lower == "impactreport" {
			anchor := map[string]string{"ia.report.released": "#recommendations", "ia.report.recommendation_responded": "#recommendations",
				"ia.report.donor_decided": "#releases", "ia.report.donor_approval_requested": "#releases"}[event]
			label := map[string]string{"ia.report.review_requested": "Review Report", "ia.report.donor_approval_requested": "Review Donor Version",
				"ia.report.released": "Read Report"}[event]
			if label == "" {
				label = "Open Report"
			}
			return "/ia/impact-reports/" + id + "/" + anchor, label
		}
		return "/ia/impact-reports/", "Open Impact Reports"
	case event == "partner_user_setup_required":
		return "/admin-panel/users#partner-directory-title", "Configure Partner Users"
	case event == "school_cluster_membership_changed", event == "school_cross_district_cluster":
		return under("/schools", id), "View School"
	case event == "school_ownership_transferred":
		return under("/schools", id), "Review Transfer"
	case event == "district_portfolio_transferred":
		return "/team-planning-oversight/?view=coverage", "Review Portfolio Change"
	case event == "target_reconciliation_required":
		return "/ownership-transfers/", "Reconcile Targets"
	case event == "fy_planning_opened":
		return "/planning", "Plan Next FY Activities"
	case event == "cluster_meeting_scheduled", event == "school_visit_scheduled":
		return under("/my-plan", id), "View in My Plan"
	case event == "project_school_added", event == "project_school_assigned":
		if kind == "Project" {
			return under("/projects", id), "Plan Project Activities"
		}
		return "/projects", "Plan Project Activities"
	case begins("admin_ops."):
		switch {
		case event == "admin_ops.incident.detected" && id != "":
			return "/admin-ops/incidents/" + id, "Open Incident"
		case event == "admin_ops.ticket.created":
			return "/admin-ops/support", "Triage Ticket"
		case event == "admin_ops.ticket.resolved":
			return "/support", "View Your Report"
		case event == "admin_ops.work_item.due":
			return "/admin-ops/my-plan", "Open Admin My Plan"
		}
		return "/admin-ops/my-plan", "Open Platform Operations"
	case event == "outbox.dead_letter":
		return "/system-health", "Open System Health"
	case kind == "bulk_completion_batch" && id != "":
		return "/uploads/bulk-completion/batch/" + id, "Open the upload"
	case kind == "pulse_survey" && id != "":
		return "/pulse/" + id, "Answer the survey"
	case kind == "pd_request" && id != "":
		return "/my-professional-development/request?id=" + id, "Open Request"
	case begins("country_priorities."):
		return "/target-distribution", "Open Target Distribution"
	case begins("target_allocation."):
		switch {
		case role == "cceo":
			return "/my-targets", "View My Priorities"
		case role == "program lead":
			return "/target-distribution/team", "Open Team Distribution"
		case country:
			return "/target-distribution", "Open Target Distribution"
		}
		return "/my-targets", "View My Targets"
	case event == "bt.loan_report.monthly":
		return "/loans?report_month=" + id, "Open Monthly Loan Report"
	case begins("bt.loan_application"), begins("bt.loan_repayment"):
		return "/loans", "Open Loan Tracking"
	case begins("bt."):
		return "/business-transformation", "Open " + homecountry.Name + " Portfolio"
	case event == "team_target_staff_at_risk":
		return "/team-targets", "Review Team Targets"
	case event == "team_target_own_at_risk":
		return "/my-targets", "Open My Targets"
	case event == "planning_recruit_schools":
		return "/my-plan", "Open My Plan"
	case begins("catchup_plan_"):
		return "/my-targets", "Open Catch-Up Plan"
	case begins("leadership_escalation_"):
		return "/escalations", "Open Escalation"
	case event == "cd_flag_raised":
		return "/quality-checks", "Respond to Flag"
	case event == "monthly_team_request_submitted":
		return "/budget", "Review Team Request"
	case event == "monthly_fund_request_followed_plan":
		if is("countrydirector", "admin") {
			return "/budget", "View Team Request"
		}
		return "/accounts/monthly-request", "View Monthly Request"
	case event == "annual_budget_submitted":
		return "/work-plan?view=fy", "Review Work Plan"
	case event == "annual_budget_returned":
		return "/work-plan?view=fy", "Fix Work Plan"
	case begins("annual_budget_"):
		return "/country-budget", "Open Annual Budget"
	case event == "activity_cost_review_requested":
		return "/cost-settings?tab=cost-reviews", "Review Cost Request"
	case begins("strategic_reserve."):
		return "/cost-settings?tab=strategic-reserve", "Open Strategic Reserve"
	case event == "strategy_note_issued":
		return "/dashboard", "Open Strategic Guidance"
	case event == "cce_training_feedback_shared":
		return opening("/cce-leadership/feedback", id), "Acknowledge Feedback"
	case event == "cce_report_submitted":
		return opening("/cce-leadership/reports", id), "Review Report"
	case event == "cce_report_reviewed":
		return opening("/cce-leadership/reports", id), "Open Monthly Report"
	}
	return linkByRole(event, lower, id, role, weekly)
}

// linkByRole is the resolver's second half: one event, a page per role.
func linkByRole(event, kind, id, role, weekly string) (string, string) {
	is := func(roles ...string) bool { return Among(role, roles...) }
	switch event {
	case "fiscal_year_priority_setting":
		switch {
		case is("humanresources", "admin"):
			return "/hr/performance-cycle", "Open Priority Cycle"
		case is("regionalvicepresident", "countrydirector"):
			return "/strategic-priorities", "Set Strategic Priorities"
		}
		return "/my-performance", "Set My Priorities"
	case "critical_school_ssa":
		switch {
		case is("cceo", "partnerfieldofficer", "projectcoordinator"):
			return "/planning", "Open Planning"
		case is("program lead", "projectleader"):
			return "/programme-rollout?view=ssa", "Open SSA Rollout"
		case is("countrydirector"):
			return "/country-profile?tab=ssa", "Open Country Profile"
		case is("regionalvicepresident"):
			return "/country-profile?tab=schools&show=declined", "Open Country Profile"
		case is("humanresources"):
			return "/dashboard", "View Performance Risks"
		}
	case "partner_scheduled_activity":
		switch {
		case is("partnerfieldofficer"):
			return "/my-plan", "Partner My Plan"
		case is("cceo"):
			return "/my-plan", "Staff My Plan"
		case is("program lead", "projectleader"):
			return "/partner-oversight/", "Open Partner Oversight"
		case is("projectcoordinator"):
			return "/my-plan", "Open My Plan"
		}
	case "evidence_returned":
		switch {
		case is("cceo", "partnerfieldofficer"):
			return under("/my-plan", id), "Fix Evidence"
		case is("program lead", "projectcoordinator", "projectleader"):
			return "/evidence/?tab=returned", "Review Evidence"
		}
	case "fund_request_approved":
		if is("accountant") {
			return "/disbursements", "Disburse Funds"
		}
		return "/fund-requests/weekly", "View Fund Request"
	case "weekly_fund_request_submitted":
		return under("/fund-requests/weekly", id), "Review Fund Request"
	case "weekly_fund_request_returned":
		return under("/fund-requests/weekly", id), "Fix Fund Request"
	case "weekly_fund_request_approved":
		return under("/fund-requests/weekly", id), "View Approved Request"
	case "weekly_fund_request_taken_back":
		if id == "" {
			return "/fund-requests/weekly", "View Fund Requests"
		}
		return under("/fund-requests/weekly", id), "Send Fund Request"
	case "weekly_fund_request_ready", "fund_request_sent_to_accountant":
		return "/disbursements", "Disburse Funds"
	case "weekly_fund_request_disbursed", "fund_request_disbursed":
		return "/fund-requests/weekly", "Confirm Receipt"
	case "fund_request_returned":
		return "/fund-requests/weekly", "Fix Fund Request"
	case "activity_submitted_for_review":
		if kind == "activity" {
			return opening("/pl/review-queue", id), "Review Completion"
		}
		return "/pl/review-queue", "Review Completion"
	case "activity_returned_by_pl":
		return "/my-plan/" + id, "Fix and Resubmit"
	case "school_visit_requested":
		return "/planning/visit-requests", "Decide on Visit Request"
	case "school_visit_approved", "school_visit_declined":
		return "/planning/visit-requests", "View Visit Request"
	case "accountability_cleared":
		return under(weeklyRequests, id), "View Accountability"
	case "activity_ia_verified":
		return "/my-plan/" + id, "View Activity"
	case "activity_submitted_for_verification":
		if id == "" {
			return "/ia/verification/", "Verify Activity"
		}
		return "/ia/verification/" + id + "/", "Verify Activity"
	case "ia_verification_digest":
		return "/ia/verification/", "Open Verification Queue"
	case "accountability_pl_approved":
		return under("/fund-requests/weekly", weekly), "View Accountability"
	case "accountability_pl_returned":
		return under("/fund-requests/weekly", weekly), "Fix Accountability"
	case "reimbursement_due":
		return "/my-plan/" + id + "/confirm-reimbursement-receipt", "Confirm Reimbursement"
	case "leave_requested":
		if kind == "leave" && id != "" {
			return "/leave/approvals?id=" + id, "Review Leave Request"
		}
		return "/leave/approvals", "Review Leave Request"
	case "leave_approved":
		return "/personal-time-off/", "View Leave Request"
	case "leave_rejected":
		return "/personal-time-off/", "View Leave Status"
	case "leave_returned":
		return "/personal-time-off/", "Update Leave Request"
	case "account_lockout":
		return "/admin-panel/users/" + id, "Unlock Account"
	case "core_school_assigned":
		return "/core-schools", "Open Core School"
	case "activity_closed":
		return under("/my-plan", id), "Open Activity"
	case "field_debrief_routed", "field_debrief_clarification_requested", "field_debrief_clarification_response",
		"field_debrief_recommendation_reviewed", "field_debrief_action_update", "field_debrief_peer_solution",
		"field_debrief_peer_solution_endorsed", "field_debrief_peer_solution_classified", "field_debrief_recurring_issue":
		return "/debriefs/" + id, "Open Debrief"
	case "field_debrief_recurring_issue_escalated":
		return "/debriefs", "View Recurring Field Issues"
	default:
		return linkByRecord(kind, id, role)
	}
	return "/dashboard", "View Dashboard"
}

func linkByRecord(kind, id, role string) (string, string) {
	switch kind {
	case "school":
		return under("/schools", id), "Open School"
	case "cluster":
		return under("/clusters", id), "Open Cluster"
	case "activity":
		return under("/my-plan", id), "Open Activity"
	case "message":
		return "/messages/" + id, "Open Chat"
	case "weeklyfundrequest", "fundrequest", "advancerequest":
		if role == "accountant" {
			return "/disbursements", "Open Finance Queue"
		}
		if kind == "weeklyfundrequest" {
			return under("/fund-requests/weekly", id), "Open Fund Request"
		}
		return "/fund-requests/weekly", "Open Fund Request"
	case "leave":
		if Among(role, "program lead", "countrydirector", "regionalvicepresident", "humanresources", "admin") {
			if id == "" {
				return "/leave/approvals", "Review Leave"
			}
			return "/leave/approvals?id=" + id, "Review Leave"
		}
		return "/personal-time-off/", "Open Leave"
	case "project":
		return under("/projects", id), "Open Project"
	case "monthlyworkplanbudget":
		return "/country-budget", "Open General Budget"
	}
	return "/dashboard", "View Dashboard"
}

// programLeadLink is a record of the Regional Program Lead's pages.
func programLeadLink(kind, id string) (string, string) {
	page, ok := map[string][2]string{"observation": {"quality", "Open Observation"}, "review": {"reviews", "Open Review"}, "coaching": {"people", "Open Coaching"},
		"practice": {"practices", "Open Good Practice"}, "report": {"reports", "Open Report"}}[kind]
	switch kind {
	case "weights":
		return "/regional/program/performance", "Open Performance Areas"
	case "advice":
		return "/regional/program/advice", "Open Recommendations"
	case "need":
		return "/regional/program/people?tab=needs", "Open Staff Development"
	case "rubric":
		return "/regional/program/quality?tab=rubrics", "Open Rubrics"
	}
	if !ok || id == "" {
		return "/regional/program/follow-ups", "Open Follow-ups"
	}
	return "/regional/program/" + page[0] + "/" + orgstructure.LongID(id), page[1]
}
