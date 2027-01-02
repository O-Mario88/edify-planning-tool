package systemhealth

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

// exception is one line of the Operational Exception Ledger: what is wrong
// when its count is above nought, and the reading that counts it.
type exception struct {
	title, about, unit, href, count string
}

// Readings the ledger's counts share. liveActivity is an activity not
// deleted; operatingSchool a school that is open.
const (
	liveActivity    = `a.deleted_at IS NULL`
	operatingSchool = `s.deleted_at IS NULL AND s.operational_status = ANY(@operating)`

	// homeDistrict is the district the person of a visit day (b), named by
	// their profile or their account, is based in.
	homeDistrict = `(SELECT NULLIF(p.primary_district_id, '') FROM staff_profile p WHERE p.deleted_at IS NULL
        AND (p.id = b.responsible_user OR p.user_id = b.responsible_user) LIMIT 1)`

	// dayMembers are a visit day's activities still on it.
	dayMembers = `(SELECT count(*) FROM activity a WHERE a.daily_visit_batch_id = b.id AND a.deleted_at IS NULL AND a.status <> 'cancelled')`

	// visitDay is a visit day (b) with a school visit on it. The daily
	// target is a number of schools to visit, so a day of trainings or
	// meetings alone has none to fall short of.
	visitDay = `EXISTS (SELECT 1 FROM activity a WHERE a.daily_visit_batch_id = b.id AND a.deleted_at IS NULL AND a.status <> 'cancelled'
      AND a.activity_type = ANY(@day_types))`

	// routedSchools are the schools a visit day's route is drawn through
	// (apps.routes.engine): each school once, by staff school visits alone.
	// The day's own count also holds its trainings, meetings and other visits.
	routedSchools = `(SELECT count(DISTINCT a.school_id) FROM activity a WHERE a.daily_visit_batch_id = b.id AND a.deleted_at IS NULL
      AND a.status <> 'cancelled' AND a.activity_type = 'school_visit' AND a.delivery_type = 'staff')`

	// liveWeek is what a week's fundable lines come to now
	// (apps.fund_requests.fundable.fundable_lines).
	liveWeek = `COALESCE((SELECT sum(l.amount) FROM activity_schedule_cost_line l JOIN activity a ON a.id = l.activity_id
      WHERE l.planned_date BETWEEN w.week_start_date AND w.week_end_date AND l.responsible_user = w.responsible_user
        AND NOT a.cost_missing AND a.deleted_at IS NULL AND a.scheduled_date IS NOT NULL AND l.amount <> 0
        AND a.status <> ALL(@unfundable) AND a.delivery_type <> 'partner'
        AND NOT (a.facilitating_partner_id IS NOT NULL AND COALESCE(l.line_item_type, '') = 'facilitation')
        AND NOT (a.school_id IS NOT NULL AND COALESCE(l.line_item_type, '') = 'transport'
          AND (a.end_date IS NULL OR a.planned_date IS NULL OR a.end_date <= a.planned_date))
        AND NOT (COALESCE(l.line_item_type, '') = 'accommodation' AND l.vendor_paid)
        AND NOT EXISTS (SELECT 1 FROM advance_request r WHERE r.budget_line_id = l.id AND r.status = ANY(@moved))), 0)`
)

func activitiesWhere(where string) string {
	return `SELECT count(*) FROM activity a WHERE ` + liveActivity + ` AND ` + where
}

func schoolsWhere(where string) string {
	return `SELECT count(*) FROM school s WHERE ` + operatingSchool + ` AND ` + where
}

// daysWhere counts the route batches of visit days from today on.
func daysWhere(where string) string {
	return `SELECT count(*) FROM daily_visit_route_batch r LEFT JOIN daily_visit_batch b ON b.id = r.cost_batch_id
      WHERE r.visit_date >= @today AND ` + where
}

