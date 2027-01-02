package readcache

import (
	"slices"
	"testing"
)

func testCatalogue() *catalogue {
	c := &catalogue{schemas: map[string]bool{"public": true, "gateway_x": true}, tables: map[string]bool{}, means: map[string]uses{}, follows: map[string][]string{}, goes: map[string][]string{}}
	for _, table := range []string{"activity", "school", "user", "cluster", "notification", "activity_school", "busy"} {
		c.tables[table] = true
	}
	c.settle(map[string]string{"busy": "SELECT 1 FROM activity a"},
		[]function{
			{schema: "gateway_x", name: "deliver", body: "INSERT INTO notification (id) VALUES (1)", volatile: true},
			{schema: "public", name: "tally", body: "SELECT count(*) FROM school"},
			{name: "after_school", body: "BEGIN UPDATE cluster SET n = 1; RETURN NEW; END", volatile: true},
			{schema: "public", name: "any_of", body: "BEGIN EXECUTE format('DELETE FROM %I', t) FROM cluster; END", volatile: true},
			{schema: "public", name: "outer_one", body: "SELECT deliver()", volatile: true},
			{schema: "gateway_x", name: "join", body: "INSERT INTO cluster (id) VALUES (1)", volatile: true},
		},
		map[string][]string{"school": {"after_school"}}, map[string][]string{"activity": {"activity_school"}})
	return c
}

func TestWhatAStatementReadsAndWrites(t *testing.T) {
	c := testCatalogue()
	for sql, want := range map[string]uses{
		`SELECT a.id FROM activity a JOIN "user" u ON u.id = a.user_id`: {reads: []string{"activity", "user"}},
		`SELECT u.last_seen_at FROM "user" u`:                           {reads: []string{"user", "user~quiet"}},
		// A column that has a table's name, and a word in a text or a remark.
		`SELECT s.cluster, 'activity' FROM public.school s -- notification`: {reads: []string{"school"}},
		`WITH x AS (SELECT 1 FROM busy) SELECT * FROM x`:                    {reads: []string{"activity", "busy"}},
		// JOIN and a column are not the function of that name; its call is.
		`SELECT a.join FROM activity a JOIN (SELECT id FROM school) s ON s.id = a.id`: {reads: []string{"activity", "school"}},
		`SELECT gateway_x.join($1)`:                                             {writes: []string{"cluster"}},
		`SELECT tally FROM activity`:                                            {reads: []string{"activity"}},
		`SELECT tally()`:                                                        {reads: []string{"school"}},
		`UPDATE activity SET status = 'x' WHERE id = $1`:                        {reads: []string{"activity"}, writes: []string{"activity"}},
		`DELETE FROM ONLY public.activity a WHERE a.id = $1`:                    {reads: []string{"activity"}, writes: []string{"activity", "activity_school"}},
		`UPDATE school SET name = 'x'`:                                          {reads: []string{"school"}, writes: []string{"cluster", "school"}},
		`SELECT id FROM school FOR UPDATE`:                                      {reads: []string{"school"}},
		`SELECT id FROM school s FOR NO KEY UPDATE OF s`:                        {reads: []string{"school"}},
		`SELECT * FROM gateway_x.deliver($1)`:                                   {writes: []string{"notification"}},
		`SELECT outer_one()`:                                                    {writes: []string{"notification"}},
		`SELECT any_of('q')`:                                                    {reads: []string{"cluster"}, writes: []string{"cluster"}},
		`UPDATE "user" SET last_seen_at = $2, updated_at = now() WHERE id = $1`: {reads: []string{"user"}, writes: []string{"user~quiet"}},
		`UPDATE "user" SET active_role = $2, updated_at = $3 WHERE id = $1`:     {reads: []string{"user"}, writes: []string{"user", "user~quiet"}},
		`INSERT INTO cluster (id) VALUES ($1) ON CONFLICT (id) DO UPDATE SET id = excluded.id`: {
			reads: []string{"cluster"}, writes: []string{"cluster"}},
	} {
		got := c.of(sql)
		// What a save also changes may be more than it says; never less.
		if !contains(got.writes, want.writes) || len(want.writes) == 0 && len(got.writes) > 0 {
			t.Errorf("%s\n writes %v, want %v", sql, got.writes, want.writes)
		}
		for _, table := range want.reads {
			if !slices.Contains(got.reads, table) && table != "user~quiet" {
				t.Errorf("%s\n reads %v, want %v", sql, got.reads, want.reads)
			}
		}
		if len(want.writes) == 0 && !slices.Equal(got.reads, want.reads) {
			t.Errorf("%s\n reads %v, want %v", sql, got.reads, want.reads)
		}
	}
	if got := c.of(`UPDATE "user" SET last_seen_at = $2 WHERE id = $1`); slices.Contains(got.writes, "user") {
		t.Errorf("noting that somebody was seen must not change the pages that name them: %v", got.writes)
	}
}

func contains(all, some []string) bool {
	for _, s := range some {
		if !slices.Contains(all, s) {
			return false
		}
	}
	return true
}

func TestWhichPagesAreKept(t *testing.T) {
	for _, path := range []string{"/dashboard", "/my-plan", "/team-planning-oversight/", "/clusters/c1", "/projects/p1"} {
		if policyOf(path).Keep == 0 {
			t.Errorf("%s should be kept", path)
		}
	}
	for _, path := range []string{"/disbursements", "/fund-approvals", "/accounts/partner-payments/", "/budget", "/loans", "/settings",
		"/admin-panel/users", "/leave/approvals", "/ia/verification/", "/pl/review-queue", "/projects/capacity/withdraw",
		"/planning/visit-requests", "/calendar/events", "/dashboard/pl-send-urgent-action", "/support", "/unknown"} {
		if policyOf(path).Keep != 0 {
			t.Errorf("%s must always be read as it stands", path)
		}
	}
}
