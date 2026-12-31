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
    values = [json.dumps(v) if isinstance(v, (dict, list)) and k not in ARRAYS else v for k, v in row.items()]
    db.execute(f"INSERT INTO {table} ({names}) VALUES ({', '.join(['%s'] * len(row))})", values)


ARRAYS = set()
_columns = {}


def columns(table):
    if table not in _columns:
        schema, _, name = table.rpartition(".")
        _columns[table] = {
            c for (c,) in db.execute(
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
    for i, n in db.execute("SELECT id, enrollment FROM school WHERE deleted_at IS NULL AND operational_status <> 'closed' ORDER BY school_id::int")
]
PEOPLE = {
    e.split("@")[0]: {"staff": p, "user": u}
    for e, p, u in db.execute('SELECT u.email, sp.id, u.id FROM "user" u LEFT JOIN staff_profile sp ON sp.user_id = u.id')
}


def loans():
    """Three lenders and their loans. A lender with none, and one that left."""
    for t in """bt_repayment_allocation bt_repayment_transaction bt_loan_repayment_installment bt_loan_disbursement_reversal bt_loan_disbursement
 bt_loan_purpose_allocation bt_funding_facility_allocation bt_loan_verification_requirement bt_enrolment_snapshot bt_mfi_loan
 bt_funding_facility_tranche_reversal bt_funding_facility_tranche bt_funding_facility""".split():
        db.execute(f"DELETE FROM {t}")
    demo = one("SELECT id FROM bt_mfi_organization WHERE code = 'DEMO-MFI'")[0]
    for i, name, active in (("numlender2", "Second Lender", True), ("numlender3", "Third Lender", True), ("numlender4", "Lender Who Left", False)):
        put("bt_mfi_organization", id=i, code=i.upper(), name=name, contact_name="", contact_email="", contact_phone="", active=active,
            data_sharing_agreement_active=True, country_code="UG", source="manual", environment="production")
    lenders = [demo, "numlender2"]
    purposes = dict(db.execute("SELECT code, id FROM bt_loan_purpose").fetchall())
    kinds = ["CLASSROOM_CONSTRUCTION", "SCHOOL_BUS", "EDTECH_COMPUTER_LAB", "WORKING_CAPITAL"]
    person = PEOPLE["mfi-admin"]["user"]
    checker = PEOPLE["ia"]["user"]
    # Edify's money, at the first lender: 60 million arrived in two parts, 10
    # million is on its way and 5 million was taken back.
    put("bt_funding_facility", id="numfacility", external_reference="NUM-F", name="Money from Edify", country_code="UG", currency="UGX", commitment_amount=200_000_000,
        revolving=True, starts_on=back(400), status="active", agreement_reference="NUM", created_by=person, approved_by=person, approved_at=dt.datetime.now(dt.timezone.utc), mfi_id=demo,
        facility_type="revolving", funding_source="Edify", geographic_restrictions=[], interest_structure={}, permitted_purpose_codes=[], reporting_conditions=[], school_eligibility_restrictions=[])
    for i, amount, state in (("numtr1", 40_000_000, "confirmed"), ("numtr2", 20_000_000, "confirmed"), ("numtr3", 10_000_000, "awaiting_lender"), ("numtr4", 5_000_000, "confirmed")):
        put("bt_funding_facility_tranche", id=i, external_reference=i, idempotency_key=i, amount=amount, received_on=back(300), value_date=back(300), evidence_reference="", confirmed_by=person,
            confirmed_at=dt.datetime.now(dt.timezone.utc), facility_id="numfacility", currency="UGX", exchange_rate=1, payment_reference=i, reconciliation_status=state, source_account="")
    put("bt_funding_facility_tranche_reversal", id="numtrr4", idempotency_key="numtrr4", reason="Sent twice", reversed_by=person, reversed_at=dt.datetime.now(dt.timezone.utc), tranche_id="numtr4")
    # (status, how many, gone). The gone ones must count nowhere.
    shape = ["active"] * 24 + ["repaid"] * 6 + ["defaulted"] * 3 + ["processing"] * 4 + ["canceled"] * 2 + ["taken back"] + ["deleted"] * 2
    made = []
    for n, state in enumerate(shape):
        school = SCHOOLS[(n * 11) % len(SCHOOLS)] if n != 5 else SCHOOLS[44]  # Loan 5 is the second of loan 4's school.
        amount = 600_000 * (n % 9 + 2) + 60_000 * n
        x = {"n": n, "id": f"numloan{n:02d}", "state": state, "school": school, "amount": amount, "lender": lenders[n % 3 == 2], "edify": n % 6 == 0 and n < 24,
             "purpose": kinds[n % 4], "paid on": back({"repaid": 260, "defaulted": 330}.get(state, 25 + 9 * n)), "checked": n % 2 == 0}
        kept = {"taken back": "processing", "deleted": "active"}.get(state, state)
        out = state not in ("processing", "canceled")
        put("bt_case", id=f"numcase{n:02d}", status="loan", opened_fy=FY, triage_decision="", triage_reason="", closure_reason="", school_id=school["id"], source="manual", environment="production")
        put("bt_mfi_loan", id=x["id"], external_loan_reference=f"NUM-{n:02d}", assigned_officer_reference="", approved_amount=amount, disbursed_amount=amount if out else None, currency="UGX",
            disbursement_date=x["paid on"] if out else None, disbursement_confirmed_at=x["paid on"] if out else None, repayment_frequency="monthly", status=kept, registered_by=person,
            purpose_id=purposes[x["purpose"]], school_id=school["id"], mfi_id=x["lender"], case_id=f"numcase{n:02d}", ia_return_reason="", ia_validation_status="verified" if x["checked"] else "pending",
            impact_status="", salesforce_confirmation_note="", salesforce_return_note="", salesforce_return_reason="", salesforce_status="pending", default_reason="Closed" if state == "defaulted" else "",
            default_classified_at=back(30) if state == "defaulted" else None, facility_id="numfacility" if x["edify"] else None, deleted_at=back(3) if state == "deleted" else None, source="manual", environment="production")
        put("bt_loan_purpose_allocation", id=f"numuse{n:02d}", planned_amount=amount, intended_output="", status="planned", recorded_by=person, verification_note="", loan_id=x["id"], purpose_id=purposes[x["purpose"]])
        x["asked"], x["paid"] = [], []
        made.append(x)
        if not out:
            continue
        if x["edify"]:
            put("bt_funding_facility_allocation", id=f"numfa{n:02d}", amount=amount, status="committed", idempotency_key=f"numfa{n:02d}", reserved_by=person, reserved_at=x["paid on"], release_reason="", facility_id="numfacility", loan_id=x["id"], capital_source="original")
        put("bt_loan_disbursement", id=f"numout{n:02d}", sequence=1, external_reference=f"OUT-{n:02d}", idempotency_key=f"numout{n:02d}", amount=amount, disbursed_on=x["paid on"], value_date=x["paid on"], bank_reference="",
            confirmed_by=person, confirmed_at=x["paid on"], allocation_id=f"numfa{n:02d}" if x["edify"] else None, loan_id=x["id"], capital_source="original" if x["edify"] else "lender_own")
        if state == "taken back":
            put("bt_loan_disbursement_reversal", id=f"numoutr{n:02d}", idempotency_key=f"numoutr{n:02d}", reason="Wrong school", reversed_by=person, reversed_at=back(1), disbursement_id=f"numout{n:02d}")
            continue
        # Six monthly payments of a sixth of the loan and 3% of it. An older
        # plan (version 1) was replaced and asks for nothing.
        principal, interest = amount // 6, amount * 3 // 100
        put("bt_loan_repayment_installment", id=f"numold{n:02d}", schedule_version=1, installment_number=1, due_date=x["paid on"] + dt.timedelta(days=10), principal_due=amount, interest_due=0, fee_due=0, created_by=person, loan_id=x["id"])
        fallen = [k for k in range(1, 7) if x["paid on"] + dt.timedelta(days=30 * k) <= TODAY]
        behind = {"repaid": 0, "defaulted": 3}.get(state, [0, 0, 1, 0, 2][n % 5])
        for k in range(1, 7):
            due = x["paid on"] + dt.timedelta(days=30 * k)
            put("bt_loan_repayment_installment", id=f"numin{n:02d}{k}", schedule_version=2, installment_number=k, due_date=due, principal_due=principal, interest_due=interest, fee_due=0, created_by=person, loan_id=x["id"])
            got = 0
            if k <= len(fallen) - behind:
                got = principal + interest
            elif k == len(fallen) - behind + 1 and behind and n % 2:
                got = interest + principal // 2  # A part of the payment came.
            on = min(due + dt.timedelta(days=5 if n % 4 == 0 else 0), TODAY)
            x["asked"].append({"due": due, "sum": principal + interest, "got": got, "principal": max(0, got - interest), "on": on})
            if not got:
                continue
            t = f"numpay{n:02d}{k}"
            put("bt_repayment_transaction", id=t, kind="payment", external_reference=t, idempotency_key=t, amount=got, received_on=on, value_date=on, evidence_reference="", posted_by=person, posted_at=on, reason="", loan_id=x["id"])
            put("bt_repayment_allocation", id=t + "i", component="interest", amount=interest, installment_id=f"numin{n:02d}{k}", transaction_id=t)
            put("bt_repayment_allocation", id=t + "p", component="principal", amount=got - interest, installment_id=f"numin{n:02d}{k}", transaction_id=t)
        if n == 3:  # A payment written down and taken back: nothing came.
            for i, kind, of in (("numpayx", "payment", None), ("numpayy", "reversal", "numpayx")):
                put("bt_repayment_transaction", id=i, kind=kind, external_reference=i, idempotency_key=i, amount=principal, received_on=back(2), value_date=back(2), evidence_reference="", posted_by=person, posted_at=back(2), reason="Wrong loan" if of else "", loan_id=x["id"], reversal_of_id=of)
                put("bt_repayment_allocation", id=i + "p", component="principal", amount=principal, installment_id=f"numin{n:02d}6", transaction_id=i)
        put("bt_enrolment_snapshot", id=f"numen{n:02d}", kind="baseline", as_of_date=x["paid on"], learner_count=100 + n, cohort_definition="", evidence_reference="", status="verified" if x["checked"] else "reported", reported_by=person,
            verified_by=checker if x["checked"] else None, verified_at=x["paid on"] if x["checked"] else None, loan_id=x["id"])
        put("bt_loan_verification_requirement", id=f"numver{n:02d}", due_date=x["paid on"] + dt.timedelta(days=60), status="verified" if n % 3 == 0 else "pending", loan_id=x["id"])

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
            "loans": len(live), "active": sum(x["state"] == "active" for x in live), "schools": len({x["school"]["id"] for x in live}),
            "paid out": sum(x["amount"] for x in live), "left": sum(x["amount"] for x in live) - paid, "principal back": paid,
            "due": sum(i["sum"] for i in fallen), "collected": sum(i["got"] for i in fallen), "received": sum(i["got"] for _, i in asked),
            "late": len(overdue), "overdue": sum(overdue.values()),
            "defaulted": sum(x["state"] == "defaulted" for x in live), "repaid": sum(x["state"] == "repaid" for x in live),
            "processing": sum(x["state"] in ("processing", "taken back") for x in of),
            "not cancelled": sum(x["state"] not in ("canceled", "deleted") for x in of),
            "schools with a loan": len({x["school"]["id"] for x in of if x["state"] not in ("canceled", "deleted")}),
            "edtech": sum(x["purpose"].startswith("EDTECH") for x in live),
            "use due": sum(x["paid on"] + dt.timedelta(days=60) <= TODAY for x in live), "use seen": sum(x["paid on"] + dt.timedelta(days=60) <= TODAY and x["n"] % 3 == 0 for x in live),
            "this year": {"loans": len(this_year), "paid out": sum(x["amount"] for x in this_year), "schools": len({x["school"]["id"] for x in this_year}),
                          "edtech": sum(x["purpose"].startswith("EDTECH") for x in this_year)},
            "from edify": sum(x["amount"] for x in live if x["edify"]), "own money": sum(x["amount"] for x in live if not x["edify"]),
            "by month": {str(m): sum(x["amount"] for x in this_year if x["paid on"].month == m) for m in (10, 11, 12)},
        }

    out = sums(made)
    out["lenders"] = {name: sums([x for x in made if x["lender"] == i]) for name, i in (("Demo Lending Partner", demo), ("Second Lender", "numlender2"), ("Third Lender", "numlender3"))}
    # A revolving fund lends again what the schools paid back of it.
    again = sum(i["principal"] for x in made if x["edify"] and x["state"] != "deleted" for i in x["asked"])
    first = out["lenders"]["Demo Lending Partner"]
    first["received from edify"] = 60_000_000
    first["left to lend"] = 60_000_000 - first["from edify"] + again
    return out


