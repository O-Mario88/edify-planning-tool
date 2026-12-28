package todos

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	registry "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
)

// The lending work Impact Assessment, Business Transformation and the
// Country Director share: loan records to validate, use to check, repayment
// at risk, and the conclusions drawn from it.

// loanShape is the shape of a loan's address.
const loanShape = "/loans/{id}"

// loanPage is a loan's own page.
func loanPage(id string) string { return "/loans/" + id }

// loanTodosIA is _business_transformation_todos for Impact Assessment: the
// confirmed loans to validate, the evidence of use to review, and reported
// enrolment far from the school's own figure.
func loanTodosIA(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	schools, err := s.btLoanSchools(ctx, r)
	if err != nil || len(schools) == 0 {
		return nil, err
	}
	out, err := rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
		var id, school, mfi, salesforce, reference string
		var confirmed *time.Time
		if err := row.Scan(&id, &school, &mfi, &salesforce, &reference, &confirmed); err != nil {
			return todo{}, err
		}
		t := asked("bt-ia-"+id, "Validate loan programme record", school+" · "+mfi+" · "+salesforce, btCategory, "high", school+" · "+reference, "Validate", loanPage(id))
		if t.Due = momentDay(confirmed); t.Due == nil {
			t.Due = &r.today
		}
		return t, nil
	}, `SELECT l.id, s.name, m.name, COALESCE(l.salesforce_loan_id, ''), COALESCE(l.external_loan_reference, ''), l.salesforce_confirmed_at
FROM bt_mfi_loan l JOIN school s ON s.id = l.school_id JOIN bt_mfi_organization m ON m.id = l.mfi_id
WHERE l.id IN (`+btLoanScope+`) AND l.salesforce_status = 'confirmed' AND l.ia_validation_status = $2 ORDER BY l.salesforce_confirmed_at NULLS LAST, l.id LIMIT 40`,
		schools, rules.PCBT.BTIAPending)
	if err != nil {
		return nil, err
	}
	evidence, err := rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
		var id, loan, school, mfi string
		var due time.Time
		if err := row.Scan(&id, &loan, &school, &mfi, &due); err != nil {
			return todo{}, err
		}
		t := asked("bt-use-evidence-"+id, "Review Loan-Use Evidence", school+" · evidence is ready for IA review.", btCategory, "high", school+" · "+mfi, "Review", loanPage(loan))
		t.Due, t.DueLabel, t.DueTone = dateOf(due), monthDay(due), "warning"
		if t.Due.Before(r.today) {
			t.Priority, t.DueLabel, t.DueTone = "critical", "Overdue", "danger"
		}
		return t, nil
	}, `SELECT q.id, q.loan_id, s.name, m.name, q.due_date FROM bt_loan_verification_requirement q JOIN bt_mfi_loan l ON l.id = q.loan_id
JOIN school s ON s.id = l.school_id JOIN bt_mfi_organization m ON m.id = l.mfi_id
WHERE q.loan_id IN (`+btLoanScope+`) AND q.status = 'awaiting_verification' ORDER BY q.due_date, q.id LIMIT 30`, schools)
	if err != nil {
		return nil, err
	}
	out = append(out, evidence...)
	// Within ten learners, or a tenth of the roll, is not a disagreement.
	enrolment, err := rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
		var id, loan, school string
		var on time.Time
		if err := row.Scan(&id, &loan, &school, &on); err != nil {
			return todo{}, err
		}
		t := asked("bt-enrolment-"+id, "Resolve Enrolment Data Issue", school+" · reported enrolment needs IA reconciliation.", btCategory, "high", school+" · "+monthDay(on), "Reconcile", loanPage(loan))
		t.DueLabel, t.DueTone, t.Due = "Today", "warning", dateOf(on)
		return t, nil
	}, `SELECT x.id, x.loan_id, x.name, x.as_of_date FROM (SELECT e.id, e.loan_id, s.name, e.as_of_date, e.learner_count, COALESCE(s.enrollment, 0) roll FROM bt_enrolment_snapshot e
  JOIN bt_mfi_loan l ON l.id = e.loan_id JOIN school s ON s.id = l.school_id WHERE e.loan_id IN (`+btLoanScope+`) AND e.status = 'reported' ORDER BY e.as_of_date, e.id LIMIT 30) x
WHERE x.roll = 0 OR abs(x.learner_count - x.roll) > GREATEST(10, floor(x.roll * 0.1)) ORDER BY x.as_of_date, x.id`, schools)
	return append(out, enrolment...), err
}

