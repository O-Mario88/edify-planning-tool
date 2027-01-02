//go:build integration

package integration

import (
	"context"
	"net/http"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
)

// Journey 5 of the acceptance list: a school's training is handed to a
// partner, who dates it, starts it, proves it and hands it in; Impact
// Assessment confirms it under its own Salesforce id; the partner's invoice
// is confirmed by the officer's own Lead and paid once.
func TestAPartnersWorkGoesFromAssignmentToPayment(t *testing.T) {
	r := asPeople(t)
	const code = "JRN-021"
	school := r.newSchool("cceo", code, "Marigold Partner School")
	r.kept(r.scores("cceo", school, nil), "SSA score saved")
	organisation := r.one(`SELECT p.id FROM partner p JOIN "user" u ON u.id = p.user_id WHERE u.email = 'partner@edify.org'`)
	course := r.one(`SELECT id FROM activity_catalogue_item WHERE display_name = 'Budgeting'`)
	answer, err := screensv1connect.NewPlanningDrawerServiceClient(http.DefaultClient, baseURL).SavePlanningDrawer(context.Background(),
		authed(&screensv1.SavePlanningDrawerRequest{SchoolId: code, Kind: "assign", Values: map[string]string{"partner_id": organisation, "purpose_of_visit": "in_school_training",
			"catalogue_item_id": course, "activity_type": "in_school_training", "focus_intervention": "financial_health"}}, r.tokens["cceo"]))
	if err != nil || !answer.Msg.GetSaved() {
		t.Fatalf("assigning the school: %v %v", err, answer)
	}
	assignment := r.one(`SELECT id FROM partner_assignment WHERE school_id = '` + school + `'`)
	r.shows("partner", "/partner/assigned-schools", "Marigold Partner School")
	// A public holiday is refused to the partner as to everybody else.
	feast := openDay(time.Now().AddDate(0, 0, 11))
	closed := holidayOn(t, feast)
	r.refused(r.fills("partner", "/partner/assignments/"+assignment+"/schedule-drawer", map[string]string{"scheduled_date": feast.Format(time.DateOnly)}), closed)
	r.kept(r.fills("partner", "/partner/assignments/"+assignment+"/schedule-drawer", map[string]string{"scheduled_date": nextWorkday(4)}), "scheduled")
	work := r.one(`SELECT scheduled_activity_id FROM partner_assignment WHERE id = '` + assignment + `'`)
	r.shows("cceo", "/my-plan/"+work, "Marigold Partner School")
	r.refused(r.fills("partner", "/my-plan/"+work+"/reschedule-drawer", map[string]string{"scheduled_date": feast.Format(time.DateOnly), "reason": "The school asked"}), closed)
	r.comesDue(work)

	at, today := "/partner/activities/"+work, time.Now().Format(time.DateOnly)
	report := map[string]string{"actual_delivery_date": today, "teachers_attended": "7", "leaders_attended": "2", "actual_outcome": "A budget was agreed", "actual_observations": "Well attended"}
	r.kept(r.fills("partner", at+"/start", nil), "Activity started")
	if said := r.fills("partner", at+"/submit", report); said.GetSaved() {
		t.Error("the work was handed in with no attendance form")
	}
	r.kept(r.fills("partner", "/activities/"+work+"/evidence", map[string]string{"pages": stageFile(t, r.tokens["partner"], "form.pdf", "application/pdf", []byte("%PDF-1.4\n%%EOF\n"))}), "uploaded")
	r.kept(r.fills("partner", at+"/submit", report), "Submitted to Impact Assessment")
	r.kept(r.fills("ia", "/ia/partner-evidence/"+work+"/complete", map[string]string{"salesforce_id": "TS-700021"}), "Verified and confirmed")

	invoicing := "/partner/invoices/new?period_kind=month&instalment=clearance&anchor=" + today
	r.kept(r.fills("partner", invoicing, nil), "sent")
	r.refused(r.fills("partner", invoicing, nil), "Nothing is invoiceable")
	invoice := r.one(`SELECT invoice_id FROM partner_invoice_item WHERE activity_id = '` + work + `'`)
	pay := map[string]string{"payment_method": "Bank Transfer", "payment_reference": "TT-21"}
	confirm, settle := "/fund-approvals/invoices/"+invoice+"/confirm", "/accounts/partner-invoices/"+invoice+"/pay"
	r.refused(r.press("accountant", settle, "", pay), "must confirm this invoice before it is paid")
	r.refused(r.press("pl2", confirm, "", nil), "another Program Lead's team")
	r.link("pl1", "/todos", "/partner-invoices/"+invoice)
	r.kept(r.press("pl1", confirm, "", nil), "sent to the Accountant")
	r.link("accountant", "/todos", "/partner-invoices/"+invoice)
	r.kept(r.press("accountant", settle, "", pay), "Invoice paid")
	r.refused(r.press("accountant", settle, "", pay), "already paid")
	r.is(`SELECT count(*)::text || ' ' || (sum(amount_paid) = (SELECT payable_amount FROM partner_invoice WHERE id = '`+invoice+`'))::text FROM partner_payment WHERE activity_id = '`+work+`'`, "1 true")
	r.is(`SELECT count(*)::text FROM notification WHERE context_id = '`+invoice+`' AND target_route <> '/partner-invoices/`+invoice+`'`, "0")
	r.is(`SELECT string_agg(split_part(u.email, '@', 1), ',' ORDER BY n.created_at) FROM notification n JOIN "user" u ON u.id = n.recipient_id WHERE n.context_id = '`+invoice+`'`, "pl1,accountant,partner")
}

// nextWorkday is a weekday n days from now or just after.
func nextWorkday(n int) string {
	day := time.Now().AddDate(0, 0, n)
	for day.Weekday() == time.Saturday || day.Weekday() == time.Sunday || closedDay(day) {
		day = day.AddDate(0, 0, 1)
	}
	return day.Format(time.DateOnly)
}
