#!/usr/bin/env python3
"""The made-up country whose every answer is known before the app is asked.

    python3 dataset.py postgresql://.../x_test expected.json

The numbers are the owner's brief's (section 30): 5 CCEOs, 2 Program Leads,
100 core and 400 client schools, 3 partners, 20 clusters; 300 staff and 150
partner visits scheduled, 240 and 90 done. Beside them stand records that must
not be counted: deleted, closed, last year's, cancelled, waiting, undated.

The expected answers come from the lists built here, never from the
application's own queries. Refuses a database whose name does not end in _test.
"""

import datetime as dt
import json
import re
import sys

import psycopg

DSN = sys.argv[1]
if not re.search(r"@(localhost|127\.0\.0\.1)(:\d+)?/\w+_test$", DSN):
    sys.exit("only a local copy whose database name ends in _test")
FY, LAST = "2027", "2026"
TODAY = dt.date.today()
YEAR = (dt.date(2026, 10, 1), dt.date(2027, 9, 30))
CCEOS = [f"cceo{i}@edify.org" for i in range(1, 6)]
LEADS = ["pl1@edify.org", "pl2@edify.org"]
UNDER = {"cceo1": "pl1", "cceo2": "pl1", "cceo3": "pl1", "cceo4": "pl2", "cceo5": "pl2"}
VISITS = "school_visit follow_up_visit coaching_visit in_school_support training_follow_up_visit in_school_coaching_visit core_visit".split()
TRAININGS = "training in_school_training school_improvement_training cluster_training core_training cluster_training_ssa_collection".split()
MEETINGS = ["cluster_meeting", "cluster_meeting_ssa_review"]
# The approved planning policy (apps/planning/country_oversight/policy.py):
# planned is a dated activity in one of these states.
PLANNED = """scheduled partner_scheduled in_progress completion_started evidence_uploaded evidence_accepted salesforce_id_required
 submitted_to_pl returned_by_pl awaiting_ia_verification returned_by_ia ia_verified accountant_confirmed completed closed planned rescheduled""".split()
APPROVED = ["ia_verified", "accountant_confirmed", "closed"]
DONE = APPROVED + ["completed", "submitted_to_pl", "awaiting_ia_verification"]
NOT_STARTED = ["planned", "scheduled", "rescheduled", "partner_scheduled"]


def day(back):
    """The work day so many weeks' days before today (after it, when negative)."""
    d = TODAY - dt.timedelta(days=back)
    while d.weekday() >= 5 or (d.month, d.day) in {
        (12, 25),
        (12, 28),
        (12, 26),
        (1, 1),
        (1, 26),
        (10, 9),
    }:
        d += dt.timedelta(days=1 if back < 0 else -1)
    return d


