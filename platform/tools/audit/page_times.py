#!/usr/bin/env python3
"""How long a page takes in a browser: from the click on its address to its
content standing still, three times each, one person at a time.

    SWEEP_PASSWORD=... python3 page_times.py http://localhost:3000 results/page-times.json

Needs the built web app over a local copy with made-up data.
"""

import json
import os
import statistics
import sys
import time
from pathlib import Path

from playwright.sync_api import sync_playwright

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "ui-sweep"))
import sweep  # noqa: E402

WEB, OUT = sys.argv[1], sys.argv[2]
# The brief's own limits: a page 1 s, My Plan 1.5 s, a dashboard 2 s.
PAGES = {
    "CCEO": {
        "/home": 1000,
        "/my-plan": 1500,
        "/planning": 1000,
        "/schools": 1000,
        "/my-targets": 1000,
        "/todos": 1000,
    },
    "Program Lead": {
        "/dashboard": 2000,
        "/fund-approvals": 1000,
        "/team-planning-oversight": 1000,
    },
    "CountryDirector": {
        "/country-planning-oversight": 2000,
        "/budget": 1000,
        "/reports": 1000,
    },
    "RegionalVicePresident": {"/dashboard": 2000},
    "Accountant": {"/disbursements": 1000, "/accounts/batch-payments": 1000},
    "ImpactAssessment": {"/ia/dashboard": 2000, "/ia/verification": 1000},
    "HumanResources": {"/dashboard": 2000, "/leave/approvals": 1000},
}
out = []
with sync_playwright() as pw:
    browser = pw.chromium.launch()
    for role, pages in PAGES.items():
        context = browser.new_context(viewport={"width": 1440, "height": 900})
        page = context.new_page()
        sweep.sign_in(page, WEB, sweep.ACCOUNTS[role], os.environ["SWEEP_PASSWORD"])
        for path, limit in pages.items():
            took = []
            for _ in range(3):
                begun = time.perf_counter()
                page.goto(WEB + path, wait_until="load")
                page.wait_for_function(
                    "document.querySelector('main')?.innerText.trim().length > 60"
                )
                took.append(round((time.perf_counter() - begun) * 1000))
            row = {
                "role": role,
                "page": path,
                "ms": took,
                "median_ms": statistics.median(took),
                "limit_ms": limit,
            }
            row["result"] = "PASS" if row["median_ms"] <= limit else "OVER"
            out.append(row)
            print(row["result"], role, path, took, "limit", limit, flush=True)
        context.close()
json.dump(out, open(OUT, "w"), indent=1)
