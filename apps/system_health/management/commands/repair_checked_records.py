"""Repair the faulty records System Health finds, where the right answer is
already in the records; list the rest for the people who know it.

Owner, 2026-12-31, on the faults found on a copy of the country's data:
"repair everything". Five kinds have one right answer and are repaired:

    costs       scheduled work with no cost lines is priced by the costing
                service, as it would have been on the day it was scheduled
    days        a staff visit on no shared day joins its day, which is priced
                again for everyone on it
    handovers   Partner work that no hand-over points at gets its hand-over
    clusters    a cluster meeting or training with no cluster takes the one
                cluster that every school invited to it belongs to
    routes      a visit day whose route was drawn through other schools than
                it now has is drawn again

Nothing else is guessed. A date, a reason, a missing address or the size of a
meeting is known only to the person who planned it (--lists writes them out),
and money that has moved is corrected by an accountant, never here.

Three steps, each its own run:

    manage.py repair_checked_records
        Makes the repairs, reports exactly what they changed, and takes every
        one of them back. Nothing is written.
    manage.py repair_checked_records --apply --approved costs=2,days=2,...
        Makes them again and keeps them, only if the numbers are the ones
        that were approved. The old and the new values of every record
        changed are kept in the audit log.
    manage.py repair_checked_records --undo <id printed by --apply>
        Puts the old values back, unless somebody has changed one since.

A preview holds the same locks as the repair for as long as it runs, so run
the first one on a copy, and take a full backup before --apply.
"""

from __future__ import annotations

import csv
import json
from pathlib import Path

from django.core.management.base import BaseCommand, CommandError
from django.db import connection, transaction
from django.test.utils import override_settings

from apps.fund_requests.weekly_service import REBUILDABLE_WEEKLY_STATUSES

KINDS = ("costs", "days", "handovers", "clusters", "routes")

ACTION = "records.repaired"
UNDONE = "records.repair_undone"

#: Every table a repair may write. One that writes anywhere else is stopped,
#: because its undo would not put that back.
TABLES = (
    "activity",
    "activity_cost_snapshot",
    "activity_schedule_cost_line",
    "advance_request",
    "core_activity_slot",
    "daily_visit_batch",
    "daily_visit_route_batch",
    "fund_request",
    "fund_request_item",
    "partner_assignment",
    "route_recommendation",
    "route_validation_issue",
    "transport_payment",
    "weekly_fund_request",
    "weekly_fund_request_line",
)
#: What the platform notes about any save. It is kept when a repair is undone:
#: it did happen.
NOTES = (
    "audit_log",
    "audit_chain_checkpoint",
    "daily_visit_costs_to_follow",
    "domain_event_log",
    "log",  # gateway_changes.log: tells open pages of the new app to read again
    "notification",
    "outbox_event",
    "school_location_confidence",
    "target_ledger_dirty",
)
#: The states in which a money record may still follow the plan. One in any
#: other was confirmed, approved or paid, and no repair may change it. A weekly
#: request sent back is its owner's again and follows the plan until it is sent
#: once more (apps.fund_requests.weekly_service).
OPEN_MONEY = {
    "advance_request": ("pending_responsible_confirmation",),
    "fund_request": ("draft",),
    "transport_payment": ("pending",),
    "weekly_fund_request": REBUILDABLE_WEEKLY_STATUSES,
}

#: Work still to be done, so still to be priced.
AHEAD = (
    "planned",
    "scheduled",
    "rescheduled",
    "assigned_to_partner",
    "partner_scheduled",
    "in_progress",
)


class Preview(Exception):
    """Raised to take a preview's changes back."""


