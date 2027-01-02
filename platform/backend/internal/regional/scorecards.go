package regional

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loans/ledger"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

// What the Vice President judges each regional officer's field by, beyond the
// counts the oversight pages always had: results, quality and what was solved
// (docs/migration/224-regional-vice-president-audit.md). All of it is counts;
// nobody is named.

// figs are one country's figures in the order a query gives them; nil is not
// known, which is never zero.
type figs []*float64

func (f figs) n(i int) string {
	if i >= len(f) || f[i] == nil {
		return none
	}
	return amount(*f[i])
}

// of is a part of a whole with both its numbers: "45% (9 of 20)".
func (f figs) of(i, j int) string {
	if i >= len(f) || j >= len(f) || f[i] == nil || f[j] == nil || *f[j] == 0 {
		return none
	}
	return percent(ptr(*f[i]/(*f[j])*100)) + " (" + amount(*f[i]) + " of " + amount(*f[j]) + ")"
}

// tallies reads a query that gives a country and its figures.
func (v *view) tallies(what, sql string, args ...any) (map[string]figs, error) {
	return cached(v.ctx, v.s, "tally/"+what+"/"+v.fy+"/"+strings.Join(v.ids(), ","), func(ctx context.Context) (map[string]figs, error) {
		rows, err := v.s.db.Query(ctx, sql, args...)
		if err != nil {
			return nil, fmt.Errorf("regional: reading %s: %w", what, err)
		}
		out := map[string]figs{}
		var id string
		var f figs
		if _, err := pgx.ForEachRow(rows, []any{&id, &f}, func() error { out[id], f = f, nil; return nil }); err != nil {
			return nil, fmt.Errorf("regional: reading %s: %w", what, err)
		}
		return out, nil
	})
}

// scorecard is a table with a line for every country.
func (v *view) scorecard(title, foot string, columns []string, line func(orgstructure.Country) []string) *screensv1.PageBlock {
	cols, rows := []*screensv1.PageColumn{col("Country")}, []*screensv1.PageRow{}
	for _, c := range columns {
		cols = append(cols, num(c))
	}
	for _, c := range v.countries {
		here := link(c.Name, v.at(v.path, "country", c.Code))
		if v.s.elsewhere(c) {
			rows = append(rows, blank(here, len(cols)))
			continue
		}
		r := row(here)
		for _, x := range line(c) {
			r.Cells = append(r.Cells, cell(x))
		}
		rows = append(rows, r)
	}
	b := table(title, "No country in this region yet.", cols, rows)
	b.GetTable().Footnote = foot
	return b
}

