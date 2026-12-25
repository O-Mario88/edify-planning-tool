package pddesk

import (
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
)

const (
	reasonMost = 512
	redo       = "What the employee should change…"
)

// choice is one decision a step offers, and what it asks for.
type choice struct {
	action, label string
	asks          []*desk.Item
}

// decide draws a step's decisions as one form: the choice, and beneath it
// only what the chosen one asks for.
func decide(choices ...choice) []*desk.Item {
	list := desk.Choices{}
	for _, x := range choices {
		list = append(list, [2]string{x.action, x.label})
	}
	items := []*desk.Item{desk.Select("action", "Your decision", choices[0].action, true, list.Options(""))}
	for _, x := range choices {
		for _, it := range x.asks {
			it.ShowWhen = []*screensv1.DrawerCondition{{Field: "action", Values: []string{x.action}}}
			if len(choices) == 1 {
				it.ShowWhen = nil
			}
			items = append(items, it)
		}
	}
	return items
}

// one is a step with a single way on.
func one(action string, items ...*desk.Item) []*desk.Item {
	return append([]*desk.Item{desk.Field(&desk.F{Name: "action", Kind: "hidden", Value: action})}, items...)
}

func (r *request) at() string { return form + "?id=" + r.ID }

// sheet is _sdf_sheet.html: the form, read.
func (s *Service) sheet(c *desk.Call, r *request) ([]*desk.Item, error) {
	files, err := s.filesOf(c, r.ID)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		files = []*desk.Item{desk.Line("No attachment.")}
	}
	var allocation int64
	if _, err := c.One(`SELECT annual_allocation FROM pd_allocation WHERE staff_id = $1 AND fy = $2`, []any{r.Staff, r.FY}, &allocation); err != nil {
		return nil, err
	}
	used, err := spoken(c, r.Staff, r.FY)
	if err != nil {
		return nil, err
	}
	names, err := c.Pairs(`SELECT id, name FROM "user" WHERE id = ANY($1)`, []string{r.SupervisorBy, r.HRBy, r.CDBy})
	if err != nil {
		return nil, err
	}
	signed := func(who string, at *time.Time) string {
		if at == nil || !names.Has(who) {
			return ""
		}
		return names.Label(who) + ", " + at.In(c.Zone).Format(time.DateOnly)
	}
	asked := amount(r.Requested, r.Currency)
	if r.Local != nil && *r.Local != 0 {
		asked = amount(*r.Local, r.LocalCurrency)
	}
	sign := []string{"Manager", signed(r.SupervisorBy, r.SupervisorAt), "Comment", r.SupervisorNote, "Regional HRD", signed(r.HRBy, r.HRAt),
		"Country Director", signed(r.CDBy, r.CDAt)}
	if r.HRAt != nil && !desk.Among(r.Status, fromHR, rejected) && allocation != 0 {
		sign = append(sign, "Staff SDF Entitlement", desk.Thousands(allocation/100), "Balance Due", desk.Thousands(max(0, allocation-used)/100))
	}
	items := []*desk.Item{desk.Heading("STAFF DEVELOPMENT FUND REQUEST FORM"),
		desk.Facts("Full Name", r.Name, "Position", r.Position, "Manager", r.Supervisor)}
	items = append(items, files...)
	return append(items, desk.Heading("Details"),
		desk.Lines("Purpose for Which Funding is Sought", r.Purpose, "Start Date of Proposed Activity", r.Start.Format(time.DateOnly),
			"End Date of Proposed Activity", r.End.Format(time.DateOnly), "Duration of Activity", r.Duration,
			"Title of Course, Conference, Paper", r.Course, "How will this course impact your work in Edify?", r.Relevance),
		desk.Heading("Budget"), desk.Lines("Approximate cost of Activity", amount(r.Total, r.Currency), "Amount Requested", asked,
			"What Fiscal Year are the Funds budgeted for?", r.FY),
		desk.Heading("Authorization"), desk.Lines(sign...)), nil
}

func note(name, label string, required bool, hint string) *desk.Item {
	return desk.Area(name, label, "", required, reasonMost, hint)
}