def region():
    """One region with Uganda in it, and the people who work for it."""
    import uuid

    place, by = str(uuid.uuid4()), PEOPLE["admin"]["user"]
    uganda = one("SELECT id FROM country_registry.country WHERE code = 'UG'")[0]
    put("org_structure.region", id=place, name="Number Region", code="NUM-1", active=True, created_by=by)
    put("org_structure.region_country", region_id=place, country_id=uganda, starts_on=dt.date(2025, 10, 1), added_by=by, added_at=back(400))
    for key, who in (("rvp", "rvp"), ("hr_director", "hr"), ("associate_country_director", "associate-cd"), ("regional_program_lead", "regional-lead"), ("business_transformation_officer", "business-transformation"),
                     ("country_director", "cd"), ("regional_edtech_lead", "edtech-lead"), ("online_training_coordinator", "online-training")):
        i = str(uuid.uuid4())
        put("org_structure.appointment", id=i, position_key=key, user_id=PEOPLE[who]["user"], region_id=place, kind="substantive", starts_on=dt.date(2025, 10, 1), created_by=by)
        if key in ("country_director", "associate_country_director"):
            put("org_structure.appointment_country", appointment_id=i, country_id=uganda)
    return {"region": place, "uganda": str(uganda)}


CCEO, LEAD = [f"cceo{i}" for i in range(1, 6)], ["pl1", "pl2"]
UNDER = {"cceo1": "pl1", "cceo2": "pl1", "cceo3": "pl1", "cceo4": "pl2", "cceo5": "pl2"}
APPROVED = ("ia_verified", "accountant_confirmed", "closed")


