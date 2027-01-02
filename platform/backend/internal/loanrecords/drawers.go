package loanrecords

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pydecimal"
)

var (
	loanDrawerPath   = regexp.MustCompile(`^/loans/([A-Za-z0-9_-]{1,40})/drawer/?$`)
	followUpPath     = regexp.MustCompile(`^/loan-applications/([A-Za-z0-9_-]{1,40})/follow-up/?$`)
	outsideScope     = "This loan is outside your governed scope."
	applicationScope = "Loan application not found in your scope."
)

// The keys of the Loans page's own two forms.
const (
	SaveLoanKey = "/loans/save"
	SnapshotKey = "/loans/repayment-snapshots"
)

// LoanDrawerPath is a loan's drawer.
func LoanDrawerPath(id string) string { return LoansPath + "/" + id + "/drawer" }

// FollowUpPath is an application's follow-up form.
func FollowUpPath(id string) string { return "/loan-applications/" + id + "/follow-up" }

// Drawer is the drawer at path; served is false for any other path. A
// refusal is a *Refused.
func (d Desk) Drawer(ctx context.Context, p auth.Principal, path string) (*screensv1.PageDrawer, bool, error) {
	loan, follow := loanDrawerPath.FindStringSubmatch(path), followUpPath.FindStringSubmatch(path)
	if loan == nil && follow == nil {
		return nil, false, nil
	}
	if !btportfolio.Opens(p.ActiveRole, LoansPath) {
		return nil, true, refuse("You cannot open Loans.")
	}
	if loan != nil {
		drawer, err := d.loanDrawer(ctx, p, loan[1])
		return drawer, true, err
	}
	drawer, err := d.followUpDrawer(ctx, p, follow[1])
	return drawer, true, err
}

// Save saves the drawer at path, or the page's own form of that key; served
// is false for anything else. It returns what the page says.
func (d Desk) Save(ctx context.Context, p auth.Principal, path, form string, sent map[string]string, origin activities.Origin) (string, bool, error) {
	page := strings.TrimSuffix(path, "/") == LoansPath && (form == SaveLoanKey || form == SnapshotKey)
	loan, follow := loanDrawerPath.FindStringSubmatch(path), followUpPath.FindStringSubmatch(path)
	if !page && loan == nil && follow == nil {
		return "", false, nil
	}
	if !btportfolio.Opens(p.ActiveRole, LoansPath) {
		return "", true, refuse("You cannot open Loans.")
	}
	// The save's own copy: a snapshot fills the amounts left out.
	v := map[string]string{}
	for k, x := range sent {
		v[k] = x
	}
	switch {
	case form == SaveLoanKey:
		return "Loan record saved.", true, d.SaveLoan(ctx, p, v, origin)
	case form == SnapshotKey:
		return "Repayment snapshot recorded.", true, d.AddSnapshot(ctx, p, v, origin)
	case follow != nil:
		return "Loan application follow-up recorded.", true, d.FollowUp(ctx, p, follow[1], v, origin)
	case v["decision"] != "":
		decision, err := d.Validate(ctx, p, loan[1], v, origin)
		if decision == "verified" {
			return "Loan verified as a programme record.", true, err
		}
		return "Loan returned for correction.", true, err
	}
	id, err := d.ConfirmSalesforce(ctx, p, loan[1], v, origin)
	return "Salesforce Loan ID " + id + " confirmed.", true, err
}

func fact(label, value string) *screensv1.PageFact {
	if value == "" {
		value = "—"
	}
	return &screensv1.PageFact{Label: label, Value: value}
}

func heading(text string) *screensv1.DrawerItem {
	return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Heading{Heading: text}}
}

func facts(f ...*screensv1.PageFact) *screensv1.DrawerItem {
	return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Facts{Facts: &screensv1.PageFacts{Facts: f}}}
}

func field(f *screensv1.DrawerField) *screensv1.DrawerItem {
	return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Field{Field: f}}
}

// Shillings is |ugx: whole shillings, thousands parted.
func Shillings(raw *string) (string, error) {
	if raw == nil {
		return "", nil
	}
	d, err := pydecimal.Parse(*raw)
	if err != nil {
		return "", fmt.Errorf("loanrecords: reading an amount: %w", err)
	}
	digits := strconv.FormatInt(int64(math.RoundToEven(d.Float64())), 10)
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return homecountry.Currency + " " + digits, nil
}

func dayWords(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format("02 Jan 2006")
}

