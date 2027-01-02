//go:build integration

package countryhost

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// twelve, with Uganda, are the countries whose places are ready to use.
var twelve = append(slices.Clone(six),
	sample{"BI", "Burundi", "BIF", "Africa/Bujumbura", "257", "admin@bi.test", map[string]float64{"minLat": -4.5, "maxLat": -2.3, "minLng": 28.9, "maxLng": 30.9},
		"Province,District,Sector,Cell\nBuhumuza,Butaganzwa,Bisinde,Bugarama\nBujumbura,Bubanza,Bubanza,Gitanga\n"},
	sample{"SS", "South Sudan", "SSP", "Africa/Juba", "211", "admin@ss.test", map[string]float64{"minLat": 3.4, "maxLat": 12.3, "minLng": 23.4, "maxLng": 36},
		"Province,District,Sector,Cell\nCentral Equatoria,Juba,Rejaf,Gumbo\nAbyei,Abyei,Alal,Achak\n"},
	sample{"SO", "Somalia", "SOS", "Africa/Mogadishu", "252", "admin@so.test", map[string]float64{"minLat": -1.8, "maxLat": 12, "minLng": 40.9, "maxLng": 51.5},
		"Province,District\nAwdal,Borama\nBakool,Rab Dhuure\n"},
	sample{"CD", "DR Congo", "CDF", "Africa/Kinshasa", "243", "admin@cd.test", map[string]float64{"minLat": -13.5, "maxLat": 5.4, "minLng": 12.1, "maxLng": 31.4},
		"Province,District\nBas-Uele,Aketi\nEquateur,Bikoro\n"},
	sample{"DJ", "Djibouti", "DJF", "Africa/Djibouti", "253", "admin@dj.test", map[string]float64{"minLat": 10.9, "maxLat": 12.8, "minLng": 41.7, "maxLng": 43.5},
		"Province,District\nAli Sabieh,Ali Addeh\nArta,Damarjog\n"},
	sample{"ER", "Eritrea", "ERN", "Africa/Asmara", "291", "admin@er.test", map[string]float64{"minLat": 12.3, "maxLat": 18.1, "minLng": 36.4, "maxLng": 43.2},
		"Province,District\nAnseba,Asmat\nDebub,Adi Keyh\n"})

const (
	papersPage  = "/business-transformation/government-requirements"
	moneyPage   = "/business-transformation/business-accounting-finance"
	quarterPage = "/business-transformation/quarterly-report"
	loansHome   = "/business-transformation/overview"
)

// form opens a form, changes the named fields and saves what it then holds,
// as the app does.
func (a at) form(who, path string, changed map[string]string) string {
	a.w.t.Helper()
	r := a.w.ask(a.code, a.tokens[who], http.MethodPost, "/edify.screens.v1.PageDrawerService/GetDrawer", map[string]any{"path": path})
	var in struct {
		Drawer struct {
			Items []struct {
				Field struct{ Name, Value string } `json:"field"`
			} `json:"items"`
		} `json:"drawer"`
	}
	r.into(a.w.t, &in)
	if r.status != 200 {
		a.w.t.Fatalf("%s: opening %s as %s: %d %.300s", a.code, path, who, r.status, r.body)
	}
	values := map[string]string{}
	for _, i := range in.Drawer.Items {
		if i.Field.Name != "" && i.Field.Value != "" {
			values[i.Field.Name] = i.Field.Value
		}
	}
	for k, v := range changed {
		values[k] = v
	}
	return a.save(who, path, values)
}

