// Command loadtest acts as many people at once on a local copy with made-up
// data, and says how long each kind of request took.
//
// Every person signs in once (a token this tool makes with the copy's own test
// secret), opens the pages of their role in turn with a pause between them, as
// a reader does, and now and then saves. It refuses any address but this
// machine's, and any database whose name does not end in _test.
//
//	EDIFY_JWT_SECRET=... EDIFY_DATABASE_URL=postgresql://.../edify_bulk_test \
//	  go run ./cmd/loadtest -gateway http://localhost:8091 -people 100 -for 30s
package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
)

const (
	pageCall   = "/edify.screens.v1.PageScreenService/GetPage"
	saveCall   = "/edify.screens.v1.PageDrawerService/SaveDrawer"
	homeCall   = "/edify.screens.v1.HomeScreenService/GetHome"
	schoolCall = "/edify.screens.v1.SchoolDirectoryScreenService/GetSchoolDirectory"
)

// opens are the pages a role spends its day on, most used first.
var opens = map[string][]string{
	"CCEO":                  {"/home", "/my-plan", "/schools", "/todos", "/dashboard", "/planning", "/calendar", "/clusters", "/my-targets"},
	"Program Lead":          {"/home", "/dashboard", "/team-planning-oversight/", "/todos", "/fund-approvals", "/core-schools-oversight/", "/team-performance/"},
	"CountryDirector":       {"/home", "/country-planning-oversight/", "/todos", "/country-planning-oversight/?view=execution", "/partner-oversight/", "/budget"},
	"ImpactAssessment":      {"/home", "/ia/dashboard/", "/ia/verification/", "/ssa/verification/", "/schools", "/todos"},
	"Accountant":            {"/home", "/disbursements", "/todos", "/accounts/partner-payments/"},
	"RegionalVicePresident": {"/home", "/dashboard", "/todos"},
	"HumanResources":        {"/home", "/dashboard", "/todos"},
	"Admin":                 {"/home", "/dashboard", "/admin-panel/users"},
}

type person struct{ id, role, token string }

type took struct {
	what  string
	code  int
	spent time.Duration
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "loadtest:", err)
		os.Exit(1)
	}
}

func run() error {
	gateway := flag.String("gateway", "http://localhost:8091", "the local gateway")
	people := flag.Int("people", 50, "people at once")
	lasts := flag.Duration("for", 30*time.Second, "how long they work")
	pause := flag.Duration("pause", 4*time.Second, "the average pause between two pages")
	name := flag.String("name", "", "what to call the run in the result")
	out := flag.String("out", "", "append the result to this file, one JSON line a run")
	flag.Parse()
	at, err := url.Parse(*gateway)
	if err != nil || !slices.Contains([]string{"localhost", "127.0.0.1"}, at.Hostname()) {
		return errors.New("only a gateway on this machine is tested")
	}
	secret, database := os.Getenv("EDIFY_JWT_SECRET"), os.Getenv("EDIFY_DATABASE_URL")
	where, err := url.Parse(database)
	if err != nil || secret == "" || !strings.HasSuffix(where.Path, "_test") {
		return errors.New("set EDIFY_JWT_SECRET, and EDIFY_DATABASE_URL to a made-up database whose name ends in _test")
	}
	ctx := context.Background()
	staff, schools, err := readPeople(ctx, database, secret)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{MaxIdleConns: *people * 2, MaxIdleConnsPerHost: *people * 2}}
	end := time.Now().Add(*lasts)
	var mu sync.Mutex
	var all []took
	var wait sync.WaitGroup
	for i := range *people {
		who := staff[i%len(staff)]
		wait.Go(func() {
			// People do not all start in the same instant.
			time.Sleep(rand.N(*pause))
			var mine []took
			for n := i; time.Now().Before(end); n++ {
				mine = append(mine, step(client, *gateway, who, n))
				time.Sleep(*pause/2 + rand.N(*pause))
			}
			mu.Lock()
			all = append(all, mine...)
			mu.Unlock()
		})
	}
	wait.Wait()
	return report(*name, *people, schools, *lasts, all, *out)
}

// readPeople are the copy's active accounts of the roles above, field staff
// most often, as they are in life.
func readPeople(ctx context.Context, database, secret string) ([]person, int, error) {
	db, err := pgx.Connect(ctx, database)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = db.Close(ctx) }()
	var schools int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM school WHERE deleted_at IS NULL`).Scan(&schools); err != nil {
		return nil, 0, err
	}
	rows, err := db.Query(ctx, `SELECT id, active_role FROM "user" WHERE deleted_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, 0, err
	}
	var out []person
	var p person
	_, err = pgx.ForEachRow(rows, []any{&p.id, &p.role}, func() error {
		if opens[p.role] == nil {
			return nil
		}
		now := time.Now()
		p.token, err = jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
			"sub": p.id, "activeRole": p.role, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()}).SignedString([]byte(secret))
		out = append(out, p)
		return err
	})
	if err == nil && len(out) == 0 {
		err = errors.New("nobody to act as")
	}
	// Mixed roles from the first few people on, the same mix every run.
	mix := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // an order, not a secret
	mix.Shuffle(len(out), func(a, b int) { out[a], out[b] = out[b], out[a] })
	return out, schools, err
}

