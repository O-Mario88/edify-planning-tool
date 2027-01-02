//go:build integration

package countryhost

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// six is the countries the programme plans for, Uganda's own copy with the
// other five added from the app.
var six = append(slices.Clone(samples[:2]), sample{"ET", "Ethiopia", "ETB", "Africa/Addis_Ababa", "251", "admin@et.test",
	map[string]float64{"minLat": 3.4, "maxLat": 14.9, "minLng": 32.9, "maxLng": 48},
	"Province,District,Sector,Cell\nOromia,Arsi,Tiyo,Kebele 1\nAmhara,North Gondar,Debark,Kebele 2\n"},
	sample{"TZ", "Tanzania", "TZS", "Africa/Dar_es_Salaam", "255", "admin@tz.test",
		map[string]float64{"minLat": -11.8, "maxLat": -0.9, "minLng": 29.3, "maxLng": 40.5},
		"Province,District,Sector,Cell\nArusha,Meru,Usa River,Magadirisho\nDodoma,Bahi,Bahi,Bahi Sokoni\n"},
	sample{"MW", "Malawi", "MWK", "Africa/Blantyre", "265", "admin@mw.test",
		map[string]float64{"minLat": -17.2, "maxLat": -9.3, "minLng": 32.6, "maxLng": 36},
		"Province,District,Sector,Cell\nSouthern,Blantyre,Kapeni,Chileka\nNorthern,Mzimba,Mtwalo,Ekwendeni\n"})

// same is the record id every country's planted records carry: two databases
// may well give two records one id.
const same = "cksamerecordineverycountry"

// marks is the word only one country's records carry.
func marks(code string) string { return "Only" + code + "Record" }

// plant files a record of each kind under one id in every country, each
// named by its country.
func (w *world) plant(database, code, account string) {
	w.t.Helper()
	row := func(table, values string) {
		w.exec(database, `INSERT INTO `+table+` SELECT (jsonb_populate_record(NULL::`+table+`, (SELECT jsonb_object_agg(column_name,
  CASE WHEN data_type = 'boolean' THEN 'false'::jsonb WHEN data_type IN ('integer', 'bigint', 'double precision', 'numeric') THEN '0'::jsonb
    WHEN data_type LIKE 'timestamp%' THEN to_jsonb(now()) WHEN data_type = 'date' THEN to_jsonb(current_date)
    WHEN data_type IN ('jsonb', 'ARRAY') THEN '[]'::jsonb ELSE '""'::jsonb END)
  FROM information_schema.columns WHERE table_schema = 'public' AND table_name = '`+table+`' AND is_nullable = 'NO') || `+values+`)).*`)
	}
	name := marks(code)
	if w.sql(database, `SELECT id FROM region LIMIT 1`) == "" { // Uganda's copy starts with no places
		w.exec(database, `INSERT INTO region (id, name, country, created_at, updated_at) VALUES ('ugregion', 'Central', 'Uganda', now(), now())`)
		row("district", `jsonb_build_object('id', 'ugdistrict', 'name', 'Mukono', 'region_id', 'ugregion')`)
	}
	where := `'district_id', (SELECT id FROM district ORDER BY id LIMIT 1), 'region_id', (SELECT region_id FROM district ORDER BY id LIMIT 1)`
	row("cluster", `jsonb_build_object('id', '`+same+`', 'name', '`+name+` Cluster', 'cluster_type', 'client', 'status', 'active', `+where+`)`)
	row("school", `jsonb_build_object('id', '`+same+`', 'school_id', 'SAME-1', 'name', '`+name+` School', 'school_type', 'client', 'operational_status', 'active', 'cluster_id', '`+same+`', `+where+`)`)
	row("partner", `jsonb_build_object('id', '`+same+`', 'name', '`+name+` Partner', 'active_status', true, 'partner_role', 'training')`)
	row("notification", `jsonb_build_object('id', '`+same+`', 'title', '`+name+` Notice', 'message', '`+name+` notice', 'status', 'unread', 'priority', 'normal',
  'recipient_id', '`+account+`')`)
}

// files are downloads an administrator may take.
var files = []string{"/api/v1/quick-export?target=/schools&export=csv", "/api/v1/quick-export?target=/clusters&export=csv"}

type probe struct {
	what, path string
	body       map[string]any
	// finds: the country's own administrator sees its mark there.
	finds bool
}

