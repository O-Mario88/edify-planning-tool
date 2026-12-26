//go:build integration

package integration

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/poolgate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/readcache"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// anotherGateway is a gateway that has just started: nothing in memory, no
// Redis, only what the database keeps.
func anotherGateway(t *testing.T) (*pgxpool.Pool, *readcache.Cache) {
	t.Helper()
	cfg := gateway.Config()
	tracer := readcache.NewTracer(poolgate.New(8))
	cfg.ConnConfig.Tracer = tracer
	cfg.MaxConns = 8
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	c, err := readcache.Start(t.Context(), config.Config{Env: config.Test, Release: "integration"}, "memory,exact", pool, tracer, quiet)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	var running sync.WaitGroup
	running.Go(func() { c.Run(ctx) })
	t.Cleanup(func() { stop(); running.Wait(); pool.Close() })
	until(t, "the new gateway hears the changes", func() bool { r := c.Report(); return r.Sure && r.Feeding })
	// It reads at its start which summaries there are.
	time.Sleep(100 * time.Millisecond)
	return pool, c
}

func until(t *testing.T, what string, done func() bool) {
	t.Helper()
	for range 500 {
		if done() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("waited too long until", what)
}

// slowCount counts the schools of one type, and takes long enough over it for
// the answer to be kept in the database.
const slowCount = `SELECT (SELECT count(*) FROM school WHERE school_type = $1), (SELECT count(*) FROM generate_series(1, 2000000))`

func counted(t *testing.T, from schooldirectory.Querier, kind string) int {
	t.Helper()
	var n, _n int
	if err := from.QueryRow(readcache.ForPage(t.Context()), slowCount, kind).Scan(&n, &_n); err != nil {
		t.Fatal(err)
	}
	return n
}

func standingFor(t *testing.T, name string) int {
	t.Helper()
	var n int
	if err := admin.QueryRow(t.Context(), `SELECT count(*) FROM gateway_summaries.summary WHERE name = $1`, name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// aSchoolType gives one school a type of the test's own and puts it back.
func aSchoolType(t *testing.T) (id, kind string) {
	t.Helper()
	kind = fmt.Sprintf("t%d", time.Now().UnixNano()%1e9)
	var before *string
	if err := admin.QueryRow(t.Context(), `SELECT id, school_type FROM school ORDER BY id LIMIT 1`).Scan(&id, &before); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), `UPDATE school SET school_type = $2 WHERE id = $1`, id, before)
	})
	return id, kind
}

func TestASummaryStandsWhileNothingItWasMadeFromChanged(t *testing.T) {
	id, kind := aSchoolType(t)
	name := "test_" + kind
	pool, first := anotherGateway(t)
	if n := counted(t, first.Summaries(pool, name), kind); n != 0 {
		t.Fatalf("%d schools of a type nobody has", n)
	}
	until(t, "the summary is in the database", func() bool { return standingFor(t, name) == 1 })

	// Another table, and a save that was taken back, change nothing.
	if _, err := admin.Exec(t.Context(), `UPDATE cluster SET name = name`); err != nil {
		t.Fatal(err)
	}
	tx, err := admin.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), `UPDATE school SET school_type = $2 WHERE id = $1`, id, kind); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	pool2, second := anotherGateway(t)
	if n := counted(t, second.Summaries(pool2, name), kind); n != 0 || second.Report().Standing != 1 {
		t.Fatalf("after a restart: %d schools, %d answers from the database; want 0 and 1", n, second.Report().Standing)
	}

	// A save makes it fall, also for a gateway that was not running then.
	if _, err := admin.Exec(t.Context(), `UPDATE school SET school_type = $2 WHERE id = $1`, id, kind); err != nil {
		t.Fatal(err)
	}
	pool3, third := anotherGateway(t)
	if n := counted(t, third.Summaries(pool3, name), kind); n != 1 || third.Report().Standing != 0 {
		t.Fatalf("after a save: %d schools, %d answers from the database; want 1 and 0", n, third.Report().Standing)
	}
}

// A save that began before the figures were read and ended after is in
// neither: the summary must not stand.
func TestASummaryMadeDuringASaveDoesNotStand(t *testing.T) {
	id, kind := aSchoolType(t)
	name := "test_" + kind
	tx, err := admin.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(t.Context(), `UPDATE school SET school_type = $2 WHERE id = $1`, id, kind); err != nil {
		t.Fatal(err)
	}
	pool, first := anotherGateway(t)
	if n := counted(t, first.Summaries(pool, name), kind); n != 0 {
		t.Fatalf("%d schools before the save ended", n)
	}
	until(t, "the summary is in the database", func() bool { return standingFor(t, name) == 1 })
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	pool2, second := anotherGateway(t)
	if n := counted(t, second.Summaries(pool2, name), kind); n != 1 || second.Report().Standing != 0 {
		t.Fatalf("after the save ended: %d schools, %d answers from the database; want 1 and 0", n, second.Report().Standing)
	}
	until(t, "the first gateway hears of it", func() bool { return counted(t, first.Summaries(pool, name), kind) == 1 })
}

