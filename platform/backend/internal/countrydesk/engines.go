package countrydesk

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// The two rules engines (apps.leadership.services and
// apps.budget_intelligence.services): each detector reads the year's records
// and finds what crossed its threshold.

type finding struct {
	kind, scopeType, scopeID, scopeName string
	recommendation, reason, risk, level string
	confidence                          float64
	suggested, implication, yield       string
	flags                               []string
	metrics                             map[string]any
	amount                              float64
}

type detector func(c *desk.Call, fy string) ([]finding, error)

var (
	operationalDetectors = []detector{recruitmentGaps, staffOverload, partnerPerformance, staffRisk, regionalInvestment}
	financialDetectors   = []detector{unaccountedAdvances, cashVariance, returnedCash, pendingAdvances}
)

func findings(c *desk.Call, fy string, detectors []detector) ([]finding, error) {
	var all []finding
	for _, d := range detectors {
		found, err := d(c, fy)
		if err != nil {
			return nil, err
		}
		all = append(all, found...)
	}
	return all, nil
}

const (
	defaultCapacity = 10
	agedDays        = 14
	materialReturn  = 100_000
	largePending    = 5_000_000
	scopeWidth      = 30
)

// scopeID names what an insight is about within its column's width: an id
// that does not fit keeps its end, the part two ids differ in.
func scopeID(prefix, id string) string {
	if room := scopeWidth - len(prefix); len(id) > room {
		id = id[len(id)-room:]
	}
	return prefix + id
}

func percent(share float64) string         { return fmt.Sprintf("%.0f%%", share*100) }
func places(v float64, digits int) float64 { p := math.Pow10(digits); return math.RoundToEven(v*p) / p }
func ugx(n int64) string                   { return homecountry.Currency + " " + desk.Thousands(n) }

func either(first bool, a, b string) string {
	if first {
		return a
	}
	return b
}

// ── Leadership ─────────────────────────────────────────────────────────────

func recruitmentGaps(c *desk.Call, _ string) ([]finding, error) {
	type row struct {
		ID, Name         string
		Total, Unmatched int
	}
	rows, err := desk.Rows[row](c, `SELECT d.id, d.name, count(*), count(*) FILTER (WHERE s.account_owner_status IS DISTINCT FROM 'matched')
 FROM school s JOIN district d ON d.id = s.district_id WHERE s.deleted_at IS NULL AND s.operational_status IN ('active', 'reopened') GROUP BY d.id, d.name HAVING count(*) >= 5 ORDER BY d.id`)
	var out []finding
	for _, r := range rows {
		share := float64(r.Unmatched) / float64(r.Total)
		if r.Unmatched < 3 || share <= 0.3 {
			continue
		}
		out = append(out, finding{kind: "recruitment", scopeType: "district", scopeID: scopeID("auto:r:", r.ID), scopeName: r.Name,
			recommendation: fmt.Sprintf("Recruit or reassign staff coverage for %s -- %d of %d schools (%s) have no matched staff owner.", r.Name, r.Unmatched, r.Total, percent(share)),
			reason:         fmt.Sprintf("%d/%d schools in this district have no matched account_owner, meaning no staff member is planning support for them.", r.Unmatched, r.Total),
			risk:           either(share > 0.6, "high", "medium"), level: "high", confidence: 0.9,
			suggested: "Recruit new staff for this district or reassign existing staff portfolios.", flags: []string{"coverage_gap"},
			metrics: map[string]any{"total_schools": r.Total, "unmatched_schools": r.Unmatched, "unmatched_pct": places(share, 4)}})
	}
	return out, err
}

