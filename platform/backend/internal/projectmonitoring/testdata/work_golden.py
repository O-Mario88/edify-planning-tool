"""Write golden.json: the consolidated Project Schools table over project work
of every kind, as the existing workbook writes it (the feed has no table page).

    DATABASE_URL=postgresql://localhost:5432/edify_gorn_test \\
    GOLDEN_OUT=/path/to/golden.json \\
    python manage.py shell < platform/backend/internal/projectmonitoring/testdata/work_golden.py

Only against a database whose name ends in "_test". The seed's projects have
no work, so it files, every id starting "gpw", at the seed's own enrolled
schools: work dated ahead by the coordinator and by another officer, a
Partner's dated visit made from a hand-over that names its course and focus,
one the Partner has not dated, hand-overs waiting and handed back (one
resolved), work in progress, completed, verified and returned, work moved to
another day, an in-school training paired with its visit, cancelled work and
cost lines. It writes the table as the readers who hold it see it, then
deletes the rows. Dates sit around the day it was written.
"""

import csv
import io
import json
import os
from datetime import timedelta

from django.conf import settings
from django.contrib.auth import get_user_model
from django.db import connection
from django.test import RequestFactory
from django.utils import timezone as dj_timezone

from apps.accounts.models import StaffProfile
from apps.activities.models import Activity, ActivityScheduleCostLine
from apps.core.excel import safe_csv_writer
from apps.partners.models import Partner, PartnerAssignment
from apps.planning.country_oversight import service, tables
from apps.projects.models import Project, ProjectSchoolAssignment

if not settings.DATABASES["default"]["NAME"].endswith("_test"):
    raise SystemExit("work_golden.py runs only against a _test database")

User = get_user_model()
Course = Activity._meta.get_field("training_course").related_model
P = "gpw"
FY = "2027"
TODAY = dj_timezone.localdate()
TABLES = ("activity", "partner_assignment", "activity_schedule_cost_line")


def clear():
    with connection.cursor() as cursor:
        for table in reversed(TABLES):
            cursor.execute(f'DELETE FROM "{table}" WHERE id LIKE %s', [P + "%"])


