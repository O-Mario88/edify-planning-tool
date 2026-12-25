package iadesk

import (
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/formdesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/plreview"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ssadesk"
)

const (
	evidencePath  = "/ia/partner-evidence/"
	oversightPath = "/partner-oversight/"
	myPlanPath    = "/my-plan/"
	byVerifier    = "ia_confirmation"
	byMonitor     = "managing_staff_for_partner"
	mostLearners  = 1_000_000
)

func (s *Service) partnerRoutes() []desk.Route {
	return []desk.Route{
		{Path: `/ia/partner-evidence/([^/]+)/complete`, Gate: evidencePath, Drawer: s.completeDrawer, Save: s.complete},
		{Path: `/ia/partner-evidence/([^/]+)/return`, Gate: evidencePath, Drawer: s.partnerReturnDrawer, Save: s.partnerReturn},
		{Path: "/partner-oversight/verify", Gate: oversightPath, Drawer: s.reviewDrawer, Save: s.review},
		{Path: "/partner-oversight/return", Gate: oversightPath, Drawer: s.reviewReturnDrawer, Save: s.reviewReturn},
		{Path: `/activities/([^/]+)/salesforce-id(?:/action)?`, Gate: myPlanPath, Drawer: s.referenceDrawer, Save: s.reference},
		{Path: `/activities/([^/]+)/partner-ssa-complete`, Open: true, Drawer: s.scoresDrawer, Save: s.scores},
	}
}

// uploaded is the form's own line: the popup's button, or that there is none.
func (w *work) uploaded() *desk.Item {
	if !w.Files {
		return desk.Note("No "+w.form()+" was uploaded with this submission. Return it to "+w.partner()+" with the reason.", "warning")
	}
	return desk.Link("View Uploaded "+w.form(), formdesk.FormPath(w.ID))
}

func (w *work) partner() string {
	if w.PartnerName == "" {
		return "the Partner"
	}
	return w.PartnerName
}

// evidenceWork is partner work on Partner Evidence, in the reader's country.
func evidenceWork(c *desk.Call) (*work, error) {
	w, err := inCountry(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	if w == nil || w.Delivery != partnerWork {
		return nil, desk.Refuse(gone)
	}
	return w, nil
}

func (s *Service) completeDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	w, err := evidenceWork(c)
	if err != nil {
		return nil, err
	}
	if w.ssaSupport() {
		return s.scoresForm(c, w)
	}
	attendance := "Not recorded"
	if w.Heads > 0 {
		attendance = strconv.Itoa(w.Heads) + " participants"
	}
	delivered := "Not recorded"
	if w.Delivered != nil {
		delivered = desk.DayText(w.Delivered)
	}
	id := desk.Input("text", "salesforce_id", "Salesforce ID", w.Salesforce, true)
	id.GetField().Help = "A duplicate ID is rejected. Today's date and your name are recorded with it."
	id.GetField().Placeholder = "The activity's Salesforce entry ID"
	more, err := s.shown(c, w)
	if err != nil {
		return nil, err
	}
	after := "the partner becomes eligible for payment."
	if w.Online {
		after = "this training was online, so nothing is paid."
	}
	return desk.Form("Record Salesforce reference for "+w.where("partner work"), myplan.TypeLabel(w.Kind), "Record ID and complete",
		slices.Concat([]*desk.Item{desk.Facts("Delivered", delivered, "Attendance", attendance), w.uploaded()}, more, []*desk.Item{
			desk.Line("Completing verifies the evidence and stores the reference you enter. The system does not contact Salesforce, and " + after),
			id, desk.Area("verification_note", "Verification note (optional)", "", false, 500, "")})...), nil
}