// ledger is the page's checks in its order. The costs missing their lines
// are counted by adminpanel, which shows the same figure on its dashboard.
var ledger = []exception{
	{"Schools without cluster assignments", "Schools that are standalone and not part of an operational region cluster.", "School", "",
		schoolsWhere(`s.cluster_status = 'unclustered'`)},
	{"Scheduled activities missing budget lines", "Activity budget items must carry cost setting references.", "Item", "", ""},
	{"Activities stuck in Planning phase", "Activities marked as Planned that have not transitioned to execution.", "Item", "",
		activitiesWhere(`a.status = 'planned'`)},
	{"Partner work missing from My Plan", "Work assigned to partner that has not yet been scheduled by them.", "Item", "",
		activitiesWhere(`a.status = 'assigned_to_partner'`)},
	{"Completed activities with missing evidence", "Executed work lacking required visit confirmation attachments.", "Item", "",
		activitiesWhere(`a.status = ANY(@achieved) AND a.evidence_status <> 'accepted'`)},
	{"Completed activities missing Salesforce ID", "Completed activities that have not been linked to Salesforce database logs.", "Item", "",
		activitiesWhere(`a.status = ANY(@achieved) AND a.salesforce_activity_id = ''`)},
	{"Skipped IA verification", "Closed activities that bypassed the IA quality check step.", "Alert", "",
		activitiesWhere(`a.status = 'closed' AND NOT EXISTS (SELECT 1 FROM closure_checklist c WHERE c.activity_id = a.id AND c.ia_verified)`)},
	{"Accounts clearance processed before IA verification", "Activities where finance release or reimbursement claim was cleared before IA review.", "Item", "",
		activitiesWhere(`a.status NOT IN ('ia_verified', 'accountant_confirmed', 'closed')
        AND EXISTS (SELECT 1 FROM closure_checklist c WHERE c.activity_id = a.id AND c.accounts_cleared AND c.finance_required)`)},
	{"Closed activities with NetSuite ID missing", "Closed activities missing a reconciled finance expense reference.", "Item", "",
		activitiesWhere(`a.status = 'closed' AND NOT EXISTS (SELECT 1 FROM completed_activity_snapshot c
        WHERE c.activity_id = a.id AND c.netsuite_expense_id IS NOT NULL)`)},
	{"Closed activities missing from analytics", "Closed activities that have not been published to report targets database.", "Item", "",
		activitiesWhere(`a.status = 'closed' AND NOT EXISTS (SELECT 1 FROM analytics_publish_record c WHERE c.activity_id = a.id AND c.status = 'published')`)},
	{"Salesforce-complete activities missing from the IA queue", "Activity has a Salesforce ID but never reached IA verification.", "Item", "",
		activitiesWhere(`a.salesforce_activity_id <> ''
        AND a.status IN ('in_progress', 'completion_started', 'evidence_uploaded', 'evidence_accepted', 'salesforce_id_required')`)},
	{"IA-cleared money activities missing from the finance queue", "IA verified with money attached but no accountability/payment queue entry.", "Item", "",
		activitiesWhere(`a.status = 'ia_verified' AND a.delivery_type = 'staff'
        AND EXISTS (SELECT 1 FROM activity_schedule_cost_line l WHERE l.activity_id = a.id)
        AND NOT EXISTS (SELECT 1 FROM advance_request r WHERE r.activity_id = a.id)`)},
	{"Over-spend accountability without a reimbursement", "Accepted spend exceeds the advance but no reimbursement was generated.", "Item", "",
		`SELECT count(*) FROM advance_request r WHERE r.status = 'accounted' AND r.accounted_amount > r.disbursed_amount AND r.reimbursed_amount IS NULL`},
	{"Finance-cleared activities not closed", "Accounting is terminal but the activity never passed the closure gate.", "Item", "",
		activitiesWhere(`a.status NOT IN ('closed', 'completed', 'returned_by_ia')
        AND EXISTS (SELECT 1 FROM advance_request r WHERE r.activity_id = a.id AND r.status IN ('accounted', 'reimbursed'))`)},
	{"Special Project activities missing intervention context", "Project-linked activity types that require a focus intervention have none.", "Item", "",
		activitiesWhere(`a.status <> ALL(@idle) AND a.project_id <> '' AND COALESCE(a.focus_intervention, '') = ''
        AND COALESCE(a.purpose_intervention, '') = '' AND NOT a.ssa_collection_expected`)},
	{"Leadership actions without an accountable owner", "Open field-debrief actions with no owner set.", "Item", "",
		`SELECT count(*) FROM daily_debrief_action d WHERE d.status IN ('open', 'assigned', 'accepted', 'in_progress') AND COALESCE(d.owner_user_id, '') = ''`},
	{"Duplicate partner payments", "More than one payment recorded for a single activity.", "Item", "",
		`SELECT count(*) FROM (SELECT 1 FROM partner_payment GROUP BY activity_id HAVING count(*) > 1) d`},
	{"Partner activities paid without a payment ledger row", "The activity reads paid but no partner payment is recorded.", "Item", "",
		activitiesWhere(`a.delivery_type = 'partner' AND a.payment_status = 'paid' AND NOT EXISTS (SELECT 1 FROM partner_payment p WHERE p.activity_id = a.id)`)},
	{"Current-FY SSA readiness satisfied by a prior-FY record", "School reads done or partner assigned with no current-FY SSA behind it.", "Item", "",
		schoolsWhere(`s.current_fy_ssa_status IN ('done', 'partner_assigned') AND NOT EXISTS (SELECT 1 FROM ssa_record r
        WHERE r.school_id = s.id AND r.fy = @fy AND r.deleted_at IS NULL AND r.verification_status IN ('confirmed', 'pending'))`)},
	{"Demo/seed data on production database", "The database is stamped production but carries the demo-seed marker or test accounts. Local data must never reach the live system.", "Item", "",
		`SELECT CASE WHEN EXISTS (SELECT 1 FROM environment_stamp WHERE id = 1 AND environment = 'production')
       THEN (SELECT count(*) FROM environment_stamp WHERE id = 1 AND seeded_demo_at IS NOT NULL)
          + (SELECT count(*) FROM "user" WHERE deleted_at IS NULL AND email LIKE '%@edify.test') ELSE 0 END`},
	{"Environment stamp missing", "This database has no environment identity stamp, so the guard between local and production data cannot protect it.", "Missing", "",
		`SELECT (NOT EXISTS (SELECT 1 FROM environment_stamp WHERE id = 1))::int`},
	{"Clustered schools excluded from Planning", "Clustered schools whose readiness state keeps them out of the Planning workspace.", "School", "",
		schoolsWhere(`s.cluster_status = 'clustered' AND s.planning_readiness <> ALL(@plannable)`)},
	{"Clustered schools missing a cluster link", "Schools marked clustered with no cluster reference or no cluster assignment row.", "School", "",
		schoolsWhere(`s.cluster_status = 'clustered' AND NOT EXISTS (SELECT 1 FROM cluster c WHERE c.id = s.cluster_id AND c.deleted_at IS NULL AND c.status = 'active')`)},
	// A school a Partner supports stays on Staff Planning (owner, 2026-09-23),
	// so that it does is no longer counted as an exception.
	{"Partner work invisible to any partner", "Active assignments whose partner has no account to sign in with, its own or a team member's, plus partner activities with no partner set.", "Item", "",
		`SELECT (SELECT count(*) FROM partner_assignment p JOIN partner o ON o.id = p.partner_id
          WHERE o.user_id IS NULL AND NOT EXISTS (SELECT 1 FROM partner_member m WHERE m.partner_id = o.id AND m.active AND m.user_id IS NOT NULL)
            AND (p.status = ANY(@partner_pending) OR p.status = 'partner_scheduled'))
      + (` + activitiesWhere(`a.delivery_type = 'partner' AND COALESCE(a.assigned_partner_id, '') = ''`) + `)`},
	{"Partner-scheduled work missing from Partner Plan", "Partner-scheduled activities whose assigned partner has no user link to view them.", "Item", "",
		activitiesWhere(`a.delivery_type = 'partner' AND a.status = 'partner_scheduled' AND a.assigned_partner_id <> ''
        AND NOT EXISTS (SELECT 1 FROM partner p WHERE p.id = a.assigned_partner_id AND p.user_id IS NOT NULL)`)},
	{"Partner activities with no staff monitor", "Partner-delivered activities invisible to staff My Plan monitoring.", "Item", "",
		activitiesWhere(`a.delivery_type = 'partner' AND COALESCE(a.monitored_by_staff_id, '') = ''`)},
	{"Scheduled staff activities with no owner", "Scheduled staff-delivery activities with no responsible staff, so in nobody's My Plan.", "Item", "",
		activitiesWhere(`a.delivery_type = 'staff' AND a.status = 'scheduled' AND COALESCE(a.responsible_staff_id, '') = ''`)},
	{"Cluster activities not linked to a cluster", "Cluster meetings/trainings that carry no cluster reference.", "Item", "",
		activitiesWhere(`a.activity_type LIKE 'cluster%' AND a.cluster_id IS NULL`)},
	{"Project schools with no project activity this FY", "Schools assigned to a project that have no project activity planned, so missing from the Project Coordinator's planning.", "School", "",
		schoolsWhere(`EXISTS (SELECT 1 FROM project_school_assignment p WHERE p.school_id = s.id)
        AND NOT EXISTS (SELECT 1 FROM activity a WHERE a.school_id = s.id AND a.deleted_at IS NULL AND a.fy = @fy AND a.project_id <> '')`)},
	{"Project activities with no responsible staff", "Project-linked activities that no staff member owns.", "Item", "",
		activitiesWhere(`a.project_id <> '' AND COALESCE(a.responsible_staff_id, '') = ''`)},
	{"Budget lines missing a Cost Catalogue reference", "Cost lines with no catalogue id or version, so pricing cannot be audited.", "Line", "",
		`SELECT count(*) FROM activity_schedule_cost_line l JOIN activity a ON a.id = l.activity_id
      WHERE a.deleted_at IS NULL AND (COALESCE(l.catalogue_id, '') = '' OR l.catalogue_version IS NULL)`},
	{"Active-plan activities with no planned date", "Scheduled, partner-scheduled or in-progress activities missing a planned date.", "Item", "",
		activitiesWhere(`a.planned_date IS NULL AND a.status IN ('scheduled', 'partner_scheduled', 'in_progress')`)},
	{"Terminal-status activities still in the My Plan feed", "Terminal-status activities still returned by the My Plan feed.", "Item", "",
		activitiesWhere(`a.fy = @fy AND a.status = ANY(@in_feed)`)},
	{"Confirmed weekly requests drifted from their activities", "Weekly fund requests past the draft stage whose activity budget lines no longer sum to the confirmed total. A schedule change after approval needs reconciliation, not a silent rewrite.", "Item", "",
		`SELECT count(*) FROM weekly_fund_request w WHERE w.status IN ('submitted_to_pl', 'submitted_to_cd', 'submitted_to_rvp', 'confirmed_for_advance') AND ` + liveWeek + ` <> w.total_amount`},
	{"School visits missing a Daily Visit Batch", "Staff-conducted school visits should always be priced through a shared day's Daily Visit Batch, never in isolation.", "Item", "",
		activitiesWhere(`a.activity_type = ANY(@day_types) AND a.daily_visit_batch_id IS NULL AND a.delivery_type = 'staff' AND a.planned_date IS NOT NULL
        AND a.school_id IS NOT NULL AND a.status IN ('planned', 'scheduled', 'rescheduled', 'in_progress')`)},
	{"Daily Visit Batch mixing primary/secondary districts", "A day that crosses from the primary district into a secondary one is Mixed and must be priced at the secondary district's rates.", "Item", "",
		`SELECT count(*) FROM (SELECT b.id, ` + homeDistrict + ` AS home FROM daily_visit_batch b WHERE b.district_type IS DISTINCT FROM 'secondary') b
      WHERE EXISTS (SELECT 1 FROM activity a JOIN school s ON s.id = a.school_id JOIN district d ON d.id = s.district_id
        WHERE a.daily_visit_batch_id = b.id AND a.deleted_at IS NULL AND a.status <> 'cancelled'
          AND CASE WHEN b.home IS NULL THEN d.district_type = 'secondary' ELSE d.id <> b.home END)`},
	{"Daily Visit Batch activity missing cost breakdown", "Every batch-linked school visit should carry its Transport/Lunch(/Accommodation/Dinner) component lines, not a lump total.", "Item", "",
		activitiesWhere(`a.daily_visit_batch_id IS NOT NULL AND a.status <> 'cancelled' AND NOT EXISTS (SELECT 1 FROM activity_schedule_cost_line l WHERE l.activity_id = a.id)`)},
	{"Daily Visit Batch school count out of sync", "The batch's stored school count no longer matches its live active members, so a recalculation was skipped.", "Item", "",
		`SELECT count(*) FROM daily_visit_batch b, LATERAL ` + dayMembers + ` m(n) WHERE m.n > 0 AND m.n <> b.school_count`},
	{"Under-target Daily Visit Batch missing a reason", "A batch scheduled below the Country Director's daily school-visit target should always carry the staff member's reason.", "Item", "",
		`SELECT count(*) FROM daily_visit_batch b WHERE b.school_count < b.required_target_snapshot AND COALESCE(b.reason, '') = '' AND ` + visitDay},
	{"Daily Visit Batch changed after approval", "A batch whose weekly fund request has already left draft status should never have its member schools change. It needs reconciliation.", "Item", "",
		`SELECT count(*) FROM daily_visit_batch b, LATERAL ` + dayMembers + ` m(n) WHERE m.n > 0 AND m.n <> b.school_count
      AND EXISTS (SELECT 1 FROM weekly_fund_request w WHERE w.responsible_user = b.responsible_user
        AND b.visit_date BETWEEN w.week_start_date AND w.week_end_date AND w.status <> 'pending_responsible_confirmation')`},
	{"Cost Catalogue missing Daily Visit Batch rates", "The active catalogue must define every primary/secondary daily rate (transport, lunch, accommodation, overnight dinner) used for shared visit-day pricing.", "Item", "",
		`SELECT count(*) FROM unnest(@day_rates::text[]) k WHERE k NOT IN (SELECT c.key FROM cost_setting c WHERE c.catalogue_id = (SELECT id FROM cost_catalogue
      WHERE country = @country AND kind = 'operational' AND status = 'published' AND is_active ORDER BY fy DESC, version DESC LIMIT 1))`},
	{"Districts missing primary/secondary classification", "A visit is priced by where its traveller is based. The district's own mark is used only for field staff with no primary district on their profile, and only while there are any does an unmarked district matter.", "Item", "/admin-panel/region-district-setup",
		`SELECT count(*) FROM district WHERE district_type IS NULL AND EXISTS (SELECT 1 FROM staff_profile p JOIN "user" u ON u.id = p.user_id
      WHERE p.deleted_at IS NULL AND u.deleted_at IS NULL AND u.is_active AND COALESCE(p.primary_district_id, '') = ''
        AND CASE WHEN cardinality(u.roles) > 0 THEN u.roles && @home_roles ELSE u.active_role = ANY(@home_roles) END)`},
	{"Planned visit days without a route batch", "Upcoming staff visit days whose cost batch has no Route Intelligence twin.", "Day", "",
		`SELECT count(*) FROM (SELECT DISTINCT b.responsible_user, b.visit_date FROM activity a JOIN daily_visit_batch b ON b.id = a.daily_visit_batch_id
        WHERE ` + liveActivity + ` AND a.activity_type = 'school_visit' AND a.delivery_type = 'staff' AND a.status NOT IN ('cancelled', 'not_planned', 'rejected')
          AND (a.scheduled_date AT TIME ZONE @zone)::date >= @today
      EXCEPT SELECT responsible_user, visit_date FROM daily_visit_route_batch WHERE visit_date >= @today) d`},
	{"Schools missing coordinates with weak address data", "No coordinates, no structured sub-county/parish and no shipping address. Route estimates for these schools need a location cleanup.", "School", "",
		`SELECT count(*) FROM school s WHERE s.deleted_at IS NULL AND (s.latitude IS NULL OR s.longitude IS NULL)
      AND s.parish_id IS NULL AND s.sub_county_id IS NULL AND COALESCE(s.shipping_address, '') = ''`},
	{"Visit days mixing primary and secondary districts", "A day that crosses from the primary district into a secondary one is Mixed: allowed, and paid at the secondary district's transport rate.", "Day", "",
		daysWhere(`EXISTS (SELECT 1 FROM route_validation_issue i WHERE i.batch_id = r.id AND i.code = 'mixed_district_types')`)},
	{"Route load exceeds the working day", "Estimated travel + visit + buffer time is more than the 8h field day. Reduce schools or split the day.", "Day", "", daysWhere(`NOT r.feasible`)},
	{"Days below the CD daily target without a reason", "Fewer schools than the Country Director's required visits per day and no recorded justification.", "Day", "",
		daysWhere(`r.school_count < r.target_snapshot AND btrim(COALESCE(b.reason, '')) = ''`)},
	{"Cost batch and route batch school counts differ", "The route of a visit day was drawn through another number of schools than the day's school visits now have.", "Batch", "",
		`SELECT count(*) FROM daily_visit_route_batch r JOIN daily_visit_batch b ON b.id = r.cost_batch_id WHERE r.school_count <> ` + routedSchools},
	{"Scheduled visit days with low location confidence", "Route estimate may be inaccurate. Verify sub-county or coordinates before route approval.", "Day", "", daysWhere(`r.confidence IN ('low', 'needs_cleanup')`)},
	{"Schools in another staff member's cluster", "A school belongs to a cluster owned by the person responsible for the school. Moving it across portfolios needs a transfer.", "School", "",
		`SELECT count(*) FROM school s JOIN cluster c ON c.id = s.cluster_id AND c.deleted_at IS NULL WHERE ` + operatingSchool + `
      AND btrim(COALESCE(c.responsible_staff_id, '')) NOT IN ('', btrim(COALESCE(s.account_owner_id, '')))
      AND NOT EXISTS (SELECT 1 FROM staff_profile p WHERE p.deleted_at IS NULL AND btrim(s.account_owner_id) IN (p.id, p.user_id)
        AND btrim(c.responsible_staff_id) IN (p.id, p.user_id))`},
	// Records that make a figure wrong wherever it shows. They are counted
	// here and corrected by the person who owns them, never by the platform.
	{"Finished work without a date", "Work with no date is in no month, quarter or plan, so its totals leave it out.", "Item", "",
		activitiesWhere(workcount.HandedIn("a") + ` AND NOT ` + workcount.Dated("a"))},
	{"Work filed under another fiscal year than its date", "The year runs from 1 October to 30 September. Such work counts in a year it was not done in.", "Item", "",
		activitiesWhere(workcount.Planned("a") + ` AND a.fy <> ` + fiscalYear(workDay))},
	{"Work filed under another month than its date", "Monthly totals and lists disagree about such work.", "Item", "",
		activitiesWhere(workcount.Planned("a") + ` AND a.month <> extract(month FROM ` + workDay + `)`)},
	{"Activities in a state no page knows", "Work in an unknown state is in no total: not planned, done or called off.", "Item", "",
		activitiesWhere(`NOT (a.status = ANY(@known_states))`)},
	{"SSA filed under another fiscal year than its date", "Such an assessment is compared with the wrong year.", "Record", "",
		`SELECT count(*) FROM ssa_record r WHERE r.deleted_at IS NULL AND r.date_of_ssa IS NOT NULL AND r.fy <> ` + fiscalYear(`(r.date_of_ssa AT TIME ZONE @zone)::date`)},
	{"SSA scores outside 0 to 10", "One such score moves every average it is part of.", "Record", "",
		`SELECT count(*) FROM ssa_record r WHERE r.deleted_at IS NULL AND r.average_score NOT BETWEEN 0 AND 10`},
	{"Advances returned beyond what was left", "Money was returned although the receipts and the return together come to more than was paid out. An over-spend is repaid, never returned.", "Item", "",
		`SELECT count(*) FROM advance_request r WHERE COALESCE(r.returned_amount, 0) > 0 AND COALESCE(r.accounted_amount, 0) + r.returned_amount > COALESCE(r.disbursed_amount, 0)`},
}

// workDay is the day an activity counts on: the one it is planned for, else
// the one it was scheduled on.
const workDay = `COALESCE(a.planned_date, (a.scheduled_date AT TIME ZONE @zone)::date)`

// fiscalYear is SQL: the name of the fiscal year day is in. The year that
// ends on 30 September 2027 is 2027.
func fiscalYear(day string) string {
	return `(extract(year FROM ` + day + `) + CASE WHEN extract(month FROM ` + day + `) >= 10 THEN 1 ELSE 0 END)::int::text`
}

// counts reads every one of list's counts in one statement; an entry that is
// counted elsewhere (no query) reads nought.
func (s *Service) counts(ctx context.Context, queries []string, args pgx.NamedArgs) ([]int64, error) {
	parts := make([]string, len(queries))
	for i, q := range queries {
		parts[i] = "0"
		if q != "" {
			parts[i] = "(" + q + ")::bigint"
		}
	}
	var out []int64
	if err := s.db.QueryRow(ctx, "SELECT ARRAY["+strings.Join(parts, ",\n")+"]::bigint[]", args).Scan(&out); err != nil {
		return nil, fmt.Errorf("systemhealth: counting the exceptions: %w", err)
	}
	return out, nil
}
