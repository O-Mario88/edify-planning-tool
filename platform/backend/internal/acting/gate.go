package acting

// The capacity a request is made in (ActingCapacityMiddleware). Every call
// says what page of the existing application it stands for; from that and the
// policy the gate decides, before the call's module runs, whether the person
// acting may make it. A call the gate does not know is left as it was: its
// module sees a person working in an appointment it has not taken over, and
// refuses.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/apierr"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/audit"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/origin"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/trace"
)

// call is what one request stands for on the existing application's web.
type call struct {
	path  string
	write bool
	form  string // the page form saved, where a page holds several
}

func read(path string) func(any) call { return func(any) call { return call{path: path} } }
func write(path string) func(any) call {
	return func(any) call { return call{path: path, write: true} }
}

// The existing addresses the calls that name none stand for.
const (
	planningPath   = "/planning"
	schedulePath   = "/planning/schedule"
	schoolsPath    = "/schools"
	clustersPath   = "/cluster-oversight/"
	loansPath      = "/loans"
	loanFollowPath = "/loan-applications/x/follow-up"
)

// schoolDrawers are a school's drawers by kind; planning's all plan work.
func schoolDrawer(id, kind string) string {
	switch kind {
	case "edit", "close":
		return "/schools/" + id + "/" + kind + "-drawer"
	}
	return "/schools/" + id + "/" + kind
}

const (
	screenAPI   = "/edify.screens.v1."
	clusterAPI  = "/edify.clusters.v1."
	activityAPI = "/edify.activities.v1.ActivityService/"
)

