package countryhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/accounts"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/countrybuild"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/frontdoor"
)

const (
	askEvery   = 3 * time.Second
	readyIn    = 90 * time.Second
	retryAfter = 15 * time.Second
)

// Host runs the place.
type Host struct {
	Settings Settings
	Builder  *countrybuild.Builder
	Logger   *slog.Logger

	client http.Client
	making sync.Mutex // one country is made at a time
	mu     sync.Mutex
	copies map[string]*running
}

type running struct {
	stop context.CancelFunc
	done chan struct{}
	// renewing: a new link for the administrator is being made.
	renewing bool
	ended    bool
}

// Run follows the front door's list until ctx ends, then stops every copy.
// The copies go on while the front door cannot be reached.
func (h *Host) Run(ctx context.Context) {
	h.client.Timeout, h.copies = 20*time.Second, map[string]*running{}
	tick := time.NewTicker(askEvery)
	defer tick.Stop()
	quiet := false
	for {
		work, err := h.work(ctx)
		if err == nil {
			h.follow(ctx, work)
		} else if !quiet && ctx.Err() == nil {
			h.Logger.Error("the front door did not answer", slog.String("error", err.Error()))
		}
		quiet = err != nil
		select {
		case <-ctx.Done():
			h.mu.Lock()
			all := make([]*running, 0, len(h.copies))
			for _, c := range h.copies {
				all = append(all, c)
			}
			h.mu.Unlock()
			for _, c := range all {
				<-c.done
			}
			return
		case <-tick.C:
		}
	}
}

func (h *Host) follow(ctx context.Context, work []frontdoor.Work) {
	h.mu.Lock()
	defer h.mu.Unlock()
	wanted := map[string]bool{}
	for _, w := range work {
		if w.State == frontdoor.Paused {
			continue // closed to everyone: nothing of it runs, no reminder is sent
		}
		wanted[w.Code] = true
		c := h.copies[w.Code]
		if c == nil || c.ended {
			own, stop := context.WithCancel(ctx)
			c = &running{stop: stop, done: make(chan struct{})}
			h.copies[w.Code] = c
			go func() {
				defer close(c.done)
				h.look(own, w)
				h.mu.Lock()
				c.ended = true
				h.mu.Unlock()
			}()
		}
		if w.InvitationWanted && !c.renewing {
			c.renewing = true
			go func() {
				h.renew(ctx, w.Code)
				h.mu.Lock()
				c.renewing = false
				h.mu.Unlock()
			}()
		}
	}
	for code, c := range h.copies {
		if !wanted[code] {
			c.stop()
			if c.ended {
				delete(h.copies, code)
			}
		}
	}
}

// look makes the country's database if it is not there, then keeps its
// programs running until ctx ends.
func (h *Host) look(ctx context.Context, w frontdoor.Work) {
	logger := h.Logger.With(slog.String("country", w.Code))
	making := w.State == frontdoor.Requested || w.State == frontdoor.Building
	for ctx.Err() == nil {
		invitation, err := h.prepare(ctx, w, making)
		if err == nil {
			h.run(ctx, logger, w, making, invitation)
			return
		}
		if ctx.Err() != nil {
			return
		}
		logger.Error("the country could not be prepared", slog.String("error", err.Error()))
		if making {
			words := "The country's database could not be made. Nothing of it was kept. Try again, and if it happens again ask whoever looks after this place."
			var spec countrybuild.ErrSpec
			if errors.As(err, &spec) {
				words = spec.Error()
			}
			h.tell(ctx, logger, frontdoor.Report{Code: w.Code, Problem: words})
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(retryAfter):
		}
	}
}

func (h *Host) prepare(ctx context.Context, w frontdoor.Work, making bool) (invitation string, err error) {
	h.making.Lock()
	defer h.making.Unlock()
	password := h.Settings.DatabasePassword(w.Code)
	if making {
		if w.Spec == nil {
			return "", errors.New("countryhost: the front door sent no details for the country")
		}
		made, err := h.Builder.Build(ctx, *w.Spec, password, func(step string) {
			h.tell(ctx, h.Logger, frontdoor.Report{Code: w.Code, Step: step})
		})
		if err != nil {
			return "", err
		}
		invitation = made.Invitation
		if made.Existed {
			// Made before, and the front door was not told.
			if invitation, err = h.Builder.Reinvite(ctx, w.Code); err != nil && !errors.Is(err, accounts.ErrAdministratorActive) {
				return "", err
			}
		}
		h.tell(ctx, h.Logger, frontdoor.Report{Code: w.Code, Step: "Starting the country's own copy of Edify"})
	}
	return invitation, h.Builder.Refresh(ctx, w.Settings)
}

