package pddesk

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
)

const (
	noteMost   = 512
	needReason = "A return reason is required."
)

// returnReasons are RETURN_REASON_TARGETS: where each sends the record.
var returnReasons = []struct{ key, to string }{
	{"certificate_missing", markedComplete}, {"certificate_unreadable", markedComplete}, {"wrong_certificate", markedComplete},
	{"bamboohr_not_confirmed", certificateSent}, {"course_not_completed", ended}, {"accountability_incomplete", bambooConfirmed},
	{"netsuite_missing", bambooConfirmed}, {"finance_not_cleared", accountabilityIn}, {"learning_application_incomplete", markedComplete},
	{"other", markedComplete},
}

// act is pd_action_view.
func (s *Service) act(c *desk.Call) (desk.Answer, error) {
	r, err := find(c, c.Args[0], true)
	if err != nil {
		return desk.Answer{}, err
	}
	return s.step(c, &r)
}

// step makes the action the values name on a request held for the save.
func (s *Service) step(c *desk.Call, r *request) (desk.Answer, error) {
	v := c.Values
	action, note := v.Text("action"), v["note"]
	if note == "" {
		note = v["reason"]
	}
	if v.Text("intent") == "cancel" {
		action = "cancel"
	}
	said := ""
	var err error
	switch action {
	case "supervisor_approve":
		said, err = "Request approved and sent to HR.", supervisorApprove(c, r, note)
	case "supervisor_return":
		said, err = "Request returned to the employee.", supervisorReturn(c, r, note)
	case "hr_approve":
		said, err = "Request approved and sent to the Country Director.", hrApprove(c, r, v.On("exception"))
	case "hr_return":
		said, err = "Request returned to the employee.", hrReturn(c, r, note)
	case "hr_reject":
		said, err = "Request rejected.", hrReject(c, r, note)
	case "cd_approve":
		said, err = "Request authorized.", directorApprove(c, r, note)
	case "cd_reject":
		said, err = "Request denied.", directorReject(c, r, note)
	case "confirm_enrollment":
		said, err = "Enrollment confirmed.", enrol(c, r)
	case "mark_complete":
		said, err = "Marked complete — upload your certificate next.", complete(c, r)
	case "defer":
		said, err = "Course marked deferd.", stop(c, r, deferred, note)
	case "withdraw":
		said, err = "Course marked withdrawd.", stop(c, r, withdrawn, note)
	case "certificate":
		return s.certify(c, r)
	case "confirm_bamboohr":
		said, err = "BambooHR upload confirmed.", confirmBamboo(c, r)
	case "verify_bamboohr":
		said, err = "BambooHR upload verified.", verifyBamboo(c, r)
	case "submit_accountability":
		said, err = "Accountability submitted.", account(c, r)
	case "sign_off":
		said, err = "Course signed off and closed.", signOff(c, r)
	case "hr_return_completion":
		said, err = "Completion returned to the employee.", returnCompletion(c, r, v["note"])
	case "cancel":
		said, err = "Draft cancelled.", cancel(c, r)
	case "disburse", "hold", "return", "clear_accountability", "return_accountability":
		return fundStep(c, r, action)
	default:
		err = desk.Refuse("Unknown action.")
	}
	return desk.Answer{Message: said, Redirect: page}, err
}

// ── The supervisor ──────────────────────────────────────────────────────────

func (r *request) assertSupervisor(c *desk.Call) error {
	if r.Status != toSupervisor {
		return desk.Refuse("This request is not awaiting supervisor review.")
	}
	who, err := supervisors(c, r.Staff)
	switch {
	case err != nil:
		return err
	case !slices.Contains(who, c.Person.UserID):
		return desk.Refuse("You are not the configured supervisor (or active cover) for this request.")
	case r.Staff == c.Person.StaffProfileID:
		return desk.Refuse("You cannot approve your own request.")
	}
	return nil
}