// calls are the ones an appointment can cover, by procedure.
var calls = map[string]func(any) call{
	screenAPI + "PageScreenService/GetPage": func(m any) call { return call{path: m.(*screensv1.GetPageRequest).GetPath()} },
	screenAPI + "PageDrawerService/GetDrawer": func(m any) call {
		return call{path: m.(*screensv1.GetDrawerRequest).GetPath()}
	},
	screenAPI + "PageDrawerService/SaveDrawer": func(m any) call {
		asked := m.(*screensv1.SaveDrawerRequest)
		return call{path: asked.GetPath(), write: true, form: asked.GetForm()}
	},
	screenAPI + "SchoolDrawerService/GetSchoolDrawer": func(m any) call {
		asked := m.(*screensv1.GetSchoolDrawerRequest)
		return call{path: schoolDrawer(asked.GetSchoolId(), asked.GetKind())}
	},
	screenAPI + "SchoolDrawerService/SaveSchoolDrawer": func(m any) call {
		asked := m.(*screensv1.SaveSchoolDrawerRequest)
		return call{path: schoolDrawer(asked.GetSchoolId(), asked.GetKind()), write: true}
	},
	screenAPI + "SchoolDrawerService/GetDrawerOptions": func(m any) call {
		return call{path: m.(*screensv1.GetDrawerOptionsRequest).GetSource()}
	},
	screenAPI + "PlanningDrawerService/GetPlanningDrawer":              read(planningPath),
	screenAPI + "PlanningDrawerService/SavePlanningDrawer":             write(schedulePath),
	screenAPI + "PlanningDrawerService/GetTrainingCapacity":            read(planningPath),
	screenAPI + "SchoolActionService/GetAddToCluster":                  read(schoolsPath),
	screenAPI + "SchoolActionService/AddToCluster":                     write("/schools/x/add-to-cluster"),
	screenAPI + "SchoolActionService/GetAddToProject":                  read(schoolsPath),
	screenAPI + "SchoolActionService/AddToProject":                     write("/schools/bulk-assign-project"),
	screenAPI + "SchoolActionService/BulkAssignCluster":                write("/schools/bulk-assign-cluster"),
	screenAPI + "SchoolActionService/BulkAssignProject":                write("/schools/bulk-assign-project"),
	screenAPI + "HomeScreenService/GetHome":                            read("/home"),
	screenAPI + "HomeScreenService/GetHomeQueue":                       read("/home"),
	screenAPI + "HomeScreenService/GetHomeTodoFigures":                 read("/todos"),
	screenAPI + "MyPlanScreenService/GetMyPlan":                        read("/my-plan"),
	screenAPI + "SchoolDirectoryScreenService/GetSchoolDirectory":      read(schoolsPath),
	screenAPI + "SchoolProfileService/GetSchoolProfile":                read("/schools/x"),
	screenAPI + "SettingsScreenService/GetSettings":                    read("/settings"),
	screenAPI + "ExportService/GetExport":                              read("/exports"),
	screenAPI + "NotificationCenterService/GetNotificationCenter":      read("/notifications/"),
	screenAPI + "NotificationCenterService/GetUnreadNotificationCount": read("/notifications/"),
	screenAPI + "NotificationCenterService/UpdateNotificationStatus":   write("/notifications/x/read"),
	"/edify.messaging.v1.MessagingService/ListThreads":                 read("/messages"),
	"/edify.messaging.v1.MessagingService/GetUnreadCount":              read("/messages"),
	"/edify.schools.v1.SchoolService/ListMySchools":                    read(schoolsPath),
	"/edify.schools.v1.SchoolService/GetMySchool":                      read(schoolsPath),
	"/edify.schools.v1.SchoolService/GetMyPortfolioSummary":            read(schoolsPath),
	activityAPI + "ScheduleSchoolVisit":                                write(schedulePath),
	activityAPI + "RescheduleSchoolVisit":                              write(schedulePath),
	activityAPI + "CancelSchoolVisit":                                  write(schedulePath),
	activityAPI + "EditSchoolVisit":                                    write(schedulePath),
	clusterAPI + "ClusterLeadershipService/ListManagedClusters":        read(clustersPath),
	clusterAPI + "ClusterLeadershipService/ListLeaders":                read(clustersPath),
	clusterAPI + "ClusterLeadershipService/AssignLeader":               write(clustersPath),
	clusterAPI + "ClusterLeadershipService/EndAssignment":              write(clustersPath),
	clusterAPI + "ClusterLeadershipService/ReplaceLeader":              write(clustersPath),
	clusterAPI + "ClusterActionService/ListSupportRequests":            read(clustersPath),
	clusterAPI + "ClusterActionService/GetSchoolSupportHistory":        read(clustersPath),
	clusterAPI + "ClusterActionService/ListLinkableActivities":         read(clustersPath),
	clusterAPI + "ClusterActionService/RespondToRequest":               write(clustersPath),
	clusterAPI + "ClusterActionService/LinkActivity":                   write(clustersPath),
	clusterAPI + "ClusterActionService/UnlinkActivity":                 write(clustersPath),
	clusterAPI + "ClusterActionService/ResolveEscalation":              write(clustersPath),
	"/edify.loans.v1.LoanReferralService/GetLoanDashboard":             read(loansPath),
	"/edify.loans.v1.LoanReferralService/ListLoanApplications":         read(loansPath),
	"/edify.loans.v1.LoanReferralService/GetLoanApplication":           read(loansPath),
	"/edify.loans.v1.LoanReferralService/GetSchoolLoanHistory":         read(loansPath),
	"/edify.loans.v1.LoanReferralService/SearchSchools":                read(loansPath),
	"/edify.loans.v1.LoanReferralService/RecordFollowUp":               write(loanFollowPath),
	"/edify.loans.v1.LoanFollowUpService/ListPortfolioLoans":           read(loansPath),
	"/edify.loans.v1.LoanFollowUpService/GetLoanProgress":              read(loansPath),
	"/edify.loans.v1.LoanFollowUpService/GetLoanChanges":               read(loansPath),
	"/edify.loans.v1.LoanFollowUpService/RecordStaffFollowUp":          write(loanFollowPath),
}

// Gate presents the people working in an acting appointment, and refuses
// them what it leaves with the leader.
type Gate struct {
	DB         *pgxpool.Pool
	Logger     *slog.Logger
	Now        func() time.Time
	TrustProxy bool
	Accounts   Authenticator
	// SentTo is the existing application's address for a save Go takes at its
	// own (screens.Service.SentTo).
	SentTo func(path, form string) string
}