// programQuality is what the Regional Program Lead's support amounts to.
func (v *view) programQuality(list map[string]Programme) ([]*screensv1.PageBlock, error) {
	pulses, err := v.s.pulses(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	first, last := yearDays(v.fy)
	support, err := v.tallies("the program support", `SELECT c.id::text, ARRAY[
  (SELECT count(*) FROM program_lead.follow_up f JOIN hr_extra_assignment x ON x.id = f.task_id WHERE f.country_id = c.id AND x.status <> 'cancelled' AND f.created_at >= $2::date AND f.created_at < $3::date + 1),
  (SELECT count(*) FROM program_lead.follow_up f JOIN hr_extra_assignment x ON x.id = f.task_id WHERE f.country_id = c.id AND x.status = 'verified' AND f.created_at >= $2::date AND f.created_at < $3::date + 1),
  (SELECT count(DISTINCT p.user_id) FROM program_lead.coaching_person p JOIN program_lead.coaching_session s ON s.coaching_id = p.coaching_id WHERE p.country_id = c.id AND s.held_on BETWEEN $2::date AND $3::date),
  (SELECT count(*) FROM "user" u JOIN staff_profile sp ON sp.user_id = u.id AND sp.deleted_at IS NULL JOIN country_registry.country_alias al ON al.alias = sp.country WHERE al.country_id = c.id AND u.active_role = 'Program Lead' AND u.is_active AND u.deleted_at IS NULL),
  (SELECT count(*) FROM program_lead.need n WHERE n.country_id = c.id AND n.status IN ('attended', 'applied', 'improved', 'more_coaching') AND n.attended_on BETWEEN $2::date AND $3::date),
  (SELECT count(*) FROM program_lead.need n WHERE n.country_id = c.id AND n.status = 'improved' AND n.attended_on BETWEEN $2::date AND $3::date),
  (SELECT avg(o.score)::float8 FROM program_lead.observation o WHERE o.country_id = c.id AND o.fy = $4 AND o.score IS NOT NULL),
  (SELECT count(*) FROM program_lead.recommendation r WHERE r.country_id = c.id AND r.fy = $4), (SELECT count(*) FROM program_lead.recommendation r WHERE r.country_id = c.id AND r.fy = $4 AND r.settled_at IS NOT NULL)
 ]::float8[] FROM country_registry.country c WHERE c.id::text = ANY($1::text[])`, v.ids(), first, last, v.fy)
	if err != nil {
		return nil, err
	}
	n, _ := strconv.Atoi(v.fy)
	kept, err := v.tallies("the improvement that lasted", `WITH `+placed+`,
 scored AS MATERIALIZED (SELECT DISTINCT ON (r.school_id, r.fy) r.school_id, r.fy, r.average_score AS score, p.country FROM ssa_record r JOIN placed p ON p.id = r.school_id AND NOT p.closed
   WHERE r.fy = ANY(ARRAY[$2::text, $3::text, $4::text]) AND r.deleted_at IS NULL AND r.verification_status = 'confirmed' ORDER BY r.school_id, r.fy, r.date_of_ssa DESC, r.id)
 SELECT b.country, ARRAY[count(*), count(*) FILTER (WHERE n.score >= b.score)]::float8[] FROM scored a JOIN scored b ON b.school_id = a.school_id AND b.fy = $3 AND b.score > a.score JOIN scored n ON n.school_id = a.school_id AND n.fy = $2 WHERE a.fy = $4 GROUP BY 1`,
		v.ids(), v.fy, strconv.Itoa(n-1), strconv.Itoa(n-2))
	if err != nil {
		return nil, err
	}
	return []*screensv1.PageBlock{
		v.scorecard("Results and quality", "Work done: of what was planned up to today. SSA change and core schools: only schools assessed in the same areas this year and last. Improvement kept: schools that rose last year and have not fallen since. Quality score: what the Regional Program Lead's own quality visits gave.",
			[]string{"Work done", "Verified", "Core schools improved", "SSA change", "Improvement kept", "Quality score"}, func(c orgstructure.Country) []string {
				p, w := list[c.ID], pulses[c.ID]
				return []string{withParts(w.DueDone, w.Due), withParts(p.Verified, p.Delivered), withParts(w.CoreImproved, w.CoreCompared), signed(w.change()), kept[c.ID].of(1, 0), support[c.ID].score(6)}
			}),
		v.scorecard("Support to the countries", "What the Regional Program Lead asked for, and what came of it, this year. Program staff trained: training agreed with their supervisor and attended.",
			[]string{"Follow-ups settled", "Problems found and settled", "Program Leads coached", "Program staff trained", "Of them, improved after it"}, func(c orgstructure.Country) []string {
				x := support[c.ID]
				return []string{x.of(1, 0), x.of(8, 7), x.of(2, 3), x.n(4), x.of(5, 4)}
			}),
	}, nil
}

// score is a figure to one place.
func (f figs) score(i int) string {
	if i >= len(f) {
		return none
	}
	return decimal(f[i])
}

func withParts(n, d int) string {
	if d == 0 {
		return none
	}
	return percent(share(n, d)) + " (" + of(n, d) + ")"
}

// workforce is the health of the organization, in counts.
func (v *view) workforce(list map[string]People) (*screensv1.PageBlock, error) {
	first, last := yearDays(v.fy)
	read, err := v.tallies("the organization's health", `WITH `+placed+`, staff AS MATERIALIZED (SELECT sp.id, sp.user_id, al.country_id, u.active_role AS role, u.is_active AND u.deleted_at IS NULL AS here FROM staff_profile sp
   JOIN "user" u ON u.id = sp.user_id JOIN country_registry.country_alias al ON al.alias = sp.country WHERE sp.deleted_at IS NULL AND al.country_id::text = ANY($1::text[])),
 ready AS (SELECT s.country_id, k.position_name, bool_or(k.readiness ILIKE 'ready now%') AS now FROM hr_succession_candidate k JOIN staff s ON s.id = k.staff_successor_id AND s.here GROUP BY 1, 2)
 SELECT c.id::text, ARRAY[
  (SELECT count(DISTINCT o.staff_id) FROM hr_offboarding o JOIN staff s ON s.id = o.staff_id WHERE s.country_id = c.id AND o.status <> 'cancelled' AND left(o.last_working_day::text, 10) BETWEEN $2::text AND $3::text AND left(o.last_working_day::text, 10) <= $4::text),
  (SELECT count(*) FROM staff s WHERE s.country_id = c.id AND s.here),
  (SELECT count(*) FROM hr_vacancy x JOIN country_registry.country_alias al ON al.alias = x.country WHERE al.country_id = c.id AND x.status IN ('pending_approval', 'approved', 'open')),
  (SELECT count(*) FROM hr_vacancy x JOIN country_registry.country_alias al ON al.alias = x.country WHERE al.country_id = c.id AND x.status IN ('pending_approval', 'approved', 'open') AND left(x.target_start_date::text, 10) < $4::text),
  (SELECT count(*) FROM placed p WHERE p.country = c.id::text AND NOT p.closed), (SELECT count(*) FROM staff s WHERE s.country_id = c.id AND s.here AND s.role = 'CCEO'),
  (SELECT count(*) FROM hr_pip_plan p JOIN staff s ON s.id = p.staff_id WHERE s.country_id = c.id AND p.status = 'closed' AND p.closed_at >= $2::date AND p.closed_at < $3::date + 1),
  (SELECT count(*) FROM hr_pip_plan p JOIN staff s ON s.id = p.staff_id WHERE s.country_id = c.id AND p.status = 'closed' AND p.escalated_case_id IS NULL AND p.closed_at >= $2::date AND p.closed_at < $3::date + 1),
  (SELECT sum(b.used) FROM leave_balance b JOIN staff s ON s.id = b.staff_id WHERE s.country_id = c.id AND s.here AND b.leave_type = 'personal_time_off' AND b.year::text = $5::text),
  (SELECT sum(b.entitlement) FROM leave_balance b JOIN staff s ON s.id = b.staff_id WHERE s.country_id = c.id AND s.here AND b.leave_type = 'personal_time_off' AND b.year::text = $5::text),
  (SELECT count(*) FROM ready r WHERE r.country_id = c.id), (SELECT count(*) FROM ready r WHERE r.country_id = c.id AND r.now),
  (SELECT count(*) FROM document_acknowledgement a JOIN staff s ON s.user_id = a.user_id WHERE s.country_id = c.id AND s.here), (SELECT count(*) FROM document_acknowledgement a JOIN staff s ON s.user_id = a.user_id WHERE s.country_id = c.id AND s.here AND a.state = 'agreed'),
  (SELECT count(*) FROM acting_assignment a JOIN staff s ON s.user_id = a.appointee_id WHERE s.country_id = c.id AND a.cancelled_at IS NULL AND a.start_date <= $4::date AND a.end_date >= $4::date)
 ]::float8[] FROM country_registry.country c WHERE c.id::text = ANY($1::text[])`, v.ids(), first.Format(time.DateOnly), last.Format(time.DateOnly), v.today.Format(time.DateOnly), v.fy)
	if err != nil {
		return nil, err
	}
	return v.scorecard("Health of the organization", "Counts only; no person is named. Turnover: staff who left this year, of those who left and those here. Late vacancies: past the day the post was to be filled. Successors ready: posts with somebody ready now, of the posts with a candidate. Plans ended well: closed without becoming a staff case. Leave used: personal time off.",
		[]string{"Turnover", "Late vacancies", "Schools a CCEO", "Plans ended well", "Leave used", "Successors ready", "Policies agreed", "Acting"}, func(c orgstructure.Country) []string {
			x := read[c.ID]
			if len(x) < 15 {
				return []string{none, none, none, none, none, none, none, none}
			}
			turnover := none
			if here := *x[1] + *x[0]; here > 0 {
				turnover = percent(ptr(*x[0]/here*100)) + " (" + x.n(0) + ")"
			}
			each := none
			if *x[5] > 0 {
				each = amount(float64(int(*x[4]/(*x[5]) + 0.5)))
			}
			return []string{turnover, x.n(3) + " of " + x.n(2), each, x.of(7, 6), x.of(8, 9), x.of(11, 10), x.of(13, 12), x.n(14)}
		}), nil
}

// LenderLine is one lender's money and how it comes back.
type LenderLine struct {
	ID, Name, Country, Code, Currency string
	Received, Lent, Own               string
	Loans                             []string
	Defaulted, Lended                 int
	Districts                         int
}

// lendersMoney is the first pillar, by lender.
func (v *view) lendersMoney() (*screensv1.PageBlock, error) {
	list, err := cached(v.ctx, v.s, "lenders-money/"+v.fy+"/"+strings.Join(v.ids(), ","), func(ctx context.Context) ([]LenderLine, error) {
		rows, err := v.s.db.Query(ctx, `WITH `+placed+` SELECT m.id, m.name, c.name, c.code, COALESCE((SELECT f.currency FROM bt_funding_facility f WHERE f.mfi_id = m.id ORDER BY f.status = 'active' DESC, f.id LIMIT 1), ''),
  COALESCE((SELECT sum(t.amount) FROM bt_funding_facility_tranche t JOIN bt_funding_facility f ON f.id = t.facility_id WHERE f.mfi_id = m.id AND t.reconciliation_status <> 'awaiting_lender' AND NOT EXISTS (SELECT 1 FROM bt_funding_facility_tranche_reversal r WHERE r.tranche_id = t.id)), 0)::text,
  COALESCE((SELECT sum(d.amount) FROM bt_loan_disbursement d JOIN bt_mfi_loan l ON l.id = d.loan_id AND l.deleted_at IS NULL WHERE l.mfi_id = m.id AND d.allocation_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM bt_loan_disbursement_reversal r WHERE r.disbursement_id = d.id)), 0)::text,
  COALESCE((SELECT sum(d.amount) FROM bt_loan_disbursement d JOIN bt_mfi_loan l ON l.id = d.loan_id AND l.deleted_at IS NULL WHERE l.mfi_id = m.id AND d.allocation_id IS NULL AND NOT EXISTS (SELECT 1 FROM bt_loan_disbursement_reversal r WHERE r.disbursement_id = d.id)), 0)::text,
  COALESCE((SELECT array_agg(l.id ORDER BY l.id) FROM bt_mfi_loan l JOIN placed p ON p.id = l.school_id WHERE l.mfi_id = m.id AND l.deleted_at IS NULL), '{}'),
  (SELECT count(*) FROM bt_mfi_loan l JOIN placed p ON p.id = l.school_id WHERE l.mfi_id = m.id AND l.deleted_at IS NULL AND l.status = 'defaulted')::int,
  (SELECT count(*) FROM bt_mfi_loan l JOIN placed p ON p.id = l.school_id WHERE l.mfi_id = m.id AND l.deleted_at IS NULL AND l.status IN ('disbursed', 'active', 'repaid', 'defaulted'))::int,
  (SELECT count(DISTINCT s.district_id) FROM bt_mfi_loan l JOIN placed p ON p.id = l.school_id JOIN school s ON s.id = p.id WHERE l.mfi_id = m.id AND l.deleted_at IS NULL AND l.status IN ('disbursed', 'active', 'repaid', 'defaulted'))::int
 FROM bt_mfi_organization m JOIN country_registry.country c ON c.code = m.country_code WHERE m.deleted_at IS NULL AND c.id::text = ANY($1::text[]) ORDER BY c.name, m.name, m.id`, v.ids())
		if err != nil {
			return nil, fmt.Errorf("regional: reading the lenders' money: %w", err)
		}
		return pgx.CollectRows(rows, pgx.RowToStructByPos[LenderLine])
	})
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		m, err := btportfolio.MetricsOf(v.ctx, v.s.db, x.Loans, v.fy, btportfolio.Filters{}, v.s.now())
		if err != nil {
			return nil, err
		}
		received, err1 := ledger.ParseMoney(x.Received)
		lent, err2 := ledger.ParseMoney(x.Lent)
		own, err3 := ledger.ParseMoney(x.Own)
		if err := errors.Join(err1, err2, err3); err != nil {
			return nil, err
		}
		if x.Currency == "" {
			x.Currency = homecountry.Currency
		}
		// Money lent again after it came back is lent twice, so what is left
		// is shown only while less was lent than received.
		left := none
		if received > 0 && lent <= received {
			left = money(x.Currency, (received - lent).Whole())
		}
		line := row(&screensv1.PageCell{Text: x.Name, Strong: true}, cell(money(x.Currency, received.Whole())), cell(money(x.Currency, (lent+own).Whole())), cell(left),
			cell(percent(ratio(int64(m.AmountCollected), int64(m.AmountDue)))), cell(percent(ratio(int64(m.PAR30), int64(m.Outstanding)))), cell(withParts(x.Defaulted, x.Lended)), cell(withParts(m.VerificationDone, m.VerificationDue)))
		line.Details = []*screensv1.PageFact{{Label: "Country", Value: x.Country}, {Label: "Districts reached", Value: count(x.Districts)}}
		rows = append(rows, line)
	}
	b := table("School financing, by lender", "No lending partner in these countries.", []*screensv1.PageColumn{col("Lender"), num("Received from Edify"), num("Lent to schools"), num("Not lent yet"), num("Repaid of what was due"), num("Over 30 days late"), num("In default"), num("Use verified")}, rows)
	b.GetTable().Footnote = "Received and lent count every year; repayment and use count this one. Not lent yet is shown while a lender has lent less than it received: money that came back is lent again."
	return b, nil
}

