package pddesk

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrforms"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationjobs"
)

const (
	programmeLabel = "a) the conference and/or training course programme and registration forms (including dates, location, registration fees etc.)"
	abstractLabel  = "b) your abstract (optional)"
	noLongerEdited = "This request can no longer be edited."
	noProfile      = "No staff profile on this account."
)

var evidenceKinds = desk.Choices{{"admission_letter", "Admission / Enrollment Letter"}, {"brochure", "Course Brochure"},
	{"invoice", "Institution Invoice"}, {"fee_structure", "Fee Structure"}, {"acceptance_email", "Acceptance Email (PDF)"},
	{"enrollment_confirmation", "Enrollment Confirmation"}, {"programme", "Course Programme & Registration Forms"}, {"abstract", "Abstract"}, {"other", "Other"}}

var statusLabels = map[string]string{draft: "Draft", toSupervisor: "Submitted to Supervisor", fromSupervisor: "Returned by Supervisor",
	toHR: "Submitted to HR", fromHR: "Returned by HR", exception: "Pending Exception Approval", toDirector: "Awaiting Country Director",
	rejected: "Rejected", cancelled: "Cancelled", pendingFunding: "Approved — Pending Finance", unfunded: "Approved", disbursed: "Funds Disbursed",
	enrolPending: "Enrollment Pending", enrolled: "Enrollment Confirmed", inProgress: "Course In Progress", ended: "Course Ended",
	markedComplete: "Employee Marked Complete", certificateSent: "Certificate Uploaded", bambooConfirmed: "BambooHR Upload Confirmed",
	accountabilityIn: "Accountability Submitted", "accountability_cleared": "Accountability Cleared", awaitingSignOff: "Awaiting HR Sign-Off",
	closed: "Completed and Closed", deferred: "Deferred", withdrawn: "Withdrawn"}

func editable(status string) bool { return desk.Among(status, draft, fromSupervisor, fromHR) }

// amount is sdf_form.money.
func amount(cents int64, currency string) string {
	if cents == 0 {
		return ""
	}
	neg := ""
	if cents < 0 {
		neg, cents = "-", -cents
	}
	n := neg + desk.Thousands(cents/100) + fmt.Sprintf(".%02d", cents%100)
	if currency == "" || strings.EqualFold(currency, "USD") {
		return "$" + n
	}
	return strings.ToUpper(currency) + " " + n
}

func (s *Service) drawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	if c.Person.StaffProfileID == "" {
		return nil, desk.Refuse(noProfile)
	}
	id := c.Query.Get("id")
	if id == "" {
		return s.requestForm(c, nil)
	}
	r, err := find(c, id, false)
	if err != nil {
		return nil, err
	}
	if r.mine(c) {
		if editable(r.Status) {
			return s.requestForm(c, &r)
		}
		return s.ownStep(c, &r)
	}
	may, err := r.reviews(c)
	if err != nil {
		return nil, err
	}
	if !may {
		return nil, desk.Refuse("Request not found.")
	}
	return s.decision(c, &r)
}

