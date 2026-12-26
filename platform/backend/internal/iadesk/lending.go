package iadesk

import (
	"cmp"
	"regexp"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iapages"
)

const (
	lendingPath     = iapages.LendingPath
	lendingEvidence = "Lending evidence"
	validateLoans   = "businessTransformation.ia.validate"
	seesLoanMoney   = "businessTransformation.sensitive.view"
	noteMost        = 4000
	stateMost       = 64
	passed          = "verified"
	sentBack        = "returned"

	notWaitingLoan = "This record is not in your country, or is no longer waiting."
	correctWhat    = "Say what the lending partner needs to correct."
	verifiedOrNot  = "Decision must be verified or returned."
)

// proof is one kind of lending evidence Impact Assessment checks: the row as
// its drawer shows it, and what the decision writes.
type proof struct {
	key, model, noun, title, waiting string
	// from reads the record: its id, its loan, its school and lender, and
	// what facts reads.
	from   string
	drawer func(c *desk.Call, r *reported) *screensv1.PageDrawer
	save   func(c *desk.Call, r *reported) (desk.Answer, error)
}

// reported is what a lending partner reported, waiting to be checked.
type reported struct {
	proof
	ID, School, Lender             string
	Purpose, Output                string
	Planned, Amount                string
	Kind, Cohort, Evidence, State  string
	AsOf                           *time.Time
	Learners, Roll, Wanted, Bought *int64
	Working                        *int64
	Teacher, Programme             string
}

func (s *Service) proofs() []proof {
	return []proof{
		{key: "use", model: "LoanPurposeAllocation", noun: "Loan use", title: "Verify loan use", waiting: "Impact Assessment verifies loan use.",
			from: `SELECT x.id, sc.name, m.name, pu.label, x.intended_output, x.planned_amount::text, COALESCE(x.reported_amount::text, ''), '', '', '', '',
  NULL::date, NULL::int, NULL::int, NULL::int, NULL::int, NULL::int, '', ''
FROM bt_loan_purpose_allocation x JOIN bt_loan_purpose pu ON pu.id = x.purpose_id JOIN bt_mfi_loan l ON l.id = x.loan_id`, drawer: useDrawer, save: decideUse},
		{key: "enrolment", model: "EnrolmentSnapshot", noun: "Enrolment snapshot", title: "Verify enrolment", waiting: "Impact Assessment verifies enrolment evidence.",
			from: `SELECT x.id, sc.name, m.name, '', '', '', '', x.kind, x.cohort_definition, x.evidence_reference, '',
  x.as_of_date, x.learner_count, sc.enrollment, NULL::int, NULL::int, NULL::int, '', ''
FROM bt_enrolment_snapshot x JOIN bt_mfi_loan l ON l.id = x.loan_id`, drawer: enrolmentDrawer, save: decideEnrolment},
		{key: "outputs", model: "PurposeSpecificAssetOutput", noun: "Purpose output", title: "Verify purpose output", waiting: "Impact Assessment verifies purpose outputs.",
			from: `SELECT x.id, sc.name, m.name, pu.label, x.asset_type || ' (' || x.unit || ')', '', '', '', '', x.evidence_reference, x.reported_completion_state,
  NULL::date, NULL::int, NULL::int, x.planned_quantity, x.reported_quantity, x.reported_operational_quantity, '', ''
FROM bt_purpose_asset_output x JOIN bt_loan_purpose_allocation pa ON pa.id = x.allocation_id JOIN bt_loan_purpose pu ON pu.id = pa.purpose_id
JOIN bt_mfi_loan l ON l.id = pa.loan_id`, drawer: outputDrawer, save: verifyOutput},
		{key: "teachers", model: "TeacherDegreeUpgradeBeneficiary", noun: "Teacher completion", title: "Verify teacher completion", waiting: "Impact Assessment verifies teacher completion.",
			from: `SELECT x.id, sc.name, m.name, '', '', '', '', '', '', x.evidence_reference, '',
  x.completed_on, NULL::int, NULL::int, NULL::int, NULL::int, NULL::int, x.anonymized_reference, x.programme || ' · ' || x.institution
FROM bt_teacher_degree_beneficiary x JOIN bt_mfi_loan l ON l.id = x.loan_id`, drawer: teacherDrawer, save: verifyTeacher},
	}
}

