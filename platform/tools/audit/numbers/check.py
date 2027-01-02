#!/usr/bin/env python3
"""Compare the figures crawl.py read with the answers dataset.py worked out.

    python3 check.py figures.json expected.json

With the records of more.py added (loans, targets, projects, online learning,
people and money), those are checked as well.

The answers come from the made-up records themselves, not from the
application's own queries. Prints each comparison and fails when one differs,
or when a figure the list names is no longer on its page.
"""

import json
import re
import sys

figures, expected = (json.load(open(p, encoding="utf-8")) for p in sys.argv[1:3])
E = expected["country"]
# Shown short, as the strips do.
short = lambda n: f"UGX {n / 1e6:g}M" if n >= 1_000_000 else f"UGX {n:,}"  # noqa: E731
share = lambda n, of: f"{n * 100 / of:.0f}%"  # noqa: E731

MORE = "region" in expected
# Partner work an invoice was paid for is verified, and no longer unpaid.
PAID = sum(p["paid"] for p in expected["money"]["partners"].values()) // 50_000 if MORE else 0  # fmt: skip


def pages_of(who, start, label, value):
    """The addresses of the pages that show this figure (made-up ids differ)."""
    return [
        p["url"]
        for r in figures
        if r["email"].startswith(who + "@")
        for p in r["pages"]
        if p["url"].startswith(start)
        and any(f["label"] == label and f["value"] == value for f in p["figures"])
    ] or [start]


# The page has the figure once for each priority; one of them is the answer.
ANY = None
LEADERS = ("cd", "ia", "rvp")
CHECKS = [
    # who reads it, page, figure, the right answer, what else its note says
    *((who, "/reports", "School Visits", E["visits approved"], "") for who in LEADERS),
    *(
        (who, "/reports", "Trainings Delivered", E["trainings approved"], "")
        for who in LEADERS
    ),
    *(
        (who, "/reports", "SSA Activities", E["assessed this year"], "")
        for who in LEADERS
    ),
    *((who, "/reports", "Cluster Meetings", E["meetings done"], "") for who in LEADERS),
    *(
        (
            who,
            "/team-planning-oversight/",
            "Country Planned Activities",
            E["activities planned"],
            "",
        )
        for who in LEADERS
    ),
    *(
        (
            who,
            "/team-planning-oversight/",
            "Partner Awaiting Schedule",
            E["handed to partners, undated"],
            "",
        )
        for who in LEADERS
    ),
    *(
        (
            who,
            "/team-planning-oversight/",
            "Awaiting Verification",
            E["activities done"] - E["activities approved"],
            f"{E['activities approved'] - PAID} verified",
        )
        for who in LEADERS
    ),
    *(
        (
            who,
            "/partner-oversight/",
            "Partner Work Scheduled",
            E["activities planned"] - 347,
            "",
        )
        for who in LEADERS
    ),
    *(
        (
            who,
            "/partner-oversight/",
            "Handovers Yet To Schedule",
            E["handed to partners, undated"],
            "",
        )
        for who in LEADERS
    ),
    *(
        (who, "/country-map/", "Schools In Portfolio", E["schools"], "")
        for who in LEADERS
    ),
    (
        "cd",
        "/planning-monitor/",
        "Visits Planned Against Target",
        "10.1%",
        f"of {E['staff capacity']:,}",
    ),
    ("cd", "/planning-monitor/", "Schools Handed To Partners", 220, "170 dated"),
    ("coordinator", "/partners", "Partner Activities Scheduled", 170, ""),
    (
        "coordinator",
        "/partners",
        "Partner Activities Yet to Schedule",
        E["handed to partners, undated"],
        "",
    ),
    ("coordinator", "/partners", "High-Risk Partner Delays", 20, ""),
    *(
        (who, "/reports", "Partner Activities", E["partner work approved"], "")
        for who in LEADERS
    ),
    *(
        (
            who,
            "/country-map/",
            "Schools With A Plan",
            share(E["schools with planned work"], E["schools"]),
            f"{E['schools with planned work']} of 500",
        )
        for who in LEADERS
    ),
    *(
        (
            who,
            "/country-map/",
            "Schools With No Plan",
            E["schools with no planned work"],
            "",
        )
        for who in LEADERS
    ),
    (
        "admin",
        "/core-schools",
        "Visits Scheduled",
        f"{E['core visits planned']} / {E['core visits required']}",
        "55%",
    ),
    (
        "admin",
        "/core-schools",
        "Trainings Scheduled",
        f"{E['core trainings planned']} / 400",
        "5%",
    ),
    ("admin", "/core-schools", "Top performing region", "7.2/10", "0.0"),
    ("admin", "/core-schools", "Avg. Core Assessment Score", "7.2/10", ""),
    *(
        (who, "/budget", "Requested", short(E["asked"]), "")
        for who in ("cd", "rvp", "accountant")
    ),
    *(
        (who, "/budget", "Disbursed", short(E["paid out"]), "33% of requested")
        for who in ("cd", "rvp", "accountant")
    ),
    *(
        (who, "/budget", "Accounted", short(E["accounted"]), "")
        for who in ("cd", "rvp", "accountant")
    ),
    *(
        (who, "/budget", "Returned", short(E["returned"]), "")
        for who in ("cd", "rvp", "accountant")
    ),
    ("ia", "/ia/dashboard/", "Schools With Paired Confirmed SSAs", "160 / 500", ""),
    (
        "ia",
        "/ia/dashboard/",
        "Schools Improved (Share of Measured)",
        share(E["improved"], 160),
        "60 of 160",
    ),
    (
        "ia",
        "/ia/dashboard/",
        "Schools Declined (Share of Measured)",
        share(E["declined"], 160),
        "60 of 160",
    ),
    ("pl1", "/dashboard", "Trainings Delivered", 28, "of 43 planned"),
    *(
        (
            c,
            "/my-plan",
            "Cluster Meetings Scheduled This Period",
            expected[c]["meetings planned"],
            "",
        )
        for c in ("cceo1",)
    ),
    *(
        (
            c,
            "/my-plan",
            "Trainings Scheduled This Period",
            expected[c]["trainings planned"],
            "",
        )
        for c in ("cceo1",)
    ),
    *(
        (
            c,
            "/my-plan",
            "My Activities Planned This Financial Year",
            expected[c]["activities planned"] - expected[c]["partner visits planned"],
            "",
        )
        for c in ("cceo1",)
    ),
]

