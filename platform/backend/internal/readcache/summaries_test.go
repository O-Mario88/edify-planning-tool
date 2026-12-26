package readcache

import (
	"bytes"
	"context"
	"os"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestAnAnswerIsTheSameAfterPacking(t *testing.T) {
	set := &rowset{
		fields: []pgconn.FieldDescription{{Name: "id", DataTypeOID: 25, Format: 1, TypeModifier: -1}, {Name: "né", DataTypeOID: 1700, TypeModifier: 655366}},
		cells:  [][]byte{[]byte("a"), nil, {}, []byte("12.50")},
	}
	raw := set.pack()
	back, err := unpack(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(namesOf(back), namesOf(set)) || back.fields[1].TypeModifier != 655366 || back.fields[0].Format != 1 {
		t.Errorf("fields %+v", back.fields)
	}
	if !slices.EqualFunc(back.cells, set.cells, func(a, b []byte) bool { return (a == nil) == (b == nil) && bytes.Equal(a, b) }) {
		t.Errorf("cells %q, want %q", back.cells, set.cells)
	}
	// Cut or lengthened anywhere it is refused, never read as something else.
	for n := range raw {
		if _, err := unpack(raw[:n]); err == nil {
			t.Errorf("cut at %d of %d it was read", n, len(raw))
		}
	}
	if _, err := unpack(append(slices.Clone(raw), 0)); err == nil {
		t.Error("with a byte more it was read")
	}
}

func namesOf(s *rowset) []string {
	var out []string
	for _, f := range s.fields {
		out = append(out, f.Name)
	}
	return out
}

func keyed(t *testing.T, c *Cache, sql string, args ...any) string {
	t.Helper()
	key, ok := c.keepable(ForPage(context.Background()), sql, args)
	if !ok {
		t.Fatalf("not kept: %s %v", sql, args)
	}
	return key
}

func TestTheSameQuestionHasOneKey(t *testing.T) {
	c := &Cache{prefix: "edify:test:UG:"}
	c.tables.Store(testCatalogue())
	const in = `SELECT id FROM school WHERE id = ANY($1) AND name <> ALL($2)`
	want := keyed(t, c, in, []string{"a", "b"}, []string{"x", "y"})
	if keyed(t, c, in, []string{"b", "a"}, []string{"x", "y"}) != want {
		t.Error("the order of a list asked = ANY of made another question")
	}
	for name, args := range map[string][]any{
		"another member":     {[]string{"a", "c"}, []string{"x", "y"}},
		"one member":         {[]string{"ab"}, []string{"x", "y"}},
		"a member twice":     {[]string{"a", "b", "b"}, []string{"x", "y"}},
		"none":               {[]string{}, []string{"x", "y"}},
		"no list":            {[]string(nil), []string{"x", "y"}},
		"another list order": {[]string{"a", "b"}, []string{"y", "x"}},
	} {
		if keyed(t, c, in, args...) == want {
			t.Errorf("%s: the same key", name)
		}
	}
	// A list whose places count is told apart by its order.
	const placed = `SELECT o.n FROM unnest($1::varchar[]) o(n) JOIN school s ON s.id = o.n WHERE s.id = ANY($1)`
	if keyed(t, c, placed, []string{"a", "b"}) == keyed(t, c, placed, []string{"b", "a"}) {
		t.Error("the order of an unnested list was passed over")
	}
	if keyed(t, c, `SELECT id FROM school WHERE id = $1`, "1") == keyed(t, c, `SELECT id FROM school WHERE id = $1`, 1) {
		t.Error("a text and a number are one key")
	}
}

func TestOnlySteadyQuestionsAreKept(t *testing.T) {
	c := &Cache{}
	c.tables.Store(testCatalogue())
	for sql, want := range map[string]bool{
		`SELECT count(*) FROM activity a JOIN school s ON s.id = a.school_id`: true,
		`WITH x AS (SELECT id FROM school) SELECT count(*) FROM x`:            true,
		`SELECT count(*) FROM activity WHERE at < now()`:                      false,
		`SELECT count(*) FROM activity WHERE at < CURRENT_DATE`:               false,
		`SELECT id FROM school ORDER BY random()`:                             false,
		`SELECT current_setting('edify.country'), id FROM school`:             false,
		`SELECT id FROM school FOR UPDATE`:                                    false,
		`UPDATE school SET name = 'x' RETURNING id`:                           false,
		`SELECT tally() FROM school`:                                          false,
		`SELECT id FROM busy`:                                                 false,
		`SELECT 1`:                                                            false,
	} {
		if got := c.steady(sql); got != want {
			t.Errorf("%s: kept %v, want %v", sql, got, want)
		}
	}
	// A question about this very moment is never asked twice.
	if _, ok := c.keepable(ForPage(context.Background()), `SELECT id FROM school WHERE at < $1`, []any{time.Unix(1, 5)}); ok {
		t.Error("a question about a moment was kept")
	}
	// Nor is one asked outside a page that may be kept.
	if _, ok := c.keepable(context.Background(), `SELECT id FROM school`, nil); ok {
		t.Error("a question of no page was kept")
	}
}

// The database's log and the gateway's catalogue must pass over the same
// columns: a summary would otherwise stand longer than a page's copy.
func TestTheLogPassesOverTheSameColumns(t *testing.T) {
	raw, err := os.ReadFile("../../../deploy/db/summary_roles.sql")
	if err != nil {
		t.Fatal(err)
	}
	list := regexp.MustCompile(`(?s)ALL \(ARRAY\[(.*?)\]`).FindSubmatch(raw)
	if list == nil {
		t.Fatal("the list is not in summary_roles.sql")
	}
	var there []string
	for _, m := range regexp.MustCompile(`'(\w+)'`).FindAllSubmatch(list[1], -1) {
		there = append(there, string(m[1]))
	}
	here := slices.Clone(quiet["user"])
	slices.Sort(there)
	slices.Sort(here)
	if !slices.Equal(there, here) {
		t.Errorf("the log passes over %v, the catalogue %v", there, here)
	}
}
