#!/usr/bin/env python3
"""How fast the pages that count answer, and whether their numbers hold.

    EDIFY_JWT_SECRET=... EDIFY_DATABASE_URL=postgresql://.../big_test \\
        python3 load.py http://127.0.0.1:8190 [readers at once ...]

Each page is asked for alone first, then by many readers at once. Every answer
of a page must show the same figures as the first. Made-up data only.
"""

import json
import statistics
import sys
import time
from concurrent.futures import ThreadPoolExecutor

import crawl

PAGES = [
    ("cd", "/reports"),
    ("cd", "/team-planning-oversight/"),
    ("cd", "/planning-monitor/"),
    ("cd", "/partner-oversight/"),
    ("cd", "/country-map/"),
    ("cd", "/dashboard"),
    ("ia", "/ia/dashboard/"),
    ("rvp", "/dashboard"),
    ("pl1", "/dashboard"),
    ("pl1", "/team-planning-oversight/"),
    ("cceo1", "/my-plan"),
    ("cceo1", "/planning"),
    ("cceo1", "/core-schools"),
    ("accountant", "/budget"),
    ("coordinator", "/partners"),
]
readers = {who: crawl.Reader(f"{who}@edify.org") for who in {w for w, _ in PAGES}}


def ask(job):
    who, url = job
    start = time.monotonic()
    answer = readers[who].page(url)
    took = (time.monotonic() - start) * 1000
    failed = answer.get("said") or answer.get("error") or answer.get("failed")
    tiles = [
        (f[1], f[2]) for f in crawl.figures(answer.get("blocks", [])) if f[0] == "tile"
    ]
    return job, took, tiles, failed


first = {}
print(f"{'page':<42} {'alone, ms':>10} {'again, ms':>10}")
for job in PAGES:
    _, cold, tiles, failed = ask(job)
    _, warm, again, _ = ask(job)
    first[job] = tiles
    print(
        f"{job[0] + ' ' + job[1]:<42} {cold:>10.0f} {warm:>10.0f}  {failed or ''}{'' if tiles == again else 'FIGURES CHANGED'}"
    )
for many in map(int, sys.argv[2:]):
    jobs = [PAGES[n % len(PAGES)] for n in range(many * 3)]
    start = time.monotonic()
    with ThreadPoolExecutor(many) as pool:
        answers = list(pool.map(ask, jobs))
    took = sorted(a[1] for a in answers)
    print(
        json.dumps(
            {
                "readers at once": many,
                "answers": len(answers),
                "failed": sum(bool(a[3]) for a in answers),
                "figures that differ": sum(
                    a[2] != first[a[0]] for a in answers if not a[3]
                ),
                "median ms": round(statistics.median(took)),
                "95th ms": round(took[int(len(took) * 0.95)]),
                "a second": round(len(answers) / (time.monotonic() - start)),
            }
        )
    )
