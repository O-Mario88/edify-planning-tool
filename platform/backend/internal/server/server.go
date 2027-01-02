// Package server assembles the gateway's HTTP handler from its parts, so the
// process entry point and the integration tests serve exactly the same thing.
package server

import (
	"context"
	"fmt"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/admindesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/bulkcompletion"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/deliveryhealth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/importbatch"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loanrecords"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pulseanswer"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"connectrpc.com/connect"
	"connectrpc.com/grpchealth"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/clusters/v1/clustersv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/countries/v1/countriesv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/identity/v1/identityv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/loans/v1/loansv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/messaging/v1/messagingv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/routes/v1/routesv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/schools/v1/schoolsv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/accounts"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/acting"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/actionsweep"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activitypages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/adminops"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/adminpanel"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/adminusers"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/apierr"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/approvalhistory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/batchpayments"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btpages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/budgetexport"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/budgetpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cache"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/calendarpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/catalogue"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ccelead"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/closedschools"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/closurepages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/closurequality"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/clustercreate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/clusterfacilitation"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/clusterlead"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/clusterlead/schema"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/clustermembership"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/clusteroversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/clusterpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/coreforms"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/coreoversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/coreschools"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/costsettings"
	countryschema "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country/schema"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/countryconfig"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/coverage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cpdlearning"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/dashboard"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/dataquality"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/deadlock"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/debriefs"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/decisionlog"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/detailpages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/disbursements"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/doorlink"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/edtech"
	edtechschema "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/edtech/schema"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/escalations"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/evidence"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/evidencecenter"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/exports"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/extrawork"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/feed"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/fieldpages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/financedesks"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/formdesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/fundapprovals"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/fyplanning"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/health"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/helpcenter"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/helpcontext"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/home"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrdesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrforms"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrregister"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrtoday"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/httpmw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iaframework"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iapages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iareports"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/identity"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/leaveapprovals"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/leavepolicies"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/leavetracker"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/lending"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loans"
	loanschema "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loans/schema"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/meetings"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/memroom"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/messaging"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/mscs"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myactions"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/mypd"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myperformance"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/mytargets"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myteam"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/navigation"
	noticeschema "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/noticesettings/schema"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationcenter"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notifymail"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/oldaddress"
	orgschema "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure/schema"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/oversightportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ownedschema"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ownership"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerassigned"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partneroversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerpayments"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerusers"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerworkspace"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pddesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/peopledirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/perfconversation"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/perfcycle"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/personaltimeoff"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/planningmonitor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/planningoversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/planningpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/platformhealth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/plreview"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/policycompliance"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/poolgate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/presence"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/prioritiesmaster"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/privatestore"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/profilepage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programlead"
	programschema "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programlead/schema"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programmedesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programmerollout"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programmeschools"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectanalytics"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectcapacity"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectmonitoring"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectmyplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectplanning"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectspage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pushdelivery"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pushdevices"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/qualityflags"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/readcache"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/realtime"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/reports"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rolehome"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rolesmatrix"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/routeplan"
	routeschema "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/routeplan/schema"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolevidence"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schools"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/screens"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/settingspage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/signin"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ssadecision"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ssaverify"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/staffactivity"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/stafflogs"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/staffsetup"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/support"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/systemhealth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/targetdesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/targetdistribution"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/teacherlearning"
	teacherschema "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/teacherlearning/schema"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/teamperformance"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/teams"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/teamtargets"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/telemetry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/todaypage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/todos"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/trainingsummary"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/uploadcenter"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/uploads"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/uploadtemplates"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/visitrequests"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/weeklyrequest"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workplan"
)

const maxRequestBytes = 1 << 20