func supervisorApprove(c *desk.Call, r *request, note string) error {
	if err := r.assertSupervisor(c); err != nil {
		return err
	}
	if r.Conflict == "major_conflict" {
		return desk.Refuse("Major schedule conflict detected — resolve coverage before approving. %s", r.ConflictDetail)
	}
	r.Status = toHR
	if err := r.put(c, "status = $3, supervisor_reviewed_by = $4, supervisor_reviewed_at = $2, supervisor_note = COALESCE($5, supervisor_note)",
		r.Status, c.Person.UserID, null(clip(strings.TrimSpace(note), noteMost))); err != nil {
		return err
	}
	if err := r.audit(c, "pd_supervisor_approve", "", nil); err != nil {
		return err
	}
	return r.tellHR(c)
}

func supervisorReturn(c *desk.Call, r *request, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return desk.Refuse(needReason)
	}
	if err := r.assertSupervisor(c); err != nil {
		return err
	}
	r.Status = fromSupervisor
	if err := r.put(c, "status = $3, supervisor_reviewed_by = $4, supervisor_reviewed_at = $2, supervisor_note = $5", r.Status, c.Person.UserID,
		clip(reason, noteMost)); err != nil {
		return err
	}
	if err := r.audit(c, "pd_supervisor_return", reason, nil); err != nil {
		return err
	}
	r.tell(c, actionRequired, "PD request returned by your supervisor", reason, r.Owner)
	return nil
}

// ── HR ──────────────────────────────────────────────────────────────────────

func (r *request) assertHR(c *desk.Call) error {
	if !desk.Among(r.Status, toHR, exception) {
		return desk.Refuse("This request is not awaiting HR review.")
	}
	if r.Staff == c.Person.StaffProfileID {
		return desk.Refuse("You cannot approve or sign off your own request — HR self-approval is not permitted.")
	}
	may, err := r.hrStage(c)
	if err == nil && !may {
		err = desk.Refuse("Only HR (or, for HR's own request, in-country leadership) may review this stage.")
	}
	return err
}

