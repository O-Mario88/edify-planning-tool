"""Write golden.json: a partner's profile (/partners/<id>) as the existing
view builds it, over hand-overs, deliveries, a team and an engagement log the
development seed does not hold.

    DATABASE_URL=postgresql://localhost:5432/edify_gorn_test \\
    GOLDEN_OUT=/path/to/golden.json \\
    python manage.py shell < platform/backend/internal/partnerprofile/testdata/golden.py

Only against a database whose name ends in "_test". The rows it files have ids
starting "gpr" and stay for the Go test that reads them (which deletes them),
with the partner's record as it was in "restore".
"""

import json
import os
from datetime import date, timedelta
from unittest import mock

from django.conf import settings
from django.contrib.auth import get_user_model
from django.db import connection
from django.http import HttpResponse
from django.template.defaultfilters import date as date_filter
from django.template.defaultfilters import floatformat, title
from django.test import RequestFactory
from django.utils.timezone import template_localtime

from apps.frontend.views import partner_views as views

if not settings.DATABASES["default"]["NAME"].endswith("_test"):
    raise SystemExit("golden.py runs only against a _test database")

User = get_user_model()
TABLES = (
    "partner_engagement",
    "cce_regional_engagement",
    "partner_school_member",
    "partner_member",
    "partner_assignment",
    "activity",
)
LOGIN = "partner@edify.org"
READERS = (
    (LOGIN, "PartnerFieldOfficer"),
    ("partner-admin@edify.org", "PartnerAdmin"),
    ("admin@edify.org", "Admin"),
    ("cd@edify.org", "CountryDirector"),
    ("pl1@edify.org", "Program Lead"),
    ("pl2@edify.org", "Program Lead"),
    ("rvp@edify.org", "RegionalVicePresident"),
    ("ia@edify.org", "ImpactAssessment"),
    ("accountant@edify.org", "Accountant"),
    ("coordinator@edify.org", "ProjectCoordinator"),
    ("cceo@edify.org", "CCEO"),
)
CHANGED = {
    "contact_person": "Ruth Akello",
    "phone": "+256 700 000001",
    "email": None,
    "expertise_areas": ["Reading", "Phonics"],
    "region_names": ["Central", "Eastern"],
    "ssa_interventions": ["leadership"],
    "contract_status": "under_review",
    "certification_status": "in_progress",
    "is_certified": False,
    "coverage_districts": ["Wakiso", "Mbale"],
    "onboarded_at": "2026-05-31T22:30:00Z",
    "notes": "Works term time only.",
}


def clone(cursor, table, base_id, overrides):
    cursor.execute(
        f'INSERT INTO "{table}" SELECT (json_populate_record(NULL::"{table}", '
        "(row_to_json(t)::jsonb || %s::jsonb)::json)).* "
        f'FROM "{table}" t WHERE id = %s',
        [json.dumps(overrides, default=str), base_id],
    )


def file(cursor, table, row):
    now = "2026-11-20T09:00:00Z"
    row = {"created_at": now, "updated_at": now, **row}
    cursor.execute(
        f'INSERT INTO "{table}" SELECT * FROM '
        f'json_populate_record(NULL::"{table}", %s::json)',
        [json.dumps(row, default=str)],
    )


def one(cursor, sql, args=()):
    cursor.execute(sql, args)
    row = cursor.fetchone()
    if row is None:
        raise SystemExit(f"golden.py: the seed lacks {sql}")
    return row


def person(cursor, email):
    return one(cursor, 'SELECT id FROM "user" WHERE email = %s', [email])[0]