// loanFindings are LoanUseFinding's labels.
var loanFindings = map[string]string{
	"partly_approved": "Used partly as approved", "delayed": "Use delayed", "purpose_changed": "Purpose changed with MFI approval",
	"possible_diversion": "Possible diversion", "asset_not_delivered": "Asset not yet delivered", "asset_not_operational": "Asset delivered but not operational",
	"insufficient_evidence": "Insufficient evidence", "not_completed": "Verification could not be completed",
}

// btRiskTodos is the repayments at risk of the older loans with no payment
// plan (each one's latest risky snapshot; internal/lending asks about the rest)
// and the loan-use concerns nobody has reviewed.
func btRiskTodos(ctx context.Context, s *Service, r *reader, schools []string) ([]todo, error) {
	if len(schools) == 0 {
		return nil, nil
	}
	pc := rules.PCBT
	now := func(t todo) todo {
		t.StatusTone, t.DueLabel, t.DueTone = "danger", "Now", "danger"
		return t
	}
	out, err := rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
		var loan, school, mfi string
		var days int
		var on time.Time
		if err := row.Scan(&loan, &school, &mfi, &days, &on); err != nil {
			return todo{}, err
		}
		t := now(asked("bt-arrears-"+loan, "Review Repayment Risk", school+" · "+strconv.Itoa(days)+" days in arrears.", btCategory, "high", mfi+" · repayment risk", "Review", loanPage(loan)))
		t.StatusKey, t.StatusLabel, t.Due = "overdue", "Overdue", dateOf(on)
		if days > 90 {
			t.Priority = "critical"
		}
		return t, nil
	}, `SELECT DISTINCT ON (x.loan_id) x.loan_id, s.name, m.name, x.days_in_arrears, x.as_of_date FROM bt_repayment_snapshot x JOIN bt_mfi_loan l ON l.id = x.loan_id
JOIN school s ON s.id = l.school_id JOIN bt_mfi_organization m ON m.id = l.mfi_id
WHERE x.loan_id IN (`+btLoanScope+`) AND x.status = ANY($2) AND NOT EXISTS (SELECT 1 FROM bt_loan_repayment_installment i WHERE i.loan_id = x.loan_id) ORDER BY x.loan_id, x.as_of_date DESC LIMIT 30`, schools, pc.BTRepaymentRiskStatuses)
	if err != nil {
		return nil, err
	}
	concerns, err := rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
		var id, loan, school, mfi, finding string
		var made time.Time
		if err := row.Scan(&id, &loan, &school, &mfi, &finding, &made); err != nil {
			return todo{}, err
		}
		label := loanFindings[finding]
		if label == "" {
			label = finding
		}
		t := now(asked("bt-use-concern-"+id, "Review Loan-Use Concern", school+" · "+label+".", btCategory, "high", mfi+" · loan-use assurance", "Review", loanPage(loan)))
		t.Due = momentDay(&made)
		if finding == "possible_diversion" {
			t.Priority = "critical"
		}
		return t, nil
	}, `SELECT u.id, l.id, s.name, m.name, u.finding, u.created_at FROM bt_loan_use_result u JOIN bt_loan_verification_requirement q ON q.id = u.requirement_id
JOIN bt_mfi_loan l ON l.id = q.loan_id JOIN school s ON s.id = l.school_id JOIN bt_mfi_organization m ON m.id = l.mfi_id
WHERE l.id IN (`+btLoanScope+`) AND u.finding = ANY($2) AND u.concern_reviewed_at IS NULL ORDER BY u.created_at DESC, u.id LIMIT 30`, schools, pc.BTConcernFindings)
	return append(out, concerns...), err
}

