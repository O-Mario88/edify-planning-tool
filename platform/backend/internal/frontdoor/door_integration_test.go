//go:build integration

package frontdoor

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

const (
	managerKey = "manager-key-manager-key-manager-key"
	placeKey   = "place-key-place-key-place-key-place-key"
	ugandaKey  = "uganda-key-uganda-key-uganda-key-uganda"
	zedKey     = "zedland-key-zedland-key-zedland-key-zed"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	admin := os.Getenv("EDIFY_TEST_ADMIN_DATABASE_URL")
	if admin == "" {
		t.Skip("EDIFY_TEST_ADMIN_DATABASE_URL is not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("edify_door_%d_test", time.Now().UnixNano())
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(admin)
	u.Path = "/" + name
	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		_, _ = conn.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)")
		_ = conn.Close(ctx)
	})
	store, err := NewStore(ctx, pool, strings.Repeat("p", 32))
	if err != nil {
		t.Fatal(err)
	}
	return store
}

type world struct {
	t     *testing.T
	store *Store
	url   string
}

// aCopy answers with its own name and what reached it.
func aCopy(t *testing.T, name string) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_, _ = fmt.Fprintf(w, "%s|%s|%s|cookies=%s|for=%s|country=%s|body=%s", name, r.Host, r.URL.RequestURI(), r.Header.Get("Cookie"),
			r.Header.Get("X-Forwarded-For"), r.Header.Get(CountryHeader), body)
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	store := testStore(t)
	if err := store.Register(ctx, homecountry.Settings{Code: "UG", Name: "Uganda", Currency: "UGX", TimeZone: "Africa/Kampala", DialCode: "256",
		Bounds: homecountry.Bounds{MinLat: -1.6, MaxLat: 4.4, MinLng: 29.4, MaxLng: 35.2}}, aCopy(t, "ug-gateway"), aCopy(t, "ug-web"), ugandaKey); err != nil {
		t.Fatal(err)
	}
	if err := store.AddPlace(ctx, "here", "Here", placeKey); err != nil {
		t.Fatal(err)
	}
	if err := store.SetPlatformAdmin(ctx, "Boss@Edify.test", true); err != nil {
		t.Fatal(err)
	}
	door := &Door{Store: store, Logger: slog.New(slog.DiscardHandler), ManagerKey: managerKey}
	s := httptest.NewServer(door.Handler())
	t.Cleanup(s.Close)
	return &world{t, store, s.URL}
}

type reply struct {
	status  int
	body    string
	header  http.Header
	cookies map[string]*http.Cookie
}

func (w *world) do(method, path, body string, head map[string]string) reply {
	w.t.Helper()
	req, err := http.NewRequest(method, w.url+path, strings.NewReader(body))
	if err != nil {
		w.t.Fatal(err)
	}
	for k, v := range head {
		req.Header.Set(k, v)
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, _ := io.ReadAll(res.Body)
	out := reply{res.StatusCode, string(raw), res.Header, map[string]*http.Cookie{}}
	for _, c := range res.Cookies() {
		out.cookies[c.Name] = c
	}
	return out
}

func (w *world) want(what string, r reply, status int, has ...string) {
	w.t.Helper()
	if r.status != status {
		w.t.Errorf("%s: status %d, want %d: %s", what, r.status, status, r.body)
	}
	for _, h := range has {
		if !strings.Contains(r.body, h) {
			w.t.Errorf("%s: %q lacks %q", what, r.body, h)
		}
	}
}

func managed(email string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + managerKey, ActorHeader: "user-1", ActorEmailHeader: email}
}

func keyed(key string) map[string]string { return map[string]string{"Authorization": "Bearer " + key} }

// afresh waits out the door's short memory of the list.
func afresh() { time.Sleep(listRefresh + 50*time.Millisecond) }

const spec = `{"spec":{"settings":{"code":"ZZ","name":"Zedland","currency":"ZZD","timeZone":"Africa/Kigali","dialCode":"999",
"bounds":{"minLat":-3,"maxLat":-1,"minLng":28,"maxLng":31}},"places":[{"region":"North","district":"Hill"}],
"firstAdmin":{"name":"Zed Admin","email":"zed@edify.test"}},"place":"here"}`

func (w *world) openZedland() {
	w.t.Helper()
	w.want("ask", w.do("POST", "/internal/door/manage/countries", spec, managed("boss@edify.test")), 201)
	made := fmt.Sprintf(`{"code":"ZZ","made":true,"gatewayUrl":%q,"webUrl":%q,"copyKey":%q,"invitation":"https://door/c/ZZ/set-password?token=t"}`,
		aCopy(w.t, "zz-gateway"), aCopy(w.t, "zz-web"), zedKey)
	w.want("made", w.do("POST", "/internal/door/place/report", made, keyed(placeKey)), 200)
	w.want("open", w.do("POST", "/internal/door/manage/countries/ZZ/open", `{"dataRules":"Checked with the data office"}`, managed("boss@edify.test")), 200)
	afresh()
}