// probes read, search, list, download and change what is under the shared id.
var probes = func() []probe {
	page := func(what, path string, query map[string]string, finds bool) probe {
		return probe{what, "/edify.screens.v1.PageScreenService/GetPage", map[string]any{"path": path, "query": query, "desktop": true}, finds}
	}
	return []probe{
		{"the session", "/edify.identity.v1.IdentityService/GetSession", map[string]any{}, false},
		{"the school", "/edify.screens.v1.SchoolProfileService/GetSchoolProfile", map[string]any{"schoolId": same}, true},
		{"the directory", "/edify.screens.v1.SchoolDirectoryScreenService/GetSchoolDirectory", map[string]any{}, true},
		{"a search for another country's school", "/edify.screens.v1.SchoolDirectoryScreenService/GetSchoolDirectory", map[string]any{"q": "Record"}, true},
		{"the notifications", "/edify.screens.v1.NotificationCenterService/GetNotificationCenter", map[string]any{}, true},
		page("the cluster", "/clusters/"+same, nil, true),
		page("the clusters", "/clusters", nil, true),
		page("the partner", "/partners/"+same, nil, true),
		page("the dashboard", "/dashboard", nil, false),
		page("the map", "/country-map/", nil, false),
		page("the reports", "/reports", nil, false),
		page("the budget", "/budget", nil, false),
		page("the lending", "/business-transformation/overview", nil, false),
		page("the leave", "/leave/approvals", nil, false),
		page("the projects", "/projects", nil, false),
		{"the people", "/edify.identity.v1.AccountAdminService/ListAccounts", map[string]any{}, false},
		{"the messages", "/edify.messaging.v1.MessagingService/ListThreads", map[string]any{}, false},
		{"the menu", "/edify.screens.v1.NavigationService/GetNavigation", map[string]any{}, false},
		{"a change to the school", "/edify.screens.v1.SchoolDrawerService/SaveSchoolDrawer",
			map[string]any{"schoolId": same, "kind": "edit", "values": map[string]string{"name": "Changed From Outside"}}, false},
	}
}()

