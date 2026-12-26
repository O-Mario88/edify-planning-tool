//go:build integration

package countryhost

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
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
func (w *world) open() map[string]string {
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
}