// lendingRoutes are the lending evidence's decisions (ia_lending_views).
func (s *Service) lendingRoutes() []desk.Route {
	out := []desk.Route{{Path: lendingPath + `conclusions/([^/]+)/?(prepare|verify)?`, Gate: impactReports, Drawer: s.conclusionDrawer, Save: s.decideConclusion}}
	for _, p := range s.proofs() {
		out = append(out, desk.Route{Path: lendingPath + p.key + `/([^/]+)/?(?:verify)?`, Gate: lendingPath,
			Drawer: func(c *desk.Call) (*screensv1.PageDrawer, error) {
				r, err := p.read(c, "")
				if err != nil {
					return nil, err
				}
				return p.drawer(c, r), nil
			},
			Save: func(c *desk.Call) (desk.Answer, error) {
				if !c.May(validateLoans) {
					return desk.Answer{}, desk.Refuse("%s", p.waiting)
				}
				r, err := p.read(c, " FOR UPDATE OF x")
				if err != nil {
					return desk.Answer{}, err
				}
				return p.save(c, r)
			}})
	}
	return out
}

// read is the record in the reader's reach that still waits to be checked.
func (p proof) read(c *desk.Call, lock string) (*reported, error) {
	args := []any{c.Args[0]}
	loans, err := iapages.ImpactLoans(c, c.Pool, c.Person, c.Now, &args)
	if err != nil {
		return nil, err
	}
	r := &reported{proof: p}
	where := " AND x.status = 'reported'"
	if p.key == "teachers" {
		where += " AND x.completed_on IS NOT NULL"
	}
	found, err := c.One(p.from+` JOIN school sc ON sc.id = l.school_id JOIN bt_mfi_organization m ON m.id = l.mfi_id
WHERE x.id = $1`+where+` AND l.id IN `+loans+lock, args, &r.ID, &r.School, &r.Lender, &r.Purpose, &r.Output, &r.Planned, &r.Amount, &r.Kind, &r.Cohort,
		&r.Evidence, &r.State, &r.AsOf, &r.Learners, &r.Roll, &r.Wanted, &r.Bought, &r.Working, &r.Teacher, &r.Programme)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, desk.Refuse(notWaitingLoan)
	}
	return r, nil
}

// shows is the drawer: its form for the verifier, the facts alone for the
// others.
func (r *reported) shows(c *desk.Call, submit string, facts []string, fields ...*desk.Item) *screensv1.PageDrawer {
	if !c.May(validateLoans) {
		return desk.Informs(r.noun, lendingEvidence, desk.Lines(facts...), desk.Line(r.waiting))
	}
	return desk.Form(r.title, lendingEvidence, submit, append([]*desk.Item{desk.Lines(facts...)}, fields...)...)
}

func (r *reported) saved(c *desk.Call, action, note, message string, payload map[string]any) (desk.Answer, error) {
	return desk.Answer{Message: message, Redirect: lendingPath + "?tab=" + r.key},
		c.AuditRow(desk.Row{Action: action, Kind: r.model, ID: r.ID, Reason: note, Payload: payload})
}

func decisionFields(verify, sendBack string) []*desk.Item {
	return []*desk.Item{desk.Select("decision", "Decision", passed, true, desk.Choices{{passed, verify}, {sentBack, sendBack}}.Options("")),
		desk.Area("note", "Note", "", false, noteMost, "Required when you return it.")}
}

// decision is what was decided and its note; sending back needs the note.
func decision(c *desk.Call, why string) (string, string, error) {
	made, note := cmp.Or(c.Values.Text("decision"), passed), clip(c.Values.Text("note"), noteMost)
	switch {
	case made != passed && made != sentBack:
		return "", "", desk.Refuse(verifiedOrNot)
	case made == sentBack && note == "":
		return "", "", desk.Refuse("%s", why)
	}
	return made, note, nil
}

