//go:build integration

package countrybuild_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/countrybuild"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/installation"
)

const password = "made-up-for-this-test-only-0123456789"

// server opens the test server. The blank database (EDIFY_TEST_BLANK_DATABASE,
// platform/deploy/country/make-blank.sh) is cloned, never written to.
func server(t *testing.T) *countrybuild.Builder {
	t.Helper()
	url, blank := os.Getenv("EDIFY_TEST_ADMIN_DATABASE_URL"), os.Getenv("EDIFY_TEST_BLANK_DATABASE")
	if url == "" || blank == "" {
		t.Skip("EDIFY_TEST_ADMIN_DATABASE_URL and EDIFY_TEST_BLANK_DATABASE are not set")
	}
	b, err := countrybuild.New(config.Config{Env: config.Test}, url, blank)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// zz and zy are countries that do not exist: nothing about them is in the
// code, which is the point.
func spec(code, name, currency string) countrybuild.Spec {
	return countrybuild.Spec{
		Settings: homecountry.Settings{Code: code, Name: name, Currency: currency, TimeZone: "Africa/Kigali", DialCode: "999",
			Bounds: homecountry.Bounds{MinLat: -3, MaxLat: 0, MinLng: 28, MaxLng: 31}, HeadOfficeDistricts: []string{"Alpha"}},
		Languages: []string{"en", "fr"}, Levels: countrybuild.Levels{Region: "Province", SubCounty: "Sector", Parish: "Cell"},
		Places:     []countrybuild.Place{{"North", "Alpha", "One", "Cell 1"}, {"North", "Alpha", "One", "Cell 2"}, {"North", "Beta", "", ""}, {"South", "Gamma", "One", ""}},
		FirstAdmin: countrybuild.Person{Name: "Test Admin", Email: "admin@" + strings.ToLower(code) + ".test"},
	}
}

func drop(t *testing.T, b *countrybuild.Builder, codes ...string) {
	t.Helper()
	conn := open(t, b.AdminURL)
	for _, code := range codes {
		if _, err := conn.Exec(context.Background(), `DROP DATABASE IF EXISTS `+countrybuild.Database(code)+` WITH (FORCE)`); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(context.Background(), `DROP ROLE IF EXISTS `+countrybuild.Role(code)); err != nil {
			t.Fatal(err)
		}
	}
}

func open(t *testing.T, url string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

func adminURL(b *countrybuild.Builder, code string) string {
	cut := strings.LastIndex(b.AdminURL, "/")
	rest := ""
	if q := strings.Index(b.AdminURL[cut:], "?"); q >= 0 {
		rest = b.AdminURL[cut+q:]
	}
	return b.AdminURL[:cut+1] + countrybuild.Database(code) + rest
}

func one[T any](t *testing.T, conn *pgx.Conn, sql string, args ...any) T {
	t.Helper()
	var v T
	if err := conn.QueryRow(context.Background(), sql, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return v
}

func TestTwoCountriesAreMadeAndKeptApart(t *testing.T) {
	b := server(t)
	ctx := context.Background()
	drop(t, b, "ZZ", "ZY")
	t.Cleanup(func() { drop(t, b, "ZZ", "ZY") })
	var steps []string
	for _, s := range []countrybuild.Spec{spec("ZZ", "Testland", "ZZD"), spec("ZY", "Côte d'Essai", "ZYD")} {
		made, err := b.Build(ctx, s, password+s.Settings.Code, func(x string) { steps = append(steps, x) })
		if err != nil {
			t.Fatal(err)
		}
		if made.Existed || made.Invitation == "" {
			t.Errorf("%s: %+v", s.Settings.Code, made)
		}
	}
	if len(steps) < 6 {
		t.Errorf("steps: %v", steps)
	}

	zz := open(t, adminURL(b, "ZZ"))
	for sql, want := range map[string]string{
		`SELECT string_agg(code || ' ' || name || ' ' || state || ' ' || roles_source, ',') FROM country_registry.country`:                                    "ZZ Testland active existing_profile",
		`SELECT currency_code || ' ' || time_zone FROM country_registry.country_config_version`:                                                               "ZZD Africa/Kigali",
		`SELECT string_agg(name || '|' || country, ',' ORDER BY name) FROM region`:                                                                            "North|Testland,South|Testland",
		`SELECT (SELECT count(*) FROM district) || ' ' || (SELECT count(*) FROM sub_county) || ' ' || (SELECT count(*) FROM parish)`:                          "3 2 2",
		`SELECT string_agg(local_label, ',' ORDER BY level) FROM country_registry.admin_unit_type WHERE canonical_type IN ('region', 'sub_county', 'parish')`: "Province,Sector,Cell",
		`SELECT count(*)::text FROM country_registry.admin_unit`:                                                                                              "9",
		`SELECT string_agg(DISTINCT country, ',') FROM fiscal_year_planning_policy`:                                                                           "Testland",
		`SELECT string_agg(DISTINCT country_code, ',') FROM bt_policy`:                                                                                        "ZZ",
		`SELECT email || ' ' || status || ' ' || active_role FROM "user"`:                                                                                     "admin@zz.test pending_invited Admin",
		`SELECT count(*)::text FROM cost_setting`:                                                                                                             "0",
		`SELECT column_default FROM information_schema.columns WHERE table_name = 'cluster_action' AND column_name = 'country_code'`:                          "'ZZ'::text",
	} {
		if got := one[string](t, zz, sql); got != want {
			t.Errorf("%s\n got %q\nwant %q", sql, got, want)
		}
	}

	// A school is given its country, whatever adds it.
	if _, err := zz.Exec(ctx, `INSERT INTO school SELECT (jsonb_populate_record(NULL::school, '{"id": "zzschool", "school_id": "ZZ-1", "name": "Alpha Primary",
  "school_type": "client", "created_at": "2026-12-01T00:00:00Z", "updated_at": "2026-12-01T00:00:00Z"}'::jsonb
  || (SELECT jsonb_object_agg(column_name, CASE WHEN data_type = 'boolean' THEN 'false'::jsonb WHEN data_type IN ('integer', 'bigint', 'double precision', 'numeric') THEN '0'::jsonb
      WHEN data_type = 'jsonb' THEN '[]'::jsonb ELSE '""'::jsonb END) FROM information_schema.columns WHERE table_name = 'school' AND is_nullable = 'NO'
      AND column_name NOT IN ('id', 'school_id', 'name', 'school_type', 'created_at', 'updated_at')))).*`); err != nil {
		t.Fatal(err)
	}
	if got := one[string](t, zz, `SELECT c.code FROM country_registry.school_country s JOIN country_registry.country c ON c.id = s.country_id WHERE s.school_id = 'zzschool'`); got != "ZZ" {
		t.Errorf("the school is in %q", got)
	}

	// The database refuses to become anything else.
	for name, sql := range map[string]string{
		"a second country":         `INSERT INTO country_registry.country (id, code, name, created_by, updated_by) VALUES (gen_random_uuid(), 'UG', 'Uganda', 'x', 'x')`,
		"another country's region": `INSERT INTO region (id, name, country, created_at, updated_at) VALUES ('x', 'Central', 'Uganda', now(), now())`,
		"another country's person": `UPDATE staff_profile SET country = 'Uganda'`,
		"another seal":             `UPDATE country_registry.installation SET country_code = 'UG'`,
		"no seal":                  `DELETE FROM country_registry.installation`,
		"another code":             `UPDATE country_registry.country SET code = 'KE'`,
		"a school with no country": `DELETE FROM country_registry.school_country`,
		"a school in two":          `INSERT INTO country_registry.school_country SELECT school_id, country_id, current_date + 1, NULL, 'import', 'x', now() FROM country_registry.school_country`,
	} {
		if _, err := zz.Exec(ctx, sql); err == nil {
			t.Errorf("the database accepted %s", name)
		}
	}

	// Each copy's sign-in opens its own database and nobody else's.
	for _, from := range []string{"ZZ", "ZY"} {
		own, err := b.URL(from, password+from)
		if err != nil {
			t.Fatal(err)
		}
		conn := open(t, own)
		if err := installation.Matches(ctx, conn, homecountry.Current()); !errors.Is(err, installation.ErrWrongDatabase) {
			t.Errorf("%s's database passed as Uganda's: %v", from, err)
		}
		if _, err := conn.Exec(ctx, `SET default_transaction_read_only = off; UPDATE country_registry.installation SET country_code = 'UG'`); err == nil {
			t.Errorf("%s's copy changed its seal", from)
		}
		other := map[string]string{"ZZ": "ZY", "ZY": "ZZ"}[from]
		stray := strings.Replace(own, countrybuild.Database(from), countrybuild.Database(other), 1)
		if c, err := pgx.Connect(ctx, stray); err == nil {
			_ = c.Close(ctx)
			t.Errorf("%s's copy opened %s's database", from, other)
		}
	}

	// Asked again, it finds the database and leaves it; asked for other
	// settings, it refuses.
	made, err := b.Build(ctx, spec("ZZ", "Testland", "ZZD"), password+"ZZ", func(string) {})
	if err != nil || !made.Existed || made.Invitation != "" {
		t.Errorf("again: %+v, %v", made, err)
	}
	if _, err := b.Build(ctx, spec("ZZ", "Testland", "USD"), password+"ZZ", func(string) {}); !errors.Is(err, installation.ErrWrongDatabase) {
		t.Errorf("other settings: %v", err)
	}

	// A lost link is replaced once, and never after the password is set.
	first := one[int](t, zz, `SELECT count(*)::int FROM user_invitation WHERE revoked_at IS NULL`)
	if token, err := b.Reinvite(ctx, "ZZ"); err != nil || token == "" || first != 1 ||
		one[int](t, zz, `SELECT count(*)::int FROM user_invitation WHERE revoked_at IS NULL`) != 1 {
		t.Errorf("reinviting: %q, %v", token, err)
	}
	if _, err := zz.Exec(ctx, `UPDATE "user" SET status = 'active'`); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Reinvite(ctx, "ZZ"); err == nil {
		t.Error("an administrator who has a password was given a new link")
	}
	// An update of the platform is followed by putting the country back.
	if _, err := zz.Exec(ctx, `ALTER TABLE cluster_leadership.cluster_action ALTER COLUMN country_code SET DEFAULT 'UG'`); err != nil {
		t.Fatal(err)
	}
	if err := b.Refresh(ctx, spec("ZZ", "Testland", "ZZD").Settings); err == nil {
		// Clean fixes the dial code and case only, so the settings match.
		if got := one[string](t, zz, `SELECT column_default FROM information_schema.columns WHERE table_name = 'cluster_action' AND column_name = 'country_code'`); got != "'ZZ'::text" {
			t.Errorf("after an update: %s", got)
		}
	} else {
		t.Error(err)
	}
}

func TestABuildThatStoppedIsStartedAgain(t *testing.T) {
	b := server(t)
	ctx := context.Background()
	drop(t, b, "ZX")
	t.Cleanup(func() { drop(t, b, "ZX") })
	stopped, cancel := context.WithCancel(ctx)
	_, err := b.Build(stopped, spec("ZX", "Halfway", "ZXD"), password, func(x string) {
		if strings.HasPrefix(x, "Adding") {
			cancel()
		}
	})
	if err == nil {
		t.Fatal("the build was not stopped")
	}
	made, err := b.Build(ctx, spec("ZX", "Halfway", "ZXD"), password, func(string) {})
	if err != nil || made.Existed || made.Invitation == "" {
		t.Errorf("again: %+v, %v", made, err)
	}
}

func TestADatabaseWithRecordsIsNeverCloned(t *testing.T) {
	b := server(t)
	var name string
	conn := open(t, b.AdminURL)
	if err := conn.QueryRow(context.Background(), `SELECT current_database()`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	other := *b
	other.Blank = name
	if err := other.MarkBlank(context.Background()); err == nil {
		t.Error("a database with records was marked blank")
	}
	if _, err := other.Build(context.Background(), spec("ZW", "Nowhere", "ZWD"), password, func(string) {}); err == nil {
		t.Error("a database that is not marked blank was cloned")
	}
}

// Outside development and tests, a server that holds another system is
// refused before anything is made on it.
func TestACountryIsNotMadeBesideAnotherSystem(t *testing.T) {
	b := server(t)
	ctx := context.Background()
	conn := open(t, b.AdminURL)
	const beside = "edify_beside_test"
	remove := func() { _, _ = conn.Exec(ctx, `DROP DATABASE IF EXISTS `+beside) }
	remove()
	t.Cleanup(remove)
	if _, err := conn.Exec(ctx, `CREATE DATABASE `+beside); err != nil {
		t.Fatal(err)
	}
	b.Shared = false
	if _, err := b.Build(ctx, spec("ZZ", "Testland", "ZZD"), password, func(string) {}); err == nil || !strings.Contains(err.Error(), beside) {
		t.Errorf("a country beside another system: %v", err)
	}
	if one[int](t, conn, `SELECT count(*)::int FROM pg_database WHERE datname = 'edify_country_zz'`) != 0 {
		t.Error("the country was made all the same")
	}
}