// complete is ia_partner_complete_action.
func (s *Service) complete(c *desk.Call) (desk.Answer, error) {
	w, err := evidenceWork(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if w.ssaSupport() {
		return s.keepScores(c, w)
	}
	return desk.Answer{Message: "Verified and confirmed.", Redirect: evidencePath},
		s.confirmFor(c, w, c.Values.Text("salesforce_id"), "Only Impact Assessment or this activity's monitoring staff member may confirm partner work.")
}

// confirmFor is ia_confirm for partner work.
func (s *Service) confirmFor(c *desk.Call, w *work, salesforceID, denied string) error {
	may, _, err := mayConfirmPartner(c, w)
	if err != nil {
		return err
	}
	if !may {
		return desk.Refuse("%s", denied)
	}
	return s.confirm(c, w, salesforceID, c.Values.Text("verification_note"), byVerifier)
}

const (
	monitorOnly = "Partner-owned activity — staff can only monitor."
	scoresFirst = "This is SSA Support — complete it from the Complete drawer, which records the scores and the enrolment with the Salesforce ID."
	idLocked    = "Salesforce ID is locked after IA confirmation. Ask IA to return the activity to make a correction."
)

// referenceWork is partner work whose Salesforce entry this person may
// record; a staff activity's own drawer answers for staff work.
func referenceWork(c *desk.Call) (*work, error) {
	w, err := read(c, c.Args[0], "")
	if err != nil {
		return nil, err
	}
	if w == nil || w.Delivery != partnerWork {
		return nil, desk.ErrPass
	}
	may, _, err := mayConfirmPartner(c, w)
	switch {
	case err != nil:
		return nil, err
	case !may:
		return nil, desk.Refuse(monitorOnly)
	}
	return w, nil
}

// referenceDrawer is salesforce_id_drawer_view for partner work.
func (s *Service) referenceDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	w, err := referenceWork(c)
	if err != nil {
		return nil, err
	}
	items := []*desk.Item{}
	if w.Status == awaiting && !w.ssaSupport() {
		items = append(items, desk.Note("The partner has uploaded its form. Recording the Salesforce ID completes this partner activity and releases it to the accountant.", "info"))
	}
	id := desk.Input("text", "salesforce_id", "Salesforce activity ID", w.Salesforce, true)
	id.GetField().Placeholder = "e.g. SV-11223344, SVE-11223344 or TS-998877"
	id.GetField().Help = "SV- or SVE- for a visit, TS- for a training, or the record's own Salesforce ID — any one of them."
	return desk.Form("Enter Salesforce ID for "+w.where("partner work"), "", "Save Salesforce ID", append(items, id)...), nil
}

// reference is salesforce_id_action for partner work: the entry completes
// what waits for verification.
func (s *Service) reference(c *desk.Call) (desk.Answer, error) {
	w, err := referenceWork(c)
	if err != nil {
		return desk.Answer{}, err
	}
	given := c.Values.Text("salesforce_id")
	switch {
	case given == "":
		return desk.Answer{}, desk.Refuse("SF ID cannot be blank.")
	case w.Verification == "confirmed":
		return desk.Answer{}, desk.Refuse(idLocked)
	case w.Status == awaiting && w.ssaSupport():
		return desk.Answer{}, desk.Refuse(scoresFirst)
	case w.Status != awaiting:
		return desk.Answer{Message: "Salesforce ID saved."}, reserve(c, w, given, byMonitor)
	}
	return desk.Answer{Message: "Salesforce ID saved. The activity is complete."}, s.confirm(c, w, given, c.Values.Text("verification_note"), byVerifier)
}

func (s *Service) partnerReturnDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	w, err := evidenceWork(c)
	if err != nil {
		return nil, err
	}
	more, err := s.shown(c, w)
	if err != nil {
		return nil, err
	}
	reason := desk.Input("text", "reason", "Return reason", "", true)
	reason.GetField().Placeholder = "Why this cannot be verified as submitted"
	fix := desk.Input("text", "correction_fields", "Evidence or field to correct", "", true)
	fix.GetField().Placeholder = "e.g. attendance photo"
	return desk.Form("Return "+w.where("partner work")+" for correction", "", "Return to partner",
		append(more, desk.Line("The partner corrects and resubmits from the same evidence page."), reason, fix,
			desk.Area("instruction", "Detailed instruction", "", true, 1000, "Exactly what the partner should do"),
			desk.Day("deadline", "Deadline (optional)", "", false, ""))...), nil
}

