package cache

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// Prefix begins every name this copy of Edify uses in Redis: its country's
// alone, so that countries sharing one Redis never meet in it.
func Prefix() string { return "edify:" + homecountry.Code + ":" }

// Client connects to a redis:// or rediss:// URL. Every part of the gateway
// that uses Redis shares one, with its connections: none waits long for it,
// because everything Redis holds can be had another way.
func Client(rawURL string) (*redis.Client, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, errors.New("cache: invalid redis url")
	}
	if parsed.Scheme != "redis" && parsed.Scheme != "rediss" {
		return nil, fmt.Errorf("cache: redis url scheme must be redis or rediss (got %q)", parsed.Scheme)
	}
	if parsed.Hostname() == "" {
		return nil, errors.New("cache: redis url missing host")
	}
	options, err := redis.ParseURL(parsed.String())
	if err != nil {
		// The library's own words may repeat the URL and its password.
		return nil, errors.New("cache: the redis url could not be read")
	}
	options.DialTimeout = 500 * time.Millisecond
	options.ReadTimeout = 500 * time.Millisecond
	options.WriteTimeout = 500 * time.Millisecond
	options.PoolTimeout = 500 * time.Millisecond
	options.MaxRetries = 1
	options.PoolSize = 32
	options.MinIdleConns = 2
	options.ContextTimeoutEnabled = true
	options.DisableIdentity = true
	if parsed.Scheme == "rediss" {
		options.TLSConfig = &tls.Config{ServerName: parsed.Hostname(), MinVersion: tls.VersionTLS12}
	}
	return redis.NewClient(options), nil
}

// RedisStore is a Store in Redis. If a round trip fails during Allow, it
// degrades to a local limiter so that a blip never locks out sign-ins.
type RedisStore struct {
	client   redis.UniversalClient
	timeout  time.Duration
	logger   *slog.Logger
	fallback *MemoryStore
}

// NewRedis is a store at a redis:// or rediss:// URL.
func NewRedis(rawURL string, logger *slog.Logger) (*RedisStore, error) {
	client, err := Client(rawURL)
	if err != nil {
		return nil, err
	}
	return &RedisStore{client: client, timeout: 3 * time.Second, logger: logger, fallback: NewMemory(time.Now)}, nil
}

// Backend names the store.
func (r *RedisStore) Backend() string { return "redis" }

// Ping asks whether Redis answers.
func (r *RedisStore) Ping(ctx context.Context) error { return r.client.Ping(ctx).Err() }

// Get is the value under key.
func (r *RedisStore) Get(ctx context.Context, key string) (string, bool, error) {
	value, err := r.client.Get(ctx, Prefix()+key).Result()
	if errors.Is(err, redis.Nil) {
		return "", false, nil
	}
	return value, err == nil, err
}

// Set keeps value under key for ttl, or for good when ttl is zero.
func (r *RedisStore) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	return r.client.Set(ctx, Prefix()+key, value, max(ttl, 0)).Err()
}

// Delete removes key.
func (r *RedisStore) Delete(ctx context.Context, key string) error {
	return r.client.Del(ctx, Prefix()+key).Err()
}

// allowScript counts a call and starts its period in one step: a counter is
// never left without an end.
var allowScript = redis.NewScript(`
local n = redis.call('INCR', KEYS[1])
if n == 1 or redis.call('PTTL', KEYS[1]) < 0 then redis.call('PEXPIRE', KEYS[1], ARGV[1]) end
return n`)

// Allow counts key's calls in a fixed period. It falls back to this process's
// own count while Redis cannot be reached.
func (r *RedisStore) Allow(key string, limit int, period time.Duration) bool {
	if limit <= 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), r.timeout)
	defer cancel()
	count, err := allowScript.Run(ctx, r.client, []string{Prefix() + "rl:" + key}, max(period.Milliseconds(), 1)).Int()
	if err != nil {
		if r.logger != nil {
			r.logger.Warn("cache: redis rate limit unavailable, using local fallback", slog.String("error", err.Error()))
		}
		return r.fallback.Allow(key, limit, period)
	}
	return count <= limit
}
