package readcache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/countryctx"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Header says on an answer where it came from: "memory", "redis", "made",
// and "+renewing" when it is being made anew behind the reader.
const Header = "X-Edify-Kept"

// kind is a request that may be answered from a copy.
type kind struct {
	procedure string
	policy    func(any) Policy
	name      func(any) string
	empty     func() proto.Message
	answer    func(proto.Message) connect.AnyResponse
	// whole is whether an answer may be kept.
	whole func(proto.Message) bool
}

func one[Req, Res any, M interface {
	*Res
	proto.Message
}](procedure, name string, policy Policy) kind {
	return kind{
		procedure: procedure,
		policy:    func(any) Policy { return policy },
		name:      func(any) string { return name },
		empty:     func() proto.Message { return M(new(Res)) },
		answer: func(m proto.Message) connect.AnyResponse {
			return connect.NewResponse((*Res)(m.(M))) //nolint:forcetypeassert // empty and make give nothing else
		},
		whole: func(proto.Message) bool { return true },
	}
}

func pageKind() kind {
	k := one[screensv1.GetPageRequest, screensv1.GetPageResponse](screensv1connect.PageScreenServiceGetPageProcedure, "page", Policy{})
	k.policy = func(m any) Policy {
		ask, _ := m.(*screensv1.GetPageRequest)
		for key := range ask.GetQuery() {
			if key == "export" || key == "download" {
				return Policy{}
			}
		}
		return policyOf(ask.GetPath())
	}
	k.name = func(m any) string {
		ask, _ := m.(*screensv1.GetPageRequest)
		return strings.ReplaceAll(strings.Trim(ask.GetPath(), "/"), "/", ".")
	}
	k.whole = func(m proto.Message) bool {
		page, _ := m.(*screensv1.GetPageResponse)
		return page.GetError() == ""
	}
	return k
}

// kinds are the requests that may be answered from a copy, by procedure.
var kinds = byProcedure(
	pageKind(),
	one[screensv1.GetHomeRequest, screensv1.GetHomeResponse](screensv1connect.HomeScreenServiceGetHomeProcedure, "home", homePolicy),
	one[screensv1.GetHomeQueueRequest, screensv1.GetHomeQueueResponse](screensv1connect.HomeScreenServiceGetHomeQueueProcedure, "home-queue", homePolicy),
	one[screensv1.GetHomeTodoFiguresRequest, screensv1.GetHomeTodoFiguresResponse](
		screensv1connect.HomeScreenServiceGetHomeTodoFiguresProcedure, "home-todos", homePolicy),
	one[screensv1.GetNavigationRequest, screensv1.GetNavigationResponse](screensv1connect.NavigationServiceGetNavigationProcedure, "menu", menuPolicy),
	one[screensv1.GetSchoolDirectoryRequest, screensv1.GetSchoolDirectoryResponse](
		screensv1connect.SchoolDirectoryScreenServiceGetSchoolDirectoryProcedure, "schools", directoryPolicy),
	one[screensv1.GetSchoolProfileRequest, screensv1.GetSchoolProfileResponse](
		screensv1connect.SchoolProfileServiceGetSchoolProfileProcedure, "school", profilePolicy),
	one[screensv1.GetMyPlanRequest, screensv1.GetMyPlanResponse](screensv1connect.MyPlanScreenServiceGetMyPlanProcedure, "my-plan", planPolicy),
)

func byProcedure(all ...kind) map[string]kind {
	out := make(map[string]kind, len(all))
	for _, k := range all {
		out[k.procedure] = k
	}
	return out
}

// Interceptor answers what may be kept from a copy. It stands inside the
// interceptors that say who is asking and in which capacity, so nothing is
// answered before that is settled on this very request.
func (c *Cache) Interceptor() connect.UnaryInterceptorFunc {
	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, request connect.AnyRequest) (connect.AnyResponse, error) {
			if c == nil {
				return next(ctx, request)
			}
			ctx = With(ctx, c)
			k, ok := kinds[request.Spec().Procedure]
			p, known := auth.PrincipalFrom(ctx)
			if !ok || !known {
				return next(ctx, request)
			}
			policy := k.policy(request.Any())
			if policy.Keep == 0 {
				return next(ctx, request)
			}
			key, err := c.key(ctx, p, k, request)
			if err != nil {
				return next(ctx, request)
			}
			response, err := c.answer(ctx, key, k, policy, p.UserID, request, next)
			if err == nil {
				c.ahead(ctx, p, k, request)
			}
			return response, err
		}
	}
}

func (c *Cache) answer(ctx context.Context, key string, k kind, policy Policy, who string, request connect.AnyRequest, next connect.UnaryFunc) (connect.AnyResponse, error) {
	from := "memory"
	copied := c.memory.get(key)
	good := c.judge(copied, policy, who)
	if good == gone {
		if found := c.fetch(ctx, key, k); found != nil {
			if good = c.judge(found, policy, who); good != gone {
				from, copied = "redis", found
				c.memory.put(key, found, size(found))
			}
		}
	}
	if good != gone {
		c.counts.hit(from, good)
		response := k.answer(copied.value.(proto.Message)) //nolint:forcetypeassert // pages are messages
		if good == aged {
			from += "+renewing"
			c.later(ctx, key, func(ctx context.Context) { _, _ = c.build(ctx, key, k, policy, who, request, next) })
		}
		response.Header().Set(Header, from)
		return response, nil
	}
	c.counts.misses.Add(1)
	response, err := c.build(ctx, key, k, policy, who, request, next)
	if err != nil {
		return nil, err
	}
	response.Header().Set(Header, "made")
	return response, nil
}