func (h *Host) invitationLink(code, token string) string {
	if token == "" {
		return ""
	}
	return h.Settings.Link(code, "/set-password?token="+url.QueryEscape(token))
}

func (h *Host) renew(ctx context.Context, code string) {
	h.making.Lock()
	token, err := h.Builder.Reinvite(ctx, code)
	h.making.Unlock()
	r := frontdoor.Report{Code: code, Invitation: h.invitationLink(code, token)}
	switch {
	case errors.Is(err, accounts.ErrAdministratorActive):
		r.Problem = "The first administrator has already chosen a password, so there is no link to renew."
	case err != nil:
		h.Logger.Error("a new link could not be made", slog.String("country", code), slog.String("error", err.Error()))
		r.Problem = "A new link could not be made. Try again."
	}
	h.tell(ctx, h.Logger, r)
}

// run keeps the copy's programs going and says when they answer.
func (h *Host) run(ctx context.Context, logger *slog.Logger, w frontdoor.Work, making bool, invitation string) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	databaseURL, err := h.Builder.URL(w.Code, h.Settings.DatabasePassword(w.Code))
	if err != nil {
		logger.Error("no database address", slog.String("error", err.Error()))
		return
	}
	env, err := h.Settings.environment(w.Settings, databaseURL)
	if err != nil {
		logger.Error("no environment", slog.String("error", err.Error()))
		return
	}
	gatewayPort, webPort := h.Settings.ports(w.Code)
	programs := []program{
		{name: "gateway", path: h.Settings.Gateway, env: env},
		{name: "scheduler", path: h.Settings.Scheduler, env: env},
	}
	checks := []string{fmt.Sprintf("http://%s:%d/readyz", h.Settings.Listen, gatewayPort)}
	report := frontdoor.Report{Code: w.Code, Made: true, GatewayURL: fmt.Sprintf("%s:%d", h.Settings.Advertise, gatewayPort),
		CopyKey: h.Settings.CopyKey(w.Code), Invitation: h.invitationLink(w.Code, invitation)}
	if h.Settings.Web != "" {
		programs = append(programs, program{name: "web", path: "node", dir: h.Settings.Web, env: env,
			args: []string{filepath.Join("node_modules", "next", "dist", "bin", "next"), "start", "-H", h.Settings.Listen, "-p", fmt.Sprint(webPort)}})
		checks = append(checks, fmt.Sprintf("http://%s:%d/login", h.Settings.Listen, webPort))
		report.WebURL = fmt.Sprintf("%s:%d", h.Settings.Advertise, webPort)
	}
	var group sync.WaitGroup
	for _, p := range programs {
		group.Add(1)
		go func() {
			defer group.Done()
			p.keep(ctx, logger, os.Stdout)
		}()
	}
	up := true
	for _, url := range checks {
		up = up && answers(ctx, url, readyIn)
	}
	switch {
	case ctx.Err() != nil:
	case up:
		logger.Info("the country's copy answers", slog.Int("gateway", gatewayPort), slog.Int("web", webPort))
		h.tell(ctx, logger, report)
	case making:
		// The database is there: trying again finds it and only starts it.
		h.tell(ctx, logger, frontdoor.Report{Code: w.Code, Problem: "The country's database is ready, but its copy of Edify did not start. Try again, and if it happens again ask whoever looks after this place."})
		stop()
	default:
		logger.Error("the country's copy does not answer")
	}
	group.Wait()
}

func (h *Host) call(ctx context.Context, method, path string, body any) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, h.Settings.DoorURL+path, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+h.Settings.Key)
	res, err := h.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("countryhost: the front door answered %d: %.200s", res.StatusCode, raw)
	}
	return raw, nil
}

func (h *Host) work(ctx context.Context) ([]frontdoor.Work, error) {
	raw, err := h.call(ctx, http.MethodGet, "/internal/door/place/work", nil)
	if err != nil {
		return nil, err
	}
	var in struct {
		Countries []frontdoor.Work `json:"countries"`
	}
	return in.Countries, json.Unmarshal(raw, &in)
}

// tell reports to the front door, trying a few times: a report that is lost
// leaves the page waiting.
func (h *Host) tell(ctx context.Context, logger *slog.Logger, r frontdoor.Report) {
	tries := 1
	if r.Step == "" {
		tries = 20
	}
	for i := range tries {
		_, err := h.call(ctx, http.MethodPost, "/internal/door/place/report", r)
		if err == nil || ctx.Err() != nil {
			return
		}
		logger.Error("the front door was not told", slog.String("error", err.Error()))
		if i < tries-1 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(askEvery):
			}
		}
	}
}
