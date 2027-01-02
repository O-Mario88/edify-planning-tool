//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/doorlink"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/frontdoor"
	loanpages "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/lending"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

const (
	bto          = "business-transformation"
	requirements = "/business-transformation/government-requirements"
	finances     = "/business-transformation/business-accounting-finance"
	quarterly    = "/business-transformation/quarterly-report"
)

// tab reads "Not met (3)" from a page's tabs.
func (r recordPages) tab(who, path, label string) string {
	r.Helper()
	page, err := r.get(who, path)
	if err != nil {
		r.Fatalf("%s as %s: %v", path, who, err)
	}
	_, after, found := strings.Cut(page, `"`+label+" (")
	if !found {
		r.Fatalf("%s as %s has no tab %q", path, who, label)
	}
	n, _, _ := strings.Cut(after, ")")
	return n
}

// clearAsks takes away the follow-ups a test makes.
func clearAsks(t *testing.T) {
	clear(t, `DELETE FROM hr_extra_assignment WHERE id IN (SELECT task_id FROM org_structure.school_ask)`, `DELETE FROM org_structure.school_ask`)
}

// A country lists what its law asks; officers record what they saw; Impact
// Assessment confirms; Business Transformation follows up a whole district
// with one press, and the follow-up ends when every school is in order.
func TestRegistrationGapsAreFollowedUntilTheyAreClosed(t *testing.T) {
	r := asPeople(t)
	clearAsks(t)
	const mine = `(SELECT id FROM bt_compliance_requirement WHERE label = 'Fire safety paper')`
	clear(t, `DELETE FROM bt_school_compliance_assessment WHERE requirement_id IN `+mine, `DELETE FROM bt_compliance_requirement WHERE label = 'Fire safety paper'`)
	one := r.newSchool("cceo", "GAP-1", "Mulberry Fire Primary School")
	two := r.newSchool("cceo", "GAP-2", "Zeta Lakeside Academy")

	add := map[string]string{"label": "Fire safety paper", "authority": "Fire brigade", "months": "12"}
	for _, who := range []string{"cceo", "ia", "mfi-admin", "rvp", "hr"} {
		r.declined(r.press(who, requirements+"/add", "", add))
	}
	r.kept(r.fills(bto, requirements+"/add", add), "is added")
	r.refused(r.press(bto, requirements+"/add", "", map[string]string{"label": "fire safety PAPER"}), "already listed")
	of := r.one(`SELECT id FROM bt_compliance_requirement WHERE label = 'Fire safety paper'`)
	here := requirements + "?requirement=" + of + "&q=GAP-"
	district := r.one(`SELECT d.name FROM school s JOIN district d ON d.id = s.district_id WHERE s.id = '` + one + `'`)

	// Nobody has looked yet: that is not a fault of the school.
	for tab, want := range map[string]string{"Not met": "0", "Not checked": "2", "To confirm": "0", "All schools": "2"} {
		if got := r.tab(bto, here, tab); got != want {
			t.Errorf("before anybody looks, %q has %s, want %s", tab, got, want)
		}
	}
	r.shows(bto, here, "Not checked", "Mulberry Fire")

	// The school's officer says what they saw.
	record := func(school string) string { return requirements + "/record?school=" + school }
	missing := map[string]string{"is_" + of: "action_required"}
	for _, who := range []string{bto, "ia", "mfi-admin", "hr"} {
		r.declined(r.press(who, record(one), "", missing))
	}
	other := r.one(`SELECT split_part(u.email, '@', 1) FROM "user" u WHERE u.active_role = 'CCEO' AND u.email <> 'cceo@edify.org' AND u.is_active ORDER BY u.email LIMIT 1`)
	r.declined(r.press(other, record(one), "", missing))
	r.refused(r.press("cceo", record(one), "", map[string]string{"number_" + of: "7"}), "choose how it stands")
	r.kept(r.fills("cceo", record(one), missing), "Impact Assessment confirms it next")
	r.refused(r.press("cceo", record(one), "", missing), "Nothing is different")
	r.kept(r.fills("cceo", record(two), missing), "")
	if got := r.tab(bto, here, "Not met"); got != "0" {
		t.Errorf("%s schools are called not met before anybody confirmed it", got)
	}
	r.told("ia", "bt.compliance.recorded", one, 1)
	r.shows("ia", "/todos", "Confirm government requirements")
	r.shows("ia", requirements, "Mulberry Fire", "/confirm?school="+one)
	if profile, err := profileOf(r.tokens["cceo"], "GAP-1", "details"); err != nil || !strings.Contains(profile.String(), "Record requirements") || !strings.Contains(profile.String(), "not confirmed yet") {
		t.Errorf("the school's own page does not lead to its requirements: %v", err)
	}

	// Confirmed by Impact Assessment, and by nobody else.
	confirm := func(school string) string { return requirements + "/confirm?school=" + school }
	yes := map[string]string{"decision": "verified"}
	for _, who := range []string{"cceo", bto, "cd"} {
		r.declined(r.press(who, confirm(one), "", yes))
	}
	r.refused(r.press("ia", confirm(one), "", map[string]string{"decision": "returned"}), "what to correct")
	r.kept(r.fills("ia", confirm(one), map[string]string{"decision": "returned", "note": "Which paper did you ask for?"}), "Sent back")
	r.told("cceo", "bt.compliance.returned", one, 1)
	r.shows("cceo", here+"&show=unknown", "Sent back")
	r.shows("cceo", "/todos", "Which paper did you ask for?")
	r.kept(r.fills("cceo", record(one), missing), "")
	r.kept(r.fills("ia", confirm(one), yes), "Confirmed")
	r.kept(r.fills("ia", confirm(two), yes), "Confirmed")
	r.refused(r.press("ia", confirm(two), "", yes), "Nothing waits")
	if got := r.tab(bto, here, "Not met"); got != "2" {
		t.Errorf("%s of the 2 confirmed gaps are listed", got)
	}
	r.shows(bto, "/business-transformation/overview", "Fire safety paper is not met at 2 schools")

	// One press asks the officer about every school of the district.
	ask := r.link(bto, here+"&district="+url.QueryEscape(district)+"&show=owing", "/business-transformation/ask", "show=owing")
	due := map[string]string{"due": day(20)}
	for _, who := range []string{"cceo", "ia", "mfi-admin", "rvp"} {
		r.declined(r.press(who, ask, "", map[string]string{"words": "x", "due": day(20)}))
	}
	r.refused(r.press(bto, ask, "", map[string]string{"words": "x", "due": day(-1)}), "from today on")
	r.kept(r.fills(bto, ask, due), "about 2 schools")
	r.declined(r.press(bto, ask, "", map[string]string{"words": "x", "due": day(20)})) // A second press asks nobody twice.
	task := r.one(`SELECT DISTINCT task_id FROM org_structure.school_ask WHERE requirement_id = '` + of + `'`)
	r.told("cceo", "bt.requirement.asked", task, 1)
	list := ""
	for n := 1; n < 8; n++ {
		if body, err := r.get("cceo", fmt.Sprintf("/todos?page=%d", n)); err == nil {
			list += body
		}
	}
	if !strings.Contains(list, "Fire safety paper: 2 schools") || !strings.Contains(list, `"href":"`+requirements+`"`) {
		t.Errorf("the officer's To-Do list does not lead to the follow-up: %s", list)
	}
	r.shows(bto, here+"&show=owing", "Asked ")
	r.lacks(bto, "/business-transformation/overview", "Fire safety paper is not met")

	// The paper is got. A run-out paper is not one.
	r.refused(r.press("cceo", record(one), "", map[string]string{"is_" + of: "compliant"}), "Give the day the paper is valid until")
	r.refused(r.press("cceo", record(one), "", map[string]string{"is_" + of: "compliant", "until_" + of: day(-3)}), "ran out")
	good := map[string]string{"is_" + of: "compliant", "number_" + of: "FB-77", "until_" + of: day(300)}
	r.kept(r.fills("cceo", record(one), good), "")
	r.is(`SELECT status FROM hr_extra_assignment WHERE id = '`+task+`'`, "in_progress")
	r.kept(r.fills("ia", confirm(one), yes), "")
	r.is(`SELECT status FROM hr_extra_assignment WHERE id = '`+task+`'`, "in_progress") // The second school still owes.
	good["until_"+of] = day(30)
	r.kept(r.fills("cceo", record(two), good), "")
	r.kept(r.fills("ia", confirm(two), yes), "")
	r.is(`SELECT status FROM hr_extra_assignment WHERE id = '`+task+`'`, "verified")
	for tab, want := range map[string]string{"Not met": "0", "To renew": "1", "Not checked": "0"} {
		if got := r.tab(bto, here, tab); got != want {
			t.Errorf("at the end, %q has %s, want %s", tab, got, want)
		}
	}
	// A paper that runs out is owed again, by itself.
	r.put(`UPDATE bt_school_compliance_assessment SET expiry_date = CURRENT_DATE - 2 WHERE requirement_id = '` + of + `' AND expiry_date < CURRENT_DATE + 60`)
	r.shows(bto, here+"&show=owing", "Expired", "Zeta Lakeside")
	for _, who := range []string{"mfi-admin", "accountant", "hr"} {
		if _, err := r.get(who, requirements); err == nil {
			t.Errorf("%s reads the requirements", who)
		}
	}
}

