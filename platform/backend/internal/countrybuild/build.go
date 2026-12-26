package countrybuild

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/accounts"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/dbguard"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/installation"
)

// Notes on a database (COMMENT ON DATABASE) that say what it is: only a
// database marked blank is cloned, and only one this package itself left
// half made is ever removed.
const (
	blankMark    = "edify: blank country database"
	buildingMark = "edify: country being made: "
	countryMark  = "edify: country database: "
)

// Builder makes countries' databases on one database server.
type Builder struct {
	// AdminURL opens the server as a role that may create databases and
	// roles. It is never given to a country's copy.
	AdminURL string
	// Blank is the blank database's name.
	Blank string
	Now   func() time.Time
	// Shared allows a server that holds other databases: a developer's or a
	// test's. Everywhere else a country is only made on a server that holds
	// countries and nothing more, and never beside Uganda's own database.
	Shared bool
}

// New checks the server's address with the production guard, as everything
// that opens a database does.
func New(cfg config.Config, adminURL, blank string) (*Builder, error) {
	if _, err := dbguard.CheckDSN(dbguard.PolicyFrom(cfg), adminURL); err != nil {
		return nil, err
	}
	if blank == "" {
		return nil, errors.New("countrybuild: the blank database is not named")
	}
	return &Builder{AdminURL: adminURL, Blank: blank, Now: time.Now, Shared: cfg.Env == config.Development || cfg.Env == config.Test}, nil
}

// Database and Role are the names a country's database and its copy's
// sign-in have: from its two letters, which Clean has checked.
func Database(code string) string { return "edify_country_" + strings.ToLower(code) }

// Role is the only role that may open the country's database, beside the
// server's administrator.
func Role(code string) string { return "edify_copy_" + strings.ToLower(code) }

// URL is the address the country's copy opens its database with.
func (b *Builder) URL(code, password string) (string, error) {
	u, err := url.Parse(b.AdminURL)
	if err != nil {
		return "", errors.New("countrybuild: the database server's address cannot be read")
	}
	u.User = url.UserPassword(Role(code), password)
	u.Path = "/" + Database(code)
	return u.String(), nil
}

func (b *Builder) connect(ctx context.Context, database string) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig(b.AdminURL)
	if err != nil {
		return nil, errors.New("countrybuild: the database server's address cannot be read")
	}
	if database != "" {
		cfg.Database = database
	}
	cfg.RuntimeParams["application_name"] = "edify-country-setup"
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		// The error can repeat the address.
		return nil, errors.New("countrybuild: the database server did not answer")
	}
	return conn, nil
}

func quote(name string) string { return pgx.Identifier{name}.Sanitize() }

func literalOf(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func mark(ctx context.Context, conn *pgx.Conn, database string) (exists bool, note string, err error) {
	err = conn.QueryRow(ctx, `SELECT COALESCE(shobj_description(oid, 'pg_database'), '') FROM pg_database WHERE datname = $1`, database).Scan(&note)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, "", nil
	}
	if err != nil {
		return false, "", fmt.Errorf("countrybuild: looking for %s: %w", database, err)
	}
	return true, note, nil
}

// Made is a finished country's database.
type Made struct {
	// Invitation is the first administrator's one-time token; empty when the
	// database was already there.
	Invitation string
	Existed    bool
}

