#!/usr/bin/env python3
"""The same figure read five ways: from the records by a query written here,
from the page's tile, from the page's table, from its Leads' rows added up, and
from the file the page exports. Each must be the same.

Local copies with made-up data only: refuses a database whose name does not end
in _test and any gateway but this machine's.

    EDIFY_JWT_SECRET=... EDIFY_DATABASE_URL=postgresql://.../x_test \\
        python3 reconcile.py http://127.0.0.1:8090 results/reconciliation.json
"""

import base64
import hashlib
import hmac
import io
import json
import os
import re
import subprocess
import sys
import time
import urllib.parse
import urllib.request
import zipfile

GATEWAY, OUT = sys.argv[1], sys.argv[2]
DATABASE = os.environ["EDIFY_DATABASE_URL"]
if not re.search(r"/\w+_test$", DATABASE) or not re.match(
    r"http://(127\.0\.0\.1|localhost):", GATEWAY
):
    sys.exit("only a local copy whose database name ends in _test")


def sql(query):
    return subprocess.check_output(
        ["psql", DATABASE, "-XAtc", query], text=True
    ).strip()


def token(who):
    user, role = sql(
        f"SELECT id, active_role FROM \"user\" WHERE email = '{who}@edify.org'"
    ).split("|")
    now = int(time.time())
    part = lambda raw: base64.urlsafe_b64encode(raw).rstrip(b"=").decode()  # noqa: E731
    body = json.dumps(
        {"sub": user, "activeRole": role, "iat": now, "exp": now + 900}
    ).encode()
    head = part(b'{"alg":"HS256","typ":"JWT"}') + "." + part(body)
    return (
        head
        + "."
        + part(
            hmac.new(
                os.environ["EDIFY_JWT_SECRET"].encode(), head.encode(), hashlib.sha256
            ).digest()
        )
    )


def ask(who, url, body=None):
    headers = {
        "Authorization": "Bearer " + token(who),
        "Content-Type": "application/json",
    }
    return urllib.request.urlopen(
        urllib.request.Request(GATEWAY + url, body, headers), timeout=60
    ).read()


def page(who, path, query=None):
    body = json.dumps({"path": path, "query": query or {}}).encode()
    return json.loads(ask(who, "/edify.screens.v1.PageScreenService/GetPage", body))


def walk(node):
    if isinstance(node, dict):
        yield node
        for value in node.values():
            yield from walk(value)
    elif isinstance(node, list):
        for value in node:
            yield from walk(value)


def tile(answer, label):
    return next(
        (n["value"] for n in walk(answer) if n.get("label") == label and "value" in n),
        None,
    )


def of(answer):
    """N of a table's "Showing 1–50 of N"."""
    return next(
        (
            m[1].replace(",", "")
            for n in walk(answer)
            if (m := re.search(r"of ([\d,]+)", str(n.get("summary", ""))))
        ),
        None,
    )


def file_rows(who, target, sheet=None, **query):
    """How many records a file says it lists; of a workbook, one sheet's."""
    raw = ask(
        who,
        "/api/v1/quick-export?" + urllib.parse.urlencode({"target": target, **query}),
    )
    if raw[:2] == b"PK":
        book = zipfile.ZipFile(io.BytesIO(raw))
        said = " ".join(
            book.read(n).decode() for n in book.namelist() if n.endswith(".xml")
        )
        found = re.search(
            rf">Records in {sheet or 'this file'}<.*?<v>(\d+)</v>", said, re.S
        )
    else:
        found = re.search(r'Records in this file,"?([\d,]*\d)', raw.decode("utf-8-sig"))
    return found and found[1].replace(",", "")


def leads(answer, section, column):
    """A chart's Lead rows added up."""
    blocks = answer["blocks"]
    at = next(i for i, b in enumerate(blocks) if b.get("section") == section)
    rows = next(b["table"] for b in blocks[at + 1 :] if "table" in b)["rows"]
    return str(sum(int(r["cells"][column]["text"].replace(",", "")) for r in rows))


results = []


def check(figure, **ways):
    same = len({str(v) for v in ways.values()}) == 1 and None not in ways.values()
    results.append(
        {"figure": figure, "ways": ways, "result": "PASS" if same else "FAIL"}
    )
    print("PASS" if same else "FAIL", figure, ways)


core = page("cd", "/core-schools-oversight")
check(
    "Core and Champion schools",
    records=sql(
        "SELECT count(*) FROM school WHERE deleted_at IS NULL AND school_type IN ('core', 'champion') AND operational_status <> 'closed'"
    ),
    tile=tile(core, "Core Schools"),
    table=of(core),
)
check(
    "Clusters",
    records=sql("SELECT count(*) FROM cluster WHERE deleted_at IS NULL"),
    table=of(page("cd", "/clusters")),
    file=file_rows("cd", "/clusters", export="csv"),
)
# A cancelled loan was not lent, whatever amount its record still holds.
LENT = "status IN ('disbursed', 'active', 'fully_repaid', 'defaulted')"
lenders = next(
    b["table"]
    for b in page("cd", "/loans")["blocks"]
    if b.get("table", {}).get("columns", [{}])[0].get("label") == "Lending partner"
)
lent = [
    sum(int(re.sub(r"\D", "", r["cells"][i]["text"])) for r in lenders["rows"])
    for i in (1, 2, 3)
]
check(
    "Loans on record",
    records=sql("SELECT count(*) FROM bt_mfi_loan WHERE deleted_at IS NULL"),
    lenders_added=lent[0],
    file=file_rows("cd", "/loans/export.xlsx", sheet="Processed loans"),
)
check(
    "Loans paid out",
    records=sql(
        "SELECT count(*) FROM bt_mfi_loan WHERE deleted_at IS NULL AND " + LENT
    ),
    lenders_added=lent[1],
)
check(
    "Money lent out",
    records=sql(
        "SELECT sum(disbursed_amount)::bigint FROM bt_mfi_loan WHERE deleted_at IS NULL AND "
        + LENT
    ),
    lenders_added=lent[2],
)
check(
    "Schools waiting to be planned (Planning)",
    table=of(page("cd", "/planning")),
    file=file_rows("cd", "/planning", export="csv"),
)
oversight = page("cd", "/country-planning-oversight/")
people = next(
    b["table"]
    for b in oversight["blocks"]
    if b.get("table", {}).get("columns", [{}])[0].get("label") == "Name"
)
total = people["rows"][0]["cells"]
check(
    "Visits planned in the country this year",
    country_row=re.sub(r"\D.*", "", total[1]["text"].replace(",", "")),
    leads_added=leads(oversight, "Visits Planned Against Target by Program Lead", 2),
)

json.dump(results, open(OUT, "w"), indent=1)
sys.exit(any(r["result"] == "FAIL" for r in results))