// decision is the reviewer's drawer: the form, and the step it waits on.
func (s *Service) decision(c *desk.Call, r *request) (*screensv1.PageDrawer, error) {
	items, err := s.sheet(c, r)
	if err != nil {
		return nil, err
	}
	title, subtitle := r.Course, r.Name+" · "+statusLabels[r.Status]
	var steps []*desk.Item
	switch r.Status {
	case toSupervisor:
		steps = decide(choice{"supervisor_approve", "Approve and send to HR", nil},
			choice{"supervisor_return", "Return to employee", []*desk.Item{note("reason", "Reason for returning", true, redo)}})
		approve := note("note", "Comment (printed on the form)", false, "e.g. Approved for the staff member to proceed with this course")
		approve.ShowWhen = when("supervisor_approve")
		steps = append(steps, approve)
	case toHR, exception:
		if r.Independent {
			steps = append(steps, desk.Note("You are reviewing this as an independent reviewer because the requester is HR.", "warning"))
		}
		over := []*desk.Item{}
		if r.Exception {
			agree := desk.Tick("exception", "I acknowledge and approve this funding exception (requested amount exceeds the employee's remaining PD fund).", false, "")
			agree.GetField().Required = true
			over = append(over, agree)
		}
		steps = append(steps, decide(choice{"hr_approve", "Approve and send to the Country Director", over},
			choice{"hr_return", "Return to employee", []*desk.Item{note("reason", "Reason for returning", true, redo)}},
			choice{"hr_reject", "Reject request", []*desk.Item{note("note", "Reason for rejecting (optional)", false, "")}})...)
	case toDirector:
		steps = decide(choice{"cd_approve", "Authorize and send to Accounting", []*desk.Item{note("note", "Comment (optional)", false, "")}},
			choice{"cd_reject", "Deny request", []*desk.Item{note("reason", "Reason for denying", true, "e.g. The source of funding is not available")}})
	case pendingFunding:
		methods := desk.Choices{{"bank_transfer", "Bank Transfer"}, {"mobile_money", "Mobile Money"}, {"cheque", "Cheque"}, {"cash", "Cash"}}
		steps = decide(choice{"disburse", "Disburse funds", []*desk.Item{desk.Select("method", "Payment method", "bank_transfer", true, methods.Options("")),
			desk.Input("text", "reference", "Payment reference", "", false)}},
			choice{"hold", "Place on hold", nil}, choice{"return", "Return to HR", nil})
		why := note("reason", "Reason", true, "")
		why.ShowWhen = when("hold", "return")
		steps = append(steps, why)
	case accountabilityIn:
		var spent, back int64
		if r.Accounted != nil {
			spent = *r.Accounted
		}
		if r.Returned != nil {
			back = *r.Returned
		}
		facts := []string{"Actual spent", r.Currency + " " + desk.Thousands(spent/100), "Returned", r.Currency + " " + desk.Thousands(back/100),
			"NetSuite expense ID", r.NetSuite}
		if r.Variance != "" {
			facts = append(facts, "Variance note", r.Variance)
		}
		steps = append([]*desk.Item{desk.Lines(facts...)}, decide(choice{"clear_accountability", "Clear accountability", nil},
			choice{"return_accountability", "Return accountability", []*desk.Item{note("reason", "Reason for returning", true, "")}})...)
	case awaitingSignOff:
		missing, err := r.gates(c)
		if err != nil {
			return nil, err
		}
		steps = append(steps, desk.Heading("HR sign-off checklist"))
		for _, m := range missing {
			steps = append(steps, desk.Note(m, "danger"))
		}
		reasons := desk.Choices{}
		for _, x := range returnReasons {
			reasons = append(reasons, [2]string{x.key, titled(x.key)})
		}
		send := choice{"hr_return_completion", "Return for correction", []*desk.Item{desk.Select("reason_category", "Reason category", reasons[0][0], true, reasons.Options("")),
			note("note", "Note for the employee", false, "")}}
		if len(missing) > 0 {
			steps = append(steps, decide(send)...)
		} else {
			steps = append(append(steps, desk.Note("All gates cleared — ready to sign off.", "success")), decide(choice{"sign_off", "Sign off and close", nil}, send)...)
		}
	}
	return desk.Form(title, subtitle, "Save decision", append(items, steps...)...), nil
}

func when(actions ...string) []*screensv1.DrawerCondition {
	return []*screensv1.DrawerCondition{{Field: "action", Values: actions}}
}