func hrApprove(c *desk.Call, r *request, excepted bool) error {
	if err := r.assertHR(c); err != nil {
		return err
	}
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.id = $1 AND u.active_role = $2)`,
		[]any{r.Staff, hr}, &r.Independent); err != nil {
		return err
	}
	if r.Exception && !excepted {
		return desk.Refuse("This request requires exception approval before HR can approve it.")
	}
	r.Status = toDirector
	if err := r.put(c, "status = $3, hr_reviewed_by = $4, hr_reviewed_at = $2, hr_is_independent_reviewer = $5", r.Status, c.Person.UserID, r.Independent); err != nil {
		return err
	}
	own, err := r.byDirector(c)
	if err != nil {
		return err
	}
	next := ""
	if own {
		next, err = pick(c, regional, r.Owner)
	} else {
		_, err = c.One(`SELECT COALESCE(sp.user_id, '') FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.country = $1
  AND (u.active_role = $2 OR u.roles @> ARRAY[$2::varchar]) AND u.is_active AND u.deleted_at IS NULL AND sp.onboarding_state = ANY($3)
 ORDER BY u.name, sp.id LIMIT 1`, []any{r.Country, director, liveStates}, &next)
	}
	if err != nil {
		return err
	}
	r.tell(c, actionRequired, "PD request awaiting your authorization", "HR approved "+r.Name+"'s Staff Development Fund request for “"+r.Course+
		"”: it needs the Country Director's signature.", next)
	return r.audit(c, "pd_hr_approve", "", map[string]any{"exception": excepted, "independentReviewer": r.Independent})
}

func hrReturn(c *desk.Call, r *request, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return desk.Refuse(needReason)
	}
	if err := r.assertHR(c); err != nil {
		return err
	}
	if err := r.hrSays(c, fromHR, reason, "pd_hr_return"); err != nil {
		return err
	}
	r.tell(c, actionRequired, "PD request returned by HR", reason, r.Owner)
	r.fromHRDesk(c, "Your PD request needs a fix", "“"+r.Course+"” was returned: "+reason)
	return nil
}

func hrReject(c *desk.Call, r *request, reason string) error {
	if err := r.assertHR(c); err != nil {
		return err
	}
	if err := r.hrSays(c, rejected, reason, "pd_hr_reject"); err != nil {
		return err
	}
	r.tell(c, actionRequired, "PD request rejected", reason, r.Owner)
	why := ""
	if reason != "" {
		why = " Reason: " + reason
	}
	r.fromHRDesk(c, "Your PD request was not approved", "“"+r.Course+"” was rejected."+why)
	return nil
}

func (r *request) hrSays(c *desk.Call, status, note, action string) error {
	r.Status = status
	if err := r.put(c, "status = $3, hr_reviewed_by = $4, hr_reviewed_at = $2, hr_note = $5", status, c.Person.UserID, clip(note, noteMost)); err != nil {
		return err
	}
	if action == "" {
		return nil
	}
	return r.audit(c, action, note, nil)
}

// ── The Country Director ────────────────────────────────────────────────────

func (r *request) assertDirector(c *desk.Call) error {
	if r.Status != toDirector {
		return desk.Refuse("This request is not awaiting the Country Director.")
	}
	if r.Staff == c.Person.StaffProfileID {
		return desk.Refuse("You cannot authorize your own request.")
	}
	may, err := r.directorStage(c)
	if err == nil && !may {
		err = desk.Refuse("Only the Country Director of this country (the Regional Vice President for a Director's own request) may authorize it.")
	}
	return err
}

func directorApprove(c *desk.Call, r *request, note string) error {
	if err := r.assertDirector(c); err != nil {
		return err
	}
	pays := r.funded() && r.Requested > 0
	if r.Status = unfunded; pays {
		r.Status = pendingFunding
	}
	block := cuid.New()
	if err := r.put(c, "status = $3, cd_reviewed_by = $4, cd_reviewed_at = $2, cd_note = $5, calendar_block_id = $6", r.Status, c.Person.UserID,
		null(clip(note, noteMost)), block); err != nil {
		return err
	}
	if pays {
		// A request finance returned keeps its fund request; approved again, it
		// waits for payment again, at what is asked now.
		if _, err := c.Exec(`INSERT INTO pd_fund_request (id, created_at, updated_at, request_id, fy, staff_id, amount_cents, currency, payment_recipient,
  payment_details, status) VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8, $9, 'pending_disbursement') ON CONFLICT (request_id) DO UPDATE
  SET status = 'pending_disbursement', amount_cents = EXCLUDED.amount_cents, currency = EXCLUDED.currency, updated_at = EXCLUDED.updated_at
  WHERE pd_fund_request.status = 'returned'`, cuid.New(), c.Now, r.ID, r.FY, r.Staff, r.Requested, r.Currency, r.Recipient, r.Details); err != nil {
			return err
		}
		who, err := pick(c, accountant, r.Owner)
		if err != nil {
			return err
		}
		r.tell(c, pendingPayment, "PD fund request awaiting disbursement", r.Name+" — “"+r.Course+"” ("+r.Currency+" "+
			desk.Thousands((r.Requested+50)/100)+").", who)
	}
	if _, err := c.Exec(`INSERT INTO calendar_block (id, created_at, updated_at, title, description, block_type, start_date, end_date, country,
  applies_to_all_roles, created_by, is_active) VALUES ($1, $2, $2, $3, $4, 'CUSTOM_BLOCK', $5, $6, $7, false, $8, true)`, block, c.Now, "PD: "+r.Course,
		r.Name+" — "+r.Institution, r.Start, r.End, r.Country, r.Staff); err != nil {
		return err
	}
	r.tell(c, actionRequired, "PD request approved", "Your request for “"+r.Course+"” was authorized by the Country Director.", r.Owner)
	r.fromHRDesk(c, "Your PD request was approved", "Good news — “"+r.Course+"” has been approved. Check My Professional Development for the next step.")
	return r.audit(c, "pd_cd_approve", note, nil)
}

func directorReject(c *desk.Call, r *request, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return desk.Refuse("Say why the request is denied.")
	}
	if err := r.assertDirector(c); err != nil {
		return err
	}
	r.Status = rejected
	if err := r.put(c, "status = $3, cd_reviewed_by = $4, cd_reviewed_at = $2, cd_note = $5", r.Status, c.Person.UserID, clip(reason, noteMost)); err != nil {
		return err
	}
	if err := r.audit(c, "pd_cd_reject", reason, nil); err != nil {
		return err
	}
	r.tell(c, actionRequired, "PD request denied", reason, r.Owner)
	return nil
}

// ── The employee's own steps ────────────────────────────────────────────────

// clock is sync_dates: a confirmed course starts and ends by its dates.
func (r *request) clock(c *desk.Call) error {
	before, today := r.Status, c.Today()
	closing := []string{}
	if r.Status == enrolled && !today.Before(r.Start) {
		r.Status, closing = inProgress, append(closing, reminders[0])
	}
	if r.Status == inProgress && !today.Before(r.End) {
		r.Status, closing = ended, append(closing, reminders[1])
	}
	if r.Status == before {
		return nil
	}
	if err := r.put(c, "status = $3", r.Status); err != nil {
		return err
	}
	r.remind(c, closing...)
	return nil
}

func dayOr(c *desk.Call, name string) (time.Time, error) {
	raw := c.Values.Text(name)
	if raw == "" {
		return c.Today(), nil
	}
	d, ok := desk.ISODay(raw)
	if !ok {
		return d, desk.Refuse("Enter each date as a day on the calendar.")
	}
	return d, nil
}

func enrol(c *desk.Call, r *request) error {
	if err := r.owned(c); err != nil {
		return err
	}
	if !desk.Among(r.Status, disbursed, unfunded, enrolPending) {
		return desk.Refuse("This request is not ready for enrollment confirmation.")
	}
	day, err := dayOr(c, "enrollment_date")
	if err != nil {
		return err
	}
	r.Status = enrolled
	if err := r.put(c, "status = $3, enrollment_confirmed = true, enrollment_confirmed_at = $2, enrollment_date = $4, enrollment_reference = $5", r.Status, day,
		clip(c.Values["enrollment_reference"], 255)); err != nil {
		return err
	}
	return r.clock(c)
}

func complete(c *desk.Call, r *request) error {
	if err := r.owned(c); err != nil {
		return err
	}
	if err := r.clock(c); err != nil {
		return err
	}
	if r.Status != ended {
		return desk.Refuse("The course must reach its end date before it can be marked complete.")
	}
	v := c.Values
	if v.Text("course_outcome") == "" {
		return desk.Refuse("A course outcome summary is required.")
	}
	day, err := dayOr(c, "actual_completion_date")
	if err != nil {
		return err
	}
	r.Status = markedComplete
	if err := r.put(c, "status = $3, actual_completion_date = $4, course_outcome = $5, skills_gained = $6, application_plan = $7, marked_complete_at = $2",
		r.Status, day, v["course_outcome"], v["skills_gained"], v["application_plan"]); err != nil {
		return err
	}
	r.remind(c, reminders...)
	return nil
}

func stop(c *desk.Call, r *request, outcome, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return desk.Refuse("A reason is required.")
	}
	if err := r.owned(c); err != nil {
		return err
	}
	if err := r.clock(c); err != nil {
		return err
	}
	if !desk.Among(r.Status, ended, inProgress, enrolled) {
		return desk.Refuse("This course cannot be deferred or withdrawn from its current state.")
	}
	var paid bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM pd_disbursement d JOIN pd_fund_request f ON f.id = d.fund_request_id WHERE f.request_id = $1)`,
		[]any{r.ID}, &paid); err != nil {
		return err
	}
	if paid {
		return desk.Refuse("Funds have already been disbursed for this course. Submit accountability, or return the funds, before withdrawing.")
	}
	r.Status, reason = outcome, clip(reason, noteMost)
	if err := r.put(c, "status = $3, deferred_withdrawn_reason = $4", r.Status, reason); err != nil {
		return err
	}
	r.remind(c, reminders...)
	return r.audit(c, "pd_"+outcome, reason, nil)
}