// pillars are the other three: financial health, government requirements and
// what the loans changed.
func (v *view) pillars() ([]*screensv1.PageBlock, error) {
	health, err := v.tallies("the schools' financial health", `WITH `+work+`, `+strings.ReplaceAll(both, "$3", "$5")+`,
 taught AS (SELECT DISTINCT x.country, x.school_id FROM (SELECT w.country, w.school_id, w.catalogue_item_id FROM work w WHERE w.status = ANY($3::text[]) UNION ALL SELECT p.country, t.school_id, w.catalogue_item_id FROM work w JOIN cluster_activity_attendance t ON t.activity_id = w.id AND t.attended JOIN placed p ON p.id = t.school_id WHERE w.status = ANY($3::text[])) x
   JOIN activity_catalogue_item i ON i.id = x.catalogue_item_id WHERE x.school_id IS NOT NULL AND i.stable_code = ANY($6::text[])),
 looked AS MATERIALIZED (SELECT DISTINCT ON (k.school_id) k.school_id, p.country, CASE jsonb_typeof(a.practices) WHEN 'object' THEN a.practices ELSE '{}' END AS practices FROM bt_financial_practice_assessment a JOIN bt_case k ON k.id = a.case_id JOIN placed p ON p.id = k.school_id ORDER BY k.school_id, a.assessed_on DESC, a.created_at DESC),
 uses AS (SELECT l.country, l.school_id, bool_or(e.key ~* 'account|book|reconcil|ledger|record' AND e.value = 'true') AS books, bool_or(e.key ~* 'budget' AND e.value = 'true') AS budget FROM looked l LEFT JOIN LATERAL jsonb_each(l.practices) e ON true GROUP BY 1, 2),
 moved AS (SELECT p.country, count(*) AS n, count(*) FILTER (WHERE x.score > b.score) AS up, avg(x.score - b.score) AS change FROM pair p JOIN ssa_score x ON x.ssa_record_id = p.now_id AND x.intervention = 'financial_health' AND x.score IS NOT NULL JOIN ssa_score b ON b.ssa_record_id = p.before_id AND b.intervention = 'financial_health' AND b.score IS NOT NULL GROUP BY 1)
 SELECT c.id::text, ARRAY[(SELECT count(*) FROM taught t WHERE t.country = c.id::text), (SELECT count(*) FROM uses u WHERE u.country = c.id::text), (SELECT count(*) FROM uses u WHERE u.country = c.id::text AND u.books), (SELECT count(*) FROM uses u WHERE u.country = c.id::text AND u.budget),
  (SELECT m.n FROM moved m WHERE m.country = c.id::text), (SELECT m.up FROM moved m WHERE m.country = c.id::text), (SELECT m.change FROM moved m WHERE m.country = c.id::text)]::float8[]
 FROM country_registry.country c WHERE c.id::text = ANY($1::text[]) AND cardinality($4::text[]) >= 0`, v.ids(), v.fy, rules.Delivered, rules.NotInPlan, yearBefore(v.fy),
		[]string{"BT_UG_FINANCIAL_HEALTH_TRAINING", "ACCOUNTING_FINANCIAL_MANAGEMENT", "BUDGETING", "FINANCIAL_MANAGEMENT", "FEES_ENROLMENT_MARKETING"})
	if err != nil {
		return nil, err
	}
	out := []*screensv1.PageBlock{v.scorecard("Financial health", "Books and budgets: of the schools whose practices were looked at, on the last look. The SSA figures compare schools scored in both years.",
		[]string{"Schools trained", "Schools looked at", "Keep accounts", "Work with a budget", "Financial health SSA rose", "Average change"}, func(c orgstructure.Country) []string {
			x := health[c.ID]
			change := none
			if len(x) > 6 {
				change = signed(x[6])
			}
			return []string{x.n(0), x.n(1), x.of(2, 1), x.of(3, 1), x.of(5, 4), change}
		})}

	type need struct {
		Country, Code, Label                string
		Schools, Asked, Met, Behind, Proven int
	}
	needs, err := cached(v.ctx, v.s, "requirements/"+strings.Join(v.ids(), ","), func(ctx context.Context) ([]need, error) {
		rows, err := v.s.db.Query(ctx, `WITH `+placed+`, last AS (SELECT DISTINCT ON (k.school_id, a.requirement_id) p.country, a.requirement_id, a.status, a.expiry_date, a.ia_status FROM bt_school_compliance_assessment a JOIN bt_case k ON k.id = a.case_id JOIN placed p ON p.id = k.school_id AND NOT p.closed ORDER BY k.school_id, a.requirement_id, a.assessed_at DESC, a.id)
 SELECT c.name, c.code, q.label, (SELECT count(*) FROM placed p WHERE p.country = c.id::text AND NOT p.closed)::int, count(l.requirement_id)::int, count(*) FILTER (WHERE l.status = 'compliant' AND (l.expiry_date IS NULL OR l.expiry_date >= $2::date))::int,
  count(*) FILTER (WHERE l.status IN ('action_required', 'expired', 'not_started', 'in_progress') OR l.status = 'compliant' AND l.expiry_date < $2::date)::int, count(*) FILTER (WHERE l.ia_status = 'verified')::int
 FROM bt_compliance_requirement q JOIN country_registry.country c ON c.code = q.country_code LEFT JOIN last l ON l.requirement_id = q.id AND l.country = c.id::text WHERE q.active AND c.id::text = ANY($1::text[]) GROUP BY c.id, c.name, c.code, q.id, q.label ORDER BY c.name, q.label, q.id`, v.ids(), v.today)
		if err != nil {
			return nil, fmt.Errorf("regional: reading the government requirements: %w", err)
		}
		return pgx.CollectRows(rows, pgx.RowToStructByPos[need])
	})
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range needs {
		rows = append(rows, row(&screensv1.PageCell{Text: x.Label, Strong: true}, cell(x.Country), cell(of(x.Asked, x.Schools)), cell(withParts(x.Met, x.Asked)), cell(count(x.Behind)), cell(count(x.Proven))))
	}
	b := table("Government requirements", "No country has entered its requirements yet.", []*screensv1.PageColumn{col("Requirement"), col("Country"), num("Schools looked at"), num("Meet it"), num("Need follow-up"), num("Confirmed")}, rows)
	b.GetTable().Footnote = "The last look at each school. A paper that has run out counts as follow-up. Each country enters its own requirements."
	out = append(out, b)

	type bought struct {
		Label, What                                    string
		Loans, Planned, Reported, Confirmed, Operating int
	}
	made, err := cached(v.ctx, v.s, "bought/"+strings.Join(v.ids(), ","), func(ctx context.Context) ([]bought, error) {
		rows, err := v.s.db.Query(ctx, `WITH `+placed+` SELECT u.label, COALESCE(o.asset_type, ''), count(DISTINCT a.loan_id)::int, COALESCE(sum(o.planned_quantity), 0)::int, COALESCE(sum(o.reported_quantity), 0)::int, COALESCE(sum(o.verified_quantity) FILTER (WHERE o.status = 'verified'), 0)::int, COALESCE(sum(o.verified_operational_quantity) FILTER (WHERE o.status = 'verified'), 0)::int
 FROM bt_loan_purpose_allocation a JOIN bt_loan_purpose u ON u.id = a.purpose_id JOIN bt_mfi_loan l ON l.id = a.loan_id AND l.deleted_at IS NULL AND l.status IN ('disbursed', 'active', 'repaid', 'defaulted') JOIN placed p ON p.id = l.school_id
 LEFT JOIN bt_purpose_asset_output o ON o.allocation_id = a.id GROUP BY 1, 2 ORDER BY 3 DESC, 1, 2`, v.ids())
		if err != nil {
			return nil, fmt.Errorf("regional: reading what the loans bought: %w", err)
		}
		return pgx.CollectRows(rows, pgx.RowToStructByPos[bought])
	})
	if err != nil {
		return nil, err
	}
	rows = []*screensv1.PageRow{}
	for _, x := range made {
		if x.What == "" {
			rows = append(rows, row(&screensv1.PageCell{Text: x.Label, Strong: true}, cell("Nothing reported yet"), cell(count(x.Loans)), cell(none), cell(none), cell(none), cell(none)))
			continue
		}
		rows = append(rows, row(&screensv1.PageCell{Text: x.Label, Strong: true}, cell(upper(strings.ReplaceAll(x.What, "_", " "))), cell(count(x.Loans)), cell(count(x.Planned)), cell(count(x.Reported)), cell(count(x.Confirmed)), cell(count(x.Operating))))
	}
	b = table("What the loans built and bought", "No loan was paid out yet.", []*screensv1.PageColumn{col("Purpose"), col("What"), num("Loans"), num("Planned"), num("Reported"), num("Confirmed"), num("In use")}, rows)
	b.GetTable().Footnote = "Every year's loans that were paid out. Confirmed: seen by Impact Assessment."
	out = append(out, b)

	grown, err := v.tallies("what the loans changed", `WITH `+placed+`, lent AS MATERIALIZED (SELECT l.id, p.country, l.school_id FROM bt_mfi_loan l JOIN placed p ON p.id = l.school_id WHERE l.deleted_at IS NULL AND l.status IN ('disbursed', 'active', 'repaid', 'defaulted')),
 first AS (SELECT DISTINCT ON (e.loan_id) e.loan_id, e.learner_count AS n FROM bt_enrolment_snapshot e WHERE e.kind = 'baseline' AND e.status = 'verified' ORDER BY e.loan_id, e.as_of_date, e.id),
 later AS (SELECT DISTINCT ON (e.loan_id) e.loan_id, e.learner_count AS n FROM bt_enrolment_snapshot e WHERE e.kind <> 'baseline' AND e.status = 'verified' ORDER BY e.loan_id, e.as_of_date DESC, e.id)
 SELECT c.id::text, ARRAY[(SELECT count(DISTINCT t.school_id) FROM lent t WHERE t.country = c.id::text), (SELECT count(*) FROM lent t JOIN later y ON y.loan_id = t.id JOIN first f ON f.loan_id = t.id WHERE t.country = c.id::text),
  (SELECT sum(f.n) FROM lent t JOIN later y ON y.loan_id = t.id JOIN first f ON f.loan_id = t.id WHERE t.country = c.id::text), (SELECT sum(y.n) FROM lent t JOIN later y ON y.loan_id = t.id JOIN first f ON f.loan_id = t.id WHERE t.country = c.id::text),
  (SELECT count(*) FROM bt_teacher_degree_beneficiary d JOIN lent t ON t.id = d.loan_id WHERE t.country = c.id::text), (SELECT count(*) FROM bt_teacher_degree_beneficiary d JOIN lent t ON t.id = d.loan_id WHERE t.country = c.id::text AND d.status = 'verified' AND d.completed_on IS NOT NULL),
  (SELECT count(DISTINCT s.district_id) FROM lent t JOIN school s ON s.id = t.school_id WHERE t.country = c.id::text), (SELECT count(DISTINCT s.district_id) FROM placed p JOIN school s ON s.id = p.id WHERE p.country = c.id::text AND NOT p.closed)]::float8[]
 FROM country_registry.country c WHERE c.id::text = ANY($1::text[])`, v.ids())
	if err != nil {
		return nil, err
	}
	return append(out, v.scorecard("What changed in the schools", "Enrollment compares only loans whose first and later counts Impact Assessment confirmed. Districts shows where no school has a loan yet.",
		[]string{"Schools financed", "Compared", "Students before", "Students now", "Growth", "Teachers upgrading", "Finished", "Districts"}, func(c orgstructure.Country) []string {
			x := grown[c.ID]
			growth := none
			if len(x) > 3 && x[2] != nil && x[3] != nil && *x[2] > 0 {
				growth = percent(ptr((*x[3] - *x[2]) / *x[2] * 100))
			}
			return []string{x.n(0), x.n(1), x.n(2), x.n(3), growth, x.n(4), x.n(5), x.of(6, 7)}
		})), nil
}