// partnerReturn is ia_return.
func (s *Service) partnerReturn(c *desk.Call) (desk.Answer, error) {
	fail := func(err error) (desk.Answer, error) { return desk.Answer{}, err }
	w, err := evidenceWork(c)
	if err != nil {
		return fail(err)
	}
	may, err := mayVerify(c, w)
	switch {
	case err != nil:
		return fail(err)
	case !may:
		return fail(desk.Refuse("Only Impact Assessment may return this work."))
	case w.Status != awaiting:
		return fail(desk.Refuse(notWaiting))
	}
	reason := c.Values.Text("reason")
	if reason == "" {
		return fail(desk.Refuse("Return reason is required."))
	}
	note := reason
	for _, part := range [][2]string{{"correction_fields", "Correct: "}, {"instruction", ""}, {"deadline", "Deadline: "}} {
		if v := c.Values.Text(part[0]); v != "" {
			note += " · " + part[1] + v
		}
	}
	return desk.Answer{Message: "Returned to the Partner.", Redirect: evidencePath}, s.sendBack(c, w, note, "returned_by_ia", reason)
}

// reviewable is partner work on Partner Monitoring this reader decides.
func reviewable(c *desk.Call) (*work, bool, error) {
	id := strings.TrimSpace(c.Query.Get("activity_id"))
	if id == "" {
		id = c.Values.Text("activity_id")
	}
	w, err := read(c, id, "")
	if err != nil {
		return nil, false, err
	}
	if w == nil || w.Delivery != partnerWork {
		return nil, false, desk.Refuse("This Partner activity no longer exists.")
	}
	may, verifier, err := mayConfirmPartner(c, w)
	switch {
	case err != nil:
		return nil, false, err
	case !may:
		return nil, false, desk.Refuse(mayNotDecide)
	case w.Status != awaiting:
		return nil, false, desk.Refuse("This work is not waiting for verification.")
	}
	return w, verifier, inside(c, w, verifier)
}

// inside is _assert_in_scope for who may decide: a verifier within their
// country, a monitor on the work that names them.
func inside(c *desk.Call, w *work, verifier bool) error {
	if !verifier {
		return nil
	}
	scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
	if err != nil || !scope.CountryScope || scope.Country == "" {
		return err
	}
	in, err := read(c, w.ID, " AND "+schoolprofile.ActivityInCountry(2), scope.CountryIDs())
	if err == nil && in == nil {
		err = desk.Refuse("Activity outside your country.")
	}
	return err
}

func (s *Service) reviewDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	w, _, err := reviewable(c)
	if err != nil {
		return nil, err
	}
	title, by := "Verify "+w.where("Partner work"), "Submitted by "+w.partner()
	if !w.Files {
		return desk.Informs(title, by, w.facts(), w.uploaded()), nil
	}
	label, hint := "Salesforce Activity ID", "SV-… or SVE-…"
	switch w.kind() {
	case "training":
		label, hint = "Training ID", "TS-…"
	case "visit":
		label = "Visit ID"
	}
	more, err := s.shown(c, w)
	if err != nil {
		return nil, err
	}
	items := append([]*desk.Item{w.facts(), w.uploaded()}, more...)
	if w.Salesforce == "" {
		id := desk.Input("text", "salesforce_id", label, "", true)
		id.GetField().Placeholder = hint
		items = append(items, id)
	}
	return desk.Form(title, by, "Verify & Confirm", append(items, desk.Area("verification_note", "Note (optional)", "", false, 500, ""))...), nil
}