func TestAPersonReachesTheirOwnCountryAndNoOther(t *testing.T) {
	w := newWorld(t)
	w.openZedland()
	w.want("uganda's people", w.do("PUT", "/internal/door/people", `{"people":[{"digest":"`+EmailDigest("ann@ug.test")+`"}]}`, keyed(ugandaKey)), 200)
	w.want("zedland's people", w.do("PUT", "/internal/door/people", `{"people":[{"digest":"`+EmailDigest("zoe@zz.test")+`"}]}`, keyed(zedKey)), 200)

	form := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
	r := w.do("POST", "/auth/sign-in", "email=ann%40ug.test&password=x", form)
	w.want("ann signs in", r, 200, "ug-web|", "body=email=ann%40ug.test&password=x", "country=UG")
	if c := r.cookies[CountryCookie]; c == nil || c.Value != "UG" || !c.HttpOnly {
		t.Errorf("ann's country cookie is %v", c)
	}
	r = w.do("POST", "/auth/sign-in", "email=ZOE%40zz.test&password=x", map[string]string{"Content-Type": form["Content-Type"],
		"Cookie": "edify_country=UG; edify_at=uganda-token; edify_rt=uganda-refresh; other=1"})
	w.want("zoe signs in on ann's computer", r, 200, "zz-web|", "country=ZZ", "cookies=other=1")
	if strings.Contains(r.body, "uganda-token") || strings.Contains(r.body, "uganda-refresh") {
		t.Error("ann's session was passed to zoe's country")
	}
	for _, name := range []string{"edify_at", "edify_rt", "edify_challenge"} {
		if c := r.cookies[name]; c == nil || c.MaxAge >= 0 {
			t.Errorf("%s was not removed from the browser", name)
		}
	}
	w.want("somebody not listed yet", w.do("POST", "/auth/sign-in", "email=new%40zz.test", map[string]string{"Content-Type": form["Content-Type"],
		"Cookie": "edify_country=ZZ"}), 200, "zz-web|")
	r = w.do("POST", "/auth/sign-in", "email=ann%40ug.test", map[string]string{"Content-Type": form["Content-Type"], "Origin": "https://evil.test"})
	if r.status != 303 || r.cookies[CountryCookie] != nil {
		t.Errorf("another site moved the browser: %d", r.status)
	}

	w.want("ann's page", w.do("GET", "/home?x=1", "", map[string]string{"Cookie": "edify_country=UG; edify_at=a"}), 200, "ug-web|", "/home?x=1", "edify_at=a")
	w.want("zoe's page", w.do("GET", "/home", "", map[string]string{"Cookie": "edify_country=ZZ"}), 200, "zz-web|")
	w.want("ann's phone", w.do("POST", "/edify.x/Get", "", map[string]string{CountryHeader: "UG"}), 200, "ug-gateway|")
	w.want("zoe's phone", w.do("POST", "/edify.x/Get", "", map[string]string{CountryHeader: "ZZ"}), 200, "zz-gateway|")
	w.want("a country there is not", w.do("POST", "/edify.x/Get", "", map[string]string{CountryHeader: "QQ"}), 503)

	// A session without a country is never guessed into one.
	r = w.do("GET", "/home", "", map[string]string{"Cookie": "edify_at=a"})
	if r.status != 303 || r.header.Get("Location") != "/login" {
		t.Errorf("a session without a country got %d %s", r.status, r.body)
	}
	// A visitor cannot say where they come from.
	w.want("forged address", w.do("GET", "/home", "", map[string]string{"Cookie": "edify_country=UG", "X-Forwarded-For": "9.9.9.9"}), 200, "for=127.0.0.1")
	// What copies keep to themselves stays inside.
	w.want("internal", w.do("GET", "/internal/anything", "", map[string]string{CountryHeader: "UG"}), 404)

	// The phone's question.
	w.want("find zoe", w.do("POST", "/door/find", `{"email":"zoe@zz.test"}`, nil), 200, `"code":"ZZ"`)
	first := w.do("POST", "/door/find", `{"email":"nobody@nowhere.test"}`, nil)
	w.want("find nobody", first, 200, `"country"`)
	for range 3 {
		if again := w.do("POST", "/door/find", `{"email":"nobody@nowhere.test"}`, nil); again.body != first.body {
			t.Error("the answer about an unknown address changes")
		}
	}
	// One country's list never touches another's.
	w.want("emptied", w.do("PUT", "/internal/door/people", `{"people":[]}`, keyed(ugandaKey)), 200)
	w.want("find zoe still", w.do("POST", "/door/find", `{"email":"zoe@zz.test"}`, nil), 200, `"code":"ZZ"`)
}