func staffOverload(c *desk.Call, fy string) ([]finding, error) {
	type row struct {
		ID, Name      string
		Assigned, Cap int
	}
	rows, err := desk.Rows[row](c, `SELECT a.staff_id, COALESCE(u.name, a.staff_id), count(*)::int, COALESCE(max(cap.max_direct_schools_supported), $2)::int
 FROM staff_school_assignment a LEFT JOIN staff_profile sp ON sp.id = a.staff_id LEFT JOIN "user" u ON u.id = sp.user_id
 LEFT JOIN staff_support_capacity cap ON cap.staff_id = a.staff_id AND cap.fy = $1 GROUP BY a.staff_id, u.name ORDER BY a.staff_id`, fy, defaultCapacity)
	var out []finding
	for _, r := range rows {
		if r.Cap == 0 || r.Assigned <= r.Cap {
			continue
		}
		over := r.Assigned - r.Cap
		out = append(out, finding{kind: "staff_addition", scopeType: "staff", scopeID: scopeID("auto:o:", r.ID), scopeName: r.Name,
			recommendation: fmt.Sprintf("Add supporting staff for %s's portfolio -- carrying %d schools against a capacity of %d (%d over).", r.Name, r.Assigned, r.Cap, over),
			reason:         fmt.Sprintf("%d assigned schools exceeds the %d-school direct-support capacity set for FY %s.", r.Assigned, r.Cap, fy),
			risk:           either(float64(over) > float64(r.Cap)*0.5, "high", "medium"), level: "high", confidence: 0.9,
			suggested: "Add a staff member to this portfolio or route new schools to partners.", flags: []string{"capacity_overload"},
			metrics: map[string]any{"assigned_schools": r.Assigned, "capacity": r.Cap, "overload": over}})
	}
	return out, err
}

func partnerPerformance(c *desk.Call, fy string) ([]finding, error) {
	type row struct {
		ID, Name                  string
		Total, Returned, Verified int
	}
	rows, err := desk.Rows[row](c, `SELECT a.assigned_partner_id, COALESCE(p.name, a.assigned_partner_id), count(*), count(*) FILTER (WHERE a.ia_verification_status = 'returned'),
  count(*) FILTER (WHERE a.ia_verification_status = 'confirmed') FROM activity a LEFT JOIN partner p ON p.id = a.assigned_partner_id
 WHERE a.fy = $1 AND a.assigned_partner_id IS NOT NULL AND a.deleted_at IS NULL GROUP BY a.assigned_partner_id, p.name HAVING count(*) >= 4 ORDER BY a.assigned_partner_id`, fy)
	var out []finding
	for _, r := range rows {
		share := float64(r.Returned) / float64(r.Total)
		switch {
		case share > 0.25:
			f := finding{kind: "partner", scopeType: "partner", scopeID: scopeID("auto:pr:", r.ID), scopeName: r.Name,
				recommendation: fmt.Sprintf("Review partnership with %s -- %d of %d activities (%s) returned by IA this FY.", r.Name, r.Returned, r.Total, percent(share)),
				reason:         fmt.Sprintf("IA return rate of %s on %d activities indicates a quality or training gap.", percent(share), r.Total),
				risk:           either(share > 0.4, "high", "medium"), level: "medium", confidence: 0.65,
				suggested: "Schedule a partner retraining session or place the MOU under review.", flags: []string{"high_return_rate"},
				metrics: map[string]any{"total": r.Total, "returned": r.Returned, "return_rate": places(share, 4)}}
			if r.Total >= 8 {
				f.level, f.confidence = "high", 0.85
			}
			out = append(out, f)
		case r.Total >= 6 && r.Returned == 0 && float64(r.Verified)/float64(r.Total) > 0.8:
			out = append(out, finding{kind: "partner", scopeType: "partner", scopeID: scopeID("auto:po:", r.ID), scopeName: r.Name,
				recommendation: fmt.Sprintf("Consider expanding %s's coverage -- %d of %d activities IA-verified this FY with zero returns.", r.Name, r.Verified, r.Total),
				reason:         "Sustained zero-return, high-verification performance signals capacity for a larger portfolio.",
				risk:           "low", level: "medium", confidence: 0.7,
				suggested: "Discuss expanded coverage districts with this partner at the next MOU review.", flags: []string{"expansion_candidate"},
				metrics: map[string]any{"total": r.Total, "verified": r.Verified}})
		}
	}
	return out, err
}

