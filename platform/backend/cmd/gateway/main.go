// Command gateway is the Edify mobile-facing API gateway.
//
// It serves Protocol Buffer contracts over the Connect protocol (which also
// answers gRPC and gRPC-Web on the same routes), verifies the existing
// identity system's access tokens, and reads the existing database through a
// read-only connection that the production-protection guard has approved.
//
// It contains no schema migration code and never runs DDL.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/analytics"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/countryctx"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/dbguard"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/doorlink"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/installation"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loans"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/memroom"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/poolgate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/readcache"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schools"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/server"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/telemetry"
)

const (
	// defaultPreparePagesAt is the local time the first pages of a working day
	// are made ready.
	defaultPreparePagesAt = "06:30"
	defaultMaxDBConns     = 32
	hardMaxDBConns        = 200
	startupTimeout        = 10 * time.Second
	shutdownTimeout       = 15 * time.Second
	readHeaderTimeout     = 5 * time.Second
	readTimeout           = 15 * time.Second
	writeTimeout          = 30 * time.Second
	idleTimeout           = 120 * time.Second
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("gateway stopped", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	memroom.Process().Log(logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, tracer, err := openDatabase(ctx, cfg, logger)
	if err != nil {
		return err
	}
	defer pool.Close()
	kept, err := readcache.Start(ctx, cfg, os.Getenv("EDIFY_PAGE_CACHE"), pool, tracer, logger)
	if err != nil {
		return err
	}

	var summarizer schools.Summarizer
	settings := []server.Setting{server.WithKept(kept)}
	if cfg.AnalyticsAddr != "" {
		client, dialErr := analytics.Dial(cfg.AnalyticsAddr)
		if dialErr != nil {
			return dialErr
		}
		defer func() { _ = client.Close() }()
		summarizer = client
		settings = append(settings, server.WithAdvice(client))
	}

	// The School Loan Application Portal's delivery worker: it sends each
	// lender its referral notification from the outbox, with retries.
	var workers sync.WaitGroup
	startWorker := func(fn func()) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			fn()
		}()
	}
	worker := loans.NewWorker(loans.NewStore(pool), loans.NewMailer(cfg.Loans), cfg.Loans.PublicBaseURL, logger, time.Now)
	startWorker(func() { worker.Run(ctx, server.LoansSchemaReady(pool)) })
	// School notifications and weekly repayment reminders. Without an SMS
	// provider they wait in the history marked as such; none is claimed sent.
	smsWorker := loans.NewSMSWorker(loans.NewStore(pool), loans.NewSMSProvider(cfg.Loans), loans.DeriveKeys(cfg.JWTSecret),
		cfg.Loans.PublicBaseURL, logger, time.Now).WithCooldown(cfg.Loans.ReminderCooldownDays)
	startWorker(func() { smsWorker.Run(ctx, server.LoansSchemaReady(pool)) })
	// Regional meetings: invitations, reminders, and the plan they follow.
	gatherings := server.MeetingMessages(cfg, pool, logger)
	startWorker(func() { gatherings.Run(ctx, server.RegionSchemaReady(pool)) })
	// Teacher online learning: what teachers are told about their courses.
	teachers := server.TeacherMessages(cfg, pool, logger)
	startWorker(func() { teachers.Run(ctx, server.TeacherSchemaReady(pool)) })
	// Cluster Actions: reminders, overdue notices and policy escalation every
	// thirty minutes; notices relayed into Edify's notifications every minute.
	actions, noticeSender, clusterReady := server.ClusterActionFollowUp(cfg, pool, logger)
	if noticeSender == nil {
		logger.Warn("cluster actions: no EDIFY_INTERNAL_KEY or existing application; notices stay queued")
	}
	startWorker(func() { actions.RunFollowUp(ctx, noticeSender, 30*time.Minute, clusterReady, logger) })

	// The front door learns whom this copy can sign in, and its totals.
	door := doorlink.New(cfg.Door, pool, logger).WithProgram(server.ProgramFigures(pool)).WithLending(server.LendingFigures(pool)).WithEdTech(server.EdTechFigures(pool))
	startWorker(func() { door.Run(ctx) })
	// Meetings and cohorts planned for several countries reach each one's copy.
	if shared := server.SharedWork(cfg, pool, door, logger); shared != nil {
		startWorker(func() {
			shared.Run(ctx, func(ctx context.Context) error {
				return errors.Join(server.RegionSchemaReady(pool)(ctx), server.TeacherSchemaReady(pool)(ctx))
			})
		})
	}

	// Each signed-in request is noted for the Staff Time Standard and the slow
	// pages System Health lists, unless switched off as in the existing app.
	var requests *telemetry.Recorder
	if value := os.Getenv("INTERACTION_TELEMETRY_ENABLED"); value == "" || value == "1" {
		requests = telemetry.New(pool, logger, time.Now)
		startWorker(func() { requests.Run(ctx) })
	}

	// Pages already worked out are kept in step with what is saved, and the
	// day's first ones are made before the day begins.
	startWorker(func() { kept.Run(ctx) })
	handler := server.New(cfg, pool, summarizer, requests, logger, settings...)
	startWorker(func() {
		at := os.Getenv("EDIFY_PREPARE_PAGES_AT")
		if at == "" {
			at = defaultPreparePagesAt
		}
		kept.Morning(ctx, at, server.Admit(cfg, pool))
	})

	server := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		Protocols:         protocols(),
	}

	failed := make(chan error, 1)
	go func() {
		logger.Info("gateway listening",
			slog.String("addr", cfg.HTTPAddr),
			slog.String("environment", string(cfg.Env)),
			slog.String("release", cfg.Release),
		)
		if serveErr := server.ListenAndServe(); !errors.Is(serveErr, http.ErrServerClosed) {
			failed <- serveErr
		}
	}()

	select {
	case err := <-failed:
		stop()
		return fmt.Errorf("gateway: serving: %w", err)
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("gateway: shutting down: %w", err)
	}
	workersDone := make(chan struct{})
	go func() {
		workers.Wait()
		close(workersDone)
	}()
	select {
	case <-workersDone:
	case <-shutdownCtx.Done():
		logger.Warn("gateway: background workers did not exit before shutdown timeout")
	}
	return nil
}

