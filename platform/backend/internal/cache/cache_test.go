package cache

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

func TestMemoryStoreCacheAndRateLimit(t *testing.T) {
	now := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	m := NewMemory(func() time.Time { return now })
	ctx := context.Background()

	if err := m.Set(ctx, "route:1", "ok", 5*time.Minute); err != nil {
		t.Fatalf("set: %v", err)
	}
	if v, ok, _ := m.Get(ctx, "route:1"); !ok || v != "ok" {
		t.Fatalf("get: got (%q, %v)", v, ok)
	}
	now = now.Add(6 * time.Minute)
	if _, ok, _ := m.Get(ctx, "route:1"); ok {
		t.Fatal("expected expired entry to miss")
	}

	if !m.Allow("ip1", 2, time.Minute) || !m.Allow("ip1", 2, time.Minute) {
		t.Fatal("first two hits should be allowed")
	}
	if m.Allow("ip1", 2, time.Minute) {
		t.Fatal("third hit should be rate-limited")
	}
	now = now.Add(2 * time.Minute)
	if !m.Allow("ip1", 2, time.Minute) {
		t.Fatal("hit after window reset should be allowed")
	}
}

func TestRedisStore(t *testing.T) {
	server := miniredis.RunT(t)
	server.RequireAuth("secret")
	store, err := NewRedis("redis://:secret@"+server.Addr()+"/2", nil)
	if err != nil {
		t.Fatalf("NewRedis: %v", err)
	}
	ctx := context.Background()
	if err := store.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if err := store.Set(ctx, "k1", "hello", 30*time.Second); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if v, ok, err := store.Get(ctx, "k1"); err != nil || !ok || v != "hello" {
		t.Fatalf("Get: (%q, %v, %v)", v, ok, err)
	}
	if err := store.Delete(ctx, "k1"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok, _ := store.Get(ctx, "k1"); ok {
		t.Fatal("expected deleted key to miss")
	}
	if !store.Allow("login|1.2.3.4", 2, time.Minute) || !store.Allow("login|1.2.3.4", 2, time.Minute) {
		t.Fatal("first two redis rate-limit hits should pass")
	}
	if store.Allow("login|1.2.3.4", 2, time.Minute) {
		t.Fatal("third redis rate-limit hit should be blocked")
	}
	if ttl := server.DB(2).TTL("edify:UG:rl:login|1.2.3.4"); ttl <= 0 || ttl > time.Minute {
		t.Fatalf("the count must be this country's own and end with its period, ends in %v", ttl)
	}
	// Without Redis the limit is still kept, by this process alone.
	server.Close()
	if !store.Allow("login|5.6.7.8", 1, time.Minute) || store.Allow("login|5.6.7.8", 1, time.Minute) {
		t.Fatal("the limit must hold while Redis is away")
	}
}