def file_deliveries(cursor, partner, schools, cluster, officer):
    visit = one(
        cursor,
        "SELECT id FROM activity WHERE activity_type = 'school_visit' "
        "AND assigned_partner_id = %s ORDER BY id LIMIT 1",
        [partner],
    )[0]
    work = (
        # number, school, type, status, planned, who went, attended
        (0, 0, "school_visit", "planned", "2026-12-20", "Peter Ouma", []),
        (1, 1, "school_visit", "completed", "2026-11-11", "Grace Atim", []),
        (2, 2, "in_school_training", "planned", "2026-12-28", "grace atim", schools[3:5]),
        (3, 3, "in_school_training", "returned", None, "Peter Ouma", []),
        (4, 4, "school_visit", "cancelled", "2026-10-02", "", []),
        (5, None, "cluster_meeting", "planned", "2027-01-08", "Peter Ouma", []),
        (6, None, "cluster_training", "completed", "2026-10-15", "", schools[:2]),
    )
    for n, school, kind, status, planned, who, attended in work:
        facilitated = n in (5, 6)
        clone(
            cursor,
            "activity",
            visit,
            {
                "id": f"gprA{n}",
                "activity_type": kind,
                "status": status,
                "school_id": None if school is None else schools[school],
                "cluster_id": cluster if school is None else None,
                "planned_date": planned,
                "scheduled_date": planned,
                "delivery_contact_name": who,
                "attended_school_ids": attended,
                "delivery_type": "staff" if facilitated else "partner",
                "assigned_partner_id": None if facilitated else partner,
                "facilitating_partner_id": partner if facilitated else None,
                "responsible_staff_id": officer,
                "salesforce_activity_id": f"gprA{n}",
                "paired_school_visit_id": None,
                "daily_visit_batch_id": None,
                "deleted_at": None,
            },
        )


def file_handovers(cursor, partner, schools, officer):
    held = one(cursor, "SELECT id FROM partner_assignment ORDER BY id LIMIT 1")[0]
    for n, school, activity, status, kind, purpose, dated in (
        (0, 0, "gprA0", "scheduled", "school_visit", "ssa_support", None),
        (1, 1, "gprA1", "completed", "school_visit", "", None),
        (2, 2, "gprA2", "scheduled", "in_school_training", "", None),
        (3, 5, None, "assigned", "school_visit", "social_visit", None),
        (4, 6, None, "assigned", "school_visit", "donor_visit", "2026-12-30"),
        (5, 4, "gprA4", "returned_to_staff", "school_visit", "", None),
        (6, 7, None, "assigned", "in_school_training", "", None),
    ):
        clone(
            cursor,
            "partner_assignment",
            held,
            {
                "id": f"gprH{n}",
                "created_at": f"2026-11-0{n + 1}T22:30:00Z",
                "partner_id": partner,
                "school_id": schools[school],
                "scheduled_activity_id": activity,
                "status": status,
                "expected_activity_type": kind,
                "purpose_of_visit": purpose,
                "scheduled_date": dated,
                "monitoring_staff_id": officer,
            },
        )


def file_team(cursor, partner, schools, login):
    for n, (name, role, title_, email, user) in enumerate(
        (
            ("Grace Atim", "staff", "Trainer", "grace@example.org", None),
            ("Amos Kato", "volunteer", "", "", None),
        )
    ):
        file(
            cursor,
            "partner_member",
            {
                "id": f"gprM{n}",
                "name": name,
                "role": role,
                "title": title_,
                "phone": "",
                "email": email,
                "active": True,
                "partner_id": partner,
                "user_id": user,
            },
        )
    for n in range(2):
        file(
            cursor,
            "partner_school_member",
            {
                "id": f"gprS{n}",
                "partner_id": partner,
                "member_id": "gprM0",
                "school_id": schools[n],
                "assigned_by_user_id": login,
            },
        )