// ownStep is the employee's own request once it is on its way.
func (s *Service) ownStep(c *desk.Call, r *request) (*screensv1.PageDrawer, error) {
	items, err := s.sheet(c, r)
	if err != nil {
		return nil, err
	}
	subtitle := statusLabels[r.Status]
	says := func(words string) (*screensv1.PageDrawer, error) {
		return desk.Informs(r.Course, subtitle, append(items, desk.Line(words))...), nil
	}
	asks := func(button string, steps ...*desk.Item) (*screensv1.PageDrawer, error) {
		return desk.Form(r.Course, subtitle, button, append(items, steps...)...), nil
	}
	text := func(name, label, v string, required bool) *desk.Item {
		return desk.Input("text", name, label, v, required)
	}
	money := func(name, label, v string) *desk.Item {
		it := desk.Input("number", name, label, v, false)
		low, step := 0.0, 0.01
		it.GetField().Min, it.GetField().Step = &low, &step
		return it
	}
	switch r.Status {
	case toSupervisor, toHR, exception, toDirector:
		return says("Awaiting review — you'll be notified as soon as this moves forward.")
	case pendingFunding:
		return says("Approved — awaiting Finance to disburse funds.")
	case disbursed, unfunded, enrolPending:
		return asks("Confirm enrollment", one("confirm_enrollment", desk.Day("enrollment_date", "Enrollment date", r.Start.Format(time.DateOnly), false, ""),
			text("enrollment_reference", "Reference", "", false))...)
	case enrolled, inProgress:
		words := "Course in progress."
		if r.Status == enrolled {
			words = "Course confirmed — starts " + r.Start.Format("02 Jan 2006") + "."
		}
		return asks("Save", append([]*desk.Item{desk.Line(words)}, append(decide(choice{"defer", "Defer the course", nil}, choice{"withdraw", "Withdraw from the course", nil}),
			note("reason", "Reason", true, ""))...)...)
	case ended:
		return asks("Mark complete", one("mark_complete", desk.Day("actual_completion_date", "Completion date", r.End.Format(time.DateOnly), false, ""),
			desk.Area("course_outcome", "Course outcome", "", true, 0, ""), desk.Area("skills_gained", "Skills gained", "", false, 0, "One on each line"),
			desk.Area("application_plan", "Application plan", "", false, 0, ""))...)
	case markedComplete:
		return asks("Upload certificate", one("certificate", desk.Field(&desk.F{Name: "file", Label: "Certificate", Kind: "file", Required: true}),
			desk.Select("document_type", "Document", "certificate", true, desk.Choices{{"certificate", "Certificate"}, {"transcript", "Transcript"}}.Options("")),
			text("certificate_name", "Certificate name", "", false), text("certificate_number", "Certificate number", "", false),
			text("issuing_institution", "Issuing institution", "", false))...)
	case certificateSent:
		return asks("Confirm BambooHR upload", one("confirm_bamboohr",
			desk.Line("Upload the certificate to BambooHR, then confirm here. Without BambooHR, confirm once HR has it on file."),
			text("bamboohr_reference", "BambooHR reference (optional)", "", false))...)
	case bambooConfirmed:
		return asks("Submit accountability", one("submit_accountability", money("actual_spent", "Actual spent", ""), money("returned_amount", "Amount returned", "0"),
			text("netsuite_expense_id", "NetSuite expense ID", "", true),
			desk.Area("variance_note", "Variance note (needed when spent and returned do not add up to the amount given)", "", false, 0, ""))...)
	case accountabilityIn:
		return says("Accountability submitted — awaiting Finance clearance.")
	case awaitingSignOff:
		missing, err := r.gates(c)
		if err != nil {
			return nil, err
		}
		for _, m := range missing {
			items = append(items, desk.Note(m, "warning"))
		}
		return says("All your steps are complete — awaiting HR sign-off.")
	case closed:
		if r.SignedAt == nil {
			return says("Completed and closed.")
		}
		return says("Completed and closed on " + r.SignedAt.In(c.Zone).Format("02 Jan 2006") + ".")
	case rejected:
		return says(because("Rejected", r.HRNote))
	case cancelled:
		return says("This draft was cancelled.")
	}
	return says(because(subtitle, r.Reason))
}

func because(what, why string) string {
	if why == "" {
		return what
	}
	return what + " — " + why
}
