package iadesk

import (
	"net/url"
	"strconv"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iasampling"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const (
	samplesPath = "/ia/samples/"
	ofSSA       = "ssa_record"
	graded      = "This sample already has an outcome."
	noSample    = "Sample not found."
)

func (s *Service) sampleRoutes() []desk.Route {
	return []desk.Route{
		{Path: "/ia/samples/draw", Gate: samplesPath, Save: s.draw,
			Drawer: desk.Confirm("Draw this week now", "", "A share of last week's verified activities and confirmed SSA records in your country is drawn for a second look, without waiting for Monday.", "Draw Samples")},
		{Path: `/ia/samples/([^/]+)/outcome`, Gate: samplesPath, Drawer: s.outcomeDrawer, Save: s.outcome},
		{Path: `/ia/samples/([^/]+)/resolve`, Gate: samplesPath, Drawer: s.resolveDrawer, Save: s.resolve},
		{Path: `/ia/samples/([^/]+)/field-check`, Gate: samplesPath, Save: s.fieldCheck,
			Drawer: desk.Confirm("Ask for a field back-check", "", "The sample is marked for a visit. You then request the visit from the school's owner, who approves it.", "Mark for a Visit")},
	}
}

// sample is one drawn check.
type sample struct{ ID, Subject, Method, Status, Note, Verifier, Activity, SSA, School, SchoolCode, SchoolName string }

func (x *sample) scores() bool { return x.Subject == ofSSA && x.SSA != "" }

// readSample is the sample, held for the save.
func readSample(c *desk.Call, lock string) (*sample, error) {
	rows, err := desk.Rows[sample](c, `SELECT v.id, v.subject_type, v.method, v.status, v.outcome_note, v.original_verifier, COALESCE(v.activity_id, ''), COALESCE(v.ssa_record_id, ''),
  COALESCE(s.id, ''), COALESCE(s.school_id, ''), COALESCE(s.name, '') FROM ia_verification_sample v LEFT JOIN activity a ON a.id = v.activity_id
 LEFT JOIN ssa_record r ON r.id = v.ssa_record_id LEFT JOIN school s ON s.id = CASE WHEN v.subject_type = 'ssa_record' AND r.id IS NOT NULL THEN r.school_id ELSE a.school_id END
WHERE v.id = $1`+lock, c.Args[0])
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, desk.Refuse(noSample)
	}
	return &rows[0], nil
}

// mayGrade is _assert_may_grade.
func (s *Service) mayGrade(c *desk.Call, x *sample) error {
	if x.Verifier == c.Person.UserID {
		return desk.Refuse("The original verifier cannot grade their own check.")
	}
	if x.scores() {
		_, _, err := s.Scores.May(c, x.SSA)
		if words, refused := desk.Said(err); refused {
			return desk.Refuse("You may not grade this SSA sample: %s", words)
		}
		return err
	}
	w, err := read(c, x.Activity, "")
	if err != nil {
		return err
	}
	may := false
	if w != nil {
		if may, err = mayVerify(c, w); err != nil {
			return err
		}
	}
	if !may {
		return desk.Refuse("Only a verifier may record a sample outcome.")
	}
	if in, err := inCountry(c, x.Activity); err != nil {
		return err
	} else if in == nil {
		return desk.Refuse("This sample belongs to work outside your country.")
	}
	return nil
}

func (x *sample) title(words string) string {
	if x.SchoolName == "" {
		return words
	}
	return words + ": " + x.SchoolName
}

func (s *Service) outcomeDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	x, err := readSample(c, "")
	if err != nil {
		return nil, err
	}
	if x.Status != "pending" {
		return nil, desk.Refuse(graded)
	}
	if err := s.mayGrade(c, x); err != nil {
		return nil, err
	}
	effect := "A disputed activity leaves analytics until the dispute is resolved."
	if x.scores() {
		effect = "A disputed SSA is returned to its collector."
	}
	note := desk.Area("note", "What you found", "", false, 1000, "Required when you dispute it")
	status := c.Query.Get("status")
	if !desk.Among(status, "confirmed", "disputed") {
		status = ""
	}
	return desk.Form(x.title("Grade this sample"), "", "Save Outcome",
		desk.Select("status", "Outcome", status, true, desk.Choices{{"confirmed", "Confirmed: it holds up"}, {"disputed", "Disputed: it does not hold up"}}.Options("Choose an outcome")),
		note, desk.Line(effect)), nil
}