// A school's financial health falls; the officer sees it, asks for training;
// the training is planned and held; the next assessment shows the result.
func TestFallingFinancialHealthIsSeenHelpedAndMeasured(t *testing.T) {
	r := asPeople(t)
	clearAsks(t)
	const visit = "it-money-training"
	clear(t, `DELETE FROM ssa_score WHERE ssa_record_id LIKE 'it-money-%'`, `DELETE FROM ssa_record WHERE id LIKE 'it-money-%'`, `DELETE FROM activity WHERE id = '`+visit+`'`)
	school := r.newSchool("cceo", "FIN-1", "Falling Ledger Primary School")
	assess := func(n int, fy string, on int, score string) {
		t.Helper()
		id := fmt.Sprintf("it-money-%d", n)
		r.put(`INSERT INTO ssa_record SELECT (jsonb_populate_record(s, jsonb_build_object('id', '`+id+`', 'school_id', '`+school+`', 'fy', '`+fy+`', 'date_of_ssa', now() + '`+fmt.Sprint(on)+` days', 'verification_status', 'confirmed', 'deleted_at', NULL, 'source_activity_id', NULL))).* FROM ssa_record s ORDER BY s.id LIMIT 1`,
			`INSERT INTO ssa_score (id, created_at, updated_at, intervention, score, ssa_record_id) VALUES ('`+id+`', now(), now(), 'financial_health', `+score+`, '`+id+`')`)
	}
	assess(1, "2024", -400, "7.5")
	assess(2, "2025", -60, "4.5")
	here := finances + "?q=FIN-1"
	r.shows(bto, here, "Falling Ledger", "7.5", "4.5", "−3", "Nothing planned")

	// The tabs count what the confirmed scores say.
	const twice = `WITH n AS (SELECT r.school_id, c.score, row_number() OVER (PARTITION BY r.school_id ORDER BY r.date_of_ssa DESC, r.id DESC) k FROM ssa_record r JOIN ssa_score c ON c.ssa_record_id = r.id JOIN school s ON s.id = r.school_id
 WHERE c.intervention = 'financial_health' AND r.verification_status = 'confirmed' AND r.deleted_at IS NULL AND s.deleted_at IS NULL) SELECT count(*)::text FROM n a LEFT JOIN n b ON b.school_id = a.school_id AND b.k = 2 WHERE a.k = 1 AND `
	for tab, rule := range map[string]string{"Falling": "b.score - a.score >= 1", "Weak": "a.score <= 5.5", "Rising": "a.score - b.score >= 1", "All assessed": "TRUE"} {
		if got, want := r.tab(bto, finances, tab), r.one(twice+rule); got != want {
			t.Errorf("%q has %s schools, the scores say %s", tab, got, want)
		}
	}

	ask := r.link(bto, here, "/business-transformation/ask", school)
	r.declined(r.press("cceo", ask, "", map[string]string{"words": "x", "due": day(9)}))
	r.kept(r.fills(bto, ask, nil), "about 1 school")
	r.declined(r.press(bto, ask, "", map[string]string{"words": "x", "due": day(9)}))
	r.shows("cceo", "/extra-work", "Help with school finances: Falling Ledger")
	r.shows(bto, here, "Asked ")
	r.shows("cceo", here, "Plan training")
	r.lacks("cceo", here, `/business-transformation/ask`)

	// The training is planned, then held, in the plan everybody uses.
	training := r.one(`SELECT id FROM activity_catalogue_item WHERE display_name = 'Financial Health Training' LIMIT 1`)
	r.put(`INSERT INTO activity SELECT (jsonb_populate_record(a, jsonb_build_object('id', '` + visit + `', 'status', 'scheduled', 'planned_date', CURRENT_DATE + 5, 'actual_delivery_date', NULL, 'responsible_staff_id', '` + r.staffOf("cceo") + `', 'school_id', '` + school + `', 'catalogue_item_id', '` + training + `', 'deleted_at', NULL, 'attended_school_ids', '{}'::text[]))).*
FROM activity a WHERE a.deleted_at IS NULL AND a.activity_type = 'school_visit' ORDER BY a.id LIMIT 1`)
	r.shows(bto, here, "Training or visit planned for")
	r.put(`UPDATE activity SET status = 'completed', planned_date = CURRENT_DATE - 20, actual_delivery_date = CURRENT_DATE - 20 WHERE id = '` + visit + `'`)
	r.shows(bto, here, "The next assessment shows the result")
	assess(3, "2026", -1, "6.5")
	r.shows(bto, here+"&show=rising", "Falling Ledger", "+2", "and the last assessment is better")
	r.lacks(bto, here+"&show=falling", "Falling Ledger")
}

