"""What the platform does when a part of it fails, on a local made-up copy.

Runs its own gateway against a database whose name ends in _test and, one
after another: kills the gateway in the middle of saves, restarts PostgreSQL
under readers, stops Redis, leaves the analytics helper off, cuts an upload
half way, stops the gateway under slow pages, and signs in with an
expired session. Each check says what it did, what it saw, and PASS or FAIL.

    EDIFY_GATEWAY_BIN=/tmp/gateway EDIFY_TEST_DATABASE_URL=postgresql://.../edify_x_test \
    EDIFY_GATEWAY_DATABASE_URL=postgresql://edify_gateway:...@localhost/edify_x_test \
    EDIFY_PG_RESTART="pg_ctlcluster 16 main restart -m fast" python recovery.py --out recovery.json
"""

import argparse
import base64
import concurrent.futures as futures
import hashlib
import hmac
import json
import os
import re
import secrets
import shlex
import signal
import socket
import subprocess
import sys
import time
import urllib.error
import urllib.request
from urllib.parse import urlparse

DATABASE = os.environ["EDIFY_TEST_DATABASE_URL"]
GATEWAY_DATABASE = os.environ["EDIFY_GATEWAY_DATABASE_URL"]
SECRET = secrets.token_hex(32)
PORT, REDIS_PORT = 8093, 6399
BASE = f"http://127.0.0.1:{PORT}"
PAGE = "/edify.screens.v1.PageScreenService/GetPage"
HOME = "/edify.screens.v1.HomeScreenService/GetHome"
SAVE = "/edify.screens.v1.PageDrawerService/SaveDrawer"
RESULTS = []

for address in (DATABASE, GATEWAY_DATABASE):
    where = urlparse(address)
    if where.hostname not in ("localhost", "127.0.0.1") or not where.path.endswith(
        "_test"
    ):
        sys.exit("only a made-up database on this machine is tested")


def ask(sql):
    out = subprocess.run(
        ["psql", DATABASE, "-XAtc", sql], capture_output=True, text=True, check=True
    )
    return out.stdout.strip()


def token(role, lasts=3600):
    person = ask(
        f"""SELECT id FROM "user" WHERE active_role = '{role}' AND deleted_at IS NULL ORDER BY email LIMIT 1"""
    )
    part = lambda b: base64.urlsafe_b64encode(b).rstrip(b"=").decode()  # noqa: E731
    now = int(time.time())
    claims = {"sub": person, "activeRole": role, "iat": now - 7200, "exp": now + lasts}
    text = (
        part(b'{"alg":"HS256","typ":"JWT"}') + "." + part(json.dumps(claims).encode())
    )
    return (
        text
        + "."
        + part(hmac.new(SECRET.encode(), text.encode(), hashlib.sha256).digest())
    )


def call(path, body, who, timeout=30):
    """The answer's status and text; 0 when none came back."""
    request = urllib.request.Request(
        BASE + path,
        json.dumps(body).encode(),
        {"Content-Type": "application/json", "Authorization": "Bearer " + who},
    )
    try:
        with urllib.request.urlopen(request, timeout=timeout) as answer:
            return answer.status, answer.read().decode()
    except urllib.error.HTTPError as refused:
        return refused.code, refused.read().decode()
    except OSError as gone:
        return 0, str(gone)


def words(text):
    try:
        return json.loads(text).get("message", "")
    except ValueError:
        return text[:120]


def page(path, who, **query):
    return call(PAGE, {"path": path, "query": query}, who)


class Gateway:
    running = []

    def __init__(self, **extra):
        self.extra, self.process = extra, None

    @classmethod
    def stop_all(cls):
        for process in cls.running:
            if process.poll() is None:
                process.kill()
                process.wait()
        cls.running.clear()

    def start(self):
        env = {k: v for k, v in os.environ.items() if not k.startswith("EDIFY_")}
        env.update(
            EDIFY_ENV="test",
            EDIFY_JWT_SECRET=SECRET,
            EDIFY_HTTP_ADDR=f"127.0.0.1:{PORT}",
            EDIFY_DATABASE_URL=GATEWAY_DATABASE,
            **self.extra,
        )
        with open("/tmp/edify-recovery-gateway.log", "ab") as log:
            self.process = subprocess.Popen(
                [os.environ["EDIFY_GATEWAY_BIN"]], env=env, stdout=log, stderr=log
            )
        self.running.append(self.process)
        return self.ready()

    def ready(self, within=60):
        """Seconds until the gateway says it is ready."""
        start = time.time()
        while time.time() - start < within:
            try:
                with urllib.request.urlopen(BASE + "/readyz", timeout=5) as answer:
                    if answer.status == 200:
                        return round(time.time() - start, 2)
            except OSError:
                time.sleep(0.05)
        return None

    def kill(self):
        self.process.send_signal(signal.SIGKILL)
        self.process.wait()

    def stop(self):
        self.process.terminate()
        self.process.wait(timeout=60)