# The regional roles' own pages, which differ once the country is in a region.
if not MORE:
    CHECKS += [
        (
            "rvp",
            "/dashboard",
            "Teachers Trained",
            E["teacher attendances, approved"],
            "",
        ),
        (
            "rvp",
            "/dashboard?fy=2027&view=operations",
            "Schools Reached",
            E["schools reached, approved"],
            "",
        ),
        (
            "rvp",
            "/dashboard?fy=2027&view=operations",
            "Learners Impacted",
            E["learners of schools reached"],
            "",
        ),
        (
            "rvp",
            "/dashboard?fy=2027&view=operations",
            "No Training",
            E["schools never trained"],
            "",
        ),
        (
            "regional-lead",
            "/dashboard",
            "Region Planned Activities",
            E["activities planned"],
            "347 staff · 170 partner",
        ),
    ]
else:
    L, T, P, O, H, M = (  # noqa: E741
        expected[k]
        for k in ("loans", "targets", "projects", "learning", "people", "money")
    )
    lent = lambda n: f"UGX {n / 1e6:.1f}M"  # noqa: E731
    part = lambda n, of: f"{n * 100 / of:.1f}%"  # noqa: E731
    bt, year = "business-transformation", L["this year"]
    fund = P["ECC"], P["DIP"]
    gear, ever = P["edtech"]["all"], O["all"]
    weeks = M["weeks"]
    CHECKS += [
        ("rvp", "/dashboard", "SSA improvement", f"+{E['average change']}", "160 schools compared, 60 improved"),
        ("rvp", "/dashboard", "Budget utilization", part(E["paid out"], E["asked"]), "requested"),
        ("rvp", "/regional/work-plan", "Planned", E["activities planned"], ""),
        ("rvp", "/regional/work-plan", "Verified", E["activities approved"], ""),
        ("rvp", "/regional/work-plan", "Overdue", E["late, not started"], ""),
        ("rvp", "/regional/programs", "Teachers and leaders", E["teacher attendances, approved"] + E["leader attendances, approved"], ""),
        ("rvp", "/regional/programs", "Training coverage", part(E["schools trained, approved"], E["schools"]), ""),
        ("rvp", "/regional/budget", "Paid out", f"UGX {E['paid out']:,}", ""),
        ("rvp", "/regional/impact", "Teachers trained", E["teacher attendances, approved"], ""),
        # Loans
        (bt, "/business-transformation/overview", "Schools financed", L["schools"], f"{L['loans']} loans paid out"),
        (bt, "/business-transformation/overview", "Principal left", lent(L["left"]), ""),
        (bt, "/business-transformation/overview", "Overdue", lent(L["overdue"]), f"{L['late']} loans"),
        (bt, "/business-transformation/overview", "Paid out", lent(L["paid out"]), ""),
        (bt, "/business-transformation/overview", "Collected of what was due", share(L["collected"], L["due"]), ""),
        (bt, "/business-transformation/overview", "Use checked at the school", f"{L['use seen']} of {L['use due']}", ""),
        (bt, "/business-transformation", "Value Disbursed", f"UGX {year['paid out'] / 1e6:.2f}M", ""),
        (bt, "/business-transformation", "Schools Financed", year["schools"], ""),
        *(
            (bt, page, "Active loans", x["active"], "")
            for name, x in L["lenders"].items()
            for page in pages_of(bt, "/loans/lenders/", "Principal left", lent(x["left"]))
            if x["loans"]
        ),
        ("rvp", "/regional/business-transformation", "Loans disbursed", year["loans"], ""),
        ("rvp", "/regional/business-transformation", "EdTech loans", year["edtech"], ""),
        # Targets
        ("rvp", "/regional/performance", "Regional performance", f"{T['overall']:.1f}%", ""),
        ("rvp", "/regional/countries/ug", "Priorities achieved", f"{T['overall']:.1f}%", ""),
        ("pl1", "/my-targets", "In this scope", len(T["milestones"]), ANY),
        ("cceo1", "/my-targets", "In this scope", len(T["milestones"]), ANY),
        # The average of the three officers' quarters: 142%, 278% and 473%.
        ("pl1", "/team-targets", "Current quarter", "298%", ""),
        # Special projects and technology
        ("cd", "/projects/monitoring", "Schools", sum(p["schools"] for p in fund), ""),
        ("cd", "/projects/monitoring", "Schools planned", f"{sum(p['schools planned'] for p in fund)} / {sum(p['schools'] for p in fund)}", ""),
        ("cd", "/projects/monitoring", "Schools delivered", sum(p["schools delivered"] for p in fund), ""),
        ("coordinator", "/projects", "Activities in My Plan", sum(p["live"] for p in fund), ""),
        ("rvp", "/regional/edtech", "Schools with technology", gear["schools"], ""),
        ("rvp", "/regional/edtech", "Devices", gear["units"], f"{part(gear['working'], gear['checked units'])} working"),
        ("cd", "/edtech/workspace", "Devices working", part(gear["working"], gear["checked units"]), ""),
        # Online learning
        ("online-training", "/dashboard", "Teachers registered", ever["registered"], ""),
        ("online-training", "/dashboard", "Teachers onboarded", f"{ever['onboarded']} of {ever['approved']}", ""),
        ("online-training", "/dashboard", "Active teachers", ever["active"], f"{ever['unknown']} have no recent data"),
        ("online-training", "/dashboard", "Teachers completed", ever["completed"], f"{ever['certified']} certificates"),
        ("online-training", "/dashboard", "Schools represented", ever["schools"], ""),
        ("online-training", "/dashboard", "Students potentially reached", ever["learners"], ""),
        # People
        ("hr", "/performance-reviews", "Reviews", H["reviews"]["reviews"], ""),
        ("hr", "/performance-reviews", "Completed", H["reviews"]["completed"], ""),
        ("hr", "/performance-reviews", "Overdue", H["reviews"]["overdue"], ""),
        ("hr", "/cpd-learning", "Total Annual PD Allocation", f"USD {H['courses']['allocation'] // 100:,}", ""),
        ("hr", "/cpd-learning", "Funds Committed", f"USD {H['courses']['asked and alive'] // 100:,}", ""),
        # Money
        ("pl1", "/fund-approvals", "Awaiting Your Approval", f"UGX {weeks['submitted_to_pl']['total'] // 1000}K", "1 request"),
        ("cd", "/partner-oversight/", "Partner Payments Pending", E["partner work approved"] - PAID, ""),
        ("accountant", "/budgets/overview", "Requested Budget", f"UGX {E['asked']:,}", ""),
        ("accountant", "/budgets/overview", "Disbursed Amount", f"UGX {E['paid out']:,}", ""),
    ]  # fmt: skip


wrong = 0
for who, page, label, answer, note in CHECKS:
    seen = [
        f
        for r in figures
        if r["email"].startswith(who + "@")
        for p in r["pages"]
        if p["url"] == page
        for f in p["figures"]
        if f["kind"] in ("tile", "fact", "count") and f["label"] == label
    ]
    right = [
        re.sub(r",(?=\d{3})", "", f["value"]) == re.sub(r",(?=\d{3})", "", str(answer))
        and (note or "") in f["note"]
        for f in seen
    ]
    ok = any(right) if note is ANY else bool(right) and all(right)
    wrong += not ok
    got = (
        "; ".join(sorted({f"{f['value']} ({f['note']})" for f in seen}))
        or "not on the page"
    )
    print(
        f"{'ok   ' if ok else 'WRONG'} {who:<11} {page:<27} {label:<42} right: {answer!s:<10} shown: {got}"
    )
print(f"{len(CHECKS) - wrong} of {len(CHECKS)} figures are right")
sys.exit(1 if wrong else 0)