// A loan for technology shows the training behind it, or that it is missing.
func TestATechnologyLoanShowsItsTraining(t *testing.T) {
	r := asPeople(t)
	clearWebLoans(t)
	clearAsks(t)
	const visit = "it-tech-training"
	clear(t, `DELETE FROM activity WHERE id = '`+visit+`'`)
	school := r.newSchool("cceo", "TEC-1", "Tablet Hill Primary School")
	values := map[string]string{"school": school, "learners": "300", "reference": "WEB-9", "amount": "8,000,000", "paid_on": day(-90), "purpose": r.one(`SELECT id FROM bt_loan_purpose WHERE is_edtech AND active ORDER BY code LIMIT 1`),
		"count": "4", "payments": "4", "frequency": "termly", "first_payment": day(30), "method": "none"}
	r.kept(r.fills("mfi-admin", "/loans/add", values), "4 payments")
	here := "/loans/" + r.newest("bt_mfi_loan", `external_loan_reference = 'WEB-9'`)
	r.shows(bto, here, "Training is missing", "No EdTech training has been held")
	r.shows("cceo", here, "Plan a training")
	ask := r.link(bto, here, "/business-transformation/ask", "about=edtech")
	r.declined(r.press("mfi-admin", ask, "", map[string]string{"words": "x", "due": day(9)}))
	r.kept(r.fills(bto, ask, nil), "about 1 school")
	r.shows(bto, here, "was asked to plan one by")
	r.lacks(bto, here, "about=edtech")

	item := r.one(`SELECT id FROM activity_catalogue_item WHERE training_category = 'EdTech' ORDER BY display_name LIMIT 1`)
	r.put(`INSERT INTO activity SELECT (jsonb_populate_record(a, jsonb_build_object('id', '` + visit + `', 'status', 'scheduled', 'planned_date', CURRENT_DATE + 5, 'actual_delivery_date', NULL, 'responsible_staff_id', '` + r.staffOf("cceo") + `', 'school_id', '` + school + `', 'catalogue_item_id', '` + item + `', 'deleted_at', NULL, 'teachers_attended', NULL, 'attended_school_ids', '{}'::text[], 'ia_verification_status', 'pending'))).*
FROM activity a WHERE a.deleted_at IS NULL AND a.activity_type = 'school_visit' ORDER BY a.id LIMIT 1`)
	r.shows(bto, here, "One is planned for", "Planned")
	r.put(`UPDATE activity SET status = 'completed', planned_date = CURRENT_DATE - 3, actual_delivery_date = CURRENT_DATE - 3, teachers_attended = 13 WHERE id = '` + visit + `'`)
	r.shows(bto, here, "1 training held, 13 teacher places")
	r.lacks(bto, here, "Training is missing")
	// Training from before the money came says nothing about what it bought.
	r.put(`UPDATE activity SET planned_date = CURRENT_DATE - 200, actual_delivery_date = CURRENT_DATE - 200 WHERE id = '` + visit + `'`)
	r.shows(bto, here, "Training is missing")
	// A loan for something else says nothing about training.
	values["reference"], values["count"] = "WEB-10", "1"
	values["purpose"] = r.one(`SELECT id FROM bt_loan_purpose WHERE NOT is_edtech AND active ORDER BY code LIMIT 1`)
	values["paid_on"] = day(-80)
	r.kept(r.fills("mfi-admin", "/loans/add", values), "4 payments")
	r.lacks(bto, "/loans/"+r.newest("bt_mfi_loan", `external_loan_reference = 'WEB-10'`), "EdTech training", "Ask for training")
}