def file_log(cursor, partner, lead, director, regional):
    today = date.today()
    base = {
        "author_role": "Program Lead",
        "partner_id": partner,
        "country": "Uganda",
        "fy": "2027",
        "notes": "",
        "follow_up_note": "",
    }
    for n, (author, kind, held, subject, agreed, due, done, shared) in enumerate(
        (
            (lead, "review_meeting", 40, "Term 2 review", "Longer practice. " * 12, -3, None, None),
            (lead, "joint_planning", 30, "Term 3 plan", "Share the plan", 20, None, "2026-12-01T22:30:00Z"),
            (director, "quality_follow_up", 20, "Reading quality", "Model lessons", -9, "2026-12-10T08:00:00Z", "2026-12-11T08:00:00Z"),
            (director, "capacity_building", 10, "Facilitation skills", "", None, None, None),
        )
    ):
        file(
            cursor,
            "partner_engagement",
            {
                **base,
                "id": f"gprE{n}",
                "author_id": author,
                "kind": kind,
                "held_on": today - timedelta(days=held),
                "subject": subject,
                "agreed_improvements": agreed.strip(),
                "follow_up_due": None if due is None else today + timedelta(days=due),
                "follow_up_done_at": done,
                "shared_with_partner_at": shared,
            },
        )
    staff = [
        r
        for r in one(
            cursor,
            'SELECT u.id, s.id FROM "user" u JOIN staff_profile s ON s.user_id = u.id '
            "WHERE u.id = %s",
            [lead],
        )
    ]
    file(
        cursor,
        "cce_regional_engagement",
        {
            "id": "gprO0",
            "author_id": regional,
            "kind": "training_observation",
            "held_on": today - timedelta(days=5),
            "fy": "2027",
            "country": "Uganda",
            "program_lead_ids": staff,
            "subject": "Phonics training observed",
            "notes": "",
            "agreed_actions": "",
            "recommendation": "strengthen",
            "feedback": "",
            "feedback_shared_at": "2026-12-20T08:00:00Z",
            "lead_response": "",
            "activity_id": "gprA1",
        },
    )


def file_rows():
    with connection.cursor() as cursor:
        for table in TABLES:
            cursor.execute(f'DELETE FROM "{table}" WHERE id LIKE %s', ["gpr%"])
        login = person(cursor, LOGIN)
        partner = one(cursor, "SELECT id FROM partner WHERE user_id = %s", [login])[0]
        cursor.execute(
            "SELECT s.id FROM school s WHERE s.deleted_at IS NULL AND EXISTS "
            "(SELECT 1 FROM ssa_record r WHERE r.school_id = s.id AND "
            "r.verification_status = 'confirmed') ORDER BY s.id LIMIT 8"
        )
        schools = [r[0] for r in cursor.fetchall()]
        cluster = one(cursor, "SELECT id FROM cluster ORDER BY id LIMIT 1")[0]
        officer = one(
            cursor,
            'SELECT s.id FROM staff_profile s JOIN "user" u ON u.id = s.user_id '
            "WHERE u.email = 'cceo1@edify.org'",
        )[0]
        restore = json.loads(
            one(cursor, "SELECT row_to_json(p)::text FROM partner p WHERE id = %s", [partner])[0]
        )
        file_deliveries(cursor, partner, schools, cluster, officer)
        file_handovers(cursor, partner, schools, officer)
        file_team(cursor, partner, schools, login)
        director = person(cursor, "cd@edify.org")
        file_log(
            cursor,
            partner,
            person(cursor, "pl1@edify.org"),
            director,
            person(cursor, "regional-lead@edify.org"),
        )
        write(cursor, partner, {**CHANGED, "onboarded_by_user_id": director})
    return partner, {k: restore[k] for k in (*CHANGED, "onboarded_by_user_id")}


def write(cursor, partner, values):
    names = ", ".join(values)
    cursor.execute(
        f"UPDATE partner p SET ({names}) = (SELECT {', '.join('r.' + k for k in values)} "
        "FROM json_populate_record(NULL::partner, %s::json) r) WHERE p.id = %s",
        [json.dumps(values), partner],
    )


def day(value, how="j M Y"):
    """{{ value|date:how }}, which a template reads in local time."""
    return date_filter(template_localtime(value), how)