// outcome is record_outcome.
func (s *Service) outcome(c *desk.Call) (desk.Answer, error) {
	fail := func(err error) (desk.Answer, error) { return desk.Answer{}, err }
	status, note := c.Values.Text("status"), c.Values.Text("note")
	if !desk.Among(status, "confirmed", "disputed") {
		return fail(desk.Refuse("Choose confirmed or disputed."))
	}
	disputed := status == "disputed"
	if disputed && note == "" {
		return fail(desk.Refuse("Say what did not hold up."))
	}
	x, err := readSample(c, " FOR UPDATE OF v")
	if err != nil {
		return fail(err)
	}
	if x.Status != "pending" {
		return fail(desk.Refuse(graded))
	}
	if err := s.mayGrade(c, x); err != nil {
		return fail(err)
	}
	if _, err := c.Exec(`UPDATE ia_verification_sample SET status = $2, outcome_note = $3, checked_by = $4, checked_at = $5, updated_at = $5 WHERE id = $1`,
		x.ID, status, note, c.Person.UserID, c.Now); err != nil {
		return fail(err)
	}
	if x.scores() {
		if _, err := c.Exec(`UPDATE ssa_record SET qa_reviewed_by_user_id = $2, qa_reviewed_at = $3 WHERE id = $1`, x.SSA, c.Person.UserID, c.Now); err != nil {
			return fail(err)
		}
	}
	said := "Sample recorded as confirmed."
	switch {
	case disputed && x.scores():
		said = "Sample recorded as disputed. The SSA was returned to its collector."
		found, basis, err := s.Scores.May(c, x.SSA)
		if err != nil {
			return fail(err)
		}
		if err := s.Scores.Return(c, found, basis, "Sample check disputed: "+note); err != nil {
			return fail(err)
		}
	case disputed:
		said = "Sample recorded as disputed. The activity is excluded from analytics until the dispute is resolved."
		if _, err := c.Exec(`UPDATE ia_verification_history SET analytics_included = false WHERE activity_id = $1`, x.Activity); err != nil {
			return fail(err)
		}
		if err := c.AuditRow(desk.Row{Action: "verification_sample_excluded", Kind: "Activity", ID: x.Activity, Reason: note, Payload: map[string]any{"sampleId": x.ID}}); err != nil {
			return fail(err)
		}
	}
	return desk.Answer{Message: said, Redirect: samplesPath},
		c.Audit("verification_sample_graded", "VerificationSample", x.ID, map[string]any{"status": status, "note": note, "subject": x.Subject})
}

// disputedActivity is a sample whose dispute can still be resolved.
func (s *Service) disputedActivity(c *desk.Call, lock string) (*sample, error) {
	x, err := readSample(c, lock)
	if err != nil {
		return nil, err
	}
	if x.Status != "disputed" || x.Subject == ofSSA {
		return nil, desk.Refuse("Only a disputed activity sample can be resolved.")
	}
	if err := s.mayGrade(c, x); err != nil {
		return nil, err
	}
	var excluded bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM ia_verification_history WHERE activity_id = $1 AND NOT analytics_included)`, []any{x.Activity}, &excluded); err != nil {
		return nil, err
	}
	if !excluded {
		return nil, desk.Refuse("This dispute is already resolved.")
	}
	return x, nil
}

func (s *Service) resolveDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	x, err := s.disputedActivity(c, "")
	if err != nil {
		return nil, err
	}
	return desk.Form(x.title("Resolve the dispute"), "", "Resolve", desk.Facts("What was found", x.Note),
		desk.Area("note", "What was corrected", "", true, 1000, ""), desk.Line("The activity counts in analytics again.")), nil
}

// resolve is resolve_dispute.
func (s *Service) resolve(c *desk.Call) (desk.Answer, error) {
	note := c.Values.Text("note")
	if note == "" {
		return desk.Answer{}, desk.Refuse("Say what was corrected.")
	}
	x, err := s.disputedActivity(c, " FOR UPDATE OF v")
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE ia_verification_history SET analytics_included = true WHERE activity_id = $1 AND NOT analytics_included`, x.Activity); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE ia_verification_sample SET outcome_note = $2, updated_at = $3 WHERE id = $1`, x.ID,
		x.Note+"\nResolved "+c.Today().Format("2 Jan 2006")+": "+note, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Dispute resolved; the activity counts again.", Redirect: samplesPath + "?status=disputed"},
		c.AuditRow(desk.Row{Action: "verification_sample_resolved", Kind: "VerificationSample", ID: x.ID, Reason: note, Payload: map[string]any{"activityId": x.Activity}})
}

// fieldCheck is request_field_check: the sample marked for a visit, and the
// school's own planning opened to ask for it.
func (s *Service) fieldCheck(c *desk.Call) (desk.Answer, error) {
	x, err := readSample(c, " FOR UPDATE OF v")
	if err != nil {
		return desk.Answer{}, err
	}
	if x.Status != "pending" {
		return desk.Answer{}, desk.Refuse(graded)
	}
	if err := s.mayGrade(c, x); err != nil {
		return desk.Answer{}, err
	}
	if x.School == "" {
		return desk.Answer{}, desk.Refuse("This sample has no school to visit; check it from the record.")
	}
	said := desk.Answer{Message: "Request the back-check visit to " + x.SchoolName + ": the school's owner approves it.",
		Redirect: samplesPath + "?" + url.Values{"status": {"pending"}}.Encode()}
	if x.Method == "field" {
		return said, nil
	}
	if _, err := c.Exec(`UPDATE ia_verification_sample SET method = 'field', updated_at = $2 WHERE id = $1`, x.ID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return said, c.Audit("verification_sample_field_check", "VerificationSample", x.ID, map[string]any{"schoolId": x.School})
}

// draw is ia_sample_draw_action, for the reader's own country.
func (s *Service) draw(c *desk.Call) (desk.Answer, error) {
	scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
	if err != nil {
		return desk.Answer{}, err
	}
	var country *string
	if scope.CountryScope && scope.Country != "" {
		country = &scope.Country
	}
	made, err := iasampling.DrawFor(c, c.Tx(), c.Now, c.Zone, country, c.Person.UserID)
	if err != nil {
		return desk.Answer{}, err
	}
	said := "Nothing new to draw: last week's verifications are already sampled."
	switch {
	case made == 1:
		said = "1 record drawn for a second look."
	case made > 1:
		said = strconv.Itoa(made) + " records drawn for a second look."
	}
	return desk.Answer{Message: said, Redirect: samplesPath}, nil
}
