//go:build integration

package countryhost

import (
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
)

const (
	meetingsPage  = "/regional/meetings"
	learningPage  = "/teacher-learning"
	structurePage = "/regional/structure"
)

// teach files teachers approved on every cohort of a copy.
func (a at) teach(n int) {
	a.w.t.Helper()
	a.w.exec(a.database, fmt.Sprintf(`WITH made AS (
  INSERT INTO teacher_learning.teacher (number, country_id, name, email, source, may_write, consent_at, district_id, created_at, updated_at)
  SELECT '%[1]s-T-' || i, (SELECT id FROM country_registry.country WHERE code = '%[1]s'), 'Private%[1]s Teacher ' || i, 'private%[1]s.' || i || '@example.test', 'officer', false, now(), (SELECT id FROM district ORDER BY id LIMIT 1), now(), now()
  FROM generate_series(1, %[2]d) i RETURNING id, country_id, number)
 INSERT INTO teacher_learning.application (reference, cohort_id, country_id, teacher_id, status, decided_at, onboarding, created_at, updated_at)
 SELECT m.number || '-A', h.id, m.country_id, m.id, 'approved', now(), 'awaiting', now(), now() FROM made m CROSS JOIN teacher_learning.cohort h`, a.code, n))
}

func (a at) soon(what, want, statement string, args ...any) {
	a.w.t.Helper()
	got := ""
	end := time.Now().Add(40 * time.Second)
	for time.Now().Before(end) {
		if got = a.sql(statement, args...); got == want {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	a.w.t.Fatalf("%s: %s: %q, want %q", a.code, what, got, want)
}

func (a at) is(what, want, statement string, args ...any) {
	a.w.t.Helper()
	if got := a.sql(statement, args...); got != want {
		a.w.t.Errorf("%s: %s: %q, want %q", a.code, what, got, want)
	}
}

func (a at) refused(who, path string, values map[string]string, words string) {
	a.w.t.Helper()
	r := a.w.ask(a.code, a.tokens[who], http.MethodPost, "/edify.screens.v1.PageDrawerService/SaveDrawer", map[string]any{"path": path, "values": values})
	if !strings.Contains(string(r.body), words) || strings.Contains(string(r.body), `"saved":true`) {
		a.w.t.Errorf("%s: %s as %s: %.300s, want %q", a.code, path, who, r.body, words)
	}
}

func (a at) shows(who, path string, words ...string) {
	a.w.t.Helper()
	text := a.page(who, path)
	for _, word := range words {
		if !strings.Contains(text, word) {
			a.w.t.Errorf("%s: %s as %s does not say %q: %.1500s", a.code, path, who, word, text)
		}
	}
}

func kampala(t *testing.T) *time.Location {
	t.Helper()
	zone, err := time.LoadLocation("Africa/Kampala")
	if err != nil {
		t.Fatal(err)
	}
	return zone
}

func (a at) home() string {
	return a.sql(`SELECT id::text FROM country_registry.country WHERE code = $1`, a.code)
}

func (a at) region(countries ...string) string {
	a.w.t.Helper()
	a.save("admin", structurePage+"/region", map[string]string{"name": "East Africa", "code": "EA"})
	id := a.sql(`SELECT id::text FROM org_structure.region WHERE code = 'EA'`)
	a.save("admin", structurePage+"/countries", map[string]string{"region_id": id, "countries": strings.Join(countries, ",")})
	return id
}

func jarOf(t *testing.T) http.CookieJar {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return jar
}

var secrets = regexp.MustCompile(`name="(key|stamp)" value="([^"]+)"`)

// registers fills in a country's public registration form. The country's web
// hands it to its gateway, which is asked here itself.
func (a at) registers(link, name, email string) {
	a.w.t.Helper()
	for _, set := range a.w.environmentOf(a.w.gatewayOf(a.code)) {
		if address, found := strings.CutPrefix(set, "EDIFY_HTTP_ADDR="); found {
			link = "http://" + address + link[strings.Index(link, "/learn/"):]
		}
	}
	read := func(res *http.Response, err error) string {
		a.w.t.Helper()
		if err != nil {
			a.w.t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		raw, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK {
			a.w.t.Fatalf("%s answers %d: %.900s", link, res.StatusCode, raw)
		}
		return html.UnescapeString(string(raw))
	}
	browser := &http.Client{Jar: jarOf(a.w.t)}
	v := url.Values{"name": {name}, "email": {email}, "school": {"Hilltop Grace School"}, "district": {a.sql(`SELECT id FROM district ORDER BY id LIMIT 1`)}, "post": {"teacher"}, "consent": {"on"}, "write": {"on"}}
	for _, m := range secrets.FindAllStringSubmatch(read(browser.Get(link)), -1) {
		v.Set(m[1], m[2])
	}
	time.Sleep(3100 * time.Millisecond) // sooner than anybody can fill it in is refused
	if page := read(browser.PostForm(link, v)); !strings.Contains(page, "You are registered") {
		a.w.t.Fatalf("registering in %s: %.900s", a.code, page)
	}
}

func (a at) appointsManager(region string) {
	a.w.t.Helper()
	a.hire("tolm", "Tolm Regional", "OnlineTrainingCoordinator", "ugdistrict")
	a.save("admin", structurePage+"/appoint", map[string]string{"region_id": region, "position": "online_training_coordinator", "person": a.sql(`SELECT id FROM "user" WHERE name = 'Tolm Regional'`), "kind": "substantive", "starts_on": time.Now().In(kampala(a.w.t)).Format(time.DateOnly)})
}

// readied gives Uganda's own database what it has at cutover: its places, and
// itself in the registry of countries.
func (a at) readied() {
	a.w.t.Helper()
	a.w.exec(a.database, `INSERT INTO region (id, name, country, created_at, updated_at) VALUES ('ugregion', 'Central', 'Uganda', now(), now())`)
	a.w.exec(a.database, `INSERT INTO district SELECT (jsonb_populate_record(NULL::district, (SELECT jsonb_object_agg(column_name,
  CASE WHEN data_type = 'boolean' THEN 'false'::jsonb WHEN data_type IN ('integer', 'bigint', 'double precision', 'numeric') THEN '0'::jsonb WHEN data_type LIKE 'timestamp%' THEN to_jsonb(now())
    WHEN data_type IN ('jsonb', 'ARRAY') THEN '[]'::jsonb ELSE '""'::jsonb END) FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'district' AND is_nullable = 'NO')
  || jsonb_build_object('id', 'ugdistrict', 'name', 'Mukono', 'region_id', 'ugregion'))).*`)
	conn, err := pgx.Connect(a.w.ctx, a.w.at(a.database))
	if err != nil {
		a.w.t.Fatal(err)
	}
	if err := pgx.BeginFunc(a.w.ctx, conn, func(tx pgx.Tx) error {
		_, err := country.SeedLegacy(a.w.ctx, tx, "test")
		return err
	}); err != nil {
		a.w.t.Fatal(err)
	}
	_ = conn.Close(a.w.ctx)
}

// Three countries, each with its own copy, share a cohort and its
// orientation. It is planned once and counted once, each country's people
// stay in its own copy, and one that was away catches up without repeats.
func TestCountriesShareACohortAndItsOrientation(t *testing.T) {
	w := newWorld(t)
	tokens := w.openAll([]sample{samples[0], samples[2]})
	copies := map[string]at{"UG": {w, "UG", w.uganda, map[string]string{"admin": w.boss()}}}
	for _, code := range []string{"RW", "ZZ"} {
		copies[code] = at{w, code, "edify_country_" + strings.ToLower(code), map[string]string{"admin": tokens[code]}}
	}
	ug, rw, zed := copies["UG"], copies["RW"], copies["ZZ"]

	ug.readied()
	id := func(code string) string {
		return ug.sql(`SELECT id::text FROM country_registry.country WHERE code = $1`, code)
	}
	// Nobody registered Zedland here: the front door says it has Edify now.
	ug.soon("Zedland is known", "draft", `SELECT state FROM country_registry.country WHERE code = 'ZZ'`)
	all := strings.Join([]string{id("UG"), id("RW"), id("ZZ")}, ",")
	region := ug.region(id("UG"), id("RW"), id("ZZ"))
	ug.appointsManager(region)
	for _, a := range []at{rw, zed} {
		a.hire("director", a.code+" Director", "CountryDirector", a.sql(`SELECT id FROM district ORDER BY id LIMIT 1`))
	}
	rw.region(rw.home())

	// The cohort reaches both, and says what keeps it from one of them.
	today := time.Now().In(kampala(t))
	ug.save("tolm", learningPage+"/courses/open", map[string]string{"from": "item:" + ug.sql(`SELECT id FROM activity_catalogue_item WHERE stable_code = 'EDTECH_FOUNDATIONS'`), "focus": "Teaching with technology", "pass": "50"})
	day := func(n int) string { return today.AddDate(0, 0, n).Format(time.DateOnly) }
	ug.save("tolm", learningPage+"/cohorts/new", map[string]string{"course": ug.sql(`SELECT id::text FROM teacher_learning.course`), "name": "First intake", "countries": all, "opens": day(0), "closes": day(30), "starts": day(0), "ends": day(90), "capacity": "0", "waitlist": "true", "unlisted": "true"})
	cohort := ug.sql(`SELECT id::text FROM teacher_learning.cohort`)
	ug.save("tolm", learningPage+"/cohorts/"+cohort+"/publish", map[string]string{"closes": day(30)})
	rw.soon("the cohort arrives", "open UG", `SELECT status || ' ' || origin FROM teacher_learning.cohort WHERE id::text = $1`, cohort)
	const told = `SELECT problem FROM teacher_learning.cohort_country x JOIN country_registry.country k ON k.id = x.country_id WHERE k.code = $1`
	ug.soon("why Zedland has no cohort", "Zedland is not in a region yet, in its own copy of Edify.", told, "ZZ")
	ug.shows("tolm", learningPage+"/cohorts/"+cohort, "Zedland is not in a region yet")
	zed.region(zed.home())
	zed.soon("the cohort arrives", "open UG", `SELECT status || ' ' || origin FROM teacher_learning.cohort WHERE id::text = $1`, cohort)
	ug.soon("Zedland's problem is over", "", told, "ZZ")

	// A teacher in Rwanda registers by Rwanda's own link.
	const link = `SELECT COALESCE(x.counts->>'link', '') FROM teacher_learning.cohort_country x JOIN country_registry.country k ON k.id = x.country_id WHERE k.code = 'RW'`
	w.eventually("Rwanda's link comes back", func() bool { return ug.sql(link) != "" })
	own := ug.sql(link)
	if !strings.HasPrefix(own, w.door+"/c/RW/") {
		t.Fatalf("Rwanda's registration link is %q", own)
	}
	rw.registers(own, "PrivateRW Applicant", "applicant@example.test")
	ug.is("Rwanda's teachers here", "0", `SELECT count(*)::text FROM teacher_learning.teacher`)
	ug.soon("Rwanda's registrations", "1", `SELECT COALESCE(x.counts->>'registered', '') FROM teacher_learning.cohort_country x JOIN country_registry.country k ON k.id = x.country_id WHERE k.code = 'RW'`)
	ug.teach(200)
	rw.teach(99)
	zed.teach(50)

	// Zedland's copy is away while the orientation is planned and moved.
	_ = w.hostCmd.Process.Signal(syscall.SIGSTOP) // or it would start Zedland's again
	t.Cleanup(func() { _ = w.hostCmd.Process.Signal(syscall.SIGCONT) })
	_ = syscall.Kill(w.gatewayOf("ZZ"), syscall.SIGKILL)
	when := time.Now().UTC().AddDate(0, 0, 21)
	for when.Weekday() == time.Saturday || when.Weekday() == time.Sunday {
		when = when.AddDate(0, 0, 1)
	}
	plan := map[string]string{"kind": "orientation", "item": ug.sql(`SELECT id FROM activity_catalogue_item WHERE stable_code = 'REGIONAL_ONLINE_ORIENTATION'`), "title": "Welcome online", "purpose": "How to begin", "day": when.Format(time.DateOnly), "time": "10:00", "minutes": "60", "zone": "Africa/Kampala",
		"mode": "online", "link": "https://meet.example.test/abc", "countries": all, "reminders": "1440,60", "groups": "is_registered,is_approved,directors", "course": ug.sql(`SELECT code FROM teacher_learning.course`), "cohort": ug.sql(`SELECT code FROM teacher_learning.cohort`)}
	ug.save("tolm", meetingsPage+"/plan", plan)
	meeting := ug.sql(`SELECT id::text FROM org_structure.online_session`)
	page := meetingsPage + "/" + meeting
	rw.soon("the orientation arrives", "1", `SELECT count(*)::text FROM org_structure.online_session WHERE id::text = $1 AND origin = 'UG'`, meeting)
	ug.save("tolm", page+"/move", map[string]string{"day": when.Format(time.DateOnly), "time": "11:00", "minutes": "45", "reason": "A clash"})
	// 11:00 in Kampala is an hour earlier on Rwanda's clocks.
	ug.shows("tolm", page, when.Format("2 Jan")+" 11:00", when.Format("2 Jan")+" 10:00")
	ug.save("tolm", page+"/send", nil)
	rw.soon("the new time arrives", "45", `SELECT minutes::text FROM org_structure.online_session WHERE id::text = $1`, meeting)
	const delivery = `SELECT x.delivery FROM org_structure.online_session_country x JOIN country_registry.country k ON k.id = x.country_id WHERE x.session_id::text = $1 AND k.code = $2`
	ug.soon("Rwanda has it", "sent", delivery, meeting, "RW")
	ug.is("Zedland does not", "waiting", delivery, meeting, "ZZ")

	_ = w.hostCmd.Process.Signal(syscall.SIGCONT)
	zed.soon("the orientation arrives late, once, as it is now", "1 45", `SELECT count(*) || ' ' || max(minutes) FROM org_structure.online_session`)
	ug.soon("Zedland has it", "sent", delivery, meeting, "ZZ")
	const people = `SELECT count(*)::text FROM org_structure.meeting_person WHERE removed_at IS NULL AND kind = 'teacher'`
	ug.is("teachers invited", "200", people)
	rw.soon("teachers invited", "100", people)
	zed.soon("teachers invited", "50", people)
	rw.is("the director is invited", "1", `SELECT count(*)::text FROM org_structure.meeting_person WHERE kind = 'staff'`)
	ug.soon("teachers invited elsewhere", "150", `SELECT sum(COALESCE((counts->>'teachers')::int, 0))::text FROM org_structure.online_session_country WHERE delivery <> 'here'`)

	// One activity, one budget: only where it was planned.
	ug.is("activities", "1", `SELECT count(*)::text FROM activity`)
	for _, a := range []at{rw, zed} {
		a.is("activities", "0", `SELECT count(*)::text FROM activity`)
		a.refused("director", page+"/move", map[string]string{"day": when.Format(time.DateOnly), "time": "12:00", "minutes": "45", "reason": "x"}, "")
		a.shows("director", page, "Welcome online")
	}

	// It is held. Each country marks its own people.
	ug.save("tolm", page+"/start", nil)
	marks := func(a at, who, state string, n int) {
		t.Helper()
		ids := a.sql(`SELECT string_agg(id::text, ',') FROM (SELECT id FROM org_structure.meeting_person WHERE kind = 'teacher' AND attendance = '' ORDER BY name LIMIT $1) x`, n)
		a.save(who, page+"/attendance", map[string]string{"ids": ids, "state": state})
	}
	rw.soon("it has started", "true", `SELECT (started_at IS NOT NULL)::text FROM org_structure.online_session`)
	zed.soon("it has started", "true", `SELECT (started_at IS NOT NULL)::text FROM org_structure.online_session`)
	marks(ug, "tolm", "present", 200)
	marks(rw, "director", "present", 100)
	marks(zed, "director", "present", 40)
	marks(zed, "director", "absent", 10)
	const came = `SELECT COALESCE(sum((counts->>'teachers_came')::int), 0)::text FROM org_structure.online_session_country`
	ug.soon("who came elsewhere", "140", came)
	ug.save("tolm", page+"/complete", map[string]string{"day": today.Format(time.DateOnly), "from": "00:01", "to": "00:02", "topics": "How to begin", "achieved": "All signed in"})
	for _, a := range []at{rw, zed} {
		a.soon("it is over", "completed", `SELECT status FROM org_structure.online_session`)
	}
	ug.is("one orientation", "1", `SELECT count(*)::text FROM org_structure.online_session WHERE status = 'completed'`)
	ug.shows("tolm", page, "340")

	// Handed over again, nothing is made twice.
	w.exec(ug.database, `UPDATE org_structure.online_session SET updated_at = now()`)
	w.sql(w.doorDB, `WITH x AS (UPDATE door.parcel SET taken = 0 RETURNING 1) SELECT count(*)::text FROM x`)
	time.Sleep(3 * time.Second)
	rw.is("orientations", "1", `SELECT count(*)::text FROM org_structure.online_session`)
	rw.is("teachers", "100", people)
	rw.is("told once", "1", `SELECT count(*)::text FROM notification WHERE source_event_type = 'meeting.for_country'`)

	// A second meeting is called off everywhere.
	plan["title"], plan["day"] = "Second look", when.AddDate(0, 0, 7).Format(time.DateOnly)
	ug.save("tolm", meetingsPage+"/plan", plan)
	second := ug.sql(`SELECT id::text FROM org_structure.online_session WHERE title = 'Second look'`)
	rw.soon("the second arrives", "planned", `SELECT status FROM org_structure.online_session WHERE id::text = $1`, second)
	ug.save("tolm", meetingsPage+"/"+second+"/cancel", map[string]string{"reason": "Nobody can come"})
	rw.soon("it is called off", "cancelled", `SELECT status FROM org_structure.online_session WHERE id::text = $1`, second)

	// The year's totals come too, and nobody's name went anywhere.
	ug.soon("Rwanda's year", "100", `SELECT COALESCE(max((t.figures->>'registered')::int), 0)::text FROM teacher_learning.country_total t JOIN country_registry.country k ON k.id = t.country_id WHERE k.code = 'RW'`)
	ug.shows("tolm", learningPage+"/dashboard", "350")
	if n := w.sql(w.doorDB, `SELECT count(*)::text FROM door.parcel WHERE body::text ILIKE '%private%' OR body::text LIKE '%@example.test%'`); n != "0" {
		t.Errorf("%s parcels name somebody", n)
	}
	for _, a := range []at{ug, rw, zed} {
		a.is("another country's teachers", "0", `SELECT count(*)::text FROM teacher_learning.teacher WHERE name NOT LIKE 'Private' || $1 || '%'`, a.code)
	}
}