// lends takes a country from no lender to loans, late and paid, with the
// support beside them, each step by the person whose job it is.
func (a at) lends(s sample, size int64) {
	t := a.w.t
	t.Helper()
	district := a.sql(`SELECT id FROM district ORDER BY name LIMIT 1`)
	mail := func(who string) string { return who + "@" + strings.ToLower(a.code) + ".test" }
	account := func(who string) string { return a.sql(`SELECT id FROM "user" WHERE email = $1`, mail(who)) }
	for _, p := range [][3]string{{"officer", "Field Officer", "CCEO"}, {"director", "Country Director", "CountryDirector"}, {"checker", "Impact Checker", "ImpactAssessment"},
		{"bto", "Loans Officer", "BusinessTransformationOfficer"}, {"lender", "Bank Manager", "MfiPartnerAdmin"}} {
		a.hire(p[0], p[1], p[2], district)
	}
	owner := a.sql(`SELECT s.id FROM staff_profile s JOIN "user" u ON u.id = s.user_id WHERE u.email = $1`, mail("officer"))
	schools := []string{}
	for n, name := range []string{"Hope Hill School", "Riverbank Academy"} {
		code := fmt.Sprintf("%s-%03d", a.code, n+1)
		a.save("admin", "/schools/create-drawer", map[string]string{"school_id": code, "salesforce_account_id": fmt.Sprintf("0011a0000%sHOPE%02d", a.code, n), "name": name,
			"district_id": district, "account_owner_id": owner, "school_type": "client", "enrollment": "240"})
		schools = append(schools, a.sql(`SELECT id FROM school WHERE school_id = $1`, code))
	}

	// A lender, and the person who signs in for it.
	a.form("director", "/partners/create", map[string]string{"name": s.name + " School Bank", "partner_role": "loan", "contact_person": "Bank Manager", "email": "bank@" + strings.ToLower(a.code) + ".test"})
	bank := a.sql(`SELECT id FROM bt_mfi_organization`)
	a.is("the lender's country", a.code, `SELECT country_code FROM bt_mfi_organization WHERE id = $1`, bank)
	if text := a.page("lender", "/loans"); strings.Contains(text, "Hope Hill") {
		t.Errorf("%s: an account of no lender reads loans", a.code)
	}
	a.form("bto", "/loans/lenders/"+bank+"/people/add", map[string]string{"person": account("lender")})
	a.shows("bto", "/loans/lenders/"+bank, "Bank Manager", "Administrator", s.currency)

	// Two loans in the country's own money: one falls behind, one is for
	// technology and is paid.
	day := func(n int) string { return time.Now().UTC().AddDate(0, 0, n).Format(time.DateOnly) }
	purpose := func(tech string) string {
		return a.sql(`SELECT id FROM bt_loan_purpose WHERE active AND is_edtech = ` + tech + ` ORDER BY code LIMIT 1`)
	}
	add := func(ref, school, purpose string, amount int64, paid, first, times int) string {
		a.form("lender", "/loans/add", map[string]string{"school": school, "learners": "240", "reference": ref, "amount": fmt.Sprint(amount), "paid_on": day(paid), "purpose": purpose, "count": "2",
			"payments": fmt.Sprint(times), "frequency": "termly", "first_payment": day(first), "method": "none"})
		return a.sql(`SELECT id FROM bt_mfi_loan WHERE external_loan_reference = $1`, ref)
	}
	late := add(a.code+"-L1", schools[0], purpose("false"), 3*size, -140, -45, 3)
	tech := add(a.code+"-L2", schools[1], purpose("true"), 2*size, -60, -5, 2)
	a.form("lender", "/loans/pay?loan="+tech, map[string]string{"loan": tech, "amount": fmt.Sprint(size), "received": day(-6), "reference": a.code + "-R1"})
	a.is("the loans' money", s.currency, `SELECT string_agg(DISTINCT currency, ',') FROM bt_mfi_loan`)
	a.shows("bto", "/loans/"+late, "45 days late", s.currency)
	a.shows("bto", "/loans/"+tech, "Training is missing")
	a.form("bto", "/business-transformation/ask?about=edtech&school="+schools[1], nil)
	a.shows("bto", "/loans/"+tech, "Field Officer was asked to plan one by")

	// What this country's law asks is its own to say; a gap is recorded,
	// confirmed, followed up and closed.
	if text := a.page("bto", papersPage); !strings.Contains(text, "No requirement is listed for this country yet") {
		t.Errorf("%s begins with somebody else's requirements: %.300s", a.code, text)
	}
	a.form("bto", papersPage+"/add", map[string]string{"label": s.name + " school licence", "authority": "Ministry of Education", "months": "12"})
	paper := a.sql(`SELECT id FROM bt_compliance_requirement`)
	a.is("the requirement's country", a.code, `SELECT country_code FROM bt_compliance_requirement`)
	a.shows("bto", papersPage, "Not checked (2)", "Not met (0)")
	for _, school := range schools {
		a.form("officer", papersPage+"/record?school="+school, map[string]string{"is_" + paper: "action_required"})
		a.form("checker", papersPage+"/confirm?school="+school, map[string]string{"decision": "verified"})
	}
	a.form("bto", "/business-transformation/ask?about=requirement&show=owing&requirement="+paper, nil)
	a.is("follow-ups", "1", `SELECT count(DISTINCT task_id)::text FROM org_structure.school_ask WHERE about = 'requirement'`)
	a.form("officer", papersPage+"/record?school="+schools[0], map[string]string{"is_" + paper: "compliant", "until_" + paper: day(300)})
	a.form("checker", papersPage+"/confirm?school="+schools[0], map[string]string{"decision": "verified"})
	a.shows("bto", papersPage+"", "Not met (1)")
	a.is("the follow-up while one school still owes", "in_progress", `SELECT status FROM hr_extra_assignment WHERE id = (SELECT max(task_id) FROM org_structure.school_ask WHERE about = 'requirement')`)

	// Financial health fell at one school.
	for n, score := range []string{"7", "4"} {
		id := fmt.Sprintf("%s-ssa-%d", strings.ToLower(a.code), n)
		a.w.exec(a.database, `INSERT INTO ssa_record (id, created_at, updated_at, date_of_ssa, fy, quarter, verification_status, collector_type, uploaded_by, school_id, environment, source, return_reason)
VALUES ('`+id+`', now(), now(), now() - interval '`+fmt.Sprint(400-n*330)+` days', '`+fmt.Sprint(2025+n)+`', 'Q1', 'confirmed', 'staff', 'test', '`+schools[0]+`', 'production', 'manual_upload', '');
INSERT INTO ssa_score (id, created_at, updated_at, intervention, score, ssa_record_id) VALUES ('`+id+`', now(), now(), 'financial_health', `+score+`, '`+id+`')`)
	}
	a.shows("bto", moneyPage, "Falling (1)", "Hope Hill School")
	a.form("bto", "/business-transformation/ask?about=financial_health&school="+schools[0], nil)
	a.shows("bto", moneyPage, "Asked Field Officer")

	// Nobody reads another country's words here, and the officer no amount.
	money := []string{s.currency, desk(3 * size)}
	for _, path := range []string{"/loans", "/loans/" + late, "/todos", "/extra-work"} {
		for _, word := range money {
			if text := a.page("officer", path); strings.Contains(text, word) {
				t.Errorf("%s: the officer reads %q on %s", a.code, word, path)
			}
		}
	}
	for who, paths := range map[string][]string{
		"bto":     {loansHome, "/loans", "/loans/" + late, "/loans/" + tech, "/loans/lenders", "/loans/lenders/" + bank, papersPage, moneyPage, quarterPage, "/todos", "/business-transformation", "/business-transformation/impact-reports"},
		"lender":  {"/mfi-portal/dashboard", "/loans", "/loans/" + late, "/mfi-portal/reports", "/todos"},
		"officer": {"/loans", "/loans/" + late, papersPage, "/todos"}, "director": {"/loans", "/loans/" + late, "/loans/lenders", papersPage, moneyPage, quarterPage, "/todos"}, "checker": {"/loans", papersPage, "/todos"}} {
		for _, path := range paths {
			text := a.page(who, path)
			for _, word := range []string{"Uganda", "UGX", "Kampala", "+256", "URA", "NSSF"} {
				if strings.Contains(text, word) {
					t.Errorf("%s: %s as %s says %s", a.code, path, who, word)
				}
			}
		}
	}
}

