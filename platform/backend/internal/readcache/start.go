package readcache

import (
	"context"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cache"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/memroom"
)

// Keeps is whether a process with these settings keeps pages, and so tells
// the others itself what it changes.
func Keeps(cfg config.Config, setting string) bool {
	setting, _ = strings.CutSuffix(strings.ToLower(strings.TrimSpace(setting)), ",exact")
	return setting != "off" && cfg.ExistingAppURL == "" && (cfg.RedisURL != "" || setting == "memory")
}

// SessionName is the name a process gives its database sessions. The
// database announces every change made under any other name than the plain
// one (deploy/db/change_feed_roles.sql), those of a process that tells
// nobody itself among them.
func SessionName(name string, cfg config.Config, setting string) string {
	if Keeps(cfg, setting) {
		return name
	}
	return name + "-direct"
}

// Start sets up the cache for a gateway or a scheduler of this copy, or
// answers nil when pages may not be kept: while another application writes to
// the same database unseen, or without the Redis through which the copy's
// processes tell each other what changed. EDIFY_PAGE_CACHE=off switches it
// off; =memory says that this is the only process there is. With ",exact" added
// a page someone else changed is made anew before it is shown, not behind.
func Start(ctx context.Context, cfg config.Config, setting string, pool *pgxpool.Pool, tracer *Tracer, logger *slog.Logger) (*Cache, error) {
	_, exact := strings.CutSuffix(strings.ToLower(strings.TrimSpace(setting)), ",exact")
	if !Keeps(cfg, setting) {
		logger.Info("cache: pages are not kept; each is read from the database",
			slog.Bool("existing_app", cfg.ExistingAppURL != ""), slog.Bool("redis", cfg.RedisURL != ""))
		return nil, nil
	}
	var client redis.UniversalClient
	if cfg.RedisURL != "" {
		connected, err := cache.Client(cfg.RedisURL)
		if err != nil {
			return nil, err
		}
		client = connected
	}
	c, err := New(ctx, pool, Options{Redis: client, Place: string(cfg.Env), Release: cfg.Release, Exact: exact, MemoryBytes: memroom.Process().Kept(), Logger: logger})
	if err != nil {
		return nil, err
	}
	tracer.Watch(c)
	return c, nil
}
