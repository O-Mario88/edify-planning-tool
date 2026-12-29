//go:build integration

package countryhost

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/accounts"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/frontdoor"
)

// The whole of it, as it runs: the built programs, each in its own process,
// on databases made for the test. Uganda's copy is one that knows nothing of
// countries but where the front door is; everything else is added through it.
//
//	EDIFY_TEST_ADMIN_DATABASE_URL=… EDIFY_TEST_BLANK_DATABASE=… \
//	  go test -tags integration ./internal/countryhost
//
// EDIFY_TEST_WEB names a built platform/web: each country's web then runs too,
// and an administrator adds one more country in a real browser
// (EDIFY_TEST_CHROMIUM names the browser, EDIFY_TEST_PICTURES a folder).
// EDIFY_TEST_KEEP=1 leaves everything running and prints where it is.

const (
	bossEmail  = "boss@edify.test"
	goodSecret = "Harvest-Lantern-49-River"
)

func random(n int) string { return strings.Repeat(fmt.Sprintf("%x", time.Now().UnixNano()), 8)[:n] }

type world struct {
	t, whole  *testing.T
	ctx       context.Context
	admin     string // the database server's address
	blank     string
	bin       string
	door      string
	doorPort  int
	manager   string
	placeKey  string
	hostKey   string
	hostPort  int
	uganda    string
	doorDB    string
	doorEnv   []string
	hostEnv   []string
	hostCmd   *exec.Cmd
	doorCmd   *exec.Cmd
	log       *os.File
	bossToken string
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

func (w *world) at(database string) string {
	u, _ := url.Parse(w.admin)
	u.Path = "/" + database
	return u.String()
}

func (w *world) sql(database, statement string, args ...any) string {
	w.t.Helper()
	conn, err := pgx.Connect(w.ctx, w.at(database))
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = conn.Close(w.ctx) }()
	var out *string
	mode := []any{}
	if len(args) == 0 {
		mode = append(mode, pgx.QueryExecModeSimpleProtocol)
	}
	err = conn.QueryRow(w.ctx, statement, append(mode, args...)...).Scan(&out)
	if err != nil && err != pgx.ErrNoRows {
		w.t.Fatalf("%s: %v", statement, err)
	}
	if out == nil {
		return ""
	}
	return *out
}

func (w *world) start(env []string, name string, args ...string) *exec.Cmd {
	w.t.Helper()
	cmd := exec.Command(filepath.Join(w.bin, name), args...)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}, env...)
	cmd.Stdout, cmd.Stderr = w.log, w.log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		w.t.Fatal(err)
	}
	w.whole.Cleanup(func() { stop(cmd) })
	return cmd
}

func stop(cmd *exec.Cmd) {
	if cmd == nil || cmd.ProcessState != nil {
		return
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		<-done
	}
}

func (w *world) run(env []string, name string, args ...string) string {
	w.t.Helper()
	cmd := exec.Command(filepath.Join(w.bin, name), args...)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, env...)
	var out, bad bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &bad
	if err := cmd.Run(); err != nil {
		w.t.Fatalf("%s %v: %v %s", name, args, err, bad.String())
	}
	return strings.TrimSpace(out.String())
}