// New returns the gateway handler. summarizer may be nil.
// Requests are noted by requests, which may be nil.
func New(cfg config.Config, pool *pgxpool.Pool, summarizer schools.Summarizer, requests *telemetry.Recorder, logger *slog.Logger, settings ...Setting) http.Handler {
	var set setup
	for _, apply := range settings {
		apply(&set)
	}
	authenticator := auth.NewAuthenticator(
		auth.NewVerifier(cfg.JWTSecret, time.Now),
		identity.NewStore(pool),
	).WithRefusal(orgstructure.NewReach(pool, time.Now).Refusal)
	// A person working in an acting appointment is presented in the acting
	// role, and refused what it leaves with the leader, before any module.
	capacity := &acting.Gate{DB: pool, Logger: logger, Now: time.Now, TrustProxy: cfg.Loans.TrustProxyHeaders, Accounts: authenticator}
	// Nor is more made at once than the server has memory for.
	memory := memroom.Process()
	// Outermost first: errors are structured, then the caller is
	// authenticated, then the capacity they work in is settled. Innermost, a
	// save a deadlock undid is made again.
	options := []connect.HandlerOption{
		connect.WithInterceptors(apierr.Interceptor(logger), authenticator.Interceptor(), requests.Interceptor(), capacity.Interceptor(), set.kept.Interceptor(), memory.Interceptor(), deadlock.Interceptor(logger)),
		connect.WithReadMaxBytes(maxRequestBytes),
	}

	mux := http.NewServeMux()
	metrics(mux, os.Getenv("EDIFY_METRICS_TOKEN"), set.kept, pool)
	health.NewHandler(string(cfg.Env), cfg.Release, pool).Register(mux)
	mux.Handle(grpchealth.NewHandler(grpchealth.NewStaticChecker(
		identityv1connect.IdentityServiceName,
		schoolsv1connect.SchoolServiceName,
	)))
	mux.Handle(identityv1connect.NewIdentityServiceHandler(identity.NewService(), options...))
	// The signed-in person's own account, and account administration.
	accountService := accountsService(cfg, pool, logger)
	accountHandler := accounts.NewHandler(accountService, logger)
	mux.Handle(identityv1connect.NewAccountServiceHandler(accountHandler, options...))
	mux.Handle(identityv1connect.NewAccountAdminServiceHandler(accountHandler, options...))
	// Staff and partner teams; member logins are accounts.
	teamStore := teams.NewStore(pool)
	staffService := teams.NewStaffService(teamStore, time.Now, accountService.StaffChanged)
	partnerTeams := teams.NewPartnerService(teamStore, accountService, time.Now)
	teamHandler := teams.NewHandler(staffService, partnerTeams, logger)
	mux.Handle(identityv1connect.NewStaffTeamServiceHandler(teamHandler, options...))
	mux.Handle(identityv1connect.NewPartnerTeamServiceHandler(teamHandler, options...))
	// The appointment's notices: the existing application sends them while it
	// runs; with it absent Go sends them (apps.acting.services._notify_*).
	actingNotice := accountService.ActingNotice
	if cfg.ExistingAppURL == "" {
		actingNotice = acting.Notices{DB: pool, Push: plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy,
			Logger: logger, Now: time.Now}.Notify
	}
	actingService := acting.NewService(acting.NewStore(pool), time.Now, actingNotice, accountService.IssueToken)
	actingHandler := acting.NewHandler(actingService, logger)
	mux.Handle(identityv1connect.NewActingLeadershipServiceHandler(actingHandler, options...))
	documentsDesk := &uploadcenter.Desk{DB: pool, Files: privatestore.FromEnv(os.Getenv, privateUploadsDir(os.Getenv)),
		Scanner: evidence.ScannerFromEnv(os.Getenv), Push: plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy, Logger: logger, Now: time.Now}
	// Signing in needs no session: structured errors, no authentication.
	mux.Handle(identityv1connect.NewSignInServiceHandler(signInHandler(cfg, pool, logger, documentsDesk),
		connect.WithInterceptors(apierr.Interceptor(logger)), connect.WithReadMaxBytes(maxRequestBytes)))
	mux.Handle(schoolsv1connect.NewSchoolServiceHandler(
		schools.NewService(schools.NewStore(pool), summarizer, logger), options...,
	))
	// The figures a page shows, some of them kept ready made. A page's service
	// is given these; whatever saves or decides is given the pool.
	figures := func(name string) schooldirectory.Querier { return set.kept.Summaries(pool, name) }
	weeklyPage := weeklyrequest.NewService(pool, time.Now)
	debriefPage := debriefs.NewService(pool, time.Now)
	extraWorkPage := extrawork.NewService(pool, time.Now)
	regionPages := regional.NewService(pool, time.Now)
	technology := edtech.NewService(pool, time.Now, regionPages)
	program := programlead.NewService(pool, time.Now, regionPages)
	meetingPages := &meetings.Pages{DB: pool, Now: time.Now, Service: meetingService(cfg, nil, nil)}
	teacherLearning := learningService(cfg, pool, meetingPages.Service, privatestore.FromEnv(os.Getenv, privateUploadsDir(os.Getenv)))
	teacherLearning.Trends, _ = summarizer.(teacherlearning.Forecaster)
	loanPages := lending.NewService(pool, time.Now)
	loanPages.Records = loanrecords.Desk{DB: pool, Push: plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy,
		Logger: logger, Now: time.Now, SalesforceSync: cfg.SalesforceSync}
	outside := asks(loanPages.Waiting, technologyTodos(technology), meetingTodos(meetingPages), learningTodos(teacherLearning), programTodos(program))
	// Files people upload as evidence, kept where the existing application
	// keeps them (local disk in development, private Spaces in production).
	evidenceSvc := evidence.NewService(pool, privatestore.FromEnv(os.Getenv, privateUploadsDir(os.Getenv)),
		evidence.ScannerFromEnv(os.Getenv), time.Now, logger)
	var existingApp screens.Fetcher
	if cfg.ExistingAppURL != "" {
		existingApp = feed.NewClient(cfg.ExistingAppURL, logger)
	}
	clusterOversightSvc := clusteroversight.NewService(figures("cluster_summary"), time.Now)
	staffActivity := staffactivity.NewService(pool, time.Now)
	frameworkPage := iaframework.NewService(pool)
	if cfg.ExistingAppURL == "" {
		frameworkPage = frameworkPage.WithForms()
	}
	if cfg.ExistingAppURL == "" {
		staffActivity = staffActivity.WithFollowUpPage()
	}
	countryMapSvc := oversightportfolio.NewCountryMap(oversightportfolio.NewService(figures("country_execution_summary"), time.Now))
	bulkUploads := bulkcompletion.NewService(pool, time.Now, kampalaLocation())
	performanceDocuments := perfconversation.NewDocuments(pool, pool, logger, time.Now)
	pulse := pulseanswer.NewService(pool, time.Now, pulseKey(cfg, os.Getenv))
	delivery := deliveryhealth.NewService(pool, time.Now, kampalaLocation(), deliveryChannels(os.Getenv, os.ReadFile))
	hrHome := rolehome.HumanResources{DB: pool, Now: time.Now, Today: hrtoday.NewService(pool, time.Now), Map: countryMapSvc}
	technology.Tasks = todos.NewService(pool, time.Now).WithTechnology(outside)
	detailPagesSvc := detailpages.NewService(pool, time.Now).WithDjangoAbsent(cfg.ExistingAppURL == "").WithLogger(logger).WithRefusalAudit(pool, cfg.Loans.TrustProxyHeaders).WithReportAnnex(iareports.Reports{DB: pool, Now: time.Now, Logger: logger}.Annex).WithMenu(regionPages.Menu).WithRoleHomes(roleHomes(pool, hrHome, regionPages, program, teacherLearning, countryMapSvc, todos.NewService(pool, time.Now).WithTechnology(outside), technology)).WithReleaseDownload(iareports.Reports{DB: pool, Now: time.Now, Logger: logger}.ReleaseDownload).
		WithWorkbook("/staff-activity/export", staffActivity.Export).
		WithFile(debriefs.WeeklyPDFPath, debriefPage.WeeklyPDF).
		WithFile(regional.Root+"/reports/export", regionPages.Export).
		WithFile(lending.QuarterPath+"/export", loanPages.QuarterExport).
		WithFile(rolehome.Path, hrHome.Export).
		WithFile("/my-targets/export", mytargets.NewService(pool, time.Now).Export).
		WithFile("/my-professional-development/export", mypd.NewService(pool, time.Now, cfg.PageWrites.MyProfessionalDevelopment).Export).
		WithWorkbook("/ia/analytics/export", iapages.NewService(pool, time.Now).AnalyticsExport).
		WithWorkbookRoute(func(target string) (detailpages.WorkbookExport, bool) {
			return projectmonitoring.ExportRoute(projectmonitoring.NewService(pool, time.Now))(target)
		}).
		WithWorkbookRoute(func(target string) (detailpages.WorkbookExport, bool) {
			return iapages.NewService(pool, time.Now).QueueExportRoute(target)
		}).
		WithWorkbookRoute(func(target string) (detailpages.WorkbookExport, bool) {
			return clusterpage.NewService(pool, time.Now).SchoolsExportRoute(target)
		}).
		WithWorkbook(strings.TrimSuffix(coreoversight.Path, "/"), coreoversight.NewService(pool, time.Now).Export).
		WithWorkbookRoute(func(target string) (detailpages.WorkbookExport, bool) {
			return planningmonitor.CountryTableExportRoute(pool, time.Now)(target)
		}).
		WithFile("/my-plan", func(ctx context.Context, p auth.Principal, query url.Values) (string, []byte, bool, error) {
			// A partner's My Plan is its organisation's work (my_plan_activities'
			// partner branch): still the existing export's.
			if partners, err := partnerassigned.PartnerIDs(ctx, pool, p); err != nil || len(partners) > 0 {
				return "", nil, false, err
			}
			return myplan.NewService(pool, time.Now).ExportFile(ctx, p, query)
		}).
		WithWorkbook("/budget/export", budgetexport.Export(pool, time.Now)).
		WithWorkbook(btpages.LoanExportPath, btpages.LoanExport(pool, time.Now)).
		WithWorkbook(budgetpage.FundAllocationPath, budgetpage.AllocationExport(pool, time.Now)).
		WithFile("/fund-requests/weekly", weeklyrequest.NewService(pool, time.Now).ExportFile).
		WithFile(projectanalytics.PagePath, projectanalytics.NewService(pool, time.Now).Export).
		WithFile("/team-targets/export", teamtargets.NewService(pool, time.Now).Export).
		WithWorkbook(workplan.ExportPath, workplan.NewService(pool, time.Now).Export).
		WithFile("/planning", planningpage.NewService(pool, time.Now).ExportCSV).
		WithFile(partneroversight.ExportPath, partneroversight.NewService(pool, time.Now).Export).
		WithFileRoute(func(target string) (detailpages.FileExport, bool) {
			route, ok := performanceDocuments.Download(target)
			return route, ok
		}).
		WithFileRoute(func(target string) (detailpages.FileExport, bool) {
			route, ok := bulkUploads.Download(target)
			return route, ok
		}).
		WithFile(iapages.AnnexPath, iareports.Reports{DB: pool, Now: time.Now, Logger: logger}.LiveAnnex).
		WithFileRoute(func(target string) (detailpages.FileExport, bool) {
			route, ok := partnerpayments.DocumentRoute(pool, privatestore.FromEnv(os.Getenv, privateUploadsDir(os.Getenv)))(target)
			return route, ok
		}).
		WithFileRoute(func(target string) (detailpages.FileExport, bool) {
			if route, ok := targetdesk.Template(target); ok {
				return route, true
			}
			if route, ok := messaging.FileRoute(pool, privatestore.FromEnv(os.Getenv, privateUploadsDir(os.Getenv)), time.Now)(target); ok {
				return route, true
			}
			if route, ok := hrdesk.FileRoute(pool, privatestore.FromEnv(os.Getenv, privateUploadsDir(os.Getenv)), time.Now)(target); ok {
				return route, true
			}
			if route, ok := technology.Downloads(privatestore.FromEnv(os.Getenv, privateUploadsDir(os.Getenv)))(target); ok {
				return route, true
			}
			if route, ok := program.Export(target); ok {
				return route, true
			}
			if route, ok := program.Downloads(privatestore.FromEnv(os.Getenv, privateUploadsDir(os.Getenv)))(target); ok {
				return route, true
			}
			if route, ok := meetingPages.Download(privatestore.FromEnv(os.Getenv, privateUploadsDir(os.Getenv)))(target); ok {
				return route, true
			}
			if route, ok := teacherLearning.Download(target); ok {
				return route, true
			}
			if route, ok := regionPages.Files(privatestore.FromEnv(os.Getenv, privateUploadsDir(os.Getenv)))(target); ok {
				return route, true
			}
			route, ok := pddesk.FileRoute(pool, privatestore.FromEnv(os.Getenv, privateUploadsDir(os.Getenv)))(target)
			return route, ok
		}).
		WithFileRoute(func(target string) (detailpages.FileExport, bool) {
			route, ok := helpcenter.NewService(pool, time.Now).Manual(target)
			return route, ok
		}).
		WithViewRoute((&formdesk.Service{Forms: evidenceSvc}).File(pool, time.Now)).
		WithFile(strings.TrimSuffix(batchpayments.PagePath, "/"), batchpayments.NewService(pool, time.Now).Export).
		WithFile(disbursements.PagePath, disbursements.NewService(pool, time.Now).Export).
		WithFile(fundapprovals.PagePath, fundapprovals.NewService(pool, time.Now).Export).
		WithFile(projectplanning.PagePath, projectplanning.NewService(pool, time.Now).Export).
		WithFile("/clusters", clusterpage.NewService(pool, time.Now).ListExport).
		WithFile("/schools", schooldirectory.NewService(pool, time.Now).Export).
		WithWorkbook("/country-planning-oversight/coverage-export", planningmonitor.CoverageExport(pool, time.Now)).
		WithWorkbook("/country-planning-oversight/execution/export", planningmonitor.CountryExecutionExport(pool, time.Now)).
		WithWorkbookRoute(func(target string) (detailpages.WorkbookExport, bool) {
			return planningmonitor.CountryExecutionRecordsExportRoute(pool, time.Now)(target)
		}).
		WithFile("/team-planning-oversight/export", planningoversight.NewService(pool, time.Now).PlanExportFile("team")).
		WithFile("/country-planning-oversight/export", planningoversight.NewService(pool, time.Now).PlanExportFile("country"))
	for target, file := range uploadtemplates.Files(time.Now) {
		detailPagesSvc = detailPagesSvc.WithFile(target, detailpages.FileExport(file))
	}
	homePage := home.NewService(figures("staff_planning_summary"), time.Now).WithTechnology(outside)
	homePage.Dashboard = either(programLeadOnly(pool), technology.LeadsAlone)
	door := doorlink.New(cfg.Door, pool, logger)
	if door != nil {
		program.Others = door
		loanPages.Others, regionPages.LoansAbroad = door, loanPages.Abroad
		technology.Others, regionPages.TechnologyAbroad = door, technology.Abroad
		regionPages.Elsewhere = func(code string) bool { return !strings.EqualFold(code, homecountry.Code) }
	}
	openCountries := func(ctx context.Context) (out []importbatch.Country) {
		for _, c := range door.Countries(ctx) {
			out = append(out, importbatch.Country{Code: c.Code, Name: c.Name})
		}
		return out
	}
	screenService := screens.NewService(existingApp).TrustProxyHeaders(cfg.Loans.TrustProxyHeaders).
		WithStrictReads(cfg.StrictReads).
		WithDirectory(schooldirectory.NewService(figures("school_summary"), time.Now), logger).
		WithProfile(schoolprofile.NewService(pool, time.Now).WithOnlineTraining(regionPages.SchoolSessions).WithTechnology(technology.Panel).WithTechnologyTab(technology.SchoolTab), logger).
		WithHome(homePage, logger).
		WithNavigation(navigation.NewService(pool).WithRegion(regionMenu(regionPages.Menu, program.Menu, teacherLearning.Menu, meetingPages.Menu, technology.Menu), logger).WithPlan(menus(lending.Menu, programLeadMenu(pool), technology.LeadMenu, regionPages.Plan))).
		WithActingDrawers(actingService).
		WithCoachingDrawers(ccelead.Coaching{DB: pool, Push: plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy,
			Logger: logger, Now: time.Now, Kampala: kampalaLocation()}).
		WithEvidenceDrawers(schoolevidence.Evidence{DB: pool, Push: plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy,
			Logger: logger, Now: time.Now}).
		WithFrameworkDrawers(iaframework.Framework{DB: pool, Push: plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy,
			Logger: logger, Now: time.Now}).
		WithLeadershipDrawers(ccelead.Coaching{DB: pool, Push: plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy,
			Logger: logger, Now: time.Now, Kampala: kampalaLocation()}).
		WithFollowUpDrawers(staffactivity.FollowUps{DB: pool, Push: plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy,
			Logger: logger, Now: time.Now}).
		WithExecutionFollowUps(planningmonitor.CEXSendDeps{Push: plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy,
			Logger: logger}).
		WithGapAsks(actionsweep.GapAsks{DB: pool, Push: plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy,
			Logger: logger, Now: time.Now}).
		WithLoanRecords(loanPages.Records).
		WithDocuments(documentsDesk).
		WithTemporaryPasswords(accountService).
		WithAccountCreation(accountService, staffService).
		WithImpactReports(iareports.Reports{DB: pool, Now: time.Now, Push: plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy, Logger: logger}).
		WithPartnerOversightSend(partneroversight.SendDeps{Push: plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy,
			Logger: logger, Delegate: actionsweep.PartnerDelegate(plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy, logger)}).
		WithPages(logger,
			oldaddress.NewPages(time.Now),
			clusterpage.NewService(figures("cluster_summary"), time.Now),
			closedschools.NewService(pool, time.Now),
			programmeschools.NewService(pool, time.Now),
			clusterOversightSvc,
			planningpage.NewService(figures("staff_planning_summary"), time.Now),
			decisionlog.NewService(pool, time.Now),
			escalations.NewService(pool, time.Now),
			qualityflags.NewService(pool, time.Now),
			projectcapacity.NewService(pool, time.Now),
			adminops.NewService(pool),
			fyplanning.NewService(pool, time.Now),
			policycompliance.NewService(pool, time.Now),
			partnerusers.NewService(teams.NewPartnerService(teamStore, accountService, time.Now)),
			staffsetup.NewService(pool),
			rolesmatrix.NewService(pool),
			plreview.NewService(pool, time.Now),
			perfcycle.NewService(pool, time.Now),
			perfconversation.NewService(pool, time.Now),
			catalogue.NewService(pool, time.Now),
			schoolevidence.NewService(pool, time.Now),
			evidencecenter.NewService(pool, time.Now),
			helpcenter.NewService(pool, time.Now),
			todaypage.NewService(pool, time.Now),
			closurequality.NewService(pool, time.Now),
			frameworkPage,
			ownership.NewService(pool),
			dataquality.NewService(pool),
			coverage.NewService(figures("district_summary"), time.Now),
			ssaverify.NewService(pool, time.Now),
			peopledirectory.NewService(pool, time.Now),
			reports.NewService(pool, time.Now),
			leavetracker.NewService(pool, time.Now),
			leaveapprovals.NewService(pool, time.Now),
			hrtoday.NewService(pool, time.Now),
			loanPages, // It answers the lending pages before the older service does.
			btpages.NewService(pool, time.Now),
			partnerassigned.NewService(pool).WithFacilitated(partneroversight.PartnerFacilitations).WithPrograms(technology),
			formdesk.Workroom{DB: pool, Programs: technology},
			partnerworkspace.NewService(pool, time.Now),
			myteam.NewService(pool, time.Now),
			myperformance.NewService(pool, time.Now),
			program, // Its pages are under the region's: it is asked first.
			meetingPages,
			teacherLearning,
			regionPages,
			technology,
			costsettings.NewService(pool, time.Now),
			budgetpage.NewService(pool, time.Now),
			platformhealth.NewService(pool, platformhealth.Facts{
				Env: string(cfg.Env), Release: cfg.Release, Started: time.Now(), GoSaves: cfg.GoSaves.Names(),
				ExistingApp: cfg.ExistingAppURL != "", RoutingProvider: cfg.Routing.Provider, OSRMURL: cfg.Routing.OSRMURL,
				AnalyticsAddr: cfg.AnalyticsAddr, MailConfigured: cfg.Loans.SMTPAddr != "", DevMailbx: cfg.Loans.DevMailboxDir != "",
			}, platformhealth.Probe{Pool: poolStat(pool), Reach: reach}, map[string]ownedschema.Spec{
				schema.Name: schema.Spec, loanschema.Name: loanschema.Spec, routeschema.Name: routeschema.Spec,
				countryschema.Name: countryschema.Spec, orgschema.Name: orgschema.Spec, edtechschema.Name: edtechschema.Spec,
				programschema.Name: programschema.Spec,
				teacherschema.Name: teacherschema.Spec,
				noticeschema.Name:  noticeschema.Spec,
			}, time.Now),
			systemhealth.NewService(pool, systemhealth.Facts{Production: cfg.Env == config.Production, Telemetry: requests != nil,
				Salesforce: cfg.SalesforceSync}, func(ctx context.Context) (int, error) { return adminpanel.MissingCostLines(ctx, pool) }, time.Now),
			myactions.NewService(pool, time.Now),
			coreoversight.NewService(figures("core_school_summary"), time.Now),
			myplan.NewService(figures("staff_planning_summary"), time.Now).
				WithTrainingSummary(trainingsummary.OwnSummary).
				WithReadiness(planningmonitor.OwnReadiness).
				WithReadinessList(planningmonitor.OwnList),
			calendarpage.NewService(figures("staff_planning_summary"), time.Now),
			todos.NewService(figures("staff_planning_summary"), time.Now).WithTechnology(outside),
			workplan.NewService(figures("staff_planning_summary"), time.Now),
			staffActivity,
			trainingsummary.NewService(figures("training_coverage_summary"), time.Now),
			teamperformance.NewService(figures("team_performance_summary"), time.Now),
			teamtargets.NewService(figures("team_performance_summary"), time.Now),
			projectmonitoring.NewService(pool, time.Now),
			projectspage.NewService(figures("school_summary"), time.Now).WithRoster(projectprofile.NewService(pool, time.Now).Roster),
			projectanalytics.NewService(pool, time.Now),
			projectprofile.NewService(pool, time.Now).WithClusterCards(clusterCards{clusteroversight.CardReader{DB: pool}}),
			partnerprofile.NewService(pool, partnerTeams, time.Now).WithClusterCards(clusterCards{clusteroversight.CardReader{DB: pool}}),
			disbursements.NewService(pool, time.Now),
			fundapprovals.NewService(pool, time.Now),
			uploadcenter.NewService(pool, time.Now).WithDesk(documentsDesk),
			debriefPage,
			cpdlearning.NewService(pool, time.Now),
			approvalhistory.NewService(pool),
			batchpayments.NewService(pool, time.Now),
			partnerpayments.NewService(pool),
			projectmyplan.NewService(pool, time.Now),
			projectplanning.NewService(pool, time.Now),
			mypd.NewService(pool, time.Now, cfg.PageWrites.MyProfessionalDevelopment),
			planningoversight.NewService(figures("country_planning_summary"), time.Now),
			oversightportfolio.NewService(figures("country_execution_summary"), time.Now),
			countryMapSvc,
			weeklyPage,
			adminusers.NewService(pool).WithTeams(staffService, time.Now),
			personaltimeoff.NewService(pool, time.Now),
			dashboard.NewService(figures("country_dashboard_summary"), time.Now),
			mytargets.NewService(pool, time.Now),
			targetdistribution.NewService(pool, time.Now),
			prioritiesmaster.NewService(figures("priority_achievement_summary"), time.Now),
			coreschools.NewService(figures("core_school_summary"), time.Now).WithHeal(coreHeal(cfg.ExistingAppURL == "", pool, logger)),
			acting.NewPage(pool, time.Now),
			planningmonitor.NewPage(pool, time.Now),
			programmerollout.NewService(pool, time.Now),
			partneroversight.NewService(figures("partner_performance_summary"), time.Now).WithTarget(planningmonitor.PartnerTargetReader(figures("country_planning_summary"))),
			schoolprofile.NewScopePages(pool, time.Now).WithClusterCards(clusterCards{clusteroversight.CardReader{DB: pool}}).
				WithClusterWorkspace(clusterpage.NewService(pool, time.Now)).WithPeople(staffPeople(pool)),
			hrregister.NewService(pool, time.Now).WithAccessLog(pool, logger),
			leavepolicies.NewService(pool, time.Now),
			visitrequests.NewService(pool, time.Now),
			stafflogs.NewService(pool, time.Now),
			closurepages.NewService(pool, time.Now),
			activitypages.NewService(pool, time.Now).WithFlags(technology.Flags),
			iapages.NewService(figures("ssa_performance_summary"), time.Now).WithFlags(technology.Flags),
			ccelead.NewService(pool, time.Now),
			extraWorkPage,
			financedesks.NewService(pool, time.Now),
			fieldpages.NewService(pool, time.Now),
			adminpanel.NewService(pool, time.Now),
			profilepage.NewService(pool),
			helpcontext.NewService(pool),
			performanceDocuments,
			importbatch.NewService(pool, time.Now, kampalaLocation(), openCountries),
			bulkUploads,
			pulse,
			delivery,
			detailPagesSvc,
		)
	capacity.SentTo = screenService.SentTo
	realtimeBroker := realtime.NewBroker(time.Now)
	// Whoever is told of a change opens the page as it now is.
	realtimeBroker.Before(func(e realtime.Event) {
		if e.TargetUserID != "" {
			set.kept.ChangedFor(context.Background(), e.TargetUserID)
		}
	})
	tickets := support.NewService(pool, notificationcenter.NewWriter(pool, time.Now), time.Now).
		WithNotices(plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy, realtimeBroker, logger)
	programmeForms := hrforms.Forms{DB: pool, Push: plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy,
		Live: realtimeBroker, Logger: logger, Now: time.Now, Kampala: kampalaLocation()}
	screenService.WithHRForms(programmeForms)
	if cfg.RedisURL != "" {
		if err := realtimeBroker.WithRedisPubSub(context.Background(), cfg.RedisURL, logger); err != nil {
			logger.Warn("realtime: invalid redis pubsub configuration, staying single-node", slog.String("error", err.Error()))
		}
	}
	effectiveSaves := cfg.GoSaves
	// In pure-Go Django-absent mode (EDIFY_EXISTING_APP_URL == ""), every native
	// Go writer is wired automatically so zero save paths depend on Django.
	if cfg.ExistingAppURL == "" {
		effectiveSaves = config.AllGoSaves()
		screenService.WithPresence(presence.NewStamper(pool), logger)
	}
	if effectiveSaves.ScheduleVisit || effectiveSaves.RescheduleVisit || effectiveSaves.CancelVisit || effectiveSaves.EditVisit ||
		effectiveSaves.ScheduleTrainingPair || effectiveSaves.GroupReschedule || effectiveSaves.GroupCancel ||
		effectiveSaves.ScheduleGroupTraining || effectiveSaves.ScheduleClusterMeeting || effectiveSaves.CompleteVisit {
		save := visitSave(cfg, pool, logger, realtimeBroker)
		if effectiveSaves.ScheduleVisit {
			screenService.WithVisitSave(save, logger).WithCoreVisitSave(save, logger).WithClientAssign(save).WithBulkSchedule(save).WithBulkAssign(save).WithProjectAssign(save).WithPartnerInvoice(save.WithDocuments(privatestore.FromEnv(os.Getenv, privateUploadsDir(os.Getenv)))).WithPartnerCancel(save).WithPartnerMove(save).WithVisitDecisions(save).
				WithActivityLifecycle(save).WithWeekOwner(save).WithAccountability(save.WithEvidence(evidenceSvc)).WithReimbursement(save).
				WithActivityFacilitator(save)
			weeklyPage.WithOwnerButtons(existingApp == nil)
			if existingApp == nil {
				debriefPage.WithSaves(pool, plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy, realtimeBroker, logger)
				debriefPage.WithMailer(notifymail.ResendFrom(os.Getenv))
				screenService.WithDailyDebrief(debriefPage)
				screenService.WithWeeklyReport(debriefPage)
				extraWorkPage.WithSaves(pool, plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy, realtimeBroker, logger)
				screenService.WithExtraWork(extraWorkPage)
				screenService.WithClusterFacilitation(clusterfacilitation.New(pool, plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy,
					realtimeBroker, logger, time.Now))
				membership := clustermembership.New(pool, clusterpage.NewService(pool, time.Now),
					plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy, realtimeBroker, logger, time.Now)
				creator := clustercreate.New(pool, membership, logger, time.Now)
				membership.WithClusterMaker(creator)
				screenService.WithClusterMembership(membership)
				screenService.WithClusterCreate(creator)
				enroller := projectcapacity.NewService(pool, time.Now).
					WithSaves(pool, plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy, realtimeBroker, logger)
				screenService.WithEnroller(enroller)
				screenService.WithBulkEnroller(enroller)
				screenService.WithProjectProfile(projectprofile.NewService(pool, time.Now).
					WithSaves(pool, plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy, realtimeBroker, logger))
				screenService.WithPartnerProfile(partnerprofile.NewService(pool, partnerTeams, time.Now).
					WithSaves(pool, plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy, realtimeBroker, logger))
				screenService.WithDesk(pageDesk(cfg, openCountries, pool, save, plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy, realtimeBroker, logger, membership,
					privatestore.FromEnv(os.Getenv, privateUploadsDir(os.Getenv)), &formdesk.Service{Work: save, Forms: evidenceSvc}, screenService,
					&programmedesk.Service{Accounts: accountService, Teams: staffService, Forms: programmeForms},
					&admindesk.Service{Tickets: tickets, Accounts: accountService, Teams: staffService}, regionPages, set.advice, program, loanPages).
					Add(pulse.Routes()...).Add(delivery.Routes()...).Add(batchpayments.NewService(pool, time.Now).Routes()...))
				screenService.WithStories(mscs.New(pool, time.Now))
				screenService.WithListDrawers(programmerollout.NewService(pool, time.Now), trainingsummary.NewService(pool, time.Now),
					dashboard.NewLeadDrawer(pool, time.Now), dashboard.NewCCEODrawer(pool, time.Now))
				screenService.WithCostRows(costsettings.NewRows(pool,
					activities.NewNativePricing(pool, notificationcenter.NewWriter(pool, time.Now)), logger, time.Now))
				screenService.WithActivityDetail(myplan.NewService(pool, time.Now)).WithActivityPage(detailPagesSvc)
				screenService.WithPlanDrawers(myplan.NewService(pool, time.Now))
			}
		}
		if effectiveSaves.RescheduleVisit {
			screenService.WithMoveSave(save, logger)
		}
		if effectiveSaves.CancelVisit {
			screenService.WithCancelSave(save, logger)
		}
		if effectiveSaves.EditVisit {
			screenService.WithEditSave(save, logger)
		}
		if effectiveSaves.ScheduleTrainingPair {
			screenService.WithTrainingPairSave(save, logger)
		}
		if effectiveSaves.GroupReschedule {
			screenService.WithGroupMoveSave(save, logger)
		}
		if effectiveSaves.GroupCancel {
			screenService.WithGroupCancelSave(save, logger)
		}
		if effectiveSaves.ScheduleGroupTraining {
			screenService.WithGroupTrainingSave(save, logger)
		}
		if effectiveSaves.ScheduleClusterMeeting {
			screenService.WithClusterMeetingSave(save, logger)
		}
		if effectiveSaves.CompleteVisit {
			screenService.WithCompleteSave(save, logger).WithCompleteDrawer(save).WithProgrammeAdd(save)
		}
	}
	exportsMgr := exports.NewManager(pool, time.Now)
	if effectiveSaves.PLReview {
		screenService.WithPLReviewSave(plreview.NewReviewService(pool, time.Now).
			WithRealtime(realtimeBroker).WithSalesforceSync(cfg.SalesforceSync).
			WithPush(plreview.PushReadinessFrom(os.Getenv, os.ReadFile)).WithLogger(logger), logger)
	}
	uploadsSvc := uploads.NewService(pool, time.Now).WithRealtime(realtimeBroker)
	screenService.WithExports(exportsMgr)
	if effectiveSaves.SchoolActions {
		screenService.WithSchoolDB(pool, time.Now)
	}
	readcache.Opens(set.kept, screensv1connect.PageScreenServiceGetPageProcedure, screenService.GetPage)
	readcache.Opens(set.kept, screensv1connect.HomeScreenServiceGetHomeProcedure, screenService.GetHome)
	readcache.Opens(set.kept, screensv1connect.SchoolDirectoryScreenServiceGetSchoolDirectoryProcedure, screenService.GetSchoolDirectory)
	readcache.Opens(set.kept, screensv1connect.MyPlanScreenServiceGetMyPlanProcedure, screenService.GetMyPlan)
	mux.Handle(screensv1connect.NewHomeScreenServiceHandler(screenService, options...))
	mux.Handle(screensv1connect.NewNavigationServiceHandler(screenService, options...))
	mux.Handle(screensv1connect.NewSchoolDirectoryScreenServiceHandler(screenService, options...))
	mux.Handle(screensv1connect.NewSchoolActionServiceHandler(screenService, options...))
	mux.Handle(screensv1connect.NewSchoolProfileServiceHandler(screenService, options...))
	mux.Handle(screensv1connect.NewSchoolDrawerServiceHandler(screenService, options...))
	mux.Handle(screensv1connect.NewPlanningDrawerServiceHandler(screenService, options...))
	mux.Handle(screensv1connect.NewMyPlanScreenServiceHandler(screenService, options...))
	mux.Handle(screensv1connect.NewPageScreenServiceHandler(screenService, options...))
	mux.Handle(screensv1connect.NewPageDrawerServiceHandler(screenService, options...))
	mux.Handle(screensv1connect.NewExportServiceHandler(screenService, options...))
	exportsMgr.RegisterHTTP(mux, capacity)
	uploadsSvc.RegisterHTTP(mux, capacity)
	evidenceSvc.RegisterHTTP(mux, capacity)
	documentsDesk.RegisterHTTP(mux, capacity, cfg.Loans.TrustProxyHeaders)
	ssadecision.NewService(pool, time.Now).RegisterHTTP(mux, capacity)
	clusterOversightSvc.RegisterHTTP(mux, capacity)
	countryMapSvc.RegisterMapHTTP(mux, capacity)
	detailPagesSvc.RegisterHTTP(mux, capacity)
	realtimeBroker.RegisterHTTP(mux, capacity)
	mux.Handle(screensv1connect.NewNotificationCenterServiceHandler(notificationcenter.NewHandler(notificationcenter.NewService(pool, notificationcenter.EmailConfigured(nil)), logger), options...))
	notificationcenter.RegisterPreferencesHTTP(mux, capacity, pool, time.Now)
	(&meetings.Pages{DB: pool, Now: time.Now}).RegisterHTTP(mux, capacity)
	(&pushdevices.Service{DB: pool, Senders: pushdelivery.SendersFromEnv(), Notices: notificationcenter.NewWriter(pool, time.Now), Now: time.Now}).
		RegisterHTTP(mux, capacity, logger)
	tickets.Register(mux, capacity)
	messaging.NewNativeStore(pool, time.Now).RegisterHTTP(mux, capacity)
	bulkActivities := activities.NewBulkHTTPHandler(visitSave(cfg, pool, logger, realtimeBroker))
	if cfg.ExistingAppURL == "" {
		bulkActivities = bulkActivities.WithNative(func(ctx context.Context, p auth.Principal) (activities.PartnerReach, bool, error) {
			return partnerassigned.Reach(ctx, pool, p)
		})
	}
	bulkActivities.Register(mux, capacity)
	// Settings (/settings): the reader's own account, read through the
	// sign-in grant, with the same two-step policy sign-in applies.
	settingsFieldKey, _ := signin.ParseFieldKey(cfg.SignIn.FieldEncryptionKey)
	settingsSvc := settingspage.NewService(pool,
		settingspage.Policy{RequiredForAll: cfg.SignIn.MFARequiredForAll, RequiredRoles: cfg.SignIn.MFARequiredRoles}, nil)
	mux.Handle(screensv1connect.NewSettingsScreenServiceHandler(settingspage.NewHandler(settingsSvc, logger), options...))
	settingspage.RegisterHTTP(mux, capacity, pool, settingsSvc, settingsFieldKey, time.Now)
	// Edify Global's countries and their versioned settings
	// (docs/migration/80 §8), from the Go-owned country_registry.
	doorlink.Register(mux, authenticator, door, logger)
	mux.Handle(countriesv1connect.NewCountryServiceHandler(countryconfig.NewService(pool,
		func(ctx context.Context) error { return countryschema.Spec.Ready(ctx, pool) }, logger), options...))
	routePlanSvc := routeplan.NewService(pool,
		routeplan.RouterFor(cfg.Routing.Provider, cfg.Routing.OSRMURL, cfg.Routing.GoogleKey, cfg.Routing.DailyLimit, time.Now),
		time.Now, logger).WithVerification(pool, routesSchemaReady(pool)).WithLocationInvalidator(countryMapSvc.InvalidateMapCache)
	mux.Handle(routesv1connect.NewRoutePlannerServiceHandler(routePlanSvc, options...))
	routePlanSvc.RegisterHTTP(mux, capacity, realtimeBroker)
	mux.Handle(messagingv1connect.NewMessagingServiceHandler(messaging.NewService(pool, time.Now, logger), options...))
	mailer := loans.NewMailer(cfg.Loans)
	clusterStore := clusterlead.NewStore(pool)
	onboardBaseURL := cfg.ExistingAppURL
	if onboardBaseURL == "" {
		onboardBaseURL = cfg.SignIn.AppBaseURL
	}
	var onboarder clusterlead.Onboarder = clusterlead.NewHTTPOnboarder(cfg.ExistingAppURL)
	if cfg.ExistingAppURL == "" {
		directOnboard := clusterlead.NewDirectOnboarder(pool)
		if mailer != nil {
			directOnboard = directOnboard.WithMailer(mailAdapter{mailer}, onboardBaseURL)
		}
		onboarder = directOnboard
	}
	leadership := clusterlead.NewService(clusterStore, time.Now, clusterSchemaReady(pool), logger).
		WithOnboarder(onboarder, onboardBaseURL)
	mux.Handle(clustersv1connect.NewClusterLeadershipServiceHandler(leadership, options...))
	operations := clusterlead.NewOperations(leadership, clusterStore)
	mux.Handle(clustersv1connect.NewClusterMobilizationServiceHandler(operations, options...))
	mux.Handle(clustersv1connect.NewClusterActionServiceHandler(
		clusterlead.NewActions(operations, clusterStore, clusterActionConfig(cfg)), options...,
	))
	// The School Loan Application Portal's public pages: no sign-in, no
	// cookie, served as plain HTML for any phone browser.
	loanStore := loans.NewStore(pool).WhenDisbursed(loanrecords.Desk{DB: pool, Push: plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy,
		Logger: logger, Now: time.Now}.TellDisbursed)
	loanKeys := loans.DeriveKeys(cfg.JWTSecret)
	public, err := loans.NewPublic(loanStore, loanKeys, cfg.Loans, loans.NewLimiter(time.Now), logger, time.Now)
	if err != nil {
		// The templates are embedded at build time; a parse failure is a
		// broken build, caught by the package's own tests.
		panic(err)
	}
	public.Register(mux)
	public.RegisterLender(mux, mailer)
	// The public pages of teacher online learning look and are guarded alike.
	learning, err := teacherlearning.NewPublic(teacherLearning, outsideDesk(pool, logger), loanKeys, loans.NewLimiter(time.Now), cfg.Loans.TrustProxyHeaders, logger)
	if err != nil {
		panic(err)
	}
	learning.Register(mux)
	mux.Handle(loansv1connect.NewLoanReferralServiceHandler(
		loans.NewService(loanStore, cfg.Loans, mailer, LoansSchemaReady(pool), logger, time.Now), options...,
	))
	// Loan origination and servicing: native Go ledger when Django is absent,
	// or HTTP ledger relay when co-deployed with Django.
	var loanLedger loans.Ledger = loans.NewLedgerClient(cfg.ExistingAppURL)
	if cfg.ExistingAppURL == "" {
		loanLedger = loans.NewNativeLedger(pool)
	}
	loanCases := loans.NewLending(loanStore, loanLedger, loanKeys, cfg.Loans, mailer,
		loans.NewSMSProvider(cfg.Loans), LoansSchemaReady(pool), logger, time.Now)
	public.RegisterSchool(mux, loanCases)
	public.RegisterShare(mux)
	mux.Handle(loansv1connect.NewLoanShareServiceHandler(loans.NewShareService(loanStore,
		loanLedger, cfg.Loans.PublicBaseURL, LoansSchemaReady(pool), logger, time.Now), options...))
	mux.Handle(loansv1connect.NewLendingServiceHandler(loans.NewLendingService(loanCases).WithFigures(loanPages.Figures), options...))
	mux.Handle(loansv1connect.NewLoanFollowUpServiceHandler(loans.NewFollowUpService(loanCases), options...))
	mux.Handle("POST /sms/delivery-report/{secret}", loanStore.DeliveryReports(cfg.Loans.SMSCallbackSecret, logger, func(ctx context.Context, ref string, delivered bool, problem string) error {
		if err := meetings.Delivered(ctx, pool, ref, delivered, problem); err != nil {
			return err
		}
		return teacherlearning.Delivered(ctx, pool, ref, delivered, problem)
	}))
	return poolgate.Handler(httpmw.Chain(logger, httpmw.CORS(cfg.CORSAllowedOrigins, capacity.HTTP(set.kept.HTTP(memory.HTTP(mux))))))
}