def file_rows():
    staff = StaffProfile.objects.get(user__email="cceo1@edify.org")
    partner = Partner.objects.filter(deleted_at__isnull=True).order_by("id").first()
    course = Course.objects.order_by("id").first()
    enrolments = list(ProjectSchoolAssignment.objects.order_by("id"))
    managers = dict(
        Project.objects.exclude(manager_staff_id__isnull=True)
        .exclude(manager_staff_id="")
        .values_list("id", "manager_staff_id")
    )
    made = []

    def work(n, at, days=5, kind="school_visit", status="scheduled", **extra):
        made.append(
            Activity(
                id=f"{P}A{n:02d}",
                activity_type=kind,
                status=status,
                delivery_type=extra.pop("delivery", "staff"),
                responsible_staff_id=extra.pop("owner", staff.id),
                planned_date=None if days is None else TODAY + timedelta(days=days),
                fy=FY,
                school_id=enrolments[at].school_id,
                project_id=enrolments[at].project_id,
                **extra,
            )
        )

    def partner_work(n, at, **extra):
        work(
            n,
            at,
            delivery="partner",
            owner=None,
            assigned_partner_id=partner.id,
            **extra,
        )

    work(1, 0, owner=managers.get(enrolments[0].project_id, staff.id))
    work(2, 1, days=9, reschedule_count=1, purpose_type="training_follow_up")
    work(3, 1, days=-4, status="ia_verified", focus_intervention="leadership")
    partner_work(4, 2, days=8, status="partner_scheduled", kind="in_school_training")
    partner_work(5, 3, days=None, status="assigned_to_partner")
    work(6, 4, days=-1, status="in_progress")
    work(
        7,
        5,
        days=-6,
        status="completed",
        actual_delivery_date=TODAY - timedelta(days=5),
    )
    work(8, 6, days=-7, status="returned_by_ia", kind="donor_visit")
    work(9, 7, days=6)
    work(
        10,
        7,
        days=6,
        kind="in_school_training",
        activity_name_snapshot="Golden snapshot",
        training_course=course,
    )
    work(
        11,
        8,
        days=3,
        status="cancelled",
        purpose_intervention="leadership",
        kind="in_school_training",
    )
    work(12, 12, days=-2)
    work(13, 13, days=4, status="awaiting_owner_approval")
    work(14, 14, days=-9, status="closed")
    work(
        15,
        14,
        days=-3,
        status="submitted_to_pl",
        focus_intervention="teaching_environment",
    )
    # bulk_create: the rows alone, none of a real save's costing or notices.
    Activity.objects.bulk_create(made)
    Activity.objects.filter(id=P + "A10").update(paired_school_visit_id=P + "A09")

    def handover(n, at, status, **extra):
        return PartnerAssignment(
            id=f"{P}H{n}",
            partner=partner,
            school_id=enrolments[at].school_id,
            project_id=enrolments[at].project_id,
            status=status,
            assigning_staff_id=staff.id,
            **extra,
        )

    PartnerAssignment.objects.bulk_create(
        [
            handover(
                1,
                2,
                "partner_scheduled",
                scheduled_activity_id=P + "A04",
                purpose_of_visit="in_school_training",
                training_course=course,
                focus_intervention="teaching_environment",
            ),
            handover(2, 9, "pending_scheduling", purpose_of_visit="ssa_support"),
            handover(
                3,
                10,
                "returned_to_staff",
                expected_activity_type="school_visit",
                focus_intervention="leadership",
            ),
            handover(4, 11, "returned_to_staff", resolved_at=dj_timezone.now()),
            handover(
                5,
                5,
                "assigned",
                purpose_of_visit="training_follow_up",
                source_activity_id=P + "A10",
            ),
        ]
    )
    ActivityScheduleCostLine.objects.bulk_create(
        [
            ActivityScheduleCostLine(
                id=f"{P}C{n}",
                activity_id=f"{P}A{at:02d}",
                cost_setting_key=f"golden{n}",
                label="Golden cost",
                unit_cost=amount,
                quantity=1,
                amount=amount,
                cost_setting_version=1,
            )
            for n, (at, amount) in enumerate(
                [
                    (1, 120000),
                    (1, 30000),
                    (4, 45000),
                    (9, 88000),
                    (11, 5000),
                    (14, 7000),
                ]
            )
        ]
    )


def dump_rows():
    out = {}
    with connection.cursor() as cursor:
        for table in TABLES:
            cursor.execute(
                f'SELECT row_to_json(t)::text FROM "{table}" t'
                " WHERE id LIKE %s ORDER BY id",
                [P + "%"],
            )
            out[table] = [json.loads(r[0]) for r in cursor.fetchall()]
    return out


PATH = "/country-planning-oversight/table/projects"
answers = []
clear()
try:
    file_rows()
    rows = dump_rows()
    project = ProjectSchoolAssignment.objects.order_by("id").first().project_id
    for email, query in (
        ("cd@edify.org", {}),
        ("cd@edify.org", {"fy": "2027"}),
        ("cd@edify.org", {"fy": "2026", "period": "fy"}),
        ("cd@edify.org", {"fy": "2027", "project": project}),
        ("ia@edify.org", {"fy": "2027"}),
        ("admin@edify.org", {"fy": "2027"}),
        ("regional-lead@edify.org", {"fy": "2027"}),
        ("cd@edify.org", {"fy": "2027", "school_type": "client"}),
    ):
        request = RequestFactory().get(PATH, query)
        request.user = User.objects.get(email=email)
        table = tables.build(
            request.user,
            service.read_filters(request),
            "projects",
            tables.read_extra(request),
        )
        sheet = tables.sheet(table)
        stream = io.StringIO()
        safe_csv_writer(stream).writerows([sheet["headers"], *sheet["rows"]])
        answers.append(
            {
                "email": email,
                "query": query,
                "lines": list(csv.reader(io.StringIO(stream.getvalue()))),
            }
        )
finally:
    clear()

with open(os.environ["GOLDEN_OUT"], "w", encoding="utf-8") as out:
    json.dump(
        {"written": dj_timezone.now().isoformat(), "rows": rows, "answers": answers},
        out,
        default=str,
    )
print("wrote", len(answers), "answers over", {k: len(v) for k, v in rows.items()})