// staffRisk names a person under an improvement plan. Employee-relations
// cases are logged without a named subject, so they are only counted.
func staffRisk(c *desk.Call, _ string) ([]finding, error) {
	type row struct{ ID, Name, Cause, Status string }
	rows, err := desk.Rows[row](c, `SELECT h.staff_id, COALESCE(u.name, h.staff_id), h.cause, h.status FROM hr_pip_plan h LEFT JOIN staff_profile sp ON sp.id = h.staff_id
 LEFT JOIN "user" u ON u.id = sp.user_id WHERE h.status IN ('Active', 'Escalated') ORDER BY h.id`)
	if err != nil {
		return nil, err
	}
	var out []finding
	for _, r := range rows {
		out = append(out, finding{kind: aboutPeople, scopeType: "staff", scopeID: scopeID("auto:hp:", r.ID), scopeName: r.Name,
			recommendation: fmt.Sprintf("HR leadership review needed for %s: active performance-improvement plan (%s).", r.Name, r.Cause),
			reason:         fmt.Sprintf("Performance-improvement plan is %s with cause '%s'.", strings.ToLower(r.Status), r.Cause),
			risk:           either(r.Status == "Escalated", "critical", "high"), level: "high", confidence: 0.9,
			suggested: "HR to review PIP status and confirm a resolution timeline with the supervisor.", flags: []string{"active_pip"},
			metrics: map[string]any{"status": r.Status}})
	}
	var open, critical int
	if _, err := c.One(`SELECT count(*), count(*) FILTER (WHERE severity = 'critical') FROM hr_relations_case
 WHERE severity IN ('high', 'critical') AND status NOT IN ('Resolved', 'Closed')`, nil, &open, &critical); err != nil {
		return nil, err
	}
	if open > 0 {
		out = append(out, finding{kind: aboutPeople, scopeType: "country", scopeID: "auto:hr_cases_open", scopeName: "Employee Relations",
			recommendation: fmt.Sprintf("%d open high/critical employee-relations case(s) need HR leadership attention.", open),
			reason:         "Employee-relations cases are confidentially logged without a named subject; only the aggregate count is surfaced here.",
			risk:           either(critical > 0, "critical", "high"), level: "high", confidence: 0.95,
			suggested: "HR Director to review the Employee Relations case log directly.", flags: []string{"open_relations_cases"},
			metrics: map[string]any{"open_cases": open, "critical_cases": critical}})
	}
	return out, nil
}