// requestForm is _sdf_form.html: the request to fill in, or one returned or
// kept as a draft to finish.
func (s *Service) requestForm(c *desk.Call, r *request) (*screensv1.PageDrawer, error) {
	var name, position, country string
	if _, err := c.One(`SELECT u.name, COALESCE(sp.title, ''), COALESCE(sp.country, '') FROM "user" u JOIN staff_profile sp ON sp.user_id = u.id WHERE u.id = $1`,
		[]any{c.Person.UserID}, &name, &position, &country); err != nil {
		return nil, err
	}
	years, fy := hrforms.PDYears(c.Now)
	is := request{Name: name, Position: position, FY: fy, Status: "", LocalCurrency: ""}
	title, subtitle := "Request professional development", ""
	if r != nil {
		is, title, subtitle = *r, r.Course, statusLabels[r.Status]
		if title == "" {
			title = "Request professional development"
		}
	}
	if is.Supervisor == "" {
		_, boss, err := notificationjobs.PDSupervisorOf(c, c.Q, c.Person.StaffProfileID)
		if err != nil {
			return nil, err
		}
		if boss != "" {
			if _, err := c.One(`SELECT name FROM "user" WHERE id = $1`, []any{boss}, &is.Supervisor); err != nil {
				return nil, err
			}
		}
	}
	if is.Supervisor == "" {
		is.Supervisor = "Not configured"
	}
	items := []*desk.Item{}
	if desk.Among(is.Status, fromSupervisor, fromHR) {
		why := is.SupervisorNote
		if why == "" {
			why = is.HRNote
		}
		items = append(items, desk.Note("Returned for correction. "+why, "danger"))
	}
	items = append(items, desk.Heading("STAFF DEVELOPMENT FUND REQUEST FORM"),
		desk.Line("Please refer to the Staff Development Fund Policy before completing this form."),
		desk.Facts("Full Name", is.Name, "Position", is.Position, "Manager", is.Supervisor), desk.Line("Please attach a copy of:"))
	files, err := s.filesOf(c, is.ID)
	if err != nil {
		return nil, err
	}
	items = append(items, files...)
	items = append(items, desk.Field(&desk.F{Name: "programme_file", Label: programmeLabel, Kind: "file"}),
		desk.Field(&desk.F{Name: "abstract_file", Label: abstractLabel, Kind: "file"}))
	start, end := "", ""
	if r != nil {
		start, end = r.Start.Format(time.DateOnly), r.End.Format(time.DateOnly)
	}
	money := func(name, label string, cents int64, required bool) *desk.Item {
		v := ""
		if cents != 0 {
			v = strconv.FormatFloat(float64(cents)/100, 'f', -1, 64)
		}
		it := desk.Input("number", name, label, v, required)
		low, step := 0.0, 0.01
		it.GetField().Min, it.GetField().Step = &low, &step
		return it
	}
	text := func(name, label, v string, most int32, hint string) *desk.Item {
		it := desk.Input("text", name, label, v, true)
		it.GetField().MaxLength, it.GetField().Placeholder = &most, hint
		return it
	}
	currencies := desk.Choices{}
	for _, x := range hrforms.PDCurrencies {
		currencies = append(currencies, [2]string{x, x})
	}
	list := desk.Choices{}
	for _, y := range years {
		list = append(list, [2]string{y, y})
	}
	currency, asked := "USD", is.Requested
	if is.LocalCurrency != "" {
		currency = is.LocalCurrency
	}
	if is.Local != nil && *is.Local != 0 {
		asked = *is.Local
	}
	items = append(items, desk.Heading("Details"),
		text("purpose", "Purpose for Which Funding is Sought", is.Purpose, 255, "e.g. Professional Development"),
		desk.Day("start_date", "Start Date of Proposed Activity", start, true, ""),
		desk.Day("end_date", "End Date of Proposed Activity", end, true, ""),
		text("duration", "Duration of Activity", is.Duration, 128, "e.g. 3 days, 6 weeks, 1 year"),
		text("course_name", "Title of Course, Conference, Paper", is.Course, 255, ""),
		desk.Area("relevance_to_role", "How will this course impact your work in Edify?", is.Relevance, true, 0, ""),
		desk.Heading("Budget"), money("approximate_cost", "Approximate cost of Activity (USD)", is.Total, true),
		desk.Select("requested_currency", "Currency of the amount requested", currency, true, currencies.Options("")),
		money("requested_amount", "Amount Requested", asked, false),
		desk.Select("fy", "What Fiscal Year are the Funds budgeted for?", is.FY, true, list.Options("")))
	remaining, allocation, unit, err := balance(c, c.Person.StaffProfileID, is.FY)
	if err != nil {
		return nil, err
	}
	items = append(items, desk.Line(fmt.Sprintf("Your Staff Development Fund: %s %s remaining of %s %s (FY %s). A request above it goes to HR as an exception.",
		unit, desk.Thousands(remaining/100), unit, desk.Thousands(allocation/100), is.FY)))
	if r != nil {
		clash, err := conflict(c, r)
		if err != nil {
			return nil, err
		}
		if clash != "" {
			items = append(items, desk.Note("Possible schedule conflict. "+clash, "warning"))
		}
	}
	next := desk.Choices{{"submit", "Submit for approval"}, {"draft", "Save as a draft"}}
	if is.Status == draft {
		next = append(next, [2]string{"cancel", "Cancel this draft"})
	}
	items = append(items, desk.Select("intent", "What would you like to do?", "submit", true, next.Options("")))
	return desk.Form(title, subtitle, "Save", items...), nil
}