class Command(BaseCommand):
    help = "Repair the records System Health finds faulty, with a preview and an undo."

    def add_arguments(self, parser):
        parser.add_argument("--apply", action="store_true", help="Keep the repairs.")
        parser.add_argument(
            "--approved",
            default="",
            help="The approved number of each kind, as the preview printed them.",
        )
        parser.add_argument("--only", default="", help="Kinds, comma-separated.")
        parser.add_argument("--undo", default="", help="The repair to take back.")
        parser.add_argument("--lists", default="", help="Write the staff lists here.")

    def handle(self, *args, **options):
        if options["lists"]:
            return self._lists(Path(options["lists"]))
        if options["undo"]:
            return self._undo(options["undo"])
        kinds = [k for k in options["only"].split(",") if k] or list(KINDS)
        if set(kinds) - set(KINDS):
            raise CommandError(f"The kinds are {', '.join(KINDS)}.")
        approved = _approved(options["approved"])
        if options["apply"] and set(approved) != set(kinds):
            raise CommandError(
                "Give the approved number of each kind that is repaired: "
                "--approved " + ",".join(f"{k}=…" for k in kinds)
            )
        try:
            # A day's route is drawn inside the repair, not after it: drawn
            # after, it would be neither shown by the preview nor taken back.
            with override_settings(ROUTE_CHECK_AFTER_SAVE=False), transaction.atomic():
                self._repair(kinds, approved, keep=options["apply"])
        except Preview:
            self.stdout.write("\nPREVIEW: every change was taken back.")

    # ── the repair, kept or taken back ──────────────────────────────────────
    def _repair(self, kinds, approved, *, keep: bool) -> None:
        with connection.cursor() as c:
            for table in TABLES:
                c.execute(f'DROP TABLE IF EXISTS pg_temp."was_{table}"')
                c.execute(
                    f'CREATE TEMP TABLE "was_{table}" ON COMMIT DROP AS SELECT * FROM "{table}"'
                )
            c.execute(WRITES)
            written_before = dict(c.fetchall())
        money_before = _money()

        done = {}
        for kind in kinds:
            done[kind], left = getattr(self, f"_{kind}")()
            self.stdout.write(f"{kind}: {done[kind]} repaired, {left} left as found")

        changes = _changes()
        self._refuse_the_unexpected(changes, written_before)
        self.stdout.write("\nRecords changed:")
        for table in TABLES:
            rows = [x for x in changes if x["table"] == table]
            if rows:
                new = sum(x["was"] is None for x in rows)
                gone = sum(x["now"] is None for x in rows)
                self.stdout.write(
                    f"  {table}: {len(rows) - new - gone} changed, {new} new, {gone} removed"
                )
        money_after = _money()
        for name, was in money_before.items():
            self.stdout.write(f"{name}: {was:,} before, {money_after[name]:,} after")
        self.stdout.write(
            "\nTo approve: --approved " + ",".join(f"{k}={n}" for k, n in done.items())
        )

        if not keep:
            raise Preview
        wrong = {k: n for k, n in done.items() if approved[k] != n}
        if wrong:
            raise CommandError(
                "Nothing was changed: the records are not the ones approved. "
                + ", ".join(
                    f"{k}: {n}, approved {approved[k]}" for k, n in wrong.items()
                )
            )
        from apps.audit.models import AuditLog
        from apps.audit.services import log
        from apps.core.cuid import cuid

        repair = cuid()
        log(
            action=ACTION,
            subject_kind="Repair",
            subject_id=repair,
            actor_id="system",
            payload={"repaired": done, "changes": changes},
            required=True,
        )
        if not AuditLog.objects.filter(action=ACTION, subject_id=repair).exists():
            raise CommandError("Nothing was changed: the old values were not kept.")
        self.stdout.write(
            self.style.SUCCESS(f"\nREPAIRED. To take it back: --undo {repair}")
        )

    def _refuse_the_unexpected(self, changes, written_before) -> None:
        with connection.cursor() as c:
            c.execute(WRITES)
            wrote = {t for t, n in c.fetchall() if n != written_before.get(t, 0)}
        strange = sorted(wrote - set(TABLES) - set(NOTES))
        if strange:
            raise CommandError(
                f"Nothing was changed: a repair also wrote {', '.join(strange)}, "
                "which its undo would not put back."
            )
        settled = [
            x["table"]
            for x in changes
            if x["was"]
            and x["was"].get("status")
            not in OPEN_MONEY.get(x["table"], (x["was"].get("status"),))
        ]
        if settled:
            raise CommandError(
                f"Nothing was changed: {len(settled)} money record(s) already "
                f"confirmed, approved or paid would have been touched "
                f"({', '.join(sorted(set(settled)))}). Repair the other kinds "
                "with --only; an accountant corrects these."
            )

    # ── the five kinds: each answers how many it repaired and how many not ──
    def _costs(self):
        from apps.activities.services import _apply_schedule_cost_snapshot
        from apps.core.exceptions import BadRequest
        from apps.system_health.services import activities_missing_cost_lines

        repaired = left = 0
        for activity in activities_missing_cost_lines().order_by("id"):
            # Work already done is not priced afterwards: no money was asked
            # for it, and what it cost is for the accountant to say.
            if activity.scheduled_date is None or activity.status not in AHEAD:
                left += 1
                continue
            try:
                with transaction.atomic():
                    _apply_schedule_cost_snapshot(activity, {}, principal=None)
                    activity.save(
                        update_fields=["est_cost_cents", "cost_missing", "updated_at"]
                    )
                repaired += 1
            except BadRequest as why:
                self.stdout.write(f"  {activity.id}: {why}")
                left += 1
        return repaired, left

    def _days(self):
        from apps.budget.management.commands.repair_costing_pipeline import (
            Command as Costing,
        )

        stats = Costing(stdout=self.stdout)._repair_unpooled_visits(True)
        return stats["pooled"], stats["manual_review"]

    def _handovers(self):
        from apps.activities.models import Activity
        from apps.activities.services import _ensure_partner_handover
        from apps.partners.models import PartnerAssignment

        repaired = left = 0
        for activity in (
            Activity.objects.filter(
                deleted_at__isnull=True,
                delivery_type="partner",
                status__in=("assigned_to_partner", "partner_scheduled"),
            )
            .exclude(assigned_partner_id__isnull=True)
            .exclude(assigned_partner_id="")
            .exclude(
                id__in=PartnerAssignment.objects.filter(
                    scheduled_activity__isnull=False
                ).values("scheduled_activity_id")
            )
            .order_by("id")
        ):
            _ensure_partner_handover(activity, {})
            if PartnerAssignment.objects.filter(scheduled_activity=activity).exists():
                repaired += 1
            else:
                left += 1
        return repaired, left

    def _clusters(self):
        from apps.activities.models import Activity
        from apps.clusters.models import Cluster
        from apps.schools.models import School

        repaired = left = 0
        for activity in Activity.objects.filter(
            deleted_at__isnull=True,
            activity_type__startswith="cluster",
            cluster__isnull=True,
        ).order_by("id"):
            invited = _invited(activity.id)
            if activity.school_id:
                invited.add(activity.school_id)
            of = set(
                School.objects.filter(id__in=invited).values_list(
                    "cluster_id", flat=True
                )
            )
            only = of.pop() if len(of) == 1 else None
            if (
                only
                and Cluster.objects.filter(
                    id=only, deleted_at__isnull=True, status="active"
                ).exists()
            ):
                activity.cluster_id = only
                activity.save(update_fields=["cluster", "updated_at"])
                repaired += 1
            else:
                left += 1
        return repaired, left

    def _routes(self):
        from apps.routes.engine import DailyVisitRouteBatchService
        from apps.routes.health import routes_out_of_step

        repaired = 0
        for person, day in list(
            routes_out_of_step().values_list("responsible_user", "visit_date")
        ):
            DailyVisitRouteBatchService.rebuild_for(person, day)
            repaired += 1
        left = routes_out_of_step().count()
        return repaired - left, left

    # ── the way back ────────────────────────────────────────────────────────
    @transaction.atomic
    def _undo(self, repair: str) -> None:
        from apps.audit.models import AuditLog
        from apps.audit.services import log

        kept = AuditLog.objects.filter(action=ACTION, subject_id=repair).first()
        if kept is None:
            raise CommandError("There is no such repair.")
        if AuditLog.objects.filter(action=UNDONE, subject_id=repair).exists():
            raise CommandError("That repair was already taken back.")
        changes = kept.payload["changes"]
        with connection.cursor() as c:
            c.execute("SET CONSTRAINTS ALL DEFERRED")
            since = 0
            for x in changes:
                c.execute(
                    f'SELECT to_jsonb(t) FROM "{_known(x["table"])}" t WHERE id = %s FOR UPDATE',
                    [x["id"]],
                )
                row = c.fetchone()
                since += (_json(row[0]) if row else None) != x["now"]
            if since:
                raise CommandError(
                    f"Nothing was put back: {since} of these records changed after "
                    "the repair, and that work would be lost."
                )
            for x in changes:
                if x["was"] is None:
                    c.execute(f'DELETE FROM "{x["table"]}" WHERE id = %s', [x["id"]])
            for x in changes:
                if x["was"] is not None and x["now"] is None:
                    c.execute(
                        f'INSERT INTO "{x["table"]}" SELECT * FROM '
                        f'jsonb_populate_record(NULL::"{x["table"]}", %s::jsonb)',
                        [json.dumps(x["was"])],
                    )
            for x in changes:
                if x["was"] is not None and x["now"] is not None:
                    fields = [k for k in x["was"] if x["was"][k] != x["now"].get(k)]
                    names = ", ".join(f'"{k}"' for k in fields)
                    c.execute(
                        f'UPDATE "{x["table"]}" SET ({names}) = ROW({", ".join("o." + chr(34) + k + chr(34) for k in fields)}) '
                        f'FROM jsonb_populate_record(NULL::"{x["table"]}", %s::jsonb) o '
                        f'WHERE "{x["table"]}".id = %s',
                        [json.dumps(x["was"]), x["id"]],
                    )
        log(
            action=UNDONE,
            subject_kind="Repair",
            subject_id=repair,
            actor_id="system",
            payload={"records": len(changes)},
            required=True,
        )
        self.stdout.write(self.style.SUCCESS(f"{len(changes)} records put back."))

    # ── what only people know ───────────────────────────────────────────────
    def _lists(self, folder: Path) -> None:
        from apps.core.fy import get_operational_fy

        folder.mkdir(parents=True, exist_ok=True)
        for name, sql in LISTS.items():
            with connection.cursor() as c:
                c.execute(sql, {"fy": get_operational_fy()})
                heads = [d[0] for d in c.description]
                rows = c.fetchall()
            with open(
                folder / f"{name}.csv", "w", newline="", encoding="utf-8-sig"
            ) as f:
                out = csv.writer(f)
                out.writerow(heads)
                out.writerows([_cell(v) for v in row] for row in rows)
            self.stdout.write(f"{name}.csv: {len(rows)}")