// certificate is pd_certificate_upload_view.
func (s *Service) certificate(c *desk.Call) (desk.Answer, error) {
	r, err := find(c, c.Args[0], true)
	if err != nil {
		return desk.Answer{}, err
	}
	return s.certify(c, &r)
}

func (s *Service) certify(c *desk.Call, r *request) (desk.Answer, error) {
	if err := r.owned(c); err != nil {
		return desk.Answer{}, err
	}
	if !desk.Among(r.Status, markedComplete, certificateSent) {
		return desk.Answer{}, desk.Refuse("Mark the course complete before uploading proof of completion.")
	}
	v := c.Values
	what := v.Text("document_type")
	if what == "" {
		what = "certificate"
	}
	if !desk.Among(what, "certificate", "transcript") {
		return desk.Answer{}, desk.Refuse("Unknown document type.")
	}
	file, err := s.keep(c, v.Text("file"))
	if err != nil {
		return desk.Answer{}, err
	}
	days := [2]*time.Time{}
	for i, name := range []string{"issue_date", "expiry_date"} {
		if raw := v.Text(name); raw != "" {
			d, ok := desk.ISODay(raw)
			if !ok {
				return desk.Answer{}, desk.Refuse("Enter each date as a day on the calendar.")
			}
			days[i] = &d
		}
	}
	name := v["certificate_name"]
	if name == "" {
		name = r.Course
	}
	if _, err := c.Exec(`INSERT INTO pd_certificate (id, created_at, updated_at, request_id, uploaded_by, certificate_name, certificate_number, issuing_institution,
  issue_date, expiry_date, verification_link, document_type, uri, original_name, mime_type, file_size, status)
 VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, 'uploaded')`, cuid.New(), c.Now, r.ID, c.Person.UserID, name,
		v["certificate_number"], v["issuing_institution"], days[0], days[1], v["verification_link"], what, file.Stored, file.Name, null(file.MIME),
		file.Size); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Proof of completion uploaded.", Redirect: page}, r.put(c, "status = $3", certificateSent)
}

