//go:build integration

package integration

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// What the Regional Program Lead's pages take over a country of about 15,000
// schools (tools/audit/grow_schools.sql makes one). It only runs when asked,
// with EDIFY_PROGRAM_LOAD=1 and the grown copy as the database, and with
// EDIFY_TEST_PAGE_CACHE naming a Redis to measure the pages kept there.
func TestTheProgramPagesOverFifteenThousandSchools(t *testing.T) {
	if os.Getenv("EDIFY_PROGRAM_LOAD") == "" {
		t.Skip("EDIFY_PROGRAM_LOAD is not set")
	}
	r, school := startProgram(t)
	if n := r.text(`SELECT count(*)::text FROM school`); len(n) < 5 {
		t.Fatalf("only %s schools: grow the copy first", n)
	}
	took := func(who, path string) time.Duration {
		begun := time.Now()
		if got := r.page(who, path); strings.HasPrefix(got, "refused") {
			t.Fatalf("%s: %s", path, shorten(got))
		}
		return time.Since(begun)
	}
	say := func(what string, limit time.Duration, list []time.Duration) {
		slices.Sort(list)
		p95 := list[(len(list)*95+99)/100-1]
		verdict := "met"
		if p95 > limit {
			verdict = "NOT MET"
		}
		t.Logf("%-46s n=%-4d median %-9s p95 %-9s limit %-6s %s", what, len(list), list[len(list)/2].Round(100*time.Microsecond), p95.Round(100*time.Microsecond), limit, verdict)
	}
	const root = "/regional/program"
	pages := []struct {
		name, path string
		limit      time.Duration
	}{
		{"dashboard", "/dashboard", 500 * time.Millisecond},
		{"dashboard, analysis", "/dashboard?view=analysis", 500 * time.Millisecond},
		{"a country by Program Lead", root + "/figures/execution?country=UG&by=lead", 300 * time.Millisecond},
		{"a country by sub-region", root + "/figures/planning?country=UG&by=sub_region", 300 * time.Millisecond},
		{"a country by school", root + "/figures/attention?country=UG&by=school", 300 * time.Millisecond},
		{"oversight, planning", root + "/oversight?tab=planning", 250 * time.Millisecond},
		{"oversight, execution", root + "/oversight?tab=execution", 250 * time.Millisecond},
		{"oversight, SSA", root + "/oversight?tab=ssa", 250 * time.Millisecond},
		{"oversight, clusters", root + "/oversight?tab=clusters", 250 * time.Millisecond},
		{"follow-ups", root + "/follow-ups", 250 * time.Millisecond},
		{"one school's record", root + "/records/school-" + school, 250 * time.Millisecond},
	}
	for _, p := range pages {
		first := took("rpl", p.path)
		list := []time.Duration{}
		for range 20 {
			list = append(list, took("rpl", p.path))
		}
		t.Logf("%-46s first %s", p.name, first.Round(time.Millisecond))
		say(p.name+", again", p.limit, list)
	}
	saves := []time.Duration{}
	for i := range 30 {
		begun := time.Now()
		r.saves("rpl", root+"/follow-ups/new?about=school:"+school+"&issue=package&from="+root+"/oversight", map[string]string{"ask": "correct", "to": r.ids["cd"], "title": fmt.Sprintf("Load %d", i), "gap": "No visit.", "action": "Plan it.", "expected": "Planned", "urgency": "high", "due_date": r.day(10)})
		saves = append(saves, time.Since(begun))
	}
	say("sending a follow-up", 500*time.Millisecond, saves)
	// The first look after a save reads the country again.
	list := []time.Duration{}
	for range 6 {
		r.saves("rpl", root+"/follow-ups/new?about=school:"+school+"&issue=package&from="+root+"/oversight", map[string]string{"ask": "correct", "to": r.ids["cd"], "title": "Load again", "gap": "No visit.", "action": "Plan it.", "expected": "Planned", "urgency": "high", "due_date": r.day(10)})
		list = append(list, took("rpl", "/dashboard"))
	}
	say("dashboard just after a save", 2*time.Second, list)
	// Twenty at once, as a regional meeting would open it.
	var mu sync.Mutex
	var all sync.WaitGroup
	many := []time.Duration{}
	for i := range 20 {
		all.Add(1)
		go func() {
			defer all.Done()
			for j := range 10 {
				d := took("rpl", pages[(i+j)%len(pages)].path)
				mu.Lock()
				many = append(many, d)
				mu.Unlock()
			}
		}()
	}
	all.Wait()
	say("twenty readers at once, mixed pages", 500*time.Millisecond, many)
}