#: How many rows this transaction has written to each table so far.
WRITES = """SELECT relname, sum(n_tup_ins + n_tup_upd + n_tup_del)::bigint
FROM pg_stat_xact_user_tables WHERE schemaname NOT LIKE 'pg_temp%' GROUP BY 1"""


def _approved(text: str) -> dict[str, int]:
    out = {}
    for part in filter(None, text.split(",")):
        kind, _, number = part.partition("=")
        if kind not in KINDS or not number.isdigit():
            raise CommandError(f"“{part}” is not a kind and its number.")
        out[kind] = int(number)
    return out


def _known(table: str) -> str:
    if table not in TABLES:
        raise CommandError(f"{table} is not a table a repair writes.")
    return table


def _json(value):
    return json.loads(value) if isinstance(value, str) else value


def _cell(value):
    """A cell a spreadsheet shows as it is written, never works out."""
    text = "" if value is None else str(value)
    return "'" + text if text[:1] in ("=", "+", "-", "@", "\t", "\r") else text


def _invited(activity_id: str) -> set[str]:
    from apps.activities.models import ClusterActivityAttendance

    return set(
        ClusterActivityAttendance.objects.filter(
            activity_id=activity_id, invited=True
        ).values_list("school_id", flat=True)
    )


def _changes() -> list[dict]:
    """Every row of TABLES that is not as it was, with both its values."""
    out = []
    with connection.cursor() as c:
        for table in TABLES:
            c.execute(
                f'SELECT COALESCE(a.id, b.id)::text, to_jsonb(b), to_jsonb(a) FROM "{table}" a '
                f'FULL JOIN "was_{table}" b ON a.id = b.id WHERE to_jsonb(a) IS DISTINCT FROM to_jsonb(b) ORDER BY 1'
            )
            out += [
                {"table": table, "id": i, "was": _json(was), "now": _json(now)}
                for i, was, now in c.fetchall()
            ]
    return out