func regionalInvestment(c *desk.Call, fy string) ([]finding, error) {
	year, err := strconv.Atoi(fy)
	if err != nil {
		return nil, nil
	}
	before := strconv.Itoa(year - 1)
	type row struct {
		ID, Name string
		Now      float64
		Before   *float64
	}
	rows, err := desk.Rows[row](c, `SELECT * FROM (SELECT g.id, g.name, avg(r.average_score) FILTER (WHERE r.fy = $1)::float8 AS now, avg(r.average_score) FILTER (WHERE r.fy = $2)::float8 AS before
  FROM region g JOIN school s ON s.region_id = g.id JOIN ssa_record r ON r.school_id = s.id
 WHERE r.deleted_at IS NULL AND r.average_score IS NOT NULL AND r.verification_status = 'confirmed' AND r.fy IN ($1, $2) GROUP BY g.id, g.name) x
 WHERE now IS NOT NULL ORDER BY id`, fy, before)
	var out []finding
	for _, r := range rows {
		delta := 0.0
		if r.Before != nil {
			delta = r.Now - *r.Before
		}
		f := finding{kind: "regional_investment", scopeType: "region", scopeName: r.Name}
		switch {
		case r.Before != nil && delta >= 0.5 && r.Now >= 6.5:
			f.scopeID = scopeID("auto:re:", r.ID)
			f.recommendation = fmt.Sprintf("Consider increased investment in %s -- SSA average rose %+.1f to %.1f this FY.", r.Name, delta, r.Now)
			f.reason = fmt.Sprintf("FY%s average SSA %.1f vs FY%s %.1f shows sustained improvement.", fy, r.Now, before, *r.Before)
			f.risk, f.level, f.confidence, f.flags = "low", "medium", 0.75, []string{"positive_momentum"}
			f.suggested = "Evaluate this region for additional core-school slots or partner capacity."
			f.metrics = map[string]any{"current_avg": places(r.Now, 2), "previous_avg": places(*r.Before, 2), "delta": places(delta, 2)}
		case r.Now < 5.5 || (r.Before != nil && delta <= -0.5):
			f.scopeID = scopeID("auto:rs:", r.ID)
			f.recommendation = fmt.Sprintf("Hold further investment in %s pending support -- SSA average is %.1f", r.Name, r.Now)
			f.reason = "Weak or declining SSA average signals the region needs targeted support before scaling investment."
			f.risk, f.flags = either(r.Now < 4.5, "high", "medium"), []string{"weak_ssa"}
			f.suggested = "Prioritize this region for CD/PL follow-up before approving new investment."
			f.metrics = map[string]any{"current_avg": places(r.Now, 2), "previous_avg": nil}
			if r.Before != nil {
				f.recommendation += fmt.Sprintf(" (%+.1f vs last FY).", delta)
				f.level, f.confidence, f.metrics["previous_avg"] = "medium", 0.7, places(*r.Before, 2)
			} else {
				f.recommendation += " (no prior-FY SSA score)."
				f.level, f.confidence = "low", 0.5
			}
		default:
			continue
		}
		out = append(out, f)
	}
	return out, err
}

// ── Budget ─────────────────────────────────────────────────────────────────

type weekly struct {
	ID        string
	Week      time.Time
	Disbursed int64
	Accounted int64
	Returned  int64
	At        *time.Time
}

func weeks(c *desk.Call, fy, where string, args ...any) ([]weekly, error) {
	return desk.Rows[weekly](c, `SELECT id, week_start_date, COALESCE(disbursed_amount, 0), COALESCE(accounted_amount, 0), COALESCE(returned_amount, 0), disbursed_at
 FROM weekly_fund_request WHERE fy = $1 AND `+where+` ORDER BY week_start_date, id`, append([]any{fy}, args...)...)
}

func (w weekly) finding(kind, prefix string) finding {
	return finding{kind: kind, scopeType: "staff", scopeID: scopeID(prefix, w.ID), scopeName: "Weekly advance " + w.Week.Format(time.DateOnly)}
}

func unaccountedAdvances(c *desk.Call, fy string) ([]finding, error) {
	list, err := weeks(c, fy, `status = 'disbursed' AND disbursed_at < $2 AND accountability_submitted_at IS NULL`, c.Now.AddDate(0, 0, -agedDays))
	var out []finding
	for _, w := range list {
		days := daysSince(c.Now, *w.At)
		f := w.finding("unaccounted_advance", "auto:u:")
		f.recommendation = fmt.Sprintf("Follow up with responsible staff on unaccounted advance of %s (%d days overdue).", ugx(w.Disbursed), days)
		f.reason = fmt.Sprintf("Advance disbursed on %s has no accountability submitted after %d days.", w.At.UTC().Format(time.DateOnly), days)
		f.risk, f.yield, f.level, f.confidence, f.amount = "high", "low", "high", 0.95, float64(w.Disbursed)
		f.implication, f.suggested = "Cash is at risk until accountability is reconciled.", "Request accountability submission or escalate to CD."
		f.flags, f.metrics = []string{"aged_advance", "no_accountability"}, map[string]any{"days_overdue": days, "disbursed": w.Disbursed}
		out = append(out, f)
	}
	return out, err
}

