"""Write golden.json: a project's page (/projects/<id>) as the existing view
builds it, over project work, a hand-over, priorities and a leadership
decision the development seed does not hold.

    DATABASE_URL=postgresql://localhost:5432/edify_gorn_test \\
    GOLDEN_OUT=/path/to/golden.json \\
    python manage.py shell < platform/backend/internal/projectprofile/testdata/golden.py

Only against a database whose name ends in "_test". The rows it files have ids
starting "gpp" and stay for the Go test that reads them (which deletes them),
with the project's details as they were in "restore".
"""

import json
import os
from unittest import mock

from django.conf import settings
from django.contrib.auth import get_user_model
from django.db import connection
from django.template.defaultfilters import date as date_filter
from django.template.defaultfilters import floatformat
from django.test import RequestFactory
from django.utils.timezone import template_localtime

from apps.frontend.views import extended_views as views

if not settings.DATABASES["default"]["NAME"].endswith("_test"):
    raise SystemExit("golden.py runs only against a _test database")

User = get_user_model()
TABLES = (
    "activity_schedule_cost_line",
    "activity",
    "partner_assignment",
    "project_staff_assignment",
)
READERS = (
    ("coordinator@edify.org", "ProjectCoordinator"),
    ("ia@edify.org", "ImpactAssessment"),
    ("cd@edify.org", "CountryDirector"),
    ("admin@edify.org", "Admin"),
    ("pl1@edify.org", "Program Lead"),
    ("cceo1@edify.org", "CCEO"),
    ("cceo5@edify.org", "CCEO"),
)


def clone(cursor, table, base_id, overrides):
    cursor.execute(
        f'INSERT INTO "{table}" SELECT (json_populate_record(NULL::"{table}", '
        "(row_to_json(t)::jsonb || %s::jsonb)::json)).* "
        f'FROM "{table}" t WHERE id = %s',
        [json.dumps(overrides, default=str), base_id],
    )


def day(value, how):
    """{{ value|date:how }}, which a template reads in local time."""
    return date_filter(template_localtime(value), how)


def one(cursor, sql, args=()):
    cursor.execute(sql, args)
    row = cursor.fetchone()
    if row is None:
        raise SystemExit(f"golden.py: the seed lacks {sql}")
    return row


def file_rows():
    with connection.cursor() as cursor:
        for table in TABLES:
            cursor.execute(f'DELETE FROM "{table}" WHERE id LIKE %s', ["gpp%"])
        project = one(cursor, "SELECT id FROM project ORDER BY name LIMIT 1")[0]
        cursor.execute(
            "SELECT school_id FROM project_school_assignment WHERE project_id = %s "
            "ORDER BY id",
            [project],
        )
        schools = [r[0] for r in cursor.fetchall()]
        visit = one(
            cursor,
            "SELECT id FROM activity WHERE activity_type = 'school_visit' "
            "AND deleted_at IS NULL ORDER BY id LIMIT 1",
        )[0]
        line = one(
            cursor, "SELECT id FROM activity_schedule_cost_line ORDER BY id LIMIT 1"
        )[0]
        held = one(cursor, "SELECT id FROM partner_assignment ORDER BY id LIMIT 1")[0]
        for i, (school, status) in enumerate(
            (
                (0, "planned"),
                (0, "closed"),
                (1, "completed"),
                (2, "cancelled"),
                (3, "in_progress"),
            )
        ):
            clone(
                cursor,
                "activity",
                visit,
                {
                    "id": f"gppA{i}",
                    "project_id": project,
                    "school_id": schools[school],
                    "status": status,
                    "salesforce_activity_id": f"gppA{i}",
                    "paired_school_visit_id": None,
                    "daily_visit_batch_id": None,
                    "deleted_at": None,
                },
            )
            clone(
                cursor,
                "activity_schedule_cost_line",
                line,
                {"id": f"gppL{i}", "activity_id": f"gppA{i}", "amount": 1234567},
            )
        for i, (school, status) in enumerate(((2, "assigned"), (3, "returned"))):
            clone(
                cursor,
                "partner_assignment",
                held,
                {
                    "id": f"gppH{i}",
                    "scheduled_activity_id": None,
                    "project_id": project,
                    "school_id": schools[school],
                    "status": status,
                },
            )
        staff = one(
            cursor,
            "SELECT s.id FROM staff_profile s JOIN \"user\" u ON u.id = s.user_id "
            "WHERE u.email = 'cceo5@edify.org'",
        )[0]
        cursor.execute(
            "INSERT INTO project_staff_assignment (id, created_at, updated_at, fy, "
            "responsibility, is_active, project_id, staff_id, assigned_by_role, "
            "due_date) VALUES ('gppS1', now(), now(), '2031', 'supervise', true, "
            "%s, %s, 'Admin', '2027-03-04')",
            [project, staff],
        )
        restore = dict(
            zip(
                (
                    "code",
                    "status",
                    "budget_ceiling_ugx",
                    "measurement_start_fy",
                    "measurement_end_fy",
                    "status_changed_at",
                    "status_changed_by",
                    "status_reason",
                ),
                one(
                    cursor,
                    "SELECT code, status, budget_ceiling_ugx, measurement_start_fy, "
                    "measurement_end_fy, "
                    "status_changed_at, status_changed_by, status_reason "
                    "FROM project WHERE id = %s",
                    [project],
                ),
                strict=True,
            )
        )
        cursor.execute(
            "UPDATE project SET status = 'under_review', budget_ceiling_ugx = "
            "9000000, measurement_start_fy = '2027', measurement_end_fy = '2028', "
            "status_changed_at = '2026-11-02T22:30:00Z', status_reason = 'Look again', "
            'status_changed_by = (SELECT id FROM "user" WHERE email = %s) '
            "WHERE id = %s",
            ["rvp@edify.org", project],
        )
        cursor.execute(
            "UPDATE project_school_assignment SET baseline_score = 6.5, "
            "baseline_band = 'Improving' WHERE project_id = %s AND school_id = %s",
            [project, schools[0]],
        )
    return project, restore, schools[0]


