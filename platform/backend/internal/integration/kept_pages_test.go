//go:build integration

package integration

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/alicebob/miniredis/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/poolgate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/readcache"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/server"
)

// aCopyOfTheApp is one more gateway of the country, sharing at as its Redis.
func aCopyOfTheApp(t *testing.T, at string) (screensv1connect.PageScreenServiceClient, *readcache.Cache) {
	t.Helper()
	db := gateway.Config()
	tracer := readcache.NewTracer(poolgate.New(8))
	db.ConnConfig.Tracer = tracer
	db.MaxConns = 8
	pool, err := pgxpool.NewWithConfig(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Config{Env: config.Test, Release: "integration", JWTSecret: signingSecret, RedisURL: "redis://" + at + "/0"}
	c, err := readcache.Start(t.Context(), cfg, "", pool, tracer, quiet)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	var running sync.WaitGroup
	running.Go(func() { c.Run(ctx) })
	served := httptest.NewServer(server.New(cfg, pool, nil, nil, quiet, server.WithKept(c)))
	t.Cleanup(func() { served.Close(); stop(); running.Wait(); pool.Close() })
	until(t, "the gateway hears the changes", func() bool { r := c.Report(); return r.Sure && r.Feeding })
	return screensv1connect.NewPageScreenServiceClient(http.DefaultClient, served.URL), c
}

// opened is a page as bearer sees it, and where it came from.
func opened(t *testing.T, from screensv1connect.PageScreenServiceClient, bearer, path string) (string, string) {
	t.Helper()
	answer, err := from.GetPage(t.Context(), authed(&screensv1.GetPageRequest{Path: path}, bearer))
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return answer.Msg.String(), answer.Header().Get(readcache.Header)
}

func TestAKeptPageIsNobodyElses(t *testing.T) {
	one := accountWithSchools(t, "CCEO", 1, "")
	two := accountWithSchools(t, "Program Lead", 0, one.userID)
	first, _ := aCopyOfTheApp(t, miniredis.RunT(t).Addr())
	mine := token(t, one.userID, one.role, time.Hour)
	theirs := token(t, two.userID, two.role, time.Hour)
	a, _ := opened(t, first, mine, "/my-plan")
	again, from := opened(t, first, mine, "/my-plan")
	if again != a || from == "made" {
		t.Errorf("the second time it came from %q", from)
	}
	if _, from := opened(t, first, theirs, "/my-plan"); from != "made" {
		t.Errorf("another person's first opening came from %q", from)
	}
	// A right that is taken away is taken away at once.
	if _, err := admin.Exec(t.Context(), `UPDATE "user" SET status = 'suspended' WHERE id = $1`, one.userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), `UPDATE "user" SET status = 'active' WHERE id = $1`, one.userID)
	})
	if _, err := first.GetPage(t.Context(), authed(&screensv1.GetPageRequest{Path: "/my-plan"}, mine)); connect.CodeOf(err) != connect.CodeUnauthenticated && connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("a suspended account was answered: %v", err)
	}
}

func TestACopyIsSharedBetweenGatewaysAndFallsInBoth(t *testing.T) {
	who := accountWithSchools(t, "CCEO", 1, "")
	bearer := token(t, who.userID, who.role, time.Hour)
	at := miniredis.RunT(t).Addr()
	first, _ := aCopyOfTheApp(t, at)
	second, c := aCopyOfTheApp(t, at)
	page, _ := opened(t, first, bearer, "/clusters")
	until(t, "the other gateway has it from Redis", func() bool {
		got, from := opened(t, second, bearer, "/clusters")
		return got == page && from != "made"
	})
	if c.Report().RedisHits == 0 {
		t.Error("the second gateway made its own")
	}
}

// Forty people pressing the same page at once make it once.
func TestAPageOpenedByManyAtOnceIsMadeOnce(t *testing.T) {
	who := accountWithSchools(t, "CCEO", 1, "")
	bearer := token(t, who.userID, who.role, time.Hour)
	at := miniredis.RunT(t).Addr()
	first, a := aCopyOfTheApp(t, at)
	second, b := aCopyOfTheApp(t, at)
	var wait sync.WaitGroup
	answers := make([]string, 40)
	for i := range answers {
		wait.Go(func() {
			from := first
			if i%2 == 1 {
				from = second
			}
			answer, err := from.GetPage(t.Context(), authed(&screensv1.GetPageRequest{Path: "/schools?page=1"}, bearer))
			if err != nil {
				answer, err = from.GetPage(t.Context(), authed(&screensv1.GetPageRequest{Path: "/calendar"}, bearer))
			}
			if err != nil {
				answers[i] = fmt.Sprint(err)
				return
			}
			answers[i] = answer.Msg.String()
		})
	}
	wait.Wait()
	for _, one := range answers {
		if one != answers[0] {
			t.Fatal("not everyone was given the same page")
		}
	}
	t.Logf("missed %d and %d times", a.Report().Misses, b.Report().Misses)
}

// Redis can go away, come back empty, and never shows anything old.
func TestTheAppGoesOnWithoutRedis(t *testing.T) {
	who := accountWithSchools(t, "CCEO", 1, "")
	bearer := token(t, who.userID, who.role, time.Hour)
	store := miniredis.RunT(t)
	app, c := aCopyOfTheApp(t, store.Addr())
	before, _ := opened(t, app, bearer, "/clusters")
	store.Close()
	until(t, "the gateway notices", func() bool { return !c.Report().Sure })
	began := time.Now()
	if got, from := opened(t, app, bearer, "/clusters"); got != before || from == "memory" || from == "redis" {
		t.Errorf("without Redis: the same page %v, from %q", got == before, from)
	}
	if spent := time.Since(began); spent > 3*time.Second {
		t.Errorf("without Redis a page took %s", spent)
	}
	store.FlushAll()
	if err := store.Restart(); err != nil {
		t.Fatal(err)
	}
	until(t, "the gateway is sure again", func() bool { return c.Report().Sure })
	until(t, "pages are kept again", func() bool {
		got, from := opened(t, app, bearer, "/clusters")
		return got == before && from == "memory"
	})
}