// step is one thing a person does: mostly the next page, one time in twenty a
// Country Director's saved calendar event.
func step(client *http.Client, gateway string, who person, n int) took {
	if who.role == "CountryDirector" && n%5 == 4 {
		day := time.Now().AddDate(0, 3, n%60).Format(time.DateOnly)
		return call(client, gateway+saveCall, "save: calendar event", who.token, map[string]any{"path": "/calendar/events",
			"values": map[string]string{"title": fmt.Sprintf("Load test %d", n), "start_date": day}})
	}
	mine := opens[who.role]
	path, more, _ := strings.Cut(mine[n%len(mine)], "?")
	switch path {
	case "/home":
		return call(client, gateway+homeCall, "/home", who.token, map[string]any{})
	case "/schools":
		return call(client, gateway+schoolCall, "/schools", who.token, map[string]any{"page": 1 + n%4})
	}
	query := map[string]string{}
	if asked, err := url.ParseQuery(more); err == nil {
		for k := range asked {
			query[k] = asked.Get(k)
		}
	}
	what := path
	if more != "" {
		what += "?" + more
	}
	if path == "/dashboard" {
		what += " (" + who.role + ")"
	}
	return call(client, gateway+pageCall, what, who.token, map[string]any{"path": path, "query": query, "desktop": n%3 == 0})
}

func call(client *http.Client, address, what, token string, body any) took {
	sent, err := json.Marshal(body)
	if err != nil {
		return took{what: what}
	}
	request, err := http.NewRequest(http.MethodPost, address, bytes.NewReader(sent))
	if err != nil {
		return took{what: what}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	start := time.Now()
	answer, err := client.Do(request)
	if err != nil {
		return took{what: what, spent: time.Since(start)}
	}
	defer func() { _ = answer.Body.Close() }()
	_, err = io.Copy(io.Discard, answer.Body)
	code := answer.StatusCode
	if err != nil {
		code = 0
	}
	return took{what: what, code: code, spent: time.Since(start)}
}

type line struct {
	What   string         `json:"what"`
	Count  int            `json:"count"`
	Failed int            `json:"failed"`
	Codes  map[string]int `json:"failure_codes,omitempty"`
	P50    float64        `json:"p50_ms"`
	P95    float64        `json:"p95_ms"`
	P99    float64        `json:"p99_ms"`
}

func report(name string, people, schools int, lasts time.Duration, all []took, out string) error {
	kinds := map[string][]took{"all": all}
	for _, t := range all {
		kinds[t.what] = append(kinds[t.what], t)
	}
	lines := []line{}
	for what, list := range kinds {
		lines = append(lines, summed(what, list))
	}
	slices.SortFunc(lines, func(a, b line) int { return cmp.Or(cmp.Compare(b.P95, a.P95), strings.Compare(a.What, b.What)) })
	fmt.Printf("%s: %d people, %d schools, %s\n%-52s %6s %6s %8s %8s %8s\n", name, people, schools, lasts, "request", "count", "failed", "p50 ms", "p95 ms", "p99 ms")
	for _, l := range lines {
		fmt.Printf("%-52s %6d %6d %8.0f %8.0f %8.0f\n", l.What, l.Count, l.Failed, l.P50, l.P95, l.P99)
	}
	if out == "" {
		return nil
	}
	file, err := os.OpenFile(out, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644) //nolint:gosec // the path is the tester's own
	if err != nil {
		return err
	}
	err = json.NewEncoder(file).Encode(map[string]any{"run": name, "people": people, "schools": schools, "seconds": lasts.Seconds(),
		"at": time.Now().UTC().Format(time.RFC3339), "requests_per_second": float64(len(all)) / lasts.Seconds(), "requests": lines})
	return errors.Join(err, file.Close())
}

func summed(what string, list []took) line {
	l := line{What: what, Count: len(list), Codes: map[string]int{}}
	spent := make([]time.Duration, 0, len(list))
	for _, t := range list {
		spent = append(spent, t.spent)
		if t.code != http.StatusOK {
			l.Failed++
			l.Codes[fmt.Sprint(t.code)]++
		}
	}
	slices.Sort(spent)
	at := func(share float64) float64 {
		if len(spent) == 0 {
			return 0
		}
		return float64(spent[min(int(share*float64(len(spent))), len(spent)-1)].Microseconds()) / 1000
	}
	l.P50, l.P95, l.P99 = at(0.5), at(0.95), at(0.99)
	return l
}