def main():
    db = psycopg.connect(DSN, autocommit=False)
    db.execute("SET session_replication_role = replica")
    for t in "activity activity_schedule_cost_line advance_request weekly_fund_request weekly_fund_request_line activity_cost_snapshot partner_assignment ssa_record ssa_score core_activity_slot core_plan core_school_profile cluster_activity_attendance school_cluster_membership school_cluster_assignment cluster_service_district cluster_sub_county project_school_assignment data_quality_issue notification cluster".split():
        db.execute(f'DELETE FROM "{t}"')
    people = {
        e.split("@")[0]: (p, u)
        for e, p, u in db.execute(
            'SELECT u.email, sp.id, u.id FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id'
        )
    }
    off = [
        k
        for k in people
        if k.startswith(("cceo", "pl")) and k + "@edify.org" not in CCEOS + LEADS
    ]
    db.execute(
        "UPDATE \"user\" SET is_active = false, status = 'inactive', deleted_at = now() WHERE id = ANY(%s)",
        ([people[k][1] for k in off],),
    )
    db.execute(
        "UPDATE staff_profile SET deleted_at = now() WHERE id = ANY(%s)",
        ([people[k][0] for k in off],),
    )
    for who, lead in UNDER.items():
        db.execute(
            "UPDATE staff_supervisor_assignment SET supervisor_id = %s WHERE supervisee_id = %s",
            (people[lead][0], people[who][0]),
        )
    partners = [
        i
        for (i,) in db.execute(
            "SELECT id FROM partner ORDER BY name <> 'Demo Partner Administration', name"
        )
    ]
    db.execute(
        "UPDATE partner SET deleted_at = now(), active_status = false WHERE id = ANY(%s)",
        (partners[3:],),
    )
    partners = partners[:3]

    # 500 open schools; the other 200 are deleted (188) or closed (12).
    ids = [i for (i,) in db.execute("SELECT id FROM school ORDER BY school_id::int")]
    schools = []
    holders = [c.split("@")[0] for c in CCEOS]
    for n, i in enumerate(ids[:500]):
        kind = "core" if n < 100 else "client"
        k = n if kind == "core" else n - 100
        # Each CCEO holds 16 core and 72 client schools, each Lead 10 and 20.
        size, lead_size = (16, 10) if kind == "core" else (72, 20)
        who = (
            holders[k // size]
            if k < 5 * size
            else ["pl1", "pl2"][(k - 5 * size) // lead_size]
        )
        schools.append(
            {
                "id": i,
                "type": kind,
                "owner": who,
                "enrollment": 100 + n,
                "cluster": n % 20 if n < 460 else None,
            }
        )
    db.execute(
        "UPDATE school SET deleted_at = now() WHERE id = ANY(%s)", (ids[500:688],)
    )
    db.execute(
        "UPDATE school SET operational_status = 'closed', closed_at = now(), closure_effective_date = '2026-11-02' WHERE id = ANY(%s)",
        (ids[688:],),
    )
    db.execute("UPDATE school SET cluster_id = NULL, cluster_status = 'unclustered'")
    district, region = db.execute(
        "SELECT district_id, region_id FROM school WHERE id = %s", (ids[0],)
    ).fetchone()
    clusters = [f"numc{n:02d}" for n in range(20)]
    for n, c in enumerate(clusters):
        db.execute(
            "INSERT INTO cluster (created_at, updated_at, id, name, cluster_type, status, responsible_staff_id, district_id, region_id, environment, source) VALUES (now(), now(), %s, %s, 'mixed', 'active', %s, %s, %s, 'production', 'manual_upload')",
            (
                c,
                f"Number Cluster {n + 1:02d}",
                people[holders[n % 5]][0],
                district,
                region,
            ),
        )
    for s in schools:
        c = clusters[s["cluster"]] if s["cluster"] is not None else None
        db.execute(
            "UPDATE school SET school_type = %s, account_owner_id = %s, account_owner_name_raw = NULL, account_owner_status = 'matched', enrollment = %s, cluster_id = %s, cluster_status = %s, district_id = %s, region_id = %s WHERE id = %s",
            (
                s["type"],
                people[s["owner"]][0],
                s["enrollment"],
                c,
                "clustered" if c else "unclustered",
                district,
                region,
                s["id"],
            ),
        )
        db.execute(
            "UPDATE staff_school_assignment SET staff_id = %s WHERE school_id = %s",
            (people[s["owner"]][0], s["id"]),
        )
        if c:
            db.execute(
                """INSERT INTO school_cluster_membership (created_at, updated_at, id, started_at, started_by, started_by_role, ended_by, start_reason, end_reason, relationship_type, correlation_id, cluster_id, cluster_district_id, school_id, school_district_id)
 VALUES (now(), now(), %s, '2026-10-01', 'audit', '', '', 'made up', '', 'primary', '', %s, %s, %s, %s)""",
                ("numm" + s["id"][-16:], c, district, s["id"], district),
            )
            db.execute(
                "INSERT INTO school_cluster_assignment (created_at, updated_at, id, assigned_by, cluster_id, school_id) VALUES (now(), now(), %s, 'audit', %s, %s)",
                ("numa" + s["id"][-16:], c, s["id"]),
            )
    core, client = schools[:100], schools[100:]
    # Core packages: one plan a school, four visits and four trainings.
    for s in core:
        db.execute(
            "INSERT INTO core_plan (created_at, updated_at, id, school_id, fy, status, visits_target, trainings_target, visits_completed, trainings_completed, assessment_completed) VALUES (now(), now(), %s, %s, %s, 'active', 4, 4, 0, 0, 0)",
            ("nump" + s["id"][-20:], s["id"], FY),
        )
        db.execute(
            "INSERT INTO core_school_profile (created_at, updated_at, id, school_id, core_start_fy, champion_status, status, core_plan_id) VALUES (now(), now(), %s, %s, %s, 'Not Eligible', 'Active', %s)",
            ("numq" + s["id"][-20:], s["id"], FY, "nump" + s["id"][-20:]),
        )

    items = dict(db.execute("SELECT stable_code, id FROM activity_catalogue_item"))
    acts = []

    def add(
        kind,
        status,
        back,
        school=None,
        by=None,
        partner=None,
        item=None,
        cluster=None,
        fy=FY,
        dated=True,
        deleted=False,
        **more,
    ):
        d = (
            day(back)
            if fy == FY
            else dt.date(2026, 5, 4) + dt.timedelta(days=back % 60)
        )
        a = {
            "id": f"numx{len(acts):05d}",
            "kind": kind,
            "status": status,
            "date": d if dated else None,
            "school": school,
            "by": by or (school["owner"] if school else None),
            "partner": partner,
            "cluster": cluster,
            "fy": fy,
            "deleted": deleted,
            "item": item,
            **more,
        }
        acts.append(a)
        return a

    def spread(states):
        return [s for s, n in states for _ in range(n)]

    # Staff: 240 visits done. Two at each of 50 core schools, one at 140 clients.
    staff_done = spread(
        [
            ("ia_verified", 150),
            ("accountant_confirmed", 30),
            ("closed", 20),
            ("completed", 10),
            ("submitted_to_pl", 17),
            ("awaiting_ia_verification", 13),
        ]
    )
    where = [s for s in core[:50] for _ in range(2)] + client[:140]
    for n, (st, s) in enumerate(zip(staff_done, where, strict=True)):
        add(
            "core_visit" if s["type"] == "core" else "school_visit",
            st,
            8 + n % 70,
            s,
            item="CORE_SCHOOL_FOLLOWUP_VISIT"
            if s["type"] == "core"
            else "CLIENT_SCHOOL_FOLLOWUP_VISIT",
            slot=n % 2 + 1,
        )
    # and 60 to do: 20 at core schools 51-60, 40 at more clients; 25 are late.
    staff_open = spread(
        [
            ("scheduled", 15),
            ("rescheduled", 4),
            ("in_progress", 3),
            ("returned_by_pl", 2),
            ("planned", 1),
        ]
    ) + spread(
        [
            ("scheduled", 25),
            ("rescheduled", 4),
            ("in_progress", 2),
            ("returned_by_pl", 2),
            ("planned", 2),
        ]
    )
    where = [s for s in core[50:60] for _ in range(2)] + client[140:180]
    for n, (st, s) in enumerate(zip(staff_open, where, strict=True)):
        add(
            "core_visit" if s["type"] == "core" else "school_visit",
            st,
            3 + n % 20 if n < 25 else -(7 + n),
            s,
            slot=n % 2 + 1,
        )
    # Partners: 90 done at 30 core schools (two each) and 30 clients.
    partner_done = spread(
        [
            ("ia_verified", 50),
            ("accountant_confirmed", 15),
            ("closed", 5),
            ("completed", 3),
            ("awaiting_ia_verification", 17),
        ]
    )
    where = [s for s in core[:30] for _ in range(2)] + client[180:210]
    for n, (st, s) in enumerate(zip(partner_done, where, strict=True)):
        add(
            "core_visit" if s["type"] == "core" else "school_visit",
            st,
            9 + n % 60,
            s,
            partner=n % 3,
            slot=n % 2 + 3,
        )
    partner_open = spread([("partner_scheduled", 17), ("in_progress", 3)]) + spread(
        [("partner_scheduled", 35), ("in_progress", 2), ("returned_by_ia", 3)]
    )
    where = [s for s in core[30:50] for _ in range(2)] + client[210:230]
    for n, (st, s) in enumerate(zip(partner_open, where, strict=True)):
        add(
            "core_visit" if s["type"] == "core" else "school_visit",
            st,
            2 + n if n < 20 else -(5 + n),
            s,
            partner=n % 3,
            slot=n % 2 + 3,
        )
    # Handed to a partner who has scheduled nothing: assigned, not planned.
    handed = [
        add("school_visit", "assigned_to_partner", 0, s, partner=n % 3, dated=False)
        for n, s in enumerate(client[230:330])
    ]
    # Records no plan may count.
    for st, n in (
        ("awaiting_owner_approval", 7),
        ("cancelled", 9),
        ("deferred", 3),
        ("rejected", 2),
        ("returned", 4),
        ("not_planned", 5),
    ):
        for k in range(n):
            add("school_visit", st, 4 + k, client[330 + k])
    for k in range(6):
        add("school_visit", "planned", 0, client[340 + k], dated=False)
    for k in range(11):
        add("school_visit", "ia_verified", 20 + k, client[350 + k], deleted=True)
    for k in range(12):
        add("school_visit", "ia_verified", k, client[361 + k], fy=LAST)
    # In-school trainings: staff 40 planned, 25 done; partners 20 planned, 8 done.
    for n, st in enumerate(
        spread([("ia_verified", 20), ("submitted_to_pl", 5), ("scheduled", 15)])
    ):
        late = 25 <= n < 29
        add(
            "in_school_training",
            st,
            10 + n if n < 25 else (4 if late else -20 - n),
            client[n],
            item="LITERACY_NUMERACY_PROJECT" if n < 30 else "TAM_I",
            teachers=5 if n < 25 else None,
            leaders=1 if n < 25 else None,
        )
    for n, st in enumerate(spread([("ia_verified", 8), ("partner_scheduled", 12)])):
        add(
            "in_school_training",
            st,
            11 + n if n < 8 else -12 - n,
            core[60 + n],
            partner=n % 3,
            item="LITERACY_NUMERACY_PROJECT",
            teachers=4 if n < 8 else None,
            leaders=2 if n < 8 else None,
        )
    # Group trainings: who was invited, who came, and who came uninvited.
    came = []

    def group(kind, st, back, c, invited, attended, guests, item):
        a = add(
            kind,
            st,
            back,
            None,
            by=holders[c % 5],
            cluster=clusters[c],
            item=item,
            teachers=3 * (len(attended) + len(guests)) or None,
            leaders=(len(attended) + len(guests)) or None,
            invited=len(invited),
            attended_ids=[s["id"] for s in attended + guests],
        )
        for s in invited + guests:
            here = s in attended or s in guests
            came.append(
                (
                    a,
                    s,
                    s not in guests,
                    here,
                    s in guests,
                    3 if here else None,
                    1 if here else None,
                )
            )
        return a

    group(
        "cluster_training",
        "ia_verified",
        30,
        0,
        client[230:330],
        client[230:310],
        client[0:10],
        "SCHOOL_LEADERSHIP",
    )
    group(
        "cluster_training",
        "ia_verified",
        24,
        1,
        client[230:250],
        client[230:240],
        [],
        "SCHOOL_LEADERSHIP",
    )
    group(
        "cluster_training",
        "submitted_to_pl",
        15,
        2,
        client[330:340],
        client[330:335],
        [],
        "TAM_I",
    )
    group("cluster_training", "scheduled", -25, 3, client[340:370], [], [], "TAM_I")
    group("cluster_training", "cancelled", 12, 4, client[370:380], [], [], "TAM_I")
    group(
        "cluster_meeting",
        "ia_verified",
        28,
        5,
        client[100:150],
        client[100:142],
        [],
        "STANDARD_CLUSTER_MEETING",
    )
    group(
        "cluster_meeting",
        "ia_verified",
        22,
        6,
        client[150:160],
        client[150:158],
        [],
        "STANDARD_CLUSTER_MEETING",
    )
    group(
        "cluster_meeting",
        "scheduled",
        -18,
        7,
        client[160:175],
        [],
        [],
        "STANDARD_CLUSTER_MEETING",
    )

    # One priced line and one advance for each staff visit that is planned.
    lines, advances = [], []
    for a in acts:
        if (
            a["kind"] in VISITS
            and not a["partner"] is not None
            and a["partner"] is None
            and a["fy"] == FY
            and a["date"]
            and a["status"] in PLANNED
            and not a["deleted"]
        ):
            lines.append((a, 10_000))
    for n, (a, amount) in enumerate(lines):
        # 60 accounted (8,000 spent, 2,000 returned), 40 paid out and open, 50 approved, the rest asked.
        st, paid, used, back = (
            ("accounted", amount, 8_000, 2_000)
            if n < 60
            else ("disbursed", amount, None, None)
            if n < 100
            else ("confirmed_for_advance", None, None, None)
            if n < 150
            else ("pending_responsible_confirmation", None, None, None)
        )
        advances.append((a, amount, st, paid, used, back))
    dead = [a for a in acts if a["status"] == "cancelled" and a["school"]]
    advances += [(a, 10_000, "cancelled", None, None, None) for a in dead]

    seen = 0
    for a in acts:
        d, s = a["date"], a["school"]
        at = d or day(0)
        done = a["status"] in DONE
        seen += 1
        db.execute(
            """INSERT INTO activity (created_at, updated_at, deleted_at, id, activity_type, fy, quarter, month, scheduled_date, responsible_staff_id, assigned_partner_id, delivery_type, status, evidence_status,
  salesforce_activity_id, ia_verification_status, ia_confirmed_at, payment_status, reschedule_count, est_cost_cents, cost_missing, teachers_attended, leaders_attended, cluster_id, school_id, environment, source, fiscal_year,
  planned_date, week_start_date, week_end_date, secondary_focus_interventions, attended_school_ids, ssa_collection_expected, submitted_to_ia_at, catalogue_item_id, activity_name_snapshot, override_reason, recommendation_reason, recommendation_source, activity_context_type,
  planning_source, support_rationale, venue, executor_type, schools_invited, planned_school_count, actual_delivery_date, driver_reason, primary_driver_id, primary_driver_type, delivery_contact_name, approval_owner_id, owner_decision_note, visit_justification, ssa_alignment, ssa_deviation_reason, partner_date_set_by, meeting_kind, purpose_type, visit_number)
 VALUES (now(), now(), %(gone)s, %(id)s, %(kind)s, %(fy)s, %(q)s, %(month)s, %(at)s, %(by)s, %(partner)s, %(way)s, %(status)s, %(ev)s, %(sf)s, %(ia)s, %(iat)s, 'none', 0, 0, false, %(teachers)s, %(leaders)s, %(cluster)s, %(school)s, 'production', 'manual_upload', %(fy)s,
  %(day)s, %(ws)s, %(we)s, '{}', %(ids)s, false, %(sub)s, %(item)s, %(name)s, '', '', '{}', %(ctx)s, 'school_planning', '', '', %(way)s, %(inv)s, %(inv)s, %(did)s, '', '', '', '', '', '', '', '', '', '', '', %(purpose)s, %(slot)s)""",
            {
                "gone": dt.datetime.now(dt.timezone.utc) if a["deleted"] else None,
                "id": a["id"],
                "kind": a["kind"],
                "fy": a["fy"],
                "q": "Q%d" % (((at.month + 2) // 3) % 4 + 1),
                "month": at.month,
                "at": dt.datetime.combine(d, dt.time(10), dt.timezone.utc)
                if d
                else None,
                "by": people[a["by"]][1],
                "partner": partners[a["partner"]] if a["partner"] is not None else None,
                "way": "partner" if a["partner"] is not None else "staff",
                "status": a["status"],
                "ev": "accepted" if done else "none",
                "sf": (("SVE-" if a["kind"] in VISITS else "TS-") + f"{900000 + seen}")
                if done
                else None,
                "ia": "confirmed" if a["status"] in APPROVED else "pending",
                "iat": dt.datetime.combine(at, dt.time(12), dt.timezone.utc)
                if a["status"] in APPROVED
                else None,
                "teachers": a.get("teachers"),
                "leaders": a.get("leaders"),
                "cluster": a["cluster"],
                "school": s["id"] if s else None,
                "day": d,
                "ws": at - dt.timedelta(days=at.weekday()),
                "we": at + dt.timedelta(days=6 - at.weekday()),
                "ids": a.get("attended_ids") or [],
                "sub": dt.datetime.combine(at, dt.time(11), dt.timezone.utc)
                if done
                else None,
                "item": items.get(a["item"]),
                "name": None,
                "ctx": "school" if s else "cluster",
                "inv": a.get("invited"),
                "did": d if done else None,
                "purpose": None,
                "slot": str(a["slot"])
                if a.get("slot") and s and s["type"] == "core"
                else None,
            },
        )
    for a, s, invited, here, guest, teachers, leaders in came:
        db.execute(
            "INSERT INTO cluster_activity_attendance (created_at, updated_at, invited, attended, is_guest, teachers, leaders, other, recorded_by, activity_id, school_id) VALUES (now(), now(), %s, %s, %s, %s, %s, NULL, 'audit', %s, %s)",
            (invited, here, guest, teachers, leaders, a["id"], s["id"]),
        )
    for n, a in enumerate(
        x for x in acts if x["partner"] is not None and not x["deleted"]
    ):
        st = (
            "assigned"
            if a["status"] == "assigned_to_partner"
            else "completed"
            if a["status"] in APPROVED
            else "scheduled"
        )
        db.execute(
            """INSERT INTO partner_assignment (created_at, updated_at, id, assigning_staff_id, purpose, expected_activity_type, scheduled_date, status, partner_id, school_id, assignment_mode, catalogue_snapshot, override_reason, recommendation_reason, monitoring_staff_id, scheduled_activity_id, reassignment_sequence, resolution, resolution_note, outside_ssa)
 VALUES (now(), now(), %s, %s, 'made up', %s, %s, %s, %s, %s, 'specific_activity', '{}', '', '', %s, %s, 0, '', '', false)""",
            (
                f"numh{n:05d}",
                people[a["by"]][1],
                a["kind"],
                a["date"],
                st,
                partners[a["partner"]],
                a["school"]["id"],
                people[a["by"]][1],
                a["id"],
            ),
        )
    for n, (a, amount, st, paid, used, back) in enumerate(advances):
        db.execute(
            """INSERT INTO activity_schedule_cost_line (created_at, updated_at, id, cost_setting_key, label, unit_cost, quantity, amount, cost_setting_version, activity_id, currency, line_item_type, description, fiscal_year, month, planned_date, quarter, responsible_user, school_id, total_cost, week_start_date, week_end_date, vendor_paid)
 VALUES (now(), now(), %s, 'made_up', 'Made up', %s, 1, %s, 1, %s, 'UGX', 'transport', 'Made up', %s, %s, %s, %s, %s, %s, %s, %s, %s, false)""",
            (
                f"numl{n:05d}",
                amount,
                amount,
                a["id"],
                FY,
                a["date"].month,
                a["date"],
                "Q%d" % (((a["date"].month + 2) // 3) % 4 + 1),
                people[a["by"]][1],
                a["school"]["id"],
                amount,
                a["date"] - dt.timedelta(days=a["date"].weekday()),
                a["date"] + dt.timedelta(days=6 - a["date"].weekday()),
            ),
        )
        db.execute(
            "UPDATE activity SET est_cost_cents = %s WHERE id = %s", (amount, a["id"])
        )
        at = dt.datetime.combine(min(a["date"], TODAY), dt.time(9), dt.timezone.utc)
        db.execute(
            """INSERT INTO advance_request (created_at, updated_at, id, responsible_user_id, fy, quarter, month, week, planned_date, amount, status, advance_type, disbursed_amount, disbursed_at, disbursed_by_user_id, disburse_method, accounted_amount, returned_amount, activity_id, budget_line_id)
 VALUES (now(), now(), %s, %s, %s, %s, %s, 1, %s, %s, %s, 'advance', %s, %s, %s, %s, %s, %s, %s, %s)""",
            (
                f"numr{n:05d}",
                people[a["by"]][1],
                FY,
                "Q%d" % (((a["date"].month + 2) // 3) % 4 + 1),
                a["date"].month,
                dt.datetime.combine(a["date"], dt.time(10), dt.timezone.utc),
                amount,
                st,
                paid,
                at if paid else None,
                people["accountant"][1] if paid else None,
                "bank" if paid else None,
                used,
                back,
                a["id"],
                f"numl{n:05d}",
            ),
        )

    # Assessments: 200 schools this year, 160 of them last year too. Average
    # 5.0 then; 8.0 now at 60, 5.0 at 40, 4.0 at 60; 6.0 at the 40 new ones.
    ssa, questions = (
        [],
        [
            i
            for (i,) in db.execute(
                "SELECT DISTINCT intervention FROM activity_intervention_mapping WHERE intervention IS NOT NULL ORDER BY 1"
            )
        ],
    )
    assessed = core[:80] + client[:120]

    def judge(s, fy, score, on, status="confirmed"):
        r = {
            "id": f"nums{len(ssa):05d}",
            "school": s,
            "fy": fy,
            "score": score,
            "status": status,
            "on": on,
        }
        ssa.append(r)

    for n, s in enumerate(assessed[:160]):
        judge(s, LAST, 5.0, dt.date(2026, 3, 2))
        judge(s, FY, 8.0 if n < 60 else 5.0 if n < 100 else 4.0, dt.date(2026, 11, 3))
    for s in assessed[160:]:
        judge(s, FY, 6.0, dt.date(2026, 11, 4))
    for s in client[200:230]:  # last year only
        judge(s, LAST, 7.0, dt.date(2026, 3, 3))
    for s in client[230:242]:  # waiting to be confirmed
        judge(s, FY, 9.0, dt.date(2026, 11, 5), "pending")
    for i in ids[500:520] + ids[690:695]:  # deleted and closed schools
        judge({"id": i}, FY, 1.0, dt.date(2026, 11, 6))
    eight = "christlike_behaviour exposure_to_word_of_god financial_health leadership government_requirements learning_environment teaching_environment enrolment_and_fees".split()
    questions = [q for q in questions if q] if len(questions) == 8 else eight
    for r in ssa:
        db.execute(
            "INSERT INTO ssa_record (created_at, updated_at, id, date_of_ssa, fy, quarter, average_score, verification_status, collector_type, verified_at, uploaded_by, school_id, environment, source, return_reason) VALUES (now(), now(), %s, %s, %s, %s, %s, %s, 'staff', %s, 'audit', %s, 'production', 'manual_upload', '')",
            (
                r["id"],
                dt.datetime.combine(r["on"], dt.time(9), dt.timezone.utc),
                r["fy"],
                "Q1" if r["fy"] == FY else "Q2",
                r["score"],
                r["status"],
                dt.datetime.combine(r["on"], dt.time(15), dt.timezone.utc)
                if r["status"] == "confirmed"
                else None,
                r["school"]["id"],
            ),
        )
        for q in questions:
            db.execute(
                "INSERT INTO ssa_score (created_at, updated_at, id, intervention, score, ssa_record_id) VALUES (now(), now(), %s, %s, %s, %s)",
                (r["id"] + q[:14] + str(len(q)), q, r["score"], r["id"]),
            )
    this = {
        r["school"]["id"] for r in ssa if r["fy"] == FY and r["status"] == "confirmed"
    }
    db.execute(
        "UPDATE school SET current_fy_ssa_status = CASE WHEN id = ANY(%s) THEN 'done' ELSE 'not_done' END",
        (list(this),),
    )
    db.commit()

    # ── What must come out ──────────────────────────────────────────────────
    live = [a for a in acts if not a["deleted"] and a["fy"] == FY]
    plan = [a for a in live if a["date"] and a["status"] in PLANNED]
    part = lambda rows, kinds, partner=None: [
        a
        for a in rows
        if a["kind"] in kinds
        and (partner is None or (a["partner"] is not None) == partner)
    ]  # noqa: E731
    done, approved = (
        [a for a in plan if a["status"] in DONE],
        [a for a in plan if a["status"] in APPROVED],
    )
    unstarted_late = [
        a for a in plan if a["status"] in NOT_STARTED and a["date"] < TODAY
    ]
    at_schools = lambda rows: {a["school"]["id"] for a in rows if a["school"]}  # noqa: E731
    attending = lambda ok: {
        s["id"]
        for a, s, _, here, _, _, _ in came
        if here and a["kind"] in TRAININGS and a["status"] in ok
    }  # noqa: E731
    now = [
        r
        for r in ssa
        if r["fy"] == FY and r["status"] == "confirmed" and r["school"] in schools
    ]
    avg = lambda x: round(sum(x) / len(x), 4) if x else None  # noqa: E731

    def book(rows_of):
        """The same questions for any set of schools and people."""
        p, d, v = (rows_of(x) for x in (plan, done, approved))
        return {
            "activities planned": len(p),
            "activities done": len(d),
            "activities approved": len(v),
            "visits planned": len(part(p, VISITS)),
            "visits done": len(part(d, VISITS)),
            "visits approved": len(part(v, VISITS)),
            "staff visits planned": len(part(p, VISITS, False)),
            "partner visits planned": len(part(p, VISITS, True)),
            "staff visits done": len(part(d, VISITS, False)),
            "partner visits done": len(part(d, VISITS, True)),
            "staff visits approved": len(part(v, VISITS, False)),
            "partner visits approved": len(part(v, VISITS, True)),
            "schools with a visit planned": len(at_schools(part(p, VISITS))),
            "schools visited": len(at_schools(part(d, VISITS))),
            "schools visited, approved": len(at_schools(part(v, VISITS))),
            "trainings planned": len(part(p, TRAININGS)),
            "trainings done": len(part(d, TRAININGS)),
            "trainings approved": len(part(v, TRAININGS)),
            "meetings planned": len(part(p, MEETINGS)),
            "meetings done": len(part(d, MEETINGS)),
            "late, not started": len(rows_of(unstarted_late)),
        }

    out = {"country": book(lambda rows: rows)}
    for w in [*UNDER, *UNDER.values()]:
        out[w] = book(lambda rows, w=w: [a for a in rows if a["by"] == w])
    out["country"] |= {
        "schools": len(schools),
        "core schools": len(core),
        "client schools": len(client),
        "clusters": 20,
        "enrollment": sum(s["enrollment"] for s in schools),
        "schools trained": len(at_schools(part(done, TRAININGS)) | attending(DONE)),
        "schools trained, approved": len(
            at_schools(part(approved, TRAININGS)) | attending(APPROVED)
        ),
        "teacher attendances": sum(
            a.get("teachers") or 0 for a in part(done, TRAININGS)
        ),
        "teacher attendances, approved": sum(
            a.get("teachers") or 0 for a in part(approved, TRAININGS)
        ),
        "leader attendances": sum(a.get("leaders") or 0 for a in part(done, TRAININGS)),
        "leader attendances, approved": sum(
            a.get("leaders") or 0 for a in part(approved, TRAININGS)
        ),
        "handed to partners, undated": len(handed),
        "staff capacity": 5 * 560 + 2 * 280,
        "core visits required": 400,
        "client visits required": 400,
        "visits required": 800,
        "assessed this year": len(now),
        "average SSA": avg([r["score"] for r in now]),
        "average SSA core": avg(
            [r["score"] for r in now if r["school"]["type"] == "core"]
        ),
        "improved": 60,
        "unchanged": 40,
        "declined": 60,
        "no comparison": 40,
        "average change": round((60 * 3 + 40 * 0 - 60) / 160, 4),
        "asked": 10_000 * len(lines),
        "paid out": 1_000_000,
        "accounted": 480_000,
        "returned": 120_000,
        "open advances": 400_000,
        "cancelled asks": 10_000 * len(dead),
    }
    everyone = lambda ok: at_schools([a for a in plan if a["status"] in ok]) | {
        s["id"] for a, s, _, here, _, _, _ in came if here and a["status"] in ok
    }  # noqa: E731
    reached, cores = everyone(APPROVED), {s["id"] for s in core}
    of_core = lambda kinds: len(
        [a for a in part(plan, kinds) if a["school"] and a["school"]["id"] in cores]
    )  # noqa: E731
    out["country"] |= {
        "partner work approved": len([a for a in approved if a["partner"] is not None]),
        "schools reached, approved": len(reached),
        "learners of schools reached": sum(
            s["enrollment"] for s in schools if s["id"] in reached
        ),
        "schools never trained": len(schools) - out["country"]["schools trained"],
        "schools with planned work": len(at_schools(plan)),
        "schools with no planned work": len(schools) - len(at_schools(plan)),
        "core visits planned": of_core(VISITS),
        "core trainings planned": of_core(TRAININGS),
    }
    json.dump(out, open(sys.argv[2], "w"), indent=1)
    print(json.dumps(out["country"], indent=1))


main()