// review is partner_verify_submit_view.
func (s *Service) review(c *desk.Call) (desk.Answer, error) {
	w, _, err := reviewable(c)
	if err != nil {
		return desk.Answer{}, err
	}
	id := c.Values.Text("salesforce_id")
	if id == "" {
		id = w.Salesforce
	}
	if id == "" {
		return desk.Answer{}, desk.Refuse("Enter the Salesforce Activity ID to confirm this work.")
	}
	return desk.Answer{Message: "Verified and confirmed."}, s.confirm(c, w, id, c.Values.Text("verification_note"), byVerifier)
}

// partnerReasons are the owner's two, then every other return's.
func partnerReasons() desk.Choices {
	out := desk.Choices{}
	for _, r := range slices.Concat([]string{"Evidence not uploaded", "Wrong file uploaded as evidence"}, plreview.ReturnReasons(),
		[]string{"Attendance form missing or unreadable", "Participant numbers do not match the attendance form", "Evidence missing or unclear"}) {
		out = append(out, [2]string{plreview.ReturnReasonValue(r), r})
	}
	return out
}

func (s *Service) reviewReturnDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	w, _, err := reviewable(c)
	if err != nil {
		return nil, err
	}
	return desk.Form("Return "+w.where("Partner work")+" for correction", "To "+w.partner(), "Return to Partner",
		desk.Checks("reasons", "What is wrong", nil, partnerReasons().Options("")),
		desk.Area("comment", "Reason for returning", "", true, 1000, "Exactly what "+w.partner()+" must fix before resubmitting"),
		desk.Line(w.partner()+" is told, corrects the evidence and resubmits from the same evidence page.")), nil
}

// reviewReturn is return_partner_work.
func (s *Service) reviewReturn(c *desk.Call) (desk.Answer, error) {
	w, verifier, err := reviewable(c)
	if err != nil {
		return desk.Answer{}, err
	}
	comment := c.Values.Text("comment")
	if comment == "" {
		return desk.Answer{}, desk.Refuse("Say why the work is going back, so the Partner knows what to fix.")
	}
	role, status := "Impact Assessment", "returned_by_ia"
	if !verifier {
		status = "returned"
		role = desk.Choices{{"CCEO", "CCEO"}, {"Program Lead", "Programme Lead"}, {"ProjectCoordinator", "Project Coordinator"}}.Label(c.Person.ActiveRole)
	}
	who := role
	if name := strings.TrimSpace(c.Person.Name); name != "" {
		who = name + " (" + role + ")"
	}
	reason := plreview.ReturnNote(picked(c, partnerReasons()), comment)
	return desk.Answer{Message: "Returned to the Partner."}, s.sendBack(c, w, "Returned by "+who+": "+reason, status, reason)
}

// scoresWork is a partner's SSA visit this reader completes.
func scoresWork(c *desk.Call) (*work, error) {
	if !c.Opens(myPlanPath) && !c.Opens(evidencePath) {
		return nil, desk.Refuse(desk.NoPage)
	}
	w, err := read(c, c.Args[0], "")
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, desk.Refuse(gone)
	}
	return w, nil
}

func (s *Service) scoresDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	w, err := scoresWork(c)
	if err != nil {
		return nil, err
	}
	return s.scoresForm(c, w)
}

// mayScore is can_complete_partner_ssa_support, and that the visit waits.
func mayScore(c *desk.Call, w *work) (verifier bool, err error) {
	may, verifier, err := mayConfirmPartner(c, w)
	switch {
	case err != nil:
		return false, err
	case !may || !w.ssaSupport():
		return false, desk.Refuse(mayNotSSA)
	case w.Status != awaiting:
		return false, desk.Refuse("The partner must submit the completed SSA evidence before scores and enrolment can be recorded.")
	}
	return verifier, inside(c, w, verifier)
}

