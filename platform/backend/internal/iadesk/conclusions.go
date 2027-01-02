package iadesk

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iaframework"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iapages"
)

const (
	impactReports      = "/business-transformation/impact-reports"
	impactAssessment   = "LoanImpactAssessment"
	conclusionPrepared = "bt.loan.impact_prepared"
	conclusionReturned = "bt.loan.impact_returned"
	lendingOfficer     = "BusinessTransformationOfficer"
	assessor           = "ImpactAssessment"
	referencesMost     = 50
	referenceMost      = 255
)

// classifications are what a loan impact conclusion may say.
var classifications = []string{"strong_positive", "positive", "early_progress", "mixed", "no_change", "negative", "insufficient_evidence"}

// conclusion is a loan's impact conclusion, with where it stands.
type conclusion struct {
	ID, Loan, School, Lender, Purpose, Country string
	Due                                        time.Time
	Status, State, Classification              string
	Narrative, Limitations, Note               string
	PreparedBy, PreparedAs                     string
	References                                 []string
	Before, After                              string
	Published                                  string
}

func (a *conclusion) byAssessor() bool { return a.PreparedAs == assessor }

func readConclusion(c *desk.Call, lock string) (*conclusion, error) {
	args := []any{c.Args[0]}
	loans, err := iapages.ImpactLoans(c, c.Pool, c.Person, c.Now, &args)
	if err != nil {
		return nil, err
	}
	a := &conclusion{}
	var prepared bool
	var references []byte
	found, err := c.One(`SELECT a.id, l.id, sc.name, m.name, COALESCE(pu.label, ''), COALESCE(btrim(g.country), ''), a.due_date, a.ia_status, a.classification, a.narrative,
  a.limitations, a.ia_note, COALESCE(a.prepared_by, ''), COALESCE(a.baseline_indicators->>'preparedByRole', ''), a.evidence_references,
  COALESCE(a.baseline_indicators->>'learnerCount', '—'), COALESCE(a.follow_up_indicators->>'learnerCount', '—'), a.prepared_at IS NOT NULL, l.impact_status
FROM bt_loan_impact_assessment a JOIN bt_mfi_loan l ON l.id = a.loan_id JOIN school sc ON sc.id = l.school_id LEFT JOIN region g ON g.id = sc.region_id
JOIN bt_mfi_organization m ON m.id = l.mfi_id LEFT JOIN bt_loan_purpose pu ON pu.id = l.purpose_id WHERE a.id = $1 AND a.loan_id IN `+loans+lock, args,
		&a.ID, &a.Loan, &a.School, &a.Lender, &a.Purpose, &a.Country, &a.Due, &a.Status, &a.Classification, &a.Narrative, &a.Limitations, &a.Note, &a.PreparedBy,
		&a.PreparedAs, &references, &a.Before, &a.After, &prepared, &a.Published)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, desk.Refuse(notWaitingLoan)
	}
	if err := json.Unmarshal(references, &a.References); err != nil {
		return nil, fmt.Errorf("iadesk: reading a conclusion's evidence references: %w", err)
	}
	a.State = iapages.ConclusionState(a.Status, prepared, a.PreparedBy)
	return a, nil
}

// mayPrepare is may_prepare_loan_impact: Business Transformation, or Impact
// Assessment where the country has no such officer.
func mayPrepare(c *desk.Call, a *conclusion) (bool, error) {
	if c.Is(lendingOfficer) {
		return true, nil
	}
	if !c.Is(assessor) {
		return false, nil
	}
	officers, err := c.RoleRecipients(lendingOfficer, "", a.Country)
	return len(officers) == 0, err
}

// verifies is loan_impact_verifier_basis: how the reader may verify a
// prepared conclusion, or "".
func (s *Service) verifies(c *desk.Call, a *conclusion) (string, error) {
	if a.State == iapages.ConclusionToPrepare || a.PreparedBy == c.Person.UserID {
		return "", nil
	}
	if !a.byAssessor() {
		if c.Is(assessor) && c.May(validateLoans) {
			return "ia", nil
		}
		return "", nil
	}
	how, err := s.Reviews.Reviewer(c, c.Person, a.PreparedBy, a.Country)
	var no *iaframework.Refusal
	if errors.As(err, &no) {
		return "", nil
	}
	return how, err
}