// adoption is the way from a school being chosen to a better lesson: how many
// schools stand at each stage.
func (v *view) adoption() (*screensv1.PageBlock, error) {
	schools, err := v.s.Journeys(v.ctx, v.ids(), v.today)
	if err != nil {
		return nil, err
	}
	first, last := yearDays(v.fy)
	extra, err := v.tallies("the EdTech stages", `WITH `+placed+`, `+strings.ReplaceAll(strings.ReplaceAll(both, "$2", "$4"), "$3", "$5")+`,
 kit AS (SELECT DISTINCT d.school_id FROM impact_edtech_deployment d WHERE d.deleted_at IS NULL AND d.verification_status = 'confirmed' AND d.quantity > 0),
 moved AS (SELECT p.country, k.school_id IS NOT NULL AS has, x.score - b.score AS change FROM pair p JOIN ssa_score x ON x.ssa_record_id = p.now_id AND x.intervention = 'teaching_environment' AND x.score IS NOT NULL JOIN ssa_score b ON b.ssa_record_id = p.before_id AND b.intervention = 'teaching_environment' AND b.score IS NOT NULL LEFT JOIN kit k ON k.school_id = p.school_id)
 SELECT c.id::text, ARRAY[(SELECT count(DISTINCT a.school_id) FROM activity a JOIN placed p ON p.id = a.school_id JOIN activity_catalogue_item i ON i.id = a.catalogue_item_id AND i.stable_code = 'EDTECH_INTEGRATION' WHERE p.country = c.id::text AND a.deleted_at IS NULL AND a.status = ANY($6::text[])),
  (SELECT count(DISTINCT z.school_id) FROM (SELECT school_id FROM edtech.innovation WHERE fy = $4 UNION SELECT s.school_id FROM edtech.exhibition_school s JOIN edtech.event e ON e.id = s.event_id WHERE s.present AND e.held_on BETWEEN $2::date AND $3::date) z JOIN placed p ON p.id = z.school_id WHERE p.country = c.id::text),
  (SELECT count(*) FROM moved m WHERE m.country = c.id::text AND m.has), (SELECT sum(m.change) FROM moved m WHERE m.country = c.id::text AND m.has), (SELECT count(*) FROM moved m WHERE m.country = c.id::text AND NOT m.has), (SELECT sum(m.change) FROM moved m WHERE m.country = c.id::text AND NOT m.has)]::float8[]
 FROM country_registry.country c WHERE c.id::text = ANY($1::text[])`, v.ids(), first, last, v.fy, yearBefore(v.fy), rules.Delivered)
	if err != nil {
		return nil, err
	}
	var total [6]float64
	for _, f := range extra {
		for i := range total {
			if i < len(f) && f[i] != nil {
				total[i] += *f[i]
			}
		}
	}
	assessed, foundations, equipped, using, observed, applying, checked, working, kept := 0, 0, 0, 0, 0, 0, 0, 0, 0
	yes := func(n *int, ok bool) {
		if ok {
			*n++
		}
	}
	for _, j := range schools {
		yes(&assessed, j.AssessedOn != nil)
		yes(&foundations, j.Foundations)
		yes(&equipped, j.Units > 0)
		yes(&using, j.Units > 0 && j.Using)
		yes(&kept, j.Step() == Sustained)
		observed, applying, checked, working = observed+j.Observed, applying+j.Applying, checked+j.UnitsChecked, working+j.Working
	}
	mean := func(sum, n float64) string {
		if n == 0 {
			return none
		}
		return signed(ptr(sum / n))
	}
	stage := func(name, counted, figure, words string) *screensv1.PageRow {
		return row(&screensv1.PageCell{Text: name, Strong: true}, cell(counted), cell(figure), cell(words))
	}
	out := table("From choosing a school to a better lesson", "", []*screensv1.PageColumn{col("Stage"), col("What is counted"), num("Schools"), col("What it says")}, []*screensv1.PageRow{
		stage("Identification", "Schools with a confirmed readiness assessment", count(assessed), withParts(assessed, len(schools))+" of open schools"),
		stage("Foundation", "Schools that finished EdTech Foundations", count(foundations), "Every year"),
		stage("Integration", "Schools that finished EdTech Integration", amount(total[0]), "Every year"),
		stage("Acquisition", "Schools with confirmed devices", count(equipped), withParts(equipped, len(schools))+" of open schools"),
		stage("Adoption", "Schools whose last check found regular use", count(using), "Teachers seen using it in lessons: "+withParts(applying, observed)),
		stage("Innovation", "Schools with an innovation or at an exhibition", amount(total[1]), "This year"),
		stage("Sustainability", "Schools in use for six months, with someone who maintains it", count(kept), "Devices that worked when checked: "+withParts(working, checked)),
		stage("Impact", "Schools with devices whose teaching score is known in both years", amount(total[2]), "Teaching score moved "+mean(total[3], total[2])+"; in schools without devices "+mean(total[5], total[4])),
	})
	out.GetTable().Footnote = "The two teaching scores show what went together, not what caused it: schools are not chosen by chance."
	return out, nil
}

