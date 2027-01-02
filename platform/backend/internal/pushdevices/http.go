package pushdevices

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/noticesettings"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pushdelivery"
)

const base = "/api/v1/notifications/"

// Authenticator authenticates a Bearer Authorization header.
type Authenticator interface {
	Authenticate(ctx context.Context, header string) (auth.Principal, error)
}

// refusal is an answer in words the person can act on.
type refusal struct {
	status       int
	reason, text string
}

func (r *refusal) Error() string { return r.text }

var (
	notHere   = &refusal{http.StatusConflict, "not_configured", "Phone notifications are not set up on this server yet."}
	notUsable = &refusal{http.StatusBadRequest, "not_usable", "This device can't be used for notifications."}
	allOff    = &refusal{http.StatusConflict, "all_off", "Phone and desktop notifications are off in your settings below. Turn them on, save, then send the test again."}
	unread    = &refusal{http.StatusBadRequest, "not_read", "That request couldn't be read."}
)

type settingsJSON struct {
	Phone        bool   `json:"phone"`
	Email        bool   `json:"email"`
	Sound        bool   `json:"sound"`
	Vibration    bool   `json:"vibration"`
	Previews     bool   `json:"previews"`
	DailySummary bool   `json:"dailySummary"`
	QuietOn      bool   `json:"quietOn"`
	QuietFrom    int    `json:"quietFrom"`
	QuietTo      int    `json:"quietTo"`
	Zone         string `json:"zone"`
	// Kinds is the table, in its order; the centre always holds every one.
	Kinds []kindJSON `json:"kinds"`
}

type kindJSON struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Phone   bool   `json:"phone"`
	Desktop bool   `json:"desktop"`
	Email   bool   `json:"email"`
}

func shown(s noticesettings.Settings) settingsJSON {
	out := settingsJSON{Phone: s.PushOn, Email: s.EmailOn, Sound: s.Sound, Vibration: s.Vibration, Previews: s.Previews,
		DailySummary: s.DailySummary, QuietOn: s.QuietOn, QuietFrom: s.QuietFrom, QuietTo: s.QuietTo, Zone: s.Zone}
	for _, k := range noticesettings.Kinds {
		out.Kinds = append(out.Kinds, kindJSON{Key: k.Key, Label: k.Label, Phone: s.Wants(k.Key, noticesettings.Phone),
			Desktop: s.Wants(k.Key, noticesettings.Desktop), Email: s.Wants(k.Key, noticesettings.Email)})
	}
	return out
}

func (in settingsJSON) kept() noticesettings.Settings {
	s := noticesettings.Defaults()
	s.PushOn, s.EmailOn, s.Sound, s.Vibration, s.Previews = in.Phone, in.Email, in.Sound, in.Vibration, in.Previews
	s.DailySummary, s.QuietOn, s.QuietFrom, s.QuietTo, s.Zone = in.DailySummary, in.QuietOn, in.QuietFrom, in.QuietTo, in.Zone
	for _, k := range in.Kinds {
		if noticesettings.Known(k.Key) {
			s.Choose(k.Key, noticesettings.Phone, k.Phone)
			s.Choose(k.Key, noticesettings.Desktop, k.Desktop)
			s.Choose(k.Key, noticesettings.Email, k.Email)
		}
	}
	return s
}

func reasonOf(raw string) string {
	if raw == "signed_out" {
		return raw
	}
	return "turned_off"
}

func read(r *http.Request, into any) error {
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<16)).Decode(into); err != nil {
		return unread
	}
	return nil
}