func (a *conclusion) facts() []string {
	facts := []string{"School", a.School + " · " + a.Lender, "Purpose", cmp.Or(a.Purpose, "—"), "Due", desk.DayText(&a.Due),
		"State", iapages.ConclusionStateLabel(a.State)}
	if a.State != iapages.ConclusionToPrepare {
		facts = append(facts, "Classification", iapages.ImpactLabel(a.Classification), "Narrative", a.Narrative, "Limitations", a.Limitations,
			"Evidence references", strings.Join(a.References, "\n"), "Learners, baseline then follow-up", a.Before+" → "+a.After)
	}
	return a.noted(facts)
}

func (a *conclusion) noted(facts []string) []string {
	if a.Note != "" {
		facts = append(facts, "Verifier's note", a.Note)
	}
	return facts
}

func (s *Service) conclusionDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, err := readConclusion(c, "")
	if err != nil {
		return nil, err
	}
	subtitle := a.School + " · " + iapages.ConclusionStateLabel(a.State)
	facts := a.facts()
	if a.State == iapages.ConclusionAwaiting {
		basis, err := s.verifies(c, a)
		if err != nil {
			return nil, err
		}
		if basis != "" {
			says := "Check the classification against the verified evidence before publishing."
			if basis == "cd_fallback" {
				says = "The Country Director acknowledges here only because this country has no second Impact Assessment officer."
			}
			return desk.Form("Verify loan impact conclusion", subtitle, "Save decision", append([]*desk.Item{desk.Line(says), desk.Lines(facts...)},
				decisionFields("Verify and publish the classification", "Return to the preparer")...)...), nil
		}
	}
	mine, due := a.PreparedBy == c.Person.UserID, !a.Due.After(c.Today())
	may, err := mayPrepare(c, a)
	if err != nil {
		return nil, err
	}
	if may && due && (a.State == iapages.ConclusionToPrepare || a.State == iapages.ConclusionReturned || a.State == iapages.ConclusionAwaiting && mine) {
		return a.form(subtitle), nil
	}
	says := "Read only."
	switch {
	case a.State == iapages.ConclusionAwaiting && mine:
		says = "You prepared this, so someone else verifies it."
	case a.State == iapages.ConclusionToPrepare && !due:
		says = "Not due yet."
	case a.State == iapages.ConclusionToPrepare && c.Is(assessor):
		says = "Business Transformation prepares conclusions in this country; you verify them."
	}
	return desk.Informs("Loan impact conclusion", subtitle, desk.Lines(facts...), desk.Line(says)), nil
}

func (a *conclusion) form(subtitle string) *screensv1.PageDrawer {
	was := *a
	if a.State == iapages.ConclusionToPrepare {
		was.Classification, was.Narrative, was.Limitations, was.References = "", "", "", nil
	}
	choices := desk.Choices{}
	for _, k := range classifications {
		choices = append(choices, [2]string{k, iapages.ImpactLabel(k)})
	}
	return desk.Form("Prepare loan impact conclusion", subtitle, "Send for verification",
		desk.Line("Someone other than you verifies it before the classification is published."),
		desk.Lines(a.noted(a.facts()[:8])...),
		desk.Select("classification", "Classification", was.Classification, true, choices.Options("Choose")),
		desk.Area("narrative", "What the verified evidence shows", was.Narrative, true, noteMost, "Observed after financing; do not claim the loan caused it."),
		desk.Area("limitations", "Limitations", was.Limitations, true, noteMost, ""),
		desk.Area("evidenceReferences", "Evidence references", strings.Join(was.References, "\n"), true, 0,
			"One per line: site visit, register, invoice or report references."))
}

// decideConclusion saves the form the drawer showed: a decision, or a
// conclusion prepared.
func (s *Service) decideConclusion(c *desk.Call) (desk.Answer, error) {
	a, err := readConclusion(c, " FOR UPDATE OF a")
	if err != nil {
		return desk.Answer{}, err
	}
	if c.Args[1] == "verify" || c.Args[1] == "" && c.Values.Text("decision") != "" {
		return s.verifyConclusion(c, a)
	}
	return s.prepareConclusion(c, a)
}

// snapshot is a verified learner count a conclusion rests on.
type snapshot struct {
	LearnerCount int64  `json:"learnerCount"`
	AsOfDate     string `json:"asOfDate"`
}