def check(name, did, saw, passed):
    RESULTS.append(
        {"check": name, "did": did, "saw": saw, "result": "PASS" if passed else "FAIL"}
    )
    print(f"{RESULTS[-1]['result']}  {name}\n      {did}\n      {saw}", flush=True)


def killed_while_saving():
    gateway = Gateway()
    gateway.start()
    director, run = token("CountryDirector"), secrets.token_hex(4)

    def save(n):
        title = f"Recovery {run} {n}"
        return title, call(
            SAVE,
            {
                "path": "/calendar/events",
                "values": {"title": title, "start_date": "2027-03-10"},
            },
            director,
        )[0]

    with futures.ThreadPoolExecutor(16) as pool:
        tries = [pool.submit(save, n) for n in range(400)]
        while sum(t.done() for t in tries) < 60:
            time.sleep(0.005)
        gateway.kill()
        answers = [t.result() for t in tries]
    back = gateway.start()
    told = {title for title, code in answers if code == 200}
    kept = ask(
        f"SELECT title, count(*) FROM calendar_block WHERE title LIKE 'Recovery {run} %' GROUP BY title"
    ).splitlines()
    kept = {line.rsplit("|", 1)[0]: int(line.rsplit("|", 1)[1]) for line in kept}
    unlogged = int(
        ask(f"""SELECT count(*) FROM calendar_block b WHERE b.title LIKE 'Recovery {run} %' AND NOT EXISTS
        (SELECT 1 FROM audit_log a WHERE a.subject_id = b.id)""")
    )
    lost, twice = told - kept.keys(), [t for t, n in kept.items() if n > 1]
    check(
        "The server is killed in the middle of saves",
        "400 saves, 16 at a time; the process killed (SIGKILL) after 60 answers, then started again",
        f"{len(told)} saves were confirmed and {len(told) - len(lost)} of them are kept; {len(kept) - len(told & kept.keys())} more were kept "
        f"whose answer was lost; {len(twice)} kept twice; {unlogged} kept without their audit line; ready again {back} s after starting",
        not lost
        and not twice
        and not unlogged
        and back is not None
        and len(answers) > len(told),
    )
    gateway.stop()


def database_restarts():
    gateway = Gateway()
    gateway.start()
    officer, director, run = (
        token("CCEO"),
        token("CountryDirector"),
        secrets.token_hex(4),
    )
    stop, seen, told = [False], [], []

    def read():
        while not stop[0]:
            seen.append((time.time(), *page("/planning", officer)))

    def save():
        n = 0
        while not stop[0]:
            title = f"Restart {run} {n}"
            n += 1
            if (
                call(
                    SAVE,
                    {
                        "path": "/calendar/events",
                        "values": {"title": title, "start_date": "2027-03-11"},
                    },
                    director,
                )[0]
                == 200
            ):
                told.append(title)

    with futures.ThreadPoolExecutor(6) as pool:
        for work in (read, read, read, read, save, save):
            pool.submit(work)
        time.sleep(3)
        down = time.time()
        subprocess.run(
            shlex.split(os.environ["EDIFY_PG_RESTART"]), check=True, capture_output=True
        )
        up = time.time()
        time.sleep(6)
        stop[0] = True
    failed = [(at, code, text) for at, code, text in seen if code != 200]
    first_good = min(
        (at for at, code, _ in seen if at > up and code == 200), default=None
    )
    said = sorted({words(text) for _, _, text in failed})
    # Technical words a reader must never be shown.
    raw = [
        s
        for s in said
        if re.search(r"SQLSTATE|pgx|dial tcp|FATAL|connection refused|EOF", s)
    ]
    kept = {
        t
        for t in ask(
            f"SELECT title FROM calendar_block WHERE title LIKE 'Restart {run} %'"
        ).splitlines()
    }
    missing = [t for t in told if t not in kept]
    check(
        "The country's database restarts under readers",
        f"4 people reading and 2 saving while PostgreSQL restarted ({up - down:.1f} s)",
        f"{len(seen)} pages asked, {len(failed)} refused with {said}; pages answered again {first_good - up if first_good else None:.2f} s after "
        f"the database came back, with no restart of the server; {len(told)} saves confirmed, {len(missing)} of them missing",
        first_good is not None and first_good - up < 5 and not raw and not missing,
    )
    gateway.stop()


