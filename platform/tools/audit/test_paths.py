"""Which of the old application's addresses the Go tests use, and in which test.

Reads the addresses written in the integration tests, an id joined in by a
variable read as any id, and matches them with the old application's routes.
"""

import re
import sys
from collections import defaultdict
from pathlib import Path

JOINED = re.compile(r'"\s*\+\s*[^"+\n]+(?:\([^"\n]*\))?\s*\+\s*"')
TAIL = re.compile(r'(/[^"\n]*)"\s*\+\s*[A-Za-z_][^",\n]*')


def used(folder):
    """Address to the tests that write it."""
    found = defaultdict(set)
    for file in sorted(Path(folder).rglob("*_test.go")):
        text = file.read_text()
        name = ""
        for line in text.splitlines():
            begins = re.match(r"func (Test\w+)\(", line)
            if begins:
                name = begins[1]
            elif line.startswith("func "):
                name = name or file.stem
            line = JOINED.sub("ID1", line)
            line = TAIL.sub(r'\1ID1"', line)
            for path in re.findall(r'"(/[A-Za-z0-9_\-./%]*)', line):
                found[path.rstrip("/") or "/"].add(name or file.stem)
    return found


def pattern(route):
    text = re.sub(r"<int:[^>]+>", r"(?:\\d+|ID1)", route.rstrip("/"))
    text = re.sub(r"<[^>]+>", r"[^/]+", text)
    return re.compile(text + "/?")


def evidence(routes, folder):
    found = used(folder)
    out = {}
    for route in routes:
        match = pattern(route)
        out[route] = sorted(
            {t for path, tests in found.items() if match.fullmatch(path) for t in tests}
        )
    return out


if __name__ == "__main__":
    for path, tests in sorted(used(sys.argv[1]).items()):
        print(path, ", ".join(sorted(tests)[:3]), sep="\t")
