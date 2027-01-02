// Package telemetry notes each signed-in request (interaction_event) as the
// existing application's own middleware does (apps/telemetry/middleware.py):
// whose it was and in which role, the route's pattern, how it ended and where
// its time went. The Staff Time Standard and System Health's slow pages are
// read from these rows, so without them both go silent once that application
// stops.
//
// A row never holds an address, a search or a record: an address is reduced
// to its pattern before it is kept (Pattern). Noting is never in a request's
// way: rows wait in memory and are written together, and when the database
// falls behind the newest are dropped.
package telemetry

import (
	"context"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/poolgate"
)

const (
	// waiting is how many rows may wait to be written.
	waiting = 8192
	// together is how many are written at once, and every how often.
	together = 500
	every    = 2 * time.Second
	// writing is how long one write may take.
	writing = 5 * time.Second
)

// event is one interaction_event row.
type event struct {
	user, role, method, route string
	at                        time.Time
	took                      time.Duration
	status, queries           int
	database, queued          time.Duration
}

// Recorder keeps the rows until they are written.
type Recorder struct {
	pool   *pgxpool.Pool
	logger *slog.Logger
	now    func() time.Time
	events chan event
}

// New is a recorder writing to pool. A nil recorder notes nothing.
func New(pool *pgxpool.Pool, logger *slog.Logger, now func() time.Time) *Recorder {
	return &Recorder{pool: pool, logger: logger, now: now, events: make(chan event, waiting)}
}

// Interceptor notes each request. It stands inside the authenticator, which
// says whose the request is.
func (r *Recorder) Interceptor() connect.UnaryInterceptorFunc {
	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, request connect.AnyRequest) (connect.AnyResponse, error) {
			p, ok := auth.PrincipalFrom(ctx)
			method, route := Route(request.Spec().Procedure, request.Any())
			if r == nil || !ok || route == "" {
				return next(ctx, request)
			}
			began := r.now()
			response, err := next(ctx, request)
			spent := poolgate.SpentIn(ctx)
			e := event{user: p.UserID, role: p.ActiveRole, method: method, route: route, at: began, took: r.now().Sub(began),
				status: status(err), queries: spent.Queries, database: spent.Database, queued: spent.Queued}
			select {
			case r.events <- e:
			default:
			}
			return response, err
		}
	}
}

// Run writes the waiting rows until ctx ends, then what is left.
func (r *Recorder) Run(ctx context.Context) {
	if r == nil {
		return
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	held := make([]event, 0, together)
	write := func() {
		if len(held) == 0 {
			return
		}
		// The request that asked is long answered; this write has its own time.
		at, cancel := context.WithTimeout(context.WithoutCancel(ctx), writing)
		defer cancel()
		if err := r.write(at, held); err != nil {
			r.logger.Warn("telemetry: requests were not noted", slog.Int("requests", len(held)), slog.String("error", err.Error()))
		}
		held = held[:0]
	}
	for {
		select {
		case e := <-r.events:
			if held = append(held, e); len(held) == together {
				write()
			}
		case <-tick.C:
			write()
		case <-ctx.Done():
			for len(r.events) > 0 && len(held) < together {
				held = append(held, <-r.events)
			}
			write()
			return
		}
	}
}

func (r *Recorder) write(ctx context.Context, events []event) error {
	return pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{AccessMode: pgx.ReadWrite}, func(tx pgx.Tx) error {
		_, err := tx.CopyFrom(ctx, pgx.Identifier{"interaction_event"},
			[]string{"id", "user_id", "role", "occurred_at", "method", "route", "duration_ms", "status_code", "query_count", "db_ms", "queue_ms"},
			pgx.CopyFromSlice(len(events), func(i int) ([]any, error) {
				e := events[i]
				return []any{cuid.New(), e.user, e.role, e.at, e.method, e.route, int32(e.took.Milliseconds()), int16(e.status), //nolint:gosec // a request lasts seconds
					int32(e.queries), int32(e.database.Milliseconds()), int32(e.queued.Milliseconds())}, nil //nolint:gosec // as above
			}))
		return err
	})
}

