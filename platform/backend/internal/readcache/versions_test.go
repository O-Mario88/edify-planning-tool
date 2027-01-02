package readcache

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func until(t *testing.T, what string, is func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if is() {
			return
		}
	}
	t.Fatalf("waited too long until %s", what)
}

func sure(v *versions) bool { _, _, ok := v.now(); return ok }

func gateway(t *testing.T, server *miniredis.Miniredis, prefix string) *versions {
	t.Helper()
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1, DialTimeout: 200 * time.Millisecond})
	v := newVersions(client, prefix, quietLog())
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); v.follow(ctx) }()
	t.Cleanup(func() { stop(); <-done; _ = client.Close() })
	until(t, "the count is shared", func() bool { return sure(v) })
	return v
}

func TestTwoGatewaysOfACountryHearEachOthersChanges(t *testing.T) {
	server := miniredis.RunT(t)
	one, two := gateway(t, server, "edify:test:UG:"), gateway(t, server, "edify:test:UG:")
	rwanda := gateway(t, server, "edify:test:RW:")
	era, count, _ := two.now()
	theirEra, theirs, _ := rwanda.now()

	one.changed(context.Background(), []string{"activity"})
	if one.current(era, count, []string{"activity"}) {
		t.Fatal("the gateway that saved must know at once")
	}
	until(t, "the other gateway hears of it", func() bool { return !two.current(era, count, []string{"school", "activity"}) })
	if !two.current(era, count, []string{"school"}) {
		t.Fatal("a page that does not read what changed must stay")
	}
	if !rwanda.current(theirEra, theirs, []string{"activity"}) {
		t.Fatal("another country's pages must stay")
	}
}

func TestARedisThatWasEmptiedStartsAnew(t *testing.T) {
	server := miniredis.RunT(t)
	v := gateway(t, server, "edify:test:UG:")
	for range 5 {
		v.changed(context.Background(), []string{"school"})
	}
	era, count, _ := v.now()
	server.FlushAll()
	v.changed(context.Background(), []string{"activity"})
	if v.current(era, count, []string{"school"}) || v.current(era, count, nil) {
		t.Fatal("what was kept before Redis was emptied must not be used after it")
	}
}

func TestNothingIsUsedWhileRedisIsAway(t *testing.T) {
	server := miniredis.RunT(t)
	v := gateway(t, server, "edify:test:UG:")
	other := gateway(t, server, "edify:test:UG:")
	era, count, _ := v.now()
	server.Close()
	v.changed(context.Background(), []string{"activity"})
	if sure(v) {
		t.Fatal("a change nobody could be told of must stop the cache")
	}
	until(t, "the other gateway notices", func() bool { return !sure(other) })
	if err := server.Restart(); err != nil {
		t.Fatal(err)
	}
	until(t, "both are back", func() bool { return sure(v) && sure(other) })
	// The change made while Redis was away is told once it is back.
	if other.current(era, count, []string{"activity"}) || v.current(era, count, []string{"activity"}) {
		t.Fatal("a change made while Redis was away was lost")
	}
}

func TestASharedCopyComesBackAsItWas(t *testing.T) {
	for _, size := range []int{0, 10, squeezed, 200000} {
		body := make([]byte, size)
		for i := range body {
			body[i] = byte(i * 7)
		}
		raw, err := wrap(label{Key: "k", Era: "e", Count: 3, Tables: []string{"school"}}, body)
		if err != nil {
			t.Fatal(err)
		}
		said, back, err := unwrap(raw)
		if err != nil || !bytes.Equal(back, body) || said.Key != "k" || said.Count != 3 {
			t.Fatalf("%d bytes came back as %d, %+v, %v", size, len(back), said, err)
		}
		if _, _, err := unwrap(raw[:len(raw)/2]); err == nil && size > 0 && size != 10 {
			t.Fatalf("half of %d bytes passed for the whole", size)
		}
	}
}