// Authenticator verifies a caller (auth.Authenticator).
type Authenticator interface {
	Authenticate(ctx context.Context, header string) (auth.Principal, error)
}

// allows is whether the appointment covers a call.
func (g *Gate) allows(a *auth.ActingAppointment, c call) bool {
	if Withheld(a, c.path) {
		return false
	}
	if !c.write {
		return true
	}
	at := c.path
	if g.SentTo != nil {
		at = g.SentTo(c.path, c.form)
	}
	return at == "" || !Withheld(a, at) && MaySend(a, at)
}

// Interceptor runs after authentication.
func (g *Gate) Interceptor() connect.UnaryInterceptorFunc {
	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, request connect.AnyRequest) (connect.AnyResponse, error) {
			p, ok := auth.PrincipalFrom(ctx)
			stands := calls[request.Spec().Procedure]
			if !ok || !p.InActingAppointment || p.Acting == nil || stands == nil {
				return next(ctx, request)
			}
			c := stands(request.Any())
			entered, _ := Enter(ctx, p)
			if g.allows(p.Acting, c) {
				return next(entered, request)
			}
			said := StaysWith(p.Acting)
			if c.write {
				g.refused(entered, p, c.path, origin.Read(request.Peer().Addr, request.Header(), g.TrustProxy, trace.FromContext(ctx).RequestID))
			}
			// A drawer's refusal is its answer, drawn where the form was.
			switch request.Any().(type) {
			case *screensv1.GetDrawerRequest:
				return connect.NewResponse(&screensv1.GetDrawerResponse{Refusal: said}), nil
			case *screensv1.SaveDrawerRequest:
				return connect.NewResponse(&screensv1.SaveDrawerResponse{Error: said}), nil
			case *screensv1.SaveSchoolDrawerRequest:
				return connect.NewResponse(&screensv1.SaveSchoolDrawerResponse{Error: said}), nil
			case *screensv1.SavePlanningDrawerRequest:
				return connect.NewResponse(&screensv1.SavePlanningDrawerResponse{Error: said}), nil
			}
			return nil, apierr.New(ctx, connect.CodePermissionDenied, apierr.ReasonPermissionDenied, said)
		}
	}
}

// refused is the acting_capacity.write_refused row. It is best-effort: a
// failure is logged and the refusal stands.
func (g *Gate) refused(ctx context.Context, p auth.Principal, path string, from origin.Origin) {
	if g.DB == nil {
		return
	}
	plain, _, _ := strings.Cut(path, "?")
	view, _, known := pageaccess.View(plain)
	if !known {
		view = "this route"
	}
	if len(plain) > 128 {
		plain = plain[:128]
	}
	reason := fmt.Sprintf("%s is not delegated changes on %s.", p.Acting.Label, view)
	err := func() error {
		tx, err := g.DB.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		now := g.Now()
		cover, err := audit.CoverageStamp(ctx, tx, p.UserID, now)
		if err != nil {
			return err
		}
		if _, err := audit.Append(ctx, tx, audit.Entry{Action: "acting_capacity.write_refused", SubjectKind: audit.Text("Route"),
			SubjectID: audit.Text(plain), ActorID: audit.Text(p.UserID), ActorRole: audit.Text(p.Acting.AppointeeRole), Reason: &reason,
			Payload: audit.WithStamps(map[string]any{}, cover), IPAddress: audit.Text(from.IP), UserAgent: audit.Text(from.UserAgent),
			CorrelationID: audit.Text(from.CorrelationID)}, now); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}()
	if err != nil && g.Logger != nil {
		g.Logger.ErrorContext(ctx, "acting: the refused change was not audited", slog.String("path", plain), slog.String("error", err.Error()))
	}
}

// ── Plain HTTP ──────────────────────────────────────────────────────────────

const apiPrefix = "/api/v1/"