def _money() -> dict[str, int]:
    with connection.cursor() as c:
        c.execute(
            """SELECT (SELECT COALESCE(sum(amount), 0) FROM activity_schedule_cost_line),
       (SELECT COALESCE(sum(amount), 0) FROM advance_request),
       (SELECT COALESCE(sum(disbursed_amount), 0) FROM advance_request),
       (SELECT COALESCE(sum(total_amount), 0) FROM weekly_fund_request),
       (SELECT count(*) FROM activity WHERE deleted_at IS NULL)"""
        )
        names = (
            "Planned cost",
            "Advances asked for",
            "Advances paid",
            "Weekly requests",
            "Activities",
        )
        return dict(zip(names, map(int, c.fetchone())))


_WHO = """LEFT JOIN staff_profile p ON {0} IN (p.id, p.user_id) LEFT JOIN "user" u ON u.id = COALESCE(p.user_id, {0})"""
_OPEN = "('planned', 'scheduled', 'rescheduled', 'partner_scheduled', 'in_progress', 'completion_started')"

LISTS = {
    "partner-work-without-a-date": """
SELECT o.name AS partner, s.name AS school, s.school_id AS school_code, h.expected_activity_type AS work, h.purpose_of_visit AS purpose,
       h.created_at::date AS handed_over, current_date - h.created_at::date AS days_waiting,
       count(*) OVER (PARTITION BY h.school_id, h.partner_id, h.expected_activity_type, h.purpose_of_visit) AS same_hand_over_open, h.id AS record
FROM partner_assignment h LEFT JOIN partner o ON o.id = h.partner_id LEFT JOIN school s ON s.id = h.school_id
WHERE h.status IN ('assigned', 'pending_scheduling', 'partner_pending_schedule', 'assigned_to_partner_pending_scheduling')
ORDER BY 1, 7 DESC, 2""",
    "partners-nobody-can-sign-in-for": """
SELECT o.name AS partner, count(h.id) AS open_work, o.id AS record FROM partner o JOIN partner_assignment h ON h.partner_id = o.id
WHERE o.user_id IS NULL AND h.status IN ('assigned', 'pending_scheduling', 'partner_pending_schedule', 'assigned_to_partner_pending_scheduling', 'partner_scheduled')
  AND NOT EXISTS (SELECT 1 FROM partner_member m WHERE m.partner_id = o.id AND m.active AND m.user_id IS NOT NULL)
GROUP BY o.id, o.name ORDER BY 2 DESC""",
    "late-work": f"""
SELECT u.name AS person, a.activity_type AS work, s.name AS school, a.planned_date, a.status, current_date - a.planned_date AS days_late, a.id AS record
FROM activity a LEFT JOIN school s ON s.id = a.school_id {_WHO.format("a.responsible_staff_id")}
WHERE a.deleted_at IS NULL AND a.fy = %(fy)s AND a.planned_date < current_date AND a.status IN {_OPEN} ORDER BY 1, 4""",
    "unusual-sizes": f"""
SELECT u.name AS person, a.activity_type AS work, a.planned_date, a.expected_participants, a.participants_per_school,
       copies.quantity AS photocopies, a.est_cost_cents AS cost, a.id AS record
FROM activity a {_WHO.format("a.responsible_staff_id")}
LEFT JOIN LATERAL (SELECT sum(l.quantity) AS quantity FROM activity_schedule_cost_line l WHERE l.activity_id = a.id
  AND (l.cost_setting_key ILIKE '%%photocop%%' OR l.label ILIKE '%%photocop%%')) copies ON true
WHERE a.deleted_at IS NULL AND a.fy = %(fy)s AND a.status IN {_OPEN}
  AND (a.participants_per_school > 20 OR copies.quantity > 100 * GREATEST(a.expected_participants, 1)) ORDER BY 7 DESC""",
    "cleared-work-finance-never-saw": f"""
SELECT u.name AS person, a.activity_type AS work, a.planned_date, sum(l.amount) AS cost, a.id AS record
FROM activity a JOIN activity_schedule_cost_line l ON l.activity_id = a.id {_WHO.format("a.responsible_staff_id")}
WHERE a.deleted_at IS NULL AND a.status = 'ia_verified' AND a.delivery_type = 'staff'
  AND NOT EXISTS (SELECT 1 FROM advance_request r WHERE r.activity_id = a.id) GROUP BY 1, 2, 3, 5 ORDER BY 3""",
    "days-short-of-the-target-without-a-reason": f"""
SELECT u.name AS person, b.visit_date, b.school_count AS on_the_day, b.required_target_snapshot AS target, b.id AS record
FROM daily_visit_batch b {_WHO.format("b.responsible_user")}
WHERE b.school_count < b.required_target_snapshot AND COALESCE(b.reason, '') = ''
  AND EXISTS (SELECT 1 FROM activity a WHERE a.daily_visit_batch_id = b.id AND a.deleted_at IS NULL AND a.status <> 'cancelled' AND a.activity_type LIKE '%%visit%%')
ORDER BY 1, 2""",
    "days-longer-than-a-working-day": f"""
SELECT u.name AS person, r.visit_date, r.school_count AS schools, r.day_load_minutes AS minutes_needed, r.available_minutes AS minutes_in_the_day, r.id AS record
FROM daily_visit_route_batch r {_WHO.format("r.responsible_user")} WHERE r.visit_date >= current_date AND NOT r.feasible ORDER BY 1, 2""",
    "field-staff-without-a-primary-district": """
SELECT u.name AS person, u.active_role AS role, p.id AS record FROM staff_profile p JOIN "user" u ON u.id = p.user_id
WHERE p.deleted_at IS NULL AND u.deleted_at IS NULL AND u.is_active AND COALESCE(p.primary_district_id, '') = ''
  AND (u.roles && ARRAY['CCEO', 'Program Lead']::varchar[] OR (cardinality(u.roles) = 0 AND u.active_role IN ('CCEO', 'Program Lead'))) ORDER BY 1""",
    "schools-hard-to-find": f"""
SELECT u.name AS person, s.name AS school, s.school_id AS school_code, d.name AS district, s.id AS record
FROM school s LEFT JOIN district d ON d.id = s.district_id {_WHO.format("s.account_owner_id")}
WHERE s.deleted_at IS NULL AND (s.latitude IS NULL OR s.longitude IS NULL) AND s.parish_id IS NULL AND s.sub_county_id IS NULL
  AND COALESCE(s.shipping_address, '') = '' ORDER BY 1, 4, 2""",
    "schools-without-a-cluster": f"""
SELECT u.name AS person, s.name AS school, s.school_id AS school_code, d.name AS district, s.id AS record
FROM school s LEFT JOIN district d ON d.id = s.district_id {_WHO.format("s.account_owner_id")}
WHERE s.deleted_at IS NULL AND s.operational_status IN ('active', 'reopened') AND s.cluster_status = 'unclustered' ORDER BY 1, 4, 2""",
    "schools-in-another-persons-cluster": f"""
SELECT u.name AS person, s.name AS school, c.name AS cluster, cu.name AS cluster_of, s.id AS record
FROM school s JOIN cluster c ON c.id = s.cluster_id AND c.deleted_at IS NULL {_WHO.format("s.account_owner_id")}
LEFT JOIN staff_profile cp ON c.responsible_staff_id IN (cp.id, cp.user_id) LEFT JOIN "user" cu ON cu.id = COALESCE(cp.user_id, c.responsible_staff_id)
WHERE s.deleted_at IS NULL AND s.operational_status IN ('active', 'reopened') AND COALESCE(c.responsible_staff_id, '') <> ''
  AND COALESCE(cu.id, c.responsible_staff_id) IS DISTINCT FROM COALESCE(u.id, s.account_owner_id) ORDER BY 1, 2""",
    "project-schools-with-nothing-planned": """
SELECT DISTINCT p.name AS project, s.name AS school, s.school_id AS school_code, s.id AS record
FROM project_school_assignment x JOIN project p ON p.id = x.project_id JOIN school s ON s.id = x.school_id
WHERE s.deleted_at IS NULL AND s.operational_status IN ('active', 'reopened')
  AND NOT EXISTS (SELECT 1 FROM activity a WHERE a.school_id = s.id AND a.deleted_at IS NULL AND a.fy = %(fy)s AND a.project_id <> '') ORDER BY 1, 2""",
    "planned-and-not-scheduled": f"""
SELECT u.name AS person, a.activity_type AS work, s.name AS school, a.planned_date, a.id AS record
FROM activity a LEFT JOIN school s ON s.id = a.school_id {_WHO.format("a.responsible_staff_id")}
WHERE a.deleted_at IS NULL AND a.status = 'planned' ORDER BY 1, 4""",
}