// visitSave is the Go visit save (docs/migration/27 §27.10), switched on by
// EDIFY_GO_SAVES in development or staging. Uses native Go pricing and
// notifications when Django is absent.
// privateUploadsDir is where development keeps private files: the existing
// application's BASE_DIR/uploads, named by EDIFY_PRIVATE_UPLOADS_DIR.
func privateUploadsDir(getenv func(string) string) string {
	if dir := getenv("EDIFY_PRIVATE_UPLOADS_DIR"); dir != "" {
		return dir
	}
	return "uploads"
}

func visitSave(cfg config.Config, pool *pgxpool.Pool, logger *slog.Logger, live activities.NoticePublisher) *activities.Service {
	var pricing activities.Pricing
	if cfg.ExistingAppURL == "" {
		pricing = activities.NewNativePricing(pool, notificationcenter.NewWriter(pool, time.Now)).
			WithNotices(plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy, live)
	} else {
		pricing = activities.NewHTTPPricing(cfg.ExistingAppURL, cfg.ClusterActions.InternalKey, nil)
	}
	service, err := activities.NewService(pool, pricing, logger, time.Now)
	if err != nil {
		// Only a machine without the time zone database fails here: the
		// gateway refuses to start rather than run with the switch quietly off.
		panic(err)
	}
	forms := coreforms.NewService(pool, time.Now)
	// A lead's own completion is approved as it lands, by the lead's Verified
	// writer (approve_on_hand_in).
	leadApproval := plreview.NewReviewService(pool, time.Now).WithSalesforceSync(cfg.SalesforceSync).WithLogger(logger)
	return service.WithOwnerNotices(plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy, live).
		WithVisitRequests(forms).WithGovernedSupport(forms).WithLeadApproval(leadApproval)
}