func count(n *int64) string {
	if n == nil {
		return "—"
	}
	return strconv.FormatInt(*n, 10)
}

func useDrawer(c *desk.Call, r *reported) *screensv1.PageDrawer {
	facts := []string{"School", r.School + " · " + r.Lender, "Purpose", r.Purpose, "Intended output", r.Output}
	amount := ""
	if c.May(seesLoanMoney) {
		facts, amount = append(facts, "Planned", r.Planned, "Reported use", r.Amount), r.Amount
	}
	fields := decisionFields("Verify the amount below", "Return to the lending partner")
	money := desk.Input("text", "verifiedAmount", "Verified amount", amount, false)
	money.GetField().Help = "No more than the reported use."
	return r.shows(c, "Save decision", facts, fields[0], money, fields[1])
}

var amountText = regexp.MustCompile(`^\d{1,12}(\.\d{1,2})?$`)

// decideUse is verify_purpose_use.
func decideUse(c *desk.Call, r *reported) (desk.Answer, error) {
	none := desk.Answer{}
	made, note, err := decision(c, correctWhat)
	if err != nil {
		return none, err
	}
	if r.Amount == "" {
		return none, desk.Refuse("Partner-reported use is required before verification.")
	}
	const said = "Loan use decision saved."
	if made == sentBack {
		if _, err := c.Exec(`UPDATE bt_loan_purpose_allocation SET status = 'returned', verification_note = $2, updated_at = $3 WHERE id = $1`, r.ID, note, c.Now); err != nil {
			return none, err
		}
		return r.saved(c, "bt.loan.purpose_use_returned", note, said, map[string]any{"reportedAmount": r.Amount, "note": note})
	}
	amount := strings.ReplaceAll(c.Values.Text("verifiedAmount"), ",", "")
	switch {
	case amount == "":
		return none, desk.Refuse("Verified use is required.")
	case !amountText.MatchString(amount):
		return none, desk.Refuse("Verified use must be an amount of zero or more, with no more than two decimal places.")
	}
	n, err := c.Exec(`UPDATE bt_loan_purpose_allocation SET verified_amount = $2::numeric, status = 'verified', verified_by = $3, verified_at = $4, verification_note = $5,
  updated_at = $4 WHERE id = $1 AND $2::numeric <= reported_amount`, r.ID, amount, c.Person.UserID, c.Now, note)
	if err != nil {
		return none, err
	}
	if n == 0 {
		return none, desk.Refuse("Verified use cannot exceed partner-reported use.")
	}
	return r.saved(c, "bt.loan.purpose_use_verified", note, said, map[string]any{"reportedAmount": r.Amount, "verifiedAmount": amount})
}

func enrolmentDrawer(c *desk.Call, r *reported) *screensv1.PageDrawer {
	return r.shows(c, "Save decision", []string{"School", r.School + " · " + r.Lender, "Snapshot", iapages.SnapshotKind(r.Kind) + " as of " + desk.DayText(r.AsOf),
		"Learners reported", count(r.Learners), "School record", count(r.Roll), "Cohort", cmp.Or(r.Cohort, "—"), "Evidence", cmp.Or(r.Evidence, "—")},
		decisionFields("Verify", "Return to the lending partner")...)
}

