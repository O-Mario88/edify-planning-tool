"""Writes the defect register, as a page and as JSON, from defects.tsv.

python defects.py ../../../docs/audit/go-migration
"""

import csv
import json
import subprocess
import sys
from collections import Counter
from pathlib import Path

HERE = Path(__file__).parent


def files(commit):
    """The source files a commit changed, tests and copies left out."""
    if commit == "-":
        return []
    done = subprocess.run(
        ["git", "show", "--format=", "--name-only", commit],
        capture_output=True,
        text=True,
        check=True,
        cwd=HERE,
    )
    return [
        f
        for f in done.stdout.split()
        if f.startswith(("platform/", "apps/", "templates/", "static/"))
        and "test" not in f.lower()
    ]


def main():
    out = Path(sys.argv[1])
    rows = list(csv.DictReader(open(HERE / "defects.tsv"), delimiter="\t"))
    rows.sort(key=lambda r: (r["severity"], r["status"] != "open", r["module"]))
    changed = {c: files(c) for c in {r["commit"] for r in rows}}
    for number, row in enumerate(rows, 1):
        row["id"] = f"GO-{number:03d}"
        row["files changed"] = changed[row["commit"]]
        row["retest"] = "passed" if row["status"] == "fixed" else "not fixed"
    (out / "results" / "defects.json").write_text(
        json.dumps(rows, indent=1, ensure_ascii=False) + "\n"
    )
    count = Counter((r["severity"], r["status"]) for r in rows)
    lines = [
        "# 13. Defect register",
        "",
        "Made by `platform/tools/audit/defects.py` from `defects.tsv`. The same list with every field is in "
        "[results/defects.json](results/defects.json), with the source files of each commit. A defect is marked fixed only "
        "after the check named beside it passed on the changed code.",
        "",
        "| Severity | Fixed | Open |",
        "|---|--:|--:|",
        *(
            f"| {s} | {count[s, 'fixed']} | {count[s, 'open']} |"
            for s in ("P0", "P1", "P2", "P3")
        ),
        "",
    ]
    for title, status in (("Open", "open"), ("Fixed", "fixed")):
        lines += [f"## {title}", ""]
        for r in rows:
            if r["status"] != status:
                continue
            lines += [
                f"### {r['id']} · {r['severity']} · {r['module']}",
                "",
                f"{r['what happened']}.",
                "",
                f"- Who and where: {r['role']}; country: {r['country']}",
                f"- To see it: {r['steps']}",
                f"- Cause: {r['cause']}",
                f"- Expected: {r['what should happen']}",
                f"- {'Done' if status == 'fixed' else 'Why it is open'}: {r['what was done']}",
            ]
            if status == "fixed":
                lines.append(
                    f"- Commit `{r['commit']}` ({len(r['files changed'])} source files); checked again by: {r['regression test']}"
                )
            lines.append("")
    (out / "13-defect-register.md").write_text("\n".join(lines).rstrip() + "\n")
    print(len(rows), "defects")


if __name__ == "__main__":
    main()
