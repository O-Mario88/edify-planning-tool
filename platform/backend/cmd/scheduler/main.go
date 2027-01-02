// Command scheduler is the standalone Go background-job runner replacing
// Django's runscheduler.py. It opens its database through dbguard, enforces
// single-executor execution via PostgreSQL advisory locks, and shuts down
// cleanly on SIGINT/SIGTERM.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/analytics"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/countryctx"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/dbguard"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/doorlink"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/edtech"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/installation"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/memroom"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/plreview"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/poolgate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programlead"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/readcache"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regionaldesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/scheduler"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/server"
)

const (
	lockClusterFollowUp = 400101
	lockHealthHeartbeat = 400102
	lockRegionalSweep   = 400103
	lockEdTechSweep     = 400104
	lockProgramSweep    = 400105
	lockProgramAdvice   = 400106

	// A job holds its lease on one connection while it works on others. Leases
	// have a pool of their own: sharing one, as many jobs as it has
	// connections could each hold a lease and wait forever for a second.
	leaseConns = 2
	workConns  = 4
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("scheduler stopped", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	memroom.Process().Log(logger)
	kampala, err := time.LoadLocation(homecountry.ZoneName)
	if err != nil {
		return fmt.Errorf("scheduler: loading "+homecountry.ZoneName+" timezone: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	policy := dbguard.PolicyFrom(cfg)
	if _, err := dbguard.CheckDSN(policy, cfg.DatabaseURL); err != nil {
		return err
	}
	poolCfg, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("scheduler: parsing database URL")
	}
	poolCfg.MaxConns = workConns
	poolCfg.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	poolCfg.ConnConfig.RuntimeParams["application_name"] = readcache.SessionName("edify-scheduler", cfg, os.Getenv("EDIFY_PAGE_CACHE"))
	countryctx.Configure(poolCfg)
	// The gateways' kept pages learn what a job changed.
	tracer := readcache.NewTracer(poolgate.New(workConns))
	poolCfg.ConnConfig.Tracer = tracer

	startupCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(startupCtx, poolCfg)
	if err != nil {
		return fmt.Errorf("scheduler: opening database pool: %w", err)
	}
	defer pool.Close()
	if _, err := dbguard.VerifyIdentity(startupCtx, policy, pool); err != nil {
		return err
	}

	if err := installation.Verify(startupCtx, pool); err != nil {
		return err
	}

	kept, err := readcache.Start(startupCtx, cfg, os.Getenv("EDIFY_PAGE_CACHE"), pool, tracer, logger)
	if err != nil {
		return err
	}
	go kept.Run(ctx)

	leaseCfg := poolCfg.Copy()
	leaseCfg.ConnConfig.Tracer = nil
	leaseCfg.MaxConns = leaseConns
	leases, err := pgxpool.NewWithConfig(startupCtx, leaseCfg)
	if err != nil {
		return fmt.Errorf("scheduler: opening the pool for leases: %w", err)
	}
	defer leases.Close()

	actions, noticeSender, clusterReady := server.ClusterActionFollowUp(cfg, pool, logger)
	figures := regional.NewService(pool, time.Now)
	region := &desk.Desk{Pool: pool, Push: plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy, Logger: logger, Now: time.Now, Zone: kampala}
	program := programlead.NewService(pool, time.Now, regional.NewService(pool, time.Now))
	var joined *programlead.Joined
	if door := doorlink.New(cfg.Door, pool, logger); door != nil {
		program.Others = door
		joined = &programlead.Joined{Country: homecountry.Code, Region: cfg.Door.ManagerKey != ""}
	}
	if cfg.AnalyticsAddr != "" {
		worker, err := analytics.Dial(cfg.AnalyticsAddr)
		if err != nil {
			return err
		}
		defer func() { _ = worker.Close() }()
		program.Engine = worker
	}
	jobs := append([]scheduler.Job{
		{
			Name:     "cluster_action_followup",
			LockKey:  lockClusterFollowUp,
			Interval: 30 * time.Minute,
			Run: func(jctx context.Context) error {
				if err := clusterReady(jctx); err != nil {
					return err
				}
				if _, err := actions.FollowUp(jctx); err != nil {
					return err
				}
				if noticeSender != nil {
					_, err := actions.RelayNotices(jctx, noticeSender)
					return err
				}
				return nil
			},
		},
		{
			Name:     "scheduler_heartbeat",
			LockKey:  lockHealthHeartbeat,
			Interval: 5 * time.Minute,
			Run: func(jctx context.Context) error {
				return pool.Ping(jctx)
			},
		},
		{
			// Reporting lines follow appointments that took effect, and a
			// regional task that became overdue is said once.
			Name:     "regional_structure",
			LockKey:  lockRegionalSweep,
			Interval: time.Hour,
			Run: func(jctx context.Context) error {
				return regionaldesk.Sweep(jctx, region, figures)
			},
		},
		{
			// An approval left unanswered, an agreement near its end and an
			// EdTech task past its day are each said once.
			Name:     "edtech_reminders",
			LockKey:  lockEdTechSweep,
			Interval: time.Hour,
			Run: func(jctx context.Context) error {
				return edtech.Sweep(jctx, region)
			},
		},
		{
			// A follow-up or a review past its day is said once.
			Name:     "program_lead_reminders",
			LockKey:  lockProgramSweep,
			Interval: time.Hour,
			Run: func(jctx context.Context) error {
				return programlead.Sweep(jctx, region, joined)
			},
		},
		{
			// The analytics are asked once a day what the figures suggest.
			Name:     "program_lead_advice",
			LockKey:  lockProgramAdvice,
			Interval: time.Hour,
			Run: func(jctx context.Context) error {
				return programlead.Advise(jctx, region, program)
			},
		},
	}, scheduler.BuildUgandaJobs(pool)...)
	runner := scheduler.NewRunner(
		scheduler.NewPGLocker(leases),
		logger,
		time.Now,
		jobs...,
	)

	logger.Info("go scheduler started",
		slog.String("environment", string(cfg.Env)),
		slog.String("release", cfg.Release),
		slog.Bool("django_absent", cfg.ExistingAppURL == ""),
	)
	// Phone and computer notifications go as they are raised, not at the
	// outbox's next minute.
	go scheduler.SendPushNow(ctx, pool, logger)
	runner.Start(ctx)
	logger.Info("go scheduler exited cleanly")
	return nil
}