// signInHandler assembles sign-in: the existing accounts, the existing
// policy, and the same mail and SMS providers the portal uses.
func signInHandler(cfg config.Config, pool *pgxpool.Pool, logger *slog.Logger, documents *uploadcenter.Desk) *signin.Handler {
	key, err := signin.ParseFieldKey(cfg.SignIn.FieldEncryptionKey)
	if err != nil {
		// config.Load validated the format; a failure here is a broken build.
		panic(err)
	}
	policy := signin.DefaultPolicy()
	policy.MFARequiredForAll = cfg.SignIn.MFARequiredForAll
	policy.MFARequiredRoles = cfg.SignIn.MFARequiredRoles
	followUps := staffactivity.FollowUps{DB: pool, Push: plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy, Logger: logger, Now: time.Now}
	deps := signin.Deps{
		Store: signin.NewStore(pool), Policy: policy, JWTSecret: []byte(cfg.JWTSecret), FieldKey: key,
		AppBaseURL: cfg.SignIn.AppBaseURL, Logger: logger, Now: time.Now,
		AfterSignIn: func(ctx context.Context, userID string) {
			followUps.ResolveOnSignIn(ctx, userID)
			documents.OweOnSignIn(ctx, userID)
		},
	}
	if mailer := loans.NewMailer(cfg.Loans); mailer != nil {
		deps.Mail = mailAdapter{mailer}
	}
	if provider := loans.NewSMSProvider(cfg.Loans); provider != nil {
		deps.SMS = smsAdapter{provider}
	}
	if relay := signin.NewHTTPRelay(cfg.ExistingAppURL, cfg.ClusterActions.InternalKey); relay != nil {
		deps.Relay = relay
	} else if direct := signin.NewDirectRelay(pool, notificationcenter.NewWriter(pool, time.Now)); direct != nil {
		deps.Relay = direct.WithEnv(string(cfg.Env))
	}
	limiter, err := cache.NewFromURL(cfg.RedisURL, logger)
	if err != nil {
		logger.Warn("cache: invalid redis configuration, falling back to memory", slog.String("error", err.Error()))
		limiter = cache.NewMemory(time.Now)
	}
	return signin.NewHandler(signin.NewService(deps), limiter, cfg.Loans.TrustProxyHeaders, logger)
}