// decideEnrolment is verify_enrolment_snapshot.
func decideEnrolment(c *desk.Call, r *reported) (desk.Answer, error) {
	made, note, err := decision(c, correctWhat)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE bt_enrolment_snapshot SET status = $2, verified_by = $3, verified_at = $4, updated_at = $4 WHERE id = $1`, r.ID, made, c.Person.UserID,
		c.Now); err != nil {
		return desk.Answer{}, err
	}
	return r.saved(c, "bt.loan.enrolment_"+made, note, "Enrolment decision saved.", map[string]any{"decision": made, "note": note})
}

func outputDrawer(c *desk.Call, r *reported) *screensv1.PageDrawer {
	number := func(name, label string, value *int64, required bool) *desk.Item {
		low, text := 0.0, "0"
		if value != nil {
			text = count(value)
		}
		item := desk.Input("number", name, label, text, required)
		item.GetField().Min = &low
		return item
	}
	state := desk.Input("text", "completionState", "Verified state", "", false)
	most := int32(stateMost)
	state.GetField().MaxLength, state.GetField().Placeholder = &most, "for example: installed and in use"
	return r.shows(c, "Verify output", []string{"School", r.School, "Purpose", r.Purpose, "Output", r.Output,
		"Planned · reported · operational", count(r.Wanted) + " · " + count(r.Bought) + " · " + count(r.Working), "Reported state", cmp.Or(r.State, "—"),
		"Evidence", cmp.Or(r.Evidence, "—")}, number("verifiedQuantity", "Verified quantity", r.Bought, true),
		number("verifiedOperationalQuantity", "Verified operational quantity", r.Working, false), state)
}

func wholeNumber(text, label string) (int64, error) {
	n, err := strconv.ParseInt(text, 10, 32)
	switch {
	case err != nil:
		return 0, desk.Refuse("%s must be a whole number.", label)
	case n < 0:
		return 0, desk.Refuse("%s must be zero or greater.", label)
	}
	return n, nil
}

// verifyOutput is verify_asset_output.
func verifyOutput(c *desk.Call, r *reported) (desk.Answer, error) {
	none := desk.Answer{}
	if r.Bought == nil || r.Evidence == "" {
		return none, desk.Refuse("Reported output and evidence are required before verification.")
	}
	there, err := wholeNumber(c.Values.Text("verifiedQuantity"), "Verified quantity")
	if err != nil {
		return none, err
	}
	working, err := wholeNumber(cmp.Or(c.Values.Text("verifiedOperationalQuantity"), "0"), "Verified operational quantity")
	if err != nil {
		return none, err
	}
	if there > *r.Bought || working > there {
		return none, desk.Refuse("Verified quantity cannot exceed reported quantity and operational quantity cannot exceed verified quantity.")
	}
	if _, err := c.Exec(`UPDATE bt_purpose_asset_output SET verified_quantity = $2, verified_operational_quantity = $3, verified_completion_state = $4, status = 'verified',
  verified_by = $5, verified_at = $6, updated_at = $6 WHERE id = $1`, r.ID, there, working, clip(c.Values.Text("completionState"), stateMost), c.Person.UserID,
		c.Now); err != nil {
		return none, err
	}
	return r.saved(c, "bt.loan.purpose_output_verified", "", "Purpose output verified.", map[string]any{"verifiedQuantity": there, "operationalQuantity": working})
}

func teacherDrawer(c *desk.Call, r *reported) *screensv1.PageDrawer {
	return r.shows(c, "Verify completion", []string{"School", r.School, "Teacher reference", r.Teacher, "Programme", r.Programme, "Completed", desk.DayText(r.AsOf),
		"Evidence", cmp.Or(r.Evidence, "—")}, desk.Line("Check the certificate reference before verifying."), desk.Area("note", "Note", "", false, noteMost, ""))
}

// verifyTeacher is verify_teacher_completion.
func verifyTeacher(c *desk.Call, r *reported) (desk.Answer, error) {
	if r.Evidence == "" {
		return desk.Answer{}, desk.Refuse("Completion date and evidence are required for verification.")
	}
	if _, err := c.Exec(`UPDATE bt_teacher_degree_beneficiary SET programme_status = 'verified_completed', status = 'verified', verified_by = $2, verified_at = $3, updated_at = $3
 WHERE id = $1`, r.ID, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	note := clip(c.Values.Text("note"), noteMost)
	return r.saved(c, "bt.loan.teacher_completion_verified", note, "Teacher completion verified.", map[string]any{"note": note})
}
