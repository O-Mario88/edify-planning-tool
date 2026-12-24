"""Write golden.json: the Special Project Analytics figures
(/projects/analytics) as the existing service computes them, over project
delivery and earlier SSA the development seed does not hold.

    DATABASE_URL=postgresql://localhost:5432/edify_gorn_test \\
    GOLDEN_OUT=/path/to/golden.json \\
    python manage.py shell < platform/backend/internal/projectanalytics/testdata/golden.py

Only against a database whose name ends in "_test". Every row it files has an
id starting "gpa"; it deletes them when it has asked. It writes, for each
reader and filter, the words and figures the workspace shows, and both files.
"""

import json
import os

from django.conf import settings
from django.contrib.auth import get_user_model
from django.db import connection
from django.template.defaultfilters import floatformat
from django.test import RequestFactory
from django.utils import timezone as dj_timezone

from apps.core.fy import get_operational_fy
from apps.projects.impact_service import get_analytics

if not settings.DATABASES["default"]["NAME"].endswith("_test"):
    raise SystemExit("golden.py runs only against a _test database")

User = get_user_model()
TABLES = (
    "activity_schedule_cost_line",
    "ssa_score",
    "ssa_record",
    "activity_intervention_mapping",
    "activity",
)
NOW = dj_timezone.now()
FY = str(get_operational_fy(dj_timezone.localdate()))
YEAR = int(FY)


def one(cursor, sql, args=()):
    cursor.execute(sql, args)
    row = cursor.fetchone()
    if row is None:
        raise SystemExit(f"golden.py: the seed lacks {sql}")
    return row[0]


def clone(cursor, table, base_id, overrides):
    cursor.execute(
        f'INSERT INTO "{table}" SELECT (json_populate_record(NULL::"{table}", '
        "(row_to_json(t)::jsonb || %s::jsonb)::json)).* "
        f'FROM "{table}" t WHERE id = %s',
        [json.dumps(overrides, default=str), base_id],
    )


def clear():
    with connection.cursor() as cursor:
        for table in TABLES:
            cursor.execute(f'DELETE FROM "{table}" WHERE id LIKE %s', ["gpa%"])