def put_back(project, was):
    with connection.cursor() as cursor:
        cursor.execute(
            f"UPDATE project SET {', '.join(f'{k} = %s' for k in was)} WHERE id = %s",
            [*was.values(), project],
        )


def words(c):
    project, s = c["project"], c["project_summary"]
    decided = f"{s['status']} · {s['decision_maker']}"
    if s["decision_date"]:
        decided += " · " + day(s["decision_date"], "j M Y")
    return {
        "name": project.name,
        "figures": [
            f"{s['completion']}%",
            f"{s['activity_closed']} of {s['activity_total']} activities closed",
            s["planned_budget"],
            s["budget_remaining"],
            str(c["school_assignments"].count()),
            str(c["staff_assignments"].count()),
        ],
        "facts": [
            s["coordinator"],
            ", ".join(s["interventions"]) or "Not set",
            s["measurement_window"],
            s["budget_ceiling"],
            decided,
            s["decision_reason"],
        ],
        "rows": [
            [
                r["school_code"] or "—",
                r["school_name"],
                r["district"] or "—",
                r["school_owner"],
                r["added_by"],
                day(r["date_added"], "j M Y"),
                r["eligibility_reason"],
                "Not captured"
                if r["baseline_score"] is None
                else floatformat(r["baseline_score"], "-1")
                + (f" · {r['baseline_band']}" if r["baseline_band"] else ""),
                r["planning_status"],
                r["visit_status"]
                + (
                    " " + day(r["next_visit_date"], "j M")
                    if r["next_visit_date"]
                    else ""
                ),
                r["training_status"],
                r["partner_status"],
            ]
            for r in c["project_portfolio"]
        ],
        "leaving": [
            r["withdraw_reason"] if c["can_bulk_withdraw"] else ""
            for r in c["project_portfolio"]
        ],
        "can_withdraw": c["can_bulk_withdraw"],
        "can_assign": c["can_assign_staff"],
        "can_add": bool(c["can_add_schools"]),
        "can_edit": c["can_edit_project"],
        "can_export": bool(c["can_export"]),
        "delete_block": c["delete_block"],
        "staff_options": len(c["staff_options"]),
        "own_schools": sorted(
            f"{x.school_id} · {x.name} · {x.get_school_type_display()} · "
            f"{x.active_project_count} Project"
            f"{'' if x.active_project_count == 1 else 's'}"
            for x in c["eligible_schools"]
        ),
        "priorities": [
            f"{a.staff.user.name}: {a.staff.user.active_role} · "
            f"{a.get_responsibility_display()}"
            + (f" · due {day(a.due_date, 'j M Y')}" if a.due_date else "")
            for a in c["staff_assignments"]
        ],
        "activities": [
            c["profile_activities"].planned_total,
            c["profile_activities"].completed_total,
        ],
    }


project, restore, scored = file_rows()
try:
    answers = {}
    for email, role in READERS:
        user = User.objects.get(email=email)
        user.active_role = role
        request = RequestFactory().get(f"/projects/{project}")
        request.user = user
        request.session = {}
        seen = {}

        def keep(_request, _template, context=None, **_):
            seen.update(context or {})
            from django.http import HttpResponse

            return HttpResponse("")

        with mock.patch.object(views, "render", keep):
            try:
                views.project_detail_view(request, project)
            except Exception as exc:  # noqa: BLE001 - the refusal is the answer
                answers[email] = {"refused": f"{type(exc).__name__}: {exc}"}
                continue
        answers[email] = words(seen) if seen else {"refused": "no page"}
except Exception:
    put_back(project, restore)
    raise

with open(os.environ["GOLDEN_OUT"], "w", encoding="utf-8") as out:
    json.dump(
        {
            "project": project,
            "restore": restore,
            "scored": scored,
            "readers": [list(r) for r in READERS],
            "answers": answers,
        },
        out,
        ensure_ascii=False,
        indent=1,
        default=str,
    )