// vendors is who sold the equipment and how they stand behind it.
func (v *view) vendors() (*screensv1.PageBlock, error) {
	out, err := v.keptRows("edtech-vendors", func(v *view) ([]*screensv1.PageRow, error) {
		rows, err := v.s.db.Query(v.ctx, `SELECT n.name, (SELECT avg(z.v)::float8 FROM edtech.rating r CROSS JOIN LATERAL (VALUES (r.quality), (r.repairs), (r.delivery), (r.price), (r.satisfaction)) z(v) WHERE r.vendor_id = n.id AND z.v IS NOT NULL),
  (SELECT count(*) FROM edtech.fault f WHERE f.vendor_id = n.id AND f.country_id::text = ANY($1::text[]))::int, (SELECT count(*) FROM edtech.fault f WHERE f.vendor_id = n.id AND f.status <> 'closed' AND f.country_id::text = ANY($1::text[]))::int,
  (SELECT avg(f.fixed_on - f.reported_at::date)::float8 FROM edtech.fault f WHERE f.vendor_id = n.id AND f.fixed_on IS NOT NULL AND f.country_id::text = ANY($1::text[])), (SELECT max(a.ends_on) FROM edtech.agreement a WHERE a.vendor_id = n.id AND a.status = 'active'), (SELECT max(a.repair_days) FROM edtech.agreement a WHERE a.vendor_id = n.id AND a.status = 'active')::int
 FROM edtech.vendor n WHERE n.active AND n.region_id::text = $2 ORDER BY 4 DESC, n.name, n.id`, v.ids(), v.region.ID)
		if err != nil {
			return nil, fmt.Errorf("regional: reading the vendors: %w", err)
		}
		var name string
		var rating, days *float64
		var faults, open int
		var ends *time.Time
		var promised *int
		out := []*screensv1.PageRow{}
		if _, err := pgx.ForEachRow(rows, []any{&name, &rating, &faults, &open, &days, &ends, &promised}, func() error {
			held := badge("No agreement", "warning")
			if ends != nil {
				held = badge("Until "+when(ends), map[bool]string{true: "danger", false: "success"}[ends.Before(v.today)])
			}
			took := decimal(days)
			if promised != nil {
				took += " (promised " + count(*promised) + ")"
			}
			out = append(out, row(cell(name), cell(decimal(rating)), cell(count(faults)), cell(count(open)), cell(took), held))
			return nil
		}); err != nil {
			return nil, fmt.Errorf("regional: reading the vendors: %w", err)
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	return table("Vendors and maintenance", "No vendor is registered yet.", []*screensv1.PageColumn{col("Vendor"), num("Rating of 5"), num("Faults reported"), num("Not repaired"), num("Days to repair"), col("Maintenance agreement")}, out), nil
}