// A phone whose app is older than the countries says none: it is Uganda's.
func TestAnOldPhoneAppStaysWithTheFirstCopy(t *testing.T) {
	w := newWorld(t)
	w.openZedland()
	for _, path := range []string{"/edify.identity.v1.SignInService/SignIn", "/api/v1/uploads"} {
		if r := w.do("POST", path, "{}", nil); !strings.HasPrefix(r.body, "ug-gateway|") {
			t.Errorf("%s without a country went to %.60s", path, r.body)
		}
	}
	if r := w.do("GET", "/login", "", nil); !strings.HasPrefix(r.body, "ug-web|") {
		t.Errorf("the sign-in page came from %.60s", r.body)
	}
	r := w.do("POST", "/door/find", `{"email":"nobody@zed.test","country":"ZZ"}`, map[string]string{"Content-Type": "application/json"})
	if !strings.Contains(r.body, `"currency":"ZZD"`) || !strings.Contains(r.body, `"timeZone"`) || !strings.Contains(r.body, `"minLat"`) {
		t.Errorf("the phone was not given the country's money, clock and map: %s", r.body)
	}
}

func TestLinksCarryTheirCountry(t *testing.T) {
	w := newWorld(t)
	w.openZedland()
	for link, want := range map[string]string{
		"/c/ZZ/set-password?token=a%2Bb": "/set-password?token=a%2Bb",
		"/c/ZZ":                          "/",
		"/c/ZZ//evil.test/x":             "",
		"/c/ZZ/c/UG/home":                "/",
	} {
		r := w.do("GET", link, "", nil)
		if r.status == 301 || r.status == 307 { // tidied by the router first
			if strings.HasPrefix(r.header.Get("Location"), "//") {
				t.Errorf("%s leaves the site: %s", link, r.header.Get("Location"))
			}
			continue
		}
		if to := r.header.Get("Location"); r.status != 303 || (want != "" && to != want) || strings.HasPrefix(to, "//") {
			t.Errorf("%s goes to %d %q, want %q", link, r.status, to, want)
		}
	}
	r := w.do("GET", "/loans/apply?ref=1", "", nil)
	if to := r.header.Get("Location"); r.status != 303 || to != "/door/choose?next=%2Floans%2Fapply%3Fref%3D1" {
		t.Errorf("a loan form without a country went to %q", to)
	}
	w.want("choose", w.do("GET", "/door/choose?next=%2Floans%2Fapply%3Fref%3D1", "", nil), 200, `href="/c/UG/loans/apply?ref=1"`, "Zedland")
	r = w.do("GET", "/door/choose?next=%22%3E%3Cscript%3E", "", nil)
	r2 := w.do("GET", "/door/choose?next=%2F%22%3E%3Cscript%3E", "", nil)
	if strings.Contains(r.body+r2.body, "<script>") {
		t.Error("the page repeats what it was sent")
	}
}

