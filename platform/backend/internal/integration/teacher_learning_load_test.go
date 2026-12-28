//go:build integration

package integration

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

// What teacher online learning takes over 30,000 teachers in a country of
// about 15,000 schools (tools/audit/grow_schools.sql makes one). It only runs
// when asked, with EDIFY_LEARNING_LOAD=1 and the grown copy as the database,
// and with EDIFY_TEST_PAGE_CACHE naming a Redis to measure the pages kept
// there.
func TestTeacherLearningOverThirtyThousandTeachers(t *testing.T) {
	if os.Getenv("EDIFY_LEARNING_LOAD") == "" {
		t.Skip("EDIFY_LEARNING_LOAD is not set")
	}
	r := startLearning(t, "capacity", "0")
	if n := r.text(`SELECT count(*)::text FROM school`); len(n) < 5 {
		t.Fatalf("only %s schools: grow the copy first", n)
	}
	r.exec(`WITH place AS (SELECT id, district_id, row_number() OVER (ORDER BY id) - 1 AS n, count(*) OVER () AS total FROM school WHERE deleted_at IS NULL AND closed_at IS NULL),
 made AS (INSERT INTO teacher_learning.teacher (number, country_id, name, email, source, district_id, may_write, created_at, updated_at)
   SELECT 'LOAD-' || i, $1::uuid, (ARRAY['Grace', 'Peter', 'Sarah', 'Moses', 'Ruth', 'David', 'Esther'])[1 + i % 7] || ' Loadtest' || i, 'load' || i || '@example.test', 'form', p.district_id, false, now(), now()
   FROM generate_series(1, 30000) i JOIN place p ON p.n = i % p.total RETURNING id, number, substr(number, 6)::int AS i),
 linked AS (INSERT INTO teacher_learning.teacher_school (teacher_id, school_id, starts_on) SELECT m.id, p.id, current_date FROM made m JOIN place p ON p.n = m.i % p.total)
 INSERT INTO teacher_learning.application (reference, cohort_id, country_id, teacher_id, status, decided_at, onboarding, onboarded_on, started_on, last_active_on, percent, score, completed_on, created_at, updated_at)
 SELECT m.number, $2::uuid, $1::uuid, m.id, CASE WHEN m.i % 10 = 0 THEN 'received' ELSE 'approved' END, now(), CASE WHEN m.i % 10 = 0 THEN '' WHEN m.i % 10 < 4 THEN 'awaiting' ELSE 'enrolled' END,
   CASE WHEN m.i % 10 >= 4 THEN current_date - 20 END, CASE WHEN m.i % 10 >= 5 THEN current_date - 19 END, CASE WHEN m.i % 10 >= 5 THEN current_date - (m.i % 30) END, CASE WHEN m.i % 10 >= 8 THEN 100 WHEN m.i % 10 >= 5 THEN 40 END,
   CASE WHEN m.i % 10 >= 8 THEN 40 + m.i % 60 END, CASE WHEN m.i % 10 >= 8 THEN current_date - 2 END, now() - (m.i % 60) * interval '1 day', now() FROM made m`, r.uganda, r.cohort)
	r.exec(`ANALYZE teacher_learning.teacher; ANALYZE teacher_learning.application; ANALYZE teacher_learning.teacher_school`)
	say := func(what string, limit time.Duration, list []time.Duration) {
		slices.Sort(list)
		p95 := list[(len(list)*95+99)/100-1]
		verdict := "met"
		if p95 > limit {
			verdict = "NOT MET"
		}
		t.Logf("%-40s n=%-4d median %-9s p95 %-9s limit %-6s %s", what, len(list), list[len(list)/2].Round(100*time.Microsecond), p95.Round(100*time.Microsecond), limit, verdict)
	}
	timed := func(do func()) time.Duration {
		begun := time.Now()
		do()
		return time.Since(begun)
	}
	page := func(who, path string) func() {
		return func() {
			if got := r.page(who, path); strings.HasPrefix(got, "refused") {
				t.Fatalf("%s: %s", path, shorten(got))
			}
		}
	}
	for _, p := range []struct {
		name, who, path string
		limit           time.Duration
	}{
		{"dashboard", "otc", "/dashboard", 500 * time.Millisecond},
		{"dashboard, Regional Vice President", "rvp", learningRoot + "/dashboard", 500 * time.Millisecond},
		{"registrations", "otc", learningRoot + "/registrations", 500 * time.Millisecond},
		{"onboarding", "otc", learningRoot + "/registrations?tab=onboarding", 500 * time.Millisecond},
		{"teachers", "otc", learningRoot + "/teachers", 500 * time.Millisecond},
		{"schools", "otc", learningRoot + "/schools", 500 * time.Millisecond},
		{"cohorts", "otc", learningRoot + "/courses?tab=cohorts", 500 * time.Millisecond},
		{"monitoring", "otc", learningRoot + "/monitoring", 500 * time.Millisecond},
		{"recommendations", "otc", learningRoot + "/monitoring?tab=recommendations", 500 * time.Millisecond},
		{"analytics, learning impact", "otc", learningRoot + "/analytics", 500 * time.Millisecond},
		{"analytics, countries", "otc", learningRoot + "/analytics?tab=countries", 500 * time.Millisecond},
		{"a CCEO's teachers", "cceo", learningRoot + "/teachers", 500 * time.Millisecond},
	} {
		first := timed(page(p.who, p.path))
		list := []time.Duration{}
		for range 20 {
			list = append(list, timed(page(p.who, p.path)))
		}
		t.Logf("%-40s first %s", p.name, first.Round(time.Millisecond))
		say(p.name+", again", p.limit, list)
	}
	// Each search is a new one, so none is answered from what was kept.
	searches, forms, plans := []time.Duration{}, []time.Duration{}, []time.Duration{}
	for i := range 30 {
		searches = append(searches, timed(page("otc", learningRoot+"/teachers?q="+url.QueryEscape(fmt.Sprintf("Loadtest%d", 1000+37*i)))))
		forms = append(forms, timed(func() {
			if status, _ := r.open(r.at); status != http.StatusOK {
				t.Fatalf("the form answers %d", status)
			}
		}))
		plans = append(plans, timed(func() {
			form, err := r.drawers.GetDrawer(r.ctx, authed(&screensv1.GetDrawerRequest{Path: meetingRoot + "/plan?kind=orientation"}, r.tokens["otc"]))
			if err != nil || form.Msg.GetRefusal() != "" {
				t.Fatalf("the scheduling form: %s", firstOf(form, err))
			}
		}))
	}
	say("a teacher search", 200*time.Millisecond, searches)
	say("the registration form", 2*time.Second, forms)
	say("the scheduling form, never kept", 100*time.Millisecond, plans)
	sent := []time.Duration{}
	for i := range 20 {
		v := r.form(fmt.Sprintf("New Teacher %d", i), fmt.Sprintf("new%d@example.test", i), "", "Hilltop Grace School")
		sent = append(sent, timed(func() { r.registers("You are registered", v) }))
	}
	say("a registration", time.Second, sent)
	after := []time.Duration{}
	for i := range 6 {
		r.registers("You are registered", r.form(fmt.Sprintf("Late Teacher %d", i), fmt.Sprintf("late%d@example.test", i), "", "Hilltop Grace School"))
		after = append(after, timed(page("otc", "/dashboard")))
	}
	say("dashboard just after a registration", 2*time.Second, after)
}