// build makes the page once for all who ask for it now, here and on the
// country's other gateways, and keeps it.
func (c *Cache) build(ctx context.Context, key string, k kind, policy Policy, who string, request connect.AnyRequest, next connect.UnaryFunc) (connect.AnyResponse, error) {
	ctx = ForPage(ctx)
	making := func(ctx context.Context) (*kept, any, error) {
		mine, release := c.shared.claim(ctx, key)
		defer release()
		for began := time.Now(); !mine && time.Since(began) < patience; {
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-time.After(look):
			}
			if found := c.fetch(ctx, key, k); c.judge(found, policy, who) == usable {
				c.memory.put(key, found, size(found))
				return found, k.answer(found.value.(proto.Message)), nil //nolint:forcetypeassert // as above
			}
			if mine, release = c.shared.claim(ctx, key); mine {
				defer release()
			}
		}
		copied, answer, err := c.make(ctx, func(ctx context.Context) (any, bool, error) {
			response, err := next(ctx, request)
			if err != nil {
				return response, false, err
			}
			message, ok := response.Any().(proto.Message)
			return response, ok && len(response.Header()) == 0 && k.whole(message), nil
		})
		if err != nil || copied == nil {
			return nil, answer, err
		}
		message, _ := answer.(connect.AnyResponse).Any().(proto.Message)
		copied.value = message
		c.memory.put(key, copied, size(copied))
		c.leave(ctx, key, copied, policy)
		return copied, answer, nil
	}
	copied, answer, joined, err := c.flights.do(ctx, key, making)
	if err != nil {
		return nil, err
	}
	if joined {
		if copied == nil || c.judge(copied, policy, who) == gone {
			// Not to be shared, or changed since the making this reader
			// joined began: theirs is made for them.
			return next(ctx, request)
		}
		return k.answer(copied.value.(proto.Message)), nil //nolint:forcetypeassert // as above
	}
	response, ok := answer.(connect.AnyResponse)
	if !ok {
		return nil, fmt.Errorf("readcache: no answer for %s", k.procedure)
	}
	return response, nil
}

func (c *Cache) fetch(ctx context.Context, key string, k kind) *kept {
	if c.shared.redis == nil {
		return nil
	}
	if _, _, sure := c.versions.now(); !sure {
		return nil
	}
	began := time.Now()
	found, err := c.shared.get(ctx, key, k.empty())
	c.counts.redis(time.Since(began), err)
	if err != nil && err != errAway && ctx.Err() == nil { //nolint:errorlint // errAway is given as it is
		c.opts.Logger.Warn("cache: a page was not read from Redis", slog.String("error", err.Error()))
	}
	return found
}

// leave puts a copy in Redis without holding its reader up.
func (c *Cache) leave(ctx context.Context, key string, copied *kept, policy Policy) {
	if c.shared.redis == nil {
		return
	}
	select {
	case c.leaving <- struct{}{}:
	default:
		return
	}
	ctx = context.WithoutCancel(ctx)
	go func() {
		defer func() { <-c.leaving }()
		if err := c.shared.put(ctx, key, copied, jittered(policy.Keep+policy.Unchanged)); err != nil && err != errAway { //nolint:errorlint // as above
			c.opts.Logger.Warn("cache: a page was not left in Redis", slog.String("error", err.Error()))
		}
	}()
}

func size(copied *kept) int64 {
	message, ok := copied.value.(proto.Message)
	if !ok {
		return 0
	}
	// A message in memory takes a few times its bytes on the wire.
	return int64(proto.Size(message)) * 4
}

// key is where one person's answer to one question is kept: readable up to
// the page's name, and then everything else it depends on in one hash.
func (c *Cache) key(ctx context.Context, p auth.Principal, k kind, request connect.AnyRequest) (string, error) {
	message, ok := request.Any().(proto.Message)
	if !ok {
		return "", fmt.Errorf("readcache: %s is asked with no message", k.procedure)
	}
	asked, err := proto.MarshalOptions{Deterministic: true}.Marshal(message)
	if err != nil {
		return "", err
	}
	// Everything the authenticator read about the person just now: their
	// roles, country, standing and appointment. A changed right is another
	// key.
	who, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	here := c.opts.Now().In(homecountry.Zone())
	sum := sha256.New()
	for _, part := range [][]byte{[]byte(c.opts.Release), who, []byte(countryctx.Wanted(ctx)), []byte(k.procedure), asked,
		[]byte(here.Format(time.DateOnly)), {partOfDay(here)}} {
		_, _ = fmt.Fprintf(sum, "%d:", len(part))
		_, _ = sum.Write(part)
	}
	return fmt.Sprintf("%sFY%s:person:%s:%s:%s", c.prefix, schooldirectory.FYOfDay(here), p.UserID, k.name(request.Any()),
		hex.EncodeToString(sum.Sum(nil)[:16])), nil
}

// partOfDay changes when a page's greeting does.
func partOfDay(t time.Time) byte {
	switch h := t.Hour(); {
	case h < 12:
		return 'm'
	case h < 17:
		return 'a'
	}
	return 'e'
}

// savedBy is who makes the save of ctx.
func savedBy(ctx context.Context) string {
	p, _ := auth.PrincipalFrom(ctx)
	return p.UserID
}