// The quarter's report is written from the records; the officer adds words
// and sends it; the Regional Vice President opens it from the notice.
func TestTheQuarterIsReportedToTheVicePresident(t *testing.T) {
	r := asPeople(t)
	clear(t, `DELETE FROM org_structure.lending_report`, `DELETE FROM notification WHERE source_event_type = 'bt.lending_report.sent'`)
	for _, who := range []string{"cceo", "pl1", "mfi-admin", "hr", "accountant", "ia"} {
		if _, err := r.get(who, quarterly); err == nil {
			t.Errorf("%s reads the quarterly report", who)
		}
	}
	page, err := r.get(bto, quarterly)
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{}
	for _, piece := range strings.Split(page, `"value":"`)[1:] {
		if v, _, _ := strings.Cut(piece, `"`); len(v) == 7 && v[4:6] == "-Q" && !strings.Contains(strings.Join(keys, " "), v) {
			keys = append(keys, v)
		}
	}
	if len(keys) != 5 {
		t.Fatalf("the quarters to choose are %v", keys)
	}
	// Every quarter against a count made another way.
	for _, k := range keys {
		var fy, n int
		if _, err := fmt.Sscanf(k, "%d-Q%d", &fy, &n); err != nil {
			t.Fatal(err)
		}
		from := time.Date(fy-1, time.October, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 3*(n-1), 0)
		between := func(column string) string {
			return column + ` >= '` + from.Format(time.DateOnly) + `' AND ` + column + ` < '` + from.AddDate(0, 3, 0).Format(time.DateOnly) + `'`
		}
		body, err := r.get(bto, quarterly+"?quarter="+k)
		if err != nil {
			t.Fatal(err)
		}
		paid := ` FROM bt_loan_disbursement d JOIN bt_mfi_loan l ON l.id = d.loan_id WHERE l.deleted_at IS NULL AND NOT EXISTS (SELECT 1 FROM bt_loan_disbursement_reversal x WHERE x.disbursement_id = d.id) AND ` + between("d.value_date")
		for label, sql := range map[string]string{
			"Loans paid out":   `SELECT count(DISTINCT l.id)::text` + paid,
			"Value paid out":   `SELECT 'UGX ' || trim(to_char(COALESCE(sum(d.amount), 0), '999,999,999,999,990'))` + paid,
			"Schools financed": `SELECT count(DISTINCT l.school_id)::text` + paid,
			"Fell due":         `SELECT 'UGX ' || trim(to_char(COALESCE(sum(i.principal_due + i.interest_due + i.fee_due), 0), '999,999,999,999,990')) FROM bt_loan_repayment_installment i JOIN bt_mfi_loan l ON l.id = i.loan_id WHERE l.deleted_at IS NULL AND i.schedule_version = (SELECT max(schedule_version) FROM bt_loan_repayment_installment x WHERE x.loan_id = i.loan_id) AND i.due_date <= CURRENT_DATE AND ` + between("i.due_date"),
		} {
			want := r.one(sql)
			if got := rowOf(body, label); got != want {
				t.Errorf("%s: %q is %q, the records say %q", k, label, got, want)
			}
		}
	}
	at := "?quarter=" + keys[1]
	r.refused(r.press(bto, quarterly+"/send"+at, "", nil), "Write the summary first")
	for _, who := range []string{"rvp", "cd", "cceo", "mfi-admin"} {
		r.declined(r.press(who, quarterly+"/write"+at, "", map[string]string{"words": "x"}))
		r.declined(r.press(who, quarterly+"/send"+at, "", nil))
	}
	r.kept(r.fills(bto, r.link(bto, quarterly+at, quarterly+"/write"), map[string]string{"words": "Two lenders slowed down after the floods."}), "Saved")
	r.lacks("rvp", quarterly, "Two lenders slowed") // Another quarter is not this one.
	r.kept(r.fills(bto, r.link(bto, quarterly+at, quarterly+"/send"), nil), "Sent to the Regional Vice President")
	r.told("rvp", "bt.lending_report.sent", keys[1], 1)
	r.shows("rvp", quarterly+at, "Two lenders slowed down after the floods.", "sent to the Regional Vice President")
	r.lacks("rvp", quarterly+at, quarterly+"/write", quarterly+"/send")
	r.shows("cd", quarterly+at, "Two lenders slowed")
	status, rows, _ := r.file("rvp", quarterly+"/export"+at)
	if status != http.StatusOK || !strings.Contains(fmt.Sprint(rows), "Two lenders slowed") {
		t.Errorf("the file: %d %v", status, rows)
	}
	if status, _, _ := r.file("mfi-admin", quarterly+"/export"+at); status == http.StatusOK {
		t.Error("a lender downloads the country's report")
	}
}