def words(c):
    p = c["partner"]
    login = c["partner_login"]
    caps = p.capabilities
    log = c.get("engagement") or {}
    return {
        "title": p.name,
        "description": p.ssa_intervention_label
        + (f" · {p.region_label}" if p.region_label else ""),
        "may": sorted(
            name
            for name, yes in (
                ("login", c["can_manage_partner_users"]),
                ("edit", c["can_edit"]),
                ("status", c["can_manage_status"]),
                ("roster", c["can_manage_roster"]),
                ("team", c["can_configure_member_logins"]),
                ("record", bool(log.get("can_record"))),
            )
            if yes
        ),
        "facts": [
            p.contact_person or "Not specified",
            p.phone or "Not specified",
            p.email or "Not specified",
            p.get_partner_role_display(),
            p.region_label or "Not specified",
            ", ".join(i["label"] for i in caps["interventions"])
            or p.ssa_intervention_label,
            " · ".join(a["name"] for a in caps["activities"]) or "None recorded",
            ", ".join(p.expertise_areas or p.trains_on or []) or "Not specified",
            title(p.contract_status or "Not specified"),
            str(c["school_count"]),
            ", ".join(p.coverage_districts or []) or "Not specified",
            "Certified"
            if p.is_certified
            else title(p.certification_status or "Not certified"),
            (day(p.onboarded_at) if p.onboarded_at else day(p.created_at))
            + (f" by {c['onboarded_by_name']}" if c["onboarded_by_name"] else ""),
            f"{len(c['members'])} staff and volunteer"
            + ("" if len(c["members"]) == 1 else "s"),
            f"{login.name} · {login.email}"
            if login
            else p.get_user_setup_status_display(),
        ]
        + ([p.notes] if p.notes else []),
        "figures": [
            str(c["total"]),
            str(c["counts"]["completed"]),
            str(c["counts"]["assigned"]),
            str(c["counts"]["incomplete"]),
        ],
        "kinds": sorted(f"{k}: {n}" for k, n in c["kinds"]),
        "progress": [
            f"{r['fy']}: {r['schools'] if 'schools' in r else r.get('school_count')}"
            for r in c["partner_progress"]
        ],
        "visits": [
            [
                r["school"].name,
                r["district"] or "—",
                r["team_member"] or "—",
                r["visit"],
                day(r["assigned_on"]),
                day(r["date"]) or "Not dated",
                r["visited_by"] or "—",
                r["officer"] or "—",
                r["status"],
            ]
            for r in c["visit_schools"][:50]
        ],
        "trainings": [
            [
                r["training"],
                r["kind"],
                r["place"] or "—",
                r["district"] or "—",
                day(r["date"]) or "Not dated",
                r["facilitator"] or "—",
                r["officer"] or "—",
                r["status"],
            ]
            for r in c["partner_trainings"][:50]
        ],
        "supported": sorted(
            [
                r["school"].name,
                r["district"] or "—",
                f"{r['visits_done']} / {r['visits']}",
                f"{r['trainings_done']} / {r['trainings']}",
                date_filter(r["last"], "d M Y") or "—",
                "—"
                if r["score"] is None
                else floatformat(r["score"], 1)
                + "/10"
                + (
                    ""
                    if r["delta"] is None
                    else " "
                    + ("+" if r["delta"] > 0 else "")
                    + floatformat(r["delta"], 1)
                ),
                r["ssa_status"],
            ]
            for r in c["supported_schools"][:50]
        ),
        "activities": [
            c["profile_activities"].planned_total,
            c["profile_activities"].completed_total,
        ],
        "log": [
            [x["text"] for x in r["cells"]] + [a["label"] for a in r["actions"]]
            for r in log.get("rows", [])
        ],
        "waiting": [
            f"{o['partner_name']}: {o['label']} · observed {o['held_on']}"
            for o in log.get("observations", [])
        ],
        "team": [
            [r["member"].name, str(r["member"].school_count)]
            if r["kind"] == "member"
            else [r["name"], f"named {r['deliveries']}"]
            for r in c["roster_rows"]
        ],
    }


partner, restore = file_rows()
try:
    answers = {}
    for email, role in READERS:
        user = User.objects.get(email=email)
        user.active_role = role
        request = RequestFactory().get(f"/partners/{partner}")
        request.user = user
        request.session = {}
        seen = {}

        def keep(_request, _template, context=None, **_):
            seen.update(context or {})
            return HttpResponse("")

        with mock.patch.object(views, "render", keep):
            answer = views.partner_detail_view(request, partner)
        if answer.status_code == 200 and seen:
            answers[email] = words(seen)
        else:
            answers[email] = {"refused": answer.status_code}
except Exception:
    with connection.cursor() as cursor:
        write(cursor, partner, restore)
    raise

with open(os.environ["GOLDEN_OUT"], "w", encoding="utf-8") as out:
    json.dump(
        {"partner": partner, "restore": restore, "answers": answers},
        out,
        ensure_ascii=False,
        indent=1,
        default=str,
    )
