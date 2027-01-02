// Command countryhost runs a place countries' copies of Edify live
// (internal/countryhost, docs/migration/203-separate-country-copies.md).
//
//	countryhost run
//	countryhost mark-blank   # after platform/deploy/country/make-blank.sh
//
// Its database address must be a role that may create databases and roles on
// a server that holds no other system: never Uganda's. It is checked by the
// production guard, and production is refused.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/countrybuild"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/countryhost"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "countryhost:", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: countryhost run|mark-blank")
	}
	cfg, err := config.LoadGuard(os.Getenv)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	switch args[0] {
	case "mark-blank":
		builder, err := countrybuild.New(cfg, os.Getenv("EDIFY_HOST_DATABASE_URL"), os.Getenv("EDIFY_HOST_BLANK_DATABASE"))
		if err != nil {
			return err
		}
		return builder.MarkBlank(ctx)
	case "run":
		settings, err := countryhost.Load(os.Environ())
		if err != nil {
			return err
		}
		builder, err := countrybuild.New(cfg, settings.AdminURL, settings.Blank)
		if err != nil {
			return err
		}
		(&countryhost.Host{Settings: settings, Builder: builder, Logger: logger}).Run(ctx)
		return nil
	}
	return fmt.Errorf("unknown command %q", args[0])
}