// Behind the readers, a changed answer is worked out again before anyone asks.
func TestAChangedSummaryIsMadeAgainBehindTheReaders(t *testing.T) {
	id, kind := aSchoolType(t)
	pool, c := anotherGateway(t)
	from := c.Summaries(pool, "test_"+kind)
	counted(t, from, kind)
	if _, err := admin.Exec(t.Context(), `UPDATE school SET school_type = $2 WHERE id = $1`, id, kind); err != nil {
		t.Fatal(err)
	}
	for range 1500 {
		if c.Report().Renewed > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	before := c.Report().FigureHits
	if n := counted(t, from, kind); n != 1 || c.Report().FigureHits != before+1 {
		t.Fatalf("%d schools, found ready: %v; want 1, ready", n, c.Report().FigureHits == before+1)
	}
}

// A kept answer reads exactly as the database's own does, whatever is in it.
func TestAKeptAnswerReadsLikeTheDatabases(t *testing.T) {
	pool, c := anotherGateway(t)
	from := c.Summaries(pool, "test_parity")
	for _, table := range []string{"school", `"user"`, "staff_profile", "cluster", "partner", "ssa_record", "ssa_score", "district", "project", "activity_catalogue_item"} {
		var columns string
		if err := admin.QueryRow(t.Context(), `SELECT string_agg(quote_ident(attname), ', ' ORDER BY attnum) FROM pg_attribute
			WHERE attrelid = $1::regclass AND attnum > 0 AND NOT attisdropped AND has_column_privilege('edify_gateway', attrelid, attnum, 'SELECT')`, table).Scan(&columns); err != nil {
			t.Fatal(err)
		}
		// Long enough to be kept in memory.
		sql := "SELECT " + columns + " FROM " + table + ", (SELECT count(*) AS n_ FROM generate_series(1, 100000)) z ORDER BY id LIMIT 200"
		read := func(q schooldirectory.Querier) (out [][]any) {
			rows, err := q.Query(readcache.ForPage(t.Context()), sql)
			if err != nil {
				t.Fatal(table, err)
			}
			defer rows.Close()
			for rows.Next() {
				values, err := rows.Values()
				if err != nil {
					t.Fatal(table, err)
				}
				out = append(out, values)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(table, err)
			}
			return out
		}
		want := read(pool)
		first := read(from)
		hits := c.Report().FigureHits
		second := read(from)
		if !reflect.DeepEqual(first, want) || !reflect.DeepEqual(second, want) {
			t.Errorf("%s: a kept answer reads differently", table)
		}
		if c.Report().FigureHits != hits+1 {
			t.Errorf("%s: the second time was not from what is kept", table)
		}
	}
}

func TestSummariesInTheDatabaseAreClosed(t *testing.T) {
	for _, sql := range []string{`SELECT 1 FROM gateway_summaries.summary`, `SELECT 1 FROM gateway_changes.log`,
		`INSERT INTO gateway_changes.log VALUES ('school', pg_current_xact_id())`, `SELECT gateway_summaries.home()`} {
		if _, err := gateway.Exec(t.Context(), sql); err == nil {
			t.Errorf("the gateway may: %s", sql)
		}
	}
	// A figure from a table the log does not follow is not kept.
	for table, want := range map[string]bool{"school": true, "login_event": false, "no_such_table": false} {
		var got bool
		if err := admin.QueryRow(t.Context(), `SELECT gateway_summaries.keep('test:'||$1, 'test', '', ARRAY[$1], pg_current_snapshot()::text, 50)`, table).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("a summary from %s kept: %v, want %v", table, got, want)
		}
	}
	// Every table but those few is followed.
	var missing []string
	if err := admin.QueryRow(t.Context(), `SELECT COALESCE(array_agg(c.relname::text), '{}') FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind = 'r' AND n.nspname = 'public' AND c.relname NOT IN ('login_event', 'presence_time', 'interaction_event', 'delivery_task', 'django_session')
		AND NOT EXISTS (SELECT 1 FROM pg_trigger g WHERE g.tgrelid = c.oid AND g.tgname = 'edify_change_log')`).Scan(&missing); err != nil {
		t.Fatal(err)
	}
	if len(missing) > 0 {
		t.Errorf("not followed: %v", missing)
	}
}

// Kept answers hold their own copy of everything: a connection that was given
// back is used by somebody else at once. Many different questions at the same
// time must each read as they do alone.
func TestAnswersKeptAtTheSameTimeDoNotMix(t *testing.T) {
	pool, c := anotherGateway(t)
	from := c.Summaries(pool, "test_together")
	ctx := readcache.ForPage(t.Context())
	const slow = `, (SELECT count(*) AS n_ FROM generate_series(1, 20000)) z `
	questions := []string{
		`SELECT id, name FROM school` + slow + `ORDER BY id LIMIT 3`,
		`SELECT count(*), count(*)::float8, 'x'::text, now_.d FROM school, (SELECT DATE '2027-01-05' AS d) now_` + slow + `GROUP BY now_.d`,
		`SELECT array_agg(id ORDER BY id) FROM cluster` + slow,
		`SELECT count(*)::int, true, NULL::text FROM district` + slow,
		`SELECT created_at, id FROM school` + slow + `ORDER BY id LIMIT 2`,
	}
	read := func(q schooldirectory.Querier, sql string) (string, error) {
		rows, err := q.Query(ctx, sql)
		if err != nil {
			return "", err
		}
		defer rows.Close()
		out := ""
		for rows.Next() {
			values, err := rows.Values()
			if err != nil {
				return "", err
			}
			for _, v := range values {
				out += fmt.Sprintf("%T %v|", v, v)
			}
		}
		return out, rows.Err()
	}
	for round := range 40 {
		var wait sync.WaitGroup
		for i, sql := range questions {
			// Each round asks something new, so that each is kept anew.
			sql += fmt.Sprintf(" OFFSET %d", round%2)
			sql += fmt.Sprintf(" /* %d */", round)
			want, err := read(pool, sql)
			if err != nil {
				t.Fatal(err)
			}
			for range 3 {
				wait.Go(func() {
					for range 2 {
						if got, err := read(from, sql); err != nil || got != want {
							t.Errorf("question %d: %v\n got %s\nwant %s", i, err, got, want)
						}
					}
				})
			}
		}
		wait.Wait()
		if t.Failed() {
			return
		}
	}
}