def file_rows():
    with connection.cursor() as cursor:
        cursor.execute(
            "SELECT p.id, p.intervention, psa.school_id FROM project_school_assignment psa "
            "JOIN project p ON p.id = psa.project_id ORDER BY p.name, psa.id"
        )
        projects = {}
        for project, intervention, school in cursor.fetchall():
            projects.setdefault((project, intervention), []).append(school)
        visit = one(
            cursor,
            "SELECT id FROM activity WHERE activity_type = 'school_visit' AND "
            "deleted_at IS NULL ORDER BY id LIMIT 1",
        )
        line = one(
            cursor, "SELECT id FROM activity_schedule_cost_line ORDER BY id LIMIT 1"
        )
        record = one(cursor, "SELECT id FROM ssa_record ORDER BY id LIMIT 1")
        cursor.execute(
            "SELECT id FROM partner WHERE deleted_at IS NULL ORDER BY id LIMIT 2"
        )
        partners = [r[0] for r in cursor.fetchall()]
        mapping = one(
            cursor,
            "SELECT id FROM activity_intervention_mapping WHERE intervention IS NOT NULL "
            "ORDER BY id LIMIT 1",
        )
        n = {"a": 0, "r": 0, "s": 0}

        def work(project, school, fy, **fields):
            n["a"] += 1
            key = f"gpaA{n['a']:03d}"
            clone(
                cursor,
                "activity",
                visit,
                {
                    "id": key,
                    "fy": fy,
                    "fiscal_year": fy,
                    "project_id": project,
                    "school_id": school,
                    "paired_school_visit_id": None,
                    "daily_visit_batch_id": None,
                    "salesforce_activity_id": key,
                    "status": "completed",
                    "evidence_status": "accepted",
                    "ia_verification_status": "confirmed",
                    "reschedule_count": 0,
                    "cost_missing": False,
                    "focus_intervention": None,
                    "attended_school_ids": [],
                    "teachers_attended": 3,
                    "leaders_attended": 1,
                    "assigned_partner_id": None,
                    "planned_date": f"{int(fy) - 1}-11-{n['a'] % 27 + 1:02d}",
                    "created_at": NOW.isoformat(),
                    **fields,
                },
            )
            clone(
                cursor,
                "activity_schedule_cost_line",
                line,
                {
                    "id": f"gpaL{n['a']:03d}",
                    "activity_id": key,
                    "cost_setting_key": f"golden_{key}",
                    "amount": 37500 * n["a"],
                },
            )

        # What each project's schools scored before: one project up, one
        # down, one level, one with too few schools, one never supported.
        shifts = [2.0, -1.4, 0.0, 0.6, 1.1]
        for (at, ((project, intervention), schools)) in enumerate(projects.items()):
            for i, school in enumerate(schools):
                for year, back in ((YEAR - 1, 0.0), (YEAR - 2, 0.7)):
                    n["r"] += 1
                    rid = f"gpaR{n['r']:03d}"
                    clone(
                        cursor,
                        "ssa_record",
                        record,
                        {
                            "id": rid,
                            "school_id": school,
                            "fy": str(year - 1),
                            "date_of_ssa": f"{year}-04-{10 + i}T08:00:00+00:00",
                            "verification_status": "confirmed",
                            "deleted_at": None,
                        },
                    )
                    for code in ("leadership", "teaching_environment", intervention):
                        cursor.execute(
                            "SELECT sc.score FROM ssa_score sc JOIN ssa_record r ON r.id = sc.ssa_record_id "
                            "WHERE r.school_id = %s AND sc.intervention = %s AND r.id NOT LIKE 'gpa%%' "
                            "ORDER BY r.date_of_ssa DESC, r.id DESC LIMIT 1",
                            [school, code],
                        )
                        now = cursor.fetchone()
                        cursor.execute(
                            "SELECT 1 FROM ssa_score WHERE ssa_record_id = %s AND intervention = %s",
                            [rid, code],
                        )
                        if cursor.fetchone():
                            continue
                        n["s"] += 1
                        score = (now[0] if now else 6.0) - shifts[at] - back + i * 0.05
                        cursor.execute(
                            "INSERT INTO ssa_score (id, created_at, updated_at, intervention, score, ssa_record_id) "
                            "VALUES (%s, now(), now(), %s, %s, %s)",
                            [f"gpaS{n['s']:03d}", code, max(0.0, min(10.0, score)), rid],
                        )
            if at == 4:
                work(project, schools[0], FY, status="scheduled", evidence_status="none")
                continue
            reach = schools[:2] if at == 3 else schools
            for i, school in enumerate(reach):
                partner = partners[(at + i) % 2] if at < 2 else None
                work(project, school, FY, assigned_partner_id=partner)
                work(
                    project,
                    school,
                    FY,
                    assigned_partner_id=partners[0] if at < 2 else None,
                    focus_intervention="leadership" if i % 2 else None,
                    status=["ia_verified", "completed", "scheduled"][i % 3],
                    evidence_status=["accepted", "uploaded"][i % 2],
                    ia_verification_status=["confirmed", "pending"][i % 2],
                    reschedule_count=i % 2,
                    cost_missing=bool(i % 2),
                )
                work(project, school, str(YEAR - 1), attended_school_ids=schools[:3])
            work(project, reach[0], FY, status="cancelled")
        clone(
            cursor,
            "activity_intervention_mapping",
            mapping,
            {
                "id": "gpaM1",
                "intervention": "leadership",
                "country": "",
                "status": "published",
                "active": True,
                "min_meaningful_change": "0.50",
                "expected_direction": "improve",
                "relationship": "secondary",
            },
        )
        return list(projects), partners


def dump_rows():
    out = {}
    with connection.cursor() as cursor:
        for table in TABLES:
            cursor.execute(
                f'SELECT row_to_json(t)::text FROM "{table}" t WHERE id LIKE %s ORDER BY id',
                ["gpa%"],
            )
            out[table] = [json.loads(r[0]) for r in cursor.fetchall()]
    return out


def places(value, digits=2):
    return floatformat(value, digits) if value is not None else "—"


def words(value):
    return "—" if value is None else str(value)