func configuredMaxDBConns() int32 {
	raw := strings.TrimSpace(os.Getenv("EDIFY_DB_MAX_CONNS"))
	if raw == "" {
		return defaultMaxDBConns
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 2 {
		return defaultMaxDBConns
	}
	if n > hardMaxDBConns {
		return hardMaxDBConns
	}
	return int32(n)
}

// openDatabase is the only way the gateway obtains a connection pool, and it
// cannot return one that the production-protection guard has not approved.
func openDatabase(ctx context.Context, cfg config.Config, logger *slog.Logger) (*pgxpool.Pool, *readcache.Tracer, error) {
	policy := dbguard.PolicyFrom(cfg)
	target, err := dbguard.CheckDSN(policy, cfg.DatabaseURL)
	if err != nil {
		return nil, nil, err
	}

	poolConfig, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		return nil, nil, errors.New("gateway: the database URL could not be parsed")
	}
	poolConfig.MaxConns = configuredMaxDBConns()
	// Every session starts read-only. The database role is the real limit
	// (deploy/db/roles.sql); this makes an accidental write fail even where
	// a developer connects with a broader local role.
	poolConfig.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	poolConfig.ConnConfig.RuntimeParams["application_name"] = readcache.SessionName("edify-gateway", cfg, os.Getenv("EDIFY_PAGE_CACHE"))
	// A page's queries are short. Compiling one (PostgreSQL's JIT) took
	// about a second where the query itself took 50 ms, with 50,000 schools.
	poolConfig.ConnConfig.RuntimeParams["jit"] = "off"
	// A save waits for another's row this long and then says it could not be
	// saved; it never waits past the answer's own time limit.
	poolConfig.ConnConfig.RuntimeParams["lock_timeout"] = "20s"
	// Each connection carries the country its request is made in, for the
	// guarded tables' row-level security (docs/migration/80, §23).
	countryctx.Configure(poolConfig)
	// A save PostgreSQL undid to end a deadlock is made again, and a save
	// that needs a second connection always finds one.
	tracer := readcache.NewTracer(poolgate.New(poolConfig.MaxConns))
	poolConfig.ConnConfig.Tracer = tracer

	ctx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return nil, nil, fmt.Errorf("gateway: opening the database pool: %w", err)
	}
	identity, err := dbguard.VerifyIdentity(ctx, policy, pool)
	if err != nil {
		pool.Close()
		return nil, nil, err
	}
	if err := installation.Verify(ctx, pool); err != nil {
		pool.Close()
		return nil, nil, err
	}
	logger.Info("database approved by the production-protection guard",
		slog.Any("hosts", target.Hosts),
		slog.String("database", identity.Database),
		slog.String("country", homecountry.Code),
		slog.String("role", identity.Role),
		slog.Bool("superuser", identity.Superuser),
		slog.Any("writable_protected_tables", identity.WritableTables),
	)
	return pool, tracer, nil
}

// protocols enables HTTP/1.1 and cleartext HTTP/2, so gRPC clients work
// behind a TLS-terminating load balancer. TLS itself is the platform's.
func protocols() *http.Protocols {
	enabled := new(http.Protocols)
	enabled.SetHTTP1(true)
	enabled.SetUnencryptedHTTP2(true)
	return enabled
}
