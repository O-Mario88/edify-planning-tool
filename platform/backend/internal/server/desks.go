package server

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationcenter"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partneroversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ssadesk"
)

// pageDesk gathers the page actions of every domain (internal/desk).
func pageDesk(pool *pgxpool.Pool, save *activities.Service, push activities.NoticePush, live activities.NoticePublisher, logger *slog.Logger) *desk.Desk {
	zone, err := time.LoadLocation("Africa/Kampala")
	if err != nil {
		zone = time.FixedZone("EAT", 3*60*60)
	}
	d := &desk.Desk{Pool: pool, Push: push, Live: live, Logger: logger, Now: time.Now, Zone: zone}
	schools := schooldesk.New(save, partneroversight.NewService(pool, time.Now), notificationcenter.NewWriter(pool, time.Now))
	schools.Offer(d)
	scores := &ssadesk.Service{}
	scores.Draw(d)
	return d.Add(schools.Routes()...).Add(scores.Routes()...)
}

// coreHeal gives Core schools without this year's package one when the Core
// Schools page opens, once the existing application no longer does.
func coreHeal(alone bool, pool *pgxpool.Pool, logger *slog.Logger) func(context.Context, auth.Principal) {
	if !alone {
		return nil
	}
	return func(ctx context.Context, p auth.Principal) {
		now := time.Now()
		if err := desk.Write(ctx, pool, schooldesk.HealCore, schooldirectory.OperationalFY(now), p.UserID, p.Name, now); err != nil {
			logger.WarnContext(ctx, "the Core schools' packages were not made", "error", err.Error())
		}
	}
}
