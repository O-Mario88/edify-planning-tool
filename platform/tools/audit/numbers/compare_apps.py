#!/usr/bin/env python3
"""List every headline figure the app in use and the new one show differently,
on the same copy of a country's data, page by page and role by role.

    EDIFY_JWT_SECRET=... EDIFY_DATABASE_URL=postgresql://localhost/uganda_copy_test \\
        python compare_apps.py OLD_CODE http://127.0.0.1:8190 out.json [people of each role]

OLD_CODE is a checkout of the version in use. Its pages are drawn in this
process; the new app's come from a gateway on this machine. Only tiles are
compared, by their name. The output has roles, pages, names of figures and
numbers: no person, school or address. Local copies only.
"""

import html
import json
import os
import re
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
old_code, gateway, out = sys.argv[1:4]
EACH = int(sys.argv[4]) if len(sys.argv) > 4 else 2
sys.argv = ["crawl.py", gateway]
sys.path.insert(0, str(HERE))
import crawl  # noqa: E402 - it refuses anything but a local copy

# Nothing of a real service may be picked up on the way.
for name in list(os.environ):
    if re.search(
        r"SMTP|EMAIL|SENDGRID|TWILIO|SALESFORCE|AWS|SPACES|REDIS|SENTRY", name
    ):
        del os.environ[name]
os.environ.update(
    DATABASE_URL=os.environ["EDIFY_DATABASE_URL"],
    DJANGO_SETTINGS_MODULE="config.settings.dev",
    ENABLE_BACKGROUND_JOBS="false",
    EMAIL_BACKEND="django.core.mail.backends.locmem.EmailBackend",
)
os.chdir(old_code)
sys.path.insert(0, old_code)
import django  # noqa: E402

django.setup()
from django.conf import settings  # noqa: E402
from django.contrib.auth import get_user_model  # noqa: E402
from django.test import Client  # noqa: E402

settings.EMAIL_BACKEND = "django.core.mail.backends.locmem.EmailBackend"
settings.ALLOWED_HOSTS = ["*"]

FACT = re.compile(
    r'data-component="context-metric".*?context-metrics__label"[^>]*>(.*?)</span>.*?'
    r'<strong class="context-metrics__value[^"]*"[^>]*>(.*?)</strong>',
    re.S,
)
# Pages of one record, saves and files are left out, and the three screens the
# new app draws in another way (the school list, messages and the phone's Home).
SKIP = re.compile(
    r"^/(home|schools|messages)$|/(logout|export|download|print|help|profile|settings|notifications)\b"
)


def plain(markup):
    """What the eye reads: without the words kept for a screen reader."""
    markup = re.sub(r'<span class="sr-only">.*?</span>', "", markup, flags=re.S)
    return " ".join(html.unescape(re.sub(r"<[^>]+>", "", markup)).split())


def same(a, b):
    tidy = lambda v: re.sub(r"[\s,]|\.0(?=\D|$)", "", v).lower().replace("—", "n/a")  # noqa: E731
    return tidy(a) == tidy(b)


def old_figures(client, url):
    answer = client.get(url, follow=True)
    if answer.status_code != 200 or getattr(answer, "streaming", False):
        return None
    # Sent to another page: what it shows does not belong to this address.
    asked = url.partition("?")[0].rstrip("/")
    if answer.redirect_chain and answer.request["PATH_INFO"].rstrip("/") != asked:
        return None
    found = {}
    for label, value in FACT.findall(answer.content.decode("utf-8", "replace")):
        found.setdefault(plain(label), plain(value))
    return found


def new_figures(reader, url):
    answer = reader.page(url)
    if answer.get("redirect"):
        answer = reader.page(answer["redirect"])
    if "failed" in answer or answer.get("error"):
        return None
    found = {}
    for kind, label, value, *_ in crawl.figures(answer.get("blocks", [])):
        if kind == "tile":
            found.setdefault(label, value)
    return found


User = get_user_model()
rows, pages, unread = [], 0, []
counts = {"same": 0, "different": 0, "only the old": 0, "only the new": 0}
roles = crawl.sql(
    "SELECT DISTINCT active_role FROM \"user\" WHERE is_active AND COALESCE(active_role, '') <> '' ORDER BY 1"
).split("\n")
for role in roles:
    people = User.objects.filter(active_role=role, is_active=True).order_by("id")[:EACH]
    for n, person in enumerate(people, 1):
        client = Client(raise_request_exception=False)
        client.force_login(person)
        reader = crawl.Reader(person.email)
        for url in dict.fromkeys(["/dashboard", *reader.menu()]):
            url = url.partition("#")[0]
            if SKIP.search(url) or crawl.IDS.search(url.partition("?")[0]):
                continue
            old, new = old_figures(client, url), new_figures(reader, url)
            who = f"{role} {n}"
            if old is None or new is None:
                unread.append(
                    {
                        "who": who,
                        "page": url,
                        "old": old is not None,
                        "new": new is not None,
                    }
                )
                continue
            pages += 1
            named = {k.lower(): k for k in new}
            old = {named.get(k.lower(), k): v for k, v in old.items()}
            for label in dict.fromkeys([*old, *new]):
                a, b = old.get(label), new.get(label)
                if a is None or b is None:
                    counts["only the new" if a is None else "only the old"] += 1
                elif same(a, b):
                    counts["same"] += 1
                    continue
                else:
                    counts["different"] += 1
                rows.append(
                    {"who": who, "page": url, "figure": label, "old": a, "new": b}
                )


def exceptions(node):
    """System Health's numbered list: what is looked for, and how many."""
    if isinstance(node, dict):
        cells = [
            c.get("text", "") for c in node.get("cells", []) if isinstance(c, dict)
        ]
        if len(cells) == 3 and re.match(r"\d+\. ", cells[0]):
            yield cells[0], cells[2]
        node = list(node.values())
    if isinstance(node, list):
        for x in node:
            yield from exceptions(x)


admin = User.objects.filter(active_role="Admin", is_active=True).order_by("id").first()
health = (
    dict(exceptions(crawl.Reader(admin.email).page("/system-health"))) if admin else {}
)
json.dump(
    {
        "health": health,
        "pages": pages,
        "counts": counts,
        "rows": rows,
        "unread": unread,
    },
    open(out, "w", encoding="utf-8"),
    indent=1,
    ensure_ascii=False,
)
print(
    f"{pages} pages on both, {counts}, {len(unread)} not on both, {len(health)} kinds of faulty record looked for"
)
