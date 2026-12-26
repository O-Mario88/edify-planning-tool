//go:build integration

package countryhost

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

type sample struct {
	code, name, currency, zone, dial, admin string
	bounds                                  map[string]float64
	places                                  string
}

// Two real countries, and one there is nothing about anywhere in the code.
var samples = []sample{
	{"RW", "Rwanda", "RWF", "Africa/Kigali", "250", "admin@rw.test", map[string]float64{"minLat": -2.9, "maxLat": -1, "minLng": 28.8, "maxLng": 31},
		"Province,District,Sector,Cell\nKigali City,Gasabo,Remera,Rukiri I\nKigali City,Gasabo,Kacyiru,Kamatamu\nEastern,Rwamagana,Kigabiro,Sibagire\nEastern,Kayonza,Mukarange,Bwiza\n"},
	{"KE", "Kenya", "KES", "Africa/Nairobi", "254", "admin@ke.test", map[string]float64{"minLat": -4.8, "maxLat": 5.1, "minLng": 33.8, "maxLng": 42},
		"Province,District,Sector,Cell\nRift Valley,Nakuru,Naivasha,Lakeview\nRift Valley,Kericho,Ainamoi,Kapsoit\nNyanza,Kisumu,Seme,Kombewa\n"},
	{"ZZ", "Zedland", "ZZD", "Africa/Lusaka", "999", "admin@zz.test", map[string]float64{"minLat": -18.1, "maxLat": -8, "minLng": 21.9, "maxLng": 33.8},
		"Province,District\nCopper,Kit'we\nLusaka,Kafue\n"},
}

// add is what the "Add a country" page does.
func (w *world) add(s sample) {
	w.t.Helper()
	q := url.Values{"name": {"places.csv"}, "region": {"Province"}, "district": {"District"}, "subCounty": {"Sector"}, "parish": {"Cell"}}
	r := w.ask("UG", w.boss(), http.MethodPost, "/api/v1/onboarding-places?"+q.Encode(), []byte(s.places))
	if r.status != 200 {
		w.t.Fatalf("places: %d %s", r.status, r.body)
	}
	var in struct {
		Places []map[string]string `json:"places"`
	}
	r.into(w.t, &in)
	r = w.ask("UG", w.boss(), http.MethodPost, "/api/v1/onboarding", map[string]any{"place": "here", "spec": map[string]any{
		"settings": map[string]any{"code": s.code, "name": s.name, "currency": s.currency, "timeZone": s.zone, "dialCode": s.dial, "bounds": s.bounds},
		"levels":   map[string]string{"region": "Province", "district": "District", "subCounty": "Sector", "parish": "Cell"},
		"places":   in.Places, "firstAdmin": map[string]string{"name": s.name + " Admin", "email": s.admin}}})
	if r.status != 201 {
		w.t.Fatalf("adding %s: %d %s", s.name, r.status, r.body)
	}
}

func (w *world) invitationToken(code string) string {
	w.t.Helper()
	u, err := url.Parse(w.countries()[code].Invitation)
	if err != nil || u.Path != "/c/"+code+"/set-password" || u.Query().Get("token") == "" {
		w.t.Fatalf("%s's invitation is %q", code, w.countries()[code].Invitation)
	}
	return u.Query().Get("token")
}

// open adds every sample at once, as an administrator would one after the
// other, and opens each to its staff.
func (w *world) open() map[string]string { return w.openAll(samples) }

func (w *world) openAll(samples []sample) map[string]string {
	w.t.Helper()
	for _, s := range samples {
		w.add(s)
	}
	tokens := map[string]string{}
	for _, s := range samples {
		w.eventually(s.name+" is made", func() bool {
			c := w.countries()[s.code]
			if c.State == "failed" {
				w.t.Fatalf("%s: %s", s.name, c.Problem)
			}
			return c.State == "ready"
		})
		w.eventually("the front door sees it", func() bool { return w.get(s.code, "/readyz").status == 200 })
		w.choosePassword(s.code, w.invitationToken(s.code))
		tokens[s.code] = w.signIn(s.code, s.admin)
		w.eventually("the front door finds its administrator", func() bool { return w.find(s.admin) == s.code })
		w.act(s.code, "open", "Checked for this test: made-up data only")
	}
	return tokens
}

