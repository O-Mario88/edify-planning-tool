"""Turns the log of what the server tests asked for into suite.tsv: for each
address of the old application, how often a drawer opened and a save was kept.

    python suite_paths.py exercised.txt

The log is one line a call: procedure, path, form, answered, saved.
"""

import csv
import re
import sys
from collections import Counter
from pathlib import Path

HERE = Path(__file__).parent


def main():
    routes = [
        r["route"] for r in csv.DictReader(open(HERE / "inventory.tsv"), delimiter="\t")
    ]
    # An address with no id in it is tried first, then the one with the fewest.
    routes.sort(key=lambda r: (r.count("<"), -len(r)))
    match = [
        (re.compile(re.sub(r"<[^>]+>", "[^/]+", r.rstrip("/")) + "/?"), r)
        for r in routes
    ]
    opened, saved, other = Counter(), Counter(), Counter()
    for line in open(sys.argv[1]):
        call, path, form, ok, kept = line.rstrip("\n").split("\t")
        if "Drawer" not in call or ok != "true":
            continue
        # A form on a page names the address it is sent to.
        path = (form if form.startswith("/") else path).split("?")[0]
        route = next((r for rule, r in match if rule.fullmatch(path)), None)
        if route is None:
            other[re.sub(r"/[a-z0-9]{20,}|/[0-9a-f-]{36}", "/*", path)] += (
                kept == "true"
            )
            continue
        opened[route] += call.endswith("GetDrawer")
        saved[route] += kept == "true"
    with open(HERE / "suite.tsv", "w") as out:
        out.write("route\tdrawers opened\tsaves kept\n")
        for route in sorted(opened.keys() | saved.keys()):
            out.write(f"{route}\t{opened[route]}\t{saved[route]}\n")
    print(
        sum(1 for v in saved.values() if v),
        "addresses saved,",
        len(opened.keys() | saved.keys()),
        "reached",
    )
    print(
        "at addresses of Go's own:",
        *(f"{p} {n}" for p, n in other.most_common(60) if n),
        sep="\n  ",
    )


if __name__ == "__main__":
    main()
