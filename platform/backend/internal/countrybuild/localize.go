package countrybuild

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// ugandan finds a value in code or a default that is Uganda's own.
const ugandan = `'(Uganda|UG|UGX)'`

var literal = regexp.MustCompile(ugandan)

func inCountry(sql string, s homecountry.Settings) string {
	return literal.ReplaceAllStringFunc(sql, func(found string) string {
		switch found {
		case `'Uganda'`:
			return `'` + strings.ReplaceAll(s.Name, `'`, `''`) + `'`
		case `'UG'`:
			return `'` + s.Code + `'`
		}
		return `'` + s.Currency + `'`
	})
}

const ours = `NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg\_%'`

// Localize puts the country in the database's own code: the functions, the
// column defaults and the checks the platform's setup files write with
// Uganda as the fallback. It changes no row, and run again changes nothing,
// so it follows every update of a country's database.
func Localize(ctx context.Context, tx pgx.Tx, s homecountry.Settings) error {
	type change struct{ kind, sql string }
	var changes []change
	read := func(kind, sql string) error {
		rows, err := tx.Query(ctx, sql, ugandan)
		if err != nil {
			return fmt.Errorf("countrybuild: reading the %s: %w", kind, err)
		}
		found, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return fmt.Errorf("countrybuild: reading the %s: %w", kind, err)
		}
		for _, f := range found {
			changes = append(changes, change{kind, inCountry(f, s)})
		}
		return nil
	}
	if err := read("functions", `SELECT pg_get_functiondef(p.oid) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
WHERE p.prokind IN ('f', 'p') AND n.nspname `+ours+` AND p.prosrc ~ $1 ORDER BY 1`); err != nil {
		return err
	}
	if err := read("defaults", `SELECT format('ALTER TABLE %I.%I ALTER COLUMN %I SET DEFAULT %s', n.nspname, c.relname, a.attname, pg_get_expr(d.adbin, d.adrelid))
FROM pg_attrdef d JOIN pg_class c ON c.oid = d.adrelid JOIN pg_namespace n ON n.oid = c.relnamespace
JOIN pg_attribute a ON a.attrelid = d.adrelid AND a.attnum = d.adnum
WHERE n.nspname `+ours+` AND pg_get_expr(d.adbin, d.adrelid) ~ $1 ORDER BY 1`); err != nil {
		return err
	}
	if err := read("checks", `SELECT format('ALTER TABLE %1$I.%2$I DROP CONSTRAINT %3$I, ADD CONSTRAINT %3$I %4$s', n.nspname, c.relname, k.conname, pg_get_constraintdef(k.oid))
FROM pg_constraint k JOIN pg_class c ON c.oid = k.conrelid JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE k.contype = 'c' AND n.nspname `+ours+` AND pg_get_constraintdef(k.oid) ~ $1 ORDER BY 1`); err != nil {
		return err
	}
	for _, c := range changes {
		if _, err := tx.Exec(ctx, c.sql); err != nil {
			return fmt.Errorf("countrybuild: putting %s in the %s: %w", s.Name, c.kind, err)
		}
	}
	return nil
}

// textColumns are the public tables' columns that hold words, with their
// types; the record of which updates ran is not one of them.
const textColumns = `SELECT format('%I.%I', n.nspname, c.relname), quote_ident(a.attname), format_type(a.atttypid, NULL)
FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind = 'r' AND a.attnum > 0 AND NOT a.attisdropped AND n.nspname ` + ours + `
  AND c.relname NOT IN ('django_migrations', 'schema_migration')
  AND a.atttypid IN ('text'::regtype, 'varchar'::regtype, 'jsonb'::regtype, 'text[]'::regtype, 'varchar[]'::regtype) ORDER BY 1, 2`

type column struct{ table, name, kind string }

func columns(ctx context.Context, tx pgx.Tx) ([]column, error) {
	rows, err := tx.Query(ctx, textColumns)
	if err != nil {
		return nil, fmt.Errorf("countrybuild: listing the columns: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (column, error) {
		var c column
		err := row.Scan(&c.table, &c.name, &c.kind)
		return c, err
	})
}

// reword puts the country's name and currency in the words the platform's
// own rows carry (help articles, activity descriptions).
func reword(ctx context.Context, tx pgx.Tx, cols []column, s homecountry.Settings) error {
	for _, c := range cols {
		if _, err := tx.Exec(ctx, fmt.Sprintf(`UPDATE %[1]s SET %[2]s =
  regexp_replace(regexp_replace(%[2]s::text, '\mUganda\M', $1::text, 'g'), '\mUGX\M', $2::text, 'g')::%[3]s
WHERE %[2]s::text ~ '\m(Uganda|UGX)\M'`, c.table, c.name, c.kind), s.Name, s.Currency); err != nil {
			return fmt.Errorf("countrybuild: wording %s: %w", c.table, err)
		}
	}
	return nil
}

// leftovers names every place that still holds something of Uganda's: the
// check that finishes a build. A later update of the platform that writes
// new rows for Uganda is caught here, not found by a country's staff.
func leftovers(ctx context.Context, tx pgx.Tx, cols []column) ([]string, error) {
	var found []string
	for _, c := range cols {
		var n int
		if err := tx.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM %s WHERE %s::text ~ '\m(Uganda|Ugandan|UGX|Kampala)\M|^"?UG"?$'`, c.table, c.name)).Scan(&n); err != nil {
			return nil, fmt.Errorf("countrybuild: checking %s: %w", c.table, err)
		}
		if n > 0 {
			found = append(found, fmt.Sprintf("%s.%s (%d)", c.table, c.name, n))
		}
	}
	var code int
	if err := tx.QueryRow(ctx, `SELECT
  (SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname `+ours+` AND p.prosrc ~ $1)
+ (SELECT count(*) FROM pg_attrdef d JOIN pg_class c ON c.oid = d.adrelid JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE n.nspname `+ours+` AND pg_get_expr(d.adbin, d.adrelid) ~ $1)
+ (SELECT count(*) FROM pg_constraint k JOIN pg_namespace n ON n.oid = k.connamespace
    WHERE k.contype = 'c' AND n.nspname `+ours+` AND pg_get_constraintdef(k.oid) ~ $1)
+ (SELECT count(*) FROM pg_views v JOIN pg_namespace n ON n.nspname = v.schemaname WHERE n.nspname `+ours+` AND v.definition ~ $1)`, ugandan).Scan(&code); err != nil {
		return nil, fmt.Errorf("countrybuild: checking the database's code: %w", err)
	}
	if code > 0 {
		found = append(found, fmt.Sprintf("the database's own code (%d)", code))
	}
	return found, nil
}
