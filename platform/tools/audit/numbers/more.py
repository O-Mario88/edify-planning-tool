#!/usr/bin/env python3
"""The rest of the made-up country: loans, projects, online learning, people,
targets and partner costs, with answers worked out from the lists kept here.

    python3 more.py postgresql://.../x_test expected.json

Run after dataset.py, on the same database; adds to the same expected.json.
Beside what counts stand records that must not: deleted, taken back,
cancelled, refused, waiting, last year's. Refuses a database whose name does
not end in _test.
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
db = psycopg.connect(DSN, autocommit=False)
db.execute("SET session_replication_role = replica")


def put(table, **row):
    """One row; the days it was made and changed are now unless given."""
    has = columns(table)
    for stamp in ("created_at", "updated_at"):
        if stamp in has and stamp not in row:
            row[stamp] = dt.datetime.now(dt.timezone.utc)
    names = ", ".join(f'"{k}"' for k in row)
    values = [
        json.dumps(v) if isinstance(v, (dict, list)) and k not in ARRAYS else v
        for k, v in row.items()
    ]
    db.execute(
        f"INSERT INTO {table} ({names}) VALUES ({', '.join(['%s'] * len(row))})", values
    )


ARRAYS = set()
_columns = {}


def columns(table):
    if table not in _columns:
        schema, _, name = table.rpartition(".")
        _columns[table] = {
            c
            for (c,) in db.execute(
                "SELECT column_name FROM information_schema.columns WHERE table_name = %s AND table_schema = %s",
                (name, schema or "public"),
            )
        }
    return _columns[table]


def one(sql, *args):
    return db.execute(sql, args).fetchone()


def back(days):
    return TODAY - dt.timedelta(days=days)


SCHOOLS = [
    {"id": i, "enrollment": n}
    for i, n in db.execute(
        "SELECT id, enrollment FROM school WHERE deleted_at IS NULL AND operational_status <> 'closed' ORDER BY school_id::int"
    )
]
PEOPLE = {
    e.split("@")[0]: {"staff": p, "user": u}
    for e, p, u in db.execute(
        'SELECT u.email, sp.id, u.id FROM "user" u LEFT JOIN staff_profile sp ON sp.user_id = u.id'
    )
}


def loans():
    """Three lenders and their loans. A lender with none, and one that left."""
    for t in """bt_repayment_allocation bt_repayment_transaction bt_loan_repayment_installment bt_loan_disbursement_reversal bt_loan_disbursement
 bt_loan_purpose_allocation bt_funding_facility_allocation bt_loan_verification_requirement bt_enrolment_snapshot bt_mfi_loan
 bt_funding_facility_tranche_reversal bt_funding_facility_tranche bt_funding_facility""".split():
        db.execute(f"DELETE FROM {t}")
    demo = one("SELECT id FROM bt_mfi_organization WHERE code = 'DEMO-MFI'")[0]
    for i, name, active in (
        ("numlender2", "Second Lender", True),
        ("numlender3", "Third Lender", True),
        ("numlender4", "Lender Who Left", False),
    ):
        put(
            "bt_mfi_organization",
            id=i,
            code=i.upper(),
            name=name,
            contact_name="",
            contact_email="",
            contact_phone="",
            active=active,
            data_sharing_agreement_active=True,
            country_code="UG",
            source="manual",
            environment="production",
        )
    lenders = [demo, "numlender2"]
    purposes = dict(db.execute("SELECT code, id FROM bt_loan_purpose").fetchall())
    kinds = [
        "CLASSROOM_CONSTRUCTION",
        "SCHOOL_BUS",
        "EDTECH_COMPUTER_LAB",
        "WORKING_CAPITAL",
    ]
    person = PEOPLE["mfi-admin"]["user"]
    checker = PEOPLE["ia"]["user"]
    # Edify's money, at the first lender: 60 million arrived in two parts, 10
    # million is on its way and 5 million was taken back.
    put(
        "bt_funding_facility",
        id="numfacility",
        external_reference="NUM-F",
        name="Money from Edify",
        country_code="UG",
        currency="UGX",
        commitment_amount=200_000_000,
        revolving=True,
        starts_on=back(400),
        status="active",
        agreement_reference="NUM",
        created_by=person,
        approved_by=person,
        approved_at=dt.datetime.now(dt.timezone.utc),
        mfi_id=demo,
        facility_type="revolving",
        funding_source="Edify",
        geographic_restrictions=[],
        interest_structure={},
        permitted_purpose_codes=[],
        reporting_conditions=[],
        school_eligibility_restrictions=[],
    )
    for i, amount, state in (
        ("numtr1", 40_000_000, "confirmed"),
        ("numtr2", 20_000_000, "confirmed"),
        ("numtr3", 10_000_000, "awaiting_lender"),
        ("numtr4", 5_000_000, "confirmed"),
    ):
        put(
            "bt_funding_facility_tranche",
            id=i,
            external_reference=i,
            idempotency_key=i,
            amount=amount,
            received_on=back(300),
            value_date=back(300),
            evidence_reference="",
            confirmed_by=person,
            confirmed_at=dt.datetime.now(dt.timezone.utc),
            facility_id="numfacility",
            currency="UGX",
            exchange_rate=1,
            payment_reference=i,
            reconciliation_status=state,
            source_account="",
        )
    put(
        "bt_funding_facility_tranche_reversal",
        id="numtrr4",
        idempotency_key="numtrr4",
        reason="Sent twice",
        reversed_by=person,
        reversed_at=dt.datetime.now(dt.timezone.utc),
        tranche_id="numtr4",
    )
    # (status, how many, gone). The gone ones must count nowhere.
    shape = (
        ["active"] * 24
        + ["repaid"] * 6
        + ["defaulted"] * 3
        + ["processing"] * 4
        + ["canceled"] * 2
        + ["taken back"]
        + ["deleted"] * 2
    )
    made = []
    for n, state in enumerate(shape):
        school = (
            SCHOOLS[(n * 11) % len(SCHOOLS)] if n != 5 else SCHOOLS[44]
        )  # Loan 5 is the second of loan 4's school.
        amount = 600_000 * (n % 9 + 2) + 60_000 * n
        x = {
            "n": n,
            "id": f"numloan{n:02d}",
            "state": state,
            "school": school,
            "amount": amount,
            "lender": lenders[n % 3 == 2],
            "edify": n % 6 == 0 and n < 24,
            "purpose": kinds[n % 4],
            "paid on": back({"repaid": 260, "defaulted": 330}.get(state, 25 + 9 * n)),
            "checked": n % 2 == 0,
        }
        kept = {"taken back": "processing", "deleted": "active"}.get(state, state)
        out = state not in ("processing", "canceled")
        put(
            "bt_case",
            id=f"numcase{n:02d}",
            status="loan",
            opened_fy=FY,
            triage_decision="",
            triage_reason="",
            closure_reason="",
            school_id=school["id"],
            source="manual",
            environment="production",
        )
        put(
            "bt_mfi_loan",
            id=x["id"],
            external_loan_reference=f"NUM-{n:02d}",
            assigned_officer_reference="",
            approved_amount=amount,
            disbursed_amount=amount if out else None,
            currency="UGX",
            disbursement_date=x["paid on"] if out else None,
            disbursement_confirmed_at=x["paid on"] if out else None,
            repayment_frequency="monthly",
            status=kept,
            registered_by=person,
            purpose_id=purposes[x["purpose"]],
            school_id=school["id"],
            mfi_id=x["lender"],
            case_id=f"numcase{n:02d}",
            ia_return_reason="",
            ia_validation_status="verified" if x["checked"] else "pending",
            impact_status="",
            salesforce_confirmation_note="",
            salesforce_return_note="",
            salesforce_return_reason="",
            salesforce_status="pending",
            default_reason="Closed" if state == "defaulted" else "",
            default_classified_at=back(30) if state == "defaulted" else None,
            facility_id="numfacility" if x["edify"] else None,
            deleted_at=back(3) if state == "deleted" else None,
            source="manual",
            environment="production",
        )
        put(
            "bt_loan_purpose_allocation",
            id=f"numuse{n:02d}",
            planned_amount=amount,
            intended_output="",
            status="planned",
            recorded_by=person,
            verification_note="",
            loan_id=x["id"],
            purpose_id=purposes[x["purpose"]],
        )
        x["asked"], x["paid"] = [], []
        made.append(x)
        if not out:
            continue
        if x["edify"]:
            put(
                "bt_funding_facility_allocation",
                id=f"numfa{n:02d}",
                amount=amount,
                status="committed",
                idempotency_key=f"numfa{n:02d}",
                reserved_by=person,
                reserved_at=x["paid on"],
                release_reason="",
                facility_id="numfacility",
                loan_id=x["id"],
                capital_source="original",
            )
        put(
            "bt_loan_disbursement",
            id=f"numout{n:02d}",
            sequence=1,
            external_reference=f"OUT-{n:02d}",
            idempotency_key=f"numout{n:02d}",
            amount=amount,
            disbursed_on=x["paid on"],
            value_date=x["paid on"],
            bank_reference="",
            confirmed_by=person,
            confirmed_at=x["paid on"],
            allocation_id=f"numfa{n:02d}" if x["edify"] else None,
            loan_id=x["id"],
            capital_source="original" if x["edify"] else "lender_own",
        )
        if state == "taken back":
            put(
                "bt_loan_disbursement_reversal",
                id=f"numoutr{n:02d}",
                idempotency_key=f"numoutr{n:02d}",
                reason="Wrong school",
                reversed_by=person,
                reversed_at=back(1),
                disbursement_id=f"numout{n:02d}",
            )
            continue
        # Six monthly payments of a sixth of the loan and 3% of it. An older
        # plan (version 1) was replaced and asks for nothing.
        principal, interest = amount // 6, amount * 3 // 100
        put(
            "bt_loan_repayment_installment",
            id=f"numold{n:02d}",
            schedule_version=1,
            installment_number=1,
            due_date=x["paid on"] + dt.timedelta(days=10),
            principal_due=amount,
            interest_due=0,
            fee_due=0,
            created_by=person,
            loan_id=x["id"],
        )
        fallen = [
            k for k in range(1, 7) if x["paid on"] + dt.timedelta(days=30 * k) <= TODAY
        ]
        behind = {"repaid": 0, "defaulted": 3}.get(state, [0, 0, 1, 0, 2][n % 5])
        for k in range(1, 7):
            due = x["paid on"] + dt.timedelta(days=30 * k)
            put(
                "bt_loan_repayment_installment",
                id=f"numin{n:02d}{k}",
                schedule_version=2,
                installment_number=k,
                due_date=due,
                principal_due=principal,
                interest_due=interest,
                fee_due=0,
                created_by=person,
                loan_id=x["id"],
            )
            got = 0
            if k <= len(fallen) - behind:
                got = principal + interest
            elif k == len(fallen) - behind + 1 and behind and n % 2:
                got = interest + principal // 2  # A part of the payment came.
            on = min(due + dt.timedelta(days=5 if n % 4 == 0 else 0), TODAY)
            x["asked"].append(
                {
                    "due": due,
                    "sum": principal + interest,
                    "got": got,
                    "principal": max(0, got - interest),
                    "on": on,
                }
            )
            if not got:
                continue
            t = f"numpay{n:02d}{k}"
            put(
                "bt_repayment_transaction",
                id=t,
                kind="payment",
                external_reference=t,
                idempotency_key=t,
                amount=got,
                received_on=on,
                value_date=on,
                evidence_reference="",
                posted_by=person,
                posted_at=on,
                reason="",
                loan_id=x["id"],
            )
            put(
                "bt_repayment_allocation",
                id=t + "i",
                component="interest",
                amount=interest,
                installment_id=f"numin{n:02d}{k}",
                transaction_id=t,
            )
            put(
                "bt_repayment_allocation",
                id=t + "p",
                component="principal",
                amount=got - interest,
                installment_id=f"numin{n:02d}{k}",
                transaction_id=t,
            )
        if n == 3:  # A payment written down and taken back: nothing came.
            for i, kind, of in (
                ("numpayx", "payment", None),
                ("numpayy", "reversal", "numpayx"),
            ):
                put(
                    "bt_repayment_transaction",
                    id=i,
                    kind=kind,
                    external_reference=i,
                    idempotency_key=i,
                    amount=principal,
                    received_on=back(2),
                    value_date=back(2),
                    evidence_reference="",
                    posted_by=person,
                    posted_at=back(2),
                    reason="Wrong loan" if of else "",
                    loan_id=x["id"],
                    reversal_of_id=of,
                )
                put(
                    "bt_repayment_allocation",
                    id=i + "p",
                    component="principal",
                    amount=principal,
                    installment_id=f"numin{n:02d}6",
                    transaction_id=i,
                )
        put(
            "bt_enrolment_snapshot",
            id=f"numen{n:02d}",
            kind="baseline",
            as_of_date=x["paid on"],
            learner_count=100 + n,
            cohort_definition="",
            evidence_reference="",
            status="verified" if x["checked"] else "reported",
            reported_by=person,
            verified_by=checker if x["checked"] else None,
            verified_at=x["paid on"] if x["checked"] else None,
            loan_id=x["id"],
        )
        put(
            "bt_loan_verification_requirement",
            id=f"numver{n:02d}",
            due_date=x["paid on"] + dt.timedelta(days=60),
            status="verified" if n % 3 == 0 else "pending",
            loan_id=x["id"],
        )

    def sums(of):
        live = [x for x in of if x["state"] in ("active", "repaid", "defaulted")]
        asked = [(x, i) for x in live for i in x["asked"]]
        fallen = [i for _, i in asked if i["due"] <= TODAY]
        overdue = {}
        for x, i in asked:
            if i["due"] < TODAY and i["got"] < i["sum"]:
                overdue[x["id"]] = overdue.get(x["id"], 0) + i["sum"] - i["got"]
        paid = sum(i["principal"] for _, i in asked)
        this_year = [x for x in live if x["paid on"] >= YEAR[0]]
        return {
            "loans": len(live),
            "active": sum(x["state"] == "active" for x in live),
            "schools": len({x["school"]["id"] for x in live}),
            "paid out": sum(x["amount"] for x in live),
            "left": sum(x["amount"] for x in live) - paid,
            "principal back": paid,
            "due": sum(i["sum"] for i in fallen),
            "collected": sum(i["got"] for i in fallen),
            "received": sum(i["got"] for _, i in asked),
            "late": len(overdue),
            "overdue": sum(overdue.values()),
            "defaulted": sum(x["state"] == "defaulted" for x in live),
            "repaid": sum(x["state"] == "repaid" for x in live),
            "processing": sum(x["state"] in ("processing", "taken back") for x in of),
            "not cancelled": sum(x["state"] not in ("canceled", "deleted") for x in of),
            "schools with a loan": len(
                {
                    x["school"]["id"]
                    for x in of
                    if x["state"] not in ("canceled", "deleted")
                }
            ),
            "edtech": sum(x["purpose"].startswith("EDTECH") for x in live),
            "use due": sum(x["paid on"] + dt.timedelta(days=60) <= TODAY for x in live),
            "use seen": sum(
                x["paid on"] + dt.timedelta(days=60) <= TODAY and x["n"] % 3 == 0
                for x in live
            ),
            "this year": {
                "loans": len(this_year),
                "paid out": sum(x["amount"] for x in this_year),
                "schools": len({x["school"]["id"] for x in this_year}),
                "edtech": sum(x["purpose"].startswith("EDTECH") for x in this_year),
            },
            "from edify": sum(x["amount"] for x in live if x["edify"]),
            "own money": sum(x["amount"] for x in live if not x["edify"]),
            "by month": {
                str(m): sum(x["amount"] for x in this_year if x["paid on"].month == m)
                for m in (10, 11, 12)
            },
        }

    out = sums(made)
    out["lenders"] = {
        name: sums([x for x in made if x["lender"] == i])
        for name, i in (
            ("Demo Lending Partner", demo),
            ("Second Lender", "numlender2"),
            ("Third Lender", "numlender3"),
        )
    }
    # A revolving fund lends again what the schools paid back of it.
    again = sum(
        i["principal"]
        for x in made
        if x["edify"] and x["state"] != "deleted"
        for i in x["asked"]
    )
    first = out["lenders"]["Demo Lending Partner"]
    first["received from edify"] = 60_000_000
    first["left to lend"] = 60_000_000 - first["from edify"] + again
    return out


def region():
    """One region with Uganda in it, and the people who work for it."""
    import uuid

    place, by = str(uuid.uuid4()), PEOPLE["admin"]["user"]
    uganda = one("SELECT id FROM country_registry.country WHERE code = 'UG'")[0]
    put(
        "org_structure.region",
        id=place,
        name="Number Region",
        code="NUM-1",
        active=True,
        created_by=by,
    )
    put(
        "org_structure.region_country",
        region_id=place,
        country_id=uganda,
        starts_on=dt.date(2025, 10, 1),
        added_by=by,
        added_at=back(400),
    )
    for key, who in (
        ("rvp", "rvp"),
        ("hr_director", "hr"),
        ("associate_country_director", "associate-cd"),
        ("regional_program_lead", "regional-lead"),
        ("business_transformation_officer", "business-transformation"),
        ("country_director", "cd"),
        ("regional_edtech_lead", "edtech-lead"),
        ("online_training_coordinator", "online-training"),
    ):
        i = str(uuid.uuid4())
        put(
            "org_structure.appointment",
            id=i,
            position_key=key,
            user_id=PEOPLE[who]["user"],
            region_id=place,
            kind="substantive",
            starts_on=dt.date(2025, 10, 1),
            created_by=by,
        )
        if key in ("country_director", "associate_country_director"):
            put(
                "org_structure.appointment_country", appointment_id=i, country_id=uganda
            )
    return {"region": place, "uganda": str(uganda)}


CCEO, LEAD = [f"cceo{i}" for i in range(1, 6)], ["pl1", "pl2"]
UNDER = {"cceo1": "pl1", "cceo2": "pl1", "cceo3": "pl1", "cceo4": "pl2", "cceo5": "pl2"}
APPROVED = ("ia_verified", "accountant_confirmed", "closed")


def month_starts():
    return [dt.date(2026 + (m > 12), (m - 1) % 12 + 1, 1) for m in range(10, 22)]


def month_ends(start):
    return (start.replace(day=28) + dt.timedelta(days=4)).replace(day=1) - dt.timedelta(
        days=1
    )


def shared(total, parts):
    """A whole number in parts as even as they go, the larger ones first."""
    return [total // parts + (i < total % parts) for i in range(parts)]


def work():
    """The made-up activities, as records: nothing of them is counted here."""
    names = (
        "id type status school staff partner deleted planned item on enrollment".split()
    )
    rows = db.execute("""SELECT a.id, a.activity_type, a.status, a.school_id, a.responsible_staff_id, a.assigned_partner_id, a.deleted_at IS NOT NULL, a.planned_date::date, c.stable_code,
 a.actual_delivery_date::date, s.enrollment FROM activity a LEFT JOIN activity_catalogue_item c ON c.id = a.catalogue_item_id LEFT JOIN school s ON s.id = a.school_id ORDER BY a.id""")
    return [dict(zip(names, r)) for r in rows]


def targets():
    """Country, team and staff targets: two milestones that count, a draft and
    last year's that do not, the country report's targets, and the months a
    person was given."""
    for t in "hr_milestone_progress_credit hr_milestone_period_target hr_milestone_allocation country_report_target monthly_personal_target target_ledger_dirty target_achievement_ledger".split():
        db.execute(f"DELETE FROM {t}")
    ia, metric = (
        PEOPLE["ia"]["user"],
        one("SELECT id FROM hr_milestone_metric_definition ORDER BY id")[0],
    )
    items = dict(
        db.execute(
            "SELECT stable_code, id FROM activity_catalogue_item WHERE stable_code IS NOT NULL"
        ).fetchall()
    )
    acts, starts = work(), month_starts()
    held = {v["staff"]: k for k, v in PEOPLE.items() if v["staff"]} | {
        v["user"]: k for k, v in PEOPLE.items()
    }

    def priority(i, fy, status, country):
        cycle = one(
            "SELECT id FROM hr_strategic_priority_cycle WHERE financial_year = %s", fy
        )
        if cycle:
            db.execute(
                "UPDATE hr_strategic_priority_cycle SET status = 'published' WHERE id = %s",
                (cycle[0],),
            )
        else:
            cycle = (i + "c",)
            put(
                "hr_strategic_priority_cycle",
                id=cycle[0],
                financial_year=fy,
                title="Number priorities",
                scope_type="country",
                country_id=country,
                status="published",
                version=1,
            )
        put(
            "hr_strategic_priority",
            id=i,
            fy=fy,
            level="country",
            country_id=country,
            title="Number Priority " + fy,
            strategic_purpose="",
            weight_min=0,
            weight_max=100,
            is_mandatory=True,
            status=status,
            sequence=1,
            code="NUM",
            source_document="",
            source_reference="",
            source_title="",
            version=1,
            cycle_id=cycle[0],
        )

    def milestone(i, owner, code, title, target, unit, live, order, weight, **more):
        put(
            "hr_priority_milestone",
            id=i,
            code=code,
            title=title,
            source_text=title,
            description="",
            milestone_type="output",
            measurement_type="count",
            progress_source="ACTIVITY",
            target_value=target,
            target_unit=unit,
            target_source_text="",
            denominator_definition="",
            quality_gate="",
            role_applicability=[],
            country_applicability=[],
            project_applicability=[],
            activity_catalogue_rules=[],
            requires_definition=False,
            definition_status="approved" if live else "defined",
            weight=weight,
            active=live,
            version=1,
            source_order=order,
            metric_definition_id=metric,
            priority_id=owner,
            allocation_method="",
            cap_at_100=False,
            confirmation_note="",
            needs_confirmation=False,
            responsible_role="",
            **more,
        )

    priority("numpr", FY, "published", "Uganda")
    priority("numprlast", LAST, "published", "Uganda")
    kinds = {
        "nummv": (
            "Follow-up visits",
            400,
            "visits",
            ["CLIENT_SCHOOL_FOLLOWUP_VISIT", "CORE_SCHOOL_FOLLOWUP_VISIT"],
            "ACTIVITIES_DELIVERED",
            "NUM_VISITS",
            60,
        ),
        "nummt": (
            "Schools trained in literacy",
            60,
            "schools",
            ["LITERACY_NUMERACY_PROJECT"],
            "UNIQUE_SCHOOLS_TRAINED",
            "LITERACY_TRAINING",
            40,
        ),
    }
    out = {"milestones": {}, "people": {k: {} for k in CCEO + LEAD}}
    for order, (i, (title, target, unit, codes, basis, code, weight)) in enumerate(
        kinds.items()
    ):
        milestone(i, "numpr", code, title, target, unit, True, order + 1, weight)
        rules = {}
        for c in codes:
            rules[c] = f"{i}r{len(rules)}"
            put(
                "hr_milestone_activity_rule",
                id=rules[c],
                counting_basis=basis,
                required_delivery_method="",
                required_executor_type="",
                school_type="",
                school_level="",
                target_intervention="",
                minimum_completion_state="ia_verified",
                weight=1,
                active=True,
                catalogue_item_id=items[c],
                milestone_id=i,
            )
        # A fifth of the target to each CCEO, through their Program Lead's team.
        for lead in LEAD:
            team = [c for c in CCEO if UNDER[c] == lead]
            share = target // 5 * len(team)
            put(
                "hr_milestone_allocation",
                id=f"{i}{lead}",
                allocated_to_type="team",
                team_id=PEOPLE[lead]["staff"],
                allocated_target=share,
                weight=weight,
                allocation_reason="",
                allocated_by=ia,
                approved_by=ia,
                effective_date=starts[0],
                status="approved",
                version=1,
                milestone_id=i,
                quarter_distribution={},
                quarter_status="approved",
                component_split={},
            )
            for c in team:
                put(
                    "hr_milestone_allocation",
                    id=f"{i}{c}",
                    allocated_to_type="employee",
                    employee_id=PEOPLE[c]["staff"],
                    allocated_target=target // 5,
                    weight=weight,
                    allocation_reason="",
                    allocated_by=PEOPLE[lead]["user"],
                    approved_by=ia,
                    effective_date=starts[0],
                    status="approved",
                    version=1,
                    milestone_id=i,
                    parent_id=f"{i}{lead}",
                    quarter_distribution={},
                    quarter_status="approved",
                    component_split={},
                )
            for who, whole in [(lead, share)] + [(c, target // 5) for c in team]:
                for start, part in zip(starts, shared(whole, 12)):
                    put(
                        "hr_milestone_period_target",
                        id=f"{i}{who}{start:%m}",
                        scope="team" if who == lead else "employee",
                        country_id="Uganda",
                        team_id=PEOPLE[who]["staff"] if who == lead else None,
                        employee_id=None if who == lead else PEOPLE[who]["staff"],
                        period_type="month",
                        period_start=start,
                        period_end=month_ends(start),
                        planned_value=part,
                        actual_value=0,
                        actual_source="",
                        achievement_percentage=0,
                        status="planned",
                        allocation_id=f"{i}{who}",
                        milestone_id=i,
                    )
        # A share refused, and one that waits, give nobody a target.
        put(
            "hr_milestone_allocation",
            id=f"{i}no",
            allocated_to_type="employee",
            employee_id=PEOPLE["cceo1"]["staff"],
            allocated_target=777,
            weight=weight,
            allocation_reason="",
            allocated_by=ia,
            effective_date=starts[0],
            status="rejected",
            version=1,
            milestone_id=i,
            quarter_distribution={},
            quarter_status="",
            component_split={},
        )
        mine = [
            a
            for a in acts
            if a["item"] in codes
            and a["planned"]
            and YEAR[0] <= a["planned"] <= YEAR[1]
        ]
        approved = [a for a in mine if a["status"] in APPROVED]
        for n, a in enumerate(approved):
            put(
                "hr_milestone_progress_credit",
                id=f"{i}k{a['id'][4:]}",
                credited_value=1,
                source_snapshot={},
                credited_at=dt.datetime.now(dt.timezone.utc),
                activity_id=a["id"],
                rule_id=rules[a["item"]],
                reversed_reason="Checked again" if n == 0 else "",
                reversed_at=dt.datetime.now(dt.timezone.utc) if n == 0 else None,
            )
        counts = [a for a in approved[1:] if not a["deleted"]]
        what = (
            (lambda x: len({a["school"] for a in x}))
            if basis.startswith("UNIQUE")
            else len
        )
        own = lambda who: [
            a for a in counts if a["partner"] is None and held.get(a["staff"]) in who
        ]  # noqa: E731
        out["milestones"][title] = {"target": target, "verified": what(counts)}
        # Each month's own row keeps what was verified in it, as the app stores it.
        for who in CCEO + LEAD:
            team = (
                [who] if who in CCEO else [who] + [c for c in CCEO if UNDER[c] == who]
            )
            for start in starts:
                got = what(
                    [a for a in own(team) if start <= a["planned"] <= month_ends(start)]
                )
                db.execute(
                    "UPDATE hr_milestone_period_target SET actual_value = %s, achievement_percentage = CASE WHEN planned_value > 0 THEN round(%s * 100.0 / planned_value, 2) ELSE 0 END WHERE id = %s",
                    (got, got, f"{i}{who}{start:%m}"),
                )
        for who in CCEO + LEAD:
            team = (
                [who] if who in CCEO else [who] + [c for c in CCEO if UNDER[c] == who]
            )
            goal = target // 5 * (1 if who in CCEO else len(team) - 1)
            got = what(own(team))
            out["people"][who][title] = {
                "target": goal,
                "verified": got,
                "share": round(got * 100 / goal, 2),
            }
    for x in [*out["people"].values()]:
        x["overall"] = round(
            (
                x["Follow-up visits"]["share"] * 60
                + x["Schools trained in literacy"]["share"] * 40
            )
            / 100,
            2,
        )
    visits, literacy = (
        out["milestones"]["Follow-up visits"],
        out["milestones"]["Schools trained in literacy"],
    )
    out["overall"] = round(
        (
            round(visits["verified"] * 100 / 400, 2) * 60
            + round(literacy["verified"] * 100 / 60, 2) * 40
        )
        / 100,
        2,
    )
    milestone(
        "nummd", "numpr", "NUM_DRAFT", "Not agreed yet", 999, "schools", False, 9, 0
    )
    milestone(
        "nummy", "numprlast", "NUM_LAST", "Last year's", 888, "schools", True, 9, 100
    )
    # The country report's own targets: one with months, one without, one of last year.
    for fy, key, annual, months in (
        (FY, "client_visit_staff", 240, [30, 30, 40] + [20] * 4 + [12] * 5),
        (FY, "loans", 60, None),
        (FY, "literacy_numeracy", 90, None),
        (LAST, "ssa_client", 999, None),
    ):
        put(
            "country_report_target",
            id=f"num{fy}{key}"[:30],
            fy=fy,
            key=key,
            annual_target=annual,
            monthly_targets={str(m + 1): v for m, v in enumerate(months)}
            if months
            else None,
            set_by_user_id=ia,
            set_by_role="ImpactAssessment",
        )
    out["report"] = {
        "client_visit_staff": 240,
        "loans": 60,
        "literacy_numeracy": 90,
        "client_visit_staff to December": 100,
    }
    # The months each CCEO was given: 5 visits and 1 meeting a month.
    areas = dict(db.execute("SELECT key, id FROM target_area").fetchall())
    for c in CCEO:
        for m in range(1, 13):
            for key, goal in (("school_visits", 5), ("cluster_meetings", 1)):
                put(
                    "monthly_personal_target",
                    id=f"num{c}{key[:8]}{m}",
                    user_id=PEOPLE[c]["user"],
                    fy=FY,
                    month_of_fy=m,
                    target=goal,
                    area_id=areas[key],
                )
        put(
            "target_ledger_dirty",
            owner_id=PEOPLE[c]["user"],
            fy=FY,
            marked_at=dt.datetime.now(dt.timezone.utc),
        )
    months = {}
    for c in CCEO:
        mine = [
            a
            for a in acts
            if held.get(a["staff"]) == c
            and a["partner"] is None
            and not a["deleted"]
            and a["status"] in APPROVED
            and a["planned"]
            and YEAR[0] <= a["planned"] <= YEAR[1]
        ]
        months[c] = {
            "visits": len(
                [
                    a
                    for a in mine
                    if "visit" in a["type"] or a["type"] == "in_school_support"
                ]
            ),
            "meetings": len(
                [a for a in mine if a["type"].startswith("cluster_meeting")]
            ),
        }
    out["months"] = months
    return out


def placed(day):
    """Where a cost line says its money falls: the month, quarter and week."""
    monday = day - dt.timedelta(days=day.weekday())
    return {
        "month": day.month,
        "quarter": f"Q{(day.month - 10) % 12 // 3 + 1}",
        "week_start_date": monday,
        "week_end_date": monday + dt.timedelta(days=6),
    }


def projects():
    """Two special projects: the schools enrolled in them, the made-up work
    already standing at those schools tied to them, places given to staff, and
    the EdTech given to schools. A third project is deleted."""
    acts = [
        a
        for a in work()
        if a["school"] and a["planned"] and YEAR[0] <= a["planned"] <= YEAR[1]
    ]
    lit = [a for a in acts if a["item"] == "LITERACY_NUMERACY_PROJECT"]
    visits = [a for a in acts if a["item"] == "CLIENT_SCHOOL_FOLLOWUP_VISIT"][:60]
    # And work that costs nothing any more: called off, or deleted.
    off = [
        a
        for a in acts
        if a["deleted"] or a["status"] in ("cancelled", "deferred", "rejected")
    ]
    for a in off:
        if not one(
            "SELECT 1 FROM activity_schedule_cost_line WHERE activity_id = %s", a["id"]
        ):
            put(
                "activity_schedule_cost_line",
                id=f"numoff{a['id'][4:]}",
                cost_setting_key="day",
                label="Transport",
                unit_cost=10_000,
                quantity=1,
                amount=10_000,
                total_cost=10_000,
                cost_setting_version=1,
                activity_id=a["id"],
                currency="UGX",
                line_item_type="transport",
                fiscal_year=FY,
                planned_date=a["planned"],
                school_id=a["school"],
                vendor_paid=False,
                **placed(a["planned"]),
            )
    visits += off
    ids = dict(
        db.execute("SELECT code, id FROM project WHERE deleted_at IS NULL").fetchall()
    )
    who, by = PEOPLE["coordinator"], PEOPLE["ia"]["user"]
    out = {}
    enrol = lambda i, p, school, n: put(
        "project_school_assignment",
        id=i,
        project_id=p,
        school_id=school,
        assigned_by=by,
        notes="",
        participation_type="",
        project_type="",
        start_date=back(80),
        support_area="",
        assignment_reason="",  # noqa: E731
        baseline_band="",
        exception_approved_by="",
        exception_reason="",
        exception_status="",
        impact_classification="",
        mapping_version=0,
        assigned_staff_id=who["staff"] if n % 2 else None,
    )
    for code, name, mine in (("SP-ECC", "ECC", lit), ("SP-DIP", "DIP", visits)):
        p = ids[code]
        seen = list(dict.fromkeys(a["school"] for a in mine))
        idle = [s["id"] for s in SCHOOLS if s["id"] not in seen][:10]
        for n, school in enumerate(seen + idle):
            enrol(f"nume{code[3:]}{n}", p, school, n)
        db.execute(
            "UPDATE activity SET project_id = %s WHERE id = ANY(%s)",
            (p, [a["id"] for a in mine]),
        )
        live = [
            a
            for a in mine
            if not a["deleted"]
            and a["status"] not in ("cancelled", "deferred", "rejected")
        ]
        done = [
            a
            for a in live
            if a["status"] in APPROVED
            or a["status"]
            in (
                "completed",
                "evidence_uploaded",
                "salesforce_id_required",
                "submitted_to_pl",
                "submitted_to_ia",
                "awaiting_ia_verification",
                "evidence_accepted",
            )
        ]
        open_ = {s["id"] for s in SCHOOLS}
        cost = lambda of: one(
            "SELECT COALESCE(sum(amount), 0)::int FROM activity_schedule_cost_line WHERE activity_id = ANY(%s)",
            [a["id"] for a in of],
        )[0]  # noqa: E731
        out[name] = {
            "planned cost": cost(live),
            "schools": len(seen) + 10,
            "open schools": len((set(seen) | set(idle)) & open_),
            "live": len(live),
            "done": len(done),
            "approved": len([a for a in live if a["status"] in APPROVED]),
            "schools planned": len({a["school"] for a in live}),
            "schools delivered": len({a["school"] for a in done}),
            "partner": len([a for a in live if a["partner"]]),
        }
        put(
            "project_staff_capacity",
            id=f"numcap{code[3:]}",
            max_schools=80,
            set_by=by,
            set_by_role="ImpactAssessment",
            project_id=p,
            staff_id=who["staff"],
        )
        put(
            "project_staff_assignment",
            id=f"numstaff{code[3:]}",
            fy=FY,
            responsibility="",
            assigned_by=by,
            notes="",
            is_active=True,
            project_id=p,
            staff_id=who["staff"],
            assigned_by_role="",
        )
    put(
        "project",
        id="numgone",
        name="Deleted project",
        code="NUM-GONE",
        category="pilot",
        environment="production",
        source="manual",
        target_interventions=[],
        status="active",
        school_focus="",
        deleted_at=dt.datetime.now(dt.timezone.utc),
    )
    for n in range(7):
        enrol(f"numegone{n}", "numgone", SCHOOLS[n + 50]["id"], n)
    # EdTech given to schools: 8 confirmed (one last year), 2 waiting, 1
    # returned, 1 deleted. Checks: the latest confirmed one speaks.
    given = []
    for n in range(12):
        state = "confirmed" if n < 8 or n == 11 else "pending" if n < 10 else "returned"
        x = {
            "n": n,
            "school": SCHOOLS[60 + n // 2 if n < 4 else 60 + n],
            "units": 5 + n,
            "state": state,
            "gone": n == 11,
            "kind": ("tablet", "laptop", "projector")[n % 3],
            "fy": LAST if n == 7 else FY,
            "teachers": 2 + n % 3,
            "learners": 40 + n,
            "works": None,
        }
        put(
            "impact_edtech_deployment",
            id=f"numdep{n}",
            source="manual",
            environment="production",
            country="Uganda",
            fy=x["fy"],
            evidence_reference="",
            notes="",
            recorded_by_user_id=by,
            verification_status=state,
            return_reason="",
            asset_type=x["kind"],
            quantity=x["units"],
            deployed_on=back(400 if n == 7 else 70 - n),
            funding="project",
            teachers_trained=x["teachers"],
            learners_with_access=x["learners"],
            project_id=ids["SP-EDTECH"],
            school_id=x["school"]["id"],
            deleted_at=dt.datetime.now(dt.timezone.utc) if x["gone"] else None,
            verified_by_user_id=by if state == "confirmed" else None,
            verified_at=dt.datetime.now(dt.timezone.utc)
            if state == "confirmed"
            else None,
        )
        for k, (days, units, checked) in enumerate(
            (
                (40, x["units"], "confirmed"),
                (10, x["units"] - 2, "confirmed"),
                (2, 0, "pending"),
            )
        ):
            if n < 5:
                put(
                    "impact_edtech_check",
                    id=f"numchk{n}{k}",
                    source="manual",
                    environment="production",
                    country="Uganda",
                    fy=FY,
                    evidence_reference="",
                    notes="",
                    recorded_by_user_id=by,
                    verification_status=checked,
                    return_reason="",
                    checked_on=back(days),
                    units_functional=units,
                    teachers_using=1,
                    learners_using=30,
                    issues="",
                    school_id=x["school"]["id"],
                    deployment_id=f"numdep{n}",
                )
                x["works"] = x["units"] - 2
        given.append(x)
    live = [x for x in given if x["state"] == "confirmed" and not x["gone"]]
    year = [x for x in live if x["fy"] == FY]
    count = lambda of: {
        "deployments": len(of),
        "schools": len({x["school"]["id"] for x in of}),
        "units": sum(x["units"] for x in of),
        "teachers": sum(x["teachers"] for x in of),
        "learners": sum(x["learners"] for x in of),  # noqa: E731
        "checked": len([x for x in of if x["works"] is not None]),
        "working": sum(x["works"] or 0 for x in of),
        "checked units": sum(x["units"] for x in of if x["works"] is not None),
    }
    out["edtech"] = {
        "all": count(live),
        "year": count(year),
        "waiting": 2,
        "returned": 1,
    }
    return out


def learning():
    """Teacher online learning: 30 teachers of 20 schools, two courses, every
    step a registration goes through, and one registered last year."""
    import uuid

    new = lambda: str(uuid.uuid4())  # noqa: E731
    now = dt.datetime.now(dt.timezone.utc)
    uganda = one("SELECT id FROM country_registry.country WHERE code = 'UG'")[0]
    place = one("SELECT id FROM org_structure.region WHERE code = 'NUM-1'")[0]
    by, cceo = PEOPLE["online-training"]["user"], PEOPLE["cceo1"]
    courses, cohorts = [new(), new()], [new(), new()]
    for n, i in enumerate(courses):
        put(
            "teacher_learning.course",
            id=i,
            code=f"NUM{n + 1}",
            name=f"Number Course {n + 1}",
            created_by=by,
            validated_by=by,
            validated_at=now,
        )
        put(
            "teacher_learning.cohort",
            id=cohorts[n],
            code=f"NUMC{n + 1}",
            course_id=i,
            name=f"Number Cohort {n + 1}",
            region_id=place,
            opens_on=back(80),
            closes_on=back(-60),
            starts_on=back(70),
            ends_on=back(-100),
            capacity=100,
            status="open",
            created_by=by,
        )
        put("teacher_learning.cohort_country", cohort_id=cohorts[n], country_id=uganda)
    put(
        "teacher_learning.course_target",
        course_id=courses[0],
        country_id=uganda,
        fy=FY,
        teachers=50,
        set_by=by,
        set_at=now,
    )
    teachers = []
    for n in range(30):
        t = {"id": new(), "school": SCHOOLS[n % 20]}
        put(
            "teacher_learning.teacher",
            id=t["id"],
            number=f"NUM-T-{n:03d}",
            country_id=uganda,
            name=f"Teacher {n}",
            email=f"t{n}@example.org",
            consent_at=now,
            source="form",
            smartphone=n % 2 == 0,
            internet="often" if n % 2 == 0 else "never",
        )
        put(
            "teacher_learning.teacher_school",
            id=new(),
            teacher_id=t["id"],
            school_id=t["school"]["id"],
            starts_on=back(90),
            linked_at=now,
        )
        teachers.append(t)
    apps = []

    def apply(n, cohort, status, step="", at=None, **more):
        x = {
            "teacher": n,
            "cohort": cohort,
            "status": status,
            "step": step,
            "id": new(),
            "last year": at is not None,
        } | more
        put(
            "teacher_learning.application",
            id=x["id"],
            reference=f"NUM-{cohort}-{n}",
            cohort_id=cohorts[cohort],
            country_id=uganda,
            teacher_id=teachers[n]["id"],
            form_key=f"num{cohort}{n}",
            status=status,
            onboarding=step,
            **(
                {"created_at": at}
                if at
                else {"created_at": now - dt.timedelta(days=30)}
            ),
            **more,
        )
        if not at:
            apps.append(x)

    def reported(days, seen, percent):
        return {
            "progress_as_of": back(days),
            "last_active_on": back(seen),
            "percent": percent,
            "started_on": back(60),
        }

    for n in range(30):
        if n < 3:
            apply(n, 0, "received")
        elif n < 5:
            apply(n, 0, ("declined", "withdrawn")[n - 3])
        elif n < 7:
            apply(n, 0, "waitlisted")
        elif n < 12:
            apply(
                n,
                0,
                "approved",
                ("awaiting", "awaiting", "exported", "correction", "failed")[n - 7],
            )
        elif n < 15:
            apply(n, 0, "approved", "enrolled")
        elif n < 20:
            apply(n, 0, "approved", "activated", **reported(5, 6, 40))
        elif n < 23:
            apply(n, 0, "approved", "activated", **reported(5, 60, 20))
        elif n < 25:
            apply(n, 0, "approved", "activated", **reported(50, 51, 30))
        else:
            apply(
                n,
                0,
                "approved",
                "activated",
                **reported(5, 6, 100),
                completed_on=back(4),
                completion_confirmed_by=by,
                **(
                    {"certified_on": back(3), "certificate_no": f"C{n}"}
                    if n < 28
                    else {}
                ),
            )
    for n in range(10):
        if n < 5:
            apply(n, 1, "approved", "activated", **reported(5, 6, 55))
        else:
            apply(n, 1, "received")
    apply(
        29,
        1,
        "approved",
        "activated",
        at=dt.datetime(2026, 5, 5, tzinfo=dt.timezone.utc),
        started_on=dt.date(2026, 5, 10),
        completed_on=dt.date(2026, 6, 1),
        completion_confirmed_by=by,
        percent=100,
    )
    on = lambda x: x["step"] in ("enrolled", "invited", "activated")  # noqa: E731
    fresh = (
        lambda x: on(x)
        and not x.get("completed_on")
        and x.get("progress_as_of")
        and x["progress_as_of"] >= back(30)
    )  # noqa: E731
    seen = lambda x: x["last_active_on"] >= x["progress_as_of"] - dt.timedelta(days=30)  # noqa: E731
    tests = {
        "registered": lambda x: x["status"] not in ("declined", "withdrawn"),
        "approved": lambda x: x["status"] == "approved",
        "onboarded": on,
        "waiting": lambda x: x["step"]
        in ("awaiting", "exported", "created", "existing", "correction"),
        "started": lambda x: bool(x.get("started_on")),
        "active": lambda x: bool(fresh(x) and seen(x)),
        "inactive": lambda x: bool(fresh(x) and not seen(x)),
        "unknown": lambda x: on(x) and not x.get("completed_on") and not fresh(x),
        "completed": lambda x: bool(x.get("completed_on")),
        "certified": lambda x: bool(x.get("certified_on")),
    }
    schools = lambda of: {
        teachers[x["teacher"]]["school"]["id"]: teachers[x["teacher"]]["school"][
            "enrollment"
        ]
        or 0
        for x in of
    }  # noqa: E731
    out = {}
    for name, of in (
        ("all", apps),
        ("course 1", [x for x in apps if x["cohort"] == 0]),
        ("course 2", [x for x in apps if x["cohort"] == 1]),
    ):
        out[name] = {
            k: len({x["teacher"] for x in of if t(x)}) for k, t in tests.items()
        } | {"registrations": len(of)}
        out[name]["schools"] = len(schools([x for x in of if tests["registered"](x)]))
        out[name]["learners"] = sum(schools([x for x in of if on(x)]).values())
    # Classroom looks: 3 done (one needs coaching), 2 asked for (one late), 1 dropped.
    done = [x for x in apps if x["cohort"] == 0 and x["teacher"] >= 25]
    for k, (x, state, rating, due) in enumerate(
        zip(
            done + [apps[15], apps[16]],
            ("done", "done", "done", "wanted", "wanted", "dropped"),
            (4, 2, 3, None, None, None),
            (20, 20, 20, 5, -10, 1),
        )
    ):
        t = teachers[x["teacher"]]
        put(
            "teacher_learning.observation",
            id=new(),
            application_id=x["id"],
            teacher_id=t["id"],
            country_id=uganda,
            school_id=t["school"]["id"],
            officer_id=cceo["staff"],
            due_on=back(due),
            state=state,
            rating=rating,
            observed_on=back(6) if rating else None,
            observed_by=cceo["user"] if rating else "",
        )
    out["looks"] = {"asked": 5, "seen": 3, "overdue": 1, "coaching": 1}
    for x, useful, sure in zip(done, (5, 4, 3, 5), (4, 4, 2, 5)):
        put(
            "teacher_learning.feedback",
            application_id=x["id"],
            useful=useful,
            confident=sure,
            comment="",
            at=now,
        )
    out["feedback"] = {"answers": 4, "useful": 4.25, "confident": 3.75}
    return out


def people():
    """Leave, reviews, time in the app and course money for the team of pl1."""
    now, monday = dt.datetime.now(dt.timezone.utc), back(TODAY.weekday())
    team, boss = (
        [PEOPLE[c]["staff"] for c in ("cceo1", "cceo2", "cceo3")],
        PEOPLE["pl1"],
    )
    for k, label, days in (
        ("personal_time_off", "Personal Time Off", 21),
        ("sick_leave", "Sick Leave", 14),
    ):
        put(
            "leave_type_policy",
            id=f"nump{k[:8]}",
            leave_type=k,
            label=label,
            annual_entitlement=days,
            requires_attachment=False,
            approver_role="Program Lead",
            weekends_count=False,
            public_holidays_count=False,
        )
    for n, s in enumerate(team):
        used = (3, 20, 10)[n]
        put(
            "leave_balance",
            id=f"numbal{n}",
            leave_type="personal_time_off",
            year=TODAY.year,
            entitlement=21,
            used=used,
            pending=0,
            approved=used,
            remaining=21 - used,
            expired=0,
            staff_id=s,
        )
        put(
            "leave_balance",
            id=f"numbalo{n}",
            leave_type="personal_time_off",
            year=TODAY.year - 1,
            entitlement=21,
            used=21,
            pending=0,
            approved=21,
            remaining=0,
            expired=0,
            staff_id=s,
        )
    # (person, status, from, to, days, decided days ago, covered)
    asks = [
        (0, "pending", 20, 22, 3, None, True),
        (1, "pending", 25, 26, 2, None, False),
        (2, "hr_review", 30, 31, 2, None, False),
        (0, "approved", (monday - TODAY).days, (monday - TODAY).days + 1, 2, 2, True),
        (1, "approved", 40, 41, 2, 3, True),
        (2, "approved", -60, -58, 3, 60, True),
        (2, "rejected", 10, 11, 2, 1, False),
        (1, "cancelled", 12, 13, 2, 1, False),
    ]
    for n, (p, status, a, b, days, decided, covered) in enumerate(asks):
        put(
            "leave",
            id=f"numleave{n}",
            type="personal_time_off",
            start_date=back(-a).isoformat(),
            end_date=back(-b).isoformat(),
            days=days,
            days_charged=days,
            status=status,
            reason="",
            reviewed_by_user_id=boss["user"] if decided else None,
            reviewed_at=now - dt.timedelta(days=decided) if decided else None,
            staff_id=team[p],
            covering_staff_id=team[(p + 1) % 3] if covered else None,
            coverage_status="Accepted" if covered else "Pending",
        )
    out = {
        "leave": {
            "waiting": 3,
            "approved in 7 days": 2,
            "covered": 1,
            "away this week": 1,
            "low balance": 1,
        }
    }
    # Reviews of the year: one closed, one on time, one late; one of last year.
    for n, (p, stage, status, due, fy) in enumerate(
        (
            (0, "closed", "Closed", -10, FY),
            (1, "employee_reflection", "In Progress", 20, FY),
            (2, "manager_assessment", "In Progress", -5, FY),
            (0, "closed", "Closed", -300, LAST),
        )
    ):
        put(
            "hr_performance_review",
            id=f"numrev{n}",
            period="FY" + fy,
            review_type="mid_year",
            status=status,
            due_date=back(-due),
            score=0,
            staff_id=team[p],
            fy=fy,
            manager_id=boss["staff"],
            stage=stage,
            closed_at=now if stage == "closed" else None,
        )
    out["reviews"] = {"reviews": 3, "completed": 1, "overdue": 1}
    # Minutes in the app: this week, by person and part; and long ago.
    spent = {}
    for c, parts in (
        ("cceo1", (("Planning", 0, 1800), ("Schools", 0, 600), ("Planning", 1, 1200))),
        ("cceo2", (("Schools", 0, 300),)),
        ("pl1", (("Planning", 0, 900), ("Money", 90, 9999))),
    ):
        for n, (section, days, seconds) in enumerate(parts):
            put(
                "presence_time",
                id=f"numpr{c}{n}",
                day=back(days),
                section=section,
                working_on=f"Viewing {section}",
                seconds=seconds,
                user_id=PEOPLE[c]["user"],
            )
            if days < 2:
                spent.setdefault(c, {}).setdefault(days, 0)
                spent[c][days] += seconds
    out["time today"] = {c: s.get(0, 0) for c, s in spent.items()}
    out["time in two days"] = {c: sum(s.values()) for c, s in spent.items()}
    # Course money in cents: 1,000 dollars each for three; asks in every state.
    for n, s in enumerate(team):
        put(
            "pd_allocation",
            id=f"numpda{n}",
            staff_id=s,
            fy=FY,
            country="Uganda",
            currency="USD",
            annual_allocation=100_000,
            status="active",
        )
    states = (
        ("submitted_to_supervisor", 10_000),
        ("submitted_to_hr", 20_000),
        ("approved_pending_funding", 30_000),
        ("rejected", 40_000),
        ("cancelled", 50_000),
        ("draft", 60_000),
    )
    for n, (status, cents) in enumerate(states):
        put(
            "pd_request",
            id=f"numpd{n}",
            fy=FY,
            staff_id=team[n % 3],
            staff_name=f"Officer {n % 3 + 1}",
            country="Uganda",
            course_name=f"Course {n}",
            course_category="other",
            course_type="online",
            institution="X",
            start_date=back(-20),
            end_date=back(-50),
            certification_expected=True,
            course_fee_cents=cents,
            other_costs_cents=0,
            total_cost_cents=cents,
            employee_contribution_cents=0,
            requested_amount_cents=cents,
            funding_type="fully_funded",
            currency="USD",
            is_exception=False,
            status=status,
            hr_is_independent_reviewer=False,
            enrollment_confirmed=False,
            bamboohr_uploaded=False,
            submitted_at=now if status != "draft" else None,
        )
    out["courses"] = {
        "allocation": 300_000,
        "asked and alive": 60_000,
        "approved": 30_000,
    }
    return out


def money():
    """What Partners invoiced and were paid for work in the dataset, and the
    weeks staff asked money for."""
    acts = [
        a
        for a in work()
        if a["partner"] and not a["deleted"] and a["status"] == "ia_verified"
    ]
    paid_by, lead, now = (
        PEOPLE["accountant"]["user"],
        PEOPLE["pl1"],
        dt.datetime.now(dt.timezone.utc),
    )
    groups = {}
    for a in acts:
        groups.setdefault(a["partner"], []).append(a)
    out = {"partners": {}}
    for n, (partner, mine) in enumerate(sorted(groups.items())):
        name = one("SELECT name FROM partner WHERE id = %s", partner)[0]
        for a in mine:
            put(
                "activity_schedule_cost_line",
                id=f"numpc{a['id'][4:]}",
                cost_setting_key="partner_day",
                label="Partner visit",
                unit_cost=50_000,
                quantity=1,
                amount=50_000,
                total_cost=50_000,
                cost_setting_version=1,
                activity_id=a["id"],
                currency="UGX",
                line_item_type="partner_fee",
                partner_id=partner,
                fiscal_year=FY,
                planned_date=a["planned"],
                school_id=a["school"],
                vendor_paid=False,
                **placed(a["planned"]),
            )
        # Four invoices of three pieces of work: with the lead, with the accountant, returned, paid.
        for k, status in enumerate(
            ("submitted_to_pl", "confirmed_by_pl", "returned_by_pl", "paid")
        ):
            of, inv = mine[k * 3 : k * 3 + 3], f"numinv{n}{k}"
            put(
                "partner_invoice",
                id=inv,
                partner_id=partner,
                invoice_type="clearance",
                period_kind="month",
                period_start=dt.date(2026, 12, 1),
                period_end=dt.date(2026, 12, 31),
                system_total=len(of) * 50_000,
                entered_total=len(of) * 50_000,
                payable_amount=len(of) * 50_000,
                stored_name="",
                original_name="",
                mime_type="",
                file_size=0,
                status=status,
                submitted_by=paid_by,
                pl_note="",
                program_lead_staff_id=lead["staff"],
                pl_confirmed_by=lead["user"]
                if status in ("confirmed_by_pl", "paid")
                else None,
            )
            for j, a in enumerate(of):
                pay = None
                if status == "paid":
                    pay = f"numpp{n}{j}"
                    put(
                        "partner_payment",
                        id=pay,
                        partner_name=name,
                        amount_paid=50_000,
                        payment_method="bank",
                        payment_reference=pay,
                        payment_date=now,
                        paid_by=paid_by,
                        activity_id=a["id"],
                        payment_type="clearance",
                    )
                    db.execute(
                        "UPDATE activity SET payment_status = 'paid' WHERE id = %s",
                        (a["id"],),
                    )
                put(
                    "partner_invoice_item",
                    id=f"numii{n}{k}{j}",
                    instalment="clearance",
                    planned_amount=50_000,
                    payable_amount=50_000,
                    category="visit",
                    activity_id=a["id"],
                    invoice_id=inv,
                    payment_id=pay,
                )
        out["partners"][name] = {
            "verified": len(mine),
            "cost": 50_000 * len(mine),
            "paid": 150_000,
            "waiting for the accountant": 150_000,
            "with the lead": 150_000,
        }
    out["with the lead"] = len(groups)
    # Weeks of cceo1's money: one in each state; the lines are activities' own.
    lines = (
        db.execute(
            "SELECT l.id, l.amount FROM activity_schedule_cost_line l JOIN activity a ON a.id = l.activity_id WHERE a.responsible_staff_id = %s AND l.line_item_type = 'transport' ORDER BY l.id",
            (PEOPLE["cceo1"]["staff"],),
        ).fetchall()
        or db.execute(
            "SELECT id, amount FROM activity_schedule_cost_line WHERE line_item_type = 'transport' ORDER BY id"
        ).fetchall()
    )
    monday = back(TODAY.weekday())
    weeks = {}
    for n, status in enumerate(
        (
            "pending_responsible_confirmation",
            "submitted_to_pl",
            "confirmed_for_advance",
            "disbursed",
            "returned_by_pl",
        )
    ):
        of = lines[n * 3 : n * 3 + 3]
        total = sum(m for _, m in of)
        start = monday - dt.timedelta(days=7 * n)
        put(
            "weekly_fund_request",
            id=f"numwk{n}",
            fy=FY,
            week_start_date=start,
            week_end_date=start + dt.timedelta(days=6),
            responsible_user=PEOPLE["cceo1"]["user"],
            responsible_role="CCEO",
            total_amount=total,
            status=status,
            return_reason="",
            funding_source="country",
            disbursed_amount=total if status == "disbursed" else None,
            disbursed_at=now if status == "disbursed" else None,
        )
        for j, (i, amount) in enumerate(of):
            put(
                "weekly_fund_request_line",
                id=f"numwl{n}{j}",
                line_item_type="transport",
                description="Transport",
                quantity=1,
                unit_cost=amount,
                total_cost=amount,
                currency="UGX",
                activity_budget_line_id=i,
                weekly_fund_request_id=f"numwk{n}",
            )
        weeks[status] = {"week": start.isoformat(), "total": total}
    out["weeks"] = weeks
    return out


PARTS = {
    "region": region,
    "loans": loans,
    "targets": targets,
    "projects": projects,
    "learning": learning,
    "people": people,
    "money": money,
}

expected = json.load(open(sys.argv[2], encoding="utf-8"))
for name, part in PARTS.items():
    expected[name] = part()
    print(name, json.dumps(expected[name], default=str)[:3000])
db.commit()
json.dump(expected, open(sys.argv[2], "w"), indent=1, default=str)
