package memroom

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"connectrpc.com/connect"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/apierr"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

const busyWords = "Edify is very busy just now and could not do this. Nothing was changed. Please try again in a moment."

func busy(ctx context.Context) error {
	return apierr.New(ctx, connect.CodeResourceExhausted, apierr.ReasonBusy, busyWords)
}

// Interceptor gives each call its place in the room. It belongs inside the
// kept pages' interceptor: a page kept, or being made for someone else, needs
// no room of its own.
func (r *Room) Interceptor() connect.UnaryInterceptorFunc {
	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, request connect.AnyRequest) (connect.AnyResponse, error) {
			inner, leave, err := r.Enter(ctx, kindOf(ctx, request.Spec().Procedure, request.Any()), 0)
			if err != nil {
				if ctx.Err() != nil {
					return nil, err
				}
				return nil, busy(ctx)
			}
			defer leave()
			response, err := next(inner, request)
			if err != nil && Stopped(inner) {
				return nil, busy(ctx)
			}
			return response, err
		}
	}
}

// kindOf is what requests like this one are remembered by: the call or page,
// and the role reading it, since a role decides how much of the country a
// page covers. A record's own id is not part of it.
func kindOf(ctx context.Context, procedure string, message any) string {
	what := procedure
	if p, ok := auth.PrincipalFrom(ctx); ok {
		what += " " + p.ActiveRole
	}
	if m, ok := message.(interface{ GetPath() string }); ok {
		path, _, _ := strings.Cut(m.GetPath(), "?")
		for part := range strings.SplitSeq(path, "/") {
			if len(part) > 24 || strings.ContainsAny(part, "0123456789") {
				part = "*"
			}
			what += "/" + part
		}
	}
	return what[:min(len(what), 200)]
}

// open are the addresses that wait for nothing: they hold a connection for
// hours, or say how the gateway is.
var open = map[string]bool{"/api/v1/realtime/stream": true, "/healthz": true, "/readyz": true, "/metrics": true, "/api/v1/realtime/stats": true}

// HTTP gives the addresses beside the calls (downloads, uploads, forms) their
// place. The calls themselves have theirs from Interceptor.
func (r *Room) HTTP(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if open[request.URL.Path] || strings.HasPrefix(request.URL.Path, "/edify.") || strings.HasPrefix(request.URL.Path, "/grpc.") {
			mux.ServeHTTP(w, request)
			return
		}
		_, pattern := mux.Handler(request)
		inner, leave, err := r.Enter(request.Context(), pattern, 2*max(0, request.ContentLength))
		if err != nil {
			w.Header().Set("Retry-After", "10")
			http.Error(w, busyWords, http.StatusServiceUnavailable)
			return
		}
		defer leave()
		mux.ServeHTTP(w, request.WithContext(inner))
	})
}

// WriteMetrics writes the room's figures for monitoring.
func (r *Room) WriteMetrics(w io.Writer) error {
	n := r.Report()
	_, err := fmt.Fprintf(w, "# TYPE edify_memory_bytes gauge\nedify_memory_bytes{state=\"held\"} %d\nedify_memory_bytes{state=\"server\"} %d\n"+
		"# TYPE edify_memory_requests gauge\nedify_memory_requests{state=\"inside\"} %d\nedify_memory_requests{state=\"waiting\"} %d\n"+
		"# TYPE edify_memory_requests_total counter\nedify_memory_requests_total{outcome=\"waited\"} %d\nedify_memory_requests_total{outcome=\"refused\"} %d\nedify_memory_requests_total{outcome=\"stopped\"} %d\n",
		n.Held, n.Server, n.Inside, n.Waiting, n.Waited, n.Refused, n.Stopped)
	if err != nil {
		return err
	}
	for _, need := range n.Largest {
		if _, err := fmt.Fprintf(w, "edify_memory_need_bytes{what=%q} %d\n", need.What, need.Bytes); err != nil {
			return err
		}
	}
	return nil
}