// desk writes 9000000 as 9,000,000.
func desk(n int64) string {
	raw := fmt.Sprint(n)
	for i := len(raw) - 3; i > 0; i -= 3 {
		raw = raw[:i] + "," + raw[i:]
	}
	return raw
}

// Twelve countries, each with its own copy and its own money, lend; and the
// region reads them side by side as each country's own records have them.
func TestLoansInEveryCountry(t *testing.T) {
	w := newWorld(t)
	started := time.Now()
	countries := twelve
	if testing.Short() {
		countries = append(slices.Clone(twelve[:2]), twelve[len(twelve)-1])
	}
	tokens := w.openAll(countries)
	ug := at{w, "UG", w.uganda, map[string]string{"admin": w.boss()}}
	ug.readied()
	others := []at{}
	for i, s := range countries {
		a := at{w, s.code, "edify_country_" + strings.ToLower(s.code), map[string]string{"admin": tokens[s.code]}}
		others = append(others, a)
		a.lends(s, int64(i+2)*1_100_000)
	}
	t.Logf("%d countries made and lending after %s", len(countries), time.Since(started).Round(time.Second))

	home := []string{ug.home()}
	for _, a := range others {
		ug.soon(a.code+" is known", "1", `SELECT count(*)::text FROM country_registry.country WHERE code = $1`, a.code)
		home = append(home, ug.sql(`SELECT id::text FROM country_registry.country WHERE code = $1`, a.code))
	}
	region := ug.region(home...)
	ug.hire("bto", "Regional Loans", "BusinessTransformationOfficer", "ugdistrict")
	ug.hire("rvp", "Vice President", "RegionalVicePresident", "ugdistrict")
	ug.save("admin", structurePage+"/appoint", map[string]string{"region_id": region, "position": "rvp", "person": ug.sql(`SELECT id FROM "user" WHERE name = 'Vice President'`), "kind": "substantive", "starts_on": time.Now().In(kampala(t)).Format(time.DateOnly)})

	// A copy sends its totals as it starts.
	w.stopHost()
	w.startHost()

	// What arrives is what each country's own records add up to.
	type figures struct {
		Loans, Schools, Active, PaidOut, Left, Overdue, LongLate, FinanceFalling, Partners int64
		Outstanding                                                                        int64 `json:"requirementsOutstanding"`
	}
	truth := func(database string) figures {
		var f figures
		raw := w.sql(database, `SELECT json_build_object('Loans', (SELECT count(*) FROM bt_mfi_loan WHERE deleted_at IS NULL), 'Schools', (SELECT count(DISTINCT school_id) FROM bt_mfi_loan WHERE deleted_at IS NULL),
 'Active', (SELECT count(*) FROM bt_mfi_loan WHERE status IN ('active', 'disbursed')), 'PaidOut', (SELECT COALESCE(sum(amount), 0)::bigint FROM bt_loan_disbursement),
 'Left', ((SELECT COALESCE(sum(amount), 0) FROM bt_loan_disbursement) - (SELECT COALESCE(sum(amount), 0) FROM bt_repayment_allocation WHERE component = 'principal'))::bigint,
 'Overdue', (SELECT COALESCE(sum(i.principal_due + i.interest_due + i.fee_due - COALESCE((SELECT sum(a.amount) FROM bt_repayment_allocation a WHERE a.installment_id = i.id), 0)), 0)::bigint FROM bt_loan_repayment_installment i WHERE i.due_date < CURRENT_DATE),
 'LongLate', (SELECT count(DISTINCT loan_id) FROM bt_loan_repayment_installment i WHERE i.due_date < CURRENT_DATE - 30 AND NOT EXISTS (SELECT 1 FROM bt_repayment_allocation a WHERE a.installment_id = i.id)),
 'FinanceFalling', (SELECT count(*) / 2 FROM ssa_score), 'requirementsOutstanding', (SELECT count(*) FROM bt_school_compliance_assessment WHERE status = 'action_required' AND ia_status = 'verified'), 'Partners', (SELECT count(*) FROM bt_mfi_organization))::text`)
		if err := json.Unmarshal([]byte(raw), &f); err != nil {
			t.Fatalf("%v: %s", err, raw)
		}
		return f
	}
	want := map[string]figures{"UG": truth(w.uganda)}
	for _, a := range others {
		want[a.code] = truth(a.database)
	}
	if want["RW"].Loans != 2 || want["RW"].LongLate != 1 || want["RW"].Outstanding != 1 || want["RW"].FinanceFalling != 1 {
		t.Fatalf("Rwanda's own records hold %+v", want["RW"])
	}
	wrong := ""
	defer func() {
		if wrong != "" {
			t.Log(wrong)
		}
	}()
	w.eventually("every country's loans arrive", func() bool {
		r := w.ask("UG", w.boss(), http.MethodGet, "/api/v1/country-totals", nil)
		var in struct {
			Countries []struct {
				Code    string
				Figures *struct {
					Currency string
					Lending  *figures
				}
			}
		}
		if r.status != 200 || json.Unmarshal(r.body, &in) != nil {
			t.Fatalf("totals: %d %.300s", r.status, r.body)
		}
		for _, words := range []string{" School", " Academy", "Bank", "@"} {
			if strings.Contains(string(r.body), words) {
				t.Fatalf("what the countries send names somebody (%q): %.600s", words, r.body)
			}
		}
		right := 0
		wrong = ""
		for _, c := range in.Countries {
			var sent figures
			if c.Figures != nil && c.Figures.Lending != nil {
				sent = *c.Figures.Lending
			}
			if c.Figures == nil || c.Figures.Lending == nil || sent != want[c.Code] {
				wrong += fmt.Sprintf("%s sent %+v, its records say %+v\n", c.Code, sent, want[c.Code])
				continue
			}
			right++
		}
		return right == len(want)
	})

	// The regional officer's Home, and the Vice President's report.
	board := ug.page("bto", loansHome)
	report := ug.page("rvp", quarterPage)
	oversight := ug.page("rvp", "/regional/business-transformation")
	var active, schools int64
	for i, s := range countries {
		f := want[s.code]
		active, schools = active+f.Active, schools+f.Schools
		for what, text := range map[string]string{"Home": board, "the quarterly report": report, "the regional page": oversight} {
			if !strings.Contains(text, s.name) {
				t.Errorf("%s leaves out %s", what, s.name)
			}
		}
		size := int64(i+2) * 1_100_000
		if f.PaidOut != 5*size || f.Left != 4*size || f.Overdue != size {
			t.Errorf("%s's records hold %+v, not what was typed (%d)", s.name, f, size)
		}
		cash := func(n int64) string { return fmt.Sprintf(`"%s %s"`, s.currency, short(n)) }
		for _, n := range []int64{f.PaidOut, f.Left, f.Overdue} {
			if !strings.Contains(strings.ReplaceAll(board, `": "`, `":"`), cash(n)) {
				t.Errorf("Home does not show %s's %s", s.name, cash(n))
			}
		}
		if !strings.Contains(board, s.name+": 1 loan is more than 30 days late") {
			t.Errorf("Home does not say that %s has a loan long late", s.name)
		}
	}
	for what, text := range map[string]string{"Home": board, "the quarterly report": report, "the regional page": oversight} {
		if strings.Contains(text, "Not sent yet") || strings.Contains(text, "Cannot be reached") || strings.Contains(text, "Not on Edify yet") {
			t.Errorf("%s misses a country that sent its figures", what)
		}
	}
	if row := cells(board, "All countries"); len(row) < 3 || row[1] != fmt.Sprint(schools) || row[2] != fmt.Sprint(active) || slices.ContainsFunc(row[3:7], func(c string) bool { return c != "—" }) {
		t.Errorf("all countries together are %v, want %d schools, %d active loans and no money", row, schools, active)
	}
	ug.form("bto", quarterPage+"/write", map[string]string{"words": "Every country lent this quarter."})
	ug.form("bto", quarterPage+"/send", nil)
	ug.shows("rvp", quarterPage, "Every country lent this quarter.")
	kenya := string(w.ask("UG", ug.tokens["rvp"], http.MethodPost, "/edify.screens.v1.PageScreenService/GetPage", map[string]any{"path": quarterPage, "query": map[string]string{"country": "KE"}, "desktop": true}).body)
	if !strings.Contains(kenya, "KES") || strings.Contains(kenya, "RWF") {
		t.Error("Kenya's report is not Kenya's alone")
	}

	// A country's own people see their own country only.
	for _, a := range others {
		w.eventually(a.code+"'s copy answers again", func() bool { return w.get(a.code, "/readyz").status == 200 })
	}
	for i, a := range others {
		next := countries[(i+1)%len(countries)]
		for _, path := range []string{quarterPage, "/loans", papersPage} {
			if text := a.page("director", path); strings.Contains(text, next.currency+" ") || strings.Contains(text, next.name) {
				t.Errorf("%s's director reads about %s on %s", a.code, next.name, path)
			}
		}
		loan := w.sql(others[(i+1)%len(others)].database, `SELECT id FROM bt_mfi_loan LIMIT 1`)
		if r := w.ask(next.code, a.tokens["lender"], http.MethodPost, "/edify.screens.v1.PageScreenService/GetPage", map[string]any{"path": "/loans/" + loan}); r.status != http.StatusUnauthorized {
			t.Errorf("%s's lender opens %s's loan: %d", a.code, next.name, r.status)
		}
	}
	t.Logf("all of it took %s", time.Since(started).Round(time.Second))
	if os.Getenv("EDIFY_TEST_KEEP") != "" {
		w.keep(ug, others)
	}
}

// keep leaves the countries running for somebody to look at.
func (w *world) keep(ug at, others []at) {
	fmt.Printf("door %s\npassword %s\nuganda %v\nkenya %v\n", w.door, goodSecret, ug.tokens, others[1].tokens)
	for {
		if _, err := os.Stat("/tmp/stop-world"); err == nil {
			return
		}
		time.Sleep(time.Second)
	}
}

func short(n int64) string {
	m := float64(n) / 1e6
	if m == float64(int64(m)) {
		return fmt.Sprintf("%dM", int64(m))
	}
	return fmt.Sprintf("%.1fM", m)
}

// cells is the row of a page's tables that begins with a label.
func cells(page, label string) []string {
	var found []string
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, y := range x {
				walk(y)
			}
		case map[string]any:
			if row, ok := x["cells"].([]any); ok && found == nil {
				out := []string{}
				for _, c := range row {
					text, _ := c.(map[string]any)["text"].(string)
					out = append(out, text)
				}
				if len(out) > 0 && out[0] == label {
					found = out
				}
			}
			for _, y := range x {
				walk(y)
			}
		}
	}
	var in any
	_ = json.Unmarshal([]byte(page), &in)
	walk(in)
	return found
}