// Build makes the country's database, or finds the one already made. step
// is told, in words, what it is doing. A build that stopped part-way is
// started again from nothing.
func (b *Builder) Build(ctx context.Context, s Spec, password string, step func(string)) (Made, error) {
	s, err := s.Clean()
	if err != nil {
		return Made{}, err
	}
	if len(password) < 24 || strings.ContainsAny(password, "'\\\x00") {
		return Made{}, errors.New("countrybuild: the copy's database password is too weak")
	}
	code, database := s.Settings.Code, Database(s.Settings.Code)
	server, err := b.connect(ctx, "")
	if err != nil {
		return Made{}, err
	}
	defer func() { _ = server.Close(context.Background()) }()
	if !b.Shared {
		if err := b.alone(ctx, server); err != nil {
			return Made{}, err
		}
	}
	// One build of a country at a time, whichever process asks.
	if _, err := server.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, database); err != nil {
		return Made{}, fmt.Errorf("countrybuild: waiting for the country's turn: %w", err)
	}

	exists, note, err := mark(ctx, server, database)
	if err != nil {
		return Made{}, err
	}
	switch {
	case exists && note == countryMark+code:
		if err := b.confirm(ctx, s.Settings); err != nil {
			return Made{}, err
		}
		return Made{Existed: true}, b.openTo(ctx, server, code, password)
	case exists && note == buildingMark+code:
		step("Clearing an unfinished attempt")
		if _, err := server.Exec(ctx, `DROP DATABASE `+quote(database)+` WITH (FORCE)`); err != nil {
			return Made{}, fmt.Errorf("countrybuild: clearing the unfinished database: %w", err)
		}
	case exists:
		return Made{}, fmt.Errorf("countrybuild: a database named %s is already there and is not one this setup made", database)
	}

	blankThere, blankNote, err := mark(ctx, server, b.Blank)
	if err != nil {
		return Made{}, err
	}
	if !blankThere || blankNote != blankMark {
		return Made{}, fmt.Errorf("%w: %s", errNotBlank, b.Blank)
	}
	step("Making the database")
	if _, err := server.Exec(ctx, `CREATE DATABASE `+quote(database)+` TEMPLATE `+quote(b.Blank)); err != nil {
		return Made{}, fmt.Errorf("countrybuild: copying the blank database: %w", err)
	}
	if _, err := server.Exec(ctx, `COMMENT ON DATABASE `+quote(database)+` IS `+literalOf(buildingMark+code)); err != nil {
		return Made{}, fmt.Errorf("countrybuild: marking the database: %w", err)
	}
	// Closed to everyone before a row of the country's is in it.
	if _, err := server.Exec(ctx, `REVOKE ALL ON DATABASE `+quote(database)+` FROM PUBLIC`); err != nil {
		return Made{}, fmt.Errorf("countrybuild: closing the database: %w", err)
	}

	step("Adding the settings, places and first administrator")
	conn, err := b.connect(ctx, database)
	if err != nil {
		return Made{}, err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	var out Made
	if err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		out.Invitation, err = fill(ctx, tx, s, b.Now().UTC())
		return err
	}); err != nil {
		return Made{}, err
	}
	step("Checking the database is this country's alone")
	if err := b.openTo(ctx, server, code, password); err != nil {
		return Made{}, err
	}
	if _, err := conn.Exec(ctx, `ANALYZE`); err != nil {
		return Made{}, fmt.Errorf("countrybuild: measuring the database: %w", err)
	}
	if _, err := server.Exec(ctx, `COMMENT ON DATABASE `+quote(database)+` IS `+literalOf(countryMark+code)); err != nil {
		return Made{}, fmt.Errorf("countrybuild: marking the database: %w", err)
	}
	return out, nil
}

// alone checks that the server holds only what the country setup made. Every
// copy's sign-in belongs to the one gateway role, so any other database here
// that is open to everyone, as a new one is, would be open to every country.
func (b *Builder) alone(ctx context.Context, server *pgx.Conn) error {
	var strange []string
	if err := server.QueryRow(ctx, `SELECT COALESCE(array_agg(d.datname ORDER BY d.datname), '{}') FROM pg_database d
WHERE d.datallowconn AND NOT d.datistemplate AND d.datname <> 'postgres' AND d.datname <> current_database() AND d.datname <> $1
  AND COALESCE(shobj_description(d.oid, 'pg_database'), '') NOT LIKE 'edify: country%'
  AND EXISTS (SELECT 1 FROM aclexplode(COALESCE(d.datacl, acldefault('d', d.datdba))) a WHERE a.grantee = 0 AND a.privilege_type = 'CONNECT')`,
		b.Blank).Scan(&strange); err != nil {
		return fmt.Errorf("countrybuild: looking for other systems on the server: %w", err)
	}
	if len(strange) > 0 {
		return fmt.Errorf("countrybuild: the database server also holds %s, which every country's copy could open: countries need a server of their own", strings.Join(strange, ", "))
	}
	return nil
}

