"""Write what each role may do, from the gateway's own permission table.

    python roles.py OUT_DIR

results/role-permissions.csv has a row for each permission and a column for
each role; the summary printed is the table in 04-role-permission-matrix.md.
"""

import csv
import json
import sys
from pathlib import Path

RBAC = (
    Path(__file__).resolve().parents[2]
    / "backend"
    / "internal"
    / "rbac"
    / "role_permissions.json"
)


def main():
    out = Path(sys.argv[1]) / "results"
    table = json.loads(RBAC.read_text())
    grants = {role: set(found) for role, found in table["grants"].items()}
    roles = sorted(grants)
    with open(out / "role-permissions.csv", "w", newline="") as file:
        writer = csv.writer(file)
        writer.writerow(["permission", *roles])
        for permission in sorted(table["permissions"]):
            writer.writerow(
                [permission, *("yes" if permission in grants[r] else "" for r in roles)]
            )
    opened = {}
    for row in csv.DictReader(open(out / "feature-matrix.csv")):
        for role in filter(None, row["roles seen using it"].split(", ")):
            opened[role] = opened.get(role, 0) + 1
    print(f"{len(roles)} roles, {len(table['permissions'])} permissions\n")
    print("| Role | Permissions held | Addresses it was seen using |\n|---|--:|--:|")
    for role in roles:
        print(f"| {role} | {len(grants[role])} | {opened.get(role, 0)} |")
    print(sorted(set(opened) - set(roles)))


main()