func TestOnlyAPlatformAdministratorAddsACountry(t *testing.T) {
	w := newWorld(t)
	for what, head := range map[string]map[string]string{
		"no key": {}, "a copy's key": keyed(ugandaKey), "a place's key": keyed(placeKey),
		"a wrong key": keyed(strings.Repeat("x", 40)),
	} {
		w.want(what, w.do("POST", "/internal/door/manage/countries", spec, head), 404)
	}
	w.want("an administrator of one country", w.do("POST", "/internal/door/manage/countries", spec, managed("other@edify.test")), 403)
	w.want("unknown place", w.do("POST", "/internal/door/manage/countries", strings.Replace(spec, `"here"`, `"mars"`, 1), managed("boss@edify.test")), 409)
	w.want("uganda again", w.do("POST", "/internal/door/manage/countries", strings.NewReplacer(`"ZZ"`, `"UG"`, "Zedland", "Uganda").Replace(spec), managed("boss@edify.test")), 400)
	w.want("asked", w.do("POST", "/internal/door/manage/countries", spec, managed("boss@edify.test")), 201)
	w.want("asked twice", w.do("POST", "/internal/door/manage/countries", spec, managed("boss@edify.test")), 409)
	w.want("too early", w.do("POST", "/internal/door/manage/countries/ZZ/open", `{"dataRules":"Checked with them"}`, managed("boss@edify.test")), 409)

	w.want("work", w.do("GET", "/internal/door/place/work", "", keyed(placeKey)), 200, `"code":"ZZ"`, `"state":"requested"`, "zed@edify.test")
	w.want("a step", w.do("POST", "/internal/door/place/report", `{"code":"ZZ","step":"Making the database"}`, keyed(placeKey)), 200)
	w.want("not theirs", w.do("POST", "/internal/door/place/report", `{"code":"UG","problem":"x"}`, keyed(placeKey)), 409)
	w.want("failed", w.do("POST", "/internal/door/place/report", `{"code":"ZZ","problem":"The disk is full"}`, keyed(placeKey)), 200)
	w.want("seen", w.do("GET", "/internal/door/manage/countries", "", managed("boss@edify.test")), 200, "The disk is full", `"state":"failed"`)
	w.want("again", w.do("POST", "/internal/door/manage/countries/ZZ/retry", `{}`, managed("boss@edify.test")), 200)
	made := fmt.Sprintf(`{"code":"ZZ","made":true,"gatewayUrl":%q,"webUrl":%q,"copyKey":%q,"invitation":"link"}`, aCopy(t, "g"), aCopy(t, "zz-web"), zedKey)
	w.want("made", w.do("POST", "/internal/door/place/report", made, keyed(placeKey)), 200)

	// Made and not open: its administrator can get in, its staff cannot.
	w.want("people", w.do("PUT", "/internal/door/people", `{"people":[{"digest":"`+EmailDigest("zed@edify.test")+`","administrator":true},{"digest":"`+
		EmailDigest("staff@zz.test")+`"}]}`, keyed(zedKey)), 200)
	afresh()
	w.want("administrator", w.do("POST", "/door/find", `{"email":"zed@edify.test"}`, nil), 200, `"ZZ"`)
	w.want("staff", w.do("POST", "/door/find", `{"email":"staff@zz.test"}`, nil), 200, `"UG"`)
	if r := w.do("GET", "/door/countries", "", nil); strings.Contains(r.body, "ZZ") {
		t.Error("a country that is not open is listed")
	}
	if r := w.do("GET", "/internal/door/manage/countries", "", managed("boss@edify.test")); strings.Contains(r.body, `"invitation":"link"`) {
		t.Error("the used invitation is still shown")
	}
	w.want("no reason", w.do("POST", "/internal/door/manage/countries/ZZ/open", `{"dataRules":"ok"}`, managed("boss@edify.test")), 409)
	w.want("open", w.do("POST", "/internal/door/manage/countries/ZZ/open", `{"dataRules":"Checked with the data office"}`, managed("boss@edify.test")), 200)
	w.want("pause", w.do("POST", "/internal/door/manage/countries/ZZ/pause", `{}`, managed("boss@edify.test")), 200)
	w.want("uganda is not paused here", w.do("POST", "/internal/door/manage/countries/UG/pause", `{}`, managed("boss@edify.test")), 409)
	afresh()
	w.want("paused", w.do("GET", "/home", "", map[string]string{"Cookie": "edify_country=ZZ", "Accept": "text/html"}), 503, "Zedland is paused")
	w.want("uganda goes on", w.do("GET", "/home", "", map[string]string{"Cookie": "edify_country=UG"}), 200, "ug-web")

	// The door forgets the setup's details once the country is made.
	var kept bool
	if err := w.store.db.QueryRow(context.Background(), `SELECT spec IS NOT NULL FROM door.country WHERE code = 'ZZ'`).Scan(&kept); err != nil || kept {
		t.Errorf("the door kept the setup's details (%v, %v)", kept, err)
	}
}

func TestTheRegionsTotals(t *testing.T) {
	w := newWorld(t)
	w.openZedland()
	w.want("uganda", w.do("GET", "/internal/door/totals", "", keyed(ugandaKey)), 200, `"code":"UG"`)
	w.want("sent", w.do("PUT", "/internal/door/totals", `{"day":"2026-12-26","figures":{"currency":"ZZD","schools":3}}`, keyed(zedKey)), 200)
	w.want("a name is refused", w.do("PUT", "/internal/door/totals", `{"day":"2026-12-26","figures":{"currency":"ZZD","schoolName":"x"}}`, keyed(zedKey)), 400)
	r := w.do("GET", "/internal/door/totals", "", keyed(ugandaKey))
	w.want("read", r, 200, `"schools":3`)
	if strings.Count(r.body, `"figures"`) != 1 {
		t.Errorf("a country that sent nothing shows figures: %s", r.body)
	}
	w.want("a stranger", w.do("GET", "/internal/door/totals", "", nil), 404)
}

func TestTooManyQuestions(t *testing.T) {
	var l limiter
	for i := range perMinute {
		if !l.allow("a") {
			t.Fatalf("stopped at %d", i)
		}
	}
	if l.allow("a") || !l.allow("b") {
		t.Error("the limit is not each visitor's own")
	}
}