func TestASuperAdminOnboardsCountriesFromTheApp(t *testing.T) {
	w := newWorld(t)
	tokens := w.open()
	if os.Getenv("EDIFY_TEST_KEEP") != "" {
		fmt.Printf("door %s\nboss %s\ntokens %v\npassword %s\nuganda %s\n", w.door, w.boss(), tokens, goodSecret, w.uganda)
		for os.Getenv("EDIFY_TEST_KEEP") != "" {
			if _, err := os.Stat("/tmp/stop-world"); err == nil {
				_ = os.Remove("/tmp/stop-world")
				return
			}
			time.Sleep(time.Second)
		}
	}
	tokens["UG"] = w.boss()

	t.Run("a session works in its own country only", func(t *testing.T) {
		defer w.as(t)()
		for from, token := range tokens {
			for to := range tokens {
				r := w.ask(to, token, http.MethodPost, "/edify.identity.v1.IdentityService/GetSession", map[string]any{})
				if want := map[bool]int{true: 200, false: 401}[from == to]; r.status != want {
					t.Errorf("%s's session in %s: %d, want %d %.200s", from, to, r.status, want, r.body)
				}
			}
		}
		for _, s := range samples {
			for to := range tokens {
				if token, _ := w.trySignIn(to, s.admin); (token != "") != (to == s.code) {
					t.Errorf("%s's administrator signing in to %s: %v", s.code, to, token != "")
				}
			}
		}
	})

	t.Run("a copy's database sign-in opens its own database only", func(t *testing.T) {
		defer w.as(t)()
		for _, a := range samples {
			for _, b := range samples {
				want := a.code == b.code
				got := w.sql("postgres", `SELECT has_database_privilege($1, $2, 'CONNECT')::text`, "edify_copy_"+strings.ToLower(a.code), "edify_country_"+strings.ToLower(b.code))
				if got != fmt.Sprint(want) {
					t.Errorf("%s into %s: %s", a.code, b.code, got)
				}
			}
		}
	})

	t.Run("each country goes from empty to an accounted visit in its own money", func(t *testing.T) {
		defer w.as(t)()
		for i, s := range samples {
			a := at{w, s.code, "edify_country_" + strings.ToLower(s.code), map[string]string{"admin": tokens[s.code]}}
			a.schoolToPayment(s, 15000+i*1000, 4000+i*100)
		}
		if n := w.sql(w.uganda, `SELECT count(*)::text FROM school`) + w.sql(w.uganda, `SELECT count(*)::text FROM activity`); n != "00" {
			t.Errorf("the other countries' work reached Uganda's database: %s", n)
		}
	})

	t.Run("a country's administrator adds places to every level", func(t *testing.T) {
		defer w.as(t)()
		for _, s := range samples {
			a := at{w, s.code, "edify_country_" + strings.ToLower(s.code), map[string]string{"admin": tokens[s.code]}}
			a.addPlaces()
		}
	})

	t.Run("a school file is taken for its own country only", func(t *testing.T) {
		defer w.as(t)()
		for i, s := range samples {
			a := at{w, s.code, "edify_country_" + strings.ToLower(s.code), map[string]string{"admin": tokens[s.code]}}
			a.uploadSchools(s, samples[(i+1)%len(samples)])
		}
	})

	if web := os.Getenv("EDIFY_TEST_WEB"); web != "" {
		t.Run("a country is added in a browser, and its administrator signs in there", func(t *testing.T) {
			cmd := exec.Command("node", "scripts/check-add-country.mjs", w.door, bossEmail, goodSecret, os.Getenv("EDIFY_TEST_PICTURES"))
			cmd.Dir = web
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("%v\n%s", err, out)
			}
		})
	}

	t.Run("each country's background jobs finish", func(t *testing.T) {
		defer w.as(t)()
		for _, job := range []string{"cluster_action_followup", "scheduler_heartbeat", "regional_structure", "edtech_reminders"} {
			w.eventually(job+" finishes in every country", func() bool {
				raw, _ := os.ReadFile(w.log.Name())
				if n := strings.Count(string(raw), `"scheduler: job failed"`); n != 0 {
					t.Fatalf("%d background jobs failed", n)
				}
				return strings.Count(string(raw), `"scheduler: job completed","job":"`+job+`"`) >= len(samples)
			})
		}
	})

	t.Run("the region sees each country's totals and no name", func(t *testing.T) {
		defer w.as(t)()
		if r := w.ask("RW", tokens["RW"], http.MethodPost, "/api/v1/onboarding", map[string]any{}); r.status != 503 {
			t.Errorf("another country's administrator could add a country: %d %s", r.status, r.body)
		}
		w.stopHost()
		w.startHost() // a copy sends its totals as it starts
		w.eventually("every country's totals arrive", func() bool {
			r := w.ask("UG", w.boss(), http.MethodGet, "/api/v1/country-totals", nil)
			var in struct {
				Countries []struct {
					Code    string
					Figures *struct {
						Currency            string
						Schools, MoneySpent int64
						ActivitiesDone      int64
					}
				}
			}
			if r.status != 200 || json.Unmarshal(r.body, &in) != nil || strings.Contains(string(r.body), " School") {
				t.Fatalf("totals: %d %s", r.status, r.body)
			}
			ready := 0
			for _, c := range in.Countries {
				for i, s := range samples {
					if c.Code == s.code && c.Figures != nil && c.Figures.Currency == s.currency && c.Figures.Schools == 2 && c.Figures.ActivitiesDone == 1 &&
						c.Figures.MoneySpent == int64(4000+i*100) {
						ready++
					}
				}
			}
			return ready == len(samples)
		})
		// The host started again, so places added since are in the registry.
		for _, s := range samples {
			if n := w.sql("edify_country_"+strings.ToLower(s.code), `SELECT count(*)::text FROM country_registry.admin_unit u JOIN country_registry.admin_unit p ON p.id = u.parent_id
WHERE (u.official_name, p.official_name) IN (('New District', 'New Region'), ('New Sector', 'New District'), ('New Cell', 'New Sector'))`); n != "3" {
				t.Errorf("%s's registry has %s of the 3 places added below a region", s.name, n)
			}
		}
	})

	t.Run("a copy that stops is started again, and the front door can go away", func(t *testing.T) {
		defer w.as(t)()
		pid := w.gatewayOf("RW")
		_ = syscall.Kill(pid, syscall.SIGKILL)
		w.eventually("Rwanda's copy is back", func() bool { return w.gatewayOf("RW") != pid && w.get("RW", "/readyz").status == 200 })
		if w.get("KE", "/readyz").status != 200 {
			t.Error("Kenya's copy stopped with Rwanda's")
		}
		stop(w.doorCmd)
		gateway, _ := (Settings{FirstPort: w.hostPort}).ports("KE")
		time.Sleep(2 * askEvery)
		if res, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/readyz", gateway)); err != nil || res.StatusCode != 200 {
			t.Errorf("Kenya's copy needs the front door: %v", err)
		}
		w.doorCmd = w.start(w.doorEnv, "frontdoor", "serve")
		w.eventually("the front door is back", func() bool { return w.get("KE", "/readyz").status == 200 })
	})

	t.Run("a paused country is closed and nobody else's is", func(t *testing.T) {
		defer w.as(t)()
		w.act("KE", "pause", "")
		w.eventually("Kenya closes", func() bool { return w.get("KE", "/readyz").status == 503 })
		if w.get("RW", "/readyz").status != 200 || w.get("UG", "/readyz").status != 200 {
			t.Error("another country closed too")
		}
		w.act("KE", "resume", "")
		w.eventually("Kenya opens again", func() bool { return w.get("KE", "/readyz").status == 200 })
	})

	t.Run("a copy refuses another country's database", func(t *testing.T) {
		defer w.as(t)()
		env := w.environmentOf(w.gatewayOf("RW"))
		for i, line := range env {
			if strings.HasPrefix(line, "EDIFY_HTTP_ADDR=") {
				env[i] = fmt.Sprintf("EDIFY_HTTP_ADDR=127.0.0.1:%d", freePort(t))
			}
		}
		for database, words := range map[string]string{"edify_country_ke": "Kenya's", w.uganda: "not sealed to any country"} {
			for i, line := range env {
				if strings.HasPrefix(line, "EDIFY_DATABASE_URL=") {
					// As the database's own administrator: only the seal stands in the way.
					env[i] = "EDIFY_DATABASE_URL=" + w.at(database)
				}
			}
			for _, program := range []string{"gateway", "scheduler"} {
				cmd := exec.Command(w.bin + "/" + program)
				cmd.Env = env
				out, err := cmd.CombinedOutput()
				if err == nil || !strings.Contains(string(out), words) {
					t.Errorf("Rwanda's %s on %s: %v %s", program, database, err, out)
				}
			}
		}
	})
}