// btPurposeProposalTodos are the new loan purposes waiting for a Business
// Transformation officer.
func btPurposeProposalTodos(ctx context.Context, s *Service, _ *reader) ([]todo, error) {
	return rowsOf(ctx, s, func(row pgx.CollectableRow) (todo, error) {
		var id, code, label string
		var made time.Time
		if err := row.Scan(&id, &code, &label, &made); err != nil {
			return todo{}, err
		}
		t := asked("bt-purpose-"+id, "Review New Loan Purpose", label, btCategory, "high", code, "Review", "/business-transformation")
		t.DueLabel, t.DueTone, t.Due = "Today", "warning", momentDay(&made)
		return t, nil
	}, `SELECT id, COALESCE(proposed_code, ''), COALESCE(proposed_label, ''), created_at FROM bt_loan_purpose_proposal WHERE status = $1 ORDER BY created_at, id LIMIT 30`, rules.PCBT.BTPurposeRequested)
}

// learningTodos is learning_todos: the findings to review and correct, and
// the loan impact conclusions to prepare, verify and correct.
func learningTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	var out []todo
	switch r.role {
	case roleIA, cdRole:
		found, err := findingTodos(ctx, s, r)
		if err != nil {
			return nil, err
		}
		out = found
	case btRole:
	default:
		return nil, nil
	}
	drawn, err := conclusionTodos(ctx, s, r)
	return append(out, drawn...), err
}

// impactLoans is scoped_impact_loans as a condition on a loan's id, the
// country ids being placeholder ids (a text[], null for every country).
func impactLoans(loan, ids string) string {
	return `EXISTS (SELECT 1 FROM bt_mfi_loan il JOIN school ils ON ils.id = il.school_id WHERE il.id = ` + loan + ` AND il.deleted_at IS NULL
  AND (` + ids + `::text[] IS NULL OR ` + registry.SchoolHeldIn("ils", ids) + `))`
}

