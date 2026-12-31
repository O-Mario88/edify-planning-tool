package readcache

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/memroom"
)

// Pages are made ready before they are asked for: when someone opens their
// home page, the pages people of their role open next; and before the
// working day, the same pages for everyone who was lately at work. Which
// pages those are is learned from what each role opens, starting from the
// list below. It is done only while the database has room to spare, and it
// never makes a reader wait.

// Opener makes one kind of page for the person of ctx.
type Opener func(ctx context.Context, message proto.Message) (connect.AnyResponse, error)

// Opens says how a page is made without a request for it.
func Opens[Req, Res any, M interface {
	*Req
	proto.Message
}](c *Cache, procedure string, fn func(context.Context, *connect.Request[Req]) (*connect.Response[Res], error)) {
	if c == nil {
		return
	}
	c.openers[procedure] = func(ctx context.Context, message proto.Message) (connect.AnyResponse, error) {
		asked := (*Req)(message.(M)) //nolint:forcetypeassert // habits keep each kind's own message
		response, err := fn(ctx, connect.NewRequest(asked))
		if err != nil {
			return nil, err
		}
		return response, nil
	}
}

const (
	// habitual is how many pages are made ready for one person.
	habitual = 5
	// again is how soon the same person's pages are looked at once more.
	again = 5 * time.Minute
	// lately is how recently someone must have been at work for the morning.
	lately = 14 * 24 * time.Hour
)

// firstOpens is what each role opens before anything is learned.
var firstOpens = map[string][]string{
	"CCEO":                          {"/my-plan", "/schools", "/todos", "/calendar", "/dashboard"},
	"Program Lead":                  {"/dashboard", "/team-planning-oversight/", "/todos", "/my-plan", "/schools"},
	"CountryDirector":               {"/dashboard", "/country-planning-oversight/", "/todos", "/partner-oversight/"},
	"ImpactAssessment":              {"/ia/dashboard/", "/todos", "/schools", "/priorities"},
	"ProjectCoordinator":            {"/projects", "/todos", "/schools"},
	"Partner":                       {"/my-plan", "/schools", "/todos"},
	"BusinessTransformationOfficer": {"/dashboard", "/todos", "/schools"},
	"RegionalVicePresident":         {"/dashboard", "/todos"},
	"HumanResources":                {"/dashboard", "/todos"},
	"Accountant":                    {"/dashboard", "/todos"},
	"OnlineTrainingCoordinator":     {"/dashboard", "/my-plan", "/todos", "/calendar"},
}

// habit is a page and how often a role opened it lately.
type habit struct {
	procedure string
	message   proto.Message
	times     float64
}

type habits struct {
	mu    sync.Mutex
	pages map[string]map[string]*habit
	last  map[string]time.Time
}

// client tells the website from the phone app: they ask for a page's two
// readings.
func client(request connect.AnyRequest) string {
	agent, _, _ := strings.Cut(request.Header().Get("User-Agent"), "/")
	return agent
}

// general is whether a request is the same for everyone of a role: a page as
// it first opens, not one record's or one search's.
func general(message proto.Message) bool {
	switch m := message.(type) {
	case *screensv1.GetPageRequest:
		return len(m.GetQuery()) == 0 && !strings.ContainsAny(m.GetPath(), "0123456789") && strings.Count(strings.Trim(m.GetPath(), "/"), "/") <= 1 && len(m.GetPath()) < 48
	case *screensv1.GetSchoolDirectoryRequest:
		return proto.Size(m) <= 2
	case *screensv1.GetMyPlanRequest:
		return proto.Size(m) == 0
	}
	return false
}

func (h *habits) note(who string, k kind, message proto.Message) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pages == nil {
		h.pages, h.last = map[string]map[string]*habit{}, map[string]time.Time{}
	}
	all := h.pages[who]
	if all == nil {
		if len(h.pages) > 200 {
			return
		}
		all = map[string]*habit{}
		h.pages[who] = all
	}
	asked, err := proto.MarshalOptions{Deterministic: true}.Marshal(message)
	if err != nil {
		return
	}
	name := k.procedure + string(asked)
	if all[name] == nil {
		if len(all) >= 100 {
			return
		}
		all[name] = &habit{procedure: k.procedure, message: proto.Clone(message)}
	}
	if all[name].times++; all[name].times > 1000 {
		// What was opened long ago counts less and less.
		for _, one := range all {
			one.times /= 2
		}
	}
}

// next are the pages to make ready for someone of who's kind.
func (h *habits) next(who, role string, desktop bool) []habit {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []habit
	for _, one := range h.pages[who] {
		if one.times >= 3 {
			out = append(out, *one)
		}
	}
	slices.SortFunc(out, func(a, b habit) int { return cmp.Compare(b.times, a.times) })
	if len(out) == 0 {
		for _, path := range firstOpens[role] {
			out = append(out, habit{procedure: screensv1connect.PageScreenServiceGetPageProcedure,
				message: &screensv1.GetPageRequest{Path: path, Desktop: desktop}})
		}
	}
	return out[:min(len(out), habitual)]
}

// due is whether who's pages were not looked at lately.
func (h *habits) due(who string, now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.last == nil {
		h.pages, h.last = map[string]map[string]*habit{}, map[string]time.Time{}
	}
	if now.Sub(h.last[who]) < again {
		return false
	}
	if len(h.last) > 10000 {
		clear(h.last)
	}
	h.last[who] = now
	return true
}