// loanDrawer is loan_drawer: the loan, and the one decision its reader owes
// it: Business Transformation's Salesforce ID, then Impact Assessment's
// validation, else where it stands.
func (d Desk) loanDrawer(ctx context.Context, p auth.Principal, id string) (*screensv1.PageDrawer, error) {
	args := &btportfolio.Args{}
	where, err := btportfolio.LoansWhere(ctx, d.DB, p, d.Now(), args)
	if err != nil {
		return nil, err
	}
	var school, schoolCode, mfi, reference, purpose, status, salesforce, salesforceID, ia, impact string
	var edtech bool
	var approved, disbursed *string
	var disbursedOn *time.Time
	err = d.DB.QueryRow(ctx, `SELECT s.name, COALESCE(s.school_id, ''), m.name, l.external_loan_reference, p.label, p.is_edtech, l.approved_amount::text,
  l.disbursed_amount::text, l.status, l.disbursement_date, l.salesforce_status, COALESCE(l.salesforce_loan_id, ''), l.ia_validation_status, l.impact_status
FROM bt_mfi_loan l JOIN school s ON s.id = l.school_id JOIN bt_mfi_organization m ON m.id = l.mfi_id JOIN bt_loan_purpose p ON p.id = l.purpose_id
WHERE `+where+` AND l.id = `+args.Add(id), *args...).Scan(&school, &schoolCode, &mfi, &reference, &purpose, &edtech, &approved, &disbursed,
		&status, &disbursedOn, &salesforce, &salesforceID, &ia, &impact)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, refuse("%s", outsideScope)
	}
	if err != nil {
		return nil, fmt.Errorf("loanrecords: reading the loan: %w", err)
	}
	if edtech {
		purpose += " · EdTech"
	}
	approvedText, err := Shillings(approved)
	if err != nil {
		return nil, err
	}
	disbursedText, err := Shillings(disbursed)
	if err != nil {
		return nil, err
	}
	rules := btportfolio.Rules
	name := fact("School", school)
	if schoolCode != "" && slices.Contains(rules.SchoolLinkRoles, p.ActiveRole) {
		name.Href = "/schools/" + schoolCode
	}
	drawer := &screensv1.PageDrawer{Title: "Loan for " + school, Subtitle: mfi + " · " + reference, CancelLabel: "Close",
		Items: []*screensv1.DrawerItem{heading("Loan summary"), facts(name, fact("MFI", mfi), fact("MFI loan reference", reference),
			fact("Loan purpose", purpose), fact("Approved amount", approvedText), fact("Disbursed amount", disbursedText),
			fact("Loan status", btportfolio.Label(rules.LoanStatuses, status)), fact("Disbursement date", dayWords(disbursedOn)),
			fact("Country", homecountry.Name), fact("IA validation", btportfolio.Label(rules.IAStatuses, ia)))}}
	if p.ActiveRole == "CCEO" {
		// A school's officer follows what the loan was for, not what is owed.
		for _, item := range drawer.Items {
			if f := item.GetFacts(); f != nil {
				f.Facts = slices.DeleteFunc(f.Facts, func(x *screensv1.PageFact) bool { return strings.HasSuffix(x.Label, " amount") })
			}
		}
	}
	if edtech {
		drawer.Items = append(drawer.Items, desk.Link("What the loan bought", "/edtech/loans/"+id))
	}
	most := int32(1000)
	switch {
	case btportfolio.Holds(p, permConfirm) && salesforce == "pending":
		short := int32(32)
		drawer.Title, drawer.CancelLabel = "Confirm Salesforce entry for "+school, "Cancel"
		drawer.HasRequired, drawer.CanSubmit, drawer.SubmitLabel = true, true, "Confirm & complete"
		drawer.Items = append(drawer.Items, field(&screensv1.DrawerField{Name: "salesforceLoanId", Label: "Salesforce ID", Kind: "text", Required: true,
			Placeholder: "Loan-19650", MaxLength: &short, Help: "Format Loan-19650. The ID must be unique."}))
	case btportfolio.Holds(p, permValidate) && salesforce == "confirmed" && ia == "pending":
		drawer.Title, drawer.CancelLabel = "Validate loan for "+school, "Cancel"
		drawer.HasRequired, drawer.CanSubmit, drawer.SubmitLabel = true, true, "Submit IA decision"
		drawer.Items = append(drawer.Items,
			field(&screensv1.DrawerField{Name: "decision", Label: "IA decision", Kind: "select", Required: true,
				Options: []*screensv1.DrawerOption{{Label: "Choose a decision"}, {Value: "verified", Label: "Verify"}, {Value: "returned", Label: "Return"}}}),
			field(&screensv1.DrawerField{Name: "reason", Label: "Verification or return note", Kind: "textarea", MaxLength: &most, Help: "Required to return."}))
	default:
		stand := []*screensv1.PageFact{fact("Loan", btportfolio.Label(rules.LoanStatuses, status)),
			fact("Salesforce", btportfolio.Label(rules.SalesforceStatuses, salesforce)), fact("IA", btportfolio.Label(rules.IAStatuses, ia)),
			fact("Impact", btportfolio.Label(rules.ImpactStatuses, impact))}
		if salesforceID != "" {
			stand = append(stand, fact("Salesforce ID", salesforceID))
		}
		drawer.Items = append(drawer.Items, heading("Workflow status"), facts(stand...))
	}
	return drawer, nil
}

