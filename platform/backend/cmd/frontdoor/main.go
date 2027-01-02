// Command frontdoor is Edify's one address for every country
// (internal/frontdoor, docs/migration/203-separate-country-copies.md).
//
//	frontdoor serve
//	frontdoor register --settings=FILE --gateway=URL --web=URL   # a copy already running, such as Uganda's
//	frontdoor add-place --name=europe-1 --label="Europe (Amsterdam)"
//	frontdoor grant-admin --email=… | revoke-admin --email=…
//
// register and add-place print a key once: it goes in that copy's
// EDIFY_DOOR_KEY, or that place's EDIFY_DOOR_PLACE_KEY, and only its hash is
// kept. The door has its own database (EDIFY_DOOR_DATABASE_URL), checked by
// the same production guard as every other, and never opens a country's.
package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/dbguard"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/frontdoor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "frontdoor:", err)
		os.Exit(1)
	}
}

func newKey() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func run(logger *slog.Logger, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: frontdoor serve|register|add-place|grant-admin|revoke-admin")
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	settingsFile := flags.String("settings", "", "a file with the country's settings, as EDIFY_COUNTRY holds them")
	gateway := flags.String("gateway", "", "where the copy's gateway answers")
	web := flags.String("web", "", "where the copy's web answers")
	name := flags.String("name", "", "the place's short name")
	label := flags.String("label", "", "what people read for the place")
	email := flags.String("email", "", "the platform administrator's address")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	cfg, err := config.LoadGuard(os.Getenv)
	if err != nil {
		return err
	}
	dsn := os.Getenv("EDIFY_DOOR_DATABASE_URL")
	if dsn == "" {
		return errors.New("EDIFY_DOOR_DATABASE_URL is required")
	}
	if _, err := dbguard.CheckDSN(dbguard.PolicyFrom(cfg), dsn); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return errors.New("the door's database address cannot be read")
	}
	defer pool.Close()
	store, err := frontdoor.NewStore(ctx, pool, os.Getenv("EDIFY_DOOR_EMAIL_KEY"))
	if err != nil {
		return err
	}
	switch args[0] {
	case "serve":
		return serve(ctx, logger, store)
	case "register":
		raw, err := os.ReadFile(*settingsFile)
		if err != nil {
			return errors.New("--settings must name a file with the country's settings")
		}
		var s homecountry.Settings
		if err := json.Unmarshal(raw, &s); err != nil {
			return errors.New("the settings file could not be read")
		}
		if *gateway == "" || *web == "" {
			return errors.New("--gateway and --web are required")
		}
		key, err := newKey()
		if err != nil {
			return err
		}
		if err := store.Register(ctx, s, *gateway, *web, key); err != nil {
			return err
		}
		fmt.Println(key)
	case "add-place":
		key, err := newKey()
		if err != nil {
			return err
		}
		if err := store.AddPlace(ctx, *name, strings.TrimSpace(*label), key); err != nil {
			return errors.New("--name must be small letters, digits and hyphens, and --label says where it is")
		}
		fmt.Println(key)
	case "grant-admin", "revoke-admin":
		if !strings.Contains(*email, "@") {
			return errors.New("--email is required")
		}
		return store.SetPlatformAdmin(ctx, *email, args[0] == "grant-admin")
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
	return nil
}

func serve(ctx context.Context, logger *slog.Logger, store *frontdoor.Store) error {
	manager := os.Getenv("EDIFY_DOOR_MANAGER_KEY")
	if manager != "" && len(manager) < 32 {
		return errors.New("EDIFY_DOOR_MANAGER_KEY must be at least 32 characters")
	}
	addr := os.Getenv("EDIFY_DOOR_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	door := &frontdoor.Door{Store: store, Logger: logger, ManagerKey: manager, TrustProxy: os.Getenv("EDIFY_TRUST_PROXY_HEADERS") == "true"}
	// No write timeout: live updates and large downloads pass through, and
	// each copy keeps its own limits.
	server := &http.Server{Addr: addr, Handler: door.Handler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 2 * time.Minute}
	failed := make(chan error, 1)
	go func() {
		logger.Info("front door open", slog.String("addr", addr))
		if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			failed <- err
		}
	}()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	closing, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return server.Shutdown(closing)
}
