"""Show that putting the new app's schemas and permissions on a copy of a
country's database changes none of its records.

    python rehearsal.py snapshot postgresql://localhost/uganda_copy_test > before.json
    …add the new schemas and permission files…
    python rehearsal.py snapshot postgresql://localhost/uganda_copy_test > after.json
    python rehearsal.py compare before.json after.json

A snapshot holds, for each table, how many records it has and one fingerprint
of everything in them, and for each money and work table its count and totals by
financial year and state. It names no person or school, but the totals are the
country's own: keep it off the repository.

Reads only, in a session PostgreSQL keeps read-only. The database must be on
this machine and its name must end in _test, so it cannot be the live one.
"""

import json
import sys

import psycopg

# The columns that hold money or a count worth adding up, table by table.
TOTALS = {
    "activity": [],
    "activity_schedule_cost_line": ["amount"],
    "advance_request": [
        "amount",
        "disbursed_amount",
        "accounted_amount",
        "returned_amount",
        "reimbursed_amount",
    ],
    "weekly_fund_request": [
        "total_amount",
        "disbursed_amount",
        "accounted_amount",
        "returned_amount",
    ],
    "fund_request": [
        "total_amount",
        "disbursed_amount",
        "accounted_amount",
        "returned_amount",
    ],
    "disbursement": ["amount_disbursed"],
    "monthly_work_plan_budget": ["program_total", "admin_total", "total_amount"],
    "partner_invoice": ["system_total", "payable_amount"],
    "partner_payment": ["amount_paid"],
    "school": ["enrollment"],
    "ssa_record": [],
    "ssa_score": ["score"],
}
GROUPS = ["fy", "status"]


def connect(dsn):
    db = psycopg.connect(
        dsn, options="-c default_transaction_read_only=on", autocommit=True
    )
    host = db.info.host or ""
    if not db.info.dbname.endswith("_test") or not (
        host.startswith("/") or host in ("", "localhost", "127.0.0.1", "::1")
    ):
        sys.exit("only a copy on this machine whose name ends in _test")
    return db


def tables(db):
    return db.execute(
        """SELECT n.nspname, c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE c.relkind IN ('r', 'p') AND NOT c.relispartition AND n.nspname NOT LIKE 'pg\\_%' AND n.nspname <> 'information_schema'
 ORDER BY 1, 2"""
    ).fetchall()


def snapshot(dsn):
    out = {"tables": {}, "totals": {}}
    with connect(dsn) as db, db.transaction():
        # One moment for every table, and one spelling for every value.
        db.execute("SET TRANSACTION ISOLATION LEVEL REPEATABLE READ")
        db.execute("SET LOCAL timezone = 'UTC'")
        for schema, table in tables(db):
            cols = {
                c
                for (c,) in db.execute(
                    "SELECT column_name FROM information_schema.columns WHERE table_schema = %s AND table_name = %s",
                    (schema, table),
                )
            }
            name = f'"{schema}"."{table}"'
            # Each row's own fingerprint, added up: the order of rows is not a change.
            count, mark = db.execute(
                f"""SELECT count(*), COALESCE(sum(('x' || left(h, 15))::bit(60)::bigint::numeric), 0)::text
 || '-' || COALESCE(sum(('x' || right(h, 15))::bit(60)::bigint::numeric), 0)::text FROM (SELECT md5(t::text) AS h FROM {name} t) x"""
            ).fetchone()
            out["tables"][f"{schema}.{table}"] = {"records": count, "mark": mark}
            if schema != "public" or table not in TOTALS:
                continue
            by = [g for g in GROUPS if g in cols]
            adds = [c for c in TOTALS[table] if c in cols]
            picks = [f"COALESCE({g}::text, '')" for g in by] + ["count(*)"]
            picks += [f"COALESCE(sum({c}), 0)::text" for c in adds]
            group = f" GROUP BY {', '.join(by)}" if by else ""
            rows = db.execute(f"SELECT {', '.join(picks)} FROM {name}{group}")
            out["totals"][table] = {
                " · ".join(r[: len(by)]) or "all": dict(
                    zip(["records", *adds], r[len(by) :], strict=True)
                )
                for r in rows
            }
    print(json.dumps(out, indent=1, sort_keys=True))


def compare(before, after):
    old, new = (json.load(open(p)) for p in (before, after))
    changed = [t for t, was in old["tables"].items() if new["tables"].get(t) != was]
    moved = [t for t, was in old["totals"].items() if new["totals"].get(t) != was]
    added = sorted(set(new["tables"]) - set(old["tables"]))
    records = sum(t["records"] for t in old["tables"].values())
    for t in changed:
        now = new["tables"].get(t, {"records": "gone"})
        print(
            f"CHANGED {t}: {old['tables'][t]['records']} records, now {now['records']}"
        )
    for t in moved:
        print(f"TOTALS DIFFER {t}")
    print(
        f"{len(old['tables'])} tables and {records} records before; "
        f"{len(changed)} tables changed, {len(moved)} totals differ, {len(added)} tables added: {', '.join(added)}"
    )
    sys.exit(1 if changed or moved else 0)


if __name__ == "__main__":
    if sys.argv[1:2] == ["snapshot"] and len(sys.argv) == 3:
        snapshot(sys.argv[2])
    elif sys.argv[1:2] == ["compare"] and len(sys.argv) == 4:
        compare(sys.argv[2], sys.argv[3])
    else:
        sys.exit(__doc__)
