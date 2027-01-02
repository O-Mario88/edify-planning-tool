#!/usr/bin/env python3
"""Every menu page of the phone app, for each role, at four phone widths.

The app is its web export, served by phone_server.js over a local copy with
made-up data, so it proves the screens and their layout, not a real handset:
text that a phone shrinks to fit is listed here as cut off.

    SWEEP_PASSWORD=... python3 phone_sweep.py "CCEO,Program Lead" > phone.log
"""

import json
import os
import re
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "ui-sweep"))
import sweep
from playwright.sync_api import sync_playwright

roles = sys.argv[1].split(",")
out = []
pas = os.environ["SWEEP_PASSWORD"]
BAD = re.compile(
    r"not moved here|could not (be )?(load|open)|something went wrong|cannot draw|unavailable right now|not available on|existing web|try again|still on the web app|was not found",
    re.I,
)
KEEP = {
    "page-scrolls-sideways",
    "text-cut-off",
    "words-run-together",
    "control-off-screen",
    "tick-box-clipped",
    "words-overlap",
    "small-tap-target",
}
with sync_playwright() as pw:
    b = pw.chromium.launch()
    for role in roles:
        c = b.new_context(
            viewport={"width": 390, "height": 844}, is_mobile=True, has_touch=True
        )
        p = c.new_page()
        p.set_default_timeout(8000)
        left = []
        c.on("page", lambda x: left.append(x.url))
        errs = []
        p.on("pageerror", lambda e: errs.append(str(e)[:200]))
        p.on(
            "response",
            lambda r: errs.append(f"{r.status} {r.url[-60:]}")
            if r.status >= 500
            else None,
        )
        try:
            p.goto("http://localhost:8099/")
            p.wait_for_timeout(1500)
            i = p.locator("input")
            i.nth(0).fill(sweep.ACCOUNTS[role])
            i.nth(1).fill(pas)
            p.get_by_text("Access workspace").click()
            p.wait_for_timeout(3500)
            p.get_by_text("More", exact=True).last.click()
            p.wait_for_timeout(1200)
        except Exception as e:
            print(role, "SIGNIN", str(e)[:120], p.inner_text("body")[:120])
            c.close()
            continue
        t = [x for x in p.inner_text("body").split("\n") if x.strip()]
        s = next((k for k, x in enumerate(t) if "@edify.org" in x), 0) + 1
        e = t.index("Sign out") if "Sign out" in t else len(t)
        items = [x for x in t[s:e] if not x.isupper()]
        for name in items:
            errs.clear()
            left.clear()
            try:
                p.set_viewport_size({"width": 390, "height": 844})
                p.get_by_text(name, exact=True).first.click()
                try:
                    p.wait_for_load_state("networkidle", timeout=9000)
                except Exception:
                    pass
                p.wait_for_timeout(700)
                body = p.inner_text("body")
                f = {}
                m = BAD.search(body)
                if m:
                    f["says"] = [
                        body[max(0, m.start() - 60) : m.end() + 60].replace("\n", "|")
                    ]
                if left:
                    f["left-app"] = left[:2]
                if errs:
                    f["errors"] = errs[:3]
                if len(body) < 60:
                    f["blank"] = [body]
                for w in (390, 320, 360, 430):
                    if w != 390:
                        p.set_viewport_size({"width": w, "height": 844})
                        p.wait_for_timeout(200)
                    for k, v in p.evaluate(sweep.CHECKS, "phone").items():
                        v = [
                            x
                            for x in v
                            if not re.search(
                                r'"(Home|My Plan|Schools|Messages|More|To-Do|Verify|Oversight|Team|Finance|Loans)"|\(24px\)|px\)$',
                                x,
                            )
                        ]
                        if v and k in KEEP:
                            f.setdefault(k, []).append((w, v[:3]))
                print(
                    role, "|", name, "|", json.dumps(f)[:420] if f else "ok", flush=True
                )
            except Exception as ex:
                print(
                    role,
                    "|",
                    name,
                    "| EXC",
                    str(ex)[:120].replace("\n", " "),
                    flush=True,
                )
            try:
                p.set_viewport_size({"width": 390, "height": 844})
                p.get_by_text("More", exact=True).last.click()
                p.wait_for_timeout(500)
            except Exception as ex:
                print(role, name, "NOBACK", str(ex)[:90])
                break
        c.close()