// restsOn is _conclusion_evidence: the verified baseline and follow-up, or
// what is missing.
func restsOn(c *desk.Call, loan string) (before, after *snapshot, err error) {
	var used, outputs bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM bt_loan_verification_requirement q JOIN bt_loan_use_result u ON u.requirement_id = q.id
    WHERE q.loan_id = $1 AND q.status = 'verified' AND u.verification_status = 'confirmed'),
  EXISTS (SELECT 1 FROM bt_purpose_asset_output o JOIN bt_loan_purpose_allocation pa ON pa.id = o.allocation_id WHERE pa.loan_id = $1 AND o.status = 'verified')
  OR EXISTS (SELECT 1 FROM bt_teacher_degree_beneficiary t WHERE t.loan_id = $1 AND t.status = 'verified')`, []any{loan}, &used, &outputs); err != nil {
		return nil, nil, err
	}
	if !used {
		return nil, nil, desk.Refuse("Verified loan use is required before an impact conclusion.")
	}
	newest := func(kind string) (*snapshot, error) {
		x := &snapshot{}
		found, err := c.One(`SELECT learner_count, to_char(as_of_date, 'YYYY-MM-DD') FROM bt_enrolment_snapshot WHERE loan_id = $1 AND kind = $2 AND status = 'verified'
 ORDER BY as_of_date DESC LIMIT 1`, []any{loan, kind}, &x.LearnerCount, &x.AsOfDate)
		if err != nil || !found {
			return nil, err
		}
		return x, nil
	}
	if before, err = newest("baseline"); err != nil {
		return nil, nil, err
	}
	if after, err = newest("follow_up"); err != nil {
		return nil, nil, err
	}
	if before == nil || after == nil && !outputs {
		return nil, nil, desk.Refuse("A verified baseline and at least one verified follow-up or purpose output are required.")
	}
	return before, after, nil
}

// prepareConclusion is prepare_loan_impact.
func (s *Service) prepareConclusion(c *desk.Call, a *conclusion) (desk.Answer, error) {
	none := desk.Answer{}
	may, err := mayPrepare(c, a)
	switch {
	case err != nil:
		return none, err
	case !c.Is(lendingOfficer, assessor):
		return none, desk.Refuse("Business Transformation prepares loan impact conclusions; Impact Assessment verifies them.")
	case !may:
		return none, desk.Refuse("Business Transformation prepares conclusions in this country; Impact Assessment verifies what they prepare.")
	case a.State == iapages.ConclusionVerified:
		return none, desk.Refuse("This conclusion is already verified and published.")
	case a.State == iapages.ConclusionAwaiting && a.PreparedBy != c.Person.UserID:
		return none, desk.Refuse("A colleague prepared this conclusion and it is waiting to be verified.")
	case a.Due.After(c.Today()):
		return none, desk.Refuse("A conclusion cannot be prepared before the assessment is due.")
	}
	before, after, err := restsOn(c, a.Loan)
	if err != nil {
		return none, err
	}
	says, narrative, limitations := c.Values.Text("classification"), clip(c.Values.Text("narrative"), noteMost), clip(c.Values.Text("limitations"), noteMost)
	if !slices.Contains(classifications, says) {
		return none, desk.Refuse("Choose a governed impact classification.")
	}
	references := []string{}
	for line := range strings.Lines(c.Values.Text("evidenceReferences")) {
		if line = strings.TrimSpace(line); line != "" && len(references) < referencesMost {
			references = append(references, clip(line, referenceMost))
		}
	}
	if narrative == "" || limitations == "" || len(references) == 0 {
		return none, desk.Refuse("An impact conclusion requires narrative, limitations and evidence references.")
	}
	was := map[string]any{"learnerCount": before.LearnerCount, "asOfDate": before.AsOfDate, "preparedByRole": c.Person.ActiveRole}
	is := map[string]any{}
	if after != nil {
		is = map[string]any{"learnerCount": after.LearnerCount, "asOfDate": after.AsOfDate}
	}
	if _, err := c.Exec(`UPDATE bt_loan_impact_assessment SET assessment_date = $2, baseline_indicators = $3, follow_up_indicators = $4, classification = $5, narrative = $6,
  limitations = $7, evidence_references = $8, prepared_by = $9, prepared_at = $10, ia_status = 'pending', ia_verified_by = NULL, ia_verified_at = NULL, updated_at = $10
 WHERE id = $1`, a.ID, c.Today(), was, is, says, narrative, limitations, references, c.Person.UserID, c.Now); err != nil {
		return none, err
	}
	again := a.State == iapages.ConclusionReturned
	a.Classification, a.PreparedBy, a.PreparedAs = says, c.Person.UserID, c.Person.ActiveRole
	verifiers, err := s.verifiers(c, a)
	if err != nil {
		return none, err
	}
	if again {
		if err := c.Settle(conclusionReturned, impactAssessment, a.ID); err != nil {
			return none, err
		}
	}
	a.tell(c, conclusionPrepared, "Loan impact conclusion to verify", "normal", verifiers...)
	back := lendingPath + "?tab=conclusions"
	if c.Is(lendingOfficer) {
		back = impactReports
	}
	return desk.Answer{Message: "Conclusion prepared and sent for verification.", Redirect: back},
		c.AuditRow(desk.Row{Action: conclusionPrepared, Kind: impactAssessment, ID: a.ID,
			Payload: map[string]any{"classification": says, "preparedByRole": c.Person.ActiveRole, "resubmitted": again}})
}

// verifiers is _verifier_ids: the country's assessors but the preparer, or
// its director when an assessor prepared it and there is no other.
func (s *Service) verifiers(c *desk.Call, a *conclusion) ([]string, error) {
	if a.byAssessor() {
		return s.Reviews.Asked(c, a.Country, a.PreparedBy)
	}
	if a.Country == "" {
		return nil, nil
	}
	return c.RoleRecipients(assessor, a.PreparedBy, a.Country)
}

func (a *conclusion) tell(c *desk.Call, event, title, priority string, to ...string) {
	body := a.School + " · " + iapages.ImpactLabel(a.Classification)
	if a.Note != "" {
		body += " · " + a.Note
	}
	c.Tells(desk.Notice{Event: event, Category: "business_transformation", Priority: priority, Title: title, Body: clip(body, noticeLength), Kind: impactAssessment,
		ID: a.ID}, to...)
}

// verifyConclusion is verify_loan_impact.
func (s *Service) verifyConclusion(c *desk.Call, a *conclusion) (desk.Answer, error) {
	none := desk.Answer{}
	switch {
	case a.State == iapages.ConclusionVerified:
		return none, desk.Refuse("This conclusion is already verified and published.")
	case a.State != iapages.ConclusionAwaiting:
		return none, desk.Refuse("Business Transformation prepares the conclusion first (or Impact Assessment, where the country has no BT officer); a different person then verifies it.")
	case a.PreparedBy == c.Person.UserID:
		return none, desk.Refuse("You prepared this conclusion, so someone else verifies it.")
	case !c.Opens(lendingPath):
		return none, desk.Refuse(desk.NoPage)
	}
	basis, err := s.verifies(c, a)
	switch {
	case err != nil:
		return none, err
	case basis == "" && a.byAssessor():
		return none, desk.Refuse("A second Impact Assessment officer in this country verifies a conclusion IA prepared; the Country Director only where there is none.")
	case basis == "":
		return none, desk.Refuse("Only Impact Assessment verifies a loan impact conclusion.")
	}
	made, note, err := decision(c, "Say what the preparer needs to correct.")
	if err != nil {
		return none, err
	}
	back := lendingPath + "?tab=conclusions"
	a.Note = note
	if made == sentBack {
		if _, err := c.Exec(`UPDATE bt_loan_impact_assessment SET ia_status = 'returned', ia_note = $2, updated_at = $3 WHERE id = $1`, a.ID, note, c.Now); err != nil {
			return none, err
		}
		if err := c.Settle(conclusionPrepared, impactAssessment, a.ID); err != nil {
			return none, err
		}
		a.tell(c, conclusionReturned, "Loan impact conclusion returned for correction", "high", a.PreparedBy)
		return desk.Answer{Message: "Conclusion returned to its preparer.", Redirect: back},
			c.AuditRow(desk.Row{Action: conclusionReturned, Kind: impactAssessment, ID: a.ID, Reason: note, Payload: map[string]any{"note": note, "basis": basis}})
	}
	// The evidence must still hold at publication.
	if _, _, err := restsOn(c, a.Loan); err != nil {
		return none, err
	}
	if _, err := c.Exec(`UPDATE bt_loan_impact_assessment SET ia_status = 'verified', ia_verified_by = $2, ia_verified_at = $3, ia_note = $4, updated_at = $3 WHERE id = $1`,
		a.ID, c.Person.UserID, c.Now, note); err != nil {
		return none, err
	}
	if _, err := c.Exec(`UPDATE bt_mfi_loan SET impact_status = $2, updated_at = $3 WHERE id = $1`, a.Loan, a.Classification, c.Now); err != nil {
		return none, err
	}
	for _, event := range []string{conclusionPrepared, conclusionReturned} {
		if err := c.Settle(event, impactAssessment, a.ID); err != nil {
			return none, err
		}
	}
	return desk.Answer{Message: "Conclusion verified and published.", Redirect: back},
		c.AuditRow(desk.Row{Action: "bt.loan.impact_verified", Kind: impactAssessment, ID: a.ID, Reason: note, Payload: map[string]any{"previousClassification": a.Published,
			"classification": a.Classification, "causalClaim": "observed_after_financing", "basis": basis, "preparedBy": a.PreparedBy}})
}