// Six countries hold records under one and the same id. Each country's own
// people read their own, and every one of the 30 ways across is refused, read
// or write, and shows nothing.
func TestSixCountriesAndTheThirtyWaysAcross(t *testing.T) {
	w := newWorld(t)
	tokens := w.openAll(six)
	tokens["UG"] = w.boss()
	databases := map[string]string{"UG": w.uganda}
	for _, s := range six {
		databases[s.code] = "edify_country_" + strings.ToLower(s.code)
	}
	codes := []string{"UG", "RW", "KE", "ET", "TZ", "MW"}
	if len(tokens) != len(codes) {
		t.Fatalf("%d countries, want %d", len(tokens), len(codes))
	}
	for _, code := range codes {
		w.plant(databases[code], code, w.sql(databases[code], `SELECT id FROM "user" ORDER BY created_at LIMIT 1`))
	}
	// others says which other country's records a text shows.
	others := func(text, own string) (found []string) {
		for _, code := range codes {
			if code != own && strings.Contains(text, marks(code)) {
				found = append(found, code)
			}
		}
		return found
	}
	// Two rounds: the second is answered from whatever the first left in
	// memory, on the same connections.
	for round := 1; round <= 2; round++ {
		for _, p := range probes[:len(probes)-1] {
			for _, code := range codes {
				r := w.ask(code, tokens[code], http.MethodPost, p.path, p.body)
				if r.status != 200 {
					t.Errorf("round %d: %s in %s: %d %.200s", round, p.what, code, r.status, r.body)
				}
				if p.finds && !strings.Contains(string(r.body), marks(code)) {
					t.Errorf("round %d: %s in %s lacks its own record: %.300s", round, p.what, code, r.body)
				}
				if found := others(string(r.body), code); found != nil {
					t.Errorf("round %d: %s in %s shows %v", round, p.what, code, found)
				}
			}
		}
	}

	for _, code := range codes {
		for _, file := range files {
			r := w.ask(code, tokens[code], http.MethodGet, file, nil)
			if r.status != 200 || !strings.Contains(string(r.body), marks(code)) || others(string(r.body), code) != nil {
				t.Errorf("%s in %s: %d %.300s", file, code, r.status, r.body)
			}
		}
	}

	pairs := 0
	for _, from := range codes {
		for _, to := range codes {
			if from == to {
				continue
			}
			pairs++
			for _, p := range probes {
				r := w.ask(to, tokens[from], http.MethodPost, p.path, p.body)
				if r.status != http.StatusUnauthorized || strings.Contains(string(r.body), marks(to)) {
					t.Errorf("%s in %s with %s's session: %d %.200s", p.what, to, from, r.status, r.body)
				}
				// The address's own country, against the header's.
				r = w.ask("", tokens[from], http.MethodPost, "/c/"+to+p.path, p.body)
				if strings.Contains(string(r.body), marks(to)) || r.status == 200 {
					t.Errorf("%s at %s's address with %s's session: %d %.200s", p.what, to, from, r.status, r.body)
				}
			}
			for _, file := range files {
				if r := w.ask(to, tokens[from], http.MethodGet, file, nil); r.status == 200 || strings.Contains(string(r.body), marks(to)) {
					t.Errorf("%s with %s's session in %s: %d %.200s", file, from, to, r.status, r.body)
				}
			}
			// Uganda's database and sign-in are the test's own, not the country
			// setup's: Uganda's real ones are on another server.
			if from != "UG" && to != "UG" {
				if got := w.sql("postgres", `SELECT has_database_privilege($1, $2, 'CONNECT')::text`, "edify_copy_"+strings.ToLower(from), databases[to]); got != "false" {
					t.Errorf("%s's copy can open %s's database: %s", from, to, got)
				}
			}
		}
	}
	if pairs != 30 {
		t.Fatalf("%d ways across were tried, want 30", pairs)
	}
	for _, code := range codes {
		if n := w.sql(databases[code], `SELECT count(*)::text FROM school WHERE id = $1 AND name = $2`, same, marks(code)+" School"); n != "1" {
			t.Errorf("%s's school was changed from outside", code)
		}
	}

	t.Run("a country whose database is away says so and never answers as another", func(t *testing.T) {
		defer w.as(t)()
		read := func() reply {
			return w.ask("KE", tokens["KE"], http.MethodPost, probes[1].path, probes[1].body)
		}
		w.exec("postgres", `ALTER DATABASE edify_country_ke ALLOW_CONNECTIONS false`)
		w.exec("postgres", `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = 'edify_country_ke'`)
		for range 5 {
			r := read()
			if r.status < 500 && r.status != http.StatusUnauthorized || others(string(r.body), "KE") != nil {
				t.Errorf("Kenya without its database: %d %.300s", r.status, r.body)
			}
			if r := w.ask("UG", tokens["UG"], http.MethodPost, probes[1].path, probes[1].body); r.status != 200 {
				t.Errorf("Uganda while Kenya's database is away: %d", r.status)
			}
		}
		w.exec("postgres", `ALTER DATABASE edify_country_ke ALLOW_CONNECTIONS true`)
		w.eventually("Kenya answers again", func() bool { r := read(); return r.status == 200 && strings.Contains(string(r.body), marks("KE")) })
	})

	t.Run("a person who moves country leaves the old one behind", func(t *testing.T) {
		defer w.as(t)()
		ke := at{w, "KE", databases["KE"], map[string]string{"admin": tokens["KE"]}}
		ke.hire("mover", "Moving Officer", "CCEO", ke.sql(`SELECT id FROM district ORDER BY name LIMIT 1`))
		old := ke.tokens["mover"]
		id := ke.sql(`SELECT id FROM "user" WHERE email = 'mover@ke.test'`)
		if r := w.ask("KE", tokens["KE"], http.MethodPost, "/edify.identity.v1.AccountAdminService/SetAccountStatus", map[string]any{"userId": id, "status": "suspended"}); r.status != 200 {
			t.Fatalf("suspending: %d %s", r.status, r.body)
		}
		if r := w.ask("KE", old, http.MethodPost, probes[0].path, probes[0].body); r.status != http.StatusUnauthorized {
			t.Errorf("the old session still works: %d %.200s", r.status, r.body)
		}
		if token, _ := w.trySignIn("KE", "mover@ke.test"); token != "" {
			t.Error("a suspended person signed in")
		}
		r := w.ask("TZ", tokens["TZ"], http.MethodPost, "/edify.identity.v1.AccountAdminService/CreateAccount", map[string]any{"name": "Moving Officer",
			"email": "mover@tz.test", "role": "CCEO", "primaryDistrictId": w.sql(databases["TZ"], `SELECT id FROM district ORDER BY name LIMIT 1`)})
		var in struct {
			InvitationLink string `json:"invitationLink"`
		}
		_ = json.Unmarshal(r.body, &in)
		u, err := url.Parse(in.InvitationLink)
		if err != nil || r.status != 200 {
			t.Fatalf("inviting to Tanzania: %d %s", r.status, r.body)
		}
		w.choosePassword("TZ", u.Query().Get("token"))
		moved := w.signIn("TZ", "mover@tz.test")
		if r := w.ask("KE", moved, http.MethodPost, probes[0].path, probes[0].body); r.status != http.StatusUnauthorized {
			t.Errorf("the new session works in the old country: %d", r.status)
		}
		if text := string(w.ask("TZ", moved, http.MethodPost, probes[2].path, probes[2].body).body); others(text, "TZ") != nil {
			t.Error(fmt.Sprint("the person still sees ", others(text, "TZ")))
		}
	})
}
