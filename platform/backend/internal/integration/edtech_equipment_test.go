//go:build integration

package integration

import (
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/edtech"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

const loanAt = "/edtech/loans/zt-loan"

// lending is a loan to r.mine[0] that is approved and not yet paid out, from
// the lender that r.tokens["lender"] signs in for.
type lending struct {
	*partnering
	school string
	pooled *desk.Desk
}

func startLending(t *testing.T) *lending {
	r := &lending{partnering: startPartnerWork(t)}
	r.school = r.mine[0]
	r.pooled = &desk.Desk{Pool: gateway, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: time.Now, Zone: mustNairobi(t)}
	for who, email := range map[string]string{"lender": "mfi-admin@edify.org", "officer": "mfi-officer@edify.org"} {
		r.ids[who] = borrowAccount(t, email)
		r.tokens[who] = token(t, r.ids[who], r.text(`SELECT active_role FROM "user" WHERE id = $1`, r.ids[who]), time.Hour)
	}
	clear := func() {
		r.exec(`DELETE FROM edtech.loan_item`)
		r.exec(`DELETE FROM edtech.loan_report`)
		r.exec(`DELETE FROM edtech.loan_told`)
		r.exec(`DELETE FROM edtech.reach`)
		r.exec(`DELETE FROM impact_edtech_check`)
		r.exec(`DELETE FROM impact_edtech_deployment`)
		r.exec(`DELETE FROM bt_mfi_loan WHERE id = 'zt-loan'`)
		r.exec(`DELETE FROM bt_case WHERE id = 'zt-case'`)
		r.exec(`DELETE FROM notification WHERE title IN ('EdTech loan paid out', 'Report what the loan bought', 'A loan''s equipment to confirm')`)
	}
	clear()
	t.Cleanup(clear)
	r.exec(`INSERT INTO bt_case (created_at, updated_at, source, environment, id, status, opened_fy, triage_decision, triage_reason, closure_reason, school_id) VALUES (now(), now(), 'test', 'test', 'zt-case', 'active', $1, '', '', '', $2)`, r.fy, r.school)
	r.exec(`INSERT INTO bt_mfi_loan (created_at, updated_at, source, environment, id, external_loan_reference, assigned_officer_reference, currency, repayment_frequency, status, registered_by, purpose_id, school_id, mfi_id, case_id, ia_return_reason, ia_validation_status, impact_status, salesforce_confirmation_note, salesforce_return_note, salesforce_return_reason, salesforce_status, default_reason, approved_amount, requested_amount)
 VALUES (now(), now(), 'test', 'test', 'zt-loan', 'ZT-1', '', 'UGX', 'monthly', 'approved', 'test', (SELECT id FROM bt_loan_purpose WHERE code = 'EDTECH_COMPUTER_LAB'), $1, (SELECT mfi_id FROM bt_mfi_membership WHERE user_id = $2 LIMIT 1), 'zt-case', '', 'pending', 'pending', '', '', '', 'pending', '', 5000000, 5000000)`, r.school, r.ids["lender"])
	enrolled := r.text(`SELECT COALESCE(enrollment::text, '') FROM school WHERE id = $1`, r.school)
	r.exec(`UPDATE school SET enrollment = 420 WHERE id = $1`, r.school)
	t.Cleanup(func() { r.exec(`UPDATE school SET enrollment = NULLIF($2, '')::int WHERE id = $1`, r.school, enrolled) })
	return r
}

func (r *lending) pays(daysAgo int) {
	r.t.Helper()
	r.exec(`UPDATE bt_mfi_loan SET status = 'disbursed', disbursement_date = $1::date, disbursed_amount = 5000000, disbursement_confirmed_at = now() WHERE id = 'zt-loan'`, r.day(-daysAgo))
}

func (r *lending) sweeps() {
	r.t.Helper()
	if err := edtech.Sweep(r.ctx, r.pooled); err != nil {
		r.t.Fatal(err)
	}
}

func (r *lending) recordOf(kind string) string {
	r.t.Helper()
	return "/edtech/equipment/" + r.text(`SELECT id FROM impact_edtech_deployment WHERE asset_type = $1 AND deleted_at IS NULL ORDER BY created_at DESC LIMIT 1`, kind)
}

func (r *lending) looks(who, path string, words ...string) {
	r.t.Helper()
	got := r.drawer(who, path)
	for _, w := range words {
		if !strings.Contains(got, w) {
			r.t.Errorf("%s %s does not show %q: %s", who, path, w, got)
		}
	}
}

// visited is a partner's visit with its count, confirmed, some days ago.
func (r *lending) visited(program, ts string, daysAgo int, count map[string]string) {
	r.t.Helper()
	a := r.started(program, r.school)
	r.saves("partner", "/edtech/programs/visits/"+a+"/devices", count)
	r.saves("partner", "/partner/activities/"+a+"/submit", handIn(r.day(0), programAnswers[program]))
	r.saves("ia", "/ia/partner-evidence/"+a+"/complete", f("salesforce_id", ts))
	r.exec(`UPDATE activity SET actual_delivery_date = $2::date WHERE id = $1`, a, r.day(-daysAgo))
}

// has is one kind at the school, as the figures count it.
func (r *lending) has(what, kind, want string) {
	r.t.Helper()
	list, err := regional.NewService(gateway, time.Now).Equipment(r.ctx, []string{r.uganda}, r.school)
	if err != nil {
		r.t.Fatal(err)
	}
	told := func(n *int) string {
		if n == nil {
			return "-"
		}
		return fmt.Sprint(*n)
	}
	got := "none"
	for _, e := range list {
		if e.Kind == kind {
			got = fmt.Sprintf("%d reported, %d confirmed, %d of %d working, %s in use, %s gone, %d loaned", e.Reported, e.Confirmed, e.Working, e.Spoken, told(e.InUse), told(e.Damaged), e.Loaned)
		}
	}
	if got != want {
		r.t.Errorf("%s: %s is %q, want %q", what, kind, got, want)
	}
}

// supported is the school in the year's reach, with the enrollment counted.
func (r *lending) supported(what, want string) {
	r.t.Helper()
	list, err := regional.Supported(r.ctx, gateway, []string{r.uganda}, r.fy)
	if err != nil {
		r.t.Fatal(err)
	}
	got := ""
	for _, x := range list {
		if x.ID == r.school {
			got += fmt.Sprintf("%d learners, trained %t, kept %t;", x.Learners, x.Trained, x.Kept)
		}
	}
	if got != want {
		r.t.Errorf("%s: the reach has %q, want %q", what, got, want)
	}
}

// One loan from what it is to buy to the figures: the lender reports, Impact
// Assessment confirms, a partner counts the same devices, and each is counted
// once.
func TestALoansDevicesAreFollowedFromPaymentToTheFigures(t *testing.T) {
	r := startLending(t)
	r.supported("before", "")
	for kind, device := range map[string]bool{"tablet": true, "projector": true, "printer": true, "connectivity": false, "licence": false, "computer_lab": false} {
		if regional.Device(kind) != device {
			t.Errorf("%s counted as a device: %t", kind, !device)
		}
	}

	// Before the money: what is planned.
	r.refuses("lender", loanAt+"/report", f("on", r.day(-1), "n_tablet", "1", "reference", "x"), "has not been paid out yet")
	r.refuses("lender", loanAt+"/plan", f("n_tablet", ""), "at least one kind")
	for _, who := range []string{"pc", "ia", "cceo", "cd", "retl", "partner", "officer"} {
		r.refuses(who, loanAt+"/plan", f("n_tablet", "1"), "not open to you")
	}
	r.hides("officer", loanAt)
	r.hides("partner", loanAt)
	r.saves("bto", loanAt+"/plan", f("n_tablet", "8"))
	r.saves("lender", loanAt+"/plan", f("n_tablet", "10", "n_connectivity", "1"))
	r.counts("planned", "connectivity 1, tablet 10", `SELECT string_agg(kind || ' ' || planned, ', ' ORDER BY kind) FROM edtech.loan_item WHERE planned > 0`)
	r.shows("pc", loanAt, "Tablets", "10", "5,000,000", "Not paid out yet")

	// The payment is spoken of once, to each who acts on it.
	r.sweeps()
	r.counts("told before the payment", "0", `SELECT count(*)::text FROM notification WHERE title = 'EdTech loan paid out'`)
	r.pays(12)
	r.sweeps()
	r.sweeps()
	for _, who := range []string{"pc", "bto"} {
		r.counts(who+" told", "1", `SELECT count(*)::text FROM notification WHERE title = 'EdTech loan paid out' AND recipient_id = $1`, r.ids[who])
	}
	r.counts("the lender told", "1", `SELECT count(*)::text FROM notification WHERE title = 'Report what the loan bought' AND recipient_id = $1`, r.ids["lender"])
	r.counts("the officer not told", "0", `SELECT count(*)::text FROM notification WHERE title = 'Report what the loan bought' AND recipient_id = $1`, r.ids["officer"])
	r.shows("lender", "/todos", "Report what a loan bought")
	r.shows("pc", "/edtech/partners?tab=loans", "Loans with nothing reported", "11 items planned")

	// What was bought.
	report := f("on", r.day(-10), "n_tablet", "12", "n_connectivity", "1", "n_licence", "30", "reference", "INV-7", "file", r.attach("lender", "invoice.pdf"))
	r.refuses("lender", loanAt+"/plan", f("n_tablet", "9"), "was paid out on")
	r.refuses("pc", loanAt+"/report", report, "not open to you")
	r.refuses("lender", loanAt+"/report", with(report, "on", r.day(-13)), "delivered on that day or later")
	r.refuses("lender", loanAt+"/report", with(report, "reference", ""), "Fill this in")
	r.saves("lender", loanAt+"/report", report)
	r.refuses("lender", loanAt+"/report", with(report, "file", ""), "on record already")
	r.told("ia", "A loan's equipment to confirm")
	r.has("reported", "tablet", "12 reported, 0 confirmed, 0 of 0 working, - in use, - gone, 12 loaned")
	r.supported("nothing confirmed", "")

	// Impact Assessment sees what differs, and sends it back.
	r.looks("ia", r.recordOf("tablet")+"/confirm", "Planned", "10", "INV-7", "invoice.pdf", "Loan")
	r.refuses("lender", r.recordOf("tablet")+"/confirm", nil, "not open to you")
	r.saves("ia", r.recordOf("tablet")+"/return", f("reason", "The invoice says 10", "note", "The invoice says 10"))
	r.shows("lender", "/todos", "Correct what a loan bought")
	r.shows("lender", loanAt, "The invoice says 10", "Returned")
	fix := loanAt + "/items/" + strings.TrimPrefix(r.recordOf("tablet"), "/edtech/equipment/") + "/correct"
	r.refuses("pc", fix, f("asset", "tablet", "quantity", "10", "on", r.day(-10), "reference", "INV-7"), "not open to you")
	r.saves("lender", fix, f("asset", "tablet", "quantity", "10", "on", r.day(-10), "reference", "INV-7"))
	for _, kind := range []string{"tablet", "connectivity", "licence"} {
		r.saves("ia", r.recordOf(kind)+"/confirm", nil)
	}
	r.refuses("lender", fix, f("asset", "tablet", "quantity", "11", "on", r.day(-10), "reference", "INV-7"), "no longer changed")
	r.supported("the loan's devices confirmed", "420 learners, trained false, kept false;")

	// The enrollment is kept as it was when the support began.
	r.sweeps()
	r.exec(`UPDATE school SET enrollment = 500 WHERE id = $1`, r.school)
	r.supported("after the enrollment changed", "420 learners, trained false, kept true;")

	// A partner counts the same tablets and two projectors beside them.
	r.joined("eft", r.school)
	r.joined("eit", r.school)
	r.visited("eft", "TS-9980001", 5, f("found_tablet_loan", "9", "working_tablet_loan", "8", "in_use_tablet_loan", "7", "damaged_tablet_loan", "2", "found_connectivity_loan", "1", "working_connectivity_loan", "1", "in_use_connectivity_loan", "1", "damaged_connectivity_loan", "0",
		"found_licence_loan", "30", "working_licence_loan", "30", "in_use_licence_loan", "20", "damaged_licence_loan", "0", "more", "projector", "found_more", "2", "working_more", "1", "in_use_more", "1", "damaged_more", "0"))
	r.has("counted by both", "tablet", "10 reported, 10 confirmed, 8 of 10 working, 7 in use, 2 gone, 10 loaned")
	r.has("found by the partner alone", "projector", "2 reported, 2 confirmed, 1 of 2 working, 1 in use, 0 gone, 0 loaned")
	r.supported("the training confirmed", "420 learners, trained true, kept true;")

	// What comes later is added to the count.
	r.saves("pc", "/edtech/schools/"+r.school+"/equip", f("asset", "tablet", "quantity", "4", "on", r.day(-2), "funding", "school", "teachers", "2", "reference", "DN-8"))
	r.has("waiting", "tablet", "14 reported, 10 confirmed, 8 of 10 working, 7 in use, 2 gone, 10 loaned")
	r.saves("ia", r.recordOf("tablet")+"/confirm", nil)
	r.has("added later", "tablet", "14 reported, 14 confirmed, 8 of 10 working, 7 in use, 2 gone, 10 loaned")

	// The pages: devices apart from the rest, each school with its ID.
	id := r.text(`SELECT school_id FROM school WHERE id = $1`, r.school)
	r.shows("pc", "/edtech/partners?tab=equipment", id, "Tablets", "Loan and partner", "Listed apart", "8 of 10")
	r.shows("retl", "/edtech/partners?tab=loans", id, "41 items in 3 kinds", "Confirmed", "28")
	r.shows("pc", "/edtech/schools/"+r.school, "EdTech loans", "Loan and partner")
	r.shows("bto", "/edtech/partners?tab=loans", id)
	r.shows("retl", "/edtech/oversight?tab=results", "Reach", "Sustainability", "420", id, "not credited to EdTech")
	file := "/edtech/files/loan/" + r.text(`SELECT id::text FROM edtech.loan_report`)
	for who, want := range map[string]int{"lender": 200, "ia": 200, "pc": 200, "officer": 404, "partner": 404} {
		if code, _ := r.download(who, file); (code == 200) != (want == 200) {
			t.Errorf("%s gets %d for the loan's invoice", who, code)
		}
	}

	// A visit that finds nothing leaves what was delivered, all of it gone.
	r.visited("eit", "TS-9980002", 0, f("none", "on"))
	r.has("nothing left", "tablet", "14 reported, 14 confirmed, 0 of 14 working, 0 in use, 14 gone, 10 loaned")
	r.has("nothing left", "projector", "none")
}

// A paid loan nobody reports on is followed up, and so is a school whose
// devices nobody has spoken of for six months.
func TestSilentLoansAndSilentDevicesAreFollowedUp(t *testing.T) {
	r := startLending(t)
	r.pays(65)
	r.sweeps()
	r.counts("old payments are no news", "0", `SELECT count(*)::text FROM notification WHERE title = 'EdTech loan paid out'`)
	r.shows("bto", "/edtech/workspace", "Ask the school what was bought")
	r.saves("bto", loanAt+"/report", f("on", r.day(-60), "n_laptop", "6", "reference", "INV-9"))
	r.shows("bto", "/edtech/workspace", "has not confirmed what was bought")
	r.saves("ia", r.recordOf("laptop")+"/confirm", nil)
	r.lacks("bto", "/edtech/workspace", "has not confirmed what was bought")
	r.shows("pc", "/edtech/workspace", "Plan EdTech Foundations training")
	r.exec(`UPDATE impact_edtech_deployment SET deployed_on = $1::date`, r.day(-200))
	r.saves("pc", "/edtech/schools/"+r.core+"/assess", ready("1", "on", r.day(-3), "note", "Seen"))
	r.shows("pc", "/edtech/workspace", "Assign an Equipment visit")

	// A country's own Business Transformation Officer, without a place in the
	// region, has the loans and the ways to pay, and not the rest.
	r.exec(`DELETE FROM org_structure.appointment WHERE user_id = $1`, r.ids["bto"])
	r.shows("bto", "/edtech/partners?tab=loans", "EdTech loans", "6 items in 1 kind", "Financing")
	r.lacks("bto", "/edtech/partners?tab=loans", "Solutions", "Agreements", "\"Equipment\"")
	r.refuses("bto", "/edtech/vendors/new", f("name", "x"), "not open to you")
}