func cashVariance(c *desk.Call, fy string) ([]finding, error) {
	list, err := weeks(c, fy, `accounted_amount IS NOT NULL AND disbursed_amount <> 0`)
	var out []finding
	for _, w := range list {
		gap := w.Accounted - w.Disbursed
		if gap < 0 {
			gap = -gap
		}
		// The platform engine's percentage is rounded before it is read.
		share := places(float64(gap)/math.Abs(float64(w.Disbursed))*100, 2) / 100
		if share <= 0.05 {
			continue
		}
		f := w.finding("cash_variance", "auto:v:")
		f.recommendation = fmt.Sprintf("Review %s variance (%s) on week of %s.", ugx(gap), percent(share), w.Week.Format(time.DateOnly))
		f.reason = fmt.Sprintf("Disbursed %s vs accounted %s.", ugx(w.Disbursed), ugx(w.Accounted))
		f.risk, f.yield, f.level, f.confidence, f.amount = either(share < 0.2, "medium", "high"), "weak", "high", 0.9, float64(gap)
		f.implication, f.suggested = ugx(gap)+" unexplained variance.", "Reconcile with responsible staff; request receipt evidence."
		f.flags = []string{"cash_variance"}
		f.metrics = map[string]any{"disbursed": w.Disbursed, "accounted": w.Accounted, "variance_pct": places(share, 4), "analytics_status": "off_plan"}
		out = append(out, f)
	}
	return out, err
}

func returnedCash(c *desk.Call, fy string) ([]finding, error) {
	list, err := weeks(c, fy, `returned_amount > 0`)
	var out []finding
	for _, w := range list {
		share := 0.0
		if w.Disbursed != 0 {
			share = float64(w.Returned) / float64(w.Disbursed)
		}
		if w.Returned < materialReturn && share <= 0.1 {
			continue
		}
		f := w.finding("returned_cash", "auto:c:")
		f.recommendation = fmt.Sprintf("Review planning accuracy: %s (%s) returned unspent.", ugx(w.Returned), percent(share))
		f.reason = "High returned-cash ratio signals over-budgeting or under-execution."
		f.risk, f.yield, f.level, f.confidence, f.amount = "medium", "weak", "medium", 0.7, float64(w.Returned)
		f.implication, f.suggested = "Cash was idle; opportunity cost on deployment.", "Tighten weekly budgeting for this staff member."
		f.flags, f.metrics = []string{"over_budgeted"}, map[string]any{"returned": w.Returned, "disbursed": w.Disbursed, "returned_pct": places(share, 4)}
		out = append(out, f)
	}
	return out, err
}

func pendingAdvances(c *desk.Call, fy string) ([]finding, error) {
	type row struct {
		User, Name string
		Total      int64
	}
	rows, err := desk.Rows[row](c, `SELECT w.responsible_user, COALESCE(u.name, 'Staff ' || w.responsible_user), sum(w.total_amount)::bigint FROM weekly_fund_request w
 LEFT JOIN "user" u ON u.id = w.responsible_user WHERE w.fy = $1 AND w.status IN ('submitted_to_cd', 'submitted_to_rvp')
 GROUP BY w.responsible_user, u.name HAVING sum(w.total_amount) > $2 ORDER BY w.responsible_user`, fy, int64(largePending))
	var out []finding
	for _, r := range rows {
		out = append(out, finding{kind: "large_pending_advance", scopeType: "staff", scopeID: scopeID("auto:p:", r.User), scopeName: r.Name,
			recommendation: fmt.Sprintf("Expedite approval for %s pending advance concentration.", ugx(r.Total)),
			reason:         "Large pending concentration delays field execution and signals a bottleneck.",
			risk:           "medium", yield: "healthy", level: "high", confidence: 0.85, amount: float64(r.Total),
			implication: "Operational delay risk.", suggested: "Prioritize CD/RVP approval queue.", flags: []string{"approval_bottleneck"},
			metrics: map[string]any{"pending_total": r.Total}})
	}
	return out, err
}