def month_starts():
    return [dt.date(2026 + (m > 12), (m - 1) % 12 + 1, 1) for m in range(10, 22)]


def month_ends(start):
    return (start.replace(day=28) + dt.timedelta(days=4)).replace(day=1) - dt.timedelta(days=1)


def shared(total, parts):
    """A whole number in parts as even as they go, the larger ones first."""
    return [total // parts + (i < total % parts) for i in range(parts)]


def work():
    """The made-up activities, as records: nothing of them is counted here."""
    names = "id type status school staff partner deleted planned item on enrollment".split()
    rows = db.execute("""SELECT a.id, a.activity_type, a.status, a.school_id, a.responsible_staff_id, a.assigned_partner_id, a.deleted_at IS NOT NULL, a.planned_date::date, c.stable_code,
 a.actual_delivery_date::date, s.enrollment FROM activity a LEFT JOIN activity_catalogue_item c ON c.id = a.catalogue_item_id LEFT JOIN school s ON s.id = a.school_id ORDER BY a.id""")
    return [dict(zip(names, r)) for r in rows]


def targets():
    """Country, team and staff targets: two milestones that count, a draft and
    last year's that do not, the country report's targets, and the months a
    person was given."""
    for t in "hr_milestone_progress_credit hr_milestone_period_target hr_milestone_allocation country_report_target monthly_personal_target target_ledger_dirty target_achievement_ledger".split():
        db.execute(f"DELETE FROM {t}")
    ia, metric = PEOPLE["ia"]["user"], one("SELECT id FROM hr_milestone_metric_definition ORDER BY id")[0]
    items = dict(db.execute("SELECT stable_code, id FROM activity_catalogue_item WHERE stable_code IS NOT NULL").fetchall())
    acts, starts = work(), month_starts()
    held = {v["staff"]: k for k, v in PEOPLE.items() if v["staff"]} | {v["user"]: k for k, v in PEOPLE.items()}

    def priority(i, fy, status, country):
        cycle = one("SELECT id FROM hr_strategic_priority_cycle WHERE financial_year = %s", fy)
        if cycle:
            db.execute("UPDATE hr_strategic_priority_cycle SET status = 'published' WHERE id = %s", (cycle[0],))
        else:
            cycle = (i + "c",)
            put("hr_strategic_priority_cycle", id=cycle[0], financial_year=fy, title="Number priorities", scope_type="country", country_id=country, status="published", version=1)
        put("hr_strategic_priority", id=i, fy=fy, level="country", country_id=country, title="Number Priority " + fy, strategic_purpose="", weight_min=0, weight_max=100, is_mandatory=True, status=status, sequence=1,
            code="NUM", source_document="", source_reference="", source_title="", version=1, cycle_id=cycle[0])

    def milestone(i, owner, code, title, target, unit, live, order, weight, **more):
        put("hr_priority_milestone", id=i, code=code, title=title, source_text=title, description="", milestone_type="output", measurement_type="count", progress_source="ACTIVITY", target_value=target, target_unit=unit, target_source_text="",
            denominator_definition="", quality_gate="", role_applicability=[], country_applicability=[], project_applicability=[], activity_catalogue_rules=[], requires_definition=False, definition_status="approved" if live else "defined",
            weight=weight, active=live, version=1, source_order=order, metric_definition_id=metric, priority_id=owner, allocation_method="", cap_at_100=False, confirmation_note="", needs_confirmation=False, responsible_role="", **more)

    priority("numpr", FY, "published", "Uganda")
    priority("numprlast", LAST, "published", "Uganda")
    kinds = {
        "nummv": ("Follow-up visits", 400, "visits", ["CLIENT_SCHOOL_FOLLOWUP_VISIT", "CORE_SCHOOL_FOLLOWUP_VISIT"], "ACTIVITIES_DELIVERED", "NUM_VISITS", 60),
        "nummt": ("Schools trained in literacy", 60, "schools", ["LITERACY_NUMERACY_PROJECT"], "UNIQUE_SCHOOLS_TRAINED", "LITERACY_TRAINING", 40),
    }
    out = {"milestones": {}, "people": {k: {} for k in CCEO + LEAD}}
    for order, (i, (title, target, unit, codes, basis, code, weight)) in enumerate(kinds.items()):
        milestone(i, "numpr", code, title, target, unit, True, order + 1, weight)
        rules = {}
        for c in codes:
            rules[c] = f"{i}r{len(rules)}"
            put("hr_milestone_activity_rule", id=rules[c], counting_basis=basis, required_delivery_method="", required_executor_type="", school_type="", school_level="", target_intervention="", minimum_completion_state="ia_verified", weight=1, active=True, catalogue_item_id=items[c], milestone_id=i)
        # A fifth of the target to each CCEO, through their Program Lead's team.
        for lead in LEAD:
            team = [c for c in CCEO if UNDER[c] == lead]
            share = target // 5 * len(team)
            put("hr_milestone_allocation", id=f"{i}{lead}", allocated_to_type="team", team_id=PEOPLE[lead]["staff"], allocated_target=share, weight=weight, allocation_reason="", allocated_by=ia, approved_by=ia, effective_date=starts[0], status="approved", version=1, milestone_id=i, quarter_distribution={}, quarter_status="approved", component_split={})
            for c in team:
                put("hr_milestone_allocation", id=f"{i}{c}", allocated_to_type="employee", employee_id=PEOPLE[c]["staff"], allocated_target=target // 5, weight=weight, allocation_reason="", allocated_by=PEOPLE[lead]["user"], approved_by=ia, effective_date=starts[0], status="approved", version=1, milestone_id=i, parent_id=f"{i}{lead}", quarter_distribution={}, quarter_status="approved", component_split={})
            for who, whole in [(lead, share)] + [(c, target // 5) for c in team]:
                for start, part in zip(starts, shared(whole, 12)):
                    put("hr_milestone_period_target", id=f"{i}{who}{start:%m}", scope="team" if who == lead else "employee", country_id="Uganda", team_id=PEOPLE[who]["staff"] if who == lead else None, employee_id=None if who == lead else PEOPLE[who]["staff"], period_type="month", period_start=start, period_end=month_ends(start), planned_value=part, actual_value=0, actual_source="", achievement_percentage=0, status="planned", allocation_id=f"{i}{who}", milestone_id=i)
        # A share refused, and one that waits, give nobody a target.
        put("hr_milestone_allocation", id=f"{i}no", allocated_to_type="employee", employee_id=PEOPLE["cceo1"]["staff"], allocated_target=777, weight=weight, allocation_reason="", allocated_by=ia, effective_date=starts[0], status="rejected", version=1, milestone_id=i, quarter_distribution={}, quarter_status="", component_split={})
        mine = [a for a in acts if a["item"] in codes and a["planned"] and YEAR[0] <= a["planned"] <= YEAR[1]]
        approved = [a for a in mine if a["status"] in APPROVED]
        for n, a in enumerate(approved):
            put("hr_milestone_progress_credit", id=f"{i}k{a['id'][4:]}", credited_value=1, source_snapshot={}, credited_at=dt.datetime.now(dt.timezone.utc), activity_id=a["id"], rule_id=rules[a["item"]], reversed_reason="Checked again" if n == 0 else "", reversed_at=dt.datetime.now(dt.timezone.utc) if n == 0 else None)
        counts = [a for a in approved[1:] if not a["deleted"]]
        what = (lambda x: len({a["school"] for a in x})) if basis.startswith("UNIQUE") else len
        own = lambda who: [a for a in counts if a["partner"] is None and held.get(a["staff"]) in who]  # noqa: E731
        out["milestones"][title] = {"target": target, "verified": what(counts)}
        # Each month's own row keeps what was verified in it, as the app stores it.
        for who in CCEO + LEAD:
            team = [who] if who in CCEO else [who] + [c for c in CCEO if UNDER[c] == who]
            for start in starts:
                got = what([a for a in own(team) if start <= a["planned"] <= month_ends(start)])
                db.execute("UPDATE hr_milestone_period_target SET actual_value = %s, achievement_percentage = CASE WHEN planned_value > 0 THEN round(%s * 100.0 / planned_value, 2) ELSE 0 END WHERE id = %s", (got, got, f"{i}{who}{start:%m}"))
        for who in CCEO + LEAD:
            team = [who] if who in CCEO else [who] + [c for c in CCEO if UNDER[c] == who]
            goal = target // 5 * (1 if who in CCEO else len(team) - 1)
            got = what(own(team))
            out["people"][who][title] = {"target": goal, "verified": got, "share": round(got * 100 / goal, 2)}
    for x in [*out["people"].values()]:
        x["overall"] = round((x["Follow-up visits"]["share"] * 60 + x["Schools trained in literacy"]["share"] * 40) / 100, 2)
    visits, literacy = out["milestones"]["Follow-up visits"], out["milestones"]["Schools trained in literacy"]
    out["overall"] = round((round(visits["verified"] * 100 / 400, 2) * 60 + round(literacy["verified"] * 100 / 60, 2) * 40) / 100, 2)
    milestone("nummd", "numpr", "NUM_DRAFT", "Not agreed yet", 999, "schools", False, 9, 0)
    milestone("nummy", "numprlast", "NUM_LAST", "Last year's", 888, "schools", True, 9, 100)
    # The country report's own targets: one with months, one without, one of last year.
    for fy, key, annual, months in ((FY, "client_visit_staff", 240, [30, 30, 40] + [20] * 4 + [12] * 5), (FY, "loans", 60, None), (FY, "literacy_numeracy", 90, None), (LAST, "ssa_client", 999, None)):
        put("country_report_target", id=f"num{fy}{key}"[:30], fy=fy, key=key, annual_target=annual, monthly_targets={str(m + 1): v for m, v in enumerate(months)} if months else None, set_by_user_id=ia, set_by_role="ImpactAssessment")
    out["report"] = {"client_visit_staff": 240, "loans": 60, "literacy_numeracy": 90, "client_visit_staff to December": 100}
    # The months each CCEO was given: 5 visits and 1 meeting a month.
    areas = dict(db.execute("SELECT key, id FROM target_area").fetchall())
    for c in CCEO:
        for m in range(1, 13):
            for key, goal in (("school_visits", 5), ("cluster_meetings", 1)):
                put("monthly_personal_target", id=f"num{c}{key[:8]}{m}", user_id=PEOPLE[c]["user"], fy=FY, month_of_fy=m, target=goal, area_id=areas[key])
        put("target_ledger_dirty", owner_id=PEOPLE[c]["user"], fy=FY, marked_at=dt.datetime.now(dt.timezone.utc))
    months = {}
    for c in CCEO:
        mine = [a for a in acts if held.get(a["staff"]) == c and a["partner"] is None and not a["deleted"] and a["status"] in APPROVED and a["planned"] and YEAR[0] <= a["planned"] <= YEAR[1]]
        months[c] = {"visits": len([a for a in mine if "visit" in a["type"] or a["type"] == "in_school_support"]), "meetings": len([a for a in mine if a["type"].startswith("cluster_meeting")])}
    out["months"] = months
    return out


PARTS = {"region": region, "loans": loans, "targets": targets}

expected = json.load(open(sys.argv[2], encoding="utf-8"))
for name, part in PARTS.items():
    expected[name] = part()
    print(name, json.dumps(expected[name], default=str)[:3000])
db.commit()
json.dump(expected, open(sys.argv[2], "w"), indent=1, default=str)