func confirmBamboo(c *desk.Call, r *request) error {
	if err := r.owned(c); err != nil {
		return err
	}
	if r.Status != certificateSent {
		return desk.Refuse("Upload your certificate to Edify before confirming the BambooHR upload.")
	}
	if r.Status = awaitingSignOff; r.funded() {
		r.Status = bambooConfirmed
	}
	return r.put(c, "status = $3, bamboohr_uploaded = true, bamboohr_uploaded_at = $2, bamboohr_reference = $4", r.Status, clip(c.Values["bamboohr_reference"], 255))
}

func verifyBamboo(c *desk.Call, r *request) error {
	may, err := r.hrStage(c)
	if err == nil && !may {
		err = desk.Refuse("Only HR may verify a BambooHR upload.")
	}
	if err != nil {
		return err
	}
	return r.put(c, "bamboohr_verified_by = $3, bamboohr_verified_at = $2", c.Person.UserID)
}

// cents is the accountability form's int(float(x) * 100).
func cents(raw string) int64 {
	n, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || n != n || n > 1e15 || n < -1e15 {
		return 0
	}
	return int64(n * 100)
}

func account(c *desk.Call, r *request) error {
	if err := r.owned(c); err != nil {
		return err
	}
	if r.Status != bambooConfirmed || !r.funded() {
		return desk.Refuse("Accountability is not due for this request.")
	}
	v := c.Values
	reference := v.Text("netsuite_expense_id")
	if reference == "" {
		return desk.Refuse("A NetSuite Expense ID is required to submit accountability.")
	}
	spent, back := cents(v["actual_spent"]), cents(v["returned_amount"])
	if spent+back != r.Requested && v.Text("variance_note") == "" {
		return desk.Refuse("Actual spent plus returned amount must equal the disbursed amount, or a variance explanation is required.")
	}
	r.Status = accountabilityIn
	if err := r.put(c, `status = $3, accounted_amount = $4, returned_amount = $5, accountability_netsuite_id = $6, accountability_variance_note = $7,
  accountability_submitted_at = $2, accountability_status = 'submitted'`, r.Status, spent, back, reference, v["variance_note"]); err != nil {
		return err
	}
	who, err := pick(c, accountant, r.Owner)
	if err != nil {
		return err
	}
	r.tell(c, actionRequired, "PD accountability submitted", r.Name+" submitted accountability for “"+r.Course+"”.", who)
	return nil
}