// rowOf is the figure beside a label in a page's tables.
func rowOf(page, label string) string {
	var in struct {
		Blocks []struct {
			Table struct {
				Rows []struct {
					Cells []struct{ Text string } `json:"cells"`
				} `json:"rows"`
			} `json:"table"`
		} `json:"blocks"`
	}
	_ = json.Unmarshal([]byte(page), &in)
	for _, b := range in.Blocks {
		for _, row := range b.Table.Rows {
			if len(row.Cells) > 1 && row.Cells[0].Text == label {
				return row.Cells[1].Text
			}
		}
	}
	return "(none)"
}

// Countries that keep their loans in their own copies are read together:
// each in its own money, a silent one named and never counted as zero.
func TestLoansOfSeveralCountriesAreReadTogether(t *testing.T) {
	r, _ := startProgram(t)
	address, store, shut := aFrontDoor(t)
	for _, n := range neighbours {
		if r.text(`SELECT count(*)::text FROM country_registry.country WHERE code = $1`, n.code) == "0" {
			r.exec(`INSERT INTO country_registry.country (id, code, name, created_by, updated_by) VALUES (gen_random_uuid(), $1, $2, $3, $3)`, n.code, n.name, r.ids["admin"])
			t.Cleanup(func() { r.exec(`DELETE FROM country_registry.country WHERE code = $1`, n.code) })
		}
		if n.code != "MW" { // Malawi stays outside this region.
			r.exec(`INSERT INTO org_structure.region_country (region_id, country_id, starts_on, added_by, added_at) SELECT $1::uuid, id, current_date, $2, now() FROM country_registry.country WHERE code = $3`, r.region, r.ids["admin"], n.code)
			t.Cleanup(func() {
				r.exec(`DELETE FROM org_structure.region_country WHERE region_id = $1::uuid AND country_id = (SELECT id FROM country_registry.country WHERE code = $2)`, r.region, n.code)
			})
		}
	}
	logger := slog.New(slog.DiscardHandler)
	loans := loanpages.NewService(gateway, time.Now)
	mine, err := loans.CountryFigures(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(mine); strings.Contains(string(raw), "School") && strings.Contains(string(raw), "Primary") {
		t.Errorf("what is sent names a school: %s", raw)
	}
	money := map[string]string{"KE": "KES", "RW": "RWF", "MW": "MWK"}
	send := func(code string, l frontdoor.Lending) {
		t.Helper()
		l.Year.FY = mine.Year.FY
		for _, q := range mine.Quarters {
			l.Quarters = append(l.Quarters, frontdoor.LendingPeriod{FY: q.FY, Quarter: q.Quarter, Loans: l.Loans, Value: l.PaidOut, Schools: l.Schools, Due: 200, Collected: 150, Left: l.Left, LongLate: l.Left / 4})
		}
		if err := store.SetTotal(r.ctx, code, time.Now(), frontdoor.Figures{FY: mine.Year.FY, Currency: money[code], Lending: &l}); err != nil {
			t.Fatal(err)
		}
	}
	send("KE", frontdoor.Lending{Loans: 41, Schools: 37, Active: 35, PaidOut: 900_000_000, Left: 400_000_000, Overdue: 7_000_000, LongLate: 3, LongLateOverdue: 5_000_000, DueSoFar: 1000, PaidOfDue: 870, FinanceFalling: 6, Outstanding: 4})
	send("RW", frontdoor.Lending{})
	send("MW", frontdoor.Lending{Loans: 98765, Schools: 98765, Active: 98765})
	// Tanzania's copy is an older one that sends no loans.
	if err := store.SetTotal(r.ctx, "TZ", time.Now(), frontdoor.Figures{FY: "2027", Schools: 5}); err != nil {
		t.Fatal(err)
	}
	link := doorlink.New(config.Door{URL: address, Key: copyKey("UG")}, gateway, logger).WithLending(loans.CountryFigures)
	if err := link.SendTotals(r.ctx); err != nil {
		t.Fatal(err)
	}
	loans.Others = link
	all, err := link.Totals(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range all {
		if x.Code == "UG" && (x.Figures == nil || x.Figures.Lending == nil || x.Figures.Lending.Loans != mine.Loans || x.Figures.Lending.Left != mine.Left || len(x.Figures.Lending.Quarters) != len(mine.Quarters)) {
			t.Errorf("Uganda sent %+v, not %+v", x.Figures, mine)
		}
	}
	region := regional.NewService(gateway, time.Now)
	region.LoansAbroad = loans.Abroad
	region.Elsewhere = func(code string) bool { return code != "UG" }
	r.ids["bto"] = r.text(`SELECT id FROM "user" WHERE email = 'business-transformation@edify.org'`)
	page := func(who, path, query string) string {
		t.Helper()
		q, _ := url.ParseQuery(query)
		p := auth.Principal{Account: auth.Account{UserID: r.ids[who], ActiveRole: r.text(`SELECT active_role FROM "user" WHERE id = $1`, r.ids[who])}}
		out, _, err := loans.Build(r.ctx, p, path, q)
		if strings.HasPrefix(path, "/regional/") {
			out, _, err = region.Build(r.ctx, p, path, q)
		}
		if err != nil {
			t.Fatalf("%s?%s as %s: %v", path, query, who, err)
		}
		raw, _ := protojson.Marshal(out)
		return string(raw)
	}
	has := func(what, got string, words ...string) {
		t.Helper()
		for _, w := range words {
			if !strings.Contains(got, w) {
				t.Errorf("%s does not show %q", what, w)
			}
		}
	}
	never := func(what, got string, words ...string) {
		t.Helper()
		for _, w := range words {
			if strings.Contains(got, w) {
				t.Errorf("%s shows %q", what, w)
			}
		}
	}
	home := page("bto", "/business-transformation/overview", "")
	has("Home", home, "By country", "Kenya", "KES 900M", "KES 7M", "87%", "RWF 0", "Kenya: 3 loans are more than 30 days late", "KES 5M", "Not in the totals: Ethiopia, Tanzania.", "Not sent yet")
	never("Home", home, "Malawi", "98,765", "98765")
	last := mine.Quarters[1]
	key := last.FY + "-" + last.Quarter
	for _, who := range []string{"bto", "rvp"} {
		report := page(who, quarterly, "quarter="+key)
		has("the report of "+who, report, "Kenya: 41 loans of KES 900M in all went to 37 schools", "75% of the KES 200 that fell due was paid", "Rwanda: no loan was paid out", "Ethiopia: no figures for this quarter", "Kenya: financial health is falling at 6 schools", "Not in the totals: Ethiopia, Tanzania.")
		never("the report of "+who, report, "Malawi", "98,765")
		if got, want := rowOf(report, "All countries"), fmt.Sprint(last.Loans+41); got != want {
			t.Errorf("the region's loans of the quarter are %s, want %s", got, want)
		}
	}
	has("Kenya's report", page("rvp", quarterly, "quarter="+key+"&country=KE"), "KES 900,000,000")
	never("Kenya's report", page("rvp", quarterly, "quarter="+key+"&country=KE"), "By lender in", "Rwanda:")
	// A Country Director reads their own country.
	never("the director's report", page("cd", quarterly, "quarter="+key), "Kenya", "Rwanda")
	has("the regional page", page("rvp", "/regional/business-transformation", ""), "Kenya", "KES", "Not in these totals: ")

	shut()
	time.Sleep(5100 * time.Millisecond)
	has("Home with the door away", page("bto", "/business-transformation/overview", ""), "KES 900M")
	loans.Others = doorlink.New(config.Door{URL: address, Key: copyKey("UG")}, gateway, logger)
	alone := page("bto", "/business-transformation/overview", "")
	has("a new copy with the door away", alone, "Cannot be reached just now")
	never("a new copy with the door away", alone, "KES 0")
}

// An account of a lender's sees nothing until Business Transformation joins
// it to its lender, and nothing again once it is taken off.
func TestALendersPeopleAreJoinedAndTakenOff(t *testing.T) {
	r := asPeople(t)
	const who = "mfi-officer"
	id := userIDOf(t, who+"@edify.org")
	lender := r.one(`SELECT mfi_id FROM bt_mfi_membership WHERE user_id = '` + id + `' AND active`)
	before := r.one(`SELECT role || '|' || officer_reference FROM bt_mfi_membership WHERE user_id = '` + id + `'`)
	role, number, _ := strings.Cut(before, "|")
	clear(t, `UPDATE bt_mfi_membership SET active = TRUE, role = '`+role+`', officer_reference = '`+number+`' WHERE user_id = '`+id+`'`)
	at := "/loans/lenders/" + lender
	r.shows(bto, at, "People who sign in for this lender", who+"@edify.org")
	r.lacks("mfi-admin", at, "People who sign in for this lender")
	for _, other := range []string{"cd", "mfi-admin", "cceo", "admin"} {
		r.declined(r.press(other, at+"/people/"+id+"/remove", "", nil))
		r.declined(r.press(other, at+"/people/add", "", map[string]string{"person": id}))
	}
	r.refused(r.press(bto, at+"/people/add", "", map[string]string{"person": id}), "already works for a lender")
	r.refused(r.press(bto, at+"/people/add", "", map[string]string{"person": userIDOf(t, "cceo@edify.org")}), "Choose the person")
	r.kept(r.press(bto, at+"/people/"+id+"/remove", "", nil), "no longer sees")
	r.shows(who, "/loans", "No loan")
	r.declined(r.press(who, "/loans/add", "", map[string]string{"reference": "X"}))
	r.kept(r.fills(bto, at+"/people/add", map[string]string{"person": id, "officer": number}), "can now sign in for")
	r.is(`SELECT role || '|' || officer_reference FROM bt_mfi_membership WHERE active AND user_id = '`+id+`'`, before)
}