def redis_stops():
    redis = subprocess.Popen(
        ["redis-server", "--port", str(REDIS_PORT), "--save", "", "--appendonly", "no"],
        stdout=subprocess.DEVNULL,
    )
    time.sleep(0.5)
    gateway = Gateway(EDIFY_REDIS_URL=f"redis://127.0.0.1:{REDIS_PORT}/0")
    gateway.start()
    officer = token("CCEO")
    before = page("/planning", officer)[0]
    redis.kill()
    redis.wait()
    start = time.time()
    during = [
        page(p, officer)[0] for p in ("/planning", "/my-plan", "/todos", "/calendar")
    ] + [call(HOME, {}, officer)[0]]
    took = time.time() - start
    redis = subprocess.Popen(
        ["redis-server", "--port", str(REDIS_PORT), "--save", "", "--appendonly", "no"],
        stdout=subprocess.DEVNULL,
    )
    time.sleep(1)
    after = page("/planning", officer)[0]
    redis.terminate()
    check(
        "Redis stops and comes back empty",
        "Redis killed under a running server, five pages opened, Redis started again with nothing in it",
        f"page before {before}; five pages without Redis {during} in {took:.1f} s together; page after {after}",
        before == after == 200 and set(during) == {200} and took < 10,
    )
    gateway.stop()


def analytics_off():
    gateway = Gateway(EDIFY_ANALYTICS_ADDR="127.0.0.1:1")
    gateway.start()
    people = {
        "CCEO": ["/my-plan", "/planning", "/my-targets"],
        "Program Lead": ["/dashboard", "/fund-approvals"],
        "Accountant": ["/disbursements"],
    }
    people |= {
        "CountryDirector": ["/country-planning-oversight/", "/reports"],
        "ImpactAssessment": ["/ia/dashboard/", "/ia/verification/"],
    }
    seen = {
        f"{role} {path}": page(path, token(role))[0]
        for role, paths in people.items()
        for path in paths
    }
    check(
        "The analytics helper is off",
        "Ten pages opened with nothing at its address",
        str(seen),
        set(seen.values()) == {200},
    )
    gateway.stop()


def upload_is_cut():
    gateway = Gateway()
    gateway.start()
    officer = token("CCEO")
    before = ask("SELECT count(*) FROM gateway_evidence.staged_upload")
    head = b'--edge\r\nContent-Disposition: form-data; name="file"; filename="photo.png"\r\nContent-Type: image/png\r\n\r\n'
    with socket.create_connection(("127.0.0.1", PORT)) as line:
        line.sendall(
            f"POST /api/v1/files/stage?for=evidence HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer {officer}\r\n"
            f"Content-Type: multipart/form-data; boundary=edge\r\nContent-Length: 900000\r\n\r\n".encode()
            + head
            + b"\x89PNG\r\n\x1a\n"
            + b"0" * 200000
        )
    time.sleep(1)
    after = ask("SELECT count(*) FROM gateway_evidence.staged_upload")
    check(
        "An upload is cut half way",
        "200 KB of a 900 KB photo sent, then the line dropped",
        f"files waiting before {before}, after {after}; the next page answers {page('/my-plan', officer)[0]}",
        before == after and page("/my-plan", officer)[0] == 200,
    )
    gateway.stop()


def session_ends():
    gateway = Gateway()
    gateway.start()
    code, text = page("/my-plan", token("CCEO", lasts=-60))
    forged = token("CCEO")[:-4] + "AAAA"
    wrong, _ = page("/my-plan", forged)
    check(
        "A session has ended",
        "A page opened with a session one minute over, and with a changed one",
        f"{code} “{words(text)}”; {wrong}",
        code == wrong == 401,
    )
    gateway.stop()


def asked_to_stop():
    gateway = Gateway()
    gateway.start()
    lead = token("Program Lead")
    with futures.ThreadPoolExecutor(4) as pool:
        waiting = [pool.submit(page, "/dashboard", lead) for _ in range(4)]
        time.sleep(0.3)
        gateway.stop()
        codes = [w.result()[0] for w in waiting]
    check(
        "The server is stopped for a new release",
        "Asked to stop (SIGTERM) while four slow pages were being read",
        f"the four answered {codes}",
        set(codes) == {200},
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out")
    parser.add_argument("--only", help="names of checks, with commas")
    options = parser.parse_args()
    checks = [
        killed_while_saving,
        database_restarts,
        redis_stops,
        analytics_off,
        upload_is_cut,
        session_ends,
        asked_to_stop,
    ]
    for one in checks:
        if not options.only or one.__name__ in options.only.split(","):
            try:
                one()
            finally:
                Gateway.stop_all()
    if options.out:
        with open(options.out, "w") as file:
            json.dump(RESULTS, file, indent=1, ensure_ascii=False)
    sys.exit(any(r["result"] == "FAIL" for r in RESULTS))


if __name__ == "__main__":
    main()