// openTo gives the country's copy its own sign-in to its own database, and
// checks that sign-in can open no other country's.
func (b *Builder) openTo(ctx context.Context, server *pgx.Conn, code, password string) error {
	role, database := Role(code), Database(code)
	var exists bool
	if err := server.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, role).Scan(&exists); err != nil {
		return fmt.Errorf("countrybuild: looking for the copy's sign-in: %w", err)
	}
	statements := []string{}
	if !exists {
		statements = append(statements, `CREATE ROLE `+quote(role)+` LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION`)
	}
	statements = append(statements,
		// A setting on a role is not passed to its members: said again here.
		`ALTER ROLE `+quote(role)+` SET default_transaction_read_only = on`,
		`GRANT edify_gateway TO `+quote(role),
		`GRANT CONNECT ON DATABASE `+quote(database)+` TO `+quote(role),
		`ALTER ROLE `+quote(role)+` PASSWORD `+literalOf(password))
	for _, sql := range statements {
		if _, err := server.Exec(ctx, sql); err != nil {
			return errors.New("countrybuild: the copy's sign-in to its database could not be made")
		}
	}
	var others []string
	if err := server.QueryRow(ctx, `SELECT COALESCE(array_agg(d.datname ORDER BY d.datname), '{}') FROM pg_database d
WHERE d.datname <> $1 AND shobj_description(d.oid, 'pg_database') LIKE 'edify: country%'
  AND has_database_privilege($2, d.oid, 'CONNECT')`, database, role).Scan(&others); err != nil {
		return fmt.Errorf("countrybuild: checking the other countries' databases: %w", err)
	}
	if len(others) > 0 {
		return fmt.Errorf("countrybuild: %s could also open %s", role, strings.Join(others, ", "))
	}
	return nil
}

// confirm checks that a finished database is sealed to these settings.
func (b *Builder) confirm(ctx context.Context, want homecountry.Settings) error {
	conn, err := b.connect(ctx, Database(want.Code))
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	return installation.Matches(ctx, conn, want)
}

// Refresh follows an update of the platform on a country's database: the
// setup files write their functions again with Uganda as the fallback, and
// this puts the country back in them. The copy is started only after it.
func (b *Builder) Refresh(ctx context.Context, s homecountry.Settings) error {
	conn, err := b.connect(ctx, Database(s.Code))
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if err := installation.Matches(ctx, conn, s); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if err := Localize(ctx, tx, s); err != nil {
			return err
		}
		// The setup files take back what they did not give.
		if _, err := tx.Exec(ctx, grants); err != nil {
			return fmt.Errorf("countrybuild: letting the country add places: %w", err)
		}
		return registerAdded(ctx, tx)
	})
}

// Reinvite makes the first administrator a new one-time link.
func (b *Builder) Reinvite(ctx context.Context, code string) (token string, err error) {
	conn, err := b.connect(ctx, Database(code))
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		token, err = accounts.ReinviteFirstAdministrator(ctx, tx, b.Now().UTC())
		return err
	})
	return token, err
}

// MarkBlank says that a migrated database holds nobody's records and may be
// cloned for new countries, after checking that it is so.
func (b *Builder) MarkBlank(ctx context.Context) error {
	conn, err := b.connect(ctx, b.Blank)
	if err != nil {
		return err
	}
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error { return checkBlank(ctx, tx) })
	_ = conn.Close(context.Background())
	if err != nil {
		return err
	}
	server, err := b.connect(ctx, "")
	if err != nil {
		return err
	}
	defer func() { _ = server.Close(context.Background()) }()
	_, err = server.Exec(ctx, `COMMENT ON DATABASE `+quote(b.Blank)+` IS `+literalOf(blankMark))
	return err
}