// balance is StaffPDService.balances: what is left of a person's year, its
// allocation and currency.
func balance(c *desk.Call, staff, fy string) (remaining, allocation int64, currency string, err error) {
	currency = "USD"
	if _, err = c.One(`SELECT annual_allocation, currency FROM pd_allocation WHERE staff_id = $1 AND fy = $2`, []any{staff, fy}, &allocation, &currency); err != nil {
		return
	}
	used, err := spoken(c, staff, fy)
	return max(allocation-used, 0), allocation, currency, err
}

// spoken is committed_and_accounted_cents.
func spoken(c *desk.Call, staff, fy string) (n int64, err error) {
	_, err = c.One(`SELECT COALESCE(SUM(requested_amount_cents) FILTER (WHERE status = ANY($3) AND COALESCE(accounted_amount, 0) = 0), 0)::bigint
  + COALESCE(SUM(accounted_amount), 0)::bigint FROM pd_request WHERE staff_id = $1 AND fy = $2`, []any{staff, fy, committed}, &n)
	return n, err
}

// committed are COMMITTED_STATUSES.
var committed = []string{toSupervisor, toHR, exception, toDirector, pendingFunding, disbursed, enrolPending, enrolled, inProgress, ended,
	markedComplete, certificateSent, bambooConfirmed, accountabilityIn, awaitingSignOff}

// conflict is check_conflict's detail, or "" for none.
func conflict(c *desk.Call, r *request) (string, error) {
	var planned, leave, blocks int
	if _, err := c.One(`SELECT (SELECT count(*) FROM activity a WHERE a.responsible_staff_id IN ($1, $2) AND a.deleted_at IS NULL AND a.planned_date >= $3::date
      AND a.planned_date < $4::date AND a.status NOT IN ('cancelled', 'rejected', 'deferred', 'not_planned')),
    (SELECT count(*) FROM leave l WHERE l.staff_id = $1 AND l.status = 'approved' AND l.start_date::text < $5 AND l.end_date::text >= $6),
    (SELECT count(*) FROM calendar_block b WHERE b.is_active AND b.start_date < $4::date AND b.end_date >= $3::date)`,
		[]any{r.Staff, r.Owner, r.Start, r.End, r.End.Format(time.DateOnly), r.Start.Format(time.DateOnly)}, &planned, &leave, &blocks); err != nil {
		return "", err
	}
	bits := []string{}
	switch {
	case planned >= 8 || leave > 0:
		if leave > 0 {
			bits = append(bits, fmt.Sprintf("%d approved leave period(s) overlap this course", leave))
		}
		if planned >= 8 {
			bits = append(bits, fmt.Sprintf("%d planned activities fall within the course dates", planned))
		}
	case planned >= 3:
		bits = append(bits, fmt.Sprintf("%d planned activities fall within the course dates", planned))
	case planned >= 1 || blocks > 0:
		word := "ies"
		if planned == 1 {
			word = "y"
		}
		bits = append(bits, fmt.Sprintf("%d planned activit%s, %d calendar block(s)", planned, word, blocks))
	}
	return strings.Join(bits, "; "), nil
}

// filesOf lists what is attached to a request, each opening its file.
func (s *Service) filesOf(c *desk.Call, id string) ([]*desk.Item, error) {
	if id == "" {
		return nil, nil
	}
	list, err := desk.Rows[struct{ ID, Name, Kind string }](c, `SELECT id, original_name, kind FROM pd_evidence WHERE request_id = $1 ORDER BY created_at`, id)
	links := []*screensv1.PageLink{}
	for _, e := range list {
		links = append(links, &screensv1.PageLink{Text: e.Name + " · " + evidenceKinds.Label(e.Kind), Href: page + "/evidence/" + e.ID})
	}
	return linkItem(links), err
}

func linkItem(links []*screensv1.PageLink) []*desk.Item {
	if len(links) == 0 {
		return nil
	}
	return []*desk.Item{{Kind: &screensv1.DrawerItem_Block{Block: &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{
		Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: links}}}}}}}}}}
}