// A country that cannot be made says why, harms nothing, and is made when it
// is tried again.
func TestACountryThatStopsIsTriedAgain(t *testing.T) {
	w := newWorld(t)
	zed := samples[2]
	// Something else already has the database's name.
	w.exec("postgres", "CREATE DATABASE edify_country_zz")
	w.exec("edify_country_zz", "CREATE TABLE somebody_elses (id int); INSERT INTO somebody_elses VALUES (1)")
	w.add(zed)
	w.eventually("the making stops", func() bool { return w.countries()["ZZ"].State == "failed" })
	if c := w.countries()["ZZ"]; c.Problem == "" || c.Invitation != "" {
		t.Errorf("a stopped country says %+v", c)
	}
	if w.sql("edify_country_zz", "SELECT count(*)::text FROM somebody_elses") != "1" {
		t.Error("the other database was touched")
	}

	w.exec("postgres", "DROP DATABASE edify_country_zz")
	w.act("ZZ", "retry", "")
	w.eventually("it is made", func() bool { return w.countries()["ZZ"].State == "ready" })
	if c := w.countries()["ZZ"]; c.Problem != "" {
		t.Errorf("the old problem is still shown: %q", c.Problem)
	}
	w.eventually("the front door sees it", func() bool { return w.get("ZZ", "/readyz").status == 200 })

	// The first link is lost, so a new one replaces it.
	lost := w.invitationToken("ZZ")
	w.act("ZZ", "invite", "")
	w.eventually("a new link", func() bool { return w.countries()["ZZ"].Invitation != "" })
	if r := w.ask("ZZ", "", http.MethodPost, "/edify.identity.v1.SignInService/AcceptInvitation",
		map[string]string{"token": lost, "password": goodSecret, "confirm": goodSecret}); r.status == 200 {
		t.Error("the lost link still works")
	}
	w.choosePassword("ZZ", w.invitationToken("ZZ"))
	if w.signIn("ZZ", zed.admin) == "" {
		t.Fatal("the administrator cannot sign in")
	}
	// Once the password is chosen there is nothing to renew.
	w.act("ZZ", "invite", "")
	w.eventually("it says so", func() bool { return strings.Contains(w.countries()["ZZ"].Problem, "already chosen a password") })
	w.act("ZZ", "open", "Checked for this test: made-up data only")
	if c := w.countries()["ZZ"]; c.State != "live" || c.Problem != "" {
		t.Errorf("after opening: %+v", c)
	}
}
