package server

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/edtech"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/frontdoor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/identity"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/lending"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/memroom"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programlead"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/readcache"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// setup is what a gateway may be given beside its database.
type setup struct {
	kept   *readcache.Cache
	advice programlead.Engine
}

// Setting changes how New sets the gateway up.
type Setting func(*setup)

// WithKept answers pages from kept where they may be; nil keeps none.
func WithKept(kept *readcache.Cache) Setting { return func(s *setup) { s.kept = kept } }

// WithAdvice lets the regional pages ask the analytics worker what to do;
// without it nothing new is recommended.
func WithAdvice(engine programlead.Engine) Setting { return func(s *setup) { s.advice = engine } }

// Admit is a person as their own request would find them, for the pages made
// before the working day.
func Admit(cfg config.Config, pool *pgxpool.Pool) func(context.Context, string) (context.Context, auth.Principal, error) {
	who := auth.NewAuthenticator(auth.NewVerifier(cfg.JWTSecret, time.Now), identity.NewStore(pool)).WithRefusal(orgstructure.NewReach(pool, time.Now).Refusal)
	return func(ctx context.Context, userID string) (context.Context, auth.Principal, error) {
		p, err := who.Admit(ctx, userID)
		return auth.WithPrincipal(ctx, p), p, err
	}
}

// metrics serves the gateway's figures to a monitor (Prometheus) that knows
// token. Without one set there is no such address.
func metrics(mux *http.ServeMux, token string, kept *readcache.Cache, pool *pgxpool.Pool) {
	if token == "" {
		return
	}
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		st := pool.Stat()
		_, _ = fmt.Fprintf(w, "# TYPE edify_db_connections gauge\nedify_db_connections{state=\"used\"} %d\nedify_db_connections{state=\"idle\"} %d\n"+
			"# TYPE edify_db_connections_max gauge\nedify_db_connections_max %d\n# TYPE edify_db_wait_seconds_total counter\nedify_db_wait_seconds_total %g\n",
			st.AcquiredConns(), st.IdleConns(), st.MaxConns(), st.AcquireDuration().Seconds())
		_ = memroom.Process().WriteMetrics(w)
		_ = kept.WriteMetrics(w)
	})
}

// ProgramFigures are what this copy tells the region of its program work.
func ProgramFigures(pool *pgxpool.Pool) func(context.Context) (*frontdoor.Program, error) {
	return programlead.NewService(pool, time.Now, regional.NewService(pool, time.Now)).Figures
}

// LendingFigures are what this copy tells the region of its school loans.
func LendingFigures(pool *pgxpool.Pool) func(context.Context) (*frontdoor.Lending, error) {
	return lending.NewService(pool, time.Now).CountryFigures
}

// EdTechFigures are what this copy tells the region of its schools' technology.
func EdTechFigures(pool *pgxpool.Pool) func(context.Context) (*frontdoor.EdTech, error) {
	return edtech.NewService(pool, time.Now, regional.NewService(pool, time.Now)).CountryFigures
}