// accountsService assembles accounts: the existing records and rules, the
// portal's mail provider, and either the Django HTTP relay or direct native Go
// notifications and day-pool repricing when Django is absent.
func accountsService(cfg config.Config, pool *pgxpool.Pool, logger *slog.Logger) *accounts.Service {
	deps := accounts.Deps{
		Store: accounts.NewStore(pool), JWTSecret: []byte(cfg.JWTSecret), AppBaseURL: cfg.SignIn.AppBaseURL,
		Logger: logger, Now: time.Now,
	}
	if mailer := loans.NewMailer(cfg.Loans); mailer != nil {
		deps.Mail = mailAdapter{mailer}
	}
	if relay := accounts.NewHTTPRelay(cfg.ExistingAppURL, cfg.ClusterActions.InternalKey); relay != nil {
		deps.Relay = relay
	} else if direct := accounts.NewDirectRelay(pool, notificationcenter.NewWriter(pool, time.Now)); direct != nil {
		deps.Relay = direct.WithCostSettler(activities.NewNativePricing(pool, notificationcenter.NewWriter(pool, time.Now)))
	}
	return accounts.NewService(deps)
}

type mailAdapter struct{ mailer loans.Mailer }

func (m mailAdapter) SendMail(ctx context.Context, to, subject, text string) error {
	_, err := m.mailer.Send(ctx, loans.Message{To: to, Subject: subject, Text: text})
	return err
}

