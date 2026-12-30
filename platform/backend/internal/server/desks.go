package server

import (
	"context"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/bulkcompletion"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/extrawork"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/importbatch"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/actiondesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/admindesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/clustercreate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/clustermembership"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/countrydesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/debriefdesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/edtech"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/findingdesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/formdesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/helpdesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrdesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iadesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iaframework"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/leaddesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/lending"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/messagedesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/moneydesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationcenter"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerdesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partneroversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pddesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/plandesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/privatestore"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programlead"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programmedesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectcapacity"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectdesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/qualitydesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regionaldesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolevidence"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ssadesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/targetdesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/todaydesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/todaypage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/todosnooze"
)

// pageDesk gathers the page actions of every domain (internal/desk).
func pageDesk(cfg config.Config, countries importbatch.Countries, pool *pgxpool.Pool, save *activities.Service, push activities.NoticePush, live activities.NoticePublisher, logger *slog.Logger, joins *clustermembership.Service, files privatestore.Store, forms *formdesk.Service, decisions todaydesk.Saver, programmes *programmedesk.Service, platform *admindesk.Service, region *regional.Service, advice programlead.Engine, pages *programlead.Service, loanPages *lending.Service) *desk.Desk {
	zone, err := time.LoadLocation(homecountry.ZoneName)
	if err != nil {
		zone = homecountry.Zone()
	}
	d := &desk.Desk{Pool: pool, Push: push, Live: live, Logger: logger, Now: time.Now, Zone: zone}
	schools := schooldesk.New(save, partneroversight.NewService(pool, time.Now), notificationcenter.NewWriter(pool, time.Now), clusterStaff(pool, logger), joins)
	schools.Offer(d)
	schools.Draw(d)
	d.Add((&importbatch.Desk{Files: files, Places: schools, Countries: countries}).Routes()...)
	scores := &ssadesk.Service{Schools: schools}
	scores.Draw(d)
	scores.Offer(d)
	money := moneydesk.New(save)
	money.Draw(d)
	projects := projectdesk.New(save, projectcapacity.NewService(pool, time.Now))
	projects.Draw(d)
	people := &hrdesk.Service{Files: files}
	learning := &pddesk.Service{Files: files}
	aims := &targetdesk.Service{Files: files, Save: save, Reviews: iaframework.Framework{DB: pool, Push: push, Logger: logger, Now: time.Now}}
	aims.Draw(d)
	d.Add((&findingdesk.Service{Reviews: aims.Reviews}).Routes()...)
	verifying := &iadesk.Service{Scores: scores, Reviews: aims.Reviews}
	verifying.Draw(d)
	d.Add((&bulkcompletion.Desk{Files: files, Work: save, Verifies: verifying}).Routes()...)
	plans := &plandesk.Service{Plans: save, Joins: joins}
	plans.Draw(d)
	plans.Offer(d)
	leads := &leaddesk.Service{}
	leads.Draw(d)
	quality := &qualitydesk.Service{Files: files, Results: schoolevidence.Evidence{DB: pool, Push: push, Logger: logger, Now: time.Now}}
	quality.Draw(d)
	country := &countrydesk.Service{}
	country.Draw(d)
	answers := &debriefdesk.Service{Plans: save}
	platform.Draw(d)
	partners := &partnerdesk.Service{Work: partneroversight.NewService(pool, time.Now), Plans: save,
		Notices: notificationcenter.NewWriter(pool, time.Now), Projects: projectcapacity.NewService(pool, time.Now)}
	snoozes, err := todosnooze.NewService(pool, time.Now)
	if err != nil {
		logger.Error("Today's snoozes are off", slog.String("error", err.Error()))
	} else {
		today := &todaydesk.Service{Save: decisions, Plans: save, Snoozes: snoozes, Page: todaypage.NewService(pool, time.Now)}
		today.Draw(d)
		d.Add(today.Routes()...)
	}
	actiondesk.Draw(d)
	d.Add((&messagedesk.Service{Files: files}).Routes()...)
	d.Add((&regionaldesk.Service{Files: files, Work: extrawork.NewService(pool, time.Now), Region: region}).Routes()...)
	region.Draw(d)
	technology := edtech.NewService(pool, time.Now, region)
	technology.Files, technology.Plans, technology.Partners, technology.Notices = files, save, partners.Work, partners.Notices
	d.Add(technology.Routes()...)
	d.Add(pages.Saving(files, extrawork.NewService(pool, time.Now), advice).Routes()...)
	pages.Draw(d)
	gatherings := meetingService(cfg, save, files)
	gatherings.Prepared = loanPages.Meeting
	gatherings.Offer(d)
	gatherings.Draw(d)
	d.Add(gatherings.Routes()...)
	learners := learningService(cfg, pool, gatherings, files)
	learners.Draw(d)
	d.Add(learners.Routes()...)
	d.Add(helpdesk.Service{}.Routes()...)
	loanPages.Offer(d)
	d.Add(loanPages.Routes()...)
	forms.Programs, verifying.Programs = technology, technology
	return d.Add(actiondesk.Routes()...).Add(platform.Routes()...).Add(partners.Routes()...).Add(people.Routes()...).Add(programmes.Routes()...).Add(quality.Routes()...).Add(answers.Routes()...).Add(leads.Routes()...).Add(country.Routes()...).Add(forms.Routes()...).Add(plans.Routes()...).Add(verifying.Routes()...).Add(schools.Routes()...).Add(scores.Routes()...).Add(money.Routes()...).Add(projects.Routes()...).Add(learning.Routes()...).Add(aims.Routes()...)
}

// clusterStaff offers a district's staff to a cluster's own form.
func clusterStaff(pool *pgxpool.Pool, logger *slog.Logger) schooldesk.StaffOf {
	create := clustercreate.New(pool, nil, logger, time.Now)
	return func(ctx context.Context, district string) (desk.Choices, error) {
		staff, err := create.EligibleStaff(ctx, district)
		out := desk.Choices{}
		for _, m := range staff {
			out = append(out, [2]string{m.UserID, m.Name + " (" + m.Role + ")"})
		}
		return out, err
	}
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
