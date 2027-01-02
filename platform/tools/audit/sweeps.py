#!/usr/bin/env python3
"""The web and phone sweeps' logs as one machine-readable summary.

python3 sweeps.py <web logs...> -- <phone logs...> > results/sweeps.json
"""

import json
import re
import sys

split = sys.argv.index("--")
web, phone = sys.argv[1:split], sys.argv[split + 1 :]
out = {
    "web": {"loads": 0, "by_role": {}, "findings": []},
    "phone": {"screens": 0, "by_role": {}, "findings": []},
}
loads = {}
for name in web:  # a later log of a role stands for its earlier ones
    logs = {}
    for line in open(name):
        found = re.match(
            r"(.+?) (phone|tablet|desktop)( \d+)? (/\S*) (.*)", line.strip()
        )
        if found:
            logs.setdefault(found[1], []).append((line.strip()[:300], found[5]))
    loads.update(logs)
for role, lines in loads.items():
    out["web"]["loads"] += len(lines)
    out["web"]["by_role"][role] = len(lines)
    out["web"]["findings"] += [line for line, said in lines if said != "ok"]
seen = {}
for name in phone:  # a later log of a role stands for its earlier ones
    logs = {}
    for line in open(name):
        parts = [part.strip() for part in line.split(" | ", 2)]
        if len(parts) == 3:
            logs.setdefault(parts[0], {})[parts[1]] = parts[2]
    seen.update(logs)
for role, screens in seen.items():
    out["phone"]["by_role"][role] = len(screens)
    out["phone"]["screens"] += len(screens)
    out["phone"]["findings"] += [
        f"{role} | {screen} | {said}"
        for screen, said in screens.items()
        if said != "ok"
    ]
json.dump(out, sys.stdout, indent=1)