// RegisterHTTP mounts the person's side of notifications on mux.
func (s *Service) RegisterHTTP(mux *http.ServeMux, auther Authenticator, logger *slog.Logger) {
	handle := func(pattern string, answer func(ctx context.Context, p auth.Principal, r *http.Request) (any, error)) {
		method, path, _ := strings.Cut(pattern, " ")
		mux.HandleFunc(method+" "+base+path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			p, err := auther.Authenticate(r.Context(), r.Header.Get("Authorization"))
			if err != nil {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "Sign in first."})
				return
			}
			out, err := answer(r.Context(), p, r)
			var no *refusal
			switch {
			case errors.As(err, &no):
				w.WriteHeader(no.status)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": no.text, "reason": no.reason})
			case err != nil:
				logger.ErrorContext(r.Context(), "notifications: a request failed", slog.String("path", path), slog.String("error", err.Error()))
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "That didn't work. Try again."})
			default:
				_ = json.NewEncoder(w).Encode(out)
			}
		})
	}

	handle("GET push/config", func(ctx context.Context, p auth.Principal, _ *http.Request) (any, error) {
		return s.Config(ctx, p.UserID)
	})
	handle("POST push/subscribe", func(ctx context.Context, p auth.Principal, r *http.Request) (any, error) {
		var in struct {
			Endpoint  string `json:"endpoint"`
			Keys      struct{ P256dh, Auth string }
			UserAgent string `json:"userAgent"`
			Announce  bool   `json:"announce"`
		}
		if err := read(r, &in); err != nil {
			return nil, err
		}
		if s.Senders.Web == nil {
			return nil, notHere
		}
		endpoint := strings.TrimSpace(in.Endpoint)
		if pushdelivery.CheckBrowser(endpoint, in.Keys.P256dh, in.Keys.Auth, s.Senders.Web.Config.ExtraHosts) != nil {
			return nil, notUsable
		}
		label := browserLabel(in.UserAgent)
		id, err := s.turnOn(ctx, p.UserID, device{kind: "web", endpoint: endpoint, p256dh: strings.TrimSpace(in.Keys.P256dh),
			auth: strings.TrimSpace(in.Keys.Auth), userAgent: in.UserAgent, label: label}, in.Announce)
		return map[string]any{"ok": true, "id": id, "device": label}, err
	})
	handle("POST push/unsubscribe", func(ctx context.Context, p auth.Principal, r *http.Request) (any, error) {
		var in struct{ Endpoint, Reason string }
		if err := read(r, &in); err != nil {
			return nil, err
		}
		n, err := s.turnOff(ctx, `SELECT gateway_push_devices.turn_off($1, $2, $3, $4)`, p.UserID, strings.TrimSpace(in.Endpoint),
			reasonOf(in.Reason), s.Now().UTC())
		return map[string]any{"ok": true, "removed": n}, err
	})
	handle("POST push/app", func(ctx context.Context, p auth.Principal, r *http.Request) (any, error) {
		var in struct {
			Token, Platform, Model string
			Asked                  bool
		}
		if err := read(r, &in); err != nil {
			return nil, err
		}
		platform := strings.ToLower(strings.TrimSpace(in.Platform))
		if !s.Senders.AppReady(platform) {
			return nil, notHere
		}
		token := strings.TrimSpace(in.Token)
		if s.Senders.CheckApp(platform, token) != nil {
			return nil, notUsable
		}
		label := map[string]string{"android": "Android", "ios": "iPhone"}[platform] + " · Edify app"
		id, err := s.turnOn(ctx, p.UserID, device{kind: platform, endpoint: token, userAgent: in.Model, label: label}, in.Asked)
		return map[string]any{"ok": true, "id": id, "device": label}, err
	})
	handle("POST push/test", func(ctx context.Context, p auth.Principal, _ *http.Request) (any, error) {
		n, err := s.Try(ctx, p.UserID)
		return map[string]any{"devices": n}, err
	})
	handle("GET push/devices", func(ctx context.Context, p auth.Principal, _ *http.Request) (any, error) {
		list, err := s.Devices(ctx, p.UserID)
		if list == nil {
			list = []Device{}
		}
		return map[string]any{"devices": list}, err
	})
	handle("POST push/devices/{id}/off", func(ctx context.Context, p auth.Principal, r *http.Request) (any, error) {
		n, err := s.turnOff(ctx, `SELECT gateway_push_devices.turn_off_listed($1, $2, $3)`, p.UserID, r.PathValue("id"), s.Now().UTC())
		return map[string]any{"ok": true, "removed": n}, err
	})
	handle("GET settings", func(ctx context.Context, p auth.Principal, _ *http.Request) (any, error) {
		held, err := noticesettings.Load(ctx, s.DB, p.UserID)
		return shown(held), err
	})
	handle("POST settings", func(ctx context.Context, p auth.Principal, r *http.Request) (any, error) {
		var in settingsJSON
		if err := read(r, &in); err != nil {
			return nil, err
		}
		tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
		if err != nil {
			return nil, err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if err := noticesettings.Save(ctx, tx, p.UserID, in.kept(), s.Now().UTC()); err != nil {
			if errors.Is(err, noticesettings.ErrInvalid) {
				_, words, _ := strings.Cut(err.Error(), ": ")
				return nil, &refusal{http.StatusBadRequest, "invalid", strings.ToUpper(words[:1]) + words[1:] + "."}
			}
			return nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		return map[string]bool{"saved": true}, nil
	})
	handle("POST {id}/open", func(ctx context.Context, p auth.Principal, r *http.Request) (any, error) {
		return s.Open(ctx, p, r.PathValue("id"), r.URL.Query().Get("together") == "1")
	})
}
