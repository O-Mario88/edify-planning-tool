package readcache

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// quiet are columns that change without anything a page shows changing for
// anyone but the pages that read them: the sign-in's own bookkeeping. A save
// that sets only these leaves pages that do not name them alone; without
// this, every sign-in would empty the whole country's pages.
var quiet = map[string][]string{
	"user": {
		"last_login", "last_login_at", "failed_login_count", "failed_login_streak_started_at", "locked_until",
		"last_lockout_at", "lockout_cycle_count", "lockout_escalated", "last_seen_at", "last_seen_path",
		"last_seen_action", "last_seen_login_id", "online_since", "password_reset_token_hash", "password_reset_expires",
		"updated_at",
	},
}

const quietMark = "~quiet"

// uses is what one statement reads and writes, by table name.
type uses struct{ reads, writes []string }

// maxStatements bounds how many statements' uses are kept. The gateway's own
// statements are a few thousand; one built with values in its text is looked
// at each time instead.
const maxStatements = 20000

// catalogue knows the database's tables, and what its views, functions and
// triggers read and write, so that a statement's tables can be told from its
// text. It errs on the side of naming a table too many: a page is then built
// again when it need not have been, never kept when it should not.
type catalogue struct {
	schemas map[string]bool
	tables  map[string]bool
	// means is what naming a view or a function stands for.
	means map[string]uses
	// called are the names that are functions alone, which count only where
	// they are called; elsewhere those that only a schema's name leads to:
	// JOIN is a word of SQL besides being gateway_cluster_membership.join.
	called, elsewhere map[string]bool
	// follows is what else a write to a table changes, through its triggers;
	// goes is what a deleted row takes with it besides.
	follows, goes map[string][]string
	known         sync.Map
	kept          atomic.Int64
}

const relationsSQL = `
SELECT n.nspname, c.relname, c.relkind::text,
       CASE WHEN c.relkind IN ('v', 'm') THEN pg_get_viewdef(c.oid) ELSE '' END
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f') AND n.nspname NOT LIKE 'pg\_%' AND n.nspname NOT IN ('information_schema', 'gateway_changes', 'gateway_summaries')`

const functionsSQL = `
SELECT n.nspname, p.proname, coalesce(p.prosrc, '') || ' ' || coalesce(pg_get_function_sqlbody(p.oid), ''), p.provolatile = 'v'
FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace JOIN pg_language l ON l.oid = p.prolang
WHERE n.nspname NOT LIKE 'pg\_%' AND n.nspname NOT IN ('information_schema', 'gateway_changes', 'gateway_summaries') AND l.lanname IN ('sql', 'plpgsql')`

const followsSQL = `
SELECT c.relname, p.proname, false FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_proc p ON p.oid = t.tgfoid
WHERE NOT t.tgisinternal
UNION
SELECT parent.relname, child.relname, true FROM pg_constraint k
JOIN pg_class parent ON parent.oid = k.confrelid JOIN pg_class child ON child.oid = k.conrelid
WHERE k.contype = 'f' AND k.confdeltype IN ('c', 'n', 'd')`

type function struct {
	schema, name, body string
	volatile           bool
}

