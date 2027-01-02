#!/usr/bin/env python3
"""Read every page of the application as every role, and list every number on it.

    EDIFY_JWT_SECRET=... EDIFY_DATABASE_URL=postgresql://.../x_test \\
        python3 crawl.py http://127.0.0.1:8190 figures.json

Follows each role's menu, then the tabs, link tabs and tile links of each page.
A figure is one place that shows a number: a tile, fact, meter, bar, count,
pager or a table's column. Local copies with made-up data only.
"""

import base64
import hashlib
import hmac
import json
import os
import re
import subprocess
import sys
import threading
import time
import urllib.parse
import urllib.request
from concurrent.futures import ThreadPoolExecutor

GATEWAY = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:8190"
DATABASE = os.environ["EDIFY_DATABASE_URL"]
if not re.search(r"/\w+_test$", DATABASE) or not re.match(
    r"http://(127\.0\.0\.1|localhost):", GATEWAY
):
    sys.exit("only a local copy whose database name ends in _test")

NUMBER = re.compile(r"\d")
IDS = re.compile(r"/(?:[0-9a-z]{20,}|[0-9a-f-]{36}|\d+)(?=/|$)")
SAVES = re.compile(r"/(export|download|print|logout|preview)\b|\.(csv|xlsx|pdf)$")


def sql(query):
    return subprocess.check_output(
        ["psql", DATABASE, "-XAtc", query], text=True
    ).strip()


def token(user, role):
    now = int(time.time())
    part = lambda raw: base64.urlsafe_b64encode(raw).rstrip(b"=").decode()  # noqa: E731
    body = json.dumps(
        {"sub": user, "activeRole": role, "iat": now, "exp": now + 3600}
    ).encode()
    head = part(b'{"alg":"HS256","typ":"JWT"}') + "." + part(body)
    key = os.environ["EDIFY_JWT_SECRET"].encode()
    return head + "." + part(hmac.new(key, head.encode(), hashlib.sha256).digest())


class Reader:
    """One signed-in person."""

    def __init__(self, email):
        user, self.role = sql(
            f"SELECT id, active_role FROM \"user\" WHERE email = '{email}'"
        ).split("|")
        self.user, self.token = user, token(user, self.role)

    def ask(self, service, method, body):
        request = urllib.request.Request(
            f"{GATEWAY}/edify.screens.v1.{service}/{method}",
            json.dumps(body).encode(),
            {
                "Authorization": "Bearer " + self.token,
                "Content-Type": "application/json",
            },
        )
        try:
            return json.loads(urllib.request.urlopen(request, timeout=60).read())
        except urllib.error.HTTPError as error:
            return {"failed": error.code, "said": error.read().decode()[:300]}
        except Exception as error:  # noqa: BLE001
            return {"failed": 0, "said": str(error)}

    def page(self, url, desktop=True):
        path, _, query = url.partition("?")
        return self.ask(
            "PageScreenService",
            "GetPage",
            {
                "path": path,
                "query": dict(urllib.parse.parse_qsl(query)),
                "desktop": desktop,
            },
        )

    def menu(self):
        nav, out = self.ask("NavigationService", "GetNavigation", {}), []

        def item(x):
            out.append(x.get("url", ""))
            for child in x.get("pages", []):
                item(child)

        for x in nav.get("bottom", []) + nav.get("account", []):
            item(x)
        for section in nav.get("sections", []):
            for x in section.get("items", []):
                item(x)
        return [u for u in dict.fromkeys(out) if u.startswith("/")]