// newWorld starts the front door, Uganda's copy and one empty place.
func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, whole: t, ctx: context.Background(), admin: os.Getenv("EDIFY_TEST_ADMIN_DATABASE_URL"), blank: os.Getenv("EDIFY_TEST_BLANK_DATABASE"),
		manager: random(40), placeKey: "", hostKey: random(44), doorPort: freePort(t)}
	if w.admin == "" || w.blank == "" {
		t.Skip("EDIFY_TEST_ADMIN_DATABASE_URL and EDIFY_TEST_BLANK_DATABASE are not set")
	}
	w.bin = t.TempDir()
	var err error
	if w.log, err = os.Create(filepath.Join(w.bin, "log")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			raw, _ := os.ReadFile(w.log.Name())
			said := []string{}
			for _, line := range strings.Split(string(raw), "\n") {
				if !strings.Contains(line, `"level":"INFO"`) && !strings.Contains(line, "no mail provider") {
					said = append(said, line)
				}
			}
			raw = []byte(strings.Join(said[max(0, len(said)-40):], "\n"))
			t.Logf("what the programs said:\n%s", raw)
		}
	})
	build := exec.Command("go", "build", "-o", w.bin+"/", "../../cmd/frontdoor", "../../cmd/countryhost", "../../cmd/gateway", "../../cmd/scheduler")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building: %v %s", err, out)
	}

	tag := random(10)
	doorDB, ugandaDB := "edify_door_"+tag+"_test", "edify_uganda_"+tag+"_test"
	w.uganda, w.doorDB = ugandaDB, doorDB
	w.clearCountries()
	w.exec("postgres", "CREATE DATABASE "+doorDB)
	w.exec("postgres", "CREATE DATABASE "+ugandaDB+" TEMPLATE "+w.blank)
	t.Cleanup(func() {
		w.exec("postgres", "DROP DATABASE IF EXISTS "+doorDB+" WITH (FORCE)")
		w.exec("postgres", "DROP DATABASE IF EXISTS "+ugandaDB+" WITH (FORCE)")
		w.clearCountries()
	})
	w.exec("postgres", `DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'edify_uganda_test') THEN
CREATE ROLE edify_uganda_test LOGIN; END IF; END $$; GRANT edify_gateway TO edify_uganda_test; ALTER ROLE edify_uganda_test PASSWORD 'uganda-test-only'`)

	// Uganda's first administrator, who is also the platform's.
	conn, err := pgx.Connect(w.ctx, w.at(ugandaDB))
	if err != nil {
		t.Fatal(err)
	}
	var invitation string
	if err := pgx.BeginFunc(w.ctx, conn, func(tx pgx.Tx) error {
		invitation, err = accounts.FirstAdministrator(w.ctx, tx, "Platform Boss", bossEmail, "Uganda", time.Now().UTC())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close(w.ctx)

	w.door = fmt.Sprintf("http://127.0.0.1:%d", w.doorPort)
	w.doorEnv = []string{"EDIFY_ENV=test", "EDIFY_DOOR_DATABASE_URL=" + w.at(doorDB), "EDIFY_DOOR_EMAIL_KEY=" + random(48), "EDIFY_DOOR_MANAGER_KEY=" + w.manager,
		fmt.Sprintf("EDIFY_DOOR_ADDR=127.0.0.1:%d", w.doorPort)}
	ugPort := freePort(t)
	settings := filepath.Join(w.bin, "uganda.json")
	if err := os.WriteFile(settings, []byte(`{"code":"UG","name":"Uganda","currency":"UGX","timeZone":"Africa/Kampala","dialCode":"256",
"bounds":{"minLat":-1.6,"maxLat":4.4,"minLng":29.4,"maxLng":35.2}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ugandaWeb := fmt.Sprintf("http://127.0.0.1:%d", ugPort)
	if web := os.Getenv("EDIFY_TEST_WEB"); web != "" {
		port := freePort(t)
		ugandaWeb = fmt.Sprintf("http://127.0.0.1:%d", port)
		cmd := exec.Command("node", "node_modules/next/dist/bin/next", "start", "-H", "127.0.0.1", "-p", fmt.Sprint(port))
		cmd.Dir, cmd.Stdout, cmd.Stderr = web, w.log, w.log
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "NODE_ENV=production", "EDIFY_ENV=development", "EDIFY_COUNTRIES=manage",
			fmt.Sprintf("EDIFY_GATEWAY_URL=http://127.0.0.1:%d", ugPort)}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { stop(cmd) })
	}
	ugandaKey := w.run(w.doorEnv, "frontdoor", "register", "--settings="+settings, fmt.Sprintf("--gateway=http://127.0.0.1:%d", ugPort), "--web="+ugandaWeb)
	w.placeKey = w.run(w.doorEnv, "frontdoor", "add-place", "--name=here", "--label=This computer")
	w.run(w.doorEnv, "frontdoor", "grant-admin", "--email="+bossEmail)
	w.doorCmd = w.start(w.doorEnv, "frontdoor", "serve")

	u, _ := url.Parse(w.at(ugandaDB))
	u.User = url.UserPassword("edify_uganda_test", "uganda-test-only")
	w.start([]string{"EDIFY_ENV=test", "EDIFY_DATABASE_URL=" + u.String(), "EDIFY_JWT_SECRET=" + random(47), fmt.Sprintf("EDIFY_HTTP_ADDR=127.0.0.1:%d", ugPort),
		"EDIFY_DOOR_URL=" + w.door, "EDIFY_DOOR_KEY=" + ugandaKey, "EDIFY_DOOR_MANAGER_KEY=" + w.manager, "EDIFY_APP_BASE_URL=" + w.door + "/c/UG", "EDIFY_SHARE_EVERY=1s"}, "gateway")
	w.hostPort = 20000 + int(time.Now().UnixNano()%20000)
	w.hostEnv = []string{"EDIFY_ENV=test", "EDIFY_DOOR_URL=" + w.door, "EDIFY_DOOR_PLACE_KEY=" + w.placeKey, "EDIFY_PUBLIC_URL=" + w.door, "EDIFY_HOST_KEY=" + w.hostKey,
		"EDIFY_HOST_DATABASE_URL=" + w.admin, "EDIFY_HOST_BLANK_DATABASE=" + w.blank, "EDIFY_HOST_GATEWAY=" + filepath.Join(w.bin, "gateway"),
		"EDIFY_HOST_SCHEDULER=" + filepath.Join(w.bin, "scheduler"), "EDIFY_HOST_WEB=" + os.Getenv("EDIFY_TEST_WEB"), fmt.Sprintf("EDIFY_HOST_FIRST_PORT=%d", w.hostPort),
		"EDIFY_COPY_EDIFY_EVIDENCE_STORAGE_DIR=" + filepath.Join(w.bin, "files", "{country}"),
		"EDIFY_COPY_EDIFY_SHARE_EVERY=1s",
		"EDIFY_COPY_EDIFY_GO_SAVES=" + os.Getenv("EDIFY_GO_SAVES")}
	if os.Getenv("EDIFY_TEST_WEB") != "" {
		// The web build runs as development or staging only.
		for i, line := range w.hostEnv {
			if line == "EDIFY_ENV=test" {
				w.hostEnv[i] = "EDIFY_ENV=development"
			}
		}
	}
	w.startHost()

	w.eventually("the front door opens", func() bool { return w.get("", "/door/healthz").status == 200 })
	w.eventually("Uganda's copy answers", func() bool { return w.get("UG", "/readyz").status == 200 })
	w.choosePassword("UG", invitation)
	w.eventually("the front door knows the boss", func() bool { return w.sql(doorDB, "SELECT count(*)::text FROM door.person WHERE administrator") == "1" })
	w.bossToken = w.signIn("UG", bossEmail)
	return w
}

func (w *world) exec(database, statement string) {
	w.t.Helper()
	conn, err := pgx.Connect(w.ctx, w.at(database))
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = conn.Close(w.ctx) }()
	if _, err := conn.Exec(w.ctx, statement, pgx.QueryExecModeSimpleProtocol); err != nil {
		w.t.Fatalf("%.80s: %v", statement, err)
	}
}

// clearCountries removes the countries these tests make, and only those the
// country setup itself marked.
func (w *world) clearCountries() {
	for _, code := range []string{"rw", "ke", "zz", "tz", "et", "mw", "bi", "ss", "so", "cd", "dj", "er"} {
		if w.sql("postgres", `SELECT COALESCE(shobj_description(oid, 'pg_database'), 'unmarked') FROM pg_database WHERE datname = $1`, "edify_country_"+code) != "" {
			w.exec("postgres", "DROP DATABASE edify_country_"+code+" WITH (FORCE)")
		}
		w.exec("postgres", "DROP ROLE IF EXISTS edify_copy_"+code)
	}
}

func (w *world) eventually(what string, ok func() bool) {
	w.t.Helper()
	end := time.Now().Add(2 * time.Minute)
	for !ok() {
		if time.Now().After(end) {
			w.t.Fatalf("%s: it never did", what)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

type reply struct {
	status int
	body   []byte
}

func (r reply) into(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal(r.body, v); err != nil {
		t.Fatalf("%v: %d %.300s", err, r.status, r.body)
	}
}

// ask goes through the front door, as the phone app does.
func (w *world) ask(country, token, method, path string, body any) reply {
	w.t.Helper()
	var reader io.Reader
	kind := "application/json"
	switch b := body.(type) {
	case nil:
	case []byte:
		reader, kind = bytes.NewReader(b), "application/octet-stream"
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			w.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, w.door+path, reader)
	if err != nil {
		w.t.Fatal(err)
	}
	req.Header.Set("Content-Type", kind)
	if country != "" {
		req.Header.Set(frontdoor.CountryHeader, country)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return reply{0, []byte(err.Error())}
	}
	defer func() { _ = res.Body.Close() }()
	raw, _ := io.ReadAll(res.Body)
	return reply{res.StatusCode, raw}
}

func (w *world) get(country, path string) reply { return w.ask(country, "", http.MethodGet, path, nil) }

func (w *world) choosePassword(country, token string) {
	w.t.Helper()
	r := w.ask(country, "", http.MethodPost, "/edify.identity.v1.SignInService/AcceptInvitation", map[string]string{"token": token, "password": goodSecret, "confirm": goodSecret})
	if r.status != 200 {
		w.t.Fatalf("choosing a password in %s: %d %s", country, r.status, r.body)
	}
}

func (w *world) trySignIn(country, email string) (string, reply) {
	w.t.Helper()
	ask := func() reply {
		return w.ask(country, "", http.MethodPost, "/edify.identity.v1.SignInService/SignIn", map[string]string{"email": email, "password": goodSecret})
	}
	r := ask()
	for r.status == http.StatusTooManyRequests { // everybody here signs in from one address
		time.Sleep(3 * time.Second)
		r = ask()
	}
	var in struct {
		Session struct {
			AccessToken string `json:"accessToken"`
		} `json:"session"`
	}
	_ = json.Unmarshal(r.body, &in)
	return in.Session.AccessToken, r
}

func (w *world) signIn(country, email string) string {
	w.t.Helper()
	token, r := w.trySignIn(country, email)
	if token == "" {
		w.t.Fatalf("%s could not sign in to %s: %d %s", email, country, r.status, r.body)
	}
	return token
}

// find is the country the front door takes an address to.
func (w *world) find(email string) string {
	var in struct {
		Country struct {
			Code string `json:"code"`
		} `json:"country"`
	}
	w.ask("", "", http.MethodPost, "/door/find", map[string]string{"email": email}).into(w.t, &in)
	return in.Country.Code
}

type listed struct {
	Code, State, Step, Problem, Invitation string
}

func (w *world) countries() map[string]listed {
	w.t.Helper()
	var in struct {
		Countries []listed `json:"countries"`
	}
	r := w.ask("UG", w.bossToken, http.MethodGet, "/api/v1/onboarding", nil)
	if r.status != 200 {
		w.t.Fatalf("the list of countries: %d %s", r.status, r.body)
	}
	r.into(w.t, &in)
	out := map[string]listed{}
	for _, c := range in.Countries {
		out[c.Code] = c
	}
	return out
}

func (w *world) act(code, action, dataRules string) {
	w.t.Helper()
	if r := w.ask("UG", w.bossToken, http.MethodPost, "/api/v1/onboarding/"+code+"/"+action, map[string]string{"dataRules": dataRules}); r.status != 200 {
		w.t.Fatalf("%s %s: %d %s", action, code, r.status, r.body)
	}
}

func (w *world) boss() string { return w.bossToken }

func (w *world) startHost() { w.hostCmd = w.start(w.hostEnv, "countryhost", "run") }

func (w *world) stopHost() { stop(w.hostCmd) }

// gatewayOf is the process that answers for a country now.
func (w *world) gatewayOf(code string) int {
	out, _ := exec.Command("pgrep", "-f", "^"+w.bin+"/gateway$").Output()
	for _, line := range strings.Fields(string(out)) {
		var pid int
		_, _ = fmt.Sscan(line, &pid)
		for _, at := range w.environmentOf(pid) {
			if strings.HasPrefix(at, `EDIFY_COUNTRY={"code":"`+code+`"`) {
				return pid
			}
		}
	}
	return 0
}

func (w *world) environmentOf(pid int) []string {
	raw, _ := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
	return strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
}

// as makes t the test that fails, until the function it returns is called.
func (w *world) as(t *testing.T) func() {
	before := w.t
	w.t = t
	return func() { w.t = before }
}