// save is pd_request_view's POST, and what the drawer of a request that is
// already on its way sends: the step it waits on.
func (s *Service) save(c *desk.Call) (desk.Answer, error) {
	me := c.Person.StaffProfileID
	if me == "" {
		return desk.Answer{}, desk.Refuse(noProfile)
	}
	v, id := c.Values, c.Query.Get("id")
	if id == "" {
		id = v.Text("id")
	}
	r := request{}
	if id != "" {
		var err error
		if r, err = find(c, id, true); err != nil {
			return desk.Answer{}, err
		}
		if !r.mine(c) || !editable(r.Status) || v.Text("intent") == "cancel" {
			if _, step := v["action"]; !step && v.Text("intent") != "cancel" {
				return desk.Answer{}, desk.Refuse(noLongerEdited)
			}
			return s.step(c, &r)
		}
	}
	years, fy := hrforms.PDYears(c.Now)
	if chosen := v.Text("fy"); slices.Contains(years, chosen) {
		fy = chosen
	}
	cost, asked := hrforms.PDCents(v["approximate_cost"]), hrforms.PDCents(v["requested_amount"])
	usd, currency := asked, v.Text("requested_currency")
	var localCurrency, localAmount any
	if !slices.Contains(hrforms.PDCurrencies, currency) {
		currency = "USD"
	}
	if currency != "USD" {
		usd, localCurrency, localAmount = cost, currency, asked
	}
	funding := "self_funded"
	if usd != 0 {
		funding = "fully_funded"
	}
	var days [2]*time.Time
	for i, name := range []string{"start_date", "end_date"} {
		if raw := v.Text(name); raw != "" {
			d, ok := desk.ISODay(raw)
			if !ok {
				return desk.Answer{}, desk.Refuse("Enter each date as a day on the calendar.")
			}
			days[i] = &d
		} else if id == "" {
			return desk.Answer{}, desk.Refuse("Give the start and end dates of the activity to save the form.")
		}
	}
	var who struct{ Name, Title, Department, Country *string }
	if _, err := c.One(`SELECT u.name, sp.title, sp.department, COALESCE(sp.country, '') FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.id = $1`,
		[]any{me}, &who.Name, &who.Title, &who.Department, &who.Country); err != nil {
		return desk.Answer{}, err
	}
	boss, bossUser, err := notificationjobs.PDSupervisorOf(c, c.Q, me)
	if err != nil {
		return desk.Answer{}, err
	}
	var bossName *string
	if bossUser != "" {
		if _, err := c.One(`SELECT name FROM "user" WHERE id = $1`, []any{bossUser}, &bossName); err != nil {
			return desk.Answer{}, err
		}
	}
	purpose := v.Text("purpose")
	made := id == ""
	if made {
		id = cuid.New()
		if _, err := c.Exec(`INSERT INTO pd_request (id, created_at, updated_at, fy, staff_id, staff_name, country, course_name, course_category, course_type,
  institution, start_date, end_date, certification_expected, course_fee_cents, other_costs_cents, total_cost_cents, employee_contribution_cents,
  requested_amount_cents, funding_type, currency, is_exception, status, hr_is_independent_reviewer, enrollment_confirmed, bamboohr_uploaded, created_by)
 VALUES ($1, $2, $2, $3, $4, $5, $6, '', '', 'online', '', $7, $8, true, 0, 0, 0, 0, 0, 'self_funded', 'USD', false, 'draft', false, false, false, $9)`,
			id, c.Now, fy, me, who.Name, who.Country, days[0], days[1], c.Person.UserID); err != nil {
			return desk.Answer{}, err
		}
		r.ID = id
	}
	if err := r.put(c, `fy = $3, staff_name = $4, position = $5, country = $6, department = $7, supervisor_staff_id = $8, supervisor_name = $9,
  purpose = $10, duration = $11, course_name = $12, course_category = $13, relevance_to_role = $14, course_fee_cents = $15, other_costs_cents = 0,
  total_cost_cents = $15, requested_amount_cents = $16, requested_local_currency = $17, requested_local_amount_cents = $18, funding_type = $19,
  start_date = COALESCE($20, start_date), end_date = COALESCE($21, end_date)`, fy, who.Name, who.Title, who.Country, who.Department, null(boss), bossName,
		purpose, v.Text("duration"), v.Text("course_name"), clip(purpose, 64), v.Text("relevance_to_role"), cost, usd, localCurrency, localAmount, funding,
		days[0], days[1]); err != nil {
		return desk.Answer{}, err
	}
	for _, f := range [][2]string{{"programme_file", "programme"}, {"abstract_file", "abstract"}} {
		if staged := v.Text(f[0]); staged != "" {
			if err := s.addEvidence(c, id, staged, f[1]); err != nil {
				return desk.Answer{}, err
			}
		}
	}
	if v.Text("intent") != "submit" {
		return desk.Answer{Message: "Draft saved.", Redirect: page}, nil
	}
	if r, err = find(c, id, true); err != nil {
		return desk.Answer{}, err
	}
	if err := submit(c, &r); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Professional Development request submitted.", Redirect: page}, nil
}