type smsAdapter struct{ provider loans.SMSProvider }

func (s smsAdapter) SendText(ctx context.Context, to, text string) error {
	_, err := s.provider.Send(ctx, to, text)
	return err
}

// LoansSchemaReady says whether school_loans is at the version this build
// needs. It never migrates: `schemactl migrate --schema=school_loans` does.
func LoansSchemaReady(pool *pgxpool.Pool) func(context.Context) error {
	return func(ctx context.Context) error { return loanschema.Spec.Ready(ctx, pool) }
}

// clusterSchemaReady says whether the Cluster Leader Portal's schema is at the
// version this build needs. It never migrates: `clusterctl migrate` does.
// routesSchemaReady checks field_routes (Verify Location) is at this
// build's version; the gateway never migrates it.
func routesSchemaReady(pool *pgxpool.Pool) func(context.Context) error {
	return func(ctx context.Context) error { return routeschema.Spec.Ready(ctx, pool) }
}

func clusterSchemaReady(pool *pgxpool.Pool) func(context.Context) error {
	return func(ctx context.Context) error {
		applied, err := schema.Version(ctx, pool)
		if err != nil {
			return err
		}
		if applied < schema.Required() {
			return fmt.Errorf("cluster_leadership is at version %d, this build needs %d: run clusterctl migrate",
				applied, schema.Required())
		}
		return nil
	}
}

