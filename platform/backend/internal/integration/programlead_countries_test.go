//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/encoding/protojson"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/doorlink"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/frontdoor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programlead"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/readcache"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// neighbours are the five other countries, each with a copy of its own.
var neighbours = []struct{ code, name, currency, zone, dial string }{
	{"KE", "Kenya", "KES", "Africa/Nairobi", "254"}, {"RW", "Rwanda", "RWF", "Africa/Kigali", "250"}, {"ET", "Ethiopia", "ETB", "Africa/Addis_Ababa", "251"},
	{"TZ", "Tanzania", "TZS", "Africa/Dar_es_Salaam", "255"}, {"MW", "Malawi", "MWK", "Africa/Blantyre", "265"},
}

// aFrontDoor is the real front door over a database of its own, with the six
// countries open. shut stops it.
func aFrontDoor(t *testing.T) (address string, store *frontdoor.Store, shut func()) {
	t.Helper()
	ctx := context.Background()
	name := fmt.Sprintf("edify_door_%d_test", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	cfg := admin.Config().Copy()
	cfg.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		_, _ = admin.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)")
	})
	if store, err = frontdoor.NewStore(ctx, pool, strings.Repeat("p", 32)); err != nil {
		t.Fatal(err)
	}
	open := func(s homecountry.Settings) {
		if err := store.Register(ctx, s, "http://"+s.Code+".gateway.test", "http://"+s.Code+".web.test", copyKey(s.Code)); err != nil {
			t.Fatal(err)
		}
	}
	open(homecountry.Current())
	for _, n := range neighbours {
		open(homecountry.Settings{Code: n.code, Name: n.name, Currency: n.currency, TimeZone: n.zone, DialCode: n.dial, Bounds: homecountry.Bounds{MinLat: -20, MaxLat: 20, MinLng: 20, MaxLng: 50}})
	}
	s := httptest.NewServer((&frontdoor.Door{Store: store, Logger: slog.New(slog.DiscardHandler)}).Handler())
	t.Cleanup(s.Close)
	return s.URL, store, s.Close
}

func copyKey(code string) string { return strings.Repeat(strings.ToLower(code)+"-key-", 6) }