func loadCatalogue(ctx context.Context, pool *pgxpool.Pool) (*catalogue, error) {
	c := &catalogue{schemas: map[string]bool{}, tables: map[string]bool{}, means: map[string]uses{},
		follows: map[string][]string{}, goes: map[string][]string{}}
	views := map[string]string{}
	rows, err := pool.Query(ctx, relationsSQL)
	if err != nil {
		return nil, fmt.Errorf("readcache: reading the tables: %w", err)
	}
	var schema, name, kind, text string
	if _, err := pgx.ForEachRow(rows, []any{&schema, &name, &kind, &text}, func() error {
		schema, name = strings.ToLower(schema), strings.ToLower(name)
		c.schemas[schema] = true
		if kind == "v" || kind == "m" {
			views[name] += " " + text
		}
		// A view's own name is kept too: a materialized one is written by
		// its refresh.
		c.tables[name] = true
		return nil
	}); err != nil {
		return nil, fmt.Errorf("readcache: reading the tables: %w", err)
	}
	var functions []function
	rows, err = pool.Query(ctx, functionsSQL)
	if err != nil {
		return nil, fmt.Errorf("readcache: reading the functions: %w", err)
	}
	var f function
	if _, err := pgx.ForEachRow(rows, []any{&schema, &f.name, &f.body, &f.volatile}, func() error {
		c.schemas[strings.ToLower(schema)] = true
		f.schema, f.name = strings.ToLower(schema), strings.ToLower(f.name)
		functions = append(functions, f)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("readcache: reading the functions: %w", err)
	}
	var after string
	var deleted bool
	next, gone := map[string][]string{}, map[string][]string{}
	rows, err = pool.Query(ctx, followsSQL)
	if err != nil {
		return nil, fmt.Errorf("readcache: reading what a save sets off: %w", err)
	}
	if _, err := pgx.ForEachRow(rows, []any{&name, &after, &deleted}, func() error {
		if deleted {
			gone[strings.ToLower(name)] = append(gone[strings.ToLower(name)], strings.ToLower(after))
			return nil
		}
		next[strings.ToLower(name)] = append(next[strings.ToLower(name)], strings.ToLower(after))
		return nil
	}); err != nil {
		return nil, fmt.Errorf("readcache: reading what a save sets off: %w", err)
	}
	c.settle(views, functions, next, gone)
	return c, nil
}

// settle works out what each view, function and write comes to, following
// one to the next until nothing is added.
func (c *catalogue) settle(views map[string]string, functions []function, next, gone map[string][]string) {
	c.called, c.elsewhere = map[string]bool{}, map[string]bool{}
	named := map[string]bool{}
	for name := range views {
		named[name] = true
	}
	for _, f := range functions {
		if !named[f.name] {
			c.called[f.name], c.elsewhere[f.name] = true, true
		}
	}
	for _, f := range functions {
		named[f.name] = true
		if f.schema == "public" {
			delete(c.elsewhere, f.name)
		}
	}
	for name := range named {
		c.means[name] = uses{}
	}
	for range 12 {
		grew := false
		add := func(name string, found uses) {
			have := c.means[name]
			reads, writes := union(have.reads, found.reads), union(have.writes, found.writes)
			if len(reads) != len(have.reads) || len(writes) != len(have.writes) {
				grew = true
				c.means[name] = uses{reads: reads, writes: writes}
			}
		}
		for name, text := range views {
			add(name, uses{reads: c.read(text, true).reads})
		}
		for _, f := range functions {
			found := c.read(f.body, true)
			if f.volatile && slices.Contains(words(f.body), "execute") {
				// The statement it runs is put together as it goes: any
				// table it names may be the one it writes.
				found.writes = union(found.writes, found.reads)
			}
			if !f.volatile {
				found.writes = nil
			}
			add(f.name, found)
		}
		for table, afters := range next {
			var all []string
			for _, after := range afters {
				if m, ok := c.means[after]; ok {
					all = union(all, m.writes)
				}
			}
			if merged := union(c.follows[table], all); len(merged) != len(c.follows[table]) {
				grew = true
				c.follows[table] = merged
			}
		}
		for table, children := range gone {
			all := c.goes[table]
			for _, child := range children {
				all = union(all, []string{child}, c.follows[child], c.goes[child])
			}
			if len(all) != len(c.goes[table]) {
				grew = true
				c.goes[table] = all
			}
		}
		if !grew {
			break
		}
	}
	c.known.Clear()
	c.kept.Store(0)
}

// of is what a statement reads and writes.
func (c *catalogue) of(sql string) uses {
	if found, ok := c.known.Load(sql); ok {
		return found.(uses) //nolint:forcetypeassert // only uses are stored
	}
	found := c.read(sql, false)
	if c.kept.Load() < maxStatements {
		c.known.Store(sql, found)
		c.kept.Add(1)
	}
	return found
}

// meant is what the word at i stands for when it names a view or calls a
// function. inside is for the body of one, whose own schema may go unsaid.
func (c *catalogue) meant(w []string, i int, inside bool) (uses, bool) {
	m, ok := c.means[w[i]]
	if !ok || c.called[w[i]] && (i+1 >= len(w) || w[i+1] != "(") ||
		!inside && c.elsewhere[w[i]] && (i == 0 || w[i-1] != ".") {
		return uses{}, false
	}
	return m, true
}

func (c *catalogue) read(sql string, inside bool) uses {
	w := words(sql)
	reads, writes := map[string]bool{}, map[string]bool{}
	mark := func(into map[string]bool, names []string) {
		for _, n := range names {
			into[n] = true
		}
	}
	for i, word := range w {
		if word == "." || i > 0 && w[i-1] == "." && (i < 2 || !c.schemas[w[i-2]]) {
			continue
		}
		if m, ok := c.meant(w, i, inside); ok {
			mark(reads, m.reads)
			mark(writes, m.writes)
		}
		if c.tables[word] {
			reads[word] = true
			for _, column := range quiet[word] {
				// updated_at is on every table, so naming it says nothing.
				if column != "updated_at" && slices.Contains(w, column) {
					reads[word+quietMark] = true
				}
			}
		}
		table, at := c.written(w, i)
		if table == "" {
			continue
		}
		if word == "update" && onlyQuiet(table, w[at+1:]) {
			writes[table+quietMark] = true
			continue
		}
		writes[table] = true
		if len(quiet[table]) > 0 {
			writes[table+quietMark] = true
		}
		mark(writes, c.follows[table])
		if word == "from" || word == "truncate" {
			mark(writes, c.goes[table])
		}
	}
	return uses{reads: sorted(reads), writes: sorted(writes)}
}

// written is the table the statement beginning at word i writes, and where
// its name stands.
func (c *catalogue) written(w []string, i int) (string, int) {
	before := ""
	if i > 0 {
		before = w[i-1]
	}
	at := i + 1
	switch w[i] {
	case "update":
		if before == "for" || before == "key" || before == "do" || before == "on" || before == "before" || before == "after" || before == "or" {
			return "", 0
		}
	case "into", "truncate", "refresh":
	case "from":
		if before != "delete" {
			return "", 0
		}
	default:
		return "", 0
	}
	for at < len(w) && (w[at] == "only" || w[at] == "table" || w[at] == "materialized" || w[at] == "view" || w[at] == "concurrently") {
		at++
	}
	if at+2 < len(w) && w[at+1] == "." {
		at += 2
	}
	if at < len(w) && c.tables[w[at]] {
		return w[at], at
	}
	return "", 0
}

// onlyQuiet is whether an update of table sets nothing but its quiet
// columns. rest is the statement after the table's name.
func onlyQuiet(table string, rest []string) bool {
	columns := quiet[table]
	if len(columns) == 0 {
		return false
	}
	set := slices.Index(rest, "set")
	if set < 0 || set > 2 {
		return false
	}
	depth, naming, some := 0, true, false
	for _, word := range rest[set+1:] {
		switch word {
		case "(":
			if naming {
				return false // SET (a, b) = …: not looked into
			}
			depth++
		case ")":
			depth--
		case ",":
			naming = depth == 0 || naming
		case "where", "from", "returning":
			if depth == 0 {
				return some
			}
		default:
			if naming {
				if !slices.Contains(columns, word) {
					return false
				}
				naming, some = false, true
			}
		}
	}
	return some
}

// words is a statement's names, dots, commas and brackets in order, in small
// letters. Texts in quotes and remarks are left out.
func words(sql string) []string {
	var out []string
	for i := 0; i < len(sql); {
		ch := sql[i]
		switch {
		case ch == '\'':
			for i++; i < len(sql); i++ {
				if sql[i] == '\'' {
					if i+1 < len(sql) && sql[i+1] == '\'' {
						i++
						continue
					}
					break
				}
			}
			i++
		case ch == '-' && i+1 < len(sql) && sql[i+1] == '-':
			for i < len(sql) && sql[i] != '\n' {
				i++
			}
		case ch == '/' && i+1 < len(sql) && sql[i+1] == '*':
			end := strings.Index(sql[i+2:], "*/")
			if end < 0 {
				return out
			}
			i += end + 4
		case ch == '"':
			end := strings.IndexByte(sql[i+1:], '"')
			if end < 0 {
				return out
			}
			out = append(out, strings.ToLower(sql[i+1:i+1+end]))
			i += end + 2
		case ch == '_' || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z':
			start := i
			for i < len(sql) && (sql[i] == '_' || sql[i] >= 'a' && sql[i] <= 'z' || sql[i] >= 'A' && sql[i] <= 'Z' || sql[i] >= '0' && sql[i] <= '9') {
				i++
			}
			out = append(out, strings.ToLower(sql[start:i]))
		case ch == '.' || ch == ',' || ch == '(' || ch == ')':
			out = append(out, string(ch))
			i++
		default:
			i++
		}
	}
	return out
}

func union(sets ...[]string) []string {
	all := map[string]bool{}
	for _, set := range sets {
		for _, s := range set {
			all[s] = true
		}
	}
	return sorted(all)
}

func sorted(set map[string]bool) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}