def ask(email, query):
    from apps.frontend.views import extended_views

    user = User.objects.get(email=email)
    c = get_analytics(user, query)
    out = {"email": email, "query": query, "has_projects": c["has_projects"]}
    out["kpis"] = [[str(k["label"]), str(k["value"]), str(k["helper"])] for k in c["kpis"]]
    out["districts"] = [d.name for d in c["districts"]]
    out["partner_options"] = [p.name for p in c["partner_options"]]
    out["partners"] = sorted(
        [
            p["name"], p["project"], str(p["schools_assigned"]),
            f"{p['target_achievement']}%", f"{p['evidence_rate']}%", places(p["delta"]),
            f"{p['ia_rate']}%", p["cost_per_improved"], words(p["score"]), p["recommendation"],
        ]
        for p in c["partners"]
    )
    out["matrix"] = [
        [
            m["name"], m["interventions"], str(m["schools_assigned"]), str(m["schools_supported"]),
            f"{m['delivery_rate']}%", str(m["measurable_schools"]), places(m["baseline_avg"]),
            places(m["latest_avg"]), places(m["delta"]), m["budget"], m["classification"], m["recommendation"],
        ]
        for m in c["matrix"]
    ]
    out["adoption"] = [
        [
            a["school"], a["project"], a["status"], a["evidence"],
            a["latest"].strftime("%d %b %Y") if a["latest"] else "—", places(a["delta"]),
        ]
        for a in c["adoption_rows"]
    ]
    out["classes"] = [[d["label"], str(d["value"]), f"{d['pct']}%"] for d in c["class_dist"]]
    out["trend"] = [
        [f"FY{t['fy']} · {t['projects']} measurable projects · SSA Δ {places(t['delta'])}", str(t["improved"])]
        for t in c["trend"]
    ]
    out["interventions"] = sorted(
        [
            i["label"],
            f"{places(i['baseline'], 1)} → {places(i['latest'], 1)}" if i["baseline"] is not None else "Not measurable",
            places(i["delta"]),
        ]
        for i in c["interventions"]
    )
    for key in ("best_projects", "under_review", "watchlist"):
        out[key] = [[r["name"], words(r["impact_score"])] for r in c[key]]
    out["insights"] = [[i["title"], i["detail"]] for i in c["insights"]]
    out["verdicts"] = [[r["label"], str(r["value"])] for r in c["rec_dist"]]
    s, q = c["donor_snapshot"], c["data_quality"]
    out["reach"] = [str(s[k]) for k in ("teachers", "leaders", "students", "schools", "districts")]
    out["quality"] = [
        str(q["verified_activities"]), str(q["verified_ssa"]), f"{q['evidence_completion']}%",
        str(q["impact_ready"]), q["budget"],
    ]
    out["files"] = {}
    if c["has_projects"]:
        for kind in ("csv", "snapshot"):
            request = RequestFactory().get("/projects/analytics", {**query, "export": kind})
            request.user = user
            response = extended_views.special_projects_analytics_view(request)
            out["files"][kind] = [response.status_code, response.content.decode() if response.status_code == 200 else ""]
    return out


clear()
try:
    projects, partners = file_rows()
    rows = dump_rows()
    asks = [
        {},
        {"fy": str(YEAR - 1)},
        {"fy": "1999"},
        {"project": projects[0][0]},
        {"project": "not-a-project"},
        {"partner": partners[0]},
        {"partner": partners[1], "project": projects[1][0]},
        {"intervention": "leadership"},
        {"impact_status": "great"},
        {"impact_status": "negative"},
        {"impact_status": "not_measurable"},
        {"q": "ed"},
        {"q": "nothing matches this"},
    ]
    with connection.cursor() as cursor:
        asks.append(
            {
                "district": one(
                    cursor,
                    "SELECT s.district_id FROM project_school_assignment p JOIN school s ON s.id = p.school_id "
                    "WHERE s.district_id IS NOT NULL ORDER BY s.district_id LIMIT 1",
                )
            }
        )
    answers = [ask("coordinator@edify.org", q) for q in asks]
    for email in ("admin@edify.org", "cd@edify.org", "ia@edify.org", "pl1@edify.org", "pl2@edify.org", "cceo1@edify.org", "cceo2@edify.org"):
        answers.append(ask(email, {}))
finally:
    clear()
with open(os.environ["GOLDEN_OUT"], "w") as handle:
    json.dump(
        {"year": FY, "rows": rows, "answers": answers},
        handle, ensure_ascii=False, indent=1, default=str,
    )
print(f"{len(answers)} asked; {[a['classes'] for a in answers[:1]]}; {answers[0]['partners']}")