// exported is the page each export's rows are the list of.
var exported = map[string]string{
	"completed_visits": "/pl/review-queue", "finance_weekly": "/fund-requests/weekly", "ssa_records": "/ssa",
	"school_directory": "/schools", "country_map_schools": "/country-map", "core_schools": "/core-schools", "clusters": "/clusters", "cluster_schools": "/clusters",
	"escalations": "/escalations", "leave_requests": "/personal-time-off", "debriefs": "/debriefs", "decision_log": "/decision-log",
}

// httpCall is what a plain request stands for; false for one the gate does
// not know, which is left as it was.
func httpCall(r *http.Request) (call, bool) {
	path := strings.TrimPrefix(r.URL.Path, apiPrefix)
	first, rest, _ := strings.Cut(path, "/")
	post := r.Method != http.MethodGet && r.Method != http.MethodHead
	switch first {
	case "quick-export":
		return call{path: strings.TrimSpace(r.URL.Query().Get("target"))}, true
	case "exports":
		if !post {
			return call{path: "/exports"}, true
		}
		// Asking for an export reads the page's own list; the kind is the page.
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<14+1))
		if err != nil {
			return call{}, false
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		var asked struct {
			Kind string `json:"kind"`
		}
		_ = json.Unmarshal(body, &asked)
		// A kind that is nobody's page is left to the exports themselves.
		return call{path: exported[strings.TrimSpace(asked.Kind)]}, true
	case "country-map":
		return call{path: "/country-map/"}, true
	case "cluster-oversight":
		return call{path: "/cluster-oversight/" + strings.TrimSuffix(rest, "/csv")}, true
	case "schools":
		return call{path: "/schools/x", write: post}, !post
	case "messages", "message-threads":
		return call{path: "/messages", write: post}, true
	case "notifications":
		return call{path: "/notifications/x/read", write: post}, true
	case "settings":
		return call{path: "/settings/two-step", write: post}, true
	case "support":
		return call{path: "/support", write: post}, true
	case "realtime":
		return call{path: "/home"}, true
	case "documents":
		return call{path: "/documents/x/preview"}, true // the reader's own reading
	case "document-engagement", "files":
		return call{path: "/home"}, true // the save that uses the file is asked for itself
	case "uploads":
		return call{path: "/schools/upload", write: post}, true
	case "bulk":
		return call{path: "/schools/upload", write: post}, true
	}
	return call{}, false
}

type verifiedKey struct{}

// verified is the caller the gate has already read for this request.
type verified struct {
	header string
	p      auth.Principal
}

// HTTP presents the person acting to the plain endpoints, which ask
// Authenticate below for their caller.
func (g *Gate) HTTP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := r.Header.Get("Authorization")
		if !strings.HasPrefix(r.URL.Path, apiPrefix) || header == "" {
			next.ServeHTTP(w, r)
			return
		}
		p, err := g.Accounts.Authenticate(r.Context(), header)
		if err != nil {
			next.ServeHTTP(w, r) // the endpoint answers for it, as before
			return
		}
		ctx := auth.WithPrincipal(r.Context(), p)
		if p.InActingAppointment && p.Acting != nil {
			if c, ok := httpCall(r); ok {
				entered, presented := Enter(ctx, p)
				if !g.allows(p.Acting, c) {
					if c.write {
						g.refused(entered, p, c.path, origin.Read(r.RemoteAddr, r.Header, g.TrustProxy, trace.FromContext(ctx).RequestID))
					}
					http.Error(w, StaysWith(p.Acting), http.StatusForbidden)
					return
				}
				ctx, p = entered, presented
			}
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, verifiedKey{}, verified{header: header, p: p})))
	})
}

// Authenticate is the caller as the gate presented them, for an endpoint
// behind HTTP; anybody else is verified afresh.
func (g *Gate) Authenticate(ctx context.Context, header string) (auth.Principal, error) {
	if v, ok := ctx.Value(verifiedKey{}).(verified); ok && v.header == header {
		return v.p, nil
	}
	return g.Accounts.Authenticate(ctx, header)
}
