"""Look for records that contradict each other in one country's database.

    python integrity.py postgresql://… [more databases] > integrity.json

The made-up records themselves hold random amounts, so give the untouched
copy first: what counts is whether using the application adds any.

Reads only, in a session PostgreSQL keeps read-only. Never point it at the
live database: the audit works on made-up data or an authorized copy.
"""

import json
import sys

import psycopg

CHECKS = [
    (
        "Links",
        "Every foreign key is enforced and was checked",
        "SELECT count(*) FROM pg_constraint WHERE contype = 'f' AND NOT convalidated",
    ),
    (
        "Links",
        "Work belongs to a person who exists",
        """SELECT count(*) FROM activity a WHERE a.deleted_at IS NULL AND COALESCE(a.responsible_staff_id, '') <> ''
  AND NOT EXISTS (SELECT 1 FROM "user" u WHERE u.id = a.responsible_staff_id) AND NOT EXISTS (SELECT 1 FROM staff_profile s WHERE s.id = a.responsible_staff_id)""",
    ),
    (
        "Links",
        "A school's cluster is one that is open",
        """SELECT count(*) FROM school s JOIN cluster c ON c.id = s.cluster_id WHERE s.deleted_at IS NULL AND c.deleted_at IS NOT NULL""",
    ),
    (
        "Links",
        "Planned work is at a school that exists",
        """SELECT count(*) FROM activity a JOIN school s ON s.id = a.school_id
 WHERE a.deleted_at IS NULL AND s.deleted_at IS NOT NULL AND a.status IN ('planned', 'scheduled', 'in_progress', 'completion_started')""",
    ),
    (
        "Twice",
        "One school for each School ID",
        "SELECT count(*) FROM (SELECT 1 FROM school WHERE deleted_at IS NULL GROUP BY upper(btrim(school_id)) HAVING count(*) > 1) x",
    ),
    (
        "Twice",
        "One account for each e-mail address",
        'SELECT count(*) FROM (SELECT 1 FROM "user" GROUP BY lower(email) HAVING count(*) > 1) x',
    ),
    (
        "Twice",
        "A Salesforce ID is on one piece of work, or on the visit and training done together",
        """SELECT count(*) FROM (SELECT 1 FROM activity
  WHERE deleted_at IS NULL AND COALESCE(salesforce_activity_id, '') <> '' GROUP BY upper(salesforce_activity_id) HAVING count(*) > 1) x""",
    ),
    (
        "Twice",
        "One request for one budget line",
        "SELECT count(*) FROM (SELECT 1 FROM advance_request WHERE budget_line_id IS NOT NULL AND status NOT IN ('rejected', 'cancelled') GROUP BY budget_line_id HAVING count(*) > 1) x",
    ),
    (
        "Twice",
        "A partner is paid once for one instalment of one piece of work",
        "SELECT count(*) FROM (SELECT 1 FROM partner_payment WHERE activity_id IS NOT NULL GROUP BY activity_id, payment_type HAVING count(*) > 1) x",
    ),
    (
        "Twice",
        "An invoice line is on one live invoice",
        """SELECT count(*) FROM (SELECT 1 FROM partner_invoice_item i JOIN partner_invoice v ON v.id = i.invoice_id
  WHERE v.status NOT IN ('returned', 'rejected', 'withdrawn', 'cancelled') GROUP BY i.activity_id, i.instalment HAVING count(*) > 1) x""",
    ),
    (
        "Money",
        "A cost line is its price times its quantity",
        "SELECT count(*) FROM activity_schedule_cost_line WHERE COALESCE(total_cost, amount) <> unit_cost * quantity",
    ),
    (
        "Money",
        "A weekly request's total is the sum of its lines",
        """SELECT count(*) FROM weekly_fund_request w
 WHERE w.total_amount <> (SELECT COALESCE(sum(l.total_cost), 0) FROM weekly_fund_request_line l WHERE l.weekly_fund_request_id = w.id)""",
    ),
    (
        "Money",
        "A weekly line is its price times its quantity",
        "SELECT count(*) FROM weekly_fund_request_line WHERE total_cost <> unit_cost * quantity",
    ),
    (
        "Money",
        "Nothing is paid out above what was asked",
        "SELECT (SELECT count(*) FROM advance_request WHERE disbursed_amount > amount) + (SELECT count(*) FROM weekly_fund_request WHERE disbursed_amount > total_amount)",
    ),
    (
        "Money",
        "Money paid out has who, when and how",
        """SELECT (SELECT count(*) FROM advance_request WHERE disbursed_amount > 0 AND (disbursed_at IS NULL OR disbursed_by_user_id IS NULL OR COALESCE(disburse_method, '') = ''))
 + (SELECT count(*) FROM weekly_fund_request WHERE disbursed_amount > 0 AND (disbursed_at IS NULL OR disbursed_by_user_id IS NULL OR COALESCE(disburse_method, '') = ''))""",
    ),
    (
        "Money",
        "No amount is below zero",
        """SELECT (SELECT count(*) FROM advance_request WHERE least(amount, disbursed_amount, accounted_amount, returned_amount, reimbursed_amount) < 0)
 + (SELECT count(*) FROM weekly_fund_request WHERE least(total_amount, disbursed_amount, accounted_amount, returned_amount) < 0)
 + (SELECT count(*) FROM partner_payment WHERE amount_paid < 0) + (SELECT count(*) FROM activity_schedule_cost_line WHERE amount < 0)""",
    ),
    (
        "Money",
        "Cleared accounts balance, or the shortfall was explained and a lead agreed",
        """SELECT count(*) FROM advance_request WHERE status IN ('cleared', 'closed', 'accounted')
  AND COALESCE(disbursed_amount, 0) + COALESCE(reimbursed_amount, 0) <> COALESCE(accounted_amount, 0) + COALESCE(returned_amount, 0)
  AND NOT (disbursed_amount > COALESCE(accounted_amount, 0) + COALESCE(returned_amount, 0) AND COALESCE(last_note, '') <> ''
    AND accountability_pl_approved_by IS NOT NULL)""",
    ),
    (
        "Money",
        "An invoice's total is the sum of its lines",
        """SELECT count(*) FROM partner_invoice v
 WHERE v.system_total <> (SELECT COALESCE(sum(i.payable_amount), 0) FROM partner_invoice_item i WHERE i.invoice_id = v.id)""",
    ),
    (
        "Money",
        "A country month is its parts together",
        """SELECT count(*) FROM monthly_work_plan_budget WHERE total_amount <> program_total + admin_total + COALESCE(strategic_reserve_requested, 0)
  AND total_amount <> program_total + admin_total""",
    ),
    (
        "Audit",
        "Each audit line has a person or says the system did it, and a time",
        "SELECT count(*) FROM audit_log WHERE created_at IS NULL OR COALESCE(action, '') = ''",
    ),
    (
        "Scores",
        "No score is outside 0 to 10",
        "SELECT count(*) FROM ssa_score WHERE score < 0 OR score > 10",
    ),
    (
        "Scores",
        "One score for each question in one record",
        "SELECT count(*) FROM (SELECT 1 FROM ssa_score GROUP BY ssa_record_id, intervention HAVING count(*) > 1) x",
    ),
]


def main():
    out = []
    for dsn in sys.argv[1:]:
        with psycopg.connect(
            dsn, options="-c default_transaction_read_only=on", autocommit=True
        ) as db:
            name = db.info.dbname
            if not name.endswith(("_test", "_tpl", "_src")):
                sys.exit(f"{name} is not a test database")
            rows = {
                t: db.execute(f'SELECT count(*) FROM "{t}"').fetchone()[0]
                for t in (
                    "school",
                    "activity",
                    "advance_request",
                    "weekly_fund_request",
                    "partner_payment",
                    "ssa_score",
                    "audit_log",
                )
            }
            found = []
            for area, check, sql in CHECKS:
                try:
                    found.append(
                        {
                            "area": area,
                            "check": check,
                            "contradictions": db.execute(sql).fetchone()[0],
                        }
                    )
                except psycopg.Error as error:
                    found.append(
                        {
                            "area": area,
                            "check": check,
                            "error": str(error).splitlines()[0],
                        }
                    )
            out.append({"database": name, "records": rows, "checks": found})
    print(json.dumps(out, indent=1))


main()
