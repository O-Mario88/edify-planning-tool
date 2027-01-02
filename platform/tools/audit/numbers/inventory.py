#!/usr/bin/env python3
"""Make the register of every number from what crawl.py read.

    python3 inventory.py figures.json builders.txt registry.json register.csv

builders.txt has "path package" lines: the Go package that answered each
address. registry.json is METRIC_REGISTRY of apps.core.metrics.registry as a
list, each entry through dataclasses.asdict. A figure whose name has
no entry there is written with empty definition fields, never a guessed one.
"""

import csv
import json
import re
import sys
from collections import Counter, defaultdict
from pathlib import Path

figures = json.load(open(sys.argv[1], encoding="utf-8"))
builder = {}  # An address can be drawn by one package for one role and another for the next.
for line in open(sys.argv[2], encoding="utf-8").read().splitlines():
    builder.setdefault(line.rsplit(" ", 1)[0], []).append(line.rsplit(" ", 1)[1])
defined = defaultdict(list)
for m in json.load(open(sys.argv[3], encoding="utf-8")):
    defined[m["label"].lower()].append(m)
checks = (Path(__file__).parent / "check.py").read_text(encoding="utf-8")
CHECKED = set(re.findall(r'"(/[^"]*)",\s*"([^"]+)"', checks))


def package(path):
    """The package that answered the address, whichever record it named."""
    at = re.compile(
        "/".join(
            "[^/]+" if x == ":id" else re.escape(x) for x in path.rstrip("/").split("/")
        )
        + "/?"
    )
    return "; ".join(
        sorted({b for p, found in builder.items() if at.fullmatch(p) for b in found})
    )


own = lambda path: re.sub(  # noqa: E731
    r"(?<=[/-])(num|cm)\w*\d\w*", ":id", path
)
KINDS = {
    "tile": "tile",
    "fact": "fact",
    "meter": "bar with a number",
    "chart": "chart series",
    "count": "list count",
    "pager": "list count",
    "column": "table column",
}


def unit(value):
    if re.search(r"UGX|USD|KES|RWF", value):
        return "money"
    if "%" in value:
        return "percent"
    if re.search(r"\d ?(h|hrs|hours|min|days?)\b", value):
        return "time"
    if re.search(
        r"\d{4}-\d\d|(Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)[a-z]* \d|\d (Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)",
        value,
    ):
        return "date"
    if re.search(r"\d\.\d", value):
        return "score or average"
    return "count"


rows = defaultdict(
    lambda: {
        "roles": set(),
        "values": Counter(),
        "href": False,
        "title": "",
        "path": "",
    }
)
for reader in figures:
    for page in reader["pages"]:
        path, _, view = page["shape"].partition("?")
        for f in page["figures"]:
            label = (
                re.sub(r"\bnum\w+|\b\d[\d,.]*\b", "#", f["label"])
                if f["kind"] in ("fact", "chart", "meter")
                else f["label"]
            )
            r = rows[
                own(path),
                view,
                KINDS[f["kind"]],
                f["block"] if ":id" not in own(path) else "",
                label,
            ]
            r["roles"].add(reader["role"])
            r["values"][unit(f["value"])] += 1
            r["href"] |= bool(f["href"])
            r["title"], r["path"] = (
                page["title"] if ":id" not in own(path) else "",
                path,
            )

HEAD = "ID,Name,Shown as,Module (Go package),Page,View,Section,Roles that saw it,Unit,Opens its records,Definition ID,Definition,Source,Numerator,Denominator,Included,Excluded,Date basis,Period,Reach,Refreshed by,Status".split(
    ","
)
totals = Counter()
with open(sys.argv[4], "w", newline="", encoding="utf-8") as out:
    w = csv.writer(out)
    w.writerow(HEAD)
    for n, ((path, view, kind, block, label), r) in enumerate(sorted(rows.items()), 1):
        found = defined.get(label.lower(), [])
        home = path.strip("/").split("/")[0].replace("-", "_")
        m = next(
            (x for x in found if x["owner_page"].startswith(home)),
            found[0] if len(found) == 1 else None,
        )
        several = len(found) > 1 and m is None
        status = (
            "Checked against the right answer"
            if any(
                p.partition("?")[0].rstrip("/") == path and name == label
                for p, name in CHECKED
            )
            else "Listed only"
        )
        totals[status] += 1
        totals[
            "one definition" if m else "several" if several else "no definition", kind
        ] += 1
        get = (
            lambda k: ""
            if not m
            else "; ".join(m[k])
            if isinstance(m[k], list)
            else str(m[k] or "")
        )  # noqa: B023, E731
        w.writerow(
            [
                f"MET-{n:05d}",
                label,
                kind,
                package(path),
                path,
                view,
                block,
                "; ".join(sorted(r["roles"])),
                r["values"].most_common(1)[0][0],
                "yes" if r["href"] else "",
                get("key") or ("; ".join(x["key"] for x in found) if several else ""),
                get("definition"),
                get("source_models"),
                get("numerator"),
                get("denominator"),
                get("included_statuses"),
                get("excluded_statuses"),
                get("date_basis"),
                get("period"),
                get("scope"),
                get("refresh_events"),
                status,
            ]
        )
for key, count in sorted(totals.items(), key=str):
    print(count, key)
print(
    len(rows),
    "figures on",
    len({k[0] for k in rows}),
    "pages,",
    len({k[4] for k in rows}),
    "names",
)