// followUpDrawer is loans.html's follow-up form for one application.
func (d Desk) followUpDrawer(ctx context.Context, p auth.Principal, id string) (*screensv1.PageDrawer, error) {
	rules := btportfolio.Rules.Loans
	if !slices.Contains(rules.ApplicationUpdateRoles, p.ActiveRole) {
		return nil, refuse("Your active role cannot update loan applications.")
	}
	now, args := d.Now(), &btportfolio.Args{}
	where, err := btportfolio.ApplicationsWhere(ctx, d.DB, p, now, args)
	if err != nil {
		return nil, err
	}
	var status, school, purpose, applicant, linked string
	var amount *string
	var next *time.Time
	err = d.DB.QueryRow(ctx, `SELECT a.status, s.name, p.label, a.applicant_name, a.requested_amount::text, a.next_follow_up_on, COALESCE(a.linked_loan_id, '')
FROM bt_loan_application a JOIN school s ON s.id = a.school_id JOIN bt_loan_purpose p ON p.id = a.purpose_id
WHERE `+where+` AND a.id = `+args.Add(id), *args...).Scan(&status, &school, &purpose, &applicant, &amount, &next, &linked)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, refuse("%s", applicationScope)
	}
	if err != nil {
		return nil, fmt.Errorf("loanrecords: reading the application: %w", err)
	}
	asked, err := Shillings(amount)
	if err != nil {
		return nil, err
	}
	states := []*screensv1.DrawerOption{}
	for _, to := range rules.ApplicationTransitions[status] {
		states = append(states, &screensv1.DrawerOption{Value: to, Label: btportfolio.Label(rules.ApplicationStatuses, to)})
	}
	items := []*screensv1.DrawerItem{facts(fact("Request", asked+" · "+purpose), fact("Applicant", applicant),
		fact("Status", btportfolio.Label(rules.ApplicationStatuses, status))),
		field(&screensv1.DrawerField{Name: "status", Label: "Status", Kind: "select", Required: true, Value: status, Options: states})}
	day := ""
	if next != nil {
		day = next.Format(time.DateOnly)
	}
	items = append(items, field(&screensv1.DrawerField{Name: "nextFollowUpOn", Label: "Next follow-up date", Kind: "date", Value: day,
		Help: "Needed while the application is open."}))
	if slices.Contains(rules.ApplicationTransitions[status], "converted") {
		loans, err := d.loanChoices(ctx, p, now)
		if err != nil {
			return nil, err
		}
		items = append(items, field(&screensv1.DrawerField{Name: "linkedLoanId", Label: "Linked processed loan", Kind: "select", Value: linked, Options: loans,
			Help: "Needed to mark the application converted to a loan."}))
	}
	items = append(items, field(&screensv1.DrawerField{Name: "note", Label: "Follow-up note", Kind: "textarea", Required: true}))
	return &screensv1.PageDrawer{Title: "Record follow-up", Subtitle: school, HasRequired: true, CanSubmit: true, SubmitLabel: "Save follow-up",
		CancelLabel: "Cancel", Items: items}, nil
}

func (d Desk) loanChoices(ctx context.Context, p auth.Principal, now time.Time) ([]*screensv1.DrawerOption, error) {
	args := &btportfolio.Args{}
	where, err := btportfolio.LoansWhere(ctx, d.DB, p, now, args)
	if err != nil {
		return nil, err
	}
	rows, err := d.DB.Query(ctx, `SELECT l.id, COALESCE(s.school_id, '') || ' ' || s.name || ' · ' || l.external_loan_reference
FROM bt_mfi_loan l JOIN school s ON s.id = l.school_id WHERE `+where+` ORDER BY l.disbursement_date DESC, l.created_at DESC LIMIT `+
		strconv.Itoa(btportfolio.Rules.Loans.RowLimit), *args...)
	if err != nil {
		return nil, fmt.Errorf("loanrecords: reading the processed loans: %w", err)
	}
	out := []*screensv1.DrawerOption{{Label: "No linked loan"}}
	loans, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (*screensv1.DrawerOption, error) {
		x := &screensv1.DrawerOption{}
		return x, r.Scan(&x.Value, &x.Label)
	})
	if err != nil {
		return nil, fmt.Errorf("loanrecords: reading the processed loans: %w", err)
	}
	return append(out, loans...), nil
}