def figures(node, where=""):
    """Every number of a page: (kind, label, value, note, href)."""
    if isinstance(node, list):
        for x in node:
            yield from figures(x, where)
        return
    if not isinstance(node, dict):
        return
    if "strip" in node:
        at = node["strip"].get("title") or where
        for m in node["strip"].get("metrics", []):
            yield (
                "tile",
                m.get("label", ""),
                m.get("value", ""),
                m.get("helper", "") or m.get("note", ""),
                m.get("href", ""),
                at,
            )
        return
    if "table" in node:
        t = node["table"]
        at = t.get("title") or where
        if t.get("count"):
            yield "count", at, t["count"], "", "", at
        if t.get("pager", {}).get("summary"):
            yield "pager", at, t["pager"]["summary"], "", "", at
        for i, c in enumerate(t.get("columns", [])):
            cells = [
                r["cells"][i].get("text", "")
                for r in t.get("rows", [])
                if len(r.get("cells", [])) > i
            ]
            shown = [x for x in cells if NUMBER.search(x)]
            if c.get("numeric") or (
                shown
                and sum(
                    bool(re.fullmatch(r"[^\d]{0,5}[\d,.]+ ?[%MK]?.{0,12}", x))
                    for x in shown
                )
                > len(shown) / 2
            ):
                yield (
                    "column",
                    c.get("label", ""),
                    " | ".join(cells[:12]),
                    (cells and str(len(cells)) + " rows") or "",
                    "",
                    at,
                )
        for r in t.get("rows", []):
            yield from figures(r.get("detailBlocks", []), at)
        return
    if "chart" in node:
        c = node["chart"]
        for s in c.get("series", []):
            yield (
                "chart",
                s.get("name", ""),
                str(s.get("values", [])),
                " | ".join(c.get("categories", [])),
                "",
                c.get("title") or where,
            )
        return
    if (
        "label" in node
        and "value" in node
        and NUMBER.search(str(node["value"]))
        and "options" not in node
    ):
        yield (
            ("meter" if "fraction" in node else "fact"),
            node["label"],
            str(node["value"]),
            node.get("meta", ""),
            node.get("href", ""),
            where,
        )
    if node.get("count") and "table" not in node and NUMBER.search(str(node["count"])):
        yield (
            "count",
            node.get("label") or node.get("title", ""),
            str(node["count"]),
            "",
            node.get("href", ""),
            where,
        )
    if node.get("figure"):
        yield (
            "fact",
            node.get("title", ""),
            node["figure"],
            node.get("figureNote", ""),
            node.get("figureHref", ""),
            where,
        )
    if "summary" in node and "pages" in node:
        yield "pager", where, node["summary"], "", "", where
    at = (
        node.get("title")
        if isinstance(node.get("title"), str) and node.get("title")
        else where
    )
    for key, value in node.items():
        if key in ("filters", "calendar", "markup") or not isinstance(
            value, (dict, list)
        ):
            continue
        yield from figures(value, at)
    if "markup" in node:
        text = " ".join(words(node["markup"]))
        for m in re.finditer(r"([A-Za-z][A-Za-z /&'-]{2,40}?)\s+([\d,.]+%?)", text):
            yield "markup", m[1].strip(), m[2], "", "", at


def words(node):
    if isinstance(node, dict):
        if node.get("text"):
            yield node["text"].strip()
        for v in node.values():
            yield from words(v)
    elif isinstance(node, list):
        for v in node:
            yield from words(v)


def shape(url):
    path, _, query = url.partition("?")
    keep = [
        (k, IDS.sub("/:id", "/" + v)[1:])
        for k, v in urllib.parse.parse_qsl(query)
        if re.search(r"tab|view|part|lens|section|period|level|mode", k)
    ]
    return IDS.sub("/:id", path.rstrip("/") or "/") + (
        "?" + urllib.parse.urlencode(sorted(keep)) if keep else ""
    )


def onward(url, answer):
    """The pages a page's own tabs and figures lead to."""
    path = url.partition("?")[0]
    for t in answer.get("tabs", []):
        yield f"{path}?tab={t.get('key')}"

    def walk(n):
        if isinstance(n, dict):
            href = n.get("href") or n.get("detailsPath")
            if (
                isinstance(href, str)
                and href
                and not n.get("drawer")
                and not n.get("download")
            ):
                yield path + href if href.startswith("?") else href
            for v in n.values():
                yield from walk(v)
        elif isinstance(n, list):
            for v in n:
                yield from walk(v)

    yield from walk(answer.get("blocks", []))


def crawl(email, most=400, each=2):
    reader = Reader(email)
    queue, seen, out, bad = reader.menu() + ["/home", "/dashboard"], {}, [], []
    while queue and len(out) + len(bad) < most:
        url = queue.pop(0).partition("#")[0]
        s = shape(url)
        if (
            not url.startswith("/")
            or url in seen
            or SAVES.search(url)
            or sum(v == s for v in seen.values()) >= (each if ":id" in s else 1)
        ):
            continue
        seen[url] = s
        answer = reader.page(url)
        if "failed" in answer or answer.get("error"):
            bad.append(
                {
                    "url": url,
                    "said": answer.get("said") or answer.get("error"),
                    "code": answer.get("failed"),
                }
            )
            continue
        if answer.get("redirect"):
            queue.append(answer["redirect"])
            continue
        found = [
            dict(zip(("kind", "label", "value", "note", "href", "block"), f))
            for f in figures(answer.get("blocks", []))
        ]
        out.append(
            {
                "url": url,
                "shape": s,
                "title": answer.get("header", {}).get("title", ""),
                "figures": found,
                "answer": answer,
            }
        )
        queue += onward(url, answer)
    return {"email": email, "role": reader.role, "pages": out, "refused": bad}


WHO = "cceo1 pl1 cd ia accountant rvp regional-lead hr associate-cd business-transformation edtech-lead online-training coordinator partner-admin partner mfi-admin mfi-officer admin".split()

if __name__ == "__main__":
    who = sys.argv[3].split(",") if len(sys.argv) > 3 else WHO
    lock = threading.Lock()

    def one(name):
        found = crawl(f"{name}@edify.org")
        with lock:
            print(
                name,
                len(found["pages"]),
                "pages",
                sum(len(p["figures"]) for p in found["pages"]),
                "figures",
                len(found["refused"]),
                "refused",
                flush=True,
            )
        return found

    with ThreadPoolExecutor(6) as pool:
        json.dump(list(pool.map(one, who)), open(sys.argv[2], "w"))