// clusterActionConfig is the Cluster Action Register's follow-up policy.
func clusterActionConfig(cfg config.Config) clusterlead.ActionConfig {
	return clusterlead.ActionConfig{
		RemindAfterDays:   cfg.ClusterActions.RemindAfterDays,
		EscalateAfterDays: cfg.ClusterActions.EscalateAfterDays,
	}
}

// ClusterActionFollowUp is the register's follow-up worker, for main to run.
// When EDIFY_EXISTING_APP_URL is unset (Django absent), notices are delivered
// directly to PostgreSQL through gateway_notifications.deliver (M11).
func ClusterActionFollowUp(cfg config.Config, pool *pgxpool.Pool, logger *slog.Logger) (*clusterlead.ActionService, clusterlead.NoticeSender, func(context.Context) error) {
	store := clusterlead.NewStore(pool)
	lead := clusterlead.NewService(store, time.Now, nil, logger)
	actions := clusterlead.NewActions(clusterlead.NewOperations(lead, store), store, clusterActionConfig(cfg))
	var sender clusterlead.NoticeSender = clusterlead.NewHTTPNoticeSender(cfg.ExistingAppURL, cfg.ClusterActions.InternalKey)
	if sender == nil && cfg.ExistingAppURL == "" {
		sender = clusterlead.NewDirectNoticeSender(pool)
	}
	return actions, sender, clusterSchemaReady(pool)
}