func cancel(c *desk.Call, r *request) error {
	if !r.mine(c) {
		return desk.Refuse("Not your request.")
	}
	if r.Status != draft {
		return desk.Refuse("Only a draft can be cancelled.")
	}
	if err := r.put(c, "status = $3", cancelled); err != nil {
		return err
	}
	return c.Audit("pd_request_cancelled", "ProfessionalDevelopmentRequest", r.ID, nil)
}

// ── HR's sign-off ───────────────────────────────────────────────────────────

// gates is _assert_signoff_eligible: what still stands in the way.
func (r *request) gates(c *desk.Call) ([]string, error) {
	var proof bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM pd_certificate WHERE request_id = $1 AND status = 'uploaded')`, []any{r.ID}, &proof); err != nil {
		return nil, err
	}
	missing := []string{}
	for _, x := range []struct {
		lacks bool
		words string
	}{{r.MarkedAt == nil, "Employee has not marked the course complete"}, {!proof, "Certificate missing"}, {!r.Bamboo, "BambooHR upload not confirmed"},
		{r.funded() && strings.TrimSpace(r.NetSuite) == "", "NetSuite Expense ID missing"},
		{r.funded() && r.FinanceAt == nil, "Finance has not cleared accountability"}} {
		if x.lacks {
			missing = append(missing, x.words)
		}
	}
	return missing, nil
}

func (r *request) closing(c *desk.Call, who, own string) error {
	may, err := r.hrStage(c)
	switch {
	case err != nil:
		return err
	case !may:
		return desk.Refuse("%s", who)
	case r.Staff == c.Person.StaffProfileID:
		return desk.Refuse("%s", own)
	case r.Status != awaitingSignOff:
		return desk.Refuse("This record is not awaiting HR sign-off.")
	}
	return nil
}

func signOff(c *desk.Call, r *request) error {
	if err := r.closing(c, "Only HR (or leadership, for HR's own course) may sign off.",
		"You cannot sign off your own Professional Development record."); err != nil {
		return err
	}
	missing, err := r.gates(c)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return desk.Refuse("Cannot sign off — %s.", strings.Join(missing, "; "))
	}
	r.Status = closed
	if err := r.put(c, "status = $3, signed_off_by = $4, signed_off_at = $2", r.Status, c.Person.UserID); err != nil {
		return err
	}
	if err := r.audit(c, "pd_sign_off", "", nil); err != nil {
		return err
	}
	if err := c.Try(func() error { return r.credit(c) }); err != nil {
		c.Logger().WarnContext(c, "the course's skills were not credited", "request", r.ID, "error", err.Error())
	}
	r.tell(c, actionRequired, "Professional Development closed", "“"+r.Course+"” has been signed off and closed by HR.", r.Owner)
	r.fromHRDesk(c, "Your Professional Development course is closed", "“"+r.Course+
		"” has been signed off and closed — congratulations on completing your Professional Development.")
	return nil
}

// credit is _update_cpd_and_skills: the course in the person's CPD history,
// and each skill they gained a level up.
func (r *request) credit(c *desk.Call) error {
	n, err := c.Exec(`UPDATE hr_cpd_assignment SET category = $3, status = 'Verified', completed_at = $4, updated_at = $4,
  evidence_url = (SELECT uri FROM pd_certificate WHERE request_id = $5 AND status = 'uploaded' ORDER BY created_at DESC LIMIT 1)
 WHERE staff_id = $1 AND course_name = $2`, r.Staff, r.Course, r.Category, c.Now, r.ID)
	if err != nil {
		return err
	}
	if n == 0 {
		if _, err := c.Exec(`INSERT INTO hr_cpd_assignment (id, created_at, updated_at, staff_id, course_name, category, status, evidence_url, completed_at)
 VALUES ($1, $2, $2, $3, $4, $5, 'Verified', (SELECT uri FROM pd_certificate WHERE request_id = $6 AND status = 'uploaded' ORDER BY created_at DESC LIMIT 1), $2)`,
			cuid.New(), c.Now, r.Staff, r.Course, r.Category, r.ID); err != nil {
			return err
		}
	}
	for _, line := range strings.FieldsFunc(r.Skills, func(x rune) bool { return x == ',' || x == '\n' || x == '\r' }) {
		name := clip(strings.TrimSpace(line), 128)
		if name == "" {
			continue
		}
		if _, err := c.Exec(`INSERT INTO hr_skill (id, created_at, updated_at, name) VALUES ($1, $2, $2, $3) ON CONFLICT (name) DO NOTHING`, cuid.New(), c.Now, name); err != nil {
			return err
		}
		if _, err := c.Exec(`INSERT INTO hr_employee_skill (id, created_at, updated_at, staff_id, skill_id, level)
 SELECT $1, $2, $2, $3, s.id, 2 FROM hr_skill s WHERE s.name = $4
 ON CONFLICT (staff_id, skill_id) DO UPDATE SET level = LEAST(5, hr_employee_skill.level + 1), updated_at = $2`, cuid.New(), c.Now, r.Staff, name); err != nil {
			return err
		}
	}
	return nil
}

func returnCompletion(c *desk.Call, r *request, note string) error {
	reason := c.Values.Text("reason_category")
	if reason == "" {
		reason = "other"
	}
	to := ""
	for _, x := range returnReasons {
		if x.key == reason {
			to = x.to
		}
	}
	if to == "" {
		return desk.Refuse("Unknown return reason.")
	}
	if err := r.closing(c, "Only HR may return a completion for correction.", "You cannot review your own Professional Development record."); err != nil {
		return err
	}
	words := clip("["+titled(reason)+"] "+note, noteMost)
	if err := r.hrSays(c, to, words, ""); err != nil {
		return err
	}
	r.tell(c, actionRequired, "PD completion returned by HR", words, r.Owner)
	r.fromHRDesk(c, "Your PD completion needs a fix", words)
	return nil
}

// titled is key.replace("_", " ").title().
func titled(key string) string {
	words := strings.Split(key, "_")
	for i, w := range words {
		words[i] = desk.Upper1(w)
	}
	return strings.Join(words, " ")
}

// ── Finance ─────────────────────────────────────────────────────────────────

const pendingPayment = "pd_fund_request_pending_disbursement"

// fund is pd_fund_action_view: its id is the fund request's.
func (s *Service) fund(c *desk.Call) (desk.Answer, error) {
	id := c.Values.Text("request_id")
	if !desk.Among(c.Values.Text("action"), "clear_accountability", "return_accountability") {
		if _, err := c.One(`SELECT request_id FROM pd_fund_request WHERE id = $1`, []any{c.Args[0]}, &id); err != nil {
			return desk.Answer{}, err
		}
	}
	r, err := find(c, id, true)
	if err != nil {
		return desk.Answer{}, err
	}
	return fundStep(c, &r, c.Values.Text("action"))
}

func fundStep(c *desk.Call, r *request, action string) (desk.Answer, error) {
	reason := c.Values["reason"]
	if !c.Is(accountant, admin) {
		return desk.Answer{}, desk.Refuse("Only an Accountant may act on PD finance items.")
	}
	if r.Staff == c.Person.StaffProfileID {
		return desk.Answer{}, desk.Refuse("You cannot process your own Professional Development funding — ask another Accountant to handle this request.")
	}
	if strings.HasPrefix(action, "return") && strings.TrimSpace(reason) == "" {
		return desk.Answer{}, desk.Refuse(needReason)
	}
	said, err := "", error(nil)
	switch action {
	case "clear_accountability":
		said, err = "Accountability cleared.", clear(c, r)
	case "return_accountability":
		said, err = "Accountability returned.", unaccount(c, r, reason)
	case "disburse", "hold", "return":
		var f struct {
			id, status string
			cents      int64
		}
		found, oops := c.One(`SELECT id, status, amount_cents FROM pd_fund_request WHERE request_id = $1 FOR UPDATE`, []any{r.ID}, &f.id, &f.status, &f.cents)
		if oops != nil {
			return desk.Answer{}, oops
		}
		if !found || (f.status != "pending_disbursement" && (action == "disburse" || f.status != "held")) {
			return desk.Answer{}, desk.Refuse("This PD fund request is not pending disbursement.")
		}
		switch action {
		case "disburse":
			said, err = "PD funds disbursed.", pay(c, r, f.id, f.cents)
		case "hold":
			said = "PD fund request held."
			_, err = c.Exec(`UPDATE pd_fund_request SET status = 'held', hold_reason = $3, updated_at = $2 WHERE id = $1`, f.id, c.Now, clip(reason, noteMost))
		default:
			said, err = "PD fund request returned.", giveBack(c, r, f.id, reason)
		}
	default:
		err = desk.Refuse("Unknown action.")
	}
	return desk.Answer{Message: said, Redirect: page}, err
}

func pay(c *desk.Call, r *request, fund string, cents int64) error {
	method := c.Values.Text("method")
	if method == "" {
		method = "bank_transfer"
	}
	if _, err := c.Exec(`INSERT INTO pd_disbursement (id, created_at, updated_at, fund_request_id, amount_cents, disbursed_by, disbursed_at, payment_method,
  payment_reference, notes) VALUES ($1, $2, $2, $3, $4, $5, $2, $6, $7, $8)`, cuid.New(), c.Now, fund, cents, c.Person.UserID, method,
		c.Values["reference"], c.Values["notes"]); err != nil {
		return err
	}
	if _, err := c.Exec(`UPDATE pd_fund_request SET status = 'disbursed', updated_at = $2 WHERE id = $1`, fund, c.Now); err != nil {
		return err
	}
	r.Status = disbursed
	if err := r.put(c, "status = $3", r.Status); err != nil {
		return err
	}
	if err := r.audit(c, "pd_disburse", "", nil); err != nil {
		return err
	}
	r.remind(c, pendingPayment)
	r.tell(c, actionRequired, "PD funds disbursed", "Funding for “"+r.Course+"” has been disbursed — confirm receipt and your enrollment.", r.Owner)
	return nil
}

func giveBack(c *desk.Call, r *request, fund, reason string) error {
	if _, err := c.Exec(`UPDATE pd_fund_request SET status = 'returned', return_reason = $3, updated_at = $2 WHERE id = $1`, fund, c.Now, clip(reason, noteMost)); err != nil {
		return err
	}
	if err := r.put(c, "status = $3, hr_note = $4", fromHR, clip("Finance returned: "+reason, noteMost)); err != nil {
		return err
	}
	r.remind(c, pendingPayment)
	r.tell(c, actionRequired, "PD funding request returned", reason, r.Owner)
	return nil
}

func clear(c *desk.Call, r *request) error {
	if r.Status != accountabilityIn {
		return desk.Refuse("Accountability has not been submitted for this request.")
	}
	if strings.TrimSpace(r.NetSuite) == "" {
		return desk.Refuse("No NetSuite Expense ID on record — accountability cannot be cleared.")
	}
	r.Status = awaitingSignOff
	if err := r.put(c, "status = $3, accountability_reviewed_by = $4, accountability_reviewed_at = $2", r.Status, c.Person.UserID); err != nil {
		return err
	}
	if err := r.audit(c, "pd_accountability_cleared", "", nil); err != nil {
		return err
	}
	r.tell(c, actionRequired, "PD accountability cleared", "Finance cleared your accountability for “"+r.Course+"” — awaiting HR sign-off.", r.Owner)
	return nil
}

func unaccount(c *desk.Call, r *request, reason string) error {
	if r.Status != accountabilityIn {
		return desk.Refuse("Accountability has not been submitted for this request.")
	}
	if err := r.put(c, "status = $3, accountability_variance_note = $4, accountability_reviewed_by = $5, accountability_reviewed_at = $2", bambooConfirmed,
		clip(reason, noteMost), c.Person.UserID); err != nil {
		return err
	}
	r.tell(c, actionRequired, "PD accountability returned", reason, r.Owner)
	return nil
}

var liveStates = []string{"active", "pending"}