func (s *Service) addEvidence(c *desk.Call, id, staged, what string) error {
	file, err := s.keep(c, staged)
	if err != nil {
		return err
	}
	_, err = c.Exec(`INSERT INTO pd_evidence (id, created_at, updated_at, request_id, kind, uri, original_name, mime_type, file_extension, file_size, uploaded_by, status)
 VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8, $9, $10, 'uploaded')`, cuid.New(), c.Now, id, what, file.Stored, file.Name, null(file.MIME), file.Extension, file.Size, c.Person.UserID)
	return err
}

// attach is pd_evidence_upload_view.
func (s *Service) attach(c *desk.Call) (desk.Answer, error) {
	r, err := find(c, c.Args[0], true)
	if err == nil {
		err = r.owned(c)
	}
	if err != nil {
		return desk.Answer{}, err
	}
	if !editable(r.Status) {
		return desk.Answer{}, desk.Refuse("Evidence can only be added while the request is a draft or returned for correction.")
	}
	what := c.Values.Text("kind")
	if what == "" {
		what = "admission_letter"
	}
	return desk.Answer{Message: "Evidence uploaded."}, s.addEvidence(c, r.ID, c.Values.Text("file"), what)
}

// submit is PDApprovalRoutingService.submit.
func submit(c *desk.Call, r *request) error {
	missing := []string{}
	for _, x := range [][2]string{{"Purpose for which funding is sought", r.Purpose}, {"Duration of activity", r.Duration},
		{"Title of course, conference or paper", r.Course}, {"How the course will impact your work in Edify", r.Relevance}} {
		if x[1] == "" {
			missing = append(missing, x[0])
		}
	}
	if len(missing) > 0 {
		return desk.Refuse("Complete the form: %s.", strings.Join(missing, ", "))
	}
	var attached bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM pd_evidence WHERE request_id = $1 AND status = 'uploaded' AND kind = 'programme')`, []any{r.ID}, &attached); err != nil {
		return err
	}
	if !attached {
		return desk.Refuse("Attach the conference or training course programme and registration forms.")
	}
	if r.funded() && r.Requested > 0 {
		if _, err := c.Exec(`INSERT INTO pd_allocation (id, created_at, updated_at, staff_id, fy, country, currency, annual_allocation, status)
 VALUES ($1, $2, $2, $3::varchar, $4, COALESCE(NULLIF((SELECT country FROM staff_profile WHERE id = $3::varchar), ''), '`+homecountry.SQLName+`'), 'USD', 0, 'active') ON CONFLICT (staff_id, fy) DO NOTHING`,
			cuid.New(), c.Now, r.Staff, r.FY); err != nil {
			return err
		}
		left, _, _, err := balance(c, r.Staff, r.FY)
		if err != nil {
			return err
		}
		r.Exception = r.Requested > left
	}
	boss, bossUser, err := notificationjobs.PDSupervisorOf(c, c.Q, r.Staff)
	if err != nil {
		return err
	}
	if r.Status = toHR; boss != "" {
		r.Status = toSupervisor
	}
	if err := r.put(c, "status = $3, submitted_at = $2, is_exception = $4", r.Status, r.Exception); err != nil {
		return err
	}
	if boss == "" {
		return r.tellHR(c)
	}
	r.tell(c, actionRequired, "PD request awaiting your review", r.Name+" requested Professional Development support for “"+r.Course+"”.", bossUser)
	return nil
}

// tellHR is _notify_hr_stage's notice: the whole HR desk, or whoever stands
// in when the requester is all of it.
func (r *request) tellHR(c *desk.Call) error {
	team, err := c.RoleRecipients(hr, r.Owner, "")
	if err != nil {
		return err
	}
	if len(team) == 0 {
		instead, err := pick(c, hr, r.Owner)
		if err != nil {
			return err
		}
		team = []string{instead}
	}
	r.tell(c, actionRequired, "PD request awaiting HR review", r.Name+" — “"+r.Course+"”.", team...)
	return nil
}