// poolStat is the pool's figures for Platform Health.
func poolStat(pool *pgxpool.Pool) func() platformhealth.PoolStat {
	return func() platformhealth.PoolStat {
		st := pool.Stat()
		return platformhealth.PoolStat{Total: st.TotalConns(), Acquired: st.AcquiredConns(), Idle: st.IdleConns(), Max: st.MaxConns()}
	}
}

// reach is whether an address answers within two seconds: any HTTP answer
// for an http(s) URL, an open connection for tcp://host:port.
func reach(ctx context.Context, rawURL string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if address, ok := strings.CutPrefix(rawURL, "tcp://"); ok {
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
		if err != nil {
			return err
		}
		return conn.Close()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	return response.Body.Close()
}

// clusterCards lends the profiles of many schools Cluster Oversight's
// cluster cards (schoolprofile cannot import clusteroversight).
type clusterCards struct{ clusteroversight.CardReader }

func (c clusterCards) Cards(ctx context.Context, ids []string, fy, today string) (map[string]schoolprofile.ClusterCard, error) {
	cards, err := c.CardReader.Cards(ctx, ids, fy, today)
	if err != nil {
		return nil, err
	}
	out := make(map[string]schoolprofile.ClusterCard, len(cards))
	for id, card := range cards {
		out[id] = schoolprofile.ClusterCard(card)
	}
	return out, nil
}

// Attendance is who came to the clusters' sessions, in the profiles' types.
func (c clusterCards) Attendance(ctx context.Context, ids []string, fy, today string) ([]schoolprofile.HeldSession, []schoolprofile.SchoolAt, error) {
	held, schools, err := c.CardReader.Attendance(ctx, ids, fy, today)
	sessions, members := make([]schoolprofile.HeldSession, len(held)), make([]schoolprofile.SchoolAt, len(schools))
	for i, x := range held {
		sessions[i] = schoolprofile.HeldSession(x)
	}
	for i, x := range schools {
		members[i] = schoolprofile.SchoolAt(x)
	}
	return sessions, members, err
}

// pulseKey is what the pulse survey's anonymous answers are keyed with. The
// existing application keys them with its SECRET_KEY: give the same value as
// EDIFY_PULSE_KEY while both serve the page, or a person who answered in one
// can answer again in the other.
func pulseKey(cfg config.Config, getenv func(string) string) []byte {
	if key := getenv("EDIFY_PULSE_KEY"); key != "" {
		return []byte(key)
	}
	return []byte(cfg.JWTSecret)
}

// deliveryChannels is which notification channels this gateway is set up to
// send on.
func deliveryChannels(getenv func(string) string, readFile func(string) ([]byte, error)) deliveryhealth.Channels {
	mail, push := notifymail.ResendFrom(getenv), plreview.PushReadinessFrom(getenv, readFile)
	return deliveryhealth.Channels{Email: mail.Configured(), EmailKey: mail.APIKey != "", EmailEvents: getenv("RESEND_WEBHOOK_SECRET") != "",
		EmailFrom: mail.From, Browsers: push.Web, Phones: push.FCM || push.APNS}
}

// kampalaLocation is the platform's time zone, UTC when the zone database is
// missing.
func kampalaLocation() *time.Location {
	if loc, err := time.LoadLocation(homecountry.ZoneName); err == nil {
		return loc
	}
	return time.UTC
}