// The Regional Program Lead reads six countries kept in six databases: each
// with its own figures and their time, a silent one said to be silent, and
// one outside the region not at all (RPL-53).
func TestCountriesKeptInTheirOwnDatabasesAreReadTogether(t *testing.T) {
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
	send := func(code string, p frontdoor.Program) {
		t.Helper()
		link := doorlink.New(config.Door{URL: address, Key: copyKey(code)}, gateway, logger).WithProgram(func(context.Context) (*frontdoor.Program, error) { return &p, nil })
		if err := link.SendTotals(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
	half := int64(500)
	kenya := frontdoor.Program{Schools: 1200, Core: 60, WithVisit: 900, Assessed: 800, Compared: 500, Improved: 300, Declined: 50, SSASum: 480000, SSABefore: 250000, SSANow: 280000, Due: 400, DueDone: 100, Expected: 900, VisitsRequired: 2400, VisitsCovered: 2000, Attention: 333, PriorityTenths: &half}
	send("KE", kenya)
	send("RW", frontdoor.Program{Schools: 700, Core: 20, WithVisit: 700, Due: 100, DueDone: 95, VisitsRequired: 1400, VisitsCovered: 1400, Attention: 11})
	send("MW", frontdoor.Program{Schools: 98765})
	// Tanzania's copy is an older one that sends no program figures.
	if err := store.SetTotal(r.ctx, "TZ", time.Now(), frontdoor.Figures{FY: "2027", Schools: 5}); err != nil {
		t.Fatal(err)
	}

	program := programlead.NewService(gateway, time.Now, regional.NewService(gateway, time.Now))
	link := doorlink.New(config.Door{URL: address, Key: copyKey("UG")}, gateway, logger).WithProgram(program.Figures)
	program.Others = link
	p := auth.Principal{Account: auth.Account{UserID: r.ids["rpl"], ActiveRole: r.text(`SELECT active_role FROM "user" WHERE id = $1`, r.ids["rpl"])}}
	dashboard := func(query string) string {
		t.Helper()
		q, _ := url.ParseQuery(query)
		blocks, ok, err := program.Overview(r.ctx, p, q)
		if err != nil || !ok {
			t.Fatalf("the dashboard: %v %v", ok, err)
		}
		raw, _ := protojson.Marshal(&screensv1.GetPageResponse{Blocks: blocks})
		return string(raw)
	}
	page := func(path, query string) string {
		t.Helper()
		q, _ := url.ParseQuery(query)
		out, _, err := program.Build(r.ctx, p, path, q)
		if err != nil {
			t.Fatalf("%s?%s: %v", path, query, err)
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

	here := r.text(`SELECT count(*)::text FROM school s WHERE s.deleted_at IS NULL AND s.closed_at IS NULL AND s.operational_status <> 'closed'`)
	whole := dashboard("")
	has("the dashboard", whole, "Uganda", "Kenya", "Rwanda", "Ethiopia", "Tanzania", "1,200", "700", "Its own figures, as of", "Not sent yet", "left out of every total")
	never("the dashboard", whole, "Malawi", "98765", "98,765")
	var n int
	if _, err := fmt.Sscan(here, &n); err != nil {
		t.Fatal(err)
	}
	// Every country's schools, those that keep their own copy included, add
	// up to the region's.
	var table struct {
		Blocks []struct {
			Table struct {
				Rows []struct {
					Cells []struct{ Text string } `json:"cells"`
				} `json:"rows"`
			} `json:"table"`
		} `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(page(programlead.Root+"/figures/attention", "by=country")), &table); err != nil {
		t.Fatal(err)
	}
	sum := 0
	for _, b := range table.Blocks {
		for _, row := range b.Table.Rows {
			if m, err := strconv.Atoi(strings.ReplaceAll(row.Cells[1].Text, ",", "")); err == nil {
				sum += m
			}
		}
	}
	if sum != n+1200+700 {
		t.Errorf("the region's schools come to %d, want %d", sum, n+1200+700)
	}
	// With pages kept, the dashboard is still made anew each time: nothing
	// here hears of what another copy sends next.
	if kept != nil {
		made := 0
		for range 2 {
			if _, err := readcache.Do(readcache.With(r.ctx, kept), "countries-test:"+r.region, func(ctx context.Context) (bool, error) {
				made++
				_, ok, err := program.Overview(ctx, p, url.Values{})
				return ok, err
			}); err != nil {
				t.Fatal(err)
			}
		}
		if made != 2 {
			t.Errorf("a dashboard with other copies' figures was kept: made %d times", made)
		}
	}
	// A choice that would divide a country's year leaves it out and says so.
	has("a month's dashboard", dashboard("view=analysis&month=1"), "Left out: it sends its whole year")
	has("Kenya alone", dashboard("country=KE"), "1,200", "50%")
	never("Kenya alone", dashboard("country=KE"), "Rwanda</", "left out of every total")

	// Records are read where they are kept.
	const at = programlead.Root
	has("figures by country", page(at+"/figures/execution", ""), "Kenya", "Not sent yet")
	has("Kenya by Program Lead", page(at+"/figures/execution", "country=KE&by=lead"), "Sign in to Edify and choose Kenya")
	has("Kenya's oversight", page(at+"/oversight", "country=KE"), "Sign in to Edify and choose Kenya")
	has("everyone's oversight", page(at+"/oversight", ""), "Kenya", "Its records are in its own copy")
	has("the priorities", page(at+"/figures/priorities", ""), "Countries with their own copy of Edify", "50%")

	// What this copy sends is what its own dashboard shows, and names nobody.
	mine, err := program.Figures(r.ctx)
	if err != nil || mine == nil {
		t.Fatalf("Uganda's figures: %v %v", mine, err)
	}
	if mine.Schools != int64(n) {
		t.Errorf("Uganda sends %d schools, not %d", mine.Schools, n)
	}
	if err := link.SendTotals(r.ctx); err != nil {
		t.Fatal(err)
	}

	// With the front door away, the last figures stand with their time; a
	// copy that never heard says that it cannot reach them.
	shut()
	time.Sleep(5100 * time.Millisecond)
	has("the dashboard with the door away", dashboard(""), "1,200", "Its own figures, as of")
	fresh := programlead.NewService(gateway, time.Now, regional.NewService(gateway, time.Now))
	fresh.Others = doorlink.New(config.Door{URL: address, Key: copyKey("UG")}, gateway, logger)
	program = fresh
	has("a new copy with the door away", dashboard(""), "Cannot be reached just now")
}