// status is the HTTP answer an error is given as.
func status(err error) int {
	if err == nil {
		return http.StatusOK
	}
	switch connect.CodeOf(err) {
	case connect.CodeInvalidArgument, connect.CodeFailedPrecondition, connect.CodeOutOfRange:
		return http.StatusBadRequest
	case connect.CodeUnauthenticated:
		return http.StatusUnauthorized
	case connect.CodePermissionDenied:
		return http.StatusForbidden
	case connect.CodeNotFound:
		return http.StatusNotFound
	case connect.CodeAborted, connect.CodeAlreadyExists:
		return http.StatusConflict
	case connect.CodeResourceExhausted:
		return http.StatusTooManyRequests
	case connect.CodeCanceled:
		return 499
	case connect.CodeUnavailable, connect.CodeUnimplemented:
		return http.StatusServiceUnavailable
	}
	return http.StatusInternalServerError
}

// unseen are the calls nobody made by hand: what the shell asks for around a
// page and what it asks again on a timer. A tab left open is not work.
var unseen = map[string]bool{
	"GetSession": true, "GetNavigation": true, "GetOpenable": true, "GetUnreadNotificationCount": true, "GetHomeTodoFigures": true,
}

// screens are the pages with a call of their own, by the existing address.
var screens = map[string]string{
	"GetHome": "dashboard", "GetHomeQueue": "dashboard/queue", "GetMyPlan": "my-plan", "GetSchoolDirectory": "schools",
	"GetSchoolProfile": "schools/:id", "GetNotificationCenter": "notifications", "UpdateNotificationStatus": "notifications",
	"GetSettings": "settings", "GetPlanningDrawer": "planning/drawer", "SavePlanningDrawer": "planning/drawer", "GetTrainingCapacity": "planning/training-capacity",
	"GetSchoolDrawer": "schools/:id/drawer", "SaveSchoolDrawer": "schools/:id/drawer",
}

// reads are how a call that changes nothing begins.
var reads = []string{"Get", "List", "Preview", "Check", "Summarize", "Analyze", "Compute"}

// Route is a call's method and route: the page's address as a pattern where
// the call carries one, else the call's own name. No route is a call that is
// not noted.
func Route(procedure string, message any) (method, route string) {
	service, call, _ := strings.Cut(strings.TrimPrefix(procedure, "/"), "/")
	if unseen[call] {
		return "", ""
	}
	method = http.MethodPost
	for _, verb := range reads {
		if strings.HasPrefix(call, verb) {
			method = http.MethodGet
		}
	}
	if at, ok := message.(interface{ GetPath() string }); ok && at.GetPath() != "" {
		return method, Pattern(at.GetPath())
	}
	if known, ok := screens[call]; ok {
		return method, known
	}
	parts := strings.Split(service, ".")
	return method, strings.TrimSuffix(kebab(parts[len(parts)-1]), "-service") + "/" + kebab(call)
}

var (
	word  = regexp.MustCompile(`^[a-z]+([-_][a-z]+)*$`)
	bound = 20
)

// Pattern is an address with everything that names a record taken out: a
// part that is not plain words, or is one long run of letters, reads ":id".
func Pattern(address string) string {
	address, _, _ = strings.Cut(address, "?")
	address, _, _ = strings.Cut(address, "#")
	parts := strings.Split(strings.Trim(address, "/"), "/")
	for i, part := range parts {
		longest := 0
		for _, w := range strings.FieldsFunc(part, func(c rune) bool { return c == '-' || c == '_' }) {
			longest = max(longest, len(w))
		}
		if part != "" && (!word.MatchString(part) || longest > bound) {
			parts[i] = ":id"
		}
	}
	route := strings.Join(parts, "/")
	return route[:min(len(route), 255)]
}

func kebab(name string) string {
	var b strings.Builder
	for i, c := range name {
		if unicode.IsUpper(c) {
			if i > 0 {
				b.WriteByte('-')
			}
			c = unicode.ToLower(c)
		}
		b.WriteRune(c)
	}
	return b.String()
}
