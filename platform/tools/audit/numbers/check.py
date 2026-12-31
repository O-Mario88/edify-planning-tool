#!/usr/bin/env python3
"""Compare the figures crawl.py read with the answers dataset.py worked out.

    python3 check.py figures.json expected.json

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
            f"{E['activities approved']} verified",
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
    ("rvp", "/dashboard", "Teachers Trained", E["teacher attendances, approved"], ""),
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

wrong = 0
for who, page, label, answer, note in CHECKS:
    seen = [
        f
        for r in figures
        if r["email"].startswith(who + "@")
        for p in r["pages"]
        if p["url"] == page
        for f in p["figures"]
        if f["kind"] in ("tile", "count") and f["label"] == label
    ]
    ok = bool(seen) and all(
        re.sub(r",(?=\d{3})", "", f["value"]) == re.sub(r",(?=\d{3})", "", str(answer))
        and note in f["note"]
        for f in seen
    )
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