// ahead notes what was opened and, after a home page, makes the next ones
// ready.
func (c *Cache) ahead(ctx context.Context, p auth.Principal, k kind, request connect.AnyRequest) {
	message, ok := request.Any().(proto.Message)
	if !ok || len(c.openers) == 0 || p.ActsForLeader() {
		return
	}
	from := client(request)
	who := p.ActiveRole + "|" + from
	if general(message) && c.openers[k.procedure] != nil {
		c.habits.note(who, k, message)
	}
	if k.procedure != screensv1connect.HomeScreenServiceGetHomeProcedure || !c.habits.due(p.UserID+"|"+from, c.opts.Now()) {
		return
	}
	for _, page := range c.habits.next(who, p.ActiveRole, from == "node") {
		c.prepare(ctx, p, page)
	}
}

// prepare makes one page ready behind the readers.
func (c *Cache) prepare(ctx context.Context, p auth.Principal, page habit) {
	k, open := kinds[page.procedure], c.openers[page.procedure]
	if open == nil {
		return
	}
	policy := k.policy(page.message)
	if policy.Keep == 0 {
		return
	}
	request := askFor(page.message)
	key, err := c.key(ctx, p, k, request)
	if err != nil {
		return
	}
	c.later(ctx, key, func(ctx context.Context) {
		c.waitForRoom(ctx)
		if c.judge(c.memory.get(key), policy, p.UserID) == usable || ctx.Err() != nil {
			return
		}
		next := func(ctx context.Context, _ connect.AnyRequest) (connect.AnyResponse, error) {
			ctx, leave, err := memroom.Process().Enter(memroom.Patiently(ctx), page.procedure+" ahead "+p.ActiveRole+" "+pathOf(page.message), 0)
			if err != nil {
				return nil, err
			}
			defer leave()
			return open(ctx, page.message)
		}
		if _, err := c.build(ctx, key, k, policy, p.UserID, request, next); err == nil {
			c.counts.ahead.Add(1)
		}
	})
}

func pathOf(message proto.Message) string {
	if m, ok := message.(interface{ GetPath() string }); ok {
		return m.GetPath()
	}
	return ""
}

// askFor is a request carrying message, for the parts of the cache that only
// look at what is asked.
func askFor(message proto.Message) connect.AnyRequest {
	switch m := message.(type) {
	case *screensv1.GetPageRequest:
		return connect.NewRequest(m)
	case *screensv1.GetSchoolDirectoryRequest:
		return connect.NewRequest(m)
	case *screensv1.GetMyPlanRequest:
		return connect.NewRequest(m)
	case *screensv1.GetHomeRequest:
		return connect.NewRequest(m)
	}
	return connect.NewRequest(&screensv1.GetPageRequest{})
}

// waitForRoom waits while readers are using more than half the connections.
func (c *Cache) waitForRoom(ctx context.Context) {
	for ctx.Err() == nil {
		if st := c.pool.Stat(); st.AcquiredConns()*2 <= st.MaxConns() {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Morning makes everyone's first pages ready once each working day at the
// local hour given, "06:30" say, until ctx ends. as is how a person is
// admitted: as at their own request, from the database as it stands.
func (c *Cache) Morning(ctx context.Context, at string, as func(ctx context.Context, userID string) (context.Context, auth.Principal, error)) {
	if c == nil {
		return
	}
	hour, err := time.Parse("15:04", at)
	if err != nil {
		c.opts.Logger.Warn("cache: the morning's hour is not a time such as 06:30; pages are not prepared", slog.String("hour", at))
		return
	}
	for {
		now := c.opts.Now().In(homecountry.Zone())
		next := time.Date(now.Year(), now.Month(), now.Day(), hour.Hour(), hour.Minute(), 0, 0, homecountry.Zone())
		for !next.After(now) || next.Weekday() == time.Saturday || next.Weekday() == time.Sunday {
			next = next.AddDate(0, 0, 1)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(next.Sub(now)):
		}
		if !c.mine(ctx, "morning:"+next.Format(time.DateOnly)) {
			continue
		}
		people, made := c.prepareAll(ctx, as)
		c.opts.Logger.Info("cache: the morning's pages are ready", slog.Int("people", people), slog.Int64("pages", made))
	}
}

// mine is whether this gateway is the one to do a job all of them know of.
func (c *Cache) mine(ctx context.Context, job string) bool {
	if c.shared.redis == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, leaving)
	defer cancel()
	won, err := c.shared.redis.SetNX(ctx, c.prefix+job, "1", 12*time.Hour).Result() //nolint:staticcheck // the plain form of the same command
	return err == nil && won
}

const atWorkSQL = `
SELECT id FROM "user" WHERE deleted_at IS NULL AND is_active AND status = 'active' AND last_login_at > $1
ORDER BY last_login_at DESC LIMIT 5000`

func (c *Cache) prepareAll(ctx context.Context, as func(ctx context.Context, userID string) (context.Context, auth.Principal, error)) (people int, made int64) {
	rows, err := c.pool.Query(ctx, atWorkSQL, c.opts.Now().Add(-lately))
	if err != nil {
		c.opts.Logger.Warn("cache: who was at work was not read", slog.String("error", err.Error()))
		return 0, 0
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	before := c.counts.ahead.Load()
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		own, p, err := as(ctx, id)
		if err != nil || p.ActsForLeader() || p.MustChangePassword {
			continue
		}
		people++
		own = With(own, c)
		pages := append([]habit{{procedure: screensv1connect.HomeScreenServiceGetHomeProcedure, message: &screensv1.GetHomeRequest{}}},
			c.habits.next(p.ActiveRole+"|node", p.ActiveRole, true)...)
		for _, page := range pages {
			// Room is waited for here, so that the queue is left to readers.
			for len(c.refresh) > refreshWaiting/2 && ctx.Err() == nil {
				time.Sleep(50 * time.Millisecond)
			}
			c.prepare(own, p, page)
		}
	}
	return people, c.counts.ahead.Load() - before
}