// assessed is visit_assessment_date: the day the scores were taken.
func assessed(c *desk.Call, w *work) time.Time {
	switch {
	case w.Delivered != nil:
		return *w.Delivered
	case w.Started != nil:
		return w.Started.In(c.Zone)
	case w.Planned != nil:
		return *w.Planned
	}
	return c.Today()
}

func (s *Service) scoresForm(c *desk.Call, w *work) (*screensv1.PageDrawer, error) {
	if _, err := mayScore(c, w); err != nil {
		return nil, err
	}
	state := "not uploaded"
	if w.Files {
		state = "uploaded"
	}
	learners := ""
	if w.Learners != nil {
		learners = strconv.Itoa(*w.Learners)
	}
	low, most := 1.0, float64(mostLearners)
	id := desk.Input("text", "salesforce_id", "Salesforce activity ID", w.Salesforce, true)
	id.GetField().Placeholder, id.GetField().Help = "SV-… or SVE-…", "The school visit ID — SV- or SVE-, or the record's own Salesforce ID."
	items := slices.Concat([]*desk.Item{
		desk.Line("Partner SSA support assessed on " + assessed(c, w).Format("2 Jan 2006") + " · " + w.form() + " " + state),
		desk.Heading("SSA intervention scores"), desk.Line("All eight scores from the assessment, each from 0 to 10."),
	}, ssadesk.ScoreItems(), []*desk.Item{
		desk.Field(&desk.F{Name: "enrollment", Label: "Pupil enrolment", Kind: "number", Required: true, Value: learners, Min: &low, Max: &most,
			Help: "Current learners. Updates the School Directory, not the SSA enrolment score."}),
		id, desk.Area("verification_note", "Completion note (optional)", "", false, 500, ""),
	})
	return desk.Form("Update SSA scores for "+w.SchoolName, "", "Save SSA and complete", items...), nil
}

func (s *Service) scores(c *desk.Call) (desk.Answer, error) {
	w, err := scoresWork(c)
	if err != nil {
		return desk.Answer{}, err
	}
	return s.keepScores(c, w)
}

// keepScores is complete_partner_ssa_support: the scores, the school's
// learners and the visit's confirmation, together or not at all.
func (s *Service) keepScores(c *desk.Call, w *work) (desk.Answer, error) {
	fail := func(err error) (desk.Answer, error) { return desk.Answer{}, err }
	verifier, err := mayScore(c, w)
	if err != nil {
		return fail(err)
	}
	learners, err := strconv.Atoi(c.Values.Text("enrollment"))
	switch {
	case err != nil:
		return fail(desk.Refuse("Pupil enrolment must be a whole number."))
	case learners < 1:
		return fail(desk.Refuse("Pupil enrolment must be at least 1 learner."))
	case learners > mostLearners:
		return fail(desk.Refuse("Pupil enrolment cannot exceed 1,000,000 learners."))
	}
	given, err := ssadesk.Scores(c.Values)
	if err != nil {
		return fail(err)
	}
	day := assessed(c, w)
	record, err := s.Scores.PartnerVisit(c, w.School, w.ID, w.Partner, day, given)
	if err != nil {
		return fail(err)
	}
	date := day.Format(time.DateOnly)
	if _, err := c.Exec(`SELECT gateway_desk.count_learners($1, $2, $3, $4::date, $5, $6, $7, $8, $9)`, w.ID, w.School, learners, date,
		schooldirectory.FYOfDay(day), cuid.New(), cuid.New(), c.Person.UserID, c.Now); err != nil {
		return fail(err)
	}
	w.SSA, w.NotCollected = true, ""
	source := byMonitor
	if verifier {
		source = byVerifier
	}
	if err := s.confirm(c, w, c.Values.Text("salesforce_id"), c.Values.Text("verification_note"), source); err != nil {
		return fail(err)
	}
	return desk.Answer{Message: "SSA scores saved and the visit completed."},
		c.Audit("complete_partner_ssa_support", "Activity", w.ID, map[string]any{"ssa_record_id": record, "enrollment": learners, "score_count": len(given)})
}