// conclusionTodos is learning_todos._lending_todos. Whoever prepared a
// conclusion never verifies it: Impact Assessment verifies Business
// Transformation's anywhere they read, another officer's in their own
// country, and the Country Director an officer's where there is no second.
func conclusionTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	pc, mine := rules.PCBT, r.theirCountry()
	category, page := "Analysis & Learning", "/ia/lending-evidence/?tab=conclusions&state="
	if r.role == btRole {
		category = btCategory
	}
	rows, err := s.db.Query(ctx, `SELECT a.id::text, COALESCE(a.prepared_by, ''), COALESCE(a.ia_status, ''), a.due_date, a.prepared_at, a.updated_at,
  COALESCE(a.baseline_indicators->>'preparedByRole', '') = 'ImpactAssessment', COALESCE(g.country, '')
FROM bt_loan_impact_assessment a JOIN bt_mfi_loan l ON l.id = a.loan_id JOIN school s ON s.id = l.school_id LEFT JOIN region g ON g.id = s.region_id
WHERE `+impactLoans("a.loan_id", "$1")+` AND a.ia_status IS DISTINCT FROM $2 AND (a.due_date <= $3 OR a.prepared_at IS NOT NULL) ORDER BY a.due_date, a.id LIMIT $4`,
		mine, pc.BTIAVerified, r.today, learningRowScanLimit)
	if err != nil {
		return nil, err
	}
	type conclusion struct {
		ID, By, Status string
		Due            time.Time
		Prepared       *time.Time
		Updated        time.Time
		ByIA           bool
		Country        string
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[conclusion])
	if err != nil {
		return nil, err
	}
	var verify, byOfficer, prepare, returned []record
	for _, c := range list {
		x := record{ID: c.ID, Author: c.By, Country: c.Country}
		drafted := c.Prepared != nil && c.By != "" && c.By != pc.BTLegacyPreparer
		switch {
		case c.Status == pc.BTIAReturned && c.By == r.p.UserID:
			x.Since = &c.Updated
			returned = append(returned, x)
		case c.Status != pc.BTIAPending:
		case drafted:
			x.Since = c.Prepared
			if c.ByIA {
				byOfficer = append(byOfficer, x)
			} else if r.role == roleIA && c.By != r.p.UserID {
				verify = append(verify, x)
			}
		case !c.Due.After(r.today):
			noon := c.Due.Add(12 * time.Hour)
			x.Since = &noon
			prepare = append(prepare, x)
		}
	}
	var out []todo
	if r.role != btRole {
		peers, err := s.reviewable(ctx, r, byOfficer, false)
		if err != nil {
			return nil, err
		}
		if verify = append(verify, peers...); len(verify) > 0 {
			url := page + "awaiting"
			if len(verify) == 1 {
				url += "&open=" + verify[0].ID
			}
			out = append(out, waitingRow(r, "bt-impact-conclusions-verify", "Verify "+plural(len(verify), "loan impact conclusion"),
				"Prepared by someone else; the classification is published only once verified.", category, "high", "Verify Conclusions", url, len(verify), sinceOf(verify), lateDays))
		}
	}
	toPrepare, toCorrect := page+"to_prepare", page+"returned"
	switch r.role {
	case btRole:
		toPrepare, toCorrect = "/business-transformation/impact-reports", "/business-transformation/impact-reports"
	case roleIA:
		// Only where no Business Transformation officer is there to prepare it.
		held := map[string]bool{}
		var kept []record
		for _, x := range prepare {
			has, asked := held[x.Country]
			if !asked {
				if has, err = s.exists(ctx, `SELECT 1 FROM "user" u LEFT JOIN staff_profile sp ON sp.user_id = u.id
WHERE 'BusinessTransformationOfficer' = ANY(u.roles) AND u.is_active AND u.deleted_at IS NULL AND ($1 = '' OR sp.country = $1)`, x.Country); err != nil {
					return nil, err
				}
				held[x.Country] = has
			}
			if !has {
				kept = append(kept, x)
			}
		}
		prepare = kept
	default:
		prepare = nil
	}
	if n := len(prepare); n > 0 {
		out = append(out, waitingRow(r, "bt-impact-conclusions-prepare", "Prepare "+plural(n, "loan impact conclusion"),
			"Due: draft each conclusion from the verified evidence for someone else to verify.", category, "high", "Prepare Conclusions", toPrepare, n, sinceOf(prepare), lateDays))
	}
	if n := len(returned); n > 0 {
		out = append(out, waitingRow(r, "bt-impact-conclusions-returned", "Correct "+plural(n, "loan impact conclusion")+" returned to you",
			"The verifier returned it with a note on what to correct.", category, "high", "Correct Conclusions", toCorrect, n, sinceOf(returned), lateDays))
	}
	if r.role != roleIA {
		return out, nil
	}
	for _, q := range []struct{ key, title, since, from, loan string }{
		{"use", "Verify reported loan use", "t.updated_at", "bt_loan_purpose_allocation t WHERE t.status = 'reported'", "t.loan_id"},
		{"enrolment", "Verify reported enrolment", "t.created_at", "bt_enrolment_snapshot t WHERE t.status = 'reported'", "t.loan_id"},
		{"outputs", "Verify loan purpose outputs", "t.updated_at", "bt_purpose_asset_output t JOIN bt_loan_purpose_allocation o ON o.id = t.allocation_id WHERE t.status = 'reported'", "o.loan_id"},
		{"teachers", "Verify teacher completions", "t.updated_at", "bt_teacher_degree_beneficiary t WHERE t.status = 'reported' AND t.completed_on IS NOT NULL", "t.loan_id"},
	} {
		var n int
		var oldest *time.Time
		if err := s.db.QueryRow(ctx, `SELECT count(*), min(x.at) FROM (SELECT `+q.since+` at FROM `+q.from+` AND `+impactLoans(q.loan, "$1")+` ORDER BY 1 LIMIT 200) x`, mine).Scan(&n, &oldest); err != nil {
			return nil, err
		}
		if n > 0 {
			out = append(out, waitingRow(r, "bt-lending-evidence-"+q.key, fmt.Sprintf("%s (%d)", q.title, n),
				"Reported by the lending partner; it counts as evidence once IA verifies it.", category, "normal", "Open Lending Evidence",
				"/ia/lending-evidence/?tab="+q.key, n, momentDay(oldest), lateDays))
		}
	}
	return out, nil
}
